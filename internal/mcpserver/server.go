package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

const (
	minMaxConcurrency = 1
	maxMaxConcurrency = 16
	minMaxReviewers   = 1
	maxMaxReviewers   = 20
	minMaxRetries     = 0
	maxMaxRetries     = 5
	maxCallerTimeout = 30 * time.Minute

	// MaxInlineMCPReportBytes caps the inline Markdown text returned by
	// skeptics_review and skeptics_get_review when SaveReports is enabled and
	// the full report has been durably written to disk.
	MaxInlineMCPReportBytes = 24 << 10
)

// Backend is the narrow stdout-free application interface consumed by the MCP
// server. *service.Service satisfies Backend directly.
type Backend interface {
	ValidateTrustedConfig(configPath string) error
	ResolveEffectiveMode(req service.ModeCheckRequest) (evidence.Mode, error)
	Review(ctx context.Context, req service.ReviewRequest, stderr io.Writer) (service.ReviewOutput, error)
	Estimate(ctx context.Context, req service.EstimateRequest, stderr io.Writer) (service.EstimateJSON, error)
	Probe(ctx context.Context, req service.ProbeRequest, stderr io.Writer) (service.ProbeResult, error)
	ListCharters(req service.ListChartersRequest) (service.ListChartersResult, error)
}

var _ Backend = (*service.Service)(nil)

// Config configures an MCP Server instance.
type Config struct {
	// ConfigPath is an optional server-pinned trusted YAML config file.
	// Never exposed in MCP tool inputs.
	ConfigPath string
	// Roots is an optional allowlist of host directories. When non-empty,
	// all tool-supplied host paths (and implicit CWD repo) must resolve inside
	// at least one configured root.
	Roots []string
	// MaxConcurrentReviews caps simultaneous skeptics_review and async review
	// executions. 0 means unlimited (default); negative values are rejected at startup.
	MaxConcurrentReviews int
	// SaveReports enables server-side auto-saving of completed Markdown review
	// reports into a confined skeptics-reviews/ subfolder (or an optional
	// caller-supplied report_dir confined inside --root, or inside repo when
	// --root is unset).
	SaveReports bool
	// Version is reported in MCP Implementation metadata (defaults to "dev").
	Version string
}

// Server wraps an official *mcp.Server with Council of Skeptics trust-boundary
// enforcement, concurrency control, and graceful handler drain on shutdown.
type Server struct {
	cfg            Config
	backend        Backend
	allowlist      *RootAllowlist
	stderr         io.Writer
	reviewSem      chan struct{}
	mcpServer      *mcp.Server
	jobs           *jobStore
	activeHandlers sync.WaitGroup

	baseCtxMu sync.RWMutex
	baseCtx   context.Context
}

// NewServer validates startup configuration and returns a ready MCP Server
// with all 7 Council of Skeptics tools registered.
func NewServer(cfg Config, backend Backend, stderr io.Writer) (*Server, error) {
	if backend == nil {
		return nil, fmt.Errorf("%w: backend must not be nil", secerr.ErrValidation)
	}
	if cfg.MaxConcurrentReviews < 0 {
		return nil, fmt.Errorf("%w: max-concurrent-reviews must be >= 0 (got %d)", secerr.ErrValidation, cfg.MaxConcurrentReviews)
	}
	allowlist, err := ParseRoots(cfg.Roots)
	if err != nil {
		return nil, err
	}
	if cfg.ConfigPath != "" {
		if err := backend.ValidateTrustedConfig(cfg.ConfigPath); err != nil {
			return nil, err
		}
	}

	version := cfg.Version
	if version == "" {
		version = "dev"
	}

	s := &Server{
		cfg:       cfg,
		backend:   backend,
		allowlist: allowlist,
		stderr:    service.NewSyncWriter(stderr),
		jobs:      newJobStore(),
		baseCtx:   context.Background(),
	}
	if cfg.MaxConcurrentReviews > 0 {
		s.reviewSem = make(chan struct{}, cfg.MaxConcurrentReviews)
	}

	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    "skeptics-council",
		Version: version,
	}, nil)

	s.registerTools()
	return s, nil
}

// MCPServer returns the underlying official SDK *mcp.Server.
func (s *Server) MCPServer() *mcp.Server {
	return s.mcpServer
}

// Wait blocks until all active tool handler invocations have completed cleanup.
func (s *Server) Wait() {
	s.activeHandlers.Wait()
}

func (s *Server) setBaseCtx(ctx context.Context) {
	s.baseCtxMu.Lock()
	s.baseCtx = ctx
	s.baseCtxMu.Unlock()
}

func (s *Server) getBaseCtx() context.Context {
	s.baseCtxMu.RLock()
	defer s.baseCtxMu.RUnlock()
	return s.baseCtx
}

func mergeContext(reqCtx, srvCtx context.Context) (context.Context, context.CancelFunc) {
	if srvCtx == nil || srvCtx == reqCtx {
		return reqCtx, func() {}
	}
	ctx, cancel := context.WithCancelCause(reqCtx)
	stop := context.AfterFunc(srvCtx, func() {
		cancel(context.Cause(srvCtx))
	})
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

type reviewInput struct {
	Targets        []string `json:"targets,omitempty"`
	Repo           string   `json:"repo,omitempty"`
	Diff           string   `json:"diff,omitempty"`
	Rules          []string `json:"rules,omitempty"`
	FocusPaths     []string `json:"focus_paths,omitempty"`
	ExcludeGlobs   []string `json:"exclude_globs,omitempty"`
	Task           string   `json:"task,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Access         string   `json:"access,omitempty"`
	Profile        string   `json:"profile,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model,omitempty"`
	Charters       []string `json:"charters,omitempty"`
	MaxReviewers   *int     `json:"max_reviewers,omitempty"`
	MaxConcurrency *int     `json:"max_concurrency,omitempty"`
	Lite           bool     `json:"lite,omitempty"`
	Timeout        string   `json:"timeout,omitempty"`
	MaxRetries     *int     `json:"max_retries,omitempty"`
	SectionBytes   int64    `json:"section_bytes,omitempty"`
	IncludeJSON    bool     `json:"include_json,omitempty"`
	ReportDir      string   `json:"report_dir,omitempty"`
}

type estimateInput struct {
	Targets      []string `json:"targets,omitempty"`
	Repo         string   `json:"repo,omitempty"`
	Diff         string   `json:"diff,omitempty"`
	Rules        []string `json:"rules,omitempty"`
	FocusPaths   []string `json:"focus_paths,omitempty"`
	ExcludeGlobs []string `json:"exclude_globs,omitempty"`
	Task         string   `json:"task,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Access       string   `json:"access,omitempty"`
	Profile      string   `json:"profile,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	Model        string   `json:"model,omitempty"`
	Charters     []string `json:"charters,omitempty"`
	MaxReviewers *int     `json:"max_reviewers,omitempty"`
	Lite         bool     `json:"lite,omitempty"`
	Timeout      string   `json:"timeout,omitempty"`
	MaxRetries   *int     `json:"max_retries,omitempty"`
	SectionBytes int64    `json:"section_bytes,omitempty"`
}

type listChartersInput struct {
	Repo       string `json:"repo,omitempty"`
	Mode       string `json:"mode,omitempty"`
	TargetKind string `json:"target_kind,omitempty"`
}

type probeInput struct {
	Mode       string `json:"mode,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Timeout    string `json:"timeout,omitempty"`
	MaxRetries *int   `json:"max_retries,omitempty"`
}

func (s *Server) registerTools() {
	mcp.AddTool[reviewInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_review",
		Description: "Run a synchronous multi-stage Skeptics' Council adversarial review (BAR for blind spec/plan review, Plan CAR auto-selected when repo is provided with spec/plan targets under mode 'auto', or CAR for context-aware code review) " +
			"and return a deduplicated 3-tier Markdown report (plus optional schema_version: 1 JSON report when include_json is true). " +
			"For thorough multi-reviewer reviews that may exceed MCP host tool timeouts, prefer skeptics_start_review + skeptics_get_review instead. " +
			"Emits monotonic progress notifications per stage when the client supplies a progressToken.",
		InputSchema: reviewInputSchema(),
	}, s.handleReview)

	mcp.AddTool[reviewInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_start_review",
		Description: "Start an asynchronous multi-stage Skeptics' Council adversarial review (BAR, Plan CAR auto-selected when repo is provided with spec/plan targets under mode 'auto', or CAR) in the background and return a job_id immediately after a fast zero-LLM preflight. " +
			"Recommended for thorough multi-reviewer reviews to avoid MCP host tool-call timeouts; poll skeptics_get_review with the returned job_id.",
		InputSchema: reviewInputSchema(),
	}, s.handleStartReview)

	mcp.AddTool[getReviewInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_get_review",
		Description: fmt.Sprintf(
			"Long-poll an asynchronous review started by skeptics_start_review until completion, wait_seconds elapses (default %d, range 0..%d), or caller cancels. "+
				"Returns live stage progress JSON while running, the full Markdown (+ optional schema_version: 1 JSON) report once completed, or a categorized error if failed/canceled.",
			defaultWaitSeconds, maxWaitSeconds,
		),
		InputSchema: getReviewInputSchema(),
	}, s.handleGetReview)

	mcp.AddTool[cancelReviewInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_cancel_review",
		Description: "Cancel a running asynchronous review job started by skeptics_start_review, cleanly terminating provider subprocesses and staging cleanup, " +
			"and return its status JSON (idempotent for already-finished jobs).",
		InputSchema: cancelReviewInputSchema(),
	}, s.handleCancelReview)

	mcp.AddTool[estimateInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_estimate",
		Description: "Fast zero-LLM preflight check: preview resolved review mode (bar/car — including Plan CAR auto-selection when repo is provided with spec/plan targets under mode 'auto'), access policy, target kind, scope tier, matched activation signals, " +
			"signal match contexts, loaded repo charters, selected reviewers, adjudicator, and skipped reviewers with zero LLM calls.",
		InputSchema: estimateInputSchema(),
	}, s.handleEstimate)

	mcp.AddTool[listChartersInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_list_charters",
		Description: "List the 19 built-in Skeptics' Council charters (12 code/spec + 7 editorial copy) and, when repo is provided and permitted by mode and trusted config, " +
			"any valid CAR repo-local charters from .skeptics/charters/*.yaml.",
		InputSchema: listChartersInputSchema(),
	}, s.handleListCharters)

	mcp.AddTool[probeInput, any](s.mcpServer, &mcp.Tool{
		Name: "skeptics_probe",
		Description: "Verify LLM provider connectivity, isolation flags, and structured JSON output in BAR or CAR mode. " +
			"Never loads repo-local skeptics.yaml.",
		InputSchema: probeInputSchema(),
	}, s.handleProbe)
}

type preparedReview struct {
	req          service.ReviewRequest
	includeJSON  bool
	reportRoot   string
	reportRelDir string
}

func (s *Server) prepareReviewCall(in reviewInput) (preparedReview, error) {
	timeout, err := validateCallerBounds(in.MaxReviewers, in.MaxConcurrency, in.MaxRetries, in.Timeout, in.Provider)
	if err != nil {
		return preparedReview{}, err
	}
	if err := evidence.ValidateSectionMaxBytes(in.SectionBytes); err != nil {
		return preparedReview{}, err
	}
	if err := validateCommonInputs(in.Repo, in.Targets, in.Rules, in.Charters); err != nil {
		return preparedReview{}, err
	}

	resolvedRepo, resolvedTargets, resolvedRules, resolvedMode, fallbackWarnings, err := s.resolveAndCheckStagePaths(in.Repo, in.Targets, in.Rules, in.Diff, in.Mode, in.Kind)
	if err != nil {
		return preparedReview{}, err
	}

	reportRoot, reportRelDir, err := resolveAndValidateReportDir(in.ReportDir, resolvedRepo, s.allowlist, s.cfg.SaveReports)
	if err != nil {
		return preparedReview{}, err
	}

	return preparedReview{
		req: service.ReviewRequest{
			ConfigPath:      s.cfg.ConfigPath,
			Mode:            resolvedMode,
			Kind:            in.Kind,
			RepoRoot:        resolvedRepo,
			Targets:         resolvedTargets,
			DiffSpec:        in.Diff,
			Rules:           resolvedRules,
			FocusPaths:      in.FocusPaths,
			ExcludeGlobs:    in.ExcludeGlobs,
			Task:            in.Task,
			SectionMaxBytes: in.SectionBytes,
			Profile:         in.Profile,
			Provider:        in.Provider,
			Model:           in.Model,
			Timeout:         timeout,
			MaxRetries:      in.MaxRetries,
			Charters:        in.Charters,
			MaxReviewers:    in.MaxReviewers,
			MaxConcurrency:  in.MaxConcurrency,
			Lite:            in.Lite,
			AccessPolicy:    review.AccessPolicy(in.Access),
			RootPolicy:      s.allowlist.RootPolicy(),
			InitialWarnings: fallbackWarnings,
		},
		includeJSON:  in.IncludeJSON,
		reportRoot:   reportRoot,
		reportRelDir: reportRelDir,
	}, nil
}

func (s *Server) renderReviewContent(result review.Result, includeJSON bool, resolvedRepo string, resolvedTargets []string, reportRoot, reportRelDir string) (string, string, error) {
	fullMD := report.RenderMarkdown(result)
	var jsonStr string
	if includeJSON {
		renderJSONFn := report.RenderJSON
		if s.jobs != nil && s.jobs.renderJSON != nil {
			renderJSONFn = s.jobs.renderJSON
		}
		jsonBytes, err := renderJSONFn(result)
		if err != nil {
			return "", "", err
		}
		jsonStr = string(jsonBytes)
	}
	if s.cfg.SaveReports {
		savedPath, saveErr := saveReviewReport(resolvedRepo, resolvedTargets, reportRoot, reportRelDir, fullMD)
		if saveErr != nil {
			if s.stderr != nil {
				fmt.Fprintf(s.stderr, "warning: failed to auto-save review report: %v\n", saveErr)
			}
			return fullMD, jsonStr, nil
		}
		if savedPath != "" {
			fullBanner := fmt.Sprintf("> Saved report: `%s`\n\n", savedPath)
			if len(fullBanner)+len(fullMD) <= MaxInlineMCPReportBytes {
				return fullBanner + fullMD, jsonStr, nil
			}
			leanBanner := fmt.Sprintf(
				"> Full report saved to: `%s` (%d bytes; inline summary capped at %d bytes — read the saved file for complete Findings, Concerns, Observations, and Coverage Audit)\n\n",
				savedPath, len(fullMD), MaxInlineMCPReportBytes,
			)
			budget := MaxInlineMCPReportBytes - len(leanBanner)
			if budget < 0 {
				leanBanner = review.TruncateUTF8(leanBanner, MaxInlineMCPReportBytes)
				budget = 0
			}
			return leanBanner + report.RenderLeanSummary(result, budget), jsonStr, nil
		}
	}
	return fullMD, jsonStr, nil
}

func reviewResultContent(md, jsonStr string, includeJSON bool) []mcp.Content {
	content := []mcp.Content{
		&mcp.TextContent{Text: md},
	}
	if includeJSON {
		content = append(content, &mcp.TextContent{Text: jsonStr})
	}
	return content
}

func (s *Server) handleReview(ctx context.Context, req *mcp.CallToolRequest, in reviewInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	prep, err := s.prepareReviewCall(in)
	if err != nil {
		return toolErrorResult(err)
	}

	if s.reviewSem != nil {
		select {
		case s.reviewSem <- struct{}{}:
			defer func() { <-s.reviewSem }()
		default:
			return toolErrorResult(ErrBusy)
		}
	}

	emitter := newProgressEmitter(callCtx, req, s.stderr)
	if emitter != nil {
		prep.req.OnProgress = emitter.Emit
	}

	out, err := s.backend.Review(callCtx, prep.req, s.stderr)
	if err != nil {
		return toolErrorResult(err)
	}

	md, jsonStr, err := s.renderReviewContent(out.Result, prep.includeJSON, prep.req.RepoRoot, prep.req.Targets, prep.reportRoot, prep.reportRelDir)
	if err != nil {
		return toolErrorResult(err)
	}

	if emitter != nil {
		emitter.Emit(review.ProgressEvent{Stage: "stage5", Message: "Rendered review report"})
	}

	return &mcp.CallToolResult{
		Content: reviewResultContent(md, jsonStr, prep.includeJSON),
	}, nil, nil
}

func (s *Server) handleEstimate(ctx context.Context, _ *mcp.CallToolRequest, in estimateInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	timeout, err := validateCallerBounds(in.MaxReviewers, nil, in.MaxRetries, in.Timeout, in.Provider)
	if err != nil {
		return toolErrorResult(err)
	}
	if err := evidence.ValidateSectionMaxBytes(in.SectionBytes); err != nil {
		return toolErrorResult(err)
	}
	if err := validateCommonInputs(in.Repo, in.Targets, in.Rules, in.Charters); err != nil {
		return toolErrorResult(err)
	}

	resolvedRepo, resolvedTargets, resolvedRules, resolvedMode, fallbackWarnings, err := s.resolveAndCheckStagePaths(in.Repo, in.Targets, in.Rules, in.Diff, in.Mode, in.Kind)
	if err != nil {
		return toolErrorResult(err)
	}

	est, err := s.backend.Estimate(callCtx, service.EstimateRequest{
		ConfigPath:      s.cfg.ConfigPath,
		Mode:            resolvedMode,
		Kind:            in.Kind,
		RepoRoot:        resolvedRepo,
		Targets:         resolvedTargets,
		DiffSpec:        in.Diff,
		Rules:           resolvedRules,
		FocusPaths:      in.FocusPaths,
		ExcludeGlobs:    in.ExcludeGlobs,
		Task:            in.Task,
		SectionMaxBytes: in.SectionBytes,
		Profile:         in.Profile,
		Provider:        in.Provider,
		Model:           in.Model,
		Timeout:         timeout,
		MaxRetries:      in.MaxRetries,
		Charters:        in.Charters,
		MaxReviewers:    in.MaxReviewers,
		Lite:            in.Lite,
		AccessPolicy:    review.AccessPolicy(in.Access),
		RootPolicy:      s.allowlist.RootPolicy(),
		InitialWarnings: fallbackWarnings,
	}, s.stderr)
	if err != nil {
		return toolErrorResult(err)
	}

	data, err := json.MarshalIndent(est, "", "  ")
	if err != nil {
		return toolErrorResult(err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(data)},
		},
	}, nil, nil
}

func (s *Server) handleListCharters(ctx context.Context, _ *mcp.CallToolRequest, in listChartersInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	if in.Repo != "" && strings.TrimSpace(in.Repo) == "" {
		return toolErrorResult(fmt.Errorf("%w: repo must not be whitespace-only", secerr.ErrValidation))
	}

	resolvedRepo := in.Repo
	if resolvedRepo != "" && s.allowlist.Active() {
		var err error
		resolvedRepo, err = s.allowlist.ResolveAndCheck(resolvedRepo)
		if err != nil {
			return toolErrorResult(err)
		}
	}

	res, err := s.backend.ListCharters(service.ListChartersRequest{
		ConfigPath: s.cfg.ConfigPath,
		RepoRoot:   resolvedRepo,
		Mode:       in.Mode,
		TargetKind: in.TargetKind,
	})
	if err != nil {
		return toolErrorResult(err)
	}

	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return toolErrorResult(err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(data)},
		},
	}, nil, nil
}

func (s *Server) handleProbe(ctx context.Context, _ *mcp.CallToolRequest, in probeInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	timeout, err := validateCallerBounds(nil, nil, in.MaxRetries, in.Timeout, in.Provider)
	if err != nil {
		return toolErrorResult(err)
	}

	res, err := s.backend.Probe(callCtx, service.ProbeRequest{
		ConfigPath: s.cfg.ConfigPath,
		Mode:       in.Mode,
		Profile:    in.Profile,
		Provider:   in.Provider,
		Model:      in.Model,
		Timeout:    timeout,
		MaxRetries: in.MaxRetries,
	}, s.stderr)
	if err != nil {
		return toolErrorResult(err)
	}

	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return toolErrorResult(err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(data)},
		},
	}, nil, nil
}

func validateCallerBounds(maxReviewers, maxConcurrency, maxRetries *int, timeoutStr, prov string) (time.Duration, error) {
	if maxConcurrency != nil && (*maxConcurrency < minMaxConcurrency || *maxConcurrency > maxMaxConcurrency) {
		return 0, fmt.Errorf("%w: max_concurrency must be between %d and %d (got %d)",
			secerr.ErrValidation, minMaxConcurrency, maxMaxConcurrency, *maxConcurrency)
	}
	if maxReviewers != nil && (*maxReviewers < minMaxReviewers || *maxReviewers > maxMaxReviewers) {
		return 0, fmt.Errorf("%w: max_reviewers must be between %d and %d (got %d)",
			secerr.ErrValidation, minMaxReviewers, maxMaxReviewers, *maxReviewers)
	}
	if maxRetries != nil && (*maxRetries < minMaxRetries || *maxRetries > maxMaxRetries) {
		return 0, fmt.Errorf("%w: max_retries must be between %d and %d (got %d)",
			secerr.ErrValidation, minMaxRetries, maxMaxRetries, *maxRetries)
	}
	var timeout time.Duration
	if timeoutStr != "" {
		if strings.TrimSpace(timeoutStr) == "" {
			return 0, fmt.Errorf("%w: timeout must not be whitespace-only", secerr.ErrValidation)
		}
		d, err := time.ParseDuration(timeoutStr)
		if err != nil {
			return 0, fmt.Errorf("%w: invalid timeout %q: %v", secerr.ErrValidation, timeoutStr, err)
		}
		if d <= 0 || d > maxCallerTimeout {
			return 0, fmt.Errorf("%w: timeout must be > 0 and <= %s (got %s)", secerr.ErrValidation, maxCallerTimeout, d)
		}
		timeout = d
	}
	if strings.TrimSpace(prov) == "cli" {
		return 0, fmt.Errorf("%w: provider \"cli\" is not supported directly; define a provider: cli profile in trusted config.yaml and select it via profile", secerr.ErrValidation)
	}
	return timeout, nil
}

func validateCommonInputs(repo string, targets, rules, charters []string) error {
	if repo != "" && strings.TrimSpace(repo) == "" {
		return fmt.Errorf("%w: repo must not be whitespace-only", secerr.ErrValidation)
	}
	for i, t := range targets {
		if strings.TrimSpace(t) == "" {
			return fmt.Errorf("%w: targets[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
	}
	for i, r := range rules {
		if strings.TrimSpace(r) == "" {
			return fmt.Errorf("%w: rules[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
	}
	for i, c := range charters {
		if strings.TrimSpace(c) == "" {
			return fmt.Errorf("%w: charters[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
	}
	return nil
}

// resolveAndCheckStagePaths resolves repo-relative targets and rules (always,
// even when --root is unset, so prep.req.Targets matches the repo-resolved path
// for auto-save and downstream staging) and, when --root is active, enforces
// allowlist containment and rewrites all explicit host paths to canonical
// absolute paths strictly BEFORE calling backend.ResolveEffectiveMode for the
// implicit-CWD guard.
func (s *Server) resolveAndCheckStagePaths(repo string, targets, rules []string, diff, mode, kind string) (string, []string, []string, string, []string, error) {
	resolvedRepo := repo
	resolvedMode := mode
	repoValid := false
	var violations []string
	var fallbackWarnings []string
	var firstValidationErr error
	recordPathErr := func(label string, err error) {
		if errors.Is(err, secerr.ErrTrustBoundary) {
			detail := strings.TrimPrefix(err.Error(), secerr.ErrTrustBoundary.Error()+": ")
			violations = append(violations, fmt.Sprintf("%s: %s", label, detail))
			return
		}
		if firstValidationErr == nil {
			firstValidationErr = err
		}
	}

	if resolvedRepo != "" {
		if s.allowlist.Active() {
			canonRepo, err := s.allowlist.ResolveAndCheck(resolvedRepo)
			if err != nil {
				recordPathErr("repo", err)
			} else {
				resolvedRepo = canonRepo
				repoValid = true
			}
		} else {
			repoValid = true
		}
	}

	checkStagePath := func(label, raw string) (string, bool) {
		candidate := raw
		usedCWDFallback := false
		isRepoRel := repoValid && evidence.IsRelativePath(raw)
		var repoJoined string
		if isRepoRel {
			repoJoined = filepath.Join(resolvedRepo, raw)
			if s.allowlist.Active() {
				// Pure lexical containment pre-check BEFORE os.Lstat or CWD fallback
				// so a repo-joined path escaping --root cannot probe outside-root
				// existence or fall back to an in-root CWD file.
				if _, _, ok := s.allowlist.MatchContainedRoot(filepath.Clean(repoJoined)); !ok {
					violations = append(violations, fmt.Sprintf(
						"%s: path %q -> %q is outside configured --root allowlist",
						label, raw, repoJoined,
					))
					return "", false
				}
			}
			candidate, usedCWDFallback = evidence.ResolveRepoRelativePath(resolvedRepo, raw)
		}

		if !s.allowlist.Active() {
			if isRepoRel {
				if absCand, err := filepath.Abs(candidate); err == nil {
					candidate = filepath.Clean(absCand)
				}
			}
			if usedCWDFallback {
				fallbackWarnings = append(fallbackWarnings, evidence.FormatCWDFallbackWarning(label, raw, resolvedRepo))
			}
			return candidate, true
		}

		canon, err := s.allowlist.ResolveAndCheck(candidate)
		if err != nil {
			// A-014: When a relative path fell back to a CWD file outside --root,
			// reject the CWD fallback and check repoJoined instead so an outside-root
			// CWD file cannot act as an existence oracle.
			if isRepoRel && usedCWDFallback && errors.Is(err, secerr.ErrTrustBoundary) {
				_, repoErr := s.allowlist.ResolveAndCheck(repoJoined)
				if repoErr != nil {
					if errors.Is(repoErr, secerr.ErrTrustBoundary) {
						violations = append(violations, fmt.Sprintf(
							"%s: path %q -> %q is outside configured --root allowlist",
							label, raw, repoJoined,
						))
						return "", false
					}
					recordPathErr(label, repoErr)
					return "", false
				}
			}
			if errors.Is(err, secerr.ErrTrustBoundary) && isRepoRel {
				violations = append(violations, fmt.Sprintf(
					"%s: path %q -> %q is outside configured --root allowlist",
					label, raw, repoJoined,
				))
				return "", false
			}
			recordPathErr(label, err)
			return "", false
		}
		if usedCWDFallback {
			fallbackWarnings = append(fallbackWarnings, evidence.FormatCWDFallbackWarning(label, raw, resolvedRepo))
		}
		return canon, true
	}

	var resolvedTargets []string
	if len(targets) > 0 {
		resolvedTargets = make([]string, len(targets))
		for i, t := range targets {
			canon, ok := checkStagePath(fmt.Sprintf("targets[%d]", i), t)
			if !ok {
				continue
			}
			resolvedTargets[i] = canon
		}
	}

	var resolvedRules []string
	if len(rules) > 0 {
		resolvedRules = make([]string, len(rules))
		for i, r := range rules {
			canon, ok := checkStagePath(fmt.Sprintf("rules[%d]", i), r)
			if !ok {
				continue
			}
			resolvedRules[i] = canon
		}
	}

	if !s.allowlist.Active() {
		return resolvedRepo, resolvedTargets, resolvedRules, resolvedMode, fallbackWarnings, nil
	}

	if len(violations) > 0 {
		return "", nil, nil, "", nil, secerr.FormatTrustBoundaryViolations(
			"path(s) outside configured --root allowlist",
			violations,
			s.allowlist.AllowedRootsHint(),
		)
	}
	if firstValidationErr != nil {
		return "", nil, nil, "", nil, firstValidationErr
	}

	// Implicit-CWD guard: only after all explicit host paths have passed
	// allowlist validation, check whether omitted repo defaults to "." (CWD).
	if resolvedRepo == "" {
		needsCWD := strings.TrimSpace(diff) != ""
		if !needsCWD {
			effectiveMode, err := s.backend.ResolveEffectiveMode(service.ModeCheckRequest{
				ConfigPath: s.cfg.ConfigPath,
				Mode:       mode,
				Kind:       kind,
				RepoRoot:   resolvedRepo,
				Targets:    resolvedTargets,
				DiffSpec:   diff,
			})
			if err != nil {
				return "", nil, nil, "", nil, err
			}
			needsCWD = effectiveMode == evidence.ModeCAR
			if !needsCWD {
				// Pin resolved BAR mode so downstream Review/Estimate cannot flip to CAR
				// and implicitly default repoRoot to "." without --root verification.
				resolvedMode = string(evidence.ModeBAR)
			}
		}
		if needsCWD {
			canonCWD, err := s.allowlist.ResolveAndCheck(".")
			if err != nil {
				return "", nil, nil, "", nil, fmt.Errorf(
					"%w: implicit current working directory is outside configured --root allowlist; pass an explicit repo inside --root (or mode \"bar\" for BAR spec reviews)",
					secerr.ErrTrustBoundary,
				)
			}
			resolvedRepo = canonCWD
		}
	}

	return resolvedRepo, resolvedTargets, resolvedRules, resolvedMode, fallbackWarnings, nil
}

func sectionBytesSchemaProperty() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     evidence.MinSectionBytes,
		"maximum":     evidence.MaxSectionBytesOverride,
		"description": "Optional per-section inline byte budget override for large-manuscript copy reviews (kind: 'copy' only, range 4096..393216; omit for automatic sizing).",
	}
}

func reviewInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"targets": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Target file or directory paths to review (relative paths resolve against repo first, then CWD).",
			},
			"repo": map[string]any{
				"type":        "string",
				"description": "Repository root path for CAR mode or diff resolution. Providing repo with spec/plan targets under mode 'auto' activates Plan CAR (omitting repo keeps blind BAR).",
			},
			"diff": map[string]any{
				"type":        "string",
				"description": "Git diff specification (e.g. 'HEAD~1..HEAD', 'staged', 'working').",
			},
			"rules": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional rule or convention file paths to include as review context (relative paths resolve against repo first, then CWD). For CAR reviews of planned work, pass the plan or spec file path here so reviewers can verify intentional-by-plan behavior.",
			},
			"focus_paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional repo-relative file or directory paths (CAR mode only) to prioritize in Tier 1 before general repo staging (max 200 entries).",
			},
			"exclude_globs": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional portable glob patterns (CAR mode only, max 64 total including config) to exclude from git diff and CAR repo staging (explicit targets and rules are never excluded).",
			},
			"task": map[string]any{
				"type":        "string",
				"description": "Inline task description or acceptance criteria for the review.",
			},
			"mode": map[string]any{
				"type":        "string",
				"description": "Review mode: 'auto' (default), 'bar' (blind artifact review), or 'car' (context-aware review).",
			},
			"kind": map[string]any{
				"type":        "string",
				"enum":        estimator.ValidKindOverrides(),
				"description": "Target kind override: 'auto' (default), 'code', 'spec', or 'copy' (editorial/prose review with optional story bible or style guide in rules).",
			},
			"access": map[string]any{
				"type":        "string",
				"description": "Evidence access policy: 'auto' (default), 'inline', or 'read-only'.",
			},
			"profile": map[string]any{
				"type":        "string",
				"description": "Named provider profile from trusted config (mutually exclusive with provider).",
			},
			"provider": map[string]any{
				"type":        "string",
				"description": "Provider type (e.g. 'claude', 'gemini', 'agy', 'ollama', 'mock'; bare 'cli' is rejected; mutually exclusive with profile).",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "Optional model override.",
			},
			"charters": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Explicit charter IDs to run instead of Estimator auto-selection.",
			},
			"max_reviewers": map[string]any{
				"type":        "integer",
				"description": "Maximum number of reviewers (1..20).",
			},
			"max_concurrency": map[string]any{
				"type":        "integer",
				"description": "Maximum concurrent reviewer calls within this review (1..16).",
			},
			"lite": map[string]any{
				"type":        "boolean",
				"description": "Low-token mode: caps default max_reviewers to min(cfg.max_reviewers, 3) when max_reviewers and charters are omitted, skips Stage 3 cross-challenge (N+1 vs 2N+1 single-pass calls; 4 vs 13 at defaults), and selects cheaper provider defaults (claude -> sonnet, gemini -> gemini-2.5-flash, or profile lite_model).",
			},
			"timeout": map[string]any{
				"type":        "string",
				"description": "Optional per-provider-call timeout (applies per reviewer per stage, Go duration e.g. '5m', '10m'; max 30m; default scales by scope tier: 3m small, 5m standard, 10m large)",
			},
			"max_retries": map[string]any{
				"type":        "integer",
				"description": "Maximum transient retry attempts per call (0..5).",
			},
			"section_bytes": sectionBytesSchemaProperty(),
			"include_json": map[string]any{
				"type":        "boolean",
				"description": "When true, return a second TextContent block containing the schema_version: 1 JSON report.",
			},
			"report_dir": map[string]any{
				"type":        "string",
				"description": "Optional directory override for auto-saved Markdown reports (requires --save-reports=true; must reside inside configured --root, or inside repo when --root is unset). Relative paths are resolved against repo (if repo is omitted, pass an absolute path inside --root). Saves directly inside report_dir with no nested skeptics-reviews/ folder.",
			},
		},
	}
}

func estimateInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"targets": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Target file or directory paths to estimate (relative paths resolve against repo first, then CWD).",
			},
			"repo": map[string]any{
				"type":        "string",
				"description": "Repository root path for CAR mode or diff resolution. Providing repo with spec/plan targets under mode 'auto' activates Plan CAR (omitting repo keeps blind BAR).",
			},
			"diff": map[string]any{
				"type":        "string",
				"description": "Git diff specification (e.g. 'HEAD~1..HEAD', 'staged', 'working').",
			},
			"rules": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional rule or convention file paths (relative paths resolve against repo first, then CWD).",
			},
			"focus_paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional repo-relative file or directory paths (CAR mode only) to prioritize in Tier 1 before general repo staging (max 200 entries).",
			},
			"exclude_globs": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional portable glob patterns (CAR mode only, max 64 total including config) to exclude from git diff and CAR repo staging (explicit targets and rules are never excluded).",
			},
			"task": map[string]any{
				"type":        "string",
				"description": "Inline task description or acceptance criteria.",
			},
			"mode": map[string]any{
				"type":        "string",
				"description": "Review mode: 'auto' (default), 'bar', or 'car'.",
			},
			"kind": map[string]any{
				"type":        "string",
				"enum":        estimator.ValidKindOverrides(),
				"description": "Target kind override: 'auto' (default), 'code', 'spec', or 'copy' (editorial/prose review).",
			},
			"access": map[string]any{
				"type":        "string",
				"description": "Evidence access policy: 'auto' (default), 'inline', or 'read-only'.",
			},
			"profile": map[string]any{
				"type":        "string",
				"description": "Named provider profile from trusted config (mutually exclusive with provider).",
			},
			"provider": map[string]any{
				"type":        "string",
				"description": "Provider type (bare 'cli' is rejected; mutually exclusive with profile).",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "Optional model override.",
			},
			"charters": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Explicit charter IDs to force.",
			},
			"max_reviewers": map[string]any{
				"type":        "integer",
				"description": "Maximum number of reviewers (1..20).",
			},
			"lite": map[string]any{
				"type":        "boolean",
				"description": "Low-token mode preview: caps default max_reviewers to min(cfg.max_reviewers, 3) when max_reviewers and charters are omitted, omits Stage 3 cross-challenge, and resolves cheaper provider defaults (claude -> sonnet, gemini -> gemini-2.5-flash, or profile lite_model).",
			},
			"timeout": map[string]any{
				"type":        "string",
				"description": "Per-invocation timeout as a Go duration string in (0, 30m].",
			},
			"max_retries": map[string]any{
				"type":        "integer",
				"description": "Maximum transient retry attempts (0..5).",
			},
			"section_bytes": sectionBytesSchemaProperty(),
		},
	}
}

func listChartersInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"repo": map[string]any{
				"type":        "string",
				"description": "Optional repository root path from which to discover CAR repo-local charters (.skeptics/charters/*.yaml).",
			},
			"mode": map[string]any{
				"type":        "string",
				"description": "Optional mode filter. Accepts only 'bar' or 'car' (not 'auto').",
			},
			"target_kind": map[string]any{
				"type":        "string",
				"enum":        []string{"code", "spec", "copy"},
				"description": "Optional target kind filter: 'code', 'spec', or 'copy'.",
			},
		},
	}
}

func probeInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"mode": map[string]any{
				"type":        "string",
				"description": "Probe mode: 'bar' (default when omitted) or 'car'. ('auto' is rejected.)",
			},
			"profile": map[string]any{
				"type":        "string",
				"description": "Named provider profile from trusted config (mutually exclusive with provider).",
			},
			"provider": map[string]any{
				"type":        "string",
				"description": "Provider type (bare 'cli' is rejected; mutually exclusive with profile).",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "Optional model override.",
			},
			"timeout": map[string]any{
				"type":        "string",
				"description": "Per-invocation timeout as a Go duration string in (0, 30m].",
			},
			"max_retries": map[string]any{
				"type":        "integer",
				"description": "Maximum transient retry attempts (0..5).",
			},
		},
	}
}

func getReviewInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"job_id"},
		"properties": map[string]any{
			"job_id": map[string]any{
				"type":        "string",
				"description": "Job ID returned by skeptics_start_review.",
			},
			"wait_seconds": map[string]any{
				"type": "integer",
				"description": fmt.Sprintf(
					"Seconds to long-poll before returning running status (default %d, range 0..%d, 0 for immediate status). %s",
					defaultWaitSeconds, maxWaitSeconds, waitSecondsGuidance(),
				),
			},
		},
	}
}

func cancelReviewInputSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"job_id"},
		"properties": map[string]any{
			"job_id": map[string]any{
				"type":        "string",
				"description": "Job ID returned by skeptics_start_review to cancel.",
			},
		},
	}
}
