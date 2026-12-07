package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const defaultOllamaHostURL = "http://localhost:11434"

// OllamaConfig configures the local/remote Ollama HTTP adapter.
type OllamaConfig struct {
	Host             string
	Model            string
	DefaultTimeout   time.Duration
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

// OllamaProvider invokes Ollama's POST /api/chat endpoint.
type OllamaProvider struct {
	baseURL          string
	model            string
	defaultTimeout   time.Duration
	client           *http.Client
	maxResponseBytes int64
}

var _ Provider = (*OllamaProvider)(nil)

// NormalizeOllamaHost validates and normalizes an OLLAMA_HOST / ollama.host value.
// It checks for a missing scheme before url.Parse, normalizes 0.0.0.0 to 127.0.0.1,
// strips trailing slashes, validates http/https, and rejects userinfo, non-root
// paths, query strings, and fragments.
func NormalizeOllamaHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultOllamaHostURL, nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("%w: invalid ollama host %q: %v", secerr.ErrValidation, raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: invalid ollama host scheme %q (must be http or https)", secerr.ErrValidation, u.Scheme)
	}
	u.Scheme = scheme

	if u.User != nil {
		return "", fmt.Errorf("%w: ollama host %q must not contain userinfo", secerr.ErrValidation, raw)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("%w: ollama host %q must not contain a non-root path", secerr.ErrValidation, raw)
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", fmt.Errorf("%w: ollama host %q must not contain query parameters", secerr.ErrValidation, raw)
	}
	if u.Fragment != "" || u.RawFragment != "" {
		return "", fmt.Errorf("%w: ollama host %q must not contain a fragment", secerr.ErrValidation, raw)
	}

	hostname := u.Hostname()
	if hostname == "" {
		return "", fmt.Errorf("%w: ollama host %q has empty hostname", secerr.ErrValidation, raw)
	}
	if hostname == "0.0.0.0" {
		if port := u.Port(); port != "" {
			u.Host = net.JoinHostPort("127.0.0.1", port)
		} else {
			u.Host = "127.0.0.1"
		}
	}
	u.Path = ""
	u.RawPath = ""
	return u.String(), nil
}

// NewOllamaProvider constructs a hardened OllamaProvider.
func NewOllamaProvider(cfg OllamaConfig) (*OllamaProvider, error) {
	baseURL, err := NormalizeOllamaHost(cfg.Host)
	if err != nil {
		return nil, err
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return fmt.Errorf("ollama: HTTP redirects are disabled (refused redirect to %s)", req.URL.String())
			},
		}
	}
	return &OllamaProvider{
		baseURL:          baseURL,
		model:            cfg.Model,
		defaultTimeout:   cfg.DefaultTimeout,
		client:           client,
		maxResponseBytes: maxBytes,
	}, nil
}

func (p *OllamaProvider) Name() string {
	return "ollama"
}

func (p *OllamaProvider) Capabilities() Capabilities {
	return Capabilities{SupportsReadOnlyTools: false}
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Think    *bool           `json:"think,omitempty"`
	Format   json.RawMessage `json:"format,omitempty"`
}

type ollamaChatResponse struct {
	Message ollamaMessage `json:"message"`
	Error   string        `json:"error"`
}

func (p *OllamaProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}

	model := req.Model
	if model == "" {
		model = p.model
	}
	if model == "" {
		return InvokeResponse{}, fmt.Errorf("%w: ollama provider requires a non-empty model", secerr.ErrValidation)
	}

	ctx, cancel := effectiveDeadline(ctx, req.Timeout, p.defaultTimeout)
	defer cancel()

	var messages []ollamaMessage
	if req.SystemPrompt != "" {
		messages = append(messages, ollamaMessage{Role: "system", Content: req.SystemPrompt})
	}
	messages = append(messages, ollamaMessage{Role: "user", Content: req.UserPrompt})

	payload := ollamaChatRequest{
		Model:    model,
		Messages: messages,
		Stream:   false,
	}
	if len(req.JSONSchema) > 0 {
		if !json.Valid(req.JSONSchema) {
			return InvokeResponse{}, fmt.Errorf("%w: invalid JSON schema passed to ollama", secerr.ErrValidation)
		}
		thinkFalse := false
		payload.Think = &thinkFalse
		payload.Format = json.RawMessage(req.JSONSchema)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return InvokeResponse{}, fmt.Errorf("ollama: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/chat", bytes.NewReader(bodyBytes))
	if err != nil {
		return InvokeResponse{}, fmt.Errorf("ollama: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return InvokeResponse{}, classifyOllamaNetErr(ctx, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, p.maxResponseBytes+1))
	if err != nil {
		return InvokeResponse{}, classifyOllamaNetErr(ctx, err)
	}
	if int64(len(rawBody)) > p.maxResponseBytes {
		return InvokeResponse{}, fmt.Errorf("ollama: response body exceeded %d byte limit", p.maxResponseBytes)
	}

	if resp.StatusCode == http.StatusNotFound {
		return InvokeResponse{}, markNonRetryable(fmt.Errorf("%w: ollama model %q not found (HTTP 404); run `ollama pull %s` to download it", ErrUnavailable, model, model))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return InvokeResponse{}, fmt.Errorf("%w: ollama returned HTTP %d", ErrAuth, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return InvokeResponse{}, fmt.Errorf("%w: ollama returned HTTP 429", ErrRateLimited)
	}
	if resp.StatusCode >= 500 {
		return InvokeResponse{}, fmt.Errorf("%w: ollama returned HTTP %d: %s", ErrUnavailable, resp.StatusCode, truncateForError(string(rawBody), 256))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return InvokeResponse{}, fmt.Errorf("ollama: unexpected HTTP %d: %s", resp.StatusCode, truncateForError(string(rawBody), 256))
	}

	var chatResp ollamaChatResponse
	if err := json.Unmarshal(rawBody, &chatResp); err != nil {
		return InvokeResponse{}, &SchemaValidationError{
			RawOutput: string(rawBody),
			Cause:     fmt.Errorf("decode ollama response JSON: %w", err),
		}
	}
	if chatResp.Error != "" {
		return InvokeResponse{}, fmt.Errorf("ollama: API error: %s", chatResp.Error)
	}

	content := chatResp.Message.Content
	if len(req.JSONSchema) > 0 {
		if err := ValidateJSON(req.JSONSchema, []byte(content)); err != nil {
			return InvokeResponse{}, err
		}
	}

	return InvokeResponse{
		Content:   content,
		RawOutput: string(rawBody),
		Provider:  p.Name(),
		Model:     model,
		Duration:  time.Since(start),
	}, nil
}

func classifyOllamaNetErr(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: ollama request timed out: %v", ErrTimeout, err)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return fmt.Errorf("%w: ollama request timed out: %v", ErrTimeout, err)
		}
		if strings.Contains(strings.ToLower(urlErr.Error()), "redirect") {
			return fmt.Errorf("ollama: %w", err)
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: ollama request timed out: %v", ErrTimeout, err)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w: ollama host unreachable: %v", ErrUnavailable, err)
}

func truncateForError(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
