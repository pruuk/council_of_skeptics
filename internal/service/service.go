// Package service implements the shared, stdout-free application core for
// Council of Skeptics (review, estimate, probe, stage, and charter listing).
// Both internal/cli and internal/mcpserver consume Service directly.
package service

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// Service executes stdout-free Council of Skeptics operations with injectable
// dependencies for testing and embedding.
type Service struct {
	// ProviderFactory constructs a Provider from ProviderConfig. Defaults to provider.New.
	ProviderFactory func(cfg provider.ProviderConfig) (provider.Provider, error)
	// LoadOptionsHook allows tests to customize config.LoadOptions (e.g. DisableUserConfig, Getenv).
	LoadOptionsHook func(opts *config.LoadOptions)
	// OnWorkspace is an optional observer invoked with a staged workspace directory before Close().
	// Implementations MUST be concurrency-safe when Service is used under concurrent MCP calls.
	OnWorkspace func(dir string)
}

// Default returns a Service wired with production defaults.
func Default() *Service {
	return &Service{
		ProviderFactory: provider.New,
	}
}

func (s *Service) providerFactory() func(provider.ProviderConfig) (provider.Provider, error) {
	if s != nil && s.ProviderFactory != nil {
		return s.ProviderFactory
	}
	return provider.New
}

func (s *Service) buildLoadOptions(opts config.LoadOptions) config.LoadOptions {
	if s != nil && s.LoadOptionsHook != nil {
		s.LoadOptionsHook(&opts)
	}
	return opts
}

func (s *Service) notifyWorkspace(dir string) {
	if s != nil && s.OnWorkspace != nil {
		s.OnWorkspace(dir)
	}
}

// syncWriter wraps an io.Writer with a mutex so RetryProvider.OnRetry,
// review.Request.Stderr, and concurrent MCP tool handlers can write without data races.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewSyncWriter returns a concurrency-safe io.Writer wrapping w.
// It is idempotent: if w is already a *syncWriter, w is returned directly;
// if w is nil, io.Discard is returned.
func NewSyncWriter(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	if sw, ok := w.(*syncWriter); ok {
		return sw
	}
	return &syncWriter{w: w}
}

func (sw *syncWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}

// ValidateTrustedConfig runs Phase-1 trusted-only config loading (AllowRepoConfig: false)
// to verify that an explicit config path exists, is valid YAML, and passes all schema checks.
func (s *Service) ValidateTrustedConfig(configPath string) error {
	trustedOpts := s.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: configPath,
	})
	_, err := config.Load(trustedOpts)
	return err
}

// ModeCheckRequest configures ResolveEffectiveMode for pre-flight mode resolution
// (used by MCP's --root implicit-CWD guard when repo is omitted).
type ModeCheckRequest struct {
	ConfigPath string
	Mode       string
	Kind       string
	RepoRoot   string
	Targets    []string
	DiffSpec   string
}

// ResolveEffectiveMode runs Phase-1 trusted config loading plus estimator.ClassifyInputsWithKind
// to determine whether a call resolves to CAR or BAR.
func (s *Service) ResolveEffectiveMode(req ModeCheckRequest) (evidence.Mode, error) {
	if err := validateRepoRoot(req.RepoRoot); err != nil {
		return "", err
	}
	if err := validateNonBlankSlice("targets", req.Targets); err != nil {
		return "", err
	}
	targets := req.Targets
	if req.RepoRoot != "" && len(targets) > 0 {
		targets, _, _ = resolveRepoRelativeStagePaths(req.RepoRoot, targets, nil)
	}
	cls, err := estimator.ClassifyInputsWithKind(targets, req.DiffSpec, req.RepoRoot, req.Kind)
	if err != nil {
		return "", err
	}
	trustedOpts := s.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: req.ConfigPath,
		CLI: config.CLIOverrides{
			Mode: req.Mode,
		},
	})
	trustedCfg, err := config.Load(trustedOpts)
	if err != nil {
		return "", err
	}
	effectiveMode := resolveModeFallback(trustedCfg.DefaultMode, fallbackEstimate, cls.RecommendedMode)
	if err := effectiveMode.Validate(); err != nil {
		return "", err
	}
	return effectiveMode, nil
}

func validateNonBlankSlice(fieldName string, vals []string) error {
	for i, v := range vals {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%w: %s[%d] must not be empty or whitespace", secerr.ErrValidation, fieldName, i)
		}
	}
	return nil
}

func validateRepoRoot(repoRoot string) error {
	if repoRoot != "" && strings.TrimSpace(repoRoot) == "" {
		return fmt.Errorf("%w: repo must not be whitespace-only", secerr.ErrValidation)
	}
	return nil
}

func validateStageInputs(repoRoot string, targets, rules []string, task, taskFile string, maxInlineBytes int64) error {
	if err := validateRepoRoot(repoRoot); err != nil {
		return err
	}
	if err := validateNonBlankSlice("targets", targets); err != nil {
		return err
	}
	if err := validateNonBlankSlice("rules", rules); err != nil {
		return err
	}
	if task != "" && taskFile != "" {
		return fmt.Errorf("%w: task and task_file are mutually exclusive", secerr.ErrValidation)
	}
	if maxInlineBytes < 0 {
		return fmt.Errorf("%w: max_inline_bytes must be >= 0 (got %d)", secerr.ErrValidation, maxInlineBytes)
	}
	return nil
}

func validateProviderParams(profile, prov, model string, timeout time.Duration, maxRetries *int) error {
	if profile != "" && prov != "" {
		return fmt.Errorf("%w: profile and provider are mutually exclusive", secerr.ErrValidation)
	}
	if timeout < 0 {
		return fmt.Errorf("%w: timeout must be >= 0 (got %s)", secerr.ErrValidation, timeout)
	}
	if maxRetries != nil && *maxRetries < 0 {
		return fmt.Errorf("%w: max_retries must be >= 0 (got %d)", secerr.ErrValidation, *maxRetries)
	}
	if model != "" {
		if err := config.ValidateModel(model); err != nil {
			return err
		}
	}
	if prov != "" {
		pt := config.ProviderType(strings.TrimSpace(prov))
		if pt == config.ProviderCLI {
			return fmt.Errorf("%w: provider \"cli\" is not supported directly; define a provider: cli profile in trusted config.yaml and select it via profile", secerr.ErrValidation)
		}
		if err := pt.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func validatePanelBounds(maxReviewers, maxConcurrency *int, access review.AccessPolicy) (review.AccessPolicy, error) {
	if maxReviewers != nil && *maxReviewers <= 0 {
		return "", fmt.Errorf("%w: max_reviewers must be > 0 (got %d)", secerr.ErrValidation, *maxReviewers)
	}
	if maxConcurrency != nil && *maxConcurrency <= 0 {
		return "", fmt.Errorf("%w: max_concurrency must be > 0 (got %d)", secerr.ErrValidation, *maxConcurrency)
	}
	if access == "" {
		return review.AccessAuto, nil
	}
	return review.ParseAccessPolicy(string(access))
}
