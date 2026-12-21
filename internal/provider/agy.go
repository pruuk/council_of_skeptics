package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	// maxAgySchemaFlagBytes is the maximum inline byte length passed to
	// `agy --json-schema` before falling back to a temporary schema file
	// (stays safely below the Windows 32 KiB CreateProcessW command-line limit).
	maxAgySchemaFlagBytes = 24 << 10
)

// AgyConfig configures the headless Antigravity (`agy`) CLI adapter.
type AgyConfig struct {
	Binary         string
	Model          string
	DefaultTimeout time.Duration
	MaxOutputBytes int64

	// Unexported test seams (default to OS implementations when nil).
	resolveCmd func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv    func() []string
}

// AgyProvider invokes the local `agy` CLI in headless stream-json mode using
// the user's Antigravity subscription.
type AgyProvider struct {
	binary         string
	model          string
	defaultTimeout time.Duration
	maxOutputBytes int64
	resolveCmd     func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv        func() []string
}

var _ Provider = (*AgyProvider)(nil)

var agyEnvExplicitDeny = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"ANTHROPIC_API_KEY",
	"OPENAI_API_KEY",
}

// NewAgyProvider constructs an AgyProvider.
func NewAgyProvider(cfg AgyConfig) (*AgyProvider, error) {
	maxBytes := cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	envFn := cfg.baseEnv
	if envFn == nil {
		envFn = os.Environ
	}
	return &AgyProvider{
		binary:         cfg.Binary,
		model:          cfg.Model,
		defaultTimeout: cfg.DefaultTimeout,
		maxOutputBytes: maxBytes,
		resolveCmd:     cfg.resolveCmd,
		baseEnv:        envFn,
	}, nil
}

func (p *AgyProvider) Name() string {
	return "agy"
}

func (p *AgyProvider) Capabilities() Capabilities {
	return Capabilities{SupportsReadOnlyTools: true}
}

type agyStreamInput struct {
	Event   string              `json:"event"`
	Message agyStreamInputEntry `json:"message"`
}

type agyStreamInputEntry struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type agyStreamEvent struct {
	Event  string       `json:"event"`
	Result *agyEnvelope `json:"result"`
}

type agyEnvelope struct {
	ConversationID   string            `json:"conversation_id"`
	Status           string            `json:"status"`
	Response         string            `json:"response"`
	DurationSeconds  float64           `json:"duration_seconds"`
	NumTurns         int               `json:"num_turns"`
	StructuredOutput json.RawMessage   `json:"structured_output"`
	Error            string            `json:"error"`
	DeniedActions    []json.RawMessage `json:"denied_actions,omitempty"`
}

func (p *AgyProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}
	if strings.TrimSpace(req.WorkspaceDir) == "" {
		return InvokeResponse{}, fmt.Errorf("%w: agy provider requires a non-empty WorkspaceDir (never inherits host CWD)", secerr.ErrIsolation)
	}

	args, effectiveModel, cleanupSchema, err := buildAgyArgs(req, p.model)
	if err != nil {
		return InvokeResponse{}, err
	}
	if cleanupSchema != nil {
		defer cleanupSchema()
	}

	stdinPayload, err := buildAgyStreamInput(req)
	if err != nil {
		return InvokeResponse{}, err
	}

	resolveFn := p.resolveCmd
	if resolveFn == nil {
		resolveFn = resolveAgyBinary
	}

	res, err := runCLISubprocess(ctx, cliRunRequest{
		ProviderName:   p.Name(),
		Binary:         p.binary,
		DefaultBinary:  "agy",
		Args:           args,
		Stdin:          stdinPayload,
		WorkspaceDir:   req.WorkspaceDir,
		Timeout:        req.Timeout,
		DefaultTimeout: p.defaultTimeout,
		MaxOutputBytes: p.maxOutputBytes,
		BaseEnv:        p.baseEnv,
		DenyEnv:        agyEnvExplicitDeny,
		ExtraSetEnv:    []string{"NO_BROWSER=1"},
		ResolveCmd:     resolveFn,
	})
	if err != nil {
		return InvokeResponse{}, err
	}

	cleanStdout := stripANSI(res.Stdout)
	env, parseErr := parseAgyEnvelope(cleanStdout)

	if parseErr == nil && (strings.EqualFold(env.Status, "ERROR") || strings.TrimSpace(env.Error) != "") {
		return InvokeResponse{}, classifyAgyFailure(env.Status, env.Error, res.Stderr, cleanStdout, res.WaitErr)
	}
	if res.WaitErr != nil {
		return InvokeResponse{}, classifyAgyFailure("", "", res.Stderr, cleanStdout, res.WaitErr)
	}
	if parseErr != nil {
		if knownErr := classifyAgyKnownError("", "", res.Stderr, cleanStdout); knownErr != nil {
			return InvokeResponse{}, knownErr
		}
		return InvokeResponse{}, &SchemaValidationError{
			RawOutput: cleanStdout,
			Cause:     fmt.Errorf("invalid agy JSON envelope: %w", parseErr),
		}
	}

	var content string
	structured := bytes.TrimSpace(env.StructuredOutput)
	hasStructured := len(structured) > 0 && !bytes.Equal(structured, []byte("null"))

	if len(req.JSONSchema) > 0 {
		var candidate []byte
		rawForErr := cleanStdout
		if hasStructured {
			candidate = structured
		} else {
			if strings.TrimSpace(env.Response) == "" && len(env.DeniedActions) > 0 {
				return InvokeResponse{}, &SchemaValidationError{
					RawOutput: cleanStdout,
					Cause:     fmt.Errorf("agy headless turn aborted with empty response due to denied tool action (%d denied); use only read-only file tools (read_file, view_file, list_dir, find_by_name, grep_search) and never run_command", len(env.DeniedActions)),
				}
			}
			candidate = ExtractJSONPayload(env.Response)
			rawForErr = env.Response
		}
		if err := ValidateJSON(req.JSONSchema, candidate); err != nil {
			var sve *SchemaValidationError
			if errors.As(err, &sve) {
				return InvokeResponse{}, &SchemaValidationError{
					RawOutput: rawForErr,
					Cause:     sve.Cause,
				}
			}
			return InvokeResponse{}, err
		}
		content = string(candidate)
	} else if hasStructured {
		content = string(structured)
	} else {
		content = env.Response
	}

	return InvokeResponse{
		Content:   content,
		RawOutput: res.Stdout,
		Provider:  p.Name(),
		Model:     effectiveModel,
		Duration:  time.Since(start),
	}, nil
}

func buildAgyArgs(req InvokeRequest, defaultModel string) ([]string, string, func(), error) {
	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--disable-slash-commands",
	}

	model := req.Model
	if model == "" {
		model = defaultModel
	}
	if model != "" {
		if strings.HasPrefix(model, "-") {
			return nil, "", nil, fmt.Errorf("%w: agy model %q must not start with '-'", secerr.ErrValidation, model)
		}
		args = append(args, "--model", model)
	}

	var cleanup func()
	if len(req.JSONSchema) > 0 {
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, req.JSONSchema); err != nil {
			return nil, "", nil, fmt.Errorf("%w: invalid JSONSchema: %v", secerr.ErrValidation, err)
		}
		if compacted.Len() <= maxAgySchemaFlagBytes {
			args = append(args, "--json-schema", compacted.String())
		} else {
			f, err := os.CreateTemp("", "skeptics-agy-schema-*.json")
			if err != nil {
				return nil, "", nil, fmt.Errorf("agy: create temp schema file: %w", err)
			}
			schemaPath := f.Name()
			if _, err := f.Write(compacted.Bytes()); err != nil {
				_ = f.Close()
				_ = os.Remove(schemaPath)
				return nil, "", nil, fmt.Errorf("agy: write temp schema file: %w", err)
			}
			if err := f.Close(); err != nil {
				_ = os.Remove(schemaPath)
				return nil, "", nil, fmt.Errorf("agy: close temp schema file: %w", err)
			}
			cleanup = func() { _ = os.Remove(schemaPath) }
			args = append(args, "--json-schema", schemaPath)
		}
	}

	return args, model, cleanup, nil
}

func buildAgyStreamInput(req InvokeRequest) (string, error) {
	prompt, err := buildStdinPrompt(req, true)
	if err != nil {
		return "", err
	}
	if req.ToolPolicy == ToolPolicyReadOnly {
		hint := "TOOL POLICY (READ-ONLY HEADLESS):\nYou may ONLY use read-only file inspection tools (read_file, view_file, list_dir, find_by_name, grep_search) inside the current working directory. NEVER call run_command, shell commands, write/edit tools, or browser tools — calling run_command is auto-denied in headless mode and immediately aborts your turn with empty output."
		prompt = hint + "\n\n" + prompt
	}
	payload := agyStreamInput{
		Event: "user",
		Message: agyStreamInputEntry{
			Role:    "user",
			Content: prompt,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("agy: marshal stream-json input: %w", err)
	}
	return string(data) + "\n", nil
}

// parseAgyEnvelope extracts the final result envelope from agy's NDJSON
// stream-json output, falling back to a single JSON envelope object.
func parseAgyEnvelope(cleanStdout string) (agyEnvelope, error) {
	trimmed := strings.TrimSpace(cleanStdout)
	if trimmed == "" {
		return agyEnvelope{}, errors.New("empty stdout")
	}

	var (
		lastResult *agyEnvelope
		firstErr   error
	)
	scanner := bufio.NewScanner(strings.NewReader(trimmed))
	// Allow large NDJSON lines up to defaultMaxResponseBytes.
	scanner.Buffer(make([]byte, 0, 64<<10), int(defaultMaxResponseBytes))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev agyStreamEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ev.Event == "result" && ev.Result != nil {
			resCopy := *ev.Result
			lastResult = &resCopy
		}
	}
	if lastResult != nil {
		return *lastResult, nil
	}

	// Fallback: handle a single standalone agyEnvelope JSON object (e.g. --output-format json).
	var direct agyEnvelope
	if err := json.Unmarshal([]byte(trimmed), &direct); err == nil {
		if direct.Status != "" || direct.Error != "" || direct.Response != "" || len(bytes.TrimSpace(direct.StructuredOutput)) > 0 {
			return direct, nil
		}
	}

	if err := scanner.Err(); err != nil {
		return agyEnvelope{}, err
	}
	if firstErr != nil {
		return agyEnvelope{}, firstErr
	}
	return agyEnvelope{}, errors.New("no result event found in agy output")
}

func resolveAgyBinary(binary, defaultBinary string) (ResolvedCommand, error) {
	return resolveAgyBinaryWithFallback(
		binary,
		defaultBinary,
		runtime.GOOS,
		resolveCLIBinary,
		os.Getenv,
		func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && !fi.IsDir()
		},
	)
}

func resolveAgyBinaryWithFallback(
	binary, defaultBinary, goos string,
	primary func(binary, defaultBinary string) (ResolvedCommand, error),
	getenv func(string) string,
	fileExists func(string) bool,
) (ResolvedCommand, error) {
	resolved, err := primary(binary, defaultBinary)
	if err == nil {
		return resolved, nil
	}
	if binary == "" && goos == "windows" && getenv != nil && fileExists != nil {
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			candidate := filepath.Join(localAppData, "agy", "bin", "agy.exe")
			if fileExists(candidate) {
				return ResolvedCommand{Path: candidate}, nil
			}
		}
	}
	return ResolvedCommand{}, err
}

func classifyAgyKnownError(status, errMsg, stderrStr, stdoutStr string) error {
	combined := strings.ToLower(strings.Join([]string{status, errMsg, stderrStr, stdoutStr}, " "))

	if strings.Contains(combined, "429") ||
		strings.Contains(combined, "resource_exhausted") ||
		strings.Contains(combined, "rate limit") ||
		strings.Contains(combined, "too many requests") ||
		strings.Contains(combined, "quota") ||
		strings.Contains(combined, "usage limit") {
		return fmt.Errorf("%w: agy rate limited: %s", ErrRateLimited, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, status), 256))
	}

	if strings.Contains(combined, "401") ||
		strings.Contains(combined, "403") ||
		strings.Contains(combined, "unauthenticated") ||
		strings.Contains(combined, "unauthorized") ||
		strings.Contains(combined, "permission_denied") ||
		strings.Contains(combined, "authentication") ||
		strings.Contains(combined, "not logged in") ||
		strings.Contains(combined, "agy login") ||
		strings.Contains(combined, "login") ||
		strings.Contains(combined, "oauth") ||
		strings.Contains(combined, "credentials") ||
		strings.Contains(combined, "token expired") {
		return fmt.Errorf("%w: agy authentication error: %s", ErrAuth, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, status), 256))
	}

	if strings.Contains(combined, "500") ||
		strings.Contains(combined, "502") ||
		strings.Contains(combined, "503") ||
		strings.Contains(combined, "504") ||
		strings.Contains(combined, "unavailable") ||
		strings.Contains(combined, "overloaded") ||
		strings.Contains(combined, "econnrefused") ||
		strings.Contains(combined, "econnreset") ||
		strings.Contains(combined, "etimedout") ||
		strings.Contains(combined, "enotfound") ||
		strings.Contains(combined, "connection refused") ||
		strings.Contains(combined, "connection reset") ||
		strings.Contains(combined, "bad gateway") ||
		strings.Contains(combined, "network") ||
		strings.Contains(combined, "transient") {
		return fmt.Errorf("%w: agy unavailable: %s", ErrUnavailable, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, status), 256))
	}
	return nil
}

func classifyAgyFailure(status, errMsg, stderrStr, stdoutStr string, waitErr error) error {
	if known := classifyAgyKnownError(status, errMsg, stderrStr, stdoutStr); known != nil {
		return known
	}
	if waitErr != nil {
		return fmt.Errorf("agy exited with error (%v): %s", waitErr, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr), 512))
	}
	return fmt.Errorf("agy returned error (status=%q): %s", status, truncateForError(firstNonEmpty(errMsg, stderrStr), 512))
}
