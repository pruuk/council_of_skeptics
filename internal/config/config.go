// Package config loads, merges, and validates Council of Skeptics YAML
// configuration, named provider profiles, and the fail-closed trust boundary
// for untrusted repo-local skeptics.yaml files.
package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ProviderType identifies a supported LLM provider backend.
type ProviderType string

const (
	ProviderClaude ProviderType = "claude"
	ProviderGemini ProviderType = "gemini"
	ProviderAgy    ProviderType = "agy"
	ProviderOllama ProviderType = "ollama"
	ProviderCLI    ProviderType = "cli"
	ProviderMock   ProviderType = "mock"
)

// Validate checks that ProviderType is a known supported provider.
func (p ProviderType) Validate() error {
	switch p {
	case ProviderClaude, ProviderGemini, ProviderAgy, ProviderOllama, ProviderCLI, ProviderMock:
		return nil
	default:
		return fmt.Errorf("%w: invalid provider %q (must be one of: claude, gemini, agy, ollama, cli, mock)", secerr.ErrValidation, p)
	}
}

// Effort controls reasoning effort for Claude CLI invocations.
type Effort string

const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
	EffortXHigh  Effort = "xhigh"
	EffortMax    Effort = "max"
)

// Validate checks that Effort is either empty (unset) or a valid enum value.
func (e Effort) Validate() error {
	switch e {
	case "", EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax:
		return nil
	default:
		return fmt.Errorf("%w: invalid claude.effort %q (must be one of: low, medium, high, xhigh, max)", secerr.ErrValidation, e)
	}
}

// ClaudeOptions holds provider-specific settings for the claude CLI adapter.
type ClaudeOptions struct {
	Binary string `yaml:"binary,omitempty"`
	Effort Effort `yaml:"effort,omitempty"`
}

// GeminiOptions holds provider-specific settings for the gemini CLI adapter.
type GeminiOptions struct {
	Binary string `yaml:"binary,omitempty"`
}

// AgyOptions holds provider-specific settings for the agy CLI adapter.
type AgyOptions struct {
	Binary string `yaml:"binary,omitempty"`
}

// OllamaOptions holds provider-specific settings for the ollama HTTP adapter.
type OllamaOptions struct {
	Host string `yaml:"host,omitempty"`
}

// CustomCLIOptions holds declarative settings for the trusted-only generic cli adapter.
type CustomCLIOptions struct {
	Binary                string   `yaml:"binary,omitempty"`
	Args                  []string `yaml:"args,omitempty"`
	ModelFlag             string   `yaml:"model_flag,omitempty"`
	OutputFormat          string   `yaml:"output_format,omitempty"`
	EnvelopeField         string   `yaml:"envelope_field,omitempty"`
	SupportsReadOnlyTools bool     `yaml:"supports_read_only_tools,omitempty"`
	EnvAllowlist          []string `yaml:"env_allowlist,omitempty"`
}

func cloneCustomCLIOptions(in CustomCLIOptions) CustomCLIOptions {
	out := in
	if in.Args != nil {
		out.Args = slices.Clone(in.Args)
	}
	if in.EnvAllowlist != nil {
		out.EnvAllowlist = slices.Clone(in.EnvAllowlist)
	}
	return out
}

// RetryConfig holds retry/backoff settings for transient provider errors.
type RetryConfig struct {
	MaxRetries     int           `yaml:"max_retries,omitempty"`
	InitialBackoff time.Duration `yaml:"initial_backoff,omitempty"`
	MaxBackoff     time.Duration `yaml:"max_backoff,omitempty"`
}

// DefaultRetryConfig returns the built-in transient retry/backoff defaults.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxRetries:     defaultRetryMaxRetries,
		InitialBackoff: defaultRetryInitialBackoff,
		MaxBackoff:     defaultRetryMaxBackoff,
	}
}

// RoleOverride defines an optional per-charter/role provider override.
type RoleOverride struct {
	Provider  ProviderType     `yaml:"provider,omitempty"`
	Model     string           `yaml:"model,omitempty"`
	LiteModel string           `yaml:"lite_model,omitempty"`
	Timeout   time.Duration    `yaml:"timeout,omitempty"`
	Claude    ClaudeOptions    `yaml:"claude,omitempty"`
	Gemini    GeminiOptions    `yaml:"gemini,omitempty"`
	Agy       AgyOptions       `yaml:"agy,omitempty"`
	Ollama    OllamaOptions    `yaml:"ollama,omitempty"`
	CLI       CustomCLIOptions `yaml:"cli,omitempty"`

	// cliSupportsReadOnlyToolsSet tracks whether SupportsReadOnlyTools was explicitly
	// set in YAML so explicit false overrides parent true while unset inherits parent.
	cliSupportsReadOnlyToolsSet bool `yaml:"-"`
	// timeoutSet tracks whether Timeout was explicitly configured via YAML or CLI override.
	timeoutSet bool `yaml:"-"`
}

// TimeoutExplicitlySet reports whether Timeout was explicitly set via YAML or CLI override.
func (r RoleOverride) TimeoutExplicitlySet() bool {
	return r.timeoutSet
}

// Profile defines a named provider configuration.
type Profile struct {
	Provider  ProviderType            `yaml:"provider"`
	Model     string                  `yaml:"model,omitempty"`
	LiteModel string                  `yaml:"lite_model,omitempty"`
	Timeout   time.Duration           `yaml:"timeout,omitempty"`
	Claude    ClaudeOptions           `yaml:"claude,omitempty"`
	Gemini    GeminiOptions           `yaml:"gemini,omitempty"`
	Agy       AgyOptions              `yaml:"agy,omitempty"`
	Ollama    OllamaOptions           `yaml:"ollama,omitempty"`
	CLI       CustomCLIOptions        `yaml:"cli,omitempty"`
	Roles     map[string]RoleOverride `yaml:"roles,omitempty"`

	// timeoutSet tracks whether Timeout was explicitly configured via YAML or CLI override.
	timeoutSet bool `yaml:"-"`
}

// TimeoutExplicitlySet reports whether Timeout was explicitly set via YAML or CLI override.
func (p Profile) TimeoutExplicitlySet() bool {
	return p.timeoutSet
}

// StagingCaps holds resource caps for Stage 1 evidence staging and inline packing.
type StagingCaps struct {
	MaxStagedFiles      int   `yaml:"max_staged_files,omitempty"`
	MaxFileBytes        int64 `yaml:"max_file_bytes,omitempty"`
	MaxDiffBytes        int64 `yaml:"max_diff_bytes,omitempty"`
	MaxTotalStagedBytes int64 `yaml:"max_total_staged_bytes,omitempty"`
	MaxInlineBytes      int64 `yaml:"max_inline_bytes,omitempty"`
}

// DefaultStagingCaps returns the built-in Stage 1 resource caps.
func DefaultStagingCaps() StagingCaps {
	return StagingCaps{
		MaxStagedFiles:      500,
		MaxFileBytes:        512 << 10, // 512 KiB
		MaxDiffBytes:        4 << 20,   // 4 MiB
		MaxTotalStagedBytes: 16 << 20,  // 16 MiB
		MaxInlineBytes:      512 << 10, // 512 KiB
	}
}

// Config is the resolved, validated configuration for a CLI invocation.
type Config struct {
	DefaultProfile      string             `yaml:"default_profile,omitempty"`
	DefaultMode         string             `yaml:"default_mode,omitempty"`
	MaxReviewers        int                `yaml:"max_reviewers,omitempty"`
	MaxConcurrency      int                `yaml:"max_concurrency,omitempty"`
	MaxRepairRetries    int                `yaml:"max_repair_retries,omitempty"`
	Retry               RetryConfig        `yaml:"retry,omitempty"`
	StagingCaps         StagingCaps        `yaml:"staging_caps,omitempty"`
	Profiles            map[string]Profile `yaml:"profiles,omitempty"`
	Rules               []string           `yaml:"rules,omitempty"`
	ExtraExcludeGlobs   []string           `yaml:"extra_exclude_globs,omitempty"`
	RepoDowngradedToBAR bool               `yaml:"-"`
}

// DefaultLiteMaxReviewers is the default panel size cap in --lite mode when
// max_reviewers and explicit charters are omitted.
const DefaultLiteMaxReviewers = 3

// DefaultLiteModel returns the built-in cheaper default model for a provider in
// --lite mode, or "" when the provider's configured model should remain unchanged.
func DefaultLiteModel(provider ProviderType) string {
	switch provider {
	case ProviderClaude:
		return "sonnet"
	case ProviderGemini:
		return "gemini-2.5-flash"
	default:
		return ""
	}
}

// MaxTimeout is the upper ceiling for automatically scaled per-call timeouts.
const MaxTimeout = 30 * time.Minute

const (
	defaultProfileTimeout      = 3 * time.Minute
	defaultOllamaHost          = "http://localhost:11434"
	defaultOllamaModel         = "qwen3.5:9b"
	defaultMaxReviewers        = 6
	defaultMaxRepairRetries    = 1
	defaultRetryMaxRetries     = 3
	defaultRetryInitialBackoff = 2 * time.Second
	defaultRetryMaxBackoff     = 30 * time.Second
)

// DefaultProfiles returns a fresh map of the built-in named provider profiles.
func DefaultProfiles() map[string]Profile {
	return map[string]Profile{
		"daytime": {
			Provider: ProviderClaude,
			Timeout:  3 * time.Minute,
		},
		"gemini": {
			Provider: ProviderGemini,
			Timeout:  3 * time.Minute,
		},
		"agy": {
			Provider: ProviderAgy,
			Timeout:  6 * time.Minute,
		},
		"overnight": {
			Provider: ProviderOllama,
			Model:    defaultOllamaModel,
			Timeout:  5 * time.Minute,
			Ollama: OllamaOptions{
				Host: defaultOllamaHost,
			},
		},
		"ci": {
			Provider: ProviderMock,
			Timeout:  30 * time.Second,
		},
	}
}

// DefaultConfig returns the built-in configuration defaults.
func DefaultConfig() Config {
	return Config{
		DefaultProfile:   "daytime",
		DefaultMode:      "auto",
		MaxReviewers:     defaultMaxReviewers,
		MaxConcurrency:   0,
		MaxRepairRetries: defaultMaxRepairRetries,
		Retry:            DefaultRetryConfig(),
		StagingCaps:      DefaultStagingCaps(),
		Profiles:         DefaultProfiles(),
	}
}

// DefaultUserConfigPath returns the platform-standard user config path:
// <os.UserConfigDir()>/skeptics/config.yaml.
func DefaultUserConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skeptics", "config.yaml"), nil
}

// ResolveProfile returns a copy of the named profile (or DefaultProfile when name is empty).
// Returns secerr.ErrValidation if the profile does not exist.
func (c *Config) ResolveProfile(name string) (Profile, error) {
	target := name
	if target == "" {
		target = c.DefaultProfile
	}
	if target == "" {
		return Profile{}, fmt.Errorf("%w: no profile specified and default_profile is empty", secerr.ErrValidation)
	}
	p, ok := c.Profiles[target]
	if !ok {
		return Profile{}, fmt.Errorf("%w: unknown profile %q", secerr.ErrValidation, target)
	}
	p.CLI = cloneCustomCLIOptions(p.CLI)
	if len(p.Roles) > 0 {
		roles := maps.Clone(p.Roles)
		for rName, role := range roles {
			role.CLI = cloneCustomCLIOptions(role.CLI)
			roles[rName] = role
		}
		p.Roles = roles
	}
	return p, nil
}

// ResolveRole resolves the effective Profile for a given role (charter ID or "adjudicator").
// When the role is absent, returns a copy of p with Roles cleared.
// When the role keeps the parent's provider (empty or identical), unset fields (including
// Timeout and timeoutSet) inherit from p.
// When the role switches to a different provider, parent Model, Timeout, timeoutSet, and
// provider-specific options do NOT inherit (unset Timeout falls back to defaultProfileTimeout
// with timeoutSet=false unless the role or CLI override explicitly set Timeout).
func (p Profile) ResolveRole(role string) Profile {
	ov, ok := p.Roles[role]
	if !ok {
		return Profile{
			Provider:   p.Provider,
			Model:      p.Model,
			LiteModel:  p.LiteModel,
			Timeout:    p.Timeout,
			Claude:     p.Claude,
			Gemini:     p.Gemini,
			Agy:        p.Agy,
			Ollama:     p.Ollama,
			CLI:        cloneCustomCLIOptions(p.CLI),
			timeoutSet: p.timeoutSet,
		}
	}

	effProvider := ov.Provider
	if effProvider == "" {
		effProvider = p.Provider
	}

	if effProvider != p.Provider {
		timeout := defaultProfileTimeout
		timeoutSet := false
		if ov.Timeout != 0 {
			timeout = ov.Timeout
			timeoutSet = ov.timeoutSet
		}
		return Profile{
			Provider:   effProvider,
			Model:      ov.Model,
			LiteModel:  ov.LiteModel,
			Timeout:    timeout,
			Claude:     ov.Claude,
			Gemini:     ov.Gemini,
			Agy:        ov.Agy,
			Ollama:     ov.Ollama,
			CLI:        cloneCustomCLIOptions(ov.CLI),
			timeoutSet: timeoutSet,
		}
	}

	timeout := p.Timeout
	timeoutSet := p.timeoutSet
	if ov.Timeout != 0 {
		timeout = ov.Timeout
		timeoutSet = ov.timeoutSet
	}

	resolved := Profile{
		Provider:   effProvider,
		Model:      p.Model,
		LiteModel:  p.LiteModel,
		Timeout:    timeout,
		Claude:     p.Claude,
		Gemini:     p.Gemini,
		Ollama:     p.Ollama,
		CLI:        cloneCustomCLIOptions(p.CLI),
		timeoutSet: timeoutSet,
	}
	if ov.Model != "" {
		resolved.Model = ov.Model
	}
	if ov.LiteModel != "" {
		resolved.LiteModel = ov.LiteModel
	}
	if ov.Claude.Binary != "" {
		resolved.Claude.Binary = ov.Claude.Binary
	}
	if ov.Claude.Effort != "" {
		resolved.Claude.Effort = ov.Claude.Effort
	}
	if ov.Gemini.Binary != "" {
		resolved.Gemini.Binary = ov.Gemini.Binary
	}
	if ov.Agy.Binary != "" {
		resolved.Agy.Binary = ov.Agy.Binary
	}
	if ov.Ollama.Host != "" {
		resolved.Ollama.Host = ov.Ollama.Host
	}
	if ov.CLI.Binary != "" {
		resolved.CLI.Binary = ov.CLI.Binary
	}
	if ov.CLI.Args != nil {
		resolved.CLI.Args = slices.Clone(ov.CLI.Args)
	}
	if ov.CLI.ModelFlag != "" {
		resolved.CLI.ModelFlag = ov.CLI.ModelFlag
	}
	if ov.CLI.OutputFormat != "" {
		resolved.CLI.OutputFormat = ov.CLI.OutputFormat
	}
	if ov.CLI.EnvelopeField != "" {
		resolved.CLI.EnvelopeField = ov.CLI.EnvelopeField
	}
	if ov.cliSupportsReadOnlyToolsSet || ov.CLI.SupportsReadOnlyTools {
		resolved.CLI.SupportsReadOnlyTools = ov.CLI.SupportsReadOnlyTools
	}
	if ov.CLI.EnvAllowlist != nil {
		resolved.CLI.EnvAllowlist = slices.Clone(ov.CLI.EnvAllowlist)
	}
	return resolved
}

// ResolveEffectiveModel is the single role-aware model resolver for both standard
// and --lite mode, guarding against cross-provider model/lite_model leaks and
// preserving deliberate per-role model pins when role.LiteModel is unset.
func (p Profile) ResolveEffectiveModel(roleName string, lite bool, explicitProvider ProviderType, explicitModel string) string {
	baseProv := p.Provider
	if explicitProvider != "" {
		baseProv = explicitProvider
	}
	providerOverridden := explicitProvider != "" && explicitProvider != p.Provider

	if roleName == "" {
		if explicitModel != "" {
			return explicitModel
		}
		if !lite {
			if providerOverridden {
				return ""
			}
			return p.Model
		}
		if !providerOverridden && p.LiteModel != "" {
			return p.LiteModel
		}
		if d := DefaultLiteModel(baseProv); d != "" {
			return d
		}
		if !providerOverridden {
			return p.Model
		}
		return ""
	}

	if !lite {
		return p.ResolveRole(roleName).Model
	}

	role, ok := p.Roles[roleName]
	if !ok {
		return p.ResolveEffectiveModel("", true, explicitProvider, explicitModel)
	}

	effProv := role.Provider
	if effProv == "" {
		effProv = baseProv
	}
	sameProv := effProv == baseProv
	roleInheritsProfileProv := role.Provider == "" || role.Provider == p.Provider

	if explicitModel != "" && sameProv && role.Model == "" {
		return explicitModel
	}
	if role.LiteModel != "" && (role.Provider != "" || !providerOverridden) {
		return role.LiteModel
	}
	if role.Model != "" && (role.Provider != "" || !providerOverridden) {
		return role.Model
	}
	if sameProv && !providerOverridden && roleInheritsProfileProv && p.LiteModel != "" {
		return p.LiteModel
	}
	if d := DefaultLiteModel(effProv); d != "" {
		return d
	}
	if sameProv && !providerOverridden {
		return p.Model
	}
	return ""
}
