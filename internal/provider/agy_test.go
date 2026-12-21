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

const agyHelperMarker = "skeptics-agy-helper:"

// TestAgyHelperProcess acts as a fake `agy` CLI binary when invoked via
// os.Executable() with `-test.run=^TestAgyHelperProcess$ -- skeptics-agy-helper:<mode>`.
func TestAgyHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--")
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	if !strings.HasPrefix(os.Args[idx+1], agyHelperMarker) {
		return
	}
	mode := strings.TrimPrefix(os.Args[idx+1], agyHelperMarker)
	agyArgs := os.Args[idx+2:]

	stdinBytes, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()

	switch mode {
	case "echo_bar", "echo_car":
		var in agyStreamInput
		_ = json.Unmarshal(stdinBytes, &in)
		inner := map[string]any{
			"args":  agyArgs,
			"stdin": in.Message.Content,
			"event": in.Event,
			"role":  in.Message.Role,
			"cwd":   cwd,
			"env":   os.Environ(),
		}
		innerJSON, _ := json.Marshal(inner)
		ev := map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":   "conv-123",
				"status":            "SUCCESS",
				"response":          string(innerJSON),
				"duration_seconds":  1.25,
				"num_turns":         1,
				"structured_output": json.RawMessage(innerJSON),
			},
		}
		out, _ := json.Marshal(ev)
		_, _ = os.Stdout.WriteString(`{"event":"init","conversation_id":"conv-123"}` + "\n")
		_, _ = os.Stdout.Write(out)
		_, _ = os.Stdout.WriteString("\n")
		os.Exit(0)

	case "schema_file_check":
		schemaArg := ""
		for i := 0; i < len(agyArgs)-1; i++ {
			if agyArgs[i] == "--json-schema" {
				schemaArg = agyArgs[i+1]
				break
			}
		}
		data, err := os.ReadFile(schemaArg)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "failed to read schema file %q: %v", schemaArg, err)
			os.Exit(1)
		}
		ev := map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":   "conv-schema",
				"status":            "SUCCESS",
				"response":          fmt.Sprintf(`{"status":"ok","schema_path":%q,"schema_bytes":%d}`, schemaArg, len(data)),
				"structured_output": map[string]any{"status": "ok", "schema_path": schemaArg, "schema_bytes": len(data)},
			},
		}
		out, _ := json.Marshal(ev)
		_, _ = os.Stdout.Write(out)
		_, _ = os.Stdout.WriteString("\n")
		os.Exit(0)

	case "fenced_json_fallback":
		ev := map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":   "conv-fence",
				"status":            "SUCCESS",
				"response":          "Here is the result:\n```json\r\n{\"status\":\"ok\"}\r\n```\n",
				"structured_output": nil,
			},
		}
		out, _ := json.Marshal(ev)
		_, _ = os.Stdout.Write(out)
		_, _ = os.Stdout.WriteString("\n")
		os.Exit(0)

	case "direct_json_envelope":
		env := map[string]any{
			"conversation_id":   "conv-direct",
			"status":            "SUCCESS",
			"response":          "fallback",
			"structured_output": map[string]any{"status": "ok"},
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "bad_schema_response":
		ev := map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id":   "conv-bad",
				"status":            "SUCCESS",
				"response":          "Preamble text\n```json\n{\"status\":123}\n```\nTrailing text",
				"structured_output": nil,
			},
		}
		out, _ := json.Marshal(ev)
		_, _ = os.Stdout.Write(out)
		_, _ = os.Stdout.WriteString("\n")
		os.Exit(0)

	case "rate_limit_envelope":
		_, _ = os.Stdout.WriteString(`{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"","error":"429 RESOURCE_EXHAUSTED: Quota exceeded"}}` + "\n")
		os.Exit(1)

	case "auth_error_envelope":
		_, _ = os.Stdout.WriteString(`{"event":"result","result":{"conversation_id":"c2","status":"ERROR","response":"","error":"UNAUTHENTICATED: not logged in, run agy login"}}` + "\n")
		os.Exit(1)

	case "unavailable_503":
		_, _ = os.Stdout.WriteString(`{"event":"result","result":{"conversation_id":"c3","status":"ERROR","response":"","error":"503 Service unavailable"}}` + "\n")
		os.Exit(1)

	case "unavailable_network_stderr":
		_, _ = os.Stderr.WriteString("Error: fetch failed: ECONNRESET transient network error")
		os.Exit(1)

	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown agy helper mode %q\n", mode)
		os.Exit(2)
	}
}

func newHelperAgyProvider(t *testing.T, mode string, cfg AgyConfig) *AgyProvider {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cfg.resolveCmd = func(_, _ string) (ResolvedCommand, error) {
		return ResolvedCommand{
			Path:       exe,
			PrefixArgs: []string{"-test.run=^TestAgyHelperProcess$", "--", agyHelperMarker + mode},
		}, nil
	}
	p, err := NewAgyProvider(cfg)
	if err != nil {
		t.Fatalf("NewAgyProvider: %v", err)
	}
	return p
}

func TestAgyProvider_Metadata(t *testing.T) {
	p, err := NewAgyProvider(AgyConfig{})
	if err != nil {
		t.Fatalf("NewAgyProvider: %v", err)
	}
	if p.Name() != "agy" {
		t.Fatalf("Name() = %q, want agy", p.Name())
	}
	if !p.Capabilities().SupportsReadOnlyTools {
		t.Fatal("AgyProvider must report SupportsReadOnlyTools == true")
	}
}

func TestAgyBinaryWindowsFallback(t *testing.T) {
	wantPath := filepath.Join(`C:\Users\tester\AppData\Local`, "agy", "bin", "agy.exe")
	resolved, err := resolveAgyBinaryWithFallback(
		"",
		"agy",
		"windows",
		func(_, _ string) (ResolvedCommand, error) {
			return ResolvedCommand{}, markNonRetryable(errors.New("not on PATH"))
		},
		func(k string) string {
			if k == "LOCALAPPDATA" {
				return `C:\Users\tester\AppData\Local`
			}
			return ""
		},
		func(p string) bool {
			return p == wantPath
		},
	)
	if err != nil {
		t.Fatalf("resolveAgyBinaryWithFallback failed: %v", err)
	}
	if resolved.Path != wantPath {
		t.Fatalf("resolved.Path = %q, want %q", resolved.Path, wantPath)
	}

	// Explicit binary override must NOT fall back to LOCALAPPDATA.
	_, err = resolveAgyBinaryWithFallback(
		"custom-agy-missing",
		"agy",
		"windows",
		func(_, _ string) (ResolvedCommand, error) {
			return ResolvedCommand{}, ErrUnavailable
		},
		func(string) string { return `C:\Users\tester\AppData\Local` },
		func(string) bool { return true },
	)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for explicit missing binary, got: %v", err)
	}
}

func TestAgyProvider_ArgsEnvAndStdinAssembly(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{
		"type": "object",
		"properties": {
			"args":  {"type": "array"},
			"stdin": {"type": "string"},
			"event": {"type": "string"},
			"role":  {"type": "string"},
			"cwd":   {"type": "string"},
			"env":   {"type": "array"}
		},
		"required": ["args", "stdin", "event", "role", "cwd", "env"]
	}`)

	t.Run("BAR_args_env_stripping_and_stream_stdin", func(t *testing.T) {
		p := newHelperAgyProvider(t, "echo_bar", AgyConfig{
			Model: "gemini-4-neon-medium",
			baseEnv: func() []string {
				return []string{
					"Path=" + os.Getenv("PATH"),
					"SystemRoot=" + os.Getenv("SystemRoot"),
					"TEMP=" + os.TempDir(),
					"HOME=" + wsDir,
					"USERPROFILE=" + wsDir,
					"LOCALAPPDATA=" + wsDir,
					"GEMINI_API_KEY=secret-gemini-key",
					"GOOGLE_API_KEY=secret-google-key",
					"ANTHROPIC_API_KEY=secret-anthropic-key",
					"OPENAI_API_KEY=secret-openai-key",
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
		if resp.Provider != "agy" {
			t.Fatalf("Provider = %q, want agy", resp.Provider)
		}
		if resp.Model != "gemini-4-neon-medium" {
			t.Fatalf("Model = %q, want gemini-4-neon-medium", resp.Model)
		}

		var got struct {
			Args  []string `json:"args"`
			Stdin string   `json:"stdin"`
			Event string   `json:"event"`
			Role  string   `json:"role"`
			CWD   string   `json:"cwd"`
			Env   []string `json:"env"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
			t.Fatalf("unmarshal response content: %v (raw=%s)", err, resp.Content)
		}

		assertFlagValue(t, got.Args, "--input-format", "stream-json")
		assertFlagValue(t, got.Args, "--output-format", "stream-json")
		assertFlagValue(t, got.Args, "--model", "gemini-4-neon-medium")
		if !slices.Contains(got.Args, "--disable-slash-commands") {
			t.Errorf("expected --disable-slash-commands in args, got %v", got.Args)
		}
		if slices.Contains(got.Args, "--mode") {
			t.Errorf("must not pass --mode alongside --disable-slash-commands, got %v", got.Args)
		}
		if !slices.Contains(got.Args, "--json-schema") {
			t.Errorf("expected --json-schema in args, got %v", got.Args)
		}
		if got.Event != "user" || got.Role != "user" {
			t.Errorf("stream input event/role = %q/%q, want user/user", got.Event, got.Role)
		}
		if !strings.Contains(got.Stdin, "You are a strict reviewer.") {
			t.Errorf("stdin missing system prompt: %q", got.Stdin)
		}
		if !strings.Contains(got.Stdin, "Audit this document.") {
			t.Errorf("stdin missing user prompt: %q", got.Stdin)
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
		for _, stripped := range []string{
			"GEMINI_API_KEY",
			"GOOGLE_API_KEY",
			"ANTHROPIC_API_KEY",
			"OPENAI_API_KEY",
			"AWS_SECRET_ACCESS_KEY",
		} {
			if _, found := envMap[stripped]; found {
				t.Errorf("forbidden env var %s leaked to agy child process", stripped)
			}
		}
	})

	t.Run("CAR_args_without_model", func(t *testing.T) {
		p := newHelperAgyProvider(t, "echo_car", AgyConfig{})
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
		if slices.Contains(got.Args, "--model") {
			t.Errorf("expected no --model flag when model is empty, got %v", got.Args)
		}
	})

	t.Run("large_schema_uses_temp_file_and_cleans_up", func(t *testing.T) {
		padding := strings.Repeat("a", maxAgySchemaFlagBytes+1024)
		bigSchema := []byte(fmt.Sprintf(`{"type":"object","description":%q,"properties":{"status":{"type":"string"},"schema_path":{"type":"string"},"schema_bytes":{"type":"integer"}},"required":["status","schema_path","schema_bytes"]}`, padding))

		p := newHelperAgyProvider(t, "schema_file_check", AgyConfig{})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   bigSchema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke with large schema failed: %v", err)
		}
		var got struct {
			Status      string `json:"status"`
			SchemaPath  string `json:"schema_path"`
			SchemaBytes int    `json:"schema_bytes"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Status != "ok" || got.SchemaBytes <= maxAgySchemaFlagBytes {
			t.Fatalf("unexpected schema file check result: %+v", got)
		}
		if _, err := os.Stat(got.SchemaPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected temp schema file %q to be removed after Invoke, stat err=%v", got.SchemaPath, err)
		}
	})
}

func TestAgyProvider_GuardsAndValidation(t *testing.T) {
	wsDir := t.TempDir()

	t.Run("empty_workspace_dir", func(t *testing.T) {
		p := newHelperAgyProvider(t, "fenced_json_fallback", AgyConfig{})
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
		p := newHelperAgyProvider(t, "fenced_json_fallback", AgyConfig{})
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
		p := newHelperAgyProvider(t, "fenced_json_fallback", AgyConfig{})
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
		p, err := NewAgyProvider(AgyConfig{Binary: "nonexistent-agy-binary-xyz-99999"})
		if err != nil {
			t.Fatalf("NewAgyProvider: %v", err)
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

func TestAgyProvider_EnvelopeExtractionAndErrors(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)

	t.Run("fenced_json_fallback_when_structured_output_null", func(t *testing.T) {
		p := newHelperAgyProvider(t, "fenced_json_fallback", AgyConfig{})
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

	t.Run("direct_json_envelope_structured_output", func(t *testing.T) {
		p := newHelperAgyProvider(t, "direct_json_envelope", AgyConfig{})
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

	t.Run("schema_mismatch_preserves_response", func(t *testing.T) {
		p := newHelperAgyProvider(t, "bad_schema_response", AgyConfig{})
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

	t.Run("rate_limit_envelope", func(t *testing.T) {
		p := newHelperAgyProvider(t, "rate_limit_envelope", AgyConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("expected rate limit to be retryable")
		}
	})

	t.Run("auth_error_envelope", func(t *testing.T) {
		p := newHelperAgyProvider(t, "auth_error_envelope", AgyConfig{})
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
		p := newHelperAgyProvider(t, "unavailable_503", AgyConfig{})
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
		p := newHelperAgyProvider(t, "unavailable_network_stderr", AgyConfig{})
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
