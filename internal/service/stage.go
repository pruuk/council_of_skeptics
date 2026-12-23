package service

import (
	"context"
	"io"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
)

// StageRequest configures an isolated evidence workspace staging run.
type StageRequest struct {
	ConfigPath     string
	Mode           string
	RepoRoot       string
	Targets        []string
	DiffSpec       string
	Rules          []string
	FocusPaths     []string
	ExcludeGlobs   []string
	Task           string
	TaskFile       string
	MaxInlineBytes int64
	KeepStage      bool
	RootPolicy     evidence.RootPolicy
}

// StageOutput captures the staged manifest and workspace directory path.
type StageOutput struct {
	Manifest     evidence.Manifest
	WorkspaceDir string
}

// Stage constructs an isolated, read-only evidence workspace, captures its
// manifest and directory path, and cleans up the workspace unless KeepStage is true.
func (s *Service) Stage(ctx context.Context, req StageRequest, stderr io.Writer) (StageOutput, error) {
	if err := validateStageInputs(req.RepoRoot, req.Targets, req.Rules, req.Task, req.TaskFile, req.MaxInlineBytes); err != nil {
		return StageOutput{}, err
	}
	if _, err := evidence.ValidateExcludeGlobs(req.ExcludeGlobs); err != nil {
		return StageOutput{}, err
	}

	syncStderr := NewSyncWriter(stderr)

	targets, rules := req.Targets, req.Rules
	var pathFallbackWarnings []string
	if req.RepoRoot != "" {
		targets, rules, pathFallbackWarnings = resolveRepoRelativeStagePaths(req.RepoRoot, targets, rules)
	}

	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
		policy:         policyCAROnly,
		modeFallback:   fallbackCAR,
		configPath:     req.ConfigPath,
		repoRoot:       req.RepoRoot,
		modeFlag:       req.Mode,
		maxInlineBytes: req.MaxInlineBytes,
		rules:          rules,
	})
	if err != nil {
		return StageOutput{}, err
	}

	sp := stageParams{
		mode:           req.Mode,
		targets:        targets,
		diffSpec:       req.DiffSpec,
		task:           req.Task,
		taskFile:       req.TaskFile,
		rules:          rules,
		focusPaths:     req.FocusPaths,
		excludeGlobs:   req.ExcludeGlobs,
		repoRoot:       req.RepoRoot,
		maxInlineBytes: req.MaxInlineBytes,
		keepStage:      req.KeepStage,
		rootPolicy:     req.RootPolicy,
	}

	ws, cleanup, err := stageWorkspace(ctx, s, sp, loaded)
	if err != nil {
		return StageOutput{}, err
	}
	defer cleanup(syncStderr)

	manifest := ws.Manifest
	if len(pathFallbackWarnings) > 0 {
		manifest.Warnings = append(append([]string(nil), pathFallbackWarnings...), manifest.Warnings...)
	}

	return StageOutput{
		Manifest:     manifest,
		WorkspaceDir: ws.Dir,
	}, nil
}
