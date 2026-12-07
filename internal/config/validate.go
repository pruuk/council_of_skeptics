package config

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// modelPattern restricts model names to safe identifier characters and forbids
// leading '-' to prevent CLI flag injection (e.g. "--bare").
var modelPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$`)

// ValidateModel verifies that a non-empty model string matches modelPattern.
func ValidateModel(model string) error {
	if !modelPattern.MatchString(model) {
		return fmt.Errorf("%w: invalid model %q (must match %s)", secerr.ErrValidation, model, modelPattern.String())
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

	if err := c.StagingCaps.Validate(); err != nil {
		return err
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

// Validate checks a single named profile and all of its role overrides.
func (p Profile) Validate(name string) error {
	if err := p.Provider.Validate(); err != nil {
		return fmt.Errorf("profiles.%s.provider: %w", name, err)
	}
	if p.Timeout <= 0 {
		return fmt.Errorf("%w: profiles.%s.timeout must be > 0 (got %s)", secerr.ErrValidation, name, p.Timeout)
	}
	if p.Provider == ProviderOllama && p.Model == "" {
		return fmt.Errorf("%w: profiles.%s.model is required for ollama provider", secerr.ErrValidation, name)
	}
	if p.Model != "" {
		if err := ValidateModel(p.Model); err != nil {
			return fmt.Errorf("profiles.%s.model: %w", name, err)
		}
	}
	if err := p.Claude.Effort.Validate(); err != nil {
		return fmt.Errorf("profiles.%s.claude.effort: %w", name, err)
	}

	if len(p.Roles) > 0 {
		roleNames := make([]string, 0, len(p.Roles))
		for rName := range p.Roles {
			roleNames = append(roleNames, rName)
		}
		slices.Sort(roleNames)

		for _, rName := range roleNames {
			if rName == "" {
				return fmt.Errorf("%w: profiles.%s.roles contains empty role name", secerr.ErrValidation, name)
			}
			role := p.Roles[rName]
			if role.Provider != "" {
				if err := role.Provider.Validate(); err != nil {
					return fmt.Errorf("profiles.%s.roles.%s.provider: %w", name, rName, err)
				}
			}
			effProvider := role.Provider
			if effProvider == "" {
				effProvider = p.Provider
			}
			if role.Model != "" {
				if err := ValidateModel(role.Model); err != nil {
					return fmt.Errorf("profiles.%s.roles.%s.model: %w", name, rName, err)
				}
			}
			if effProvider == ProviderOllama && role.Model == "" && p.Model == "" {
				return fmt.Errorf("%w: profiles.%s.roles.%s.model is required when role provider is ollama", secerr.ErrValidation, name, rName)
			}
			if role.Timeout < 0 {
				return fmt.Errorf("%w: profiles.%s.roles.%s.timeout must be >= 0 (got %s)", secerr.ErrValidation, name, rName, role.Timeout)
			}
			if err := role.Claude.Effort.Validate(); err != nil {
				return fmt.Errorf("profiles.%s.roles.%s.claude.effort: %w", name, rName, err)
			}
		}
	}

	return nil
}
