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

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// allowRepoConfigPolicy governs whether loadTwoPhaseConfig may load repo-local
// skeptics.yaml in Phase 2.
type allowRepoConfigPolicy int

const (
	// policyNever forbids loading repo-local skeptics.yaml (used by probe).
	policyNever allowRepoConfigPolicy = iota
	// policyCAROnly permits loading repo-local skeptics.yaml ONLY when trusted
	// layers resolve to CAR mode (used by stage, review, and estimate).
	policyCAROnly
)

// modeFallbackPolicy governs how "auto" or empty default_mode resolves per subcommand.
type modeFallbackPolicy int

const (
	// fallbackBAR resolves "auto" or "" to BAR (used by probe).
	fallbackBAR modeFallbackPolicy = iota
	// fallbackCAR resolves "auto" or "" to CAR (used by stage).
	fallbackCAR
	// fallbackEstimate classifies inputs upfront via estimator.ClassifyInputs
	// and resolves "auto" or "" to the Estimator's RecommendedMode (used by review and estimate).
	fallbackEstimate
)

// charterListFlag implements flag.Value for repeatable, comma-separated --charters.
// It trims whitespace around commas and rejects empty tokens ("", "a,,b", "a, ,b").
type charterListFlag []string

func (c *charterListFlag) String() string {
	return strings.Join(*c, ",")
}

func (c *charterListFlag) Set(val string) error {
	parts := strings.Split(val, ",")
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			return fmt.Errorf("--charters must not contain empty tokens")
		}
		*c = append(*c, tok)
	}
	return nil
}

// panelFlags holds shared Estimator/panel override flags for review and estimate.
type panelFlags struct {
	charters     charterListFlag
	maxReviewers int
	accessRaw    string
}

func (plf *panelFlags) register(fs *flag.FlagSet) {
	fs.Var(&plf.charters, "charters", "Comma-separated or repeatable charter IDs to run")
	fs.IntVar(&plf.maxReviewers, "max-reviewers", 0, "Maximum number of reviewers to select (default from config: 6)")
	fs.StringVar(&plf.accessRaw, "access", string(review.AccessAuto), "Workspace access policy: auto, inline, or read-only")
}

func (plf *panelFlags) validate(fs *flag.FlagSet) (bool, review.AccessPolicy, error) {
	var maxReviewersSet, accessSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "max-reviewers":
			maxReviewersSet = true
		case "access":
			accessSet = true
		}
	})
	if maxReviewersSet && plf.maxReviewers <= 0 {
		return false, "", fmt.Errorf("%w: --max-reviewers must be > 0 (got %d)", secerr.ErrValidation, plf.maxReviewers)
	}
	if accessSet && strings.TrimSpace(plf.accessRaw) == "" {
		return false, "", fmt.Errorf("%w: --access must not be empty or whitespace", secerr.ErrValidation)
	}
	accessPolicy, err := review.ParseAccessPolicy(plf.accessRaw)
	if err != nil {
		return false, "", err
	}
	return maxReviewersSet, accessPolicy, nil
}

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
	fs.StringVar(&sf.mode, "mode", "", "Review/staging mode: auto, bar, or car")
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
	modeFallback   modeFallbackPolicy
	configPath     string
	repoRoot       string
	modeFlag       string
	profileName    string
	providerName   string
	modelFlag      string
	timeoutFlag    time.Duration
	maxInlineBytes int64
	maxReviewers   int
	rules          []string
	targets        []string
	diffSpec       string
}

type loadedConfig struct {
	cfg               config.Config
	effectiveMode     evidence.Mode
	recommendedMode   evidence.Mode
	targetKind        charter.TargetKind
	effectiveRepoRoot string
	effectiveRules    []string
	allowRepoConfig   bool
	getenv            func(string) string
}

func resolveModeFallback(raw string, fallback modeFallbackPolicy, recommended evidence.Mode) evidence.Mode {
	if raw == "" || raw == "auto" {
		switch fallback {
		case fallbackBAR:
			return evidence.ModeBAR
		case fallbackCAR:
			return evidence.ModeCAR
		case fallbackEstimate:
			return recommended
		}
	}
	return evidence.Mode(raw)
}

// loadTwoPhaseConfig performs trusted-first config loading, deriving AllowRepoConfig
// strictly from policy and trusted config layers before optionally loading repo-local
// skeptics.yaml in Phase 2.
func loadTwoPhaseConfig(r *Runner, opts twoPhaseConfigOptions) (loadedConfig, error) {
	var (
		targetKind      charter.TargetKind
		recommendedMode evidence.Mode
	)
	if opts.modeFallback == fallbackEstimate {
		cls, err := estimator.ClassifyInputs(opts.targets, opts.diffSpec)
		if err != nil {
			return loadedConfig{}, err
		}
		targetKind = cls.TargetKind
		recommendedMode = cls.RecommendedMode
	}

	cliOverrides := config.CLIOverrides{
		Profile:        opts.profileName,
		Mode:           opts.modeFlag,
		MaxReviewers:   opts.maxReviewers,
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

	trustedMode := resolveModeFallback(trustedCfg.DefaultMode, opts.modeFallback, recommendedMode)
	if err := trustedMode.Validate(); err != nil {
		return loadedConfig{}, err
	}

	// AllowRepoConfig is computed strictly from policy + trusted layers.
	allowRepoConfig := opts.policy == policyCAROnly && trustedMode == evidence.ModeCAR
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

	// Honor Layer 3 CAR->BAR repo downgrade cleanly (without clearing CLI.Mode="auto",
	// so Layer 6 --mode auto still beats Layer 2/4 default_mode: bar).
	var effectiveMode evidence.Mode
	if allowRepoConfig && cfg.RepoDowngradedToBAR && opts.modeFlag != string(evidence.ModeCAR) && cfg.DefaultMode != string(evidence.ModeCAR) {
		effectiveMode = evidence.ModeBAR
	} else {
		effectiveMode = resolveModeFallback(cfg.DefaultMode, opts.modeFallback, recommendedMode)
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
		recommendedMode:   recommendedMode,
		targetKind:        targetKind,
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

type reviewPanelOptions struct {
	configPath      string
	sf              stageFlags
	pf              providerFlags
	charters        []string
	maxReviewers    int
	maxReviewersSet bool
	accessPolicy    review.AccessPolicy
}

type preparedReviewPanel struct {
	loaded           loadedConfig
	provCfg          provider.ProviderConfig
	prov             provider.Provider
	accessPolicy     review.AccessPolicy
	toolPolicy       provider.ToolPolicy
	ws               *evidence.StagedWorkspace
	cleanup          func(io.Writer)
	repoCharterIDs   []string
	estimate         estimator.Result
	selectedCharters []charter.Charter
}

// prepareReviewPanel is the unified setup pipeline shared by `skeptics review`
// and `skeptics estimate`. It validates inputs, provider access policy, repo
// charter trust boundaries, 24 KiB prompt budgets, and explicit --charters
// conflicts strictly BEFORE staging any workspace, then stages evidence and
// executes the deterministic Estimator.
func prepareReviewPanel(ctx context.Context, r *Runner, opts reviewPanelOptions) (*preparedReviewPanel, error) {
	loaded, err := loadTwoPhaseConfig(r, twoPhaseConfigOptions{
		policy:         policyCAROnly,
		modeFallback:   fallbackEstimate,
		configPath:     opts.configPath,
		repoRoot:       opts.sf.repoRoot,
		modeFlag:       opts.sf.mode,
		profileName:    opts.pf.profile,
		providerName:   opts.pf.provider,
		modelFlag:      opts.pf.model,
		timeoutFlag:    opts.pf.timeout,
		maxInlineBytes: opts.sf.maxInlineBytes,
		maxReviewers:   opts.maxReviewers,
		rules:          []string(opts.sf.rules),
		targets:        []string(opts.sf.targets),
		diffSpec:       opts.sf.diffSpec,
	})
	if err != nil {
		return nil, err
	}

	provCfg, err := resolveProviderConfig(loaded.cfg, opts.pf, loaded.getenv)
	if err != nil {
		return nil, err
	}

	// Construct provider upfront with a closure that reads selectedIDs at runtime
	// (never at construction time) so --access validation runs before staging.
	var selectedIDs []string
	if provCfg.Provider == string(config.ProviderMock) && provCfg.Mock == nil {
		provCfg.Mock = defaultReviewMockConfig(func() []string { return selectedIDs })
	}

	prov, err := r.ProviderFactory(provCfg)
	if err != nil {
		return nil, err
	}

	toolPolicy, err := review.ResolveToolPolicy(loaded.effectiveMode, opts.accessPolicy, prov.Capabilities().SupportsReadOnlyTools)
	if err != nil {
		return nil, err
	}

	builtins, err := charter.LoadBuiltins()
	if err != nil {
		return nil, err
	}

	catalog := make([]charter.Charter, 0, len(builtins))
	catalog = append(catalog, builtins...)

	repoCharterIDs := make([]string, 0)
	if loaded.allowRepoConfig && loaded.effectiveMode == evidence.ModeCAR {
		repoCharters, err := charter.LoadRepoCharters(loaded.effectiveRepoRoot, builtins)
		if err != nil {
			return nil, err
		}
		for _, rc := range repoCharters {
			if err := review.ValidateCharterPromptBudget(rc, loaded.effectiveMode); err != nil {
				return nil, err
			}
			repoCharterIDs = append(repoCharterIDs, rc.ID)
		}
		catalog = append(catalog, repoCharters...)
	}

	// Validate explicit --charters and --max-reviewers conflict upfront before staging.
	if len(opts.charters) > 0 {
		explicitSelected, err := charter.SelectForTarget(catalog, string(loaded.effectiveMode), loaded.targetKind, opts.charters)
		if err != nil {
			return nil, err
		}
		if opts.maxReviewersSet && len(explicitSelected) > opts.maxReviewers {
			return nil, fmt.Errorf(
				"%w: --charters selects %d unique charters, exceeding explicit --max-reviewers %d",
				secerr.ErrValidation, len(explicitSelected), opts.maxReviewers,
			)
		}
	}

	ws, cleanup, err := opts.sf.stageWorkspace(ctx, r, loaded)
	if err != nil {
		return nil, err
	}

	estRes, err := estimator.Estimate(estimator.Request{
		Workspace:        ws,
		OriginalTargets:  []string(opts.sf.targets),
		Mode:             loaded.effectiveMode,
		RecommendedMode:  loaded.recommendedMode,
		TargetKind:       loaded.targetKind,
		Catalog:          catalog,
		MaxReviewers:     loaded.cfg.MaxReviewers,
		ExplicitCharters: opts.charters,
	})
	if err != nil {
		_ = ws.Close()
		return nil, err
	}

	byID := make(map[string]charter.Charter, len(catalog))
	for _, c := range catalog {
		byID[c.ID] = c
	}

	selectedCharters := make([]charter.Charter, 0, len(estRes.Selected))
	selectedIDs = make([]string, 0, len(estRes.Selected))
	for _, sel := range estRes.Selected {
		c, ok := byID[sel.CharterID]
		if !ok {
			_ = ws.Close()
			return nil, fmt.Errorf("estimator selected unknown charter %q", sel.CharterID)
		}
		if err := review.ValidateCharterPromptBudget(c, loaded.effectiveMode); err != nil {
			_ = ws.Close()
			return nil, err
		}
		selectedCharters = append(selectedCharters, c)
		selectedIDs = append(selectedIDs, c.ID)
	}

	return &preparedReviewPanel{
		loaded:           loaded,
		provCfg:          provCfg,
		prov:             prov,
		accessPolicy:     opts.accessPolicy,
		toolPolicy:       toolPolicy,
		ws:               ws,
		cleanup:          cleanup,
		repoCharterIDs:   repoCharterIDs,
		estimate:         estRes,
		selectedCharters: selectedCharters,
	}, nil
}

func toEstimateSummary(est estimator.Result) *review.EstimateSummary {
	selected := make([]review.EstimateSelection, len(est.Selected))
	for i, s := range est.Selected {
		sigs := append([]string(nil), s.MatchedSignals...)
		if sigs == nil {
			sigs = []string{}
		}
		selected[i] = review.EstimateSelection{
			CharterID:      s.CharterID,
			Group:          string(s.Group),
			Source:         string(s.Source),
			Reason:         s.Reason,
			MatchedSignals: sigs,
		}
	}
	matched := append([]string(nil), est.MatchedSignals...)
	if matched == nil {
		matched = []string{}
	}
	return &review.EstimateSummary{
		RecommendedMode: string(est.RecommendedMode),
		EffectiveMode:   string(est.EffectiveMode),
		TargetKind:      string(est.TargetKind),
		ScopeTier:       string(est.ScopeTier),
		MaxReviewers:    est.MaxReviewers,
		MatchedSignals:  matched,
		Selected:        selected,
	}
}
