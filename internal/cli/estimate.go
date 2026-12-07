package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// EstimateMetricsJSON is the JSON representation of Estimator scope metrics.
type EstimateMetricsJSON struct {
	TargetFiles int   `json:"target_files"`
	DiffFiles   int   `json:"diff_files"`
	TotalFiles  int   `json:"total_files"`
	TotalBytes  int64 `json:"total_bytes"`
	HasRules    bool  `json:"has_rules"`
	HasDiff     bool  `json:"has_diff"`
	ScanBytes   int64 `json:"scan_bytes"`
}

// EstimateSelectionJSON is the JSON representation of a selected or skipped charter.
type EstimateSelectionJSON struct {
	CharterID      string   `json:"charter_id"`
	Group          string   `json:"group"`
	Source         string   `json:"source"`
	Reason         string   `json:"reason"`
	MatchedSignals []string `json:"matched_signals"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model,omitempty"`
	Access         string   `json:"access,omitempty"`
}

// EstimateJSON is the structured JSON output contract for `skeptics estimate --json`.
type EstimateJSON struct {
	Mode               string                  `json:"mode"`
	RecommendedMode    string                  `json:"recommended_mode"`
	TargetKind         string                  `json:"target_kind"`
	ResolvedAccess     string                  `json:"resolved_access"`
	Provider           string                  `json:"provider"`
	ScopeTier          string                  `json:"scope_tier"`
	MaxReviewers       int                     `json:"max_reviewers"`
	Metrics            EstimateMetricsJSON     `json:"metrics"`
	MatchedSignals     []string                `json:"matched_signals"`
	LoadedRepoCharters []string                `json:"loaded_repo_charters"`
	Selected           []EstimateSelectionJSON `json:"selected"`
	Skipped            []EstimateSelectionJSON `json:"skipped"`
	Adjudicator        *EstimateSelectionJSON  `json:"adjudicator,omitempty"`
}

func (r *Runner) runEstimate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("estimate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath string
		sf         stageFlags
		pf         providerFlags
		plf        panelFlags
		jsonOut    bool
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	sf.register(fs)
	pf.register(fs)
	plf.register(fs)
	fs.BoolVar(&jsonOut, "json", false, "Emit structured JSON estimate output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	if err := sf.validate(fs); err != nil {
		return err
	}
	if err := pf.validate(fs); err != nil {
		return err
	}
	maxReviewersSet, accessPolicy, err := plf.validate(fs)
	if err != nil {
		return err
	}

	panel, err := prepareReviewPanel(ctx, r, reviewPanelOptions{
		configPath:      configPath,
		sf:              sf,
		pf:              pf,
		charters:        []string(plf.charters),
		maxReviewers:    plf.maxReviewers,
		maxReviewersSet: maxReviewersSet,
		accessPolicy:    accessPolicy,
	})
	if err != nil {
		return err
	}
	defer panel.cleanup(stderr)

	if sf.keepStage {
		fmt.Fprintf(stderr, "skeptics: kept staged workspace: %s\n", panel.ws.Dir)
	}

	resolvedAccess := panel.resolvedAccessSummary()

	payload := buildEstimateJSON(panel, resolvedAccess)
	if jsonOut {
		b, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal estimate JSON: %w", err)
		}
		b = append(b, '\n')
		if _, err := stdout.Write(b); err != nil {
			return fmt.Errorf("write estimate JSON: %w", err)
		}
		return nil
	}

	writeEstimateText(stdout, payload)
	return nil
}

func buildEstimateJSON(panel *preparedReviewPanel, resolvedAccess string) EstimateJSON {
	est := panel.estimate
	toSelections := func(in []estimator.Selection, withRoleMeta bool) []EstimateSelectionJSON {
		out := make([]EstimateSelectionJSON, len(in))
		for i, s := range in {
			sigs := append([]string(nil), s.MatchedSignals...)
			if sigs == nil {
				sigs = []string{}
			}
			item := EstimateSelectionJSON{
				CharterID:      s.CharterID,
				Group:          string(s.Group),
				Source:         string(s.Source),
				Reason:         s.Reason,
				MatchedSignals: sigs,
			}
			if withRoleMeta {
				item.Provider, item.Model, item.Access = panel.resolveRoleInfo(s.CharterID)
			}
			out[i] = item
		}
		return out
	}

	matched := append([]string(nil), est.MatchedSignals...)
	if matched == nil {
		matched = []string{}
	}
	repoCharters := append([]string(nil), panel.repoCharterIDs...)
	if repoCharters == nil {
		repoCharters = []string{}
	}
	adjProv, adjModel, adjAccess := panel.resolveRoleInfo(adjudicatorRoleID)
	adjudicator := &EstimateSelectionJSON{
		CharterID:      adjudicatorRoleID,
		Group:          adjudicatorRoleID,
		Source:         "builtin",
		Reason:         "Stage 4 adjudication and coverage audit",
		MatchedSignals: []string{},
		Provider:       adjProv,
		Model:          adjModel,
		Access:         adjAccess,
	}

	return EstimateJSON{
		Mode:            string(est.EffectiveMode),
		RecommendedMode: string(est.RecommendedMode),
		TargetKind:      string(est.TargetKind),
		ResolvedAccess:  resolvedAccess,
		Provider:        panel.aggregateProviderSummary(),
		ScopeTier:       string(est.ScopeTier),
		MaxReviewers:    est.MaxReviewers,
		Metrics: EstimateMetricsJSON{
			TargetFiles: est.Metrics.TargetFiles,
			DiffFiles:   est.Metrics.DiffFiles,
			TotalFiles:  est.Metrics.TotalFiles,
			TotalBytes:  est.Metrics.TotalBytes,
			HasRules:    est.Metrics.HasRules,
			HasDiff:     est.Metrics.HasDiff,
			ScanBytes:   est.Metrics.ScanBytes,
		},
		MatchedSignals:     matched,
		LoadedRepoCharters: repoCharters,
		Selected:           toSelections(est.Selected, true),
		Skipped:            toSelections(est.Skipped, false),
		Adjudicator:        adjudicator,
	}
}

func formatRoleMeta(prov, model, access string) string {
	parts := make([]string, 0, 3)
	if prov != "" {
		parts = append(parts, "provider="+prov)
	}
	if model != "" {
		parts = append(parts, "model="+model)
	}
	if access != "" {
		parts = append(parts, "access="+access)
	}
	return strings.Join(parts, ", ")
}

func writeEstimateText(w io.Writer, e EstimateJSON) {
	if e.RecommendedMode != "" && e.RecommendedMode != e.Mode {
		fmt.Fprintf(w, "Mode: %s (recommended: %s)\n", e.Mode, e.RecommendedMode)
	} else {
		fmt.Fprintf(w, "Mode: %s\n", e.Mode)
	}
	fmt.Fprintf(w, "Target Kind: %s\n", e.TargetKind)
	fmt.Fprintf(w, "Resolved Access: %s (provider=%s)\n", e.ResolvedAccess, e.Provider)
	fmt.Fprintf(w, "Scope Tier: %s (files=%d, target_files=%d, diff_files=%d, bytes=%d, rules=%t, diff=%t)\n",
		e.ScopeTier, e.Metrics.TotalFiles, e.Metrics.TargetFiles, e.Metrics.DiffFiles,
		e.Metrics.TotalBytes, e.Metrics.HasRules, e.Metrics.HasDiff)
	fmt.Fprintf(w, "Max Reviewers: %d\n", e.MaxReviewers)
	if len(e.MatchedSignals) > 0 {
		fmt.Fprintf(w, "Matched Signals: %s\n", strings.Join(e.MatchedSignals, ", "))
	} else {
		fmt.Fprintln(w, "Matched Signals: none")
	}
	if len(e.LoadedRepoCharters) > 0 {
		fmt.Fprintf(w, "Loaded Repo Charters: %s\n", strings.Join(e.LoadedRepoCharters, ", "))
	} else {
		fmt.Fprintln(w, "Loaded Repo Charters: none")
	}

	fmt.Fprintf(w, "Selected Reviewers (%d):\n", len(e.Selected))
	for _, s := range e.Selected {
		meta := fmt.Sprintf("group=%s, source=%s", s.Group, s.Source)
		if roleMeta := formatRoleMeta(s.Provider, s.Model, s.Access); roleMeta != "" {
			meta += ", " + roleMeta
		}
		if len(s.MatchedSignals) > 0 {
			fmt.Fprintf(w, "  - %s (%s): %s [signals: %s]\n",
				s.CharterID, meta, s.Reason, strings.Join(s.MatchedSignals, ", "))
		} else {
			fmt.Fprintf(w, "  - %s (%s): %s\n",
				s.CharterID, meta, s.Reason)
		}
	}

	if e.Adjudicator != nil {
		if roleMeta := formatRoleMeta(e.Adjudicator.Provider, e.Adjudicator.Model, e.Adjudicator.Access); roleMeta != "" {
			fmt.Fprintf(w, "Adjudicator: %s\n", roleMeta)
		}
	}

	fmt.Fprintf(w, "Skipped Reviewers (%d):\n", len(e.Skipped))
	for _, s := range e.Skipped {
		fmt.Fprintf(w, "  - %s (group=%s, source=%s): %s\n",
			s.CharterID, s.Group, s.Source, s.Reason)
	}
}
