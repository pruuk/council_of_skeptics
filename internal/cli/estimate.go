package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

// EstimateMetricsJSON is the JSON representation of Estimator scope metrics.
type EstimateMetricsJSON = service.EstimateMetricsJSON

// EstimateSelectionJSON is the JSON representation of a selected or skipped charter.
type EstimateSelectionJSON = service.EstimateSelectionJSON

// EstimateJSON is the structured JSON output contract for `skeptics estimate --json`.
type EstimateJSON = service.EstimateJSON

// SectionedEstimateJSON is the structured JSON work-breakdown preview for sectioned copy reviews.
type SectionedEstimateJSON = service.SectionedEstimateJSON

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
	accessPolicy, err := plf.validate(fs)
	if err != nil {
		return err
	}

	payload, err := r.service().Estimate(ctx, service.EstimateRequest{
		ConfigPath:     configPath,
		Mode:           sf.mode,
		Kind:           plf.kind,
		RepoRoot:       sf.repoRoot,
		Targets:        []string(sf.targets),
		DiffSpec:       sf.diffSpec,
		Rules:           []string(sf.rules),
		FocusPaths:      []string(sf.focusPaths),
		ExcludeGlobs:    []string(sf.excludeGlobs),
		Task:            sf.task,
		TaskFile:        sf.taskFile,
		MaxInlineBytes:  sf.maxInlineBytes,
		SectionMaxBytes: plf.sectionBytes,
		KeepStage:       sf.keepStage,
		Profile:        pf.profile,
		Provider:       pf.provider,
		Model:          pf.model,
		Timeout:        pf.timeout,
		MaxRetries:     pf.maxRetriesOverride(),
		Charters:       []string(plf.charters),
		MaxReviewers:   plf.maxReviewersOverride(),
		Lite:           plf.lite,
		AccessPolicy:   accessPolicy,
	}, stderr)
	if err != nil {
		return err
	}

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
	if e.Lite {
		fmt.Fprintln(w, "Lite Mode: true (Stage 3 skipped)")
	}
	fmt.Fprintf(w, "Resolved Access: %s (provider=%s)\n", e.ResolvedAccess, e.Provider)
	if len(e.RoleModels) > 0 {
		keys := make([]string, 0, len(e.RoleModels))
		for k := range e.RoleModels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%s", k, e.RoleModels[k]))
		}
		fmt.Fprintf(w, "Role Models: %s\n", strings.Join(parts, ", "))
	}
	fmt.Fprintf(w, "Scope Tier: %s (files=%d, target_files=%d, diff_files=%d, bytes=%d, rules=%t, diff=%t)\n",
		e.ScopeTier, e.Metrics.TotalFiles, e.Metrics.TargetFiles, e.Metrics.DiffFiles,
		e.Metrics.TotalBytes, e.Metrics.HasRules, e.Metrics.HasDiff)
	if e.EffectiveTimeout != "" {
		fmt.Fprintf(w, "Timeout: %s\n", e.EffectiveTimeout)
	}
	if len(e.Warnings) > 0 {
		fmt.Fprintln(w, "Warnings:")
		for _, warn := range e.Warnings {
			fmt.Fprintf(w, "  - %s\n", warn)
		}
	}
	fmt.Fprintf(w, "Max Reviewers: %d\n", e.MaxReviewers)
	if len(e.MatchedSignals) > 0 {
		fmt.Fprintf(w, "Matched Signals: %s\n", strings.Join(e.MatchedSignals, ", "))
	} else {
		fmt.Fprintln(w, "Matched Signals: none")
	}
	if len(e.SignalContexts) > 0 {
		fmt.Fprintln(w, "Signal Contexts:")
		for _, sc := range e.SignalContexts {
			fmt.Fprintf(w, "  - %s (%s): %s\n", sc.Signal, sc.Kind, sc.Context)
		}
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

	if e.Sectioned != nil {
		sec := e.Sectioned
		fmt.Fprintf(w, "Sectioned Copy Plan: %d sections (target <= %d bytes/section, manuscript=%d bytes, stage2_invocations=%d, worst_case_attempts=%d, planned_input_bytes=%d)\n",
			sec.SectionCount, sec.SectionMaxBytes, sec.TotalManuscriptBytes,
			sec.TotalStage2Invocations, sec.WorstCaseAttempts, sec.TotalPlannedInputBytes)
		for _, item := range sec.Sections {
			fmt.Fprintf(w, "  - %s (%d bytes): %s\n", item.ID, item.ByteCount, item.Label)
		}
		if len(sec.Assignments) > 0 {
			fmt.Fprintln(w, "Section Assignments:")
			for _, a := range sec.Assignments {
				synthTag := ""
				if a.IncludesCrossSectionSynthesis {
					synthTag = " + cross-section synthesis"
				}
				fmt.Fprintf(w, "  - %s: [%s]%s\n", a.CharterID, strings.Join(a.SectionIDs, ", "), synthTag)
			}
		}
		if sec.Guidance != "" {
			fmt.Fprintf(w, "Guidance: %s\n", sec.Guidance)
		}
	}
}
