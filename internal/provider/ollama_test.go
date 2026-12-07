package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestNormalizeOllamaHost(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", "http://localhost:11434"},
		{"localhost:11434", "http://localhost:11434"},
		{"http://localhost:11434/", "http://localhost:11434"},
		{"0.0.0.0:11434", "http://127.0.0.1:11434"},
		{"http://0.0.0.0:11434/", "http://127.0.0.1:11434"},
		{"https://ollama.example.com:8443/", "https://ollama.example.com:8443"},
	}
	for _, tc := range valid {
		got, err := NormalizeOllamaHost(tc.in)
		if err != nil {
			t.Errorf("NormalizeOllamaHost(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeOllamaHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"ftp://localhost:11434",
		"http://user:pass@localhost:11434",
		"http://localhost:11434/api/chat",
		"http://localhost:11434?foo=bar",
		"http://localhost:11434#frag",
		"http://",
	}
	for _, in := range invalid {
		if _, err := NormalizeOllamaHost(in); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("NormalizeOllamaHost(%q) expected secerr.ErrValidation, got: %v", in, err)
		}
	}
}

func TestOllamaProvider_ChatPayloadAndSchema(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`)

	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %q", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"{\"ok\":true}"}}`))
	}))
	defer srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{
		Host:  srv.URL,
		Model: "qwen3.5:9b",
	})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}

	resp, err := p.Invoke(context.Background(), InvokeRequest{
		SystemPrompt: "be concise",
		UserPrompt:   "check",
		JSONSchema:   schema,
		ToolPolicy:   ToolPolicyNone,
	})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("Content = %q, want %q", resp.Content, `{"ok":true}`)
	}
	if gotPayload["stream"] != false {
		t.Fatalf("expected stream: false, got %#v", gotPayload["stream"])
	}
	if gotPayload["think"] != false {
		t.Fatalf("expected think: false when JSONSchema is set, got %#v", gotPayload["think"])
	}
	if gotPayload["format"] == nil {
		t.Fatal("expected format JSON schema object in request payload")
	}
}

func TestOllamaProvider_RejectsRedirects(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/evil", code)
		}))
		defer srv.Close()

		p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
		if err != nil {
			t.Fatalf("NewOllamaProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt: "hi",
			ToolPolicy: ToolPolicyNone,
		})
		if err == nil {
			t.Fatalf("expected redirect %d to fail closed", code)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "redirect") {
			t.Fatalf("expected redirect error for status %d, got: %v", code, err)
		}
	}
}

func TestOllamaProvider_ResponseSizeCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Write > 8 MiB (or custom small cap)
		_, _ = w.Write([]byte(`{"message":{"content":"` + strings.Repeat("a", 9<<20) + `"}}`))
	}))
	defer srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "big",
		ToolPolicy: ToolPolicyNone,
	})
	if err == nil {
		t.Fatal("expected >8 MiB response to fail")
	}
}

func TestOllamaProvider_Unreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{Host: closedURL, Model: "qwen3.5:9b"})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "hi",
		ToolPolicy: ToolPolicyNone,
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got: %v", err)
	}
	if !IsRetryable(err) {
		t.Fatalf("expected connection-refused ErrUnavailable to be retryable, got false: %v", err)
	}
}

func TestOllamaProvider_ModelNotFound404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model 'missing:latest' not found"}`))
	}))
	defer srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "missing:latest"})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "hi",
		ToolPolicy: ToolPolicyNone,
	})
	if err == nil {
		t.Fatal("expected 404 error")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected 404 to satisfy errors.Is(err, ErrUnavailable), got: %v", err)
	}
	if IsRetryable(err) {
		t.Fatalf("expected Ollama 404 model-not-found to be non-retryable, got true: %v", err)
	}
	if !strings.Contains(err.Error(), "missing:latest") || !strings.Contains(err.Error(), "ollama pull") {
		t.Fatalf("expected actionable 404 error mentioning model and ollama pull, got: %v", err)
	}
}

func TestOllamaProvider_Server503IsRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"server busy"}`))
	}))
	defer srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "hi",
		ToolPolicy: ToolPolicyNone,
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for 503, got: %v", err)
	}
	if !IsRetryable(err) {
		t.Fatalf("expected Ollama HTTP 503 to be retryable, got false: %v", err)
	}
}

func TestOllamaProvider_SchemaViolation(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"message":{"content":"{\"ok\":\"not-a-bool\"}"}}`))
	}))
	defer srv.Close()

	p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
	if err != nil {
		t.Fatalf("NewOllamaProvider: %v", err)
	}
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "check",
		JSONSchema: schema,
		ToolPolicy: ToolPolicyNone,
	})
	if !errors.Is(err, ErrSchemaValidation) {
		t.Fatalf("expected ErrSchemaValidation, got: %v", err)
	}
}

func TestOllamaProvider_SlowHeadersAndSlowBodyTimeout(t *testing.T) {
	t.Run("slow_headers", func(t *testing.T) {
		unblock := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-unblock:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(unblock)

		p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
		if err != nil {
			t.Fatalf("NewOllamaProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt: "hi",
			ToolPolicy: ToolPolicyNone,
			Timeout:    80 * time.Millisecond,
		})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("expected ErrTimeout on slow headers, got: %v", err)
		}
	})

	t.Run("slow_body", func(t *testing.T) {
		unblock := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message":{"content":"partial`))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-unblock:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(unblock)

		p, err := NewOllamaProvider(OllamaConfig{Host: srv.URL, Model: "qwen3.5:9b"})
		if err != nil {
			t.Fatalf("NewOllamaProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt: "hi",
			ToolPolicy: ToolPolicyNone,
			Timeout:    100 * time.Millisecond,
		})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("expected ErrTimeout on slow body read, got: %v", err)
		}
	})
}
