package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func (r *Runner) runStage(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stage", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath     string
		modeFlag       string
		targets        stringSliceFlag
		diffSpec       string
		task           string
		taskFile       string
		rules          stringSliceFlag
		repoRoot       string
		maxInlineBytes int64
		keepStage      bool
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	fs.StringVar(&modeFlag, "mode", "", "Staging mode: bar or car")
	fs.Var(&targets, "target", "Target file or directory to stage (repeatable)")
	fs.StringVar(&diffSpec, "diff", "", "Git diff spec: staged, working, or <ref-or-range>")
	fs.StringVar(&task, "task", "", "Inline task / acceptance criteria text")
	fs.StringVar(&taskFile, "task-file", "", "Path to task / acceptance criteria file")
	fs.Var(&rules, "rules", "Path to rules file to stage (repeatable)")
	fs.StringVar(&repoRoot, "repo", "", "Repository root directory (CAR mode defaults to '.')")
	fs.Int64Var(&maxInlineBytes, "max-inline-bytes", 0, "Maximum inline evidence pack bytes")
	fs.BoolVar(&keepStage, "keep-stage", false, "Keep the staged workspace directory on disk after exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	maxInlineSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-inline-bytes" {
			maxInlineSet = true
		}
	})
	if maxInlineSet && maxInlineBytes <= 0 {
		return fmt.Errorf("%w: --max-inline-bytes must be > 0 (got %d)", secerr.ErrValidation, maxInlineBytes)
	}

	if task != "" && taskFile != "" {
		return fmt.Errorf("%w: --task and --task-file are mutually exclusive", secerr.ErrValidation)
	}

	cliOverrides := config.CLIOverrides{
		Mode:           modeFlag,
		MaxInlineBytes: maxInlineBytes,
		Rules:          []string(rules),
	}

	// Phase 1: Load ONLY trusted config layers to determine the trusted mode
	// before deciding whether repo-local skeptics.yaml may be read.
	trustedOpts := r.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: configPath,
		CLI:                cliOverrides,
	})
	trustedCfg, err := config.Load(trustedOpts)
	if err != nil {
		return err
	}

	trustedMode := trustedCfg.DefaultMode
	if trustedMode == "" {
		trustedMode = string(evidence.ModeBAR)
	}
	if err := evidence.Mode(trustedMode).Validate(); err != nil {
		return err
	}

	// AllowRepoConfig is computed strictly from trusted layers: true ONLY in CAR mode.
	allowRepoConfig := trustedMode == string(evidence.ModeCAR)
	cfg := trustedCfg
	effectiveRepoRoot := repoRoot
	if allowRepoConfig {
		if effectiveRepoRoot == "" {
			effectiveRepoRoot = "."
		}
		fullOpts := r.buildLoadOptions(config.LoadOptions{
			RepoRoot:           effectiveRepoRoot,
			AllowRepoConfig:    true,
			ExplicitConfigPath: configPath,
			CLI:                cliOverrides,
		})
		cfg, err = config.Load(fullOpts)
		if err != nil {
			return err
		}
	}

	effectiveMode := evidence.Mode(cfg.DefaultMode)
	if effectiveMode == "" {
		effectiveMode = evidence.ModeBAR
	}
	if err := effectiveMode.Validate(); err != nil {
		return err
	}

	// Resolve relative rules from repo-local skeptics.yaml against effectiveRepoRoot
	// when CLI --rules were not explicitly provided.
	effectiveRules := append([]string(nil), cfg.Rules...)
	if allowRepoConfig && len(rules) == 0 && len(effectiveRules) > 0 && effectiveRepoRoot != "" {
		for i, rp := range effectiveRules {
			if !filepath.IsAbs(rp) {
				candidate := filepath.Join(effectiveRepoRoot, rp)
				if _, statErr := os.Stat(candidate); statErr == nil {
					effectiveRules[i] = candidate
				}
			}
		}
	}

	stageRepoRoot := effectiveRepoRoot
	if effectiveMode == evidence.ModeBAR {
		// In BAR mode, only pass repoRoot if --diff was explicitly requested.
		if strings.TrimSpace(diffSpec) == "" {
			stageRepoRoot = ""
		}
	}

	req := evidence.StageRequest{
		Mode:              effectiveMode,
		RepoRoot:          stageRepoRoot,
		Targets:           []string(targets),
		DiffSpec:          diffSpec,
		Task:              task,
		TaskFile:          taskFile,
		Rules:             effectiveRules,
		ExtraExcludeGlobs: cfg.ExtraExcludeGlobs,
		Caps: evidence.Caps{
			MaxStagedFiles:      cfg.StagingCaps.MaxStagedFiles,
			MaxFileBytes:        cfg.StagingCaps.MaxFileBytes,
			MaxDiffBytes:        cfg.StagingCaps.MaxDiffBytes,
			MaxTotalStagedBytes: cfg.StagingCaps.MaxTotalStagedBytes,
			MaxInlineBytes:      cfg.StagingCaps.MaxInlineBytes,
		},
	}

	ws, err := evidence.Stage(ctx, req)
	if err != nil {
		return err
	}
	if r.OnWorkspace != nil {
		r.OnWorkspace(ws.Dir)
	}
	if !keepStage {
		defer func() {
			if closeErr := ws.Close(); closeErr != nil {
				fmt.Fprintf(stderr, "skeptics: warning: failed to clean up staged workspace %q: %v\n", ws.Dir, closeErr)
			}
		}()
	}

	writeStageManifest(stdout, ws, keepStage)
	return nil
}

func writeStageManifest(w io.Writer, ws *evidence.StagedWorkspace, keepStage bool) {
	m := ws.Manifest
	fmt.Fprintf(w, "Mode: %s\n", m.Mode)
	if keepStage {
		fmt.Fprintf(w, "Workspace: %s\n", ws.Dir)
	}
	fmt.Fprintf(w, "Total bytes: %d\n", m.TotalBytes)
	fmt.Fprintf(w, "Staged files (%d):\n", len(m.StagedFiles))
	for _, sf := range m.StagedFiles {
		if sf.Redactions > 0 {
			fmt.Fprintf(w, "  - %s (role=%s, bytes=%d, redactions=%d)\n", sf.RelPath, sf.Role, sf.Bytes, sf.Redactions)
		} else {
			fmt.Fprintf(w, "  - %s (role=%s, bytes=%d)\n", sf.RelPath, sf.Role, sf.Bytes)
		}
	}
	if len(m.Excluded) > 0 {
		fmt.Fprintf(w, "Excluded (%d):\n", len(m.Excluded))
		for _, ex := range m.Excluded {
			fmt.Fprintf(w, "  - %s: %s\n", ex.Path, ex.Reason)
		}
	}
	if len(m.Truncations) > 0 {
		fmt.Fprintf(w, "Truncations (%d):\n", len(m.Truncations))
		for _, tr := range m.Truncations {
			fmt.Fprintf(w, "  - %s\n", tr)
		}
	}
}
