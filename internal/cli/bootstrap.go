package cli

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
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
	kind            string
	charters        charterListFlag
	maxReviewers    int
	maxReviewersSet bool
	lite            bool
	accessRaw       string
	sectionBytes    int64
}

func (plf *panelFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&plf.kind, "kind", "", "Target kind override: auto, code, spec, or copy")
	fs.Var(&plf.charters, "charters", "Comma-separated or repeatable charter IDs to run")
	fs.IntVar(&plf.maxReviewers, "max-reviewers", 0, "Maximum number of reviewers to select (default from config: 6)")
	fs.BoolVar(&plf.lite, "lite", false, "Low-token mode: cap default panel to 3 reviewers, skip Stage 3 cross-challenge, and use cheaper provider models")
	fs.StringVar(&plf.accessRaw, "access", string(review.AccessAuto), "Workspace access policy: auto, inline, or read-only")
	fs.Int64Var(&plf.sectionBytes, "section-bytes", 0, "Optional per-section inline byte budget override for copy reviews (4096..393216; 0 = auto)")
}

func (plf *panelFlags) validate(fs *flag.FlagSet) (review.AccessPolicy, error) {
	var maxReviewersSet, accessSet, kindSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "max-reviewers":
			maxReviewersSet = true
		case "access":
			accessSet = true
		case "kind":
			kindSet = true
		}
	})
	plf.maxReviewersSet = maxReviewersSet
	if maxReviewersSet && plf.maxReviewers <= 0 {
		return "", fmt.Errorf("%w: --max-reviewers must be > 0 (got %d)", secerr.ErrValidation, plf.maxReviewers)
	}
	if accessSet && strings.TrimSpace(plf.accessRaw) == "" {
		return "", fmt.Errorf("%w: --access must not be empty or whitespace", secerr.ErrValidation)
	}
	if kindSet && strings.TrimSpace(plf.kind) == "" {
		return "", fmt.Errorf("%w: --kind must not be empty or whitespace", secerr.ErrValidation)
	}
	if plf.kind != "" {
		if _, err := estimator.ParseKindOverride(plf.kind); err != nil {
			return "", err
		}
	}
	if err := evidence.ValidateSectionMaxBytes(plf.sectionBytes); err != nil {
		return "", err
	}
	accessPolicy, err := review.ParseAccessPolicy(plf.accessRaw)
	if err != nil {
		return "", err
	}
	return accessPolicy, nil
}

func (plf *panelFlags) maxReviewersOverride() *int {
	if !plf.maxReviewersSet {
		return nil
	}
	v := plf.maxReviewers
	return &v
}

// stageFlags holds shared Stage 1 staging flags for stage, estimate, and review.
type stageFlags struct {
	mode           string
	targets        stringSliceFlag
	diffSpec       string
	task           string
	taskFile       string
	rules          stringSliceFlag
	focusPaths     stringSliceFlag
	excludeGlobs   stringSliceFlag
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
	fs.Var(&sf.focusPaths, "focus", "Repo-relative file or directory path to prioritize in CAR Tier 1 (repeatable, max 200)")
	fs.Var(&sf.excludeGlobs, "exclude-glob", "Portable glob pattern to exclude from CAR git diff and repo staging (repeatable, max 64 total)")
	fs.StringVar(&sf.repoRoot, "repo", "", "Repository root directory (CAR mode defaults to '.'; relative paths resolve against repo first, then CWD)")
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
	if _, err := evidence.ValidateExcludeGlobs([]string(sf.excludeGlobs)); err != nil {
		return err
	}
	return nil
}

// providerFlags holds shared provider/profile selection flags for probe, estimate, and review.
type providerFlags struct {
	profile       string
	provider      string
	model         string
	timeout       time.Duration
	maxRetries    int
	maxRetriesSet bool
}

func (pf *providerFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&pf.profile, "profile", "", "Named provider profile from config (mutually exclusive with --provider)")
	fs.StringVar(&pf.provider, "provider", "", "Direct provider: claude, gemini, agy, ollama, or mock (mutually exclusive with --profile)")
	fs.StringVar(&pf.model, "model", "", "Override provider model")
	fs.DurationVar(&pf.timeout, "timeout", 0, "Per-provider-call timeout (per reviewer per stage, e.g. 5m, 10m; default scales by scope tier: 3m small, 5m standard, 10m large)")
	fs.IntVar(&pf.maxRetries, "max-retries", 0, "Maximum transient provider retry attempts (default from config: 3; 0 disables retries)")
}

func (pf *providerFlags) validate(fs *flag.FlagSet) error {
	if pf.profile != "" && pf.provider != "" {
		return fmt.Errorf("%w: --profile and --provider are mutually exclusive", secerr.ErrValidation)
	}

	var timeoutSet, maxRetriesSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "timeout":
			timeoutSet = true
		case "max-retries":
			maxRetriesSet = true
		}
	})
	pf.maxRetriesSet = maxRetriesSet

	if timeoutSet && pf.timeout <= 0 {
		return fmt.Errorf("%w: --timeout must be > 0 (got %s)", secerr.ErrValidation, pf.timeout)
	}
	if maxRetriesSet && pf.maxRetries < 0 {
		return fmt.Errorf("%w: --max-retries must be >= 0 (got %d)", secerr.ErrValidation, pf.maxRetries)
	}

	if pf.model != "" {
		if err := config.ValidateModel(pf.model); err != nil {
			return err
		}
	}

	if pf.provider != "" {
		pt := config.ProviderType(pf.provider)
		if pt == config.ProviderCLI {
			return fmt.Errorf("%w: --provider cli is not supported directly; define a provider: cli profile in trusted config.yaml and use --profile", secerr.ErrValidation)
		}
		if err := pt.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (pf *providerFlags) maxRetriesOverride() *int {
	if !pf.maxRetriesSet {
		return nil
	}
	v := pf.maxRetries
	return &v
}
