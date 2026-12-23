package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// modelPattern restricts model names to safe identifier characters and forbids
// leading '-' to prevent CLI flag injection (e.g. "--bare").
var (
	modelPattern        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$`)
	roleKeyPattern      = regexp.MustCompile(`^[a-z0-9-]+$`)
	cliModelFlagPattern = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_-]*$`)
	envVarNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidateModel verifies that a non-empty model string matches modelPattern.
func ValidateModel(model string) error {
	if !modelPattern.MatchString(model) {
		return fmt.Errorf("%w: invalid model %q (must match %s)", secerr.ErrValidation, model, modelPattern.String())
	}
	return nil
}

func validateModelName(field, model string) error {
	if err := ValidateModel(model); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

// ValidateMode verifies that a trusted mode string is empty, "auto", "bar", or "car".
func ValidateMode(mode string) error {
	switch mode {
	case "", "auto", "bar", "car":
		return nil
	default:
		return fmt.Errorf("%w: invalid default_mode %q (must be \"auto\", \"bar\", or \"car\")", secerr.ErrValidation, mode)
	}
}

// Validate enforces all configuration invariants and returns secerr.ErrValidation on failure.
func (c *Config) Validate() error {
	if err := ValidateMode(c.DefaultMode); err != nil {
		return err
	}
	if c.MaxReviewers <= 0 {
		return fmt.Errorf("%w: max_reviewers must be > 0 (got %d)", secerr.ErrValidation, c.MaxReviewers)
	}
	if c.MaxConcurrency < 0 {
		return fmt.Errorf("%w: max_concurrency must be > 0 (got %d)", secerr.ErrValidation, c.MaxConcurrency)
	}
	if c.MaxRepairRetries < 0 || c.MaxRepairRetries > 3 {
		return fmt.Errorf("%w: max_repair_retries must be in [0, 3] (got %d)", secerr.ErrValidation, c.MaxRepairRetries)
	}
	if err := c.Retry.Validate(); err != nil {
		return err
	}

	if err := c.StagingCaps.Validate(); err != nil {
		return err
	}
	if _, err := evidence.ValidateExcludeGlobs(c.ExtraExcludeGlobs); err != nil {
		return fmt.Errorf("extra_exclude_globs: %w", err)
	}

	if len(c.Profiles) == 0 {
		return fmt.Errorf("%w: profiles must not be empty", secerr.ErrValidation)
	}

	names := make([]string, 0, len(c.Profiles))
	for name := range c.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)

	for _, name := range names {
		if name == "" {
			return fmt.Errorf("%w: profile name must not be empty", secerr.ErrValidation)
		}
		if err := c.Profiles[name].Validate(name); err != nil {
			return err
		}
	}

	if c.DefaultProfile != "" {
		if _, ok := c.Profiles[c.DefaultProfile]; !ok {
			return fmt.Errorf("%w: default_profile %q does not exist in profiles", secerr.ErrValidation, c.DefaultProfile)
		}
	}

	return nil
}

// Validate checks that all staging resource caps are strictly positive.
func (s StagingCaps) Validate() error {
	if s.MaxStagedFiles <= 0 {
		return fmt.Errorf("%w: staging_caps.max_staged_files must be > 0 (got %d)", secerr.ErrValidation, s.MaxStagedFiles)
	}
	if s.MaxFileBytes <= 0 {
		return fmt.Errorf("%w: staging_caps.max_file_bytes must be > 0 (got %d)", secerr.ErrValidation, s.MaxFileBytes)
	}
	if s.MaxDiffBytes <= 0 {
		return fmt.Errorf("%w: staging_caps.max_diff_bytes must be > 0 (got %d)", secerr.ErrValidation, s.MaxDiffBytes)
	}
	if s.MaxTotalStagedBytes <= 0 {
		return fmt.Errorf("%w: staging_caps.max_total_staged_bytes must be > 0 (got %d)", secerr.ErrValidation, s.MaxTotalStagedBytes)
	}
	if s.MaxInlineBytes <= 0 {
		return fmt.Errorf("%w: staging_caps.max_inline_bytes must be > 0 (got %d)", secerr.ErrValidation, s.MaxInlineBytes)
	}
	return nil
}

// Validate checks that retry limits and backoff durations are valid.
func (r RetryConfig) Validate() error {
	if r.MaxRetries < 0 || r.MaxRetries > 10 {
		return fmt.Errorf("%w: retry.max_retries must be in [0, 10] (got %d)", secerr.ErrValidation, r.MaxRetries)
	}
	if r.InitialBackoff <= 0 {
		return fmt.Errorf("%w: retry.initial_backoff must be > 0 (got %s)", secerr.ErrValidation, r.InitialBackoff)
	}
	if r.MaxBackoff <= 0 {
		return fmt.Errorf("%w: retry.max_backoff must be > 0 (got %s)", secerr.ErrValidation, r.MaxBackoff)
	}
	if r.InitialBackoff > r.MaxBackoff {
		return fmt.Errorf("%w: retry.initial_backoff (%s) must be <= retry.max_backoff (%s)", secerr.ErrValidation, r.InitialBackoff, r.MaxBackoff)
	}
	return nil
}

// Validate checks declarative CustomCLIOptions for a profile or resolved role.
func (c CustomCLIOptions) Validate(prefix, model string) error {
	if strings.TrimSpace(c.Binary) == "" {
		return fmt.Errorf("%w: %s.binary is required for cli provider", secerr.ErrValidation, prefix)
	}
	if strings.ContainsAny(c.Binary, "\x00\r\n") {
		return fmt.Errorf("%w: %s.binary must not contain NUL or newline characters", secerr.ErrValidation, prefix)
	}
	if c.ModelFlag != "" && !cliModelFlagPattern.MatchString(c.ModelFlag) {
		return fmt.Errorf("%w: %s.model_flag %q is invalid (must match %s)", secerr.ErrValidation, prefix, c.ModelFlag, cliModelFlagPattern.String())
	}
	if model != "" && c.ModelFlag == "" {
		return fmt.Errorf("%w: %s.model_flag is required when model %q is set for cli provider", secerr.ErrValidation, prefix, model)
	}
	switch c.OutputFormat {
	case "", "raw_json":
		if c.EnvelopeField != "" {
			return fmt.Errorf("%w: %s.envelope_field is only valid when output_format is \"json_envelope\"", secerr.ErrValidation, prefix)
		}
	case "json_envelope":
		if strings.TrimSpace(c.EnvelopeField) == "" {
			return fmt.Errorf("%w: %s.envelope_field is required when output_format is \"json_envelope\"", secerr.ErrValidation, prefix)
		}
	default:
		return fmt.Errorf("%w: %s.output_format %q is invalid (must be \"raw_json\" or \"json_envelope\")", secerr.ErrValidation, prefix, c.OutputFormat)
	}
	for _, envName := range c.EnvAllowlist {
		if !envVarNamePattern.MatchString(envName) {
			return fmt.Errorf("%w: %s.env_allowlist contains invalid variable name %q (must match %s)", secerr.ErrValidation, prefix, envName, envVarNamePattern.String())
		}
	}
	return nil
}

// Validate checks a single named profile and all of its role overrides.
func (p Profile) Validate(name string) error {
	if err := p.validateSelf("profiles." + name); err != nil {
		return err
	}

	if len(p.Roles) > 0 {
		roleNames := make([]string, 0, len(p.Roles))
		for rName := range p.Roles {
			roleNames = append(roleNames, rName)
		}
		slices.Sort(roleNames)

		for _, rName := range roleNames {
			if !roleKeyPattern.MatchString(rName) {
				return fmt.Errorf("%w: profiles.%s.roles contains invalid role key %q (must match %s)", secerr.ErrValidation, name, rName, roleKeyPattern.String())
			}
			role := p.Roles[rName]
			rolePrefix := fmt.Sprintf("profiles.%s.roles.%s", name, rName)
			if role.Provider != "" {
				if err := role.Provider.Validate(); err != nil {
					return fmt.Errorf("%s.provider: %w", rolePrefix, err)
				}
			}
			if role.Timeout < 0 {
				return fmt.Errorf("%w: %s.timeout must be > 0 (got %s)", secerr.ErrValidation, rolePrefix, role.Timeout)
			}
			if err := role.Claude.Effort.Validate(); err != nil {
				return fmt.Errorf("%s.claude.effort: %w", rolePrefix, err)
			}
			if role.LiteModel != "" {
				if err := validateModelName(rolePrefix+".lite_model", role.LiteModel); err != nil {
					return err
				}
			}
			resolved := p.ResolveRole(rName)
			if err := resolved.validateSelf(rolePrefix); err != nil {
				return err
			}
		}
	}

	return nil
}

func (p Profile) validateSelf(prefix string) error {
	if err := p.Provider.Validate(); err != nil {
		return fmt.Errorf("%s.provider: %w", prefix, err)
	}
	if p.Timeout <= 0 {
		return fmt.Errorf("%w: %s.timeout must be > 0 (got %s)", secerr.ErrValidation, prefix, p.Timeout)
	}
	if p.Provider == ProviderOllama && p.Model == "" {
		return fmt.Errorf("%w: %s.model is required for ollama provider", secerr.ErrValidation, prefix)
	}
	if p.Model != "" {
		if err := validateModelName(prefix+".model", p.Model); err != nil {
			return err
		}
	}
	if p.LiteModel != "" {
		if err := validateModelName(prefix+".lite_model", p.LiteModel); err != nil {
			return err
		}
	}
	if err := p.Claude.Effort.Validate(); err != nil {
		return fmt.Errorf("%s.claude.effort: %w", prefix, err)
	}
	if p.Provider == ProviderCLI {
		if err := p.CLI.Validate(prefix+".cli", p.Model); err != nil {
			return err
		}
	}
	return nil
}
