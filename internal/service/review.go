package service

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
)

// ReviewRequest configures an end-to-end 5-stage Skeptics' Council review.
type ReviewRequest struct {
	ConfigPath     string
	Mode           string
	Kind           string
	RepoRoot       string
	Targets        []string
	DiffSpec       string
	Rules           []string
	FocusPaths      []string
	ExcludeGlobs    []string
	Task            string
	TaskFile        string // CLI-only; left empty by MCP
	MaxInlineBytes  int64  // CLI-only; left 0 by MCP
	SectionMaxBytes int64
	KeepStage       bool // CLI-only; left false by MCP
	Profile        string
	Provider       string
	Model          string
	Timeout        time.Duration
	MaxRetries     *int
	Charters       []string
	MaxReviewers   *int
	MaxConcurrency *int
	Lite            bool
	AccessPolicy    review.AccessPolicy
	RootPolicy      evidence.RootPolicy
	InitialWarnings []string
	OnProgress      func(review.ProgressEvent)
}

// ReviewOutput holds the completed review result.
type ReviewOutput struct {
	Result review.Result
}

// Review runs the full 5-stage BAR/CAR review pipeline without writing to stdout.
func (s *Service) Review(ctx context.Context, req ReviewRequest, stderr io.Writer) (ReviewOutput, error) {
	if err := validateStageInputs(req.RepoRoot, req.Targets, req.Rules, req.Task, req.TaskFile, req.MaxInlineBytes); err != nil {
		return ReviewOutput{}, err
	}
	if _, err := evidence.ValidateExcludeGlobs(req.ExcludeGlobs); err != nil {
		return ReviewOutput{}, err
	}
	if err := evidence.ValidateSectionMaxBytes(req.SectionMaxBytes); err != nil {
		return ReviewOutput{}, err
	}
	if err := validateNonBlankSlice("charters", req.Charters); err != nil {
		return ReviewOutput{}, err
	}
	if err := validateProviderParams(req.Profile, req.Provider, req.Model, req.Timeout, req.MaxRetries); err != nil {
		return ReviewOutput{}, err
	}
	accessPolicy, err := validatePanelBounds(req.MaxReviewers, req.MaxConcurrency, req.AccessPolicy)
	if err != nil {
		return ReviewOutput{}, err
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
		maxConcurrency:  req.MaxConcurrency,
		sectionMaxBytes: req.SectionMaxBytes,
		lite:            req.Lite,
		accessPolicy:    accessPolicy,
		initialWarnings: req.InitialWarnings,
		stderr:          syncStderr,
	})
	if err != nil {
		return ReviewOutput{}, err
	}
	defer panel.cleanup(syncStderr)

	if req.KeepStage {
		fmt.Fprintf(syncStderr, "skeptics: kept staged workspace: %s\n", panel.ws.Dir)
	}

	if req.OnProgress != nil {
		req.OnProgress(review.ProgressEvent{
			Stage:   "stage1",
			Message: fmt.Sprintf("Staged workspace and selected %d reviewers", len(panel.selectedCharters)),
		})
	}

	maxRepairRetries := panel.loaded.cfg.MaxRepairRetries
	res, err := review.Run(ctx, review.Request{
		Mode:             panel.loaded.effectiveMode,
		TargetKind:       panel.loaded.targetKind,
		AccessPolicy:     panel.accessPolicy,
		TargetSummary:    buildTargetSummary(req.Targets, req.DiffSpec),
		Workspace:        panel.ws,
		Provider:         panel.prov,
		Model:            panel.provCfg.Model,
		Timeout:          panel.provCfg.Timeout,
		RoleProviders:    panel.roleProviders,
		Charters:         panel.selectedCharters,
		Estimate:         toEstimateSummary(panel),
		SectionedPlan:    panel.sectionedPlan,
		MaxConcurrency:   panel.maxConcurrency,
		MaxRepairRetries: &maxRepairRetries,
		Lite:             panel.lite,
		InitialWarnings:  panel.timeoutWarnings,
		Stderr:           syncStderr,
		OnProgress:       req.OnProgress,
	})
	if err != nil {
		return ReviewOutput{}, err
	}

	return ReviewOutput{Result: res}, nil
}
