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

	syncStderr := NewSyncWriter(stderr)

	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
		policy:         policyCAROnly,
		modeFallback:   fallbackCAR,
		configPath:     req.ConfigPath,
		repoRoot:       req.RepoRoot,
		modeFlag:       req.Mode,
		maxInlineBytes: req.MaxInlineBytes,
		rules:          req.Rules,
	})
	if err != nil {
		return StageOutput{}, err
	}

	sp := stageParams{
		mode:           req.Mode,
		targets:        req.Targets,
		diffSpec:       req.DiffSpec,
		task:           req.Task,
		taskFile:       req.TaskFile,
		rules:          req.Rules,
		focusPaths:     req.FocusPaths,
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

	return StageOutput{
		Manifest:     ws.Manifest,
		WorkspaceDir: ws.Dir,
	}, nil
}
