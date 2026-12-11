package service

import (
	"fmt"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ListChartersRequest configures charter catalog discovery and filtering.
type ListChartersRequest struct {
	ConfigPath string
	RepoRoot   string
	Mode       string // "", "bar", or "car" ("auto" rejected with ErrValidation)
	TargetKind string // "", "code", "spec", or "copy"
}

// CharterSummary is the deterministic JSON summary of a built-in or repo-local charter.
type CharterSummary struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Group             string   `json:"group"`
	Source            string   `json:"source"`
	Targets           string   `json:"targets"`
	KeyQuestion       string   `json:"key_question"`
	ActivationSignals []string `json:"activation_signals"`
}

// ListChartersResult is the structured JSON response for ListCharters.
type ListChartersResult struct {
	Charters []CharterSummary `json:"charters"`
}

// ListCharters returns the built-in charters and, when RepoRoot is provided and
// permitted by mode and trusted config DefaultMode, valid CAR repo-local charters
// from .skeptics/charters/*.yaml, filtered by optional Mode and TargetKind.
func (s *Service) ListCharters(req ListChartersRequest) (ListChartersResult, error) {
	if err := validateRepoRoot(req.RepoRoot); err != nil {
		return ListChartersResult{}, err
	}
	if req.Mode != "" {
		if err := evidence.Mode(req.Mode).Validate(); err != nil {
			return ListChartersResult{}, err
		}
	}
	if req.TargetKind != "" {
		tk := charter.TargetKind(req.TargetKind)
		if tk != charter.TargetCode && tk != charter.TargetSpec && tk != charter.TargetCopy {
			return ListChartersResult{}, fmt.Errorf("%w: invalid target_kind %q (must be %q, %q, or %q)", secerr.ErrValidation, req.TargetKind, charter.TargetCode, charter.TargetSpec, charter.TargetCopy)
		}
	}

	// Phase-1 trusted config lookup (policyNever) to read trusted DefaultMode.
	trustedCfg, err := config.Load(s.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: req.ConfigPath,
	}))
	if err != nil {
		return ListChartersResult{}, err
	}

	builtins, err := charter.LoadBuiltins()
	if err != nil {
		return ListChartersResult{}, err
	}

	catalog := make([]charter.Charter, 0, len(builtins))
	catalog = append(catalog, builtins...)

	if req.RepoRoot != "" {
		suppressRepo := req.Mode == string(evidence.ModeBAR) ||
			(req.Mode == "" && trustedCfg.DefaultMode == string(evidence.ModeBAR))
		if !suppressRepo {
			repoCharters, err := charter.LoadRepoCharters(req.RepoRoot, builtins)
			if err != nil {
				return ListChartersResult{}, err
			}
			catalog = append(catalog, repoCharters...)
		}
	}

	out := make([]CharterSummary, 0, len(catalog))
	for _, c := range catalog {
		if !matchesCharterFilter(c, req.Mode, charter.TargetKind(req.TargetKind)) {
			continue
		}
		sigs := make([]string, len(c.ActivationSignals))
		copy(sigs, c.ActivationSignals)
		out = append(out, CharterSummary{
			ID:                c.ID,
			Name:              c.Name,
			Group:             string(c.Group),
			Source:            string(c.Source),
			Targets:           string(c.Targets),
			KeyQuestion:       c.KeyQuestion,
			ActivationSignals: sigs,
		})
	}

	return ListChartersResult{Charters: out}, nil
}

func matchesCharterFilter(c charter.Charter, mode string, targetKind charter.TargetKind) bool {
	switch {
	case mode == "" && targetKind == "":
		return true
	case mode != "" && targetKind != "":
		return c.CompatibleWith(mode, targetKind)
	case mode != "":
		return c.CompatibleWith(mode, charter.TargetCode) || c.CompatibleWith(mode, charter.TargetSpec) || c.CompatibleWith(mode, charter.TargetCopy)
	default: // targetKind != ""
		return c.CompatibleWith(string(evidence.ModeCAR), targetKind) || c.CompatibleWith(string(evidence.ModeBAR), targetKind)
	}
}
