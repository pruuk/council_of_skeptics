// Package charter defines declarative reviewer charters, strict YAML parsing,
// embedded built-in charters, hardened repo-local charter loading, and
// mode/target-aware charter selection.
package charter

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// Source identifies where a charter was loaded from.
type Source string

const (
	SourceBuiltin Source = "builtin"
	SourceRepo    Source = "repo"
)

// Group classifies a charter as either Core or Specialist.
type Group string

const (
	GroupCore       Group = "core"
	GroupSpecialist Group = "specialist"
)

// Validate checks that the charter group is a supported enum value.
func (g Group) Validate() error {
	switch g {
	case GroupCore, GroupSpecialist:
		return nil
	default:
		return fmt.Errorf("%w: invalid charter group %q (must be %q or %q)", secerr.ErrValidation, g, GroupCore, GroupSpecialist)
	}
}

// TargetKind declares which review artifact kinds a charter supports.
type TargetKind string

const (
	TargetBoth TargetKind = "both"
	TargetCode TargetKind = "code"
	TargetSpec TargetKind = "spec"
	TargetCopy TargetKind = "copy"
)

// Validate checks that the charter target kind is a supported enum value.
func (t TargetKind) Validate() error {
	switch t {
	case TargetBoth, TargetCode, TargetSpec, TargetCopy:
		return nil
	default:
		return fmt.Errorf("%w: invalid charter targets %q (must be %q, %q, %q, or %q)", secerr.ErrValidation, t, TargetBoth, TargetCode, TargetSpec, TargetCopy)
	}
}

// CopyDomainMismatch reports whether charterTargets and targetKind disagree on
// the editorial copy domain (one is TargetCopy while the other is not).
func CopyDomainMismatch(charterTargets, targetKind TargetKind) bool {
	return (charterTargets == TargetCopy) != (targetKind == TargetCopy)
}

// Charter is the declarative specification for a single adversarial reviewer.
type Charter struct {
	ID                string     `yaml:"id"`
	Name              string     `yaml:"name"`
	Group             Group      `yaml:"group"`
	Targets           TargetKind `yaml:"targets"`
	Source            Source     `yaml:"-"`
	Mission           string     `yaml:"mission"`
	KeyQuestion       string     `yaml:"key_question"`
	Exclusions        []string   `yaml:"exclusions"`
	ActivationSignals []string   `yaml:"activation_signals,omitempty"`
	Checklist         []string   `yaml:"checklist"`
	Stage3Guidance    string     `yaml:"stage3_guidance,omitempty"`
}

// CompatibleWith reports whether the charter may run for the given review mode
// ("bar" or "car") and classified review targetKind (TargetSpec, TargetCode, or TargetCopy).
// Invalid modes or targetKinds fail closed (return false). TargetCopy is strictly
// isolated from TargetBoth/TargetCode/TargetSpec.
func (c Charter) CompatibleWith(mode string, targetKind TargetKind) bool {
	if CopyDomainMismatch(c.Targets, targetKind) {
		return false
	}
	switch mode {
	case "bar":
		switch targetKind {
		case TargetSpec:
			return c.Targets == TargetBoth || c.Targets == TargetSpec
		case TargetCode:
			return c.Targets == TargetBoth
		case TargetCopy:
			return c.Targets == TargetCopy
		default:
			return false
		}
	case "car":
		switch targetKind {
		case TargetSpec:
			return c.Targets == TargetBoth || c.Targets == TargetSpec
		case TargetCode:
			return c.Targets == TargetBoth || c.Targets == TargetCode
		case TargetCopy:
			return c.Targets == TargetCopy
		default:
			return false
		}
	default:
		return false
	}
}

var idSlugPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// Validate enforces all structural and semantic invariants on a Charter.
func (c Charter) Validate() error {
	if !idSlugPattern.MatchString(c.ID) {
		return fmt.Errorf("%w: invalid charter id %q (must match ^[a-z0-9-]+$)", secerr.ErrValidation, c.ID)
	}
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("%w: charter %q: name must not be empty", secerr.ErrValidation, c.ID)
	}
	if err := c.Group.Validate(); err != nil {
		return fmt.Errorf("charter %q: %w", c.ID, err)
	}
	if err := c.Targets.Validate(); err != nil {
		return fmt.Errorf("charter %q: %w", c.ID, err)
	}
	if strings.TrimSpace(c.Mission) == "" {
		return fmt.Errorf("%w: charter %q: mission must not be empty", secerr.ErrValidation, c.ID)
	}
	if strings.TrimSpace(c.KeyQuestion) == "" {
		return fmt.Errorf("%w: charter %q: key_question must not be empty", secerr.ErrValidation, c.ID)
	}
	if err := validateRequiredList(c.ID, "exclusions", c.Exclusions); err != nil {
		return err
	}
	if err := validateRequiredList(c.ID, "checklist", c.Checklist); err != nil {
		return err
	}
	for i, sig := range c.ActivationSignals {
		if strings.TrimSpace(sig) == "" {
			return fmt.Errorf("%w: charter %q: activation_signals[%d] must not be blank", secerr.ErrValidation, c.ID, i)
		}
	}
	return nil
}

func validateRequiredList(id, field string, items []string) error {
	if len(items) == 0 {
		return fmt.Errorf("%w: charter %q: %s must not be empty", secerr.ErrValidation, id, field)
	}
	for i, item := range items {
		if strings.TrimSpace(item) == "" {
			return fmt.Errorf("%w: charter %q: %s[%d] must not be blank", secerr.ErrValidation, id, field, i)
		}
	}
	return nil
}
