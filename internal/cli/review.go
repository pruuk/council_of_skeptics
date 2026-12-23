package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func (r *Runner) runReview(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath     string
		sf             stageFlags
		pf             providerFlags
		plf            panelFlags
		maxConcurrency int
		outPath        string
		jsonOutPath    string
		failOnRaw      string
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	sf.register(fs)
	pf.register(fs)
	plf.register(fs)
	fs.IntVar(&maxConcurrency, "max-concurrency", 0, "Maximum concurrent Stage 2/3 reviewers (default: 1 for ollama, 3 otherwise)")
	fs.StringVar(&outPath, "out", "", "Write Markdown report to file instead of stdout")
	fs.StringVar(&jsonOutPath, "json-out", "", "Write versioned JSON report artifact (schema_version: 1) to file")
	fs.StringVar(&failOnRaw, "fail-on", "", "Exit with code 4 if any Tier 1 Finding meets/exceeds severity: critical, high, medium, low")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	if err := sf.validate(fs); err != nil {
		return err
	}
	if err := pf.validate(fs); err != nil {
		return err
	}
	accessPolicy, err := plf.validate(fs)
	if err != nil {
		return err
	}

	var outSet, jsonOutSet, failOnSet, maxConcurrencySet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "out":
			outSet = true
		case "json-out":
			jsonOutSet = true
		case "fail-on":
			failOnSet = true
		case "max-concurrency":
			maxConcurrencySet = true
		}
	})
	if maxConcurrencySet && maxConcurrency <= 0 {
		return fmt.Errorf("%w: --max-concurrency must be > 0 (got %d)", secerr.ErrValidation, maxConcurrency)
	}
	if outSet && strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("%w: --out must not be empty or whitespace", secerr.ErrValidation)
	}
	if jsonOutSet && strings.TrimSpace(jsonOutPath) == "" {
		return fmt.Errorf("%w: --json-out must not be empty or whitespace", secerr.ErrValidation)
	}
	if failOnSet && strings.TrimSpace(failOnRaw) == "" {
		return fmt.Errorf("%w: --fail-on must not be empty or whitespace", secerr.ErrValidation)
	}

	var failOnThreshold review.Severity
	if failOnSet {
		sev, err := report.ParseFailOn(failOnRaw)
		if err != nil {
			return err
		}
		failOnThreshold = sev
	}

	var outCanon, jsonCanon string
	if outSet {
		c, err := validateOutputPath("--out", outPath)
		if err != nil {
			return err
		}
		outCanon = c
	}
	if jsonOutSet {
		c, err := validateOutputPath("--json-out", jsonOutPath)
		if err != nil {
			return err
		}
		jsonCanon = c
	}
	if outSet && jsonOutSet && outCanon == jsonCanon {
		return fmt.Errorf("%w: --out and --json-out must not resolve to the same path (%q)", secerr.ErrValidation, outPath)
	}

	var maxConcOverride *int
	if maxConcurrencySet {
		v := maxConcurrency
		maxConcOverride = &v
	}

	out, err := r.service().Review(ctx, service.ReviewRequest{
		ConfigPath:     configPath,
		Mode:           sf.mode,
		Kind:           plf.kind,
		RepoRoot:       sf.repoRoot,
		Targets:        []string(sf.targets),
		DiffSpec:       sf.diffSpec,
		Rules:           []string(sf.rules),
		FocusPaths:      []string(sf.focusPaths),
		ExcludeGlobs:    []string(sf.excludeGlobs),
		Task:            sf.task,
		TaskFile:        sf.taskFile,
		MaxInlineBytes:  sf.maxInlineBytes,
		SectionMaxBytes: plf.sectionBytes,
		KeepStage:       sf.keepStage,
		Profile:        pf.profile,
		Provider:       pf.provider,
		Model:          pf.model,
		Timeout:        pf.timeout,
		MaxRetries:     pf.maxRetriesOverride(),
		Charters:       []string(plf.charters),
		MaxReviewers:   plf.maxReviewersOverride(),
		MaxConcurrency: maxConcOverride,
		Lite:           plf.lite,
		AccessPolicy:   accessPolicy,
	}, stderr)
	if err != nil {
		return err
	}

	res := out.Result

	// Write --json-out BEFORE --out / stdout so a JSON I/O failure leaves zero
	// partial output on stdout and exits 1 (never 4).
	if jsonOutSet {
		jsonBytes, err := report.RenderJSON(res)
		if err != nil {
			return fmt.Errorf("render --json-out: %w", err)
		}
		if err := os.WriteFile(jsonOutPath, jsonBytes, 0o644); err != nil {
			return fmt.Errorf("write --json-out %q: %w", jsonOutPath, err)
		}
	}

	md := report.RenderMarkdown(res)
	if outSet {
		if err := os.WriteFile(outPath, []byte(md), 0o644); err != nil {
			return fmt.Errorf("write --out %q: %w", outPath, err)
		}
	} else {
		if _, err := io.WriteString(stdout, md); err != nil {
			return fmt.Errorf("write markdown report to stdout: %w", err)
		}
	}

	// Evaluate --fail-on ONLY after all outputs have been written cleanly.
	if failOnSet {
		if err := report.CheckFailOn(res, failOnThreshold); err != nil {
			return err
		}
	}

	return nil
}

// validateOutputPath canonicalizes rawPath for collision detection and rejects
// existing directories, missing parent directories, and non-directory parents
// upfront with secerr.ErrValidation.
func validateOutputPath(flagName, rawPath string) (string, error) {
	abs, err := filepath.Abs(rawPath)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %s path %q: %v", secerr.ErrValidation, flagName, rawPath, err)
	}

	var canonical string
	info, statErr := os.Stat(abs)
	switch {
	case statErr == nil:
		if info.IsDir() {
			return "", fmt.Errorf("%w: %s path %q is a directory", secerr.ErrValidation, flagName, rawPath)
		}
		resolved, evalErr := filepath.EvalSymlinks(abs)
		if evalErr != nil {
			return "", fmt.Errorf("%w: canonicalize %s path %q: %v", secerr.ErrValidation, flagName, rawPath, evalErr)
		}
		canonical = resolved

	case os.IsNotExist(statErr):
		parent := filepath.Dir(abs)
		parentInfo, pErr := os.Stat(parent)
		if pErr != nil {
			return "", fmt.Errorf("%w: %s parent directory %q does not exist: %v", secerr.ErrValidation, flagName, parent, pErr)
		}
		if !parentInfo.IsDir() {
			return "", fmt.Errorf("%w: %s parent path %q is not a directory", secerr.ErrValidation, flagName, parent)
		}
		resolvedParent, evalErr := filepath.EvalSymlinks(parent)
		if evalErr != nil {
			return "", fmt.Errorf("%w: canonicalize %s parent %q: %v", secerr.ErrValidation, flagName, parent, evalErr)
		}
		canonical = filepath.Join(resolvedParent, filepath.Base(abs))

	default:
		return "", fmt.Errorf("%w: invalid %s path %q: %v", secerr.ErrValidation, flagName, rawPath, statErr)
	}

	canonical = filepath.Clean(canonical)
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	return canonical, nil
}
