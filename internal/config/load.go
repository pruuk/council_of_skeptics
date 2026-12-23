package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/safeyaml"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	repoConfigFilename = "skeptics.yaml"
)

// CLIOverrides captures layer-6 CLI flag overrides.
type CLIOverrides struct {
	Profile               string
	Mode                  string
	Model                 string
	PreserveRoleModelPins bool
	Timeout               time.Duration
	MaxReviewers          int
	MaxConcurrency        int
	MaxRetries            *int
	MaxInlineBytes        int64
	Rules                 []string
}

// LoadOptions configures the 6-layer config loader.
type LoadOptions struct {
	// RepoRoot is the repository root for repo-local skeptics.yaml (layer 3).
	RepoRoot string
	// AllowRepoConfig enables loading <RepoRoot>/skeptics.yaml.
	// Callers MUST derive this strictly from trusted layers (false in BAR and probe; true only in CAR).
	AllowRepoConfig bool
	// ExplicitConfigPath is the trusted --config <path> file (layer 4). Must exist if non-empty.
	ExplicitConfigPath string
	// UserConfigPath overrides os.UserConfigDir()/skeptics/config.yaml (layer 2), primarily for tests.
	UserConfigPath string
	// DisableUserConfig skips layer 2 entirely when true.
	DisableUserConfig bool
	// Getenv overrides os.Getenv for layer-5 env vars, primarily for tests.
	Getenv func(string) string
	// CLI holds layer-6 CLI flag overrides.
	CLI CLIOverrides
}

// repoConfigRaw is the strict 3-field allowlist for untrusted repo-local skeptics.yaml.
type repoConfigRaw struct {
	DefaultMode       string   `yaml:"default_mode"`
	Rules             []string `yaml:"rules"`
	ExtraExcludeGlobs []string `yaml:"extra_exclude_globs"`
}

// trustedConfigRaw is used for trusted YAML config files (user config & --config)
// with pointer fields where needed so explicit zero/negative values are caught by Validate().
type trustedConfigRaw struct {
	DefaultProfile    string                `yaml:"default_profile"`
	DefaultMode       string                `yaml:"default_mode"`
	MaxReviewers      *int                  `yaml:"max_reviewers"`
	MaxConcurrency    *int                  `yaml:"max_concurrency"`
	MaxRepairRetries  *int                  `yaml:"max_repair_retries"`
	Retry             *retryConfigRaw       `yaml:"retry"`
	StagingCaps       *stagingCapsRaw       `yaml:"staging_caps"`
	Profiles          map[string]profileRaw `yaml:"profiles"`
	Rules             []string              `yaml:"rules"`
	ExtraExcludeGlobs []string              `yaml:"extra_exclude_globs"`
}

type retryConfigRaw struct {
	MaxRetries     *int           `yaml:"max_retries"`
	InitialBackoff *time.Duration `yaml:"initial_backoff"`
	MaxBackoff     *time.Duration `yaml:"max_backoff"`
}

type stagingCapsRaw struct {
	MaxStagedFiles      *int   `yaml:"max_staged_files"`
	MaxFileBytes        *int64 `yaml:"max_file_bytes"`
	MaxDiffBytes        *int64 `yaml:"max_diff_bytes"`
	MaxTotalStagedBytes *int64 `yaml:"max_total_staged_bytes"`
	MaxInlineBytes      *int64 `yaml:"max_inline_bytes"`
}

type customCLIOptionsRaw struct {
	Binary                string   `yaml:"binary"`
	Args                  []string `yaml:"args"`
	ModelFlag             string   `yaml:"model_flag"`
	OutputFormat          string   `yaml:"output_format"`
	EnvelopeField         string   `yaml:"envelope_field"`
	SupportsReadOnlyTools *bool    `yaml:"supports_read_only_tools"`
	EnvAllowlist          []string `yaml:"env_allowlist"`
}

type roleOverrideRaw struct {
	Provider  ProviderType        `yaml:"provider"`
	Model     string              `yaml:"model"`
	LiteModel *string             `yaml:"lite_model"`
	Timeout   *time.Duration      `yaml:"timeout"`
	Claude    ClaudeOptions       `yaml:"claude"`
	Gemini    GeminiOptions       `yaml:"gemini"`
	Agy       AgyOptions          `yaml:"agy"`
	Ollama    OllamaOptions       `yaml:"ollama"`
	CLI       customCLIOptionsRaw `yaml:"cli"`
}

type profileRaw struct {
	Provider  ProviderType               `yaml:"provider"`
	Model     string                     `yaml:"model"`
	LiteModel *string                    `yaml:"lite_model"`
	Timeout   *time.Duration             `yaml:"timeout"`
	Claude    ClaudeOptions              `yaml:"claude"`
	Gemini    GeminiOptions              `yaml:"gemini"`
	Agy       AgyOptions                 `yaml:"agy"`
	Ollama    OllamaOptions              `yaml:"ollama"`
	CLI       customCLIOptionsRaw        `yaml:"cli"`
	Roles     map[string]roleOverrideRaw `yaml:"roles"`
}

// Load merges all 6 configuration layers in strict precedence order and validates the result:
//  1. Built-in defaults
//  2. User config (<os.UserConfigDir()>/skeptics/config.yaml)
//  3. Repo-local <RepoRoot>/skeptics.yaml (ONLY when AllowRepoConfig == true)
//  4. Explicit --config <path> (trusted)
//  5. Environment variables (SKEPTICS_PROFILE, OLLAMA_HOST, SKEPTICS_CLAUDE_BINARY, SKEPTICS_GEMINI_BINARY, SKEPTICS_AGY_BINARY)
//  6. CLI overrides
func Load(opts LoadOptions) (Config, error) {
	cfg := DefaultConfig()

	// Layer 2: User config (trusted; missing file is ignored).
	if !opts.DisableUserConfig {
		userPath := opts.UserConfigPath
		if userPath == "" {
			if p, err := DefaultUserConfigPath(); err == nil {
				userPath = p
			}
		}
		if userPath != "" {
			raw, err := loadTrustedConfigFile(userPath, false)
			if err != nil {
				return Config{}, err
			}
			if raw != nil {
				if err := mergeTrustedConfig(&cfg, raw); err != nil {
					return Config{}, err
				}
			}
		}
	}

	// Layer 3: Repo-local skeptics.yaml (untrusted; loaded ONLY when AllowRepoConfig == true).
	if opts.AllowRepoConfig && opts.RepoRoot != "" {
		repoRaw, err := loadUntrustedRepoConfig(opts.RepoRoot)
		if err != nil {
			return Config{}, err
		}
		if repoRaw != nil {
			if err := mergeRepoConfig(&cfg, repoRaw); err != nil {
				return Config{}, err
			}
		}
	}

	// Layer 4: Explicit --config <path> (trusted; missing file is an error).
	if opts.ExplicitConfigPath != "" {
		raw, err := loadTrustedConfigFile(opts.ExplicitConfigPath, true)
		if err != nil {
			return Config{}, err
		}
		if raw != nil {
			if err := mergeTrustedConfig(&cfg, raw); err != nil {
				return Config{}, err
			}
		}
	}

	// Layer 5: Environment variables (trusted).
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	applyEnvOverrides(&cfg, getenv)

	// Layer 6: CLI overrides (trusted).
	applyCLIOverrides(&cfg, opts.CLI)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadTrustedConfigFile(path string, required bool) (*trustedConfigRaw, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: config file %q: %v", secerr.ErrValidation, path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &trustedConfigRaw{}, nil
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var raw trustedConfigRaw
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return &trustedConfigRaw{}, nil
		}
		return nil, fmt.Errorf("%w: config file %q: %v", secerr.ErrValidation, path, err)
	}
	return &raw, nil
}

func mergeTrustedConfig(cfg *Config, raw *trustedConfigRaw) error {
	if raw.DefaultProfile != "" {
		cfg.DefaultProfile = raw.DefaultProfile
	}
	if raw.DefaultMode != "" {
		cfg.DefaultMode = raw.DefaultMode
	}
	if raw.MaxReviewers != nil {
		cfg.MaxReviewers = *raw.MaxReviewers
	}
	if raw.MaxConcurrency != nil {
		if *raw.MaxConcurrency <= 0 {
			return fmt.Errorf("%w: max_concurrency must be > 0 (got %d)", secerr.ErrValidation, *raw.MaxConcurrency)
		}
		cfg.MaxConcurrency = *raw.MaxConcurrency
	}
	if raw.MaxRepairRetries != nil {
		cfg.MaxRepairRetries = *raw.MaxRepairRetries
	}
	if raw.Retry != nil {
		if raw.Retry.MaxRetries != nil {
			cfg.Retry.MaxRetries = *raw.Retry.MaxRetries
		}
		if raw.Retry.InitialBackoff != nil {
			if *raw.Retry.InitialBackoff <= 0 {
				return fmt.Errorf("%w: retry.initial_backoff must be > 0 (got %s)", secerr.ErrValidation, *raw.Retry.InitialBackoff)
			}
			cfg.Retry.InitialBackoff = *raw.Retry.InitialBackoff
		}
		if raw.Retry.MaxBackoff != nil {
			if *raw.Retry.MaxBackoff <= 0 {
				return fmt.Errorf("%w: retry.max_backoff must be > 0 (got %s)", secerr.ErrValidation, *raw.Retry.MaxBackoff)
			}
			cfg.Retry.MaxBackoff = *raw.Retry.MaxBackoff
		}
	}
	if raw.StagingCaps != nil {
		if raw.StagingCaps.MaxStagedFiles != nil {
			cfg.StagingCaps.MaxStagedFiles = *raw.StagingCaps.MaxStagedFiles
		}
		if raw.StagingCaps.MaxFileBytes != nil {
			cfg.StagingCaps.MaxFileBytes = *raw.StagingCaps.MaxFileBytes
		}
		if raw.StagingCaps.MaxDiffBytes != nil {
			cfg.StagingCaps.MaxDiffBytes = *raw.StagingCaps.MaxDiffBytes
		}
		if raw.StagingCaps.MaxTotalStagedBytes != nil {
			cfg.StagingCaps.MaxTotalStagedBytes = *raw.StagingCaps.MaxTotalStagedBytes
		}
		if raw.StagingCaps.MaxInlineBytes != nil {
			cfg.StagingCaps.MaxInlineBytes = *raw.StagingCaps.MaxInlineBytes
		}
	}
	if raw.Rules != nil {
		cfg.Rules = append([]string(nil), raw.Rules...)
	}
	if raw.ExtraExcludeGlobs != nil {
		validated, err := evidence.ValidateExcludeGlobs(raw.ExtraExcludeGlobs)
		if err != nil {
			return fmt.Errorf("extra_exclude_globs: %w", err)
		}
		cfg.ExtraExcludeGlobs = validated
	}

	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]Profile)
	}
	profileNames := make([]string, 0, len(raw.Profiles))
	for name := range raw.Profiles {
		profileNames = append(profileNames, name)
	}
	slices.Sort(profileNames)

	for _, name := range profileNames {
		pr := raw.Profiles[name]
		existing, exists := cfg.Profiles[name]
		var merged Profile
		if !exists {
			merged = Profile{
				Provider: pr.Provider,
				Timeout:  defaultProfileTimeout,
			}
		} else if pr.Provider != "" && pr.Provider != existing.Provider {
			merged = Profile{
				Provider: pr.Provider,
				Timeout:  defaultProfileTimeout,
			}
		} else {
			merged = existing
			merged.CLI = cloneCustomCLIOptions(existing.CLI)
			if len(existing.Roles) > 0 {
				merged.Roles = maps.Clone(existing.Roles)
			}
		}

		if pr.Provider != "" {
			merged.Provider = pr.Provider
		}
		if pr.Model != "" {
			merged.Model = pr.Model
		}
		if pr.LiteModel != nil {
			merged.LiteModel = *pr.LiteModel
		}
		if pr.Timeout != nil {
			merged.Timeout = *pr.Timeout
			merged.timeoutSet = true
		}
		if pr.Claude.Binary != "" {
			merged.Claude.Binary = pr.Claude.Binary
		}
		if pr.Claude.Effort != "" {
			merged.Claude.Effort = pr.Claude.Effort
		}
		if pr.Gemini.Binary != "" {
			merged.Gemini.Binary = pr.Gemini.Binary
		}
		if pr.Agy.Binary != "" {
			merged.Agy.Binary = pr.Agy.Binary
		}
		if pr.Ollama.Host != "" {
			merged.Ollama.Host = pr.Ollama.Host
		}
		mergeCustomCLIOptions(&merged.CLI, pr.CLI)

		if len(pr.Roles) > 0 {
			if merged.Roles == nil {
				merged.Roles = make(map[string]RoleOverride, len(pr.Roles))
			}
			roleNames := make([]string, 0, len(pr.Roles))
			for rName := range pr.Roles {
				roleNames = append(roleNames, rName)
			}
			slices.Sort(roleNames)

			for _, rName := range roleNames {
				rr := pr.Roles[rName]
				if rr.Timeout != nil && *rr.Timeout <= 0 {
					return fmt.Errorf("%w: profiles.%s.roles.%s.timeout must be > 0 (got %s)", secerr.ErrValidation, name, rName, *rr.Timeout)
				}
				existingRole, roleExists := merged.Roles[rName]
				existingEffProvider := existingRole.Provider
				if existingEffProvider == "" {
					existingEffProvider = merged.Provider
				}
				var mergedRole RoleOverride
				if roleExists && rr.Provider != "" && existingEffProvider != "" && rr.Provider != existingEffProvider {
					mergedRole = RoleOverride{Provider: rr.Provider}
				} else if roleExists {
					mergedRole = existingRole
					mergedRole.CLI = cloneCustomCLIOptions(existingRole.CLI)
				}
				if rr.Provider != "" {
					mergedRole.Provider = rr.Provider
				}
				if rr.Model != "" {
					mergedRole.Model = rr.Model
				}
				if rr.LiteModel != nil {
					mergedRole.LiteModel = *rr.LiteModel
				}
				if rr.Timeout != nil {
					mergedRole.Timeout = *rr.Timeout
					mergedRole.timeoutSet = true
				}
				if rr.Claude.Binary != "" {
					mergedRole.Claude.Binary = rr.Claude.Binary
				}
				if rr.Claude.Effort != "" {
					mergedRole.Claude.Effort = rr.Claude.Effort
				}
				if rr.Gemini.Binary != "" {
					mergedRole.Gemini.Binary = rr.Gemini.Binary
				}
				if rr.Agy.Binary != "" {
					mergedRole.Agy.Binary = rr.Agy.Binary
				}
				if rr.Ollama.Host != "" {
					mergedRole.Ollama.Host = rr.Ollama.Host
				}
				if mergeCustomCLIOptions(&mergedRole.CLI, rr.CLI) {
					mergedRole.cliSupportsReadOnlyToolsSet = true
				}
				merged.Roles[rName] = mergedRole
			}
		}
		cfg.Profiles[name] = merged
	}
	return nil
}

// mergeCustomCLIOptions applies non-empty fields from src into dst and reports
// whether SupportsReadOnlyTools was explicitly specified in src.
func mergeCustomCLIOptions(dst *CustomCLIOptions, src customCLIOptionsRaw) bool {
	if src.Binary != "" {
		dst.Binary = src.Binary
	}
	if src.Args != nil {
		dst.Args = slices.Clone(src.Args)
	}
	if src.ModelFlag != "" {
		dst.ModelFlag = src.ModelFlag
	}
	if src.OutputFormat != "" {
		dst.OutputFormat = src.OutputFormat
	}
	if src.EnvelopeField != "" {
		dst.EnvelopeField = src.EnvelopeField
	}
	if src.EnvAllowlist != nil {
		dst.EnvAllowlist = slices.Clone(src.EnvAllowlist)
	}
	if src.SupportsReadOnlyTools != nil {
		dst.SupportsReadOnlyTools = *src.SupportsReadOnlyTools
		return true
	}
	return false
}

func mergeRepoConfig(cfg *Config, raw *repoConfigRaw) error {
	// Validate extra_exclude_globs BEFORE BAR-downgrade clearing so invalid
	// globs in repo-local skeptics.yaml fail fast with ErrValidation.
	var validatedGlobs []string
	if len(raw.ExtraExcludeGlobs) > 0 {
		var err error
		validatedGlobs, err = evidence.ValidateExcludeGlobs(raw.ExtraExcludeGlobs)
		if err != nil {
			return fmt.Errorf("extra_exclude_globs: %w", err)
		}
	}
	if raw.DefaultMode != "" {
		cfg.DefaultMode = raw.DefaultMode
	}
	// If repo-local skeptics.yaml downgrades default_mode to "bar",
	// record the downgrade and discard its rules and extra_exclude_globs to uphold BAR isolation.
	if raw.DefaultMode == "bar" {
		cfg.RepoDowngradedToBAR = true
		return nil
	}
	if len(raw.Rules) > 0 {
		cfg.Rules = append([]string(nil), raw.Rules...)
	}
	if len(validatedGlobs) > 0 {
		cfg.ExtraExcludeGlobs = validatedGlobs
	}
	return nil
}

func applyEnvOverrides(cfg *Config, getenv func(string) string) {
	if prof := getenv("SKEPTICS_PROFILE"); prof != "" {
		cfg.DefaultProfile = prof
	}
	if host := getenv("OLLAMA_HOST"); host != "" {
		applyProviderEnvOverride(cfg, ProviderOllama,
			func(p *Profile) { p.Ollama.Host = host },
			func(r *RoleOverride) { r.Ollama.Host = host },
		)
	}
	if bin := getenv("SKEPTICS_CLAUDE_BINARY"); bin != "" {
		applyProviderEnvOverride(cfg, ProviderClaude,
			func(p *Profile) { p.Claude.Binary = bin },
			func(r *RoleOverride) { r.Claude.Binary = bin },
		)
	}
	if bin := getenv("SKEPTICS_GEMINI_BINARY"); bin != "" {
		applyProviderEnvOverride(cfg, ProviderGemini,
			func(p *Profile) { p.Gemini.Binary = bin },
			func(r *RoleOverride) { r.Gemini.Binary = bin },
		)
	}
	if bin := getenv("SKEPTICS_AGY_BINARY"); bin != "" {
		applyProviderEnvOverride(cfg, ProviderAgy,
			func(p *Profile) { p.Agy.Binary = bin },
			func(r *RoleOverride) { r.Agy.Binary = bin },
		)
	}
}

func applyProviderEnvOverride(cfg *Config, target ProviderType, setProfile func(*Profile), setRole func(*RoleOverride)) {
	for name, p := range cfg.Profiles {
		changed := false
		if p.Provider == target {
			setProfile(&p)
			changed = true
		}
		if len(p.Roles) > 0 {
			for rName, role := range p.Roles {
				effProvider := role.Provider
				if effProvider == "" {
					effProvider = p.Provider
				}
				if effProvider == target {
					setRole(&role)
					p.Roles[rName] = role
					changed = true
				}
			}
		}
		if changed {
			cfg.Profiles[name] = p
		}
	}
}

func applyCLIOverrides(cfg *Config, cli CLIOverrides) {
	if cli.Profile != "" {
		cfg.DefaultProfile = cli.Profile
	}
	if cli.Mode != "" {
		cfg.DefaultMode = cli.Mode
	}
	if cli.MaxReviewers != 0 {
		cfg.MaxReviewers = cli.MaxReviewers
	}
	if cli.MaxConcurrency != 0 {
		cfg.MaxConcurrency = cli.MaxConcurrency
	}
	if cli.MaxRetries != nil {
		cfg.Retry.MaxRetries = *cli.MaxRetries
	}
	if cli.MaxInlineBytes != 0 {
		cfg.StagingCaps.MaxInlineBytes = cli.MaxInlineBytes
	}
	if len(cli.Rules) > 0 {
		cfg.Rules = append([]string(nil), cli.Rules...)
	}
	if cli.Model != "" || cli.Timeout != 0 {
		if p, ok := cfg.Profiles[cfg.DefaultProfile]; ok {
			if cli.Model != "" {
				p.Model = cli.Model
			}
			if cli.Timeout != 0 {
				p.Timeout = cli.Timeout
				p.timeoutSet = true
			}
			if len(p.Roles) > 0 {
				roles := maps.Clone(p.Roles)
				for rName, role := range roles {
					effProvider := role.Provider
					if effProvider == "" {
						effProvider = p.Provider
					}
					if cli.Timeout != 0 {
						role.Timeout = cli.Timeout
						role.timeoutSet = true
					}
					if cli.Model != "" && effProvider == p.Provider && !cli.PreserveRoleModelPins {
						role.Model = cli.Model
					}
					roles[rName] = role
				}
				p.Roles = roles
			}
			cfg.Profiles[cfg.DefaultProfile] = p
		}
	}
}

// loadUntrustedRepoConfig loads <repoRoot>/skeptics.yaml under a fail-closed trust boundary.
func loadUntrustedRepoConfig(repoRoot string) (*repoConfigRaw, error) {
	sourcePath := filepath.Join(repoRoot, repoConfigFilename)

	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: open repo root %q: %v", secerr.ErrTrustBoundary, repoRoot, err)
	}
	defer root.Close()

	data, err := safeyaml.ReadConfinedRegularFile(root, repoRoot, repoConfigFilename, safeyaml.DefaultMaxUntrustedBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var raw repoConfigRaw
	if err := safeyaml.DecodeSingleDocNoAliases(data, &raw, secerr.ErrTrustBoundary); err != nil {
		return nil, fmt.Errorf("%s: %w", sourcePath, err)
	}

	if err := validateRepoMode(raw.DefaultMode); err != nil {
		return nil, fmt.Errorf("%s: %w", sourcePath, err)
	}

	if len(raw.Rules) > 0 {
		canonicalRoot, err := filepath.EvalSymlinks(repoRoot)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: canonicalize repo root: %v", secerr.ErrTrustBoundary, sourcePath, err)
		}
		for _, rulePath := range raw.Rules {
			if err := validateRepoRulePath(root, canonicalRoot, sourcePath, rulePath); err != nil {
				return nil, err
			}
		}
	}

	return &raw, nil
}

// validateRepoMode strictly allows only "", "bar", or "car" in untrusted
// repo-local skeptics.yaml, failing closed with secerr.ErrTrustBoundary on
// "auto" or any other value.
func validateRepoMode(mode string) error {
	switch mode {
	case "", "bar", "car":
		return nil
	default:
		return fmt.Errorf("%w: invalid repo default_mode %q (must be \"bar\" or \"car\")", secerr.ErrTrustBoundary, mode)
	}
}

func validateRepoRulePath(root *os.Root, canonicalRoot, sourcePath, rulePath string) error {
	if rulePath == "" {
		return fmt.Errorf("%w: %s: rules contains empty path", secerr.ErrTrustBoundary, sourcePath)
	}
	if filepath.IsAbs(rulePath) || filepath.VolumeName(rulePath) != "" || hasDrivePrefix(rulePath) ||
		strings.HasPrefix(rulePath, "/") || strings.HasPrefix(rulePath, `\`) {
		return fmt.Errorf("%w: %s: rules path %q must be relative to repo root", secerr.ErrTrustBoundary, sourcePath, rulePath)
	}

	// Normalize separators for containment check.
	cleanRel := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(rulePath, `\`, "/")))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %s: rules path %q escapes repo root", secerr.ErrTrustBoundary, sourcePath, rulePath)
	}

	linfo, err := root.Lstat(cleanRel)
	if err != nil {
		return fmt.Errorf("%w: %s: rules path %q failed containment check: %v", secerr.ErrTrustBoundary, sourcePath, rulePath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s: rules path %q must not be a symlink", secerr.ErrTrustBoundary, sourcePath, rulePath)
	}

	info, err := root.Stat(cleanRel)
	if err != nil {
		return fmt.Errorf("%w: %s: rules path %q failed stat inside repo root: %v", secerr.ErrTrustBoundary, sourcePath, rulePath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s: rules path %q must be a regular file", secerr.ErrTrustBoundary, sourcePath, rulePath)
	}

	// Defense-in-depth: also verify canonical symlink resolution stays inside canonicalRoot.
	resolved, err := filepath.EvalSymlinks(filepath.Join(canonicalRoot, cleanRel))
	if err != nil {
		return fmt.Errorf("%w: %s: rules path %q EvalSymlinks failed: %v", secerr.ErrTrustBoundary, sourcePath, rulePath, err)
	}
	rel, err := filepath.Rel(canonicalRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %s: rules path %q resolves outside repo root", secerr.ErrTrustBoundary, sourcePath, rulePath)
	}

	return nil
}

func hasDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
