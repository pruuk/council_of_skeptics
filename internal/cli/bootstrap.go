package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// allowRepoConfigPolicy governs whether loadTwoPhaseConfig may load repo-local
// skeptics.yaml in Phase 2.
type allowRepoConfigPolicy int

const (
	// policyNever forbids loading repo-local skeptics.yaml (used by probe).
	policyNever allowRepoConfigPolicy = iota
	// policyCAROnly permits loading repo-local skeptics.yaml ONLY when trusted
	// layers resolve to CAR mode (used by stage and review).
	policyCAROnly
)

// stageFlags holds shared Stage 1 staging flags for stage and review.
type stageFlags struct {
	mode           string
	targets        stringSliceFlag
	diffSpec       string
	task           string
	taskFile       string
	rules          stringSliceFlag
	repoRoot       string
	maxInlineBytes int64
	keepStage      bool
}

func (sf *stageFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&sf.mode, "mode", "", "Staging mode: bar or car")
	fs.Var(&sf.targets, "target", "Target file or directory to stage (repeatable)")
	fs.StringVar(&sf.diffSpec, "diff", "", "Git diff spec: staged, working, or <ref-or-range>")
	fs.StringVar(&sf.task, "task", "", "Inline task / acceptance criteria text")
	fs.StringVar(&sf.taskFile, "task-file", "", "Path to task / acceptance criteria file")
	fs.Var(&sf.rules, "rules", "Path to rules file to stage (repeatable)")
	fs.StringVar(&sf.repoRoot, "repo", "", "Repository root directory (CAR mode defaults to '.')")
	fs.Int64Var(&sf.maxInlineBytes, "max-inline-bytes", 0, "Maximum inline evidence pack bytes")
	fs.BoolVar(&sf.keepStage, "keep-stage", false, "Keep the staged workspace directory on disk after exit")
}

func (sf *stageFlags) validate(fs *flag.FlagSet) error {
	maxInlineSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-inline-bytes" {
			maxInlineSet = true
		}
	})
	if maxInlineSet && sf.maxInlineBytes <= 0 {
		return fmt.Errorf("%w: --max-inline-bytes must be > 0 (got %d)", secerr.ErrValidation, sf.maxInlineBytes)
	}
	if sf.task != "" && sf.taskFile != "" {
		return fmt.Errorf("%w: --task and --task-file are mutually exclusive", secerr.ErrValidation)
	}
	return nil
}

// stageWorkspace stages an isolated evidence workspace using loaded config and
// returns a cleanup function that closes the workspace (unless --keep-stage is set).
func (sf *stageFlags) stageWorkspace(ctx context.Context, r *Runner, loaded loadedConfig) (*evidence.StagedWorkspace, func(io.Writer), error) {
	stageRepoRoot := loaded.effectiveRepoRoot
	if loaded.effectiveMode == evidence.ModeBAR {
		// In BAR mode, only pass repoRoot if --diff was explicitly requested.
		if strings.TrimSpace(sf.diffSpec) == "" {
			stageRepoRoot = ""
		}
	}

	req := evidence.StageRequest{
		Mode:              loaded.effectiveMode,
		RepoRoot:          stageRepoRoot,
		Targets:           []string(sf.targets),
		DiffSpec:          sf.diffSpec,
		Task:              sf.task,
		TaskFile:          sf.taskFile,
		Rules:             loaded.effectiveRules,
		ExtraExcludeGlobs: loaded.cfg.ExtraExcludeGlobs,
		Caps: evidence.Caps{
			MaxStagedFiles:      loaded.cfg.StagingCaps.MaxStagedFiles,
			MaxFileBytes:        loaded.cfg.StagingCaps.MaxFileBytes,
			MaxDiffBytes:        loaded.cfg.StagingCaps.MaxDiffBytes,
			MaxTotalStagedBytes: loaded.cfg.StagingCaps.MaxTotalStagedBytes,
			MaxInlineBytes:      loaded.cfg.StagingCaps.MaxInlineBytes,
		},
	}

	ws, err := evidence.Stage(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if r.OnWorkspace != nil {
		r.OnWorkspace(ws.Dir)
	}

	cleanup := func(stderr io.Writer) {
		if sf.keepStage {
			return
		}
		if closeErr := ws.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up staged workspace %q: %v\n", ws.Dir, closeErr)
		}
	}
	return ws, cleanup, nil
}

// providerFlags holds shared provider/profile selection flags for probe and review.
type providerFlags struct {
	profile  string
	provider string
	model    string
	timeout  time.Duration
}

func (pf *providerFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&pf.profile, "profile", "", "Named provider profile from config (mutually exclusive with --provider)")
	fs.StringVar(&pf.provider, "provider", "", "Direct provider: claude, ollama, or mock (mutually exclusive with --profile)")
	fs.StringVar(&pf.model, "model", "", "Override provider model")
	fs.DurationVar(&pf.timeout, "timeout", 0, "Override provider timeout (e.g. 30s, 2m)")
}

func (pf *providerFlags) validate(fs *flag.FlagSet) error {
	if pf.profile != "" && pf.provider != "" {
		return fmt.Errorf("%w: --profile and --provider are mutually exclusive", secerr.ErrValidation)
	}

	timeoutSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})
	if timeoutSet && pf.timeout <= 0 {
		return fmt.Errorf("%w: --timeout must be > 0 (got %s)", secerr.ErrValidation, pf.timeout)
	}

	if pf.model != "" {
		if err := config.ValidateModel(pf.model); err != nil {
			return err
		}
	}

	if pf.provider != "" {
		if err := config.ProviderType(pf.provider).Validate(); err != nil {
			return err
		}
	}
	return nil
}

type twoPhaseConfigOptions struct {
	policy         allowRepoConfigPolicy
	configPath     string
	repoRoot       string
	modeFlag       string
	profileName    string
	providerName   string
	modelFlag      string
	timeoutFlag    time.Duration
	maxInlineBytes int64
	rules          []string
}

type loadedConfig struct {
	cfg               config.Config
	effectiveMode     evidence.Mode
	effectiveRepoRoot string
	effectiveRules    []string
	allowRepoConfig   bool
	getenv            func(string) string
}

// loadTwoPhaseConfig performs trusted-first config loading, deriving AllowRepoConfig
// strictly from policy and trusted config layers before optionally loading repo-local
// skeptics.yaml in Phase 2.
func loadTwoPhaseConfig(r *Runner, opts twoPhaseConfigOptions) (loadedConfig, error) {
	cliOverrides := config.CLIOverrides{
		Profile:        opts.profileName,
		Mode:           opts.modeFlag,
		MaxInlineBytes: opts.maxInlineBytes,
		Rules:          opts.rules,
	}
	// When --provider is explicitly passed, do NOT pass Model/Timeout into
	// config.CLIOverrides so config.Load never mutates cfg.Profiles[cfg.DefaultProfile].
	if opts.providerName == "" {
		cliOverrides.Model = opts.modelFlag
		cliOverrides.Timeout = opts.timeoutFlag
	}

	// Phase 1: Load ONLY trusted config layers.
	trustedOpts := r.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: opts.configPath,
		CLI:                cliOverrides,
	})
	trustedCfg, err := config.Load(trustedOpts)
	if err != nil {
		return loadedConfig{}, err
	}

	trustedMode := trustedCfg.DefaultMode
	if trustedMode == "" {
		trustedMode = string(evidence.ModeBAR)
	}
	if err := evidence.Mode(trustedMode).Validate(); err != nil {
		return loadedConfig{}, err
	}

	// AllowRepoConfig is computed strictly from policy + trusted layers.
	allowRepoConfig := opts.policy == policyCAROnly && trustedMode == string(evidence.ModeCAR)
	cfg := trustedCfg
	effectiveRepoRoot := opts.repoRoot
	loadOpts := trustedOpts

	if allowRepoConfig {
		if effectiveRepoRoot == "" {
			effectiveRepoRoot = "."
		}
		loadOpts = r.buildLoadOptions(config.LoadOptions{
			RepoRoot:           effectiveRepoRoot,
			AllowRepoConfig:    true,
			ExplicitConfigPath: opts.configPath,
			CLI:                cliOverrides,
		})
		cfg, err = config.Load(loadOpts)
		if err != nil {
			return loadedConfig{}, err
		}
	}

	effectiveMode := evidence.Mode(cfg.DefaultMode)
	if effectiveMode == "" {
		effectiveMode = evidence.ModeBAR
	}
	if err := effectiveMode.Validate(); err != nil {
		return loadedConfig{}, err
	}

	// Resolve relative cfg.Rules against effectiveRepoRoot ONLY when repo config was
	// allowed AND the effective mode remains CAR (never after a CAR->BAR downgrade).
	effectiveRules := append([]string(nil), cfg.Rules...)
	if allowRepoConfig && effectiveMode == evidence.ModeCAR && len(opts.rules) == 0 && len(effectiveRules) > 0 && effectiveRepoRoot != "" {
		for i, rp := range effectiveRules {
			if !filepath.IsAbs(rp) {
				candidate := filepath.Join(effectiveRepoRoot, rp)
				if _, statErr := os.Stat(candidate); statErr == nil {
					effectiveRules[i] = candidate
				}
			}
		}
	}

	getenv := loadOpts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	return loadedConfig{
		cfg:               cfg,
		effectiveMode:     effectiveMode,
		effectiveRepoRoot: effectiveRepoRoot,
		effectiveRules:    effectiveRules,
		allowRepoConfig:   allowRepoConfig,
		getenv:            getenv,
	}, nil
}

// resolveProviderConfig builds a provider.ProviderConfig from either direct
// --provider flags (using defaults from config.DefaultConfig().Profiles) or a
// resolved profile in cfg.
func resolveProviderConfig(cfg config.Config, pf providerFlags, getenv func(string) string) (provider.ProviderConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	if pf.provider != "" {
		pt := config.ProviderType(pf.provider)
		if err := pt.Validate(); err != nil {
			return provider.ProviderConfig{}, err
		}
		defaults := config.DefaultConfig().Profiles
		provCfg := provider.ProviderConfig{
			Provider: string(pt),
			Model:    pf.model,
			Timeout:  pf.timeout,
		}
		switch pt {
		case config.ProviderClaude:
			provCfg.ClaudeBinary = getenv("SKEPTICS_CLAUDE_BINARY")
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["daytime"].Timeout
			}
		case config.ProviderOllama:
			if provCfg.Model == "" {
				return provider.ProviderConfig{}, fmt.Errorf("%w: --model is required when using --provider ollama", secerr.ErrValidation)
			}
			provCfg.OllamaHost = getenv("OLLAMA_HOST")
			if provCfg.OllamaHost == "" {
				provCfg.OllamaHost = defaults["overnight"].Ollama.Host
			}
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["overnight"].Timeout
			}
		case config.ProviderMock:
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["ci"].Timeout
			}
		}
		return provCfg, nil
	}

	prof, err := cfg.ResolveProfile(pf.profile)
	if err != nil {
		return provider.ProviderConfig{}, err
	}
	return provider.ProviderConfig{
		Provider:     string(prof.Provider),
		Model:        prof.Model,
		Timeout:      prof.Timeout,
		ClaudeBinary: prof.Claude.Binary,
		ClaudeEffort: string(prof.Claude.Effort),
		OllamaHost:   prof.Ollama.Host,
	}, nil
}
