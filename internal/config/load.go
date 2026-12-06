package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	repoConfigFilename = "skeptics.yaml"
	maxRepoConfigBytes = 64 << 10 // 64 KiB
)

// CLIOverrides captures layer-6 CLI flag overrides.
type CLIOverrides struct {
	Profile        string
	Mode           string
	Model          string
	Timeout        time.Duration
	MaxInlineBytes int64
	Rules          []string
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
	DefaultProfile    string                 `yaml:"default_profile"`
	DefaultMode       string                 `yaml:"default_mode"`
	StagingCaps       *stagingCapsRaw        `yaml:"staging_caps"`
	Profiles          map[string]profileRaw  `yaml:"profiles"`
	Rules             []string               `yaml:"rules"`
	ExtraExcludeGlobs []string               `yaml:"extra_exclude_globs"`
}

type stagingCapsRaw struct {
	MaxStagedFiles      *int   `yaml:"max_staged_files"`
	MaxFileBytes        *int64 `yaml:"max_file_bytes"`
	MaxDiffBytes        *int64 `yaml:"max_diff_bytes"`
	MaxTotalStagedBytes *int64 `yaml:"max_total_staged_bytes"`
	MaxInlineBytes      *int64 `yaml:"max_inline_bytes"`
}

type profileRaw struct {
	Provider ProviderType            `yaml:"provider"`
	Model    string                  `yaml:"model"`
	Timeout  *time.Duration          `yaml:"timeout"`
	Claude   ClaudeOptions           `yaml:"claude"`
	Ollama   OllamaOptions           `yaml:"ollama"`
	Roles    map[string]RoleOverride `yaml:"roles"`
}

// Load merges all 6 configuration layers in strict precedence order and validates the result:
//  1. Built-in defaults
//  2. User config (<os.UserConfigDir()>/skeptics/config.yaml)
//  3. Repo-local <RepoRoot>/skeptics.yaml (ONLY when AllowRepoConfig == true)
//  4. Explicit --config <path> (trusted)
//  5. Environment variables (SKEPTICS_PROFILE, OLLAMA_HOST, SKEPTICS_CLAUDE_BINARY)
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
				mergeTrustedConfig(&cfg, raw)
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
			mergeRepoConfig(&cfg, repoRaw)
		}
	}

	// Layer 4: Explicit --config <path> (trusted; missing file is an error).
	if opts.ExplicitConfigPath != "" {
		raw, err := loadTrustedConfigFile(opts.ExplicitConfigPath, true)
		if err != nil {
			return Config{}, err
		}
		if raw != nil {
			mergeTrustedConfig(&cfg, raw)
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

func mergeTrustedConfig(cfg *Config, raw *trustedConfigRaw) {
	if raw.DefaultProfile != "" {
		cfg.DefaultProfile = raw.DefaultProfile
	}
	if raw.DefaultMode != "" {
		cfg.DefaultMode = raw.DefaultMode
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
		cfg.ExtraExcludeGlobs = append([]string(nil), raw.ExtraExcludeGlobs...)
	}

	if cfg.Profiles == nil {
		cfg.Profiles = make(map[string]Profile)
	}
	for name, pr := range raw.Profiles {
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
		if pr.Timeout != nil {
			merged.Timeout = *pr.Timeout
		}
		if pr.Claude.Binary != "" {
			merged.Claude.Binary = pr.Claude.Binary
		}
		if pr.Claude.Effort != "" {
			merged.Claude.Effort = pr.Claude.Effort
		}
		if pr.Ollama.Host != "" {
			merged.Ollama.Host = pr.Ollama.Host
		}
		if len(pr.Roles) > 0 {
			if merged.Roles == nil {
				merged.Roles = make(map[string]RoleOverride, len(pr.Roles))
			}
			maps.Copy(merged.Roles, pr.Roles)
		}
		cfg.Profiles[name] = merged
	}
}

func mergeRepoConfig(cfg *Config, raw *repoConfigRaw) {
	if raw.DefaultMode != "" {
		cfg.DefaultMode = raw.DefaultMode
	}
	// If repo-local skeptics.yaml downgrades default_mode to "bar",
	// discard its rules and extra_exclude_globs to uphold BAR isolation.
	if raw.DefaultMode == "bar" {
		return
	}
	if len(raw.Rules) > 0 {
		cfg.Rules = append([]string(nil), raw.Rules...)
	}
	if len(raw.ExtraExcludeGlobs) > 0 {
		cfg.ExtraExcludeGlobs = append([]string(nil), raw.ExtraExcludeGlobs...)
	}
}

func applyEnvOverrides(cfg *Config, getenv func(string) string) {
	if prof := getenv("SKEPTICS_PROFILE"); prof != "" {
		cfg.DefaultProfile = prof
	}
	if host := getenv("OLLAMA_HOST"); host != "" {
		for name, p := range cfg.Profiles {
			if p.Provider == ProviderOllama {
				p.Ollama.Host = host
				cfg.Profiles[name] = p
			}
		}
	}
	if bin := getenv("SKEPTICS_CLAUDE_BINARY"); bin != "" {
		for name, p := range cfg.Profiles {
			if p.Provider == ProviderClaude {
				p.Claude.Binary = bin
				cfg.Profiles[name] = p
			}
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

	linfo, err := root.Lstat(repoConfigFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s: symlink is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s: non-regular file is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}

	f, err := root.Open(repoConfigFilename)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: %s: stat open file: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s: non-regular file is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxRepoConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: read failed: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if len(data) > maxRepoConfigBytes {
		return nil, fmt.Errorf("%w: %s: exceeds maximum size of %d bytes", secerr.ErrTrustBoundary, sourcePath, maxRepoConfigBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &repoConfigRaw{}, nil
	}

	// Parse into yaml.Node first to reject multi-document YAML and alias bombs
	// before any alias expansion can occur.
	nodeDec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := nodeDec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return &repoConfigRaw{}, nil
		}
		return nil, fmt.Errorf("%w: %s: invalid YAML: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	var extra yaml.Node
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: %s: multi-document YAML is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}
	if hasAliasNode(&doc) {
		return nil, fmt.Errorf("%w: %s: YAML aliases are not permitted", secerr.ErrTrustBoundary, sourcePath)
	}

	// Decode strictly into the 3-field allowlist struct with KnownFields(true).
	strictDec := yaml.NewDecoder(bytes.NewReader(data))
	strictDec.KnownFields(true)
	var raw repoConfigRaw
	if err := strictDec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %s: disallowed or invalid field: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}

	if err := ValidateMode(raw.DefaultMode); err != nil {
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

func hasAliasNode(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.AliasNode {
		return true
	}
	for _, child := range n.Content {
		if hasAliasNode(child) {
			return true
		}
	}
	return false
}
