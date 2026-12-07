package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	// MaxClaudeFlagBytes is the maximum combined byte length permitted for
	// --system-prompt and --json-schema flags passed to the Claude CLI
	// (stays safely below the Windows 32 KiB CreateProcessW command-line limit).
	MaxClaudeFlagBytes  = 24 << 10
	carReadOnlyToolList = "Read,Glob,Grep"
)

// ClaudeConfig configures the headless Claude Code CLI adapter.
type ClaudeConfig struct {
	Binary         string
	Model          string
	Effort         string
	DefaultTimeout time.Duration
	MaxOutputBytes int64

	// Unexported test seams (default to OS implementations when nil).
	resolveCmd func(string) (ResolvedCommand, error)
	baseEnv    func() []string
}

// ClaudeProvider invokes the local `claude` CLI in strict headless isolation mode.
type ClaudeProvider struct {
	binary         string
	model          string
	effort         string
	defaultTimeout time.Duration
	maxOutputBytes int64
	resolveCmd     func(string) (ResolvedCommand, error)
	baseEnv        func() []string
}

var _ Provider = (*ClaudeProvider)(nil)

// NewClaudeProvider constructs a ClaudeProvider.
func NewClaudeProvider(cfg ClaudeConfig) (*ClaudeProvider, error) {
	maxBytes := cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	envFn := cfg.baseEnv
	if envFn == nil {
		envFn = os.Environ
	}
	return &ClaudeProvider{
		binary:         cfg.Binary,
		model:          cfg.Model,
		effort:         cfg.Effort,
		defaultTimeout: cfg.DefaultTimeout,
		maxOutputBytes: maxBytes,
		resolveCmd:     cfg.resolveCmd,
		baseEnv:        envFn,
	}, nil
}

func (p *ClaudeProvider) Name() string {
	return "claude"
}

func (p *ClaudeProvider) Capabilities() Capabilities {
	return Capabilities{SupportsReadOnlyTools: true}
}

type claudeEnvelope struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

func (p *ClaudeProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}
	if strings.TrimSpace(req.WorkspaceDir) == "" {
		return InvokeResponse{}, fmt.Errorf("%w: claude provider requires a non-empty WorkspaceDir (never inherits host CWD)", secerr.ErrIsolation)
	}

	args, err := buildClaudeArgs(req, p.model, p.effort)
	if err != nil {
		return InvokeResponse{}, err
	}

	var resolveFn func(binary, defaultBinary string) (ResolvedCommand, error)
	if p.resolveCmd != nil {
		resolveFn = func(binary, _ string) (ResolvedCommand, error) {
			return p.resolveCmd(binary)
		}
	}

	res, err := runCLISubprocess(ctx, cliRunRequest{
		ProviderName:   p.Name(),
		Binary:         p.binary,
		DefaultBinary:  "claude",
		Args:           args,
		Stdin:          req.UserPrompt,
		WorkspaceDir:   req.WorkspaceDir,
		Timeout:        req.Timeout,
		DefaultTimeout: p.defaultTimeout,
		MaxOutputBytes: p.maxOutputBytes,
		BaseEnv:        p.baseEnv,
		ExtraAllowEnv:  []string{"CLAUDE_CODE_OAUTH_TOKEN"},
		DenyEnv:        claudeEnvExplicitDeny,
		ResolveCmd:     resolveFn,
	})
	if err != nil {
		return InvokeResponse{}, err
	}

	stdoutStr := res.Stdout
	stderrStr := res.Stderr
	waitErr := res.WaitErr

	// Parse JSON envelope even on non-zero exit (Claude can emit structured error envelopes).
	var env claudeEnvelope
	jsonErr := json.Unmarshal([]byte(stdoutStr), &env)

	if jsonErr == nil {
		if env.Subtype == "error_max_structured_output_retries" {
			return InvokeResponse{}, &SchemaValidationError{
				RawOutput: stdoutStr,
				Cause:     fmt.Errorf("claude exceeded max structured output retries: %s", truncateForError(env.Result, 256)),
			}
		}
		if env.IsError || strings.HasPrefix(env.Subtype, "error_") {
			return InvokeResponse{}, classifyClaudeFailure(env.Subtype, env.Result, stderrStr, stdoutStr)
		}
	}

	if waitErr != nil {
		return InvokeResponse{}, classifyClaudeFailure("", "", stderrStr, stdoutStr, waitErr)
	}

	if jsonErr != nil {
		return InvokeResponse{}, &SchemaValidationError{
			RawOutput: stdoutStr,
			Cause:     fmt.Errorf("invalid claude JSON envelope: %w", jsonErr),
		}
	}

	effectiveModel := req.Model
	if effectiveModel == "" {
		effectiveModel = p.model
	}

	var content string
	if len(req.JSONSchema) > 0 {
		trimmed := bytes.TrimSpace(env.StructuredOutput)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return InvokeResponse{}, &SchemaValidationError{
				RawOutput: stdoutStr,
				Cause:     errors.New("claude JSON envelope missing structured_output"),
			}
		}
		if err := ValidateJSON(req.JSONSchema, trimmed); err != nil {
			var sve *SchemaValidationError
			if errors.As(err, &sve) {
				return InvokeResponse{}, &SchemaValidationError{
					RawOutput: stdoutStr,
					Cause:     sve.Cause,
				}
			}
			return InvokeResponse{}, err
		}
		content = string(trimmed)
	} else {
		content = env.Result
	}

	return InvokeResponse{
		Content:   content,
		RawOutput: stdoutStr,
		Provider:  p.Name(),
		Model:     effectiveModel,
		Duration:  time.Since(start),
	}, nil
}

// buildClaudeArgs constructs and validates the strict isolation argument list
// for the Claude CLI. Returns a typed error (never panics) if any guard fails.
func buildClaudeArgs(req InvokeRequest, defaultModel, effort string) ([]string, error) {
	if err := req.ToolPolicy.Validate(); err != nil {
		return nil, err
	}
	if total := len(req.SystemPrompt) + len(req.JSONSchema); total > MaxClaudeFlagBytes {
		return nil, fmt.Errorf("%w: claude --system-prompt + --json-schema (%d bytes) exceeds %d byte limit", secerr.ErrValidation, total, MaxClaudeFlagBytes)
	}

	args := []string{
		"--print",
		"--safe-mode",
		"--restricted",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--permission-prompts", "none",
		"--output-format", "json",
	}

	switch req.ToolPolicy {
	case ToolPolicyNone:
		args = append(args, "--tools", "")
	case ToolPolicyReadOnly:
		args = append(args, "--tools", carReadOnlyToolList, "--allowedTools", carReadOnlyToolList)
	}

	if req.SystemPrompt != "" {
		args = append(args, "--system-prompt", req.SystemPrompt)
	}

	model := req.Model
	if model == "" {
		model = defaultModel
	}
	if model != "" {
		if strings.HasPrefix(model, "-") {
			return nil, fmt.Errorf("%w: claude model %q must not start with '-'", secerr.ErrValidation, model)
		}
		args = append(args, "--model", model)
	}
	if effort != "" {
		if strings.HasPrefix(effort, "-") {
			return nil, fmt.Errorf("%w: claude effort %q must not start with '-'", secerr.ErrValidation, effort)
		}
		args = append(args, "--effort", effort)
	}
	if len(req.JSONSchema) > 0 {
		args = append(args, "--json-schema", string(req.JSONSchema))
	}

	if err := validateClaudeArgs(args, req.ToolPolicy); err != nil {
		return nil, err
	}
	return args, nil
}

// validateClaudeArgs enforces runtime isolation invariants on the final Claude
// CLI argument list without ever panicking.
func validateClaudeArgs(args []string, policy ToolPolicy) error {
	valueFlags := map[string]bool{
		"--permission-prompts": true,
		"--output-format":      true,
		"--tools":              true,
		"--allowedTools":       true,
		"--system-prompt":      true,
		"--model":              true,
		"--effort":             true,
		"--json-schema":        true,
	}

	seenBool := map[string]bool{}
	seenVal := map[string]string{}

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--bare" || strings.HasPrefix(tok, "--bare=") {
			return fmt.Errorf("%w: forbidden flag --bare detected in claude args (disables subscription OAuth)", secerr.ErrIsolation)
		}
		if valueFlags[tok] {
			if i+1 >= len(args) {
				return fmt.Errorf("%w: claude flag %s missing value", secerr.ErrIsolation, tok)
			}
			seenVal[tok] = args[i+1]
			i++
			continue
		}
		seenBool[tok] = true
	}

	for _, reqFlag := range []string{
		"--print",
		"--safe-mode",
		"--restricted",
		"--strict-mcp-config",
		"--no-session-persistence",
	} {
		if !seenBool[reqFlag] {
			return fmt.Errorf("%w: required claude isolation flag %s is missing", secerr.ErrIsolation, reqFlag)
		}
	}

	if v, ok := seenVal["--permission-prompts"]; !ok || v != "none" {
		return fmt.Errorf("%w: claude isolation requires --permission-prompts none", secerr.ErrIsolation)
	}
	if v, ok := seenVal["--output-format"]; !ok || v != "json" {
		return fmt.Errorf("%w: claude isolation requires --output-format json", secerr.ErrIsolation)
	}

	toolsVal, hasTools := seenVal["--tools"]
	if !hasTools {
		return fmt.Errorf("%w: claude isolation requires --tools flag", secerr.ErrIsolation)
	}
	switch policy {
	case ToolPolicyNone:
		if toolsVal != "" {
			return fmt.Errorf("%w: BAR ToolPolicyNone requires --tools \"\", got %q", secerr.ErrIsolation, toolsVal)
		}
		if _, hasAllowed := seenVal["--allowedTools"]; hasAllowed {
			return fmt.Errorf("%w: BAR ToolPolicyNone must not pass --allowedTools", secerr.ErrIsolation)
		}
	case ToolPolicyReadOnly:
		if toolsVal != carReadOnlyToolList {
			return fmt.Errorf("%w: CAR ToolPolicyReadOnly requires --tools %q, got %q", secerr.ErrIsolation, carReadOnlyToolList, toolsVal)
		}
		if allowed, ok := seenVal["--allowedTools"]; !ok || allowed != carReadOnlyToolList {
			return fmt.Errorf("%w: CAR ToolPolicyReadOnly requires --allowedTools %q", secerr.ErrIsolation, carReadOnlyToolList)
		}
	}

	if total := len(seenVal["--system-prompt"]) + len(seenVal["--json-schema"]); total > MaxClaudeFlagBytes {
		return fmt.Errorf("%w: claude --system-prompt + --json-schema (%d bytes) exceeds %d byte limit", secerr.ErrValidation, total, MaxClaudeFlagBytes)
	}

	return nil
}

var claudeEnvExplicitDeny = []string{
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
}

func classifyClaudeFailure(subtype, result, stderrStr, stdoutStr string, waitErrs ...error) error {
	combined := strings.ToLower(strings.Join([]string{subtype, result, stderrStr, stdoutStr}, " "))

	if strings.Contains(combined, "rate limit") ||
		strings.Contains(combined, "429") ||
		strings.Contains(combined, "too many requests") ||
		strings.Contains(combined, "overloaded") ||
		strings.Contains(combined, "usage limit") {
		return fmt.Errorf("%w: claude rate limited: %s", ErrRateLimited, firstNonEmpty(result, stderrStr, subtype))
	}

	if strings.Contains(combined, "not logged in") ||
		strings.Contains(combined, "claude login") ||
		strings.Contains(combined, "unauthorized") ||
		strings.Contains(combined, "authentication") ||
		strings.Contains(combined, "invalid api key") ||
		strings.Contains(combined, "oauth") {
		return fmt.Errorf("%w: claude authentication error: %s", ErrAuth, firstNonEmpty(result, stderrStr, subtype))
	}

	if len(waitErrs) > 0 && waitErrs[0] != nil {
		return fmt.Errorf("claude exited with error (%v): %s", waitErrs[0], truncateForError(firstNonEmpty(stderrStr, result, stdoutStr), 512))
	}
	return fmt.Errorf("claude returned error (subtype=%q): %s", subtype, truncateForError(firstNonEmpty(result, stderrStr), 512))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
