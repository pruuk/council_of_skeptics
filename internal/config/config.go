// Package config loads, merges, and validates Council of Skeptics YAML
// configuration, named provider profiles, and the fail-closed trust boundary
// for untrusted repo-local skeptics.yaml files.
package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ProviderType identifies a supported LLM provider backend.
type ProviderType string

const (
	ProviderClaude ProviderType = "claude"
	ProviderOllama ProviderType = "ollama"
	ProviderMock   ProviderType = "mock"
)

// Validate checks that ProviderType is a known supported provider.
func (p ProviderType) Validate() error {
	switch p {
	case ProviderClaude, ProviderOllama, ProviderMock:
		return nil
	default:
		return fmt.Errorf("%w: invalid provider %q (must be one of: claude, ollama, mock)", secerr.ErrValidation, p)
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

// OllamaOptions holds provider-specific settings for the ollama HTTP adapter.
type OllamaOptions struct {
	Host string `yaml:"host,omitempty"`
}

// RoleOverride defines an optional per-charter/role provider override.
// Parsed and validated in M1; activated by mixed profiles in M4.
type RoleOverride struct {
	Provider ProviderType  `yaml:"provider,omitempty"`
	Model    string        `yaml:"model,omitempty"`
	Timeout  time.Duration `yaml:"timeout,omitempty"`
	Claude   ClaudeOptions `yaml:"claude,omitempty"`
	Ollama   OllamaOptions `yaml:"ollama,omitempty"`
}

// Profile defines a named provider configuration.
type Profile struct {
	Provider ProviderType            `yaml:"provider"`
	Model    string                  `yaml:"model,omitempty"`
	Timeout  time.Duration           `yaml:"timeout,omitempty"`
	Claude   ClaudeOptions           `yaml:"claude,omitempty"`
	Ollama   OllamaOptions           `yaml:"ollama,omitempty"`
	Roles    map[string]RoleOverride `yaml:"roles,omitempty"`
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
		MaxInlineBytes:      256 << 10, // 256 KiB
	}
}

// Config is the resolved, validated configuration for a CLI invocation.
type Config struct {
	DefaultProfile      string             `yaml:"default_profile,omitempty"`
	DefaultMode         string             `yaml:"default_mode,omitempty"`
	MaxReviewers        int                `yaml:"max_reviewers,omitempty"`
	StagingCaps         StagingCaps        `yaml:"staging_caps,omitempty"`
	Profiles            map[string]Profile `yaml:"profiles,omitempty"`
	Rules               []string           `yaml:"rules,omitempty"`
	ExtraExcludeGlobs   []string           `yaml:"extra_exclude_globs,omitempty"`
	RepoDowngradedToBAR bool               `yaml:"-"`
}

const (
	defaultProfileTimeout = 3 * time.Minute
	defaultOllamaHost     = "http://localhost:11434"
	defaultOllamaModel    = "qwen3.5:9b"
	defaultMaxReviewers   = 6
)

// DefaultConfig returns the built-in configuration defaults.
func DefaultConfig() Config {
	return Config{
		DefaultProfile: "daytime",
		DefaultMode:    "auto",
		MaxReviewers:   defaultMaxReviewers,
		StagingCaps:    DefaultStagingCaps(),
		Profiles: map[string]Profile{
			"daytime": {
				Provider: ProviderClaude,
				Timeout:  3 * time.Minute,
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
		},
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
	if len(p.Roles) > 0 {
		p.Roles = maps.Clone(p.Roles)
	}
	return p, nil
}
