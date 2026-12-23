package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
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

const adjudicatorRoleID = "adjudicator"

// RecommendedTimeoutForProviderScope returns the recommended per-provider-call
// timeout floor for a provider and detected Estimator scope tier.
func RecommendedTimeoutForProviderScope(providerName string, tier estimator.ScopeTier) time.Duration {
	if providerName == string(config.ProviderAgy) {
		switch tier {
		case estimator.ScopeSmall:
			return config.DefaultProfiles()["agy"].Timeout
		case estimator.ScopeStandard:
			return 8 * time.Minute
		case estimator.ScopeLarge:
			return 12 * time.Minute
		default:
			return 8 * time.Minute
		}
	}
	switch tier {
	case estimator.ScopeSmall:
		return 3 * time.Minute
	case estimator.ScopeStandard:
		return 5 * time.Minute
	case estimator.ScopeLarge:
		return 10 * time.Minute
	default:
		return 5 * time.Minute
	}
}

// ResolveEffectiveTimeout resolves the effective per-provider-call timeout for a
// provider and scope tier, plus an optional warning when an explicitly pinned
// timeout is below the recommended floor.
//
// Rules:
//   - providerName == "mock" never scales and never warns.
//   - When explicit is false, returns max(base, RecommendedTimeoutForProviderScope(providerName, tier)) with no warning.
//   - When explicit is true, never bumps base; returns a warning iff base > 0 && base < recommended.
func ResolveEffectiveTimeout(base time.Duration, providerName string, explicit bool, tier estimator.ScopeTier) (time.Duration, string) {
	if providerName == string(config.ProviderMock) {
		return base, ""
	}
	recommended := RecommendedTimeoutForProviderScope(providerName, tier)
	if !explicit {
		if base < recommended {
			return recommended, ""
		}
		return base, ""
	}
	if base > 0 && base < recommended {
		if providerName != "" {
			return base, fmt.Sprintf("explicit timeout %s is below recommended %s for %s scope (%s); consider raising --timeout / timeout", base, recommended, tier, providerName)
		}
		return base, fmt.Sprintf("explicit timeout %s is below recommended %s for %s scope; consider raising --timeout / timeout", base, recommended, tier)
	}
	return base, ""
}

// ResolveStage4Timeouts resolves the initial and repair per-call timeouts for
// Stage 4 adjudication.
//
// Rules:
//   - providerName == "mock" or base <= 0: returns (base, base) unchanged.
//   - repair is always base (never inflated by 1.5x).
//   - When explicit is true: honors the pinned timeout and returns (base, base).
//   - When explicit is false: scales initial by 1.5x, clamped to config.MaxTimeout.
func ResolveStage4Timeouts(base time.Duration, providerName string, explicit bool) (initial, repair time.Duration) {
	if providerName == string(config.ProviderMock) || base <= 0 {
		return base, base
	}
	repair = base
	if explicit {
		return base, repair
	}
	initial = base + base/2
	if initial > config.MaxTimeout {
		initial = config.MaxTimeout
	}
	return initial, repair
}

func newRetryObserver(w io.Writer, roleName, provName string) provider.RetryObserver {
	if w == nil {
		return nil
	}
	return func(attempt, maxRetries int, delay time.Duration, err error) {
		var b strings.Builder
		fmt.Fprintf(&b, "[skeptics] stage=retry")
		if roleName != "" {
			fmt.Fprintf(&b, " role=%s", roleName)
		}
		if provName != "" {
			fmt.Fprintf(&b, " provider=%s", provName)
		}
		fmt.Fprintf(&b, " attempt=%d/%d delay=%s", attempt, maxRetries, delay.Round(time.Millisecond))
		if err != nil {
			fmt.Fprintf(&b, " error=%q", err.Error())
		}
		b.WriteByte('\n')
		_, _ = io.WriteString(w, b.String())
	}
}

func wrapWithRetry(inner provider.Provider, cfg config.RetryConfig, stderr io.Writer, roleName string) (provider.Provider, error) {
	return provider.NewRetryProvider(inner, provider.RetryConfig{
		MaxRetries:     cfg.MaxRetries,
		InitialBackoff: cfg.InitialBackoff,
		MaxBackoff:     cfg.MaxBackoff,
		OnRetry:        newRetryObserver(stderr, roleName, inner.Name()),
	})
}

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

// modeFallbackPolicy governs how "auto" or empty default_mode resolves per operation.
type modeFallbackPolicy int

const (
	// fallbackBAR resolves "auto" or "" to BAR (used by probe).
	fallbackBAR modeFallbackPolicy = iota
	// fallbackCAR resolves "auto" or "" to CAR (used by stage).
	fallbackCAR
	// fallbackEstimate classifies inputs upfront via estimator.ClassifyInputsWithRepo
	// and resolves "auto" or "" to the Estimator's RecommendedMode (used by review and estimate).
	fallbackEstimate
)

type stageParams struct {
	mode           string
	targets        []string
	diffSpec       string
	task           string
	taskFile       string
	rules          []string
	focusPaths     []string
	excludeGlobs   []string
	repoRoot       string
	maxInlineBytes int64
	keepStage      bool
	rootPolicy     evidence.RootPolicy
}

type providerParams struct {
	profile    string
	provider   string
	model      string
	timeout    time.Duration
	maxRetries *int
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
	maxConcurrency int
	maxRetries     *int
	rules          []string
	targets        []string
	diffSpec       string
	kind           string
	lite           bool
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
func loadTwoPhaseConfig(s *Service, opts twoPhaseConfigOptions) (loadedConfig, error) {
	var (
		targetKind      charter.TargetKind
		recommendedMode evidence.Mode
	)
	if opts.modeFallback == fallbackEstimate {
		cls, err := estimator.ClassifyInputsWithKind(opts.targets, opts.diffSpec, opts.repoRoot, opts.kind)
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
		MaxConcurrency: opts.maxConcurrency,
		MaxRetries:     opts.maxRetries,
		MaxInlineBytes: opts.maxInlineBytes,
		Rules:          opts.rules,
	}
	// When provider is explicitly passed, do NOT pass Model/Timeout into
	// config.CLIOverrides so config.Load never mutates cfg.Profiles[cfg.DefaultProfile].
	// In lite mode, set PreserveRoleModelPins so p.Model still populates before
	// cfg.Validate() (e.g. modelless Ollama profiles) while keeping per-role model pins intact.
	if opts.providerName == "" {
		cliOverrides.Model = opts.modelFlag
		cliOverrides.PreserveRoleModelPins = opts.lite
		cliOverrides.Timeout = opts.timeoutFlag
	}

	// Phase 1: Load ONLY trusted config layers.
	trustedOpts := s.buildLoadOptions(config.LoadOptions{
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
		loadOpts = s.buildLoadOptions(config.LoadOptions{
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
	// For TargetCopy, skip auto-injecting engineering cfg.Rules from repo/user/global
	// config when the caller passed no explicit opts.rules so engineering rules are
	// never framed as a story bible / style guide; explicit opts.rules still apply.
	var effectiveRules []string
	if targetKind == charter.TargetCopy && len(opts.rules) == 0 {
		effectiveRules = nil
	} else {
		effectiveRules = append([]string(nil), cfg.Rules...)
	}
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

func resolveEffectiveExcludeGlobs(mode evidence.Mode, configGlobs, callGlobs []string) ([]string, error) {
	validatedCall, err := evidence.ValidateExcludeGlobs(callGlobs)
	if err != nil {
		return nil, err
	}
	if mode == evidence.ModeBAR {
		if len(validatedCall) > 0 {
			return nil, fmt.Errorf("%w: exclude_globs is only valid in CAR mode", secerr.ErrValidation)
		}
		// Inherited valid config/repo extra_exclude_globs are safely ignored in BAR mode.
		return nil, nil
	}
	return evidence.MergeExcludeGlobs(configGlobs, validatedCall)
}

// stageWorkspace stages an isolated evidence workspace using loaded config and
// returns a cleanup function that closes the workspace (unless keepStage is set).
func stageWorkspace(ctx context.Context, s *Service, sp stageParams, loaded loadedConfig) (*evidence.StagedWorkspace, func(io.Writer), error) {
	effectiveExcludeGlobs, err := resolveEffectiveExcludeGlobs(loaded.effectiveMode, loaded.cfg.ExtraExcludeGlobs, sp.excludeGlobs)
	if err != nil {
		return nil, nil, err
	}

	stageRepoRoot := loaded.effectiveRepoRoot
	if loaded.effectiveMode == evidence.ModeBAR {
		// In BAR mode, only pass repoRoot if diff was explicitly requested.
		if strings.TrimSpace(sp.diffSpec) == "" {
			stageRepoRoot = ""
		}
	}

	caps := evidence.Caps{
		MaxStagedFiles:      loaded.cfg.StagingCaps.MaxStagedFiles,
		MaxFileBytes:        loaded.cfg.StagingCaps.MaxFileBytes,
		MaxDiffBytes:        loaded.cfg.StagingCaps.MaxDiffBytes,
		MaxTotalStagedBytes: loaded.cfg.StagingCaps.MaxTotalStagedBytes,
		MaxInlineBytes:      loaded.cfg.StagingCaps.MaxInlineBytes,
	}
	if loaded.targetKind == charter.TargetCopy {
		caps.TargetMaxFileBytes = evidence.MaxManuscriptBytes
	}

	req := evidence.StageRequest{
		Mode:              loaded.effectiveMode,
		RepoRoot:          stageRepoRoot,
		Targets:           sp.targets,
		DiffSpec:          sp.diffSpec,
		Task:              sp.task,
		TaskFile:          sp.taskFile,
		Rules:             loaded.effectiveRules,
		FocusPaths:        sp.focusPaths,
		ExtraExcludeGlobs: effectiveExcludeGlobs,
		RootPolicy:        sp.rootPolicy,
		Caps:              caps,
	}

	ws, err := evidence.Stage(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	s.notifyWorkspace(ws.Dir)

	cleanup := func(stderr io.Writer) {
		if sp.keepStage {
			return
		}
		if closeErr := ws.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up staged workspace %q: %v\n", ws.Dir, closeErr)
		}
	}
	return ws, cleanup, nil
}

// profileToProviderConfig maps a resolved config.Profile (parent or role override)
// into a provider.ProviderConfig.
func profileToProviderConfig(p config.Profile) provider.ProviderConfig {
	pc := provider.ProviderConfig{
		Provider:     string(p.Provider),
		Model:        p.Model,
		Timeout:      p.Timeout,
		ClaudeBinary: p.Claude.Binary,
		ClaudeEffort: string(p.Claude.Effort),
		GeminiBinary: p.Gemini.Binary,
		AgyBinary:    p.Agy.Binary,
		OllamaHost:   p.Ollama.Host,
	}
	if p.Provider == config.ProviderCLI {
		pc.CLI = &provider.CustomCLIConfig{
			Binary:                p.CLI.Binary,
			Args:                  append([]string(nil), p.CLI.Args...),
			ModelFlag:             p.CLI.ModelFlag,
			Model:                 p.Model,
			OutputFormat:          p.CLI.OutputFormat,
			EnvelopeField:         p.CLI.EnvelopeField,
			SupportsReadOnlyTools: p.CLI.SupportsReadOnlyTools,
			EnvAllowlist:          append([]string(nil), p.CLI.EnvAllowlist...),
			DefaultTimeout:        p.Timeout,
		}
	}
	return pc
}

// resolveProviderConfig builds a provider.ProviderConfig from either direct
// provider params (using defaults from config.DefaultConfig().Profiles) or a
// resolved profile in cfg.
func resolveProviderConfig(cfg config.Config, pp providerParams, lite bool, getenv func(string) string) (provider.ProviderConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	if pp.provider != "" {
		pt := config.ProviderType(pp.provider)
		if pt == config.ProviderCLI {
			return provider.ProviderConfig{}, fmt.Errorf("%w: provider \"cli\" is not supported directly; define a provider: cli profile in trusted config.yaml and select it via profile", secerr.ErrValidation)
		}
		if err := pt.Validate(); err != nil {
			return provider.ProviderConfig{}, err
		}
		resolvedModel := config.Profile{Provider: pt}.ResolveEffectiveModel("", lite, pt, pp.model)
		defaults := config.DefaultProfiles()
		provCfg := provider.ProviderConfig{
			Provider: string(pt),
			Model:    resolvedModel,
			Timeout:  pp.timeout,
		}
		switch pt {
		case config.ProviderClaude:
			provCfg.ClaudeBinary = getenv("SKEPTICS_CLAUDE_BINARY")
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["daytime"].Timeout
			}
		case config.ProviderGemini:
			provCfg.GeminiBinary = getenv("SKEPTICS_GEMINI_BINARY")
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["gemini"].Timeout
			}
		case config.ProviderAgy:
			provCfg.AgyBinary = getenv("SKEPTICS_AGY_BINARY")
			if provCfg.Timeout == 0 {
				provCfg.Timeout = defaults["agy"].Timeout
			}
		case config.ProviderOllama:
			if provCfg.Model == "" {
				return provider.ProviderConfig{}, fmt.Errorf("%w: model is required when using provider ollama", secerr.ErrValidation)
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

	prof, err := cfg.ResolveProfile(pp.profile)
	if err != nil {
		return provider.ProviderConfig{}, err
	}
	prof.Model = prof.ResolveEffectiveModel("", lite, "", pp.model)
	return profileToProviderConfig(prof), nil
}

type reviewPanelOptions struct {
	configPath      string
	kind            string
	sp              stageParams
	pp              providerParams
	charters        []string
	maxReviewers    *int
	maxConcurrency  *int
	sectionMaxBytes int64
	lite            bool
	accessPolicy    review.AccessPolicy
	initialWarnings []string
	stderr          io.Writer
}

func resolveRepoRelativeStagePaths(repoRoot string, targets, rules []string) (resolvedTargets, resolvedRules, warnings []string) {
	if len(targets) > 0 {
		resolvedTargets = make([]string, len(targets))
		for i, t := range targets {
			resolved, usedFallback := evidence.ResolveRepoRelativePath(repoRoot, t)
			resolvedTargets[i] = resolved
			if usedFallback {
				warnings = append(warnings, evidence.FormatCWDFallbackWarning(fmt.Sprintf("targets[%d]", i), t, repoRoot))
			}
		}
	}
	if len(rules) > 0 {
		resolvedRules = make([]string, len(rules))
		for i, r := range rules {
			resolved, usedFallback := evidence.ResolveRepoRelativePath(repoRoot, r)
			resolvedRules[i] = resolved
			if usedFallback {
				warnings = append(warnings, evidence.FormatCWDFallbackWarning(fmt.Sprintf("rules[%d]", i), r, repoRoot))
			}
		}
	}
	return resolvedTargets, resolvedRules, warnings
}

type preparedReviewPanel struct {
	loaded           loadedConfig
	provCfg          provider.ProviderConfig
	prov             provider.Provider
	roleConfigs      map[string]provider.ProviderConfig
	roleProviders    map[string]review.RoleProvider
	timeoutWarnings  []string
	maxConcurrency   int
	lite             bool
	accessPolicy     review.AccessPolicy
	toolPolicy       provider.ToolPolicy
	ws               *evidence.StagedWorkspace
	cleanup          func(io.Writer)
	repoCharterIDs   []string
	estimate         estimator.Result
	selectedCharters []charter.Charter
	sectionedPlan    *evidence.SectionedPlan
}

func (p *preparedReviewPanel) resolveRole(roleID string) (provider.Provider, provider.ProviderConfig) {
	if rp, ok := p.roleProviders[roleID]; ok && rp.Provider != nil {
		return rp.Provider, p.roleConfigs[roleID]
	}
	return p.prov, p.provCfg
}

func (p *preparedReviewPanel) resolveRoleInfo(roleID string) (provName, model, access string) {
	prov, cfg := p.resolveRole(roleID)
	provName = prov.Name()
	if provName == "" {
		provName = cfg.Provider
	}
	model = cfg.Model
	if p.sectionedPlan != nil {
		return provName, model, "inline"
	}
	tp, _ := review.ResolveToolPolicy(p.loaded.effectiveMode, p.accessPolicy, prov.Capabilities().SupportsReadOnlyTools)
	if tp == provider.ToolPolicyReadOnly {
		access = "read-only"
	} else {
		access = "inline"
	}
	return provName, model, access
}

func (p *preparedReviewPanel) aggregateProviderSummary() string {
	seen := make(map[string]struct{})
	names := make([]string, 0, len(p.estimate.Selected)+1)
	addRole := func(roleID string) {
		name, _, _ := p.resolveRoleInfo(roleID)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	for _, s := range p.estimate.Selected {
		addRole(s.CharterID)
	}
	addRole(adjudicatorRoleID)
	sort.Strings(names)
	switch len(names) {
	case 0:
		return p.prov.Name()
	case 1:
		return names[0]
	default:
		return fmt.Sprintf("mixed (%s)", strings.Join(names, ", "))
	}
}

func (p *preparedReviewPanel) resolvedAccessSummary() string {
	var hasReadOnly, hasInline bool
	checkRole := func(roleID string) {
		_, _, access := p.resolveRoleInfo(roleID)
		if access == "read-only" {
			hasReadOnly = true
		} else {
			hasInline = true
		}
	}
	for _, s := range p.estimate.Selected {
		checkRole(s.CharterID)
	}
	checkRole(adjudicatorRoleID)
	if hasReadOnly && hasInline {
		return "mixed"
	}
	if hasReadOnly {
		return "read-only"
	}
	return "inline"
}

// prepareReviewPanel is the unified setup pipeline shared by Review and Estimate.
// It validates inputs, provider access policy, repo charter trust boundaries,
// 24 KiB prompt budgets, and explicit charters conflicts strictly BEFORE staging
// any workspace, then stages evidence and executes the deterministic Estimator.
func prepareReviewPanel(ctx context.Context, s *Service, opts reviewPanelOptions) (*preparedReviewPanel, error) {
	sectionMaxBytes := opts.sectionMaxBytes
	if err := evidence.ValidateSectionMaxBytes(sectionMaxBytes); err != nil {
		return nil, err
	}

	var pathFallbackWarnings []string
	if opts.sp.repoRoot != "" {
		opts.sp.targets, opts.sp.rules, pathFallbackWarnings = resolveRepoRelativeStagePaths(opts.sp.repoRoot, opts.sp.targets, opts.sp.rules)
	}

	var maxReviewersVal, maxConcurrencyVal int
	if opts.maxReviewers != nil {
		maxReviewersVal = *opts.maxReviewers
	}
	if opts.maxConcurrency != nil {
		maxConcurrencyVal = *opts.maxConcurrency
	}

	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
		policy:         policyCAROnly,
		modeFallback:   fallbackEstimate,
		configPath:     opts.configPath,
		repoRoot:       opts.sp.repoRoot,
		modeFlag:       opts.sp.mode,
		profileName:    opts.pp.profile,
		providerName:   opts.pp.provider,
		modelFlag:      opts.pp.model,
		timeoutFlag:    opts.pp.timeout,
		maxInlineBytes: opts.sp.maxInlineBytes,
		maxReviewers:   maxReviewersVal,
		maxConcurrency: maxConcurrencyVal,
		maxRetries:     opts.pp.maxRetries,
		rules:          opts.sp.rules,
		targets:        opts.sp.targets,
		diffSpec:       opts.sp.diffSpec,
		kind:           opts.kind,
		lite:           opts.lite,
	})
	if err != nil {
		return nil, err
	}
	if sectionMaxBytes > 0 && loaded.targetKind != charter.TargetCopy {
		return nil, fmt.Errorf(
			"%w: section_bytes is only supported for target kind %q (resolved kind %q)",
			secerr.ErrValidation, charter.TargetCopy, loaded.targetKind,
		)
	}

	provCfg, err := resolveProviderConfig(loaded.cfg, opts.pp, opts.lite, loaded.getenv)
	if err != nil {
		return nil, err
	}

	// Construct default and role providers upfront with a closure that reads
	// selectedIDs at runtime (never at construction time) so pre-staging
	// access validation runs before staging.
	var selectedIDs []string
	selectedIDsFn := func() []string { return selectedIDs }
	attachReviewMock := func(pc *provider.ProviderConfig) {
		if pc.Provider == string(config.ProviderMock) && pc.Mock == nil {
			pc.Mock = DefaultReviewMockConfig(selectedIDsFn)
		}
	}

	factory := s.providerFactory()
	attachReviewMock(&provCfg)
	rawProv, err := factory(provCfg)
	if err != nil {
		return nil, err
	}
	prov, err := wrapWithRetry(rawProv, loaded.cfg.Retry, opts.stderr, "default")
	if err != nil {
		return nil, err
	}

	var roleConfigs map[string]provider.ProviderConfig
	var roleProviders map[string]review.RoleProvider
	var roleTimeoutExplicit map[string]bool
	var roleNames []string
	provTimeoutExplicit := opts.pp.timeout != 0
	if opts.pp.provider == "" {
		prof, err := loaded.cfg.ResolveProfile(opts.pp.profile)
		if err != nil {
			return nil, err
		}
		provTimeoutExplicit = prof.TimeoutExplicitlySet()
		if len(prof.Roles) > 0 {
			roleConfigs = make(map[string]provider.ProviderConfig, len(prof.Roles))
			roleProviders = make(map[string]review.RoleProvider, len(prof.Roles))
			roleTimeoutExplicit = make(map[string]bool, len(prof.Roles))
			roleNames = make([]string, 0, len(prof.Roles))
			for rn := range prof.Roles {
				roleNames = append(roleNames, rn)
			}
			sort.Strings(roleNames)
			for _, rn := range roleNames {
				resolvedRoleProf := prof.ResolveRole(rn)
				resolvedRoleProf.Model = prof.ResolveEffectiveModel(rn, opts.lite, config.ProviderType(opts.pp.provider), opts.pp.model)
				roleTimeoutExplicit[rn] = resolvedRoleProf.TimeoutExplicitlySet()
				rc := profileToProviderConfig(resolvedRoleProf)
				attachReviewMock(&rc)
				rawRP, err := factory(rc)
				if err != nil {
					return nil, err
				}
				rp, err := wrapWithRetry(rawRP, loaded.cfg.Retry, opts.stderr, rn)
				if err != nil {
					return nil, err
				}
				roleConfigs[rn] = rc
				roleProviders[rn] = review.RoleProvider{
					Provider: rp,
					Model:    rc.Model,
					Timeout:  rc.Timeout,
				}
			}
		}
	}

	resolveRole := func(roleID string) (provider.Provider, provider.ProviderConfig) {
		if rp, ok := roleProviders[roleID]; ok && rp.Provider != nil {
			return rp.Provider, roleConfigs[roleID]
		}
		return prov, provCfg
	}

	// Point 1 (pre-staging): validate default provider and adjudicator role.
	toolPolicy, err := review.ResolveToolPolicy(loaded.effectiveMode, opts.accessPolicy, prov.Capabilities().SupportsReadOnlyTools)
	if err != nil {
		return nil, err
	}
	adjProv, _ := resolveRole(adjudicatorRoleID)
	if _, err := review.ResolveToolPolicy(loaded.effectiveMode, opts.accessPolicy, adjProv.Capabilities().SupportsReadOnlyTools); err != nil {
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
			if err := review.ValidateCharterPromptBudget(rc, loaded.effectiveMode, rc.Targets); err != nil {
				return nil, err
			}
			repoCharterIDs = append(repoCharterIDs, rc.ID)
		}
		catalog = append(catalog, repoCharters...)
	}

	// Validate explicit charters, max_reviewers conflict, and Point 1
	// per-role access read-only for explicit charters strictly before staging.
	var explicitSelectedCount int
	if len(opts.charters) > 0 {
		explicitSelected, err := charter.SelectForTarget(catalog, string(loaded.effectiveMode), loaded.targetKind, opts.charters)
		if err != nil {
			return nil, err
		}
		explicitSelectedCount = len(explicitSelected)
		if opts.maxReviewers != nil && len(explicitSelected) > *opts.maxReviewers {
			return nil, fmt.Errorf(
				"%w: charters selects %d unique charters, exceeding explicit max_reviewers %d",
				secerr.ErrValidation, len(explicitSelected), *opts.maxReviewers,
			)
		}
		for _, ec := range explicitSelected {
			rp, _ := resolveRole(ec.ID)
			if _, err := review.ResolveToolPolicy(loaded.effectiveMode, opts.accessPolicy, rp.Capabilities().SupportsReadOnlyTools); err != nil {
				return nil, err
			}
		}
	}

	effectiveMaxReviewers := loaded.cfg.MaxReviewers
	if opts.lite {
		switch {
		case opts.maxReviewers != nil:
			effectiveMaxReviewers = *opts.maxReviewers
		case len(opts.charters) > 0:
			effectiveMaxReviewers = explicitSelectedCount
		default:
			effectiveMaxReviewers = min(loaded.cfg.MaxReviewers, config.DefaultLiteMaxReviewers)
		}
	}

	ws, cleanup, err := stageWorkspace(ctx, s, opts.sp, loaded)
	if err != nil {
		return nil, err
	}

	estRes, err := estimator.Estimate(estimator.Request{
		Workspace:        ws,
		OriginalTargets:  opts.sp.targets,
		RepoRoot:         loaded.effectiveRepoRoot,
		Mode:             loaded.effectiveMode,
		RecommendedMode:  loaded.recommendedMode,
		TargetKind:       loaded.targetKind,
		Catalog:          catalog,
		MaxReviewers:     effectiveMaxReviewers,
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
		if err := review.ValidateCharterPromptBudget(c, loaded.effectiveMode, loaded.targetKind); err != nil {
			_ = ws.Close()
			return nil, err
		}
		// Point 2 (post-estimate): validate dynamically selected charter role
		// providers against access read-only, closing ws directly even if keepStage.
		rp, _ := resolveRole(c.ID)
		if _, err := review.ResolveToolPolicy(loaded.effectiveMode, opts.accessPolicy, rp.Capabilities().SupportsReadOnlyTools); err != nil {
			_ = ws.Close()
			return nil, err
		}
		selectedCharters = append(selectedCharters, c)
		selectedIDs = append(selectedIDs, c.ID)
	}

	// Post-estimate scope-aware timeout resolution for default provider and all role overrides.
	var timeoutWarnings []string
	seenWarnings := make(map[string]struct{})
	addTimeoutWarning := func(w string) {
		if w == "" {
			return
		}
		if _, dup := seenWarnings[w]; dup {
			return
		}
		seenWarnings[w] = struct{}{}
		timeoutWarnings = append(timeoutWarnings, w)
	}
	for _, w := range opts.initialWarnings {
		addTimeoutWarning(w)
	}
	for _, w := range pathFallbackWarnings {
		addTimeoutWarning(w)
	}

	// Per-request InvokeRequest.Timeout (populated from panel.provCfg.Timeout and
	// panel.roleProviders[rn].Timeout) is authoritative for every Stage 2/3/4 call.
	effDefaultTimeout, defaultWarn := ResolveEffectiveTimeout(provCfg.Timeout, provCfg.Provider, provTimeoutExplicit, estRes.ScopeTier)
	provCfg.Timeout = effDefaultTimeout
	addTimeoutWarning(defaultWarn)

	roleWarnByName := make(map[string]string, len(roleNames))
	for _, rn := range roleNames {
		rc := roleConfigs[rn]
		effRoleTimeout, rw := ResolveEffectiveTimeout(rc.Timeout, rc.Provider, roleTimeoutExplicit[rn], estRes.ScopeTier)
		rc.Timeout = effRoleTimeout
		roleConfigs[rn] = rc
		rp := roleProviders[rn]
		rp.Timeout = effRoleTimeout
		roleProviders[rn] = rp
		if rw != "" {
			roleWarnByName[rn] = rw
		}
	}
	for _, c := range selectedCharters {
		if rw, ok := roleWarnByName[c.ID]; ok {
			addTimeoutWarning(rw)
		}
	}
	if rw, ok := roleWarnByName[adjudicatorRoleID]; ok {
		addTimeoutWarning(rw)
	}

	// Stage 4 adjudicator timeout budget: scale unpinned non-mock initial timeout
	// by 1.5x (clamped to config.MaxTimeout) while keeping RepairTimeout un-inflated.
	if adjRP, ok := roleProviders[adjudicatorRoleID]; ok && adjRP.Provider != nil {
		adjCfg := roleConfigs[adjudicatorRoleID]
		adjInitial, adjRepair := ResolveStage4Timeouts(adjCfg.Timeout, adjCfg.Provider, roleTimeoutExplicit[adjudicatorRoleID])
		adjCfg.Timeout = adjInitial
		roleConfigs[adjudicatorRoleID] = adjCfg
		adjRP.Timeout = adjInitial
		adjRP.RepairTimeout = adjRepair
		roleProviders[adjudicatorRoleID] = adjRP
	} else {
		adjInitial, adjRepair := ResolveStage4Timeouts(provCfg.Timeout, provCfg.Provider, provTimeoutExplicit)
		if roleConfigs == nil {
			roleConfigs = make(map[string]provider.ProviderConfig, 1)
		}
		if roleProviders == nil {
			roleProviders = make(map[string]review.RoleProvider, 1)
		}
		adjCfg := provCfg
		adjCfg.Timeout = adjInitial
		roleConfigs[adjudicatorRoleID] = adjCfg
		roleProviders[adjudicatorRoleID] = review.RoleProvider{
			Provider:      prov,
			Model:         provCfg.Model,
			Timeout:       adjInitial,
			RepairTimeout: adjRepair,
		}
	}

	// Stage 2/3 provider-aware default MaxConcurrency: 1 if any active Stage 2/3
	// charter resolves to ollama, else 3 (unless explicitly set via caller or config).
	maxConcurrency := loaded.cfg.MaxConcurrency
	if maxConcurrency == 0 {
		hasOllama := false
		for _, c := range selectedCharters {
			_, rc := resolveRole(c.ID)
			if rc.Provider == string(config.ProviderOllama) {
				hasOllama = true
				break
			}
		}
		if hasOllama {
			maxConcurrency = 1
		} else {
			maxConcurrency = 3
		}
	}

	panel := &preparedReviewPanel{
		loaded:           loaded,
		provCfg:          provCfg,
		prov:             prov,
		roleConfigs:      roleConfigs,
		roleProviders:    roleProviders,
		timeoutWarnings:  timeoutWarnings,
		maxConcurrency:   maxConcurrency,
		lite:             opts.lite,
		accessPolicy:     opts.accessPolicy,
		toolPolicy:       toolPolicy,
		ws:               ws,
		cleanup:          cleanup,
		repoCharterIDs:   repoCharterIDs,
		estimate:         estRes,
		selectedCharters: selectedCharters,
	}

	// Large-manuscript sectioned orchestration (TargetCopy only).
	// Exact activation order: single-pass eligibility check BEFORE MaxManuscriptBytes
	// so existing M15 read-only multi-file copy reviews up to 16 MiB never regress.
	if loaded.targetKind == charter.TargetCopy {
		maxFileBytes := loaded.cfg.StagingCaps.MaxFileBytes
		if maxFileBytes <= 0 {
			maxFileBytes = evidence.DefaultCaps().MaxFileBytes
		}
		maxInlineBytes := loaded.cfg.StagingCaps.MaxInlineBytes
		if maxInlineBytes <= 0 {
			maxInlineBytes = evidence.DefaultCaps().MaxInlineBytes
		}

		anyTargetOverMaxFile := false
		for _, sf := range ws.Manifest.StagedFiles {
			if sf.Role == evidence.RoleTarget && sf.Bytes > maxFileBytes {
				anyTargetOverMaxFile = true
				break
			}
		}

		baseAccess := panel.resolvedAccessSummary()
		inlineOverflows := baseAccess != "read-only" && ws.CheckPrimaryInlineBudget(maxInlineBytes) != nil
		singlePassEligible := sectionMaxBytes == 0 && !anyTargetOverMaxFile && !inlineOverflows

		if !singlePassEligible {
			var targetInputs []evidence.SectionInput
			var totalTargetBytes int64
			for _, sf := range ws.Manifest.StagedFiles {
				if sf.Role != evidence.RoleTarget {
					continue
				}
				data, readErr := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(sf.RelPath)))
				if readErr != nil {
					_ = ws.Close()
					return nil, fmt.Errorf("read staged copy target %q: %w", sf.RelPath, readErr)
				}
				totalTargetBytes += int64(len(data))
				targetInputs = append(targetInputs, evidence.SectionInput{
					RelPath: sf.RelPath,
					Content: data,
				})
			}

			if totalTargetBytes > evidence.MaxManuscriptBytes {
				_ = ws.Close()
				return nil, fmt.Errorf(
					"%w: total copy manuscript size %d bytes exceeds max_manuscript_bytes (%d bytes)",
					secerr.ErrValidation, totalTargetBytes, evidence.MaxManuscriptBytes,
				)
			}

			framingBytes, taskBytes, rulesBytes, measErr := ws.MeasureTaskAndRulesInlineBytes()
			if measErr != nil {
				_ = ws.Close()
				return nil, measErr
			}
			availablePerSection := maxInlineBytes - (framingBytes + taskBytes + rulesBytes)

			sections, effectiveSectionMaxBytes, splitErr := evidence.SplitCopySections(targetInputs, availablePerSection, sectionMaxBytes)
			if splitErr != nil {
				_ = ws.Close()
				return nil, splitErr
			}

			if len(sections) >= 2 {
				stagedSections, stageErr := evidence.StageSections(ws, sections)
				if stageErr != nil {
					_ = ws.Close()
					return nil, stageErr
				}
				var activationReasons []string
				if anyTargetOverMaxFile {
					activationReasons = append(activationReasons, fmt.Sprintf("oversized target file > %d bytes", maxFileBytes))
				}
				if inlineOverflows {
					activationReasons = append(activationReasons, fmt.Sprintf("combined primary inline payload > %d bytes", maxInlineBytes))
				}
				if sectionMaxBytes > 0 {
					activationReasons = append(activationReasons, fmt.Sprintf("explicit section_bytes=%d override", sectionMaxBytes))
				}
				plan, planErr := estimator.BuildSectionedPlan(estimator.SectionedPlanOptions{
					Sections:             stagedSections,
					SectionMaxBytes:      effectiveSectionMaxBytes,
					TotalManuscriptBytes: totalTargetBytes,
					SelectedCharters:     selectedCharters,
					TaskBytes:            taskBytes,
					RulesBytes:           rulesBytes,
					MaxInlineBytes:       maxInlineBytes,
					MaxTimeoutRetries:    -1, // default 1
					MaxRepairRetries:     loaded.cfg.MaxRepairRetries,
					SkipStage3:           opts.lite,
					ActivationReason:     strings.Join(activationReasons, "; "),
				})
				if planErr != nil {
					_ = ws.Close()
					return nil, planErr
				}
				panel.sectionedPlan = plan
				if opts.accessPolicy == review.AccessReadOnly {
					addTimeoutWarning("access policy \"read-only\" was requested, but sectioned copy mode executes inline-only (toolsEnabled = false) to isolate per-section packs")
					panel.timeoutWarnings = timeoutWarnings
				}
			}
		}
	}

	return panel, nil
}

func toEstimateSummary(panel *preparedReviewPanel) *review.EstimateSummary {
	est := panel.estimate
	selected := make([]review.EstimateSelection, len(est.Selected))
	for i, s := range est.Selected {
		sigs := append([]string(nil), s.MatchedSignals...)
		if sigs == nil {
			sigs = []string{}
		}
		provName, model, access := panel.resolveRoleInfo(s.CharterID)
		selected[i] = review.EstimateSelection{
			CharterID:      s.CharterID,
			Group:          string(s.Group),
			Source:         string(s.Source),
			Reason:         s.Reason,
			MatchedSignals: sigs,
			Provider:       provName,
			Model:          model,
			Access:         access,
		}
	}
	matched := append([]string(nil), est.MatchedSignals...)
	if matched == nil {
		matched = []string{}
	}
	adjProv, adjModel, adjAccess := panel.resolveRoleInfo(adjudicatorRoleID)
	adjudicator := &review.EstimateSelection{
		CharterID:      adjudicatorRoleID,
		Group:          adjudicatorRoleID,
		Source:         "builtin",
		Reason:         "Stage 4 adjudication and coverage audit",
		MatchedSignals: []string{},
		Provider:       adjProv,
		Model:          adjModel,
		Access:         adjAccess,
	}
	return &review.EstimateSummary{
		RecommendedMode: string(est.RecommendedMode),
		EffectiveMode:   string(est.EffectiveMode),
		TargetKind:      string(est.TargetKind),
		ScopeTier:       string(est.ScopeTier),
		MaxReviewers:    est.MaxReviewers,
		MatchedSignals:  matched,
		Selected:        selected,
		Adjudicator:     adjudicator,
	}
}

func buildTargetSummary(targets []string, diffSpec string) string {
	var parts []string
	if strings.TrimSpace(diffSpec) != "" {
		parts = append(parts, "diff:"+strings.TrimSpace(diffSpec))
	}
	for _, t := range targets {
		parts = append(parts, t)
	}
	return strings.Join(parts, ", ")
}
