package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// GeminiConfig configures the headless Gemini CLI adapter.
type GeminiConfig struct {
	Binary         string
	Model          string
	DefaultTimeout time.Duration
	MaxOutputBytes int64

	// Unexported test seams (default to OS implementations when nil).
	resolveCmd func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv    func() []string
}

// GeminiProvider invokes the local `gemini` CLI in headless subscription OAuth mode.
type GeminiProvider struct {
	binary         string
	model          string
	defaultTimeout time.Duration
	maxOutputBytes int64
	resolveCmd     func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv        func() []string
}

var _ Provider = (*GeminiProvider)(nil)

var geminiEnvExplicitDeny = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_CLOUD_PROJECT",
	"GOOGLE_CLOUD_PROJECT_ID",
	"GOOGLE_CLOUD_LOCATION",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"GEMINI_MODEL",
}

// NewGeminiProvider constructs a GeminiProvider.
func NewGeminiProvider(cfg GeminiConfig) (*GeminiProvider, error) {
	maxBytes := cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	envFn := cfg.baseEnv
	if envFn == nil {
		envFn = os.Environ
	}
	return &GeminiProvider{
		binary:         cfg.Binary,
		model:          cfg.Model,
		defaultTimeout: cfg.DefaultTimeout,
		maxOutputBytes: maxBytes,
		resolveCmd:     cfg.resolveCmd,
		baseEnv:        envFn,
	}, nil
}

func (p *GeminiProvider) Name() string {
	return "gemini"
}

func (p *GeminiProvider) Capabilities() Capabilities {
	return Capabilities{SupportsReadOnlyTools: true}
}

type geminiEnvelope struct {
	SessionID string          `json:"session_id"`
	Response  string          `json:"response"`
	Stats     json.RawMessage `json:"stats"`
	Error     *geminiError    `json:"error"`
}

type geminiError struct {
	Type    string          `json:"type"`
	Message string          `json:"message"`
	Code    json.RawMessage `json:"code"`
}

func (p *GeminiProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}
	if strings.TrimSpace(req.WorkspaceDir) == "" {
		return InvokeResponse{}, fmt.Errorf("%w: gemini provider requires a non-empty WorkspaceDir (never inherits host CWD)", secerr.ErrIsolation)
	}

	args, effectiveModel, err := buildGeminiArgs(req, p.model)
	if err != nil {
		return InvokeResponse{}, err
	}

	stdinPrompt, err := buildStdinPrompt(req, true)
	if err != nil {
		return InvokeResponse{}, err
	}

	res, err := runCLISubprocess(ctx, cliRunRequest{
		ProviderName:   p.Name(),
		Binary:         p.binary,
		DefaultBinary:  "gemini",
		Args:           args,
		Stdin:          stdinPrompt,
		WorkspaceDir:   req.WorkspaceDir,
		Timeout:        req.Timeout,
		DefaultTimeout: p.defaultTimeout,
		MaxOutputBytes: p.maxOutputBytes,
		BaseEnv:        p.baseEnv,
		DenyEnv:        geminiEnvExplicitDeny,
		ExtraSetEnv:    []string{"NO_BROWSER=1"},
		ResolveCmd:     p.resolveCmd,
	})
	if err != nil {
		return InvokeResponse{}, err
	}

	cleanStdout := stripANSI(res.Stdout)
	var env geminiEnvelope
	jsonErr := json.Unmarshal([]byte(cleanStdout), &env)

	if jsonErr == nil && env.Error != nil {
		return InvokeResponse{}, classifyGeminiFailure(env.Error, res.Stderr, cleanStdout, res.WaitErr)
	}
	if res.WaitErr != nil {
		return InvokeResponse{}, classifyGeminiFailure(nil, res.Stderr, cleanStdout, res.WaitErr)
	}
	if jsonErr != nil {
		if knownErr := classifyGeminiKnownError(nil, res.Stderr, cleanStdout); knownErr != nil {
			return InvokeResponse{}, knownErr
		}
		return InvokeResponse{}, &SchemaValidationError{
			RawOutput: cleanStdout,
			Cause:     fmt.Errorf("invalid gemini JSON envelope: %w", jsonErr),
		}
	}

	var content string
	if len(req.JSONSchema) > 0 {
		payload := ExtractJSONPayload(env.Response)
		if err := ValidateJSON(req.JSONSchema, payload); err != nil {
			var sve *SchemaValidationError
			if errors.As(err, &sve) {
				return InvokeResponse{}, &SchemaValidationError{
					RawOutput: env.Response,
					Cause:     sve.Cause,
				}
			}
			return InvokeResponse{}, err
		}
		content = string(payload)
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

func buildGeminiArgs(req InvokeRequest, defaultModel string) ([]string, string, error) {
	args := []string{
		"--approval-mode", "default",
		"--allowed-mcp-server-names", "__skeptics_none__",
		"--extensions", "none",
		"-o", "json",
		"-p", "",
	}

	model := req.Model
	if model == "" {
		model = defaultModel
	}
	if model != "" {
		if strings.HasPrefix(model, "-") {
			return nil, "", fmt.Errorf("%w: gemini model %q must not start with '-'", secerr.ErrValidation, model)
		}
		args = append(args, "-m", model)
	}
	return args, model, nil
}

func parseGeminiErrorCode(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal([]byte(trimmed), &s); err == nil {
		return strings.TrimSpace(s)
	}
	return trimmed
}

var ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func stripANSI(s string) string {
	return strings.TrimSpace(ansiEscapePattern.ReplaceAllString(s, ""))
}

func classifyGeminiKnownError(gErr *geminiError, stderrStr, stdoutStr string) error {
	var codeStr, errType, errMsg string
	if gErr != nil {
		codeStr = parseGeminiErrorCode(gErr.Code)
		errType = strings.TrimSpace(gErr.Type)
		errMsg = strings.TrimSpace(gErr.Message)
	}
	combined := strings.ToLower(strings.Join([]string{codeStr, errType, errMsg, stderrStr, stdoutStr}, " "))

	if codeStr == "429" ||
		strings.EqualFold(codeStr, "RESOURCE_EXHAUSTED") ||
		strings.Contains(combined, "429") ||
		strings.Contains(combined, "resource_exhausted") ||
		strings.Contains(combined, "rate limit") ||
		strings.Contains(combined, "too many requests") ||
		strings.Contains(combined, "quota") {
		return fmt.Errorf("%w: gemini rate limited: %s", ErrRateLimited, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, codeStr), 256))
	}

	if codeStr == "401" ||
		codeStr == "403" ||
		strings.EqualFold(codeStr, "UNAUTHENTICATED") ||
		strings.EqualFold(codeStr, "PERMISSION_DENIED") ||
		strings.Contains(combined, "401") ||
		strings.Contains(combined, "403") ||
		strings.Contains(combined, "unauthenticated") ||
		strings.Contains(combined, "unauthorized") ||
		strings.Contains(combined, "permission_denied") ||
		strings.Contains(combined, "authentication") ||
		strings.Contains(combined, "error authenticating") ||
		strings.Contains(combined, "not logged in") ||
		strings.Contains(combined, "login") ||
		strings.Contains(combined, "oauth") ||
		strings.Contains(combined, "invalid api key") ||
		strings.Contains(combined, "credentials") {
		return fmt.Errorf("%w: gemini authentication error: %s", ErrAuth, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, codeStr), 256))
	}

	if codeStr == "500" ||
		codeStr == "502" ||
		codeStr == "503" ||
		codeStr == "504" ||
		strings.EqualFold(codeStr, "UNAVAILABLE") ||
		strings.EqualFold(codeStr, "INTERNAL") ||
		strings.Contains(combined, "500") ||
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
		return fmt.Errorf("%w: gemini unavailable: %s", ErrUnavailable, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr, codeStr), 256))
	}
	return nil
}

func classifyGeminiFailure(gErr *geminiError, stderrStr, stdoutStr string, waitErr error) error {
	if known := classifyGeminiKnownError(gErr, stderrStr, stdoutStr); known != nil {
		return known
	}
	var codeStr, errType, errMsg string
	if gErr != nil {
		codeStr = parseGeminiErrorCode(gErr.Code)
		errType = strings.TrimSpace(gErr.Type)
		errMsg = strings.TrimSpace(gErr.Message)
	}
	if waitErr != nil {
		return fmt.Errorf("gemini exited with error (%v): %s", waitErr, truncateForError(firstNonEmpty(errMsg, stderrStr, stdoutStr), 512))
	}
	return fmt.Errorf("gemini returned error (type=%q code=%q): %s", errType, codeStr, truncateForError(firstNonEmpty(errMsg, stderrStr), 512))
}
