package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const geminiHelperMarker = "skeptics-gemini-helper:"

// TestGeminiHelperProcess acts as a fake `gemini` CLI binary when invoked via
// os.Executable() with `-test.run=^TestGeminiHelperProcess$ -- skeptics-gemini-helper:<mode>`.
func TestGeminiHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--")
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	if !strings.HasPrefix(os.Args[idx+1], geminiHelperMarker) {
		return
	}
	mode := strings.TrimPrefix(os.Args[idx+1], geminiHelperMarker)
	geminiArgs := os.Args[idx+2:]

	stdinBytes, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()

	switch mode {
	case "echo_bar", "echo_car":
		inner := map[string]any{
			"args":  geminiArgs,
			"stdin": string(stdinBytes),
			"cwd":   cwd,
			"env":   os.Environ(),
		}
		innerJSON, _ := json.Marshal(inner)
		env := map[string]any{
			"session_id": "sess-123",
			"response":   string(innerJSON),
			"stats":      map[string]any{"models": map[string]any{}},
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "fenced_json":
		env := map[string]any{
			"session_id": "sess-fence",
			"response":   "Here is the result:\n```json\r\n{\"status\":\"ok\"}\r\n```\n",
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "bad_schema_fenced":
		env := map[string]any{
			"session_id": "sess-bad",
			"response":   "Preamble text\n```json\n{\"status\":123}\n```\nTrailing text",
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "rate_limit_numeric":
		_, _ = os.Stdout.WriteString(`{"session_id":"s1","response":"","error":{"type":"ApiError","message":"Quota exceeded","code":429}}`)
		os.Exit(1)

	case "rate_limit_string":
		_, _ = os.Stdout.WriteString(`{"session_id":"s2","response":"","error":{"type":"ApiError","message":"Resource exhausted","code":"RESOURCE_EXHAUSTED"}}`)
		os.Exit(1)

	case "auth_error_401":
		_, _ = os.Stdout.WriteString(`{"session_id":"s3","response":"","error":{"type":"AuthError","message":"Unauthorized","code":401}}`)
		os.Exit(1)

	case "auth_error_login_stderr":
		_, _ = os.Stderr.WriteString("Error: Please login with Google OAuth to continue.")
		os.Exit(1)

	case "unavailable_503":
		_, _ = os.Stdout.WriteString(`{"session_id":"s4","response":"","error":{"type":"ApiError","message":"Service unavailable","code":503}}`)
		os.Exit(1)

	case "unavailable_network_stderr":
		_, _ = os.Stderr.WriteString("Error: fetch failed: ECONNRESET transient network error")
		os.Exit(1)

	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown gemini helper mode %q\n", mode)
		os.Exit(2)
	}
}

func newHelperGeminiProvider(t *testing.T, mode string, cfg GeminiConfig) *GeminiProvider {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cfg.resolveCmd = func(_, _ string) (ResolvedCommand, error) {
		return ResolvedCommand{
			Path:       exe,
			PrefixArgs: []string{"-test.run=^TestGeminiHelperProcess$", "--", geminiHelperMarker + mode},
		}, nil
	}
	p, err := NewGeminiProvider(cfg)
	if err != nil {
		t.Fatalf("NewGeminiProvider: %v", err)
	}
	return p
}

func TestGeminiProvider_Metadata(t *testing.T) {
	p, err := NewGeminiProvider(GeminiConfig{})
	if err != nil {
		t.Fatalf("NewGeminiProvider: %v", err)
	}
	if p.Name() != "gemini" {
		t.Fatalf("Name() = %q, want gemini", p.Name())
	}
	if !p.Capabilities().SupportsReadOnlyTools {
		t.Fatal("GeminiProvider must report SupportsReadOnlyTools == true")
	}
}

func TestGeminiEnvExplicitDeny_BeltAndSuspenders(t *testing.T) {
	requiredDenied := []string{
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"GOOGLE_CLOUD_PROJECT",
		"GOOGLE_CLOUD_PROJECT_ID",
		"GOOGLE_CLOUD_LOCATION",
		"GOOGLE_GENAI_USE_VERTEXAI",
		"GEMINI_MODEL",
	}
	baseEnv := make([]string, 0, len(requiredDenied))
	for _, k := range requiredDenied {
		baseEnv = append(baseEnv, k+"=secret")
	}
	// Pass every key in extraAllow as well so ONLY geminiEnvExplicitDeny can block them.
	filtered := filterCLIEnv(baseEnv, requiredDenied, geminiEnvExplicitDeny, []string{"NO_BROWSER=1"})
	for _, kv := range filtered {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains(requiredDenied, strings.ToUpper(k)) {
			t.Fatalf("expected %s to be explicitly denied by geminiEnvExplicitDeny, but it survived filtering", k)
		}
	}
}

func TestGeminiProvider_ArgsEnvAndStdinAssembly(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{
		"type": "object",
		"properties": {
			"args":  {"type": "array"},
			"stdin": {"type": "string"},
			"cwd":   {"type": "string"},
			"env":   {"type": "array"}
		},
		"required": ["args", "stdin", "cwd", "env"]
	}`)

	t.Run("BAR_args_env_stripping_and_stdin", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "echo_bar", GeminiConfig{
			Model: "gemini-2.5-pro",
			baseEnv: func() []string {
				return []string{
					"Path=" + os.Getenv("PATH"),
					"SystemRoot=" + os.Getenv("SystemRoot"),
					"TEMP=" + os.TempDir(),
					"HOME=" + wsDir,
					"USERPROFILE=" + wsDir,
					"GEMINI_API_KEY=secret-gemini-key",
					"GOOGLE_API_KEY=secret-google-key",
					"GOOGLE_APPLICATION_CREDENTIALS=/tmp/sa.json",
					"GOOGLE_CLOUD_PROJECT=my-proj",
					"GOOGLE_CLOUD_PROJECT_ID=my-proj-id",
					"GOOGLE_CLOUD_LOCATION=us-central1",
					"GOOGLE_GENAI_USE_VERTEXAI=true",
					"GEMINI_MODEL=gemini-override-from-env",
					"AWS_SECRET_ACCESS_KEY=aws-secret",
				}
			},
		})

		resp, err := p.Invoke(context.Background(), InvokeRequest{
			SystemPrompt: "You are a strict reviewer.",
			UserPrompt:   "Audit this document.",
			JSONSchema:   schema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke(BAR) failed: %v", err)
		}
		if resp.Provider != "gemini" {
			t.Fatalf("Provider = %q, want gemini", resp.Provider)
		}
		if resp.Model != "gemini-2.5-pro" {
			t.Fatalf("Model = %q, want gemini-2.5-pro", resp.Model)
		}

		var got struct {
			Args  []string `json:"args"`
			Stdin string   `json:"stdin"`
			CWD   string   `json:"cwd"`
			Env   []string `json:"env"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
			t.Fatalf("unmarshal response content: %v (raw=%s)", err, resp.Content)
		}

		assertFlagValue(t, got.Args, "--approval-mode", "default")
		assertFlagValue(t, got.Args, "--allowed-mcp-server-names", "__skeptics_none__")
		assertFlagValue(t, got.Args, "--extensions", "none")
		assertFlagValue(t, got.Args, "-o", "json")
		assertFlagValue(t, got.Args, "-p", "")
		assertFlagValue(t, got.Args, "-m", "gemini-2.5-pro")

		if !strings.Contains(got.Stdin, "You are a strict reviewer.") {
			t.Errorf("stdin missing system prompt: %q", got.Stdin)
		}
		if !strings.Contains(got.Stdin, "Audit this document.") {
			t.Errorf("stdin missing user prompt: %q", got.Stdin)
		}
		if !strings.Contains(got.Stdin, `"required":["args","stdin","cwd","env"]`) {
			t.Errorf("stdin missing minified JSON schema: %q", got.Stdin)
		}

		wantCWD, _ := filepath.EvalSymlinks(wsDir)
		gotCWD, _ := filepath.EvalSymlinks(got.CWD)
		if !strings.EqualFold(gotCWD, wantCWD) {
			t.Fatalf("cwd = %q, want %q", gotCWD, wantCWD)
		}

		envMap := map[string]string{}
		for _, kv := range got.Env {
			k, v, ok := strings.Cut(kv, "=")
			if ok {
				envMap[strings.ToUpper(k)] = v
			}
		}
		if envMap["NO_BROWSER"] != "1" {
			t.Errorf("NO_BROWSER = %q, want \"1\"", envMap["NO_BROWSER"])
		}
		if _, ok := envMap["PATH"]; !ok {
			t.Errorf("expected PATH to be preserved, got env: %v", got.Env)
		}
		for _, stripped := range []string{
			"GEMINI_API_KEY",
			"GOOGLE_API_KEY",
			"GOOGLE_APPLICATION_CREDENTIALS",
			"GOOGLE_CLOUD_PROJECT",
			"GOOGLE_CLOUD_PROJECT_ID",
			"GOOGLE_CLOUD_LOCATION",
			"GOOGLE_GENAI_USE_VERTEXAI",
			"GEMINI_MODEL",
			"AWS_SECRET_ACCESS_KEY",
		} {
			if _, found := envMap[stripped]; found {
				t.Errorf("forbidden env var %s leaked to gemini child process", stripped)
			}
		}
	})

	t.Run("CAR_args_without_model", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "echo_car", GeminiConfig{})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "Inspect files.",
			JSONSchema:   schema,
			ToolPolicy:   ToolPolicyReadOnly,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke(CAR) failed: %v", err)
		}
		var got struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		assertFlagValue(t, got.Args, "--approval-mode", "default")
		assertFlagValue(t, got.Args, "--allowed-mcp-server-names", "__skeptics_none__")
		assertFlagValue(t, got.Args, "--extensions", "none")
		assertFlagValue(t, got.Args, "-o", "json")
		assertFlagValue(t, got.Args, "-p", "")
		if slices.Contains(got.Args, "-m") {
			t.Errorf("expected no -m flag when model is empty, got %v", got.Args)
		}
	})
}

func TestGeminiProvider_GuardsAndValidation(t *testing.T) {
	wsDir := t.TempDir()

	t.Run("empty_workspace_dir", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "fenced_json", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: "",
		})
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation for empty WorkspaceDir, got: %v", err)
		}
	})

	t.Run("leading_dash_model_rejected", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "fenced_json", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			Model:        "-evil-flag",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for leading-dash model, got: %v", err)
		}
	})

	t.Run("invalid_json_schema_rejected", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "fenced_json", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   []byte(`{not valid json`),
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for invalid JSONSchema, got: %v", err)
		}
	})

	t.Run("missing_binary_non_retryable", func(t *testing.T) {
		p, err := NewGeminiProvider(GeminiConfig{Binary: "nonexistent-gemini-binary-xyz-99999"})
		if err != nil {
			t.Fatalf("NewGeminiProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable for missing binary, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected missing binary to be non-retryable, got true: %v", err)
		}
	})
}

func TestGeminiProvider_EnvelopeExtractionAndErrors(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)

	t.Run("fenced_json_extracted_and_validated", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "fenced_json", GeminiConfig{})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   schema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}
		if resp.Content != `{"status":"ok"}` {
			t.Fatalf("Content = %q, want %q", resp.Content, `{"status":"ok"}`)
		}
	})

	t.Run("schema_mismatch_preserves_full_unstripped_response", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "bad_schema_fenced", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   schema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation, got: %v", err)
		}
		var sve *SchemaValidationError
		if !errors.As(err, &sve) {
			t.Fatalf("expected *SchemaValidationError, got %T", err)
		}
		if !strings.Contains(sve.RawOutput, "Preamble text") || !strings.Contains(sve.RawOutput, "Trailing text") {
			t.Fatalf("expected full unstripped env.Response in RawOutput, got %q", sve.RawOutput)
		}
	})

	t.Run("rate_limit_numeric_429", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "rate_limit_numeric", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("expected numeric 429 to be retryable")
		}
	})

	t.Run("rate_limit_string_RESOURCE_EXHAUSTED", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "rate_limit_string", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("expected RESOURCE_EXHAUSTED to be retryable")
		}
	})

	t.Run("auth_401", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "auth_error_401", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("expected ErrAuth, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected ErrAuth to be non-retryable")
		}
	})

	t.Run("auth_login_stderr", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "auth_error_login_stderr", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("expected ErrAuth, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected ErrAuth to be non-retryable")
		}
	})

	t.Run("unavailable_503", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "unavailable_503", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("expected 503 ErrUnavailable to be retryable")
		}
	})

	t.Run("unavailable_network_stderr", func(t *testing.T) {
		p := newHelperGeminiProvider(t, "unavailable_network_stderr", GeminiConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("expected transient network error to be retryable")
		}
	})
}
