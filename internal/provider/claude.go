package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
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
	resolveFn := cfg.resolveCmd
	if resolveFn == nil {
		resolveFn = resolveClaudeBinary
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
		resolveCmd:     resolveFn,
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

	resolved, err := p.resolveCmd(p.binary)
	if err != nil {
		return InvokeResponse{}, err
	}

	ctx, cancel := effectiveDeadline(ctx, req.Timeout, p.defaultTimeout)
	defer cancel()

	fullArgs := make([]string, 0, len(resolved.PrefixArgs)+len(args))
	fullArgs = append(fullArgs, resolved.PrefixArgs...)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, resolved.Path, fullArgs...)
	cmd.Dir = req.WorkspaceDir
	cmd.Env = filterClaudeEnv(p.baseEnv())
	cmd.Stdin = strings.NewReader(req.UserPrompt)

	reaper := prepareProcessGroup(cmd)
	stdoutBuf := newBoundedWriter(p.maxOutputBytes, func() { _ = reaper.Kill() })
	stderrBuf := newBoundedWriter(p.maxOutputBytes, func() { _ = reaper.Kill() })
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return InvokeResponse{}, fmt.Errorf("%w: start claude binary %q: %v", ErrUnavailable, resolved.Path, err)
		}
		return InvokeResponse{}, fmt.Errorf("claude: start failed: %w", err)
	}

	// Attach Job Object immediately on Windows; on failure kill & reap cleanly.
	if err := reaper.Attach(); err != nil {
		_ = reaper.Kill()
		_ = cmd.Wait()
		_ = reaper.Close()
		return InvokeResponse{}, fmt.Errorf("claude: process-tree isolation attach failed: %w", err)
	}

	// Always reap child AND close Job Object BEFORE Invoke() returns so
	// immediate os.RemoveAll(wsDir) succeeds on Windows.
	waitErr := cmd.Wait()
	_ = reaper.Close()

	stdoutStr := stdoutBuf.String()
	stderrStr := stderrBuf.String()

	if stdoutBuf.Overflowed() {
		return InvokeResponse{}, fmt.Errorf("claude: stdout exceeded %d byte limit", p.maxOutputBytes)
	}
	if stderrBuf.Overflowed() {
		return InvokeResponse{}, fmt.Errorf("claude: stderr exceeded %d byte limit", p.maxOutputBytes)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return InvokeResponse{}, fmt.Errorf("%w: claude invocation timed out", ErrTimeout)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return InvokeResponse{}, ctx.Err()
	}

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

// claudeEnvAllowlist lists OS essentials permitted in the Claude subprocess environment.
// Keys are matched case-insensitively via strings.ToUpper(key).
var claudeEnvAllowlist = map[string]bool{
	"PATH":            true,
	"HOME":            true,
	"USERPROFILE":     true,
	"HOMEDRIVE":       true,
	"HOMEPATH":        true,
	"APPDATA":         true,
	"LOCALAPPDATA":    true,
	"PROGRAMDATA":     true,
	"SYSTEMROOT":      true,
	"WINDIR":          true,
	"TEMP":            true,
	"TMP":             true,
	"TMPDIR":          true,
	"COMSPEC":         true,
	"PATHEXT":         true,
	"LANG":            true,
	"SSL_CERT_FILE":   true,
	"SSL_CERT_DIR":    true,
	"XDG_CONFIG_HOME": true,
	"XDG_DATA_HOME":   true,
	"XDG_CACHE_HOME":  true,
}

var claudeEnvExplicitDeny = map[string]bool{
	"ANTHROPIC_API_KEY":       true,
	"ANTHROPIC_BASE_URL":      true,
	"CLAUDE_CODE_USE_BEDROCK": true,
	"CLAUDE_CODE_USE_VERTEX":  true,
}

// filterClaudeEnv retains only OS-essential environment variables (matched
// case-insensitively to handle Windows mixed-case keys like `Path` and
// `SystemRoot`) and explicitly strips API-key/cloud-redirect and host secrets.
func filterClaudeEnv(environ []string) []string {
	out := make([]string, 0, len(claudeEnvAllowlist))
	for _, kv := range environ {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			continue
		}
		upper := strings.ToUpper(key)
		if claudeEnvExplicitDeny[upper] {
			continue
		}
		if claudeEnvAllowlist[upper] || strings.HasPrefix(upper, "LC_") {
			out = append(out, kv)
		}
	}
	return out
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

// boundedWriter captures up to limit bytes safely across concurrent writes.
// On overflow, it invokes onOverflow once (killing the child process tree so
// cmd.Wait() never deadlocks) and discards further bytes.
type boundedWriter struct {
	limit      int64
	mu         sync.Mutex
	buf        bytes.Buffer
	overflowed atomic.Bool
	onOverflow func()
	once       sync.Once
}

func newBoundedWriter(limit int64, onOverflow func()) *boundedWriter {
	return &boundedWriter{
		limit:      limit,
		onOverflow: onOverflow,
	}
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	remaining := w.limit - int64(w.buf.Len())
	if int64(len(p)) <= remaining {
		_, _ = w.buf.Write(p)
		w.mu.Unlock()
		return len(p), nil
	}
	if remaining > 0 {
		_, _ = w.buf.Write(p[:remaining])
	}
	w.overflowed.Store(true)
	w.mu.Unlock()

	if w.onOverflow != nil {
		w.once.Do(w.onOverflow)
	}
	return len(p), nil
}

func (w *boundedWriter) Overflowed() bool {
	return w.overflowed.Load()
}

func (w *boundedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
