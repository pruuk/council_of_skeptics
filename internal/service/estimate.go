package service

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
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
	CharterID      string                  `json:"charter_id"`
	Group          string                  `json:"group"`
	Source         string                  `json:"source"`
	Reason         string                  `json:"reason"`
	MatchedSignals []string                `json:"matched_signals"`
	SignalContexts []estimator.SignalMatch `json:"signal_contexts,omitempty"`
	Provider       string                  `json:"provider,omitempty"`
	Model          string                  `json:"model,omitempty"`
	Access         string                  `json:"access,omitempty"`
	Timeout        string                  `json:"timeout,omitempty"`
}

// SectionSliceEstimateJSON is the JSON representation of one file/line slice inside a section.
type SectionSliceEstimateJSON struct {
	RelPath   string `json:"rel_path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// SectionEstimateItemJSON is the JSON representation of one planned manuscript section.
type SectionEstimateItemJSON struct {
	ID        string                     `json:"id"`
	Label     string                     `json:"label"`
	ByteCount int64                      `json:"byte_count"`
	Slices    []SectionSliceEstimateJSON `json:"slices"`
}

// SectionAssignmentEstimateJSON is the JSON representation of a charter's section assignment.
type SectionAssignmentEstimateJSON struct {
	CharterID                     string   `json:"charter_id"`
	SectionIDs                    []string `json:"section_ids"`
	IncludesCrossSectionSynthesis bool     `json:"includes_cross_section_synthesis"`
}

// SectionedEstimateJSON is the structured JSON work-breakdown preview for
// large-manuscript sectioned copy reviews. Omitted completely on single-pass runs.
type SectionedEstimateJSON struct {
	SectionCount           int                             `json:"section_count"`
	SectionMaxBytes        int64                           `json:"section_max_bytes"`
	TotalManuscriptBytes   int64                           `json:"total_manuscript_bytes"`
	TotalStage2Invocations int                             `json:"total_stage2_invocations"`
	WorstCaseAttempts      int                             `json:"worst_case_attempts"`
	TotalPlannedInputBytes int64                           `json:"total_planned_input_bytes"`
	Sections               []SectionEstimateItemJSON       `json:"sections"`
	Assignments            []SectionAssignmentEstimateJSON `json:"assignments"`
	Guidance               string                          `json:"guidance"`
}

// EstimateJSON is the structured JSON output contract for `skeptics estimate --json`
// and `skeptics_estimate`.
type EstimateJSON struct {
	Mode               string                  `json:"mode"`
	RecommendedMode    string                  `json:"recommended_mode"`
	TargetKind         string                  `json:"target_kind"`
	ResolvedAccess     string                  `json:"resolved_access"`
	Provider           string                  `json:"provider"`
	Model              string                  `json:"model,omitempty"`
	Lite               bool                    `json:"lite,omitempty"`
	SkipStage3         bool                    `json:"skip_stage3,omitempty"`
	RoleModels         map[string]string       `json:"role_models,omitempty"`
	ScopeTier          string                  `json:"scope_tier"`
	EffectiveTimeout   string                  `json:"effective_timeout,omitempty"`
	Warnings           []string                `json:"warnings,omitempty"`
	MaxReviewers       int                     `json:"max_reviewers"`
	Metrics            EstimateMetricsJSON     `json:"metrics"`
	MatchedSignals     []string                `json:"matched_signals"`
	SignalContexts     []estimator.SignalMatch `json:"signal_contexts,omitempty"`
	LoadedRepoCharters []string                `json:"loaded_repo_charters"`
	Selected           []EstimateSelectionJSON `json:"selected"`
	Skipped            []EstimateSelectionJSON `json:"skipped"`
	Adjudicator        *EstimateSelectionJSON  `json:"adjudicator,omitempty"`
	Sectioned          *SectionedEstimateJSON  `json:"sectioned,omitempty"`
}

// EstimateRequest configures a zero-LLM panel estimation preview.
type EstimateRequest struct {
	ConfigPath      string
	Mode            string
	Kind            string
	RepoRoot        string
	Targets         []string
	DiffSpec        string
	Rules           []string
	FocusPaths      []string
	ExcludeGlobs    []string
	Task            string
	TaskFile        string // CLI-only; left empty by MCP
	MaxInlineBytes  int64  // CLI-only; left 0 by MCP
	SectionMaxBytes int64
	KeepStage       bool // CLI-only; left false by MCP
	Profile         string
	Provider        string
	Model           string
	Timeout         time.Duration
	MaxRetries      *int
	Charters        []string
	MaxReviewers    *int
	Lite            bool
	AccessPolicy    review.AccessPolicy
	RootPolicy      evidence.RootPolicy
	InitialWarnings []string
}

// Estimate previews resolved mode, access policy, scope tier, signals, and panel
// selection with zero LLM calls and automatic workspace cleanup.
func (s *Service) Estimate(ctx context.Context, req EstimateRequest, stderr io.Writer) (EstimateJSON, error) {
	if err := validateStageInputs(req.RepoRoot, req.Targets, req.Rules, req.Task, req.TaskFile, req.MaxInlineBytes); err != nil {
		return EstimateJSON{}, err
	}
	if _, err := evidence.ValidateExcludeGlobs(req.ExcludeGlobs); err != nil {
		return EstimateJSON{}, err
	}
	if err := evidence.ValidateSectionMaxBytes(req.SectionMaxBytes); err != nil {
		return EstimateJSON{}, err
	}
	if err := validateNonBlankSlice("charters", req.Charters); err != nil {
		return EstimateJSON{}, err
	}
	if err := validateProviderParams(req.Profile, req.Provider, req.Model, req.Timeout, req.MaxRetries); err != nil {
		return EstimateJSON{}, err
	}
	accessPolicy, err := validatePanelBounds(req.MaxReviewers, nil, req.AccessPolicy)
	if err != nil {
		return EstimateJSON{}, err
	}

	syncStderr := NewSyncWriter(stderr)

	panel, err := prepareReviewPanel(ctx, s, reviewPanelOptions{
		configPath: req.ConfigPath,
		kind:       req.Kind,
		sp: stageParams{
			mode:            req.Mode,
			targets:         req.Targets,
			diffSpec:        req.DiffSpec,
			task:            req.Task,
			taskFile:        req.TaskFile,
			rules:          req.Rules,
			focusPaths:     req.FocusPaths,
			excludeGlobs:   req.ExcludeGlobs,
			repoRoot:       req.RepoRoot,
			maxInlineBytes: req.MaxInlineBytes,
			keepStage:      req.KeepStage,
			rootPolicy:     req.RootPolicy,
		},
		pp: providerParams{
			profile:    req.Profile,
			provider:   req.Provider,
			model:      req.Model,
			timeout:    req.Timeout,
			maxRetries: req.MaxRetries,
		},
		charters:        req.Charters,
		maxReviewers:    req.MaxReviewers,
		sectionMaxBytes: req.SectionMaxBytes,
		lite:            req.Lite,
		accessPolicy:    accessPolicy,
		initialWarnings: req.InitialWarnings,
		stderr:          syncStderr,
	})
	if err != nil {
		return EstimateJSON{}, err
	}
	defer panel.cleanup(syncStderr)

	resolvedAccess := panel.resolvedAccessSummary()
	if panel.sectionedPlan == nil && resolvedAccess != "read-only" {
		if err := panel.ws.CheckPrimaryInlineBudget(panel.loaded.cfg.StagingCaps.MaxInlineBytes); err != nil {
			_ = panel.ws.Close()
			return EstimateJSON{}, err
		}
	}

	if req.KeepStage {
		fmt.Fprintf(syncStderr, "skeptics: kept staged workspace: %s\n", panel.ws.Dir)
	}

	return buildEstimateJSON(panel, resolvedAccess), nil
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
			var sigContexts []estimator.SignalMatch
			if len(s.SignalContexts) > 0 {
				sigContexts = append([]estimator.SignalMatch(nil), s.SignalContexts...)
			}
			item := EstimateSelectionJSON{
				CharterID:      s.CharterID,
				Group:          string(s.Group),
				Source:         string(s.Source),
				Reason:         s.Reason,
				MatchedSignals: sigs,
				SignalContexts: sigContexts,
			}
			if withRoleMeta {
				item.Provider, item.Model, item.Access = panel.resolveRoleInfo(s.CharterID)
				if _, rc := panel.resolveRole(s.CharterID); rc.Timeout > 0 {
					item.Timeout = rc.Timeout.String()
				}
			}
			out[i] = item
		}
		return out
	}

	matched := append([]string(nil), est.MatchedSignals...)
	if matched == nil {
		matched = []string{}
	}
	var signalContexts []estimator.SignalMatch
	if len(est.SignalContexts) > 0 {
		signalContexts = append([]estimator.SignalMatch(nil), est.SignalContexts...)
	}
	repoCharters := append([]string(nil), panel.repoCharterIDs...)
	if repoCharters == nil {
		repoCharters = []string{}
	}
	adjProv, adjModel, adjAccess := panel.resolveRoleInfo(adjudicatorRoleID)
	var adjTimeout string
	if _, adjCfg := panel.resolveRole(adjudicatorRoleID); adjCfg.Timeout > 0 {
		adjTimeout = adjCfg.Timeout.String()
	}
	adjudicator := &EstimateSelectionJSON{
		CharterID:      adjudicatorRoleID,
		Group:          adjudicatorRoleID,
		Source:         "builtin",
		Reason:         "Stage 4 adjudication and coverage audit",
		MatchedSignals: []string{},
		Provider:       adjProv,
		Model:          adjModel,
		Access:         adjAccess,
		Timeout:        adjTimeout,
	}

	var effTimeout string
	if panel.provCfg.Timeout > 0 {
		effTimeout = panel.provCfg.Timeout.String()
	}
	var warnings []string
	if len(panel.timeoutWarnings) > 0 {
		warnings = append(warnings, panel.timeoutWarnings...)
	}
	if panel.ws != nil && len(panel.ws.Manifest.Warnings) > 0 {
		warnings = append(warnings, panel.ws.Manifest.Warnings...)
	}

	var sectionedJSON *SectionedEstimateJSON
	if panel.sectionedPlan != nil {
		sectionedJSON = buildSectionedEstimateJSON(panel.sectionedPlan)
	}

	var roleModels map[string]string
	if panel.lite {
		defaultModel := panel.provCfg.Model
		addRoleModel := func(roleID string) {
			_, m, _ := panel.resolveRoleInfo(roleID)
			if m != "" && m != defaultModel {
				if roleModels == nil {
					roleModels = make(map[string]string)
				}
				roleModels[roleID] = m
			}
		}
		for _, s := range est.Selected {
			addRoleModel(s.CharterID)
		}
		addRoleModel(adjudicatorRoleID)
	}

	var model string
	if panel.lite {
		model = panel.provCfg.Model
	}

	return EstimateJSON{
		Mode:             string(est.EffectiveMode),
		RecommendedMode:  string(est.RecommendedMode),
		TargetKind:       string(est.TargetKind),
		ResolvedAccess:   resolvedAccess,
		Provider:         panel.aggregateProviderSummary(),
		Model:            model,
		Lite:             panel.lite,
		SkipStage3:       panel.lite,
		RoleModels:       roleModels,
		ScopeTier:        string(est.ScopeTier),
		EffectiveTimeout: effTimeout,
		Warnings:         warnings,
		MaxReviewers:     est.MaxReviewers,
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
		SignalContexts:     signalContexts,
		LoadedRepoCharters: repoCharters,
		Selected:           toSelections(est.Selected, true),
		Skipped:            toSelections(est.Skipped, false),
		Adjudicator:        adjudicator,
		Sectioned:          sectionedJSON,
	}
}

func buildSectionedEstimateJSON(plan *evidence.SectionedPlan) *SectionedEstimateJSON {
	sections := make([]SectionEstimateItemJSON, len(plan.Sections))
	for i, sec := range plan.Sections {
		slices := make([]SectionSliceEstimateJSON, len(sec.Slices))
		for j, sl := range sec.Slices {
			slices[j] = SectionSliceEstimateJSON{
				RelPath:   sl.RelPath,
				StartLine: sl.StartLine,
				EndLine:   sl.EndLine,
			}
		}
		sections[i] = SectionEstimateItemJSON{
			ID:        sec.ID,
			Label:     sec.Label,
			ByteCount: sec.TotalBytes,
			Slices:    slices,
		}
	}
	assignments := make([]SectionAssignmentEstimateJSON, len(plan.Assignments))
	for i, a := range plan.Assignments {
		sids := append([]string(nil), a.SectionIDs...)
		if sids == nil {
			sids = []string{}
		}
		assignments[i] = SectionAssignmentEstimateJSON{
			CharterID:                     a.CharterID,
			SectionIDs:                    sids,
			IncludesCrossSectionSynthesis: a.IncludesCrossSectionSynthesis,
		}
	}
	return &SectionedEstimateJSON{
		SectionCount:           len(plan.Sections),
		SectionMaxBytes:        plan.SectionMaxBytes,
		TotalManuscriptBytes:   plan.TotalManuscriptBytes,
		TotalStage2Invocations: plan.TotalStage2Invocations,
		WorstCaseAttempts:      plan.WorstCaseAttempts,
		TotalPlannedInputBytes: plan.TotalPlannedInputBytes,
		Sections:               sections,
		Assignments:            assignments,
		Guidance:               plan.Guidance,
	}
}
