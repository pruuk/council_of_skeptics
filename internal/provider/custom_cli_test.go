package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const customCLIHelperMarker = "skeptics-custom-cli-helper:"

// TestCustomCLIHelperProcess acts as a fake custom CLI binary when invoked via
// os.Executable() with `-test.run=^TestCustomCLIHelperProcess$ -- skeptics-custom-cli-helper:<mode>`.
func TestCustomCLIHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--")
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	if !strings.HasPrefix(os.Args[idx+1], customCLIHelperMarker) {
		return
	}
	mode := strings.TrimPrefix(os.Args[idx+1], customCLIHelperMarker)
	cliArgs := os.Args[idx+2:]

	stdinBytes, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()

	switch mode {
	case "raw_echo":
		payload := map[string]any{
			"args":  cliArgs,
			"stdin": string(stdinBytes),
			"cwd":   cwd,
			"env":   os.Environ(),
		}
		out, _ := json.Marshal(payload)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "envelope_string":
		env := map[string]any{
			"output": "Summary:\n```json\n{\"status\":\"ok\"}\n```",
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "envelope_object":
		env := map[string]any{
			"output": map[string]any{"status": "ok"},
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "envelope_array":
		env := map[string]any{
			"items": []string{"a", "b"},
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "bad_schema_raw":
		_, _ = os.Stdout.WriteString("Prefix\n```json\n{\"status\":999}\n```\nSuffix")
		os.Exit(0)

	case "rate_limit_429":
		_, _ = os.Stderr.WriteString("Error: HTTP 429 rate limit exceeded")
		os.Exit(1)

	case "auth_401":
		_, _ = os.Stderr.WriteString("Error: HTTP 401 unauthorized")
		os.Exit(1)

	case "auth_403":
		_, _ = os.Stderr.WriteString("Error: HTTP 403 forbidden")
		os.Exit(1)

	case "unavailable_503":
		_, _ = os.Stderr.WriteString("Error: HTTP 503 service unavailable")
		os.Exit(1)

	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown custom cli helper mode %q\n", mode)
		os.Exit(2)
	}
}

func newHelperCustomCLIProvider(t *testing.T, mode string, cfg CustomCLIConfig) *CustomCLIProvider {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if cfg.Binary == "" {
		cfg.Binary = "my-custom-cli"
	}
	cfg.resolveCmd = func(_, _ string) (ResolvedCommand, error) {
		return ResolvedCommand{
			Path:       exe,
			PrefixArgs: []string{"-test.run=^TestCustomCLIHelperProcess$", "--", customCLIHelperMarker + mode},
		}, nil
	}
	p, err := NewCustomCLIProvider(cfg)
	if err != nil {
		t.Fatalf("NewCustomCLIProvider: %v", err)
	}
	return p
}

func TestCustomCLIProvider_ConfigValidation(t *testing.T) {
	t.Run("name_and_capabilities", func(t *testing.T) {
		p1, err := NewCustomCLIProvider(CustomCLIConfig{
			Binary:                "codex",
			SupportsReadOnlyTools: false,
		})
		if err != nil {
			t.Fatalf("NewCustomCLIProvider: %v", err)
		}
		if p1.Name() != "cli" {
			t.Fatalf("Name() = %q, want cli", p1.Name())
		}
		if p1.Capabilities().SupportsReadOnlyTools {
			t.Fatal("expected SupportsReadOnlyTools == false")
		}

		p2, err := NewCustomCLIProvider(CustomCLIConfig{
			Binary:                `C:\Program Files (x86)\Vendor Tool\my-cli.exe`,
			SupportsReadOnlyTools: true,
		})
		if err != nil {
			t.Fatalf("Windows path with spaces & parens should be accepted: %v", err)
		}
		if !p2.Capabilities().SupportsReadOnlyTools {
			t.Fatal("expected SupportsReadOnlyTools == true")
		}
	})

	invalidCases := []struct {
		name string
		cfg  CustomCLIConfig
	}{
		{"empty_binary", CustomCLIConfig{Binary: ""}},
		{"whitespace_binary", CustomCLIConfig{Binary: "   "}},
		{"nul_in_binary", CustomCLIConfig{Binary: "codex\x00evil"}},
		{"cr_in_binary", CustomCLIConfig{Binary: "codex\revil"}},
		{"lf_in_binary", CustomCLIConfig{Binary: "codex\nevil"}},
		{"bad_model_flag_no_dash", CustomCLIConfig{Binary: "codex", ModelFlag: "model"}},
		{"bad_model_flag_triple_dash", CustomCLIConfig{Binary: "codex", ModelFlag: "---model"}},
		{"bad_model_flag_space", CustomCLIConfig{Binary: "codex", ModelFlag: "--model foo"}},
		{"model_without_model_flag", CustomCLIConfig{Binary: "codex", Model: "gpt-5"}},
		{"leading_dash_model", CustomCLIConfig{Binary: "codex", ModelFlag: "--model", Model: "-evil"}},
		{"invalid_output_format", CustomCLIConfig{Binary: "codex", OutputFormat: "xml"}},
		{"envelope_field_on_raw_json", CustomCLIConfig{Binary: "codex", OutputFormat: "raw_json", EnvelopeField: "output"}},
		{"envelope_field_on_default_raw_json", CustomCLIConfig{Binary: "codex", EnvelopeField: "output"}},
		{"missing_envelope_field_on_json_envelope", CustomCLIConfig{Binary: "codex", OutputFormat: "json_envelope"}},
		{"bad_env_allowlist_equals", CustomCLIConfig{Binary: "codex", EnvAllowlist: []string{"OPENAI_API_KEY=1"}}},
		{"bad_env_allowlist_star", CustomCLIConfig{Binary: "codex", EnvAllowlist: []string{"OPENAI_*"}}},
		{"bad_env_allowlist_digit_start", CustomCLIConfig{Binary: "codex", EnvAllowlist: []string{"1FOO"}}},
		{"bad_env_allowlist_empty", CustomCLIConfig{Binary: "codex", EnvAllowlist: []string{""}}},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewCustomCLIProvider(tc.cfg)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation for %s, got: %v", tc.name, err)
			}
		})
	}
}

func TestCustomCLIProvider_RawJSONEnvAndModelFlag(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"args":{"type":"array"},"stdin":{"type":"string"},"cwd":{"type":"string"},"env":{"type":"array"}},"required":["args","stdin","cwd","env"]}`)

	p := newHelperCustomCLIProvider(t, "raw_echo", CustomCLIConfig{
		Args:         []string{"exec", "--json"},
		ModelFlag:    "--model",
		Model:        "gpt-5-codex",
		EnvAllowlist: []string{"OPENAI_API_KEY"},
		baseEnv: func() []string {
			return []string{
				"Path=" + os.Getenv("PATH"),
				"OPENAI_API_KEY=sk-allowed-key",
				"UNALLOWLISTED_SECRET=should-be-stripped",
			}
		},
	})

	resp, err := p.Invoke(context.Background(), InvokeRequest{
		SystemPrompt: "System prompt.",
		UserPrompt:   "User prompt.",
		JSONSchema:   schema,
		ToolPolicy:   ToolPolicyNone,
		WorkspaceDir: wsDir,
	})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}
	if resp.Provider != "cli" || resp.Model != "gpt-5-codex" {
		t.Fatalf("resp metadata = (%q, %q), want (cli, gpt-5-codex)", resp.Provider, resp.Model)
	}

	var got struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
		Env   []string `json:"env"`
	}
	if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !slices.Equal(got.Args, []string{"exec", "--json", "--model", "gpt-5-codex"}) {
		t.Fatalf("args = %v, want [exec --json --model gpt-5-codex]", got.Args)
	}
	if !strings.Contains(got.Stdin, "System prompt.") || !strings.Contains(got.Stdin, "User prompt.") {
		t.Fatalf("stdin missing prompts: %q", got.Stdin)
	}

	envMap := map[string]string{}
	for _, kv := range got.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[strings.ToUpper(k)] = v
		}
	}
	if envMap["OPENAI_API_KEY"] != "sk-allowed-key" {
		t.Errorf("expected allowlisted OPENAI_API_KEY to pass through, got %q", envMap["OPENAI_API_KEY"])
	}
	if _, found := envMap["UNALLOWLISTED_SECRET"]; found {
		t.Errorf("unallowlisted env var leaked to custom cli subprocess")
	}
}

func TestCustomCLIProvider_JSONEnvelopeModes(t *testing.T) {
	wsDir := t.TempDir()
	objSchema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)
	arrSchema := []byte(`{"type":"array","items":{"type":"string"}}`)

	t.Run("envelope_string_fenced_json", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "envelope_string", CustomCLIConfig{
			OutputFormat:  "json_envelope",
			EnvelopeField: "output",
		})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   objSchema,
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

	t.Run("envelope_direct_object", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "envelope_object", CustomCLIConfig{
			OutputFormat:  "json_envelope",
			EnvelopeField: "output",
		})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   objSchema,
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

	t.Run("envelope_direct_array", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "envelope_array", CustomCLIConfig{
			OutputFormat:  "json_envelope",
			EnvelopeField: "items",
		})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			JSONSchema:   arrSchema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}
		if resp.Content != `["a","b"]` {
			t.Fatalf("Content = %q, want %q", resp.Content, `["a","b"]`)
		}
	})
}

func TestCustomCLIProvider_RuntimeGuardsAndErrors(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)

	t.Run("rejects_read_only_when_unsupported", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "raw_echo", CustomCLIConfig{
			SupportsReadOnlyTools: false,
		})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyReadOnly,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation when ToolPolicyReadOnly unsupported, got: %v", err)
		}
	})

	t.Run("rejects_empty_workspace_dir", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "raw_echo", CustomCLIConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: "",
		})
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation for empty WorkspaceDir, got: %v", err)
		}
	})

	t.Run("rejects_req_model_when_model_flag_empty", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "raw_echo", CustomCLIConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			Model:        "gpt-5",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation when req.Model set without ModelFlag, got: %v", err)
		}
	})

	t.Run("rejects_req_leading_dash_model", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "raw_echo", CustomCLIConfig{ModelFlag: "-m"})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			Model:        "--evil",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for leading-dash req.Model, got: %v", err)
		}
	})

	t.Run("missing_binary_non_retryable", func(t *testing.T) {
		p, err := NewCustomCLIProvider(CustomCLIConfig{Binary: "nonexistent-custom-cli-xyz-99999"})
		if err != nil {
			t.Fatalf("NewCustomCLIProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected missing binary to be non-retryable")
		}
	})

	t.Run("schema_mismatch_preserves_full_raw_output", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "bad_schema_raw", CustomCLIConfig{})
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
		if !errors.As(err, &sve) || !strings.Contains(sve.RawOutput, "Prefix") || !strings.Contains(sve.RawOutput, "Suffix") {
			t.Fatalf("expected full raw output preserved in SchemaValidationError, got %#v", sve)
		}
	})

	t.Run("rate_limit_429", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "rate_limit_429", CustomCLIConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrRateLimited) || !IsRetryable(err) {
			t.Fatalf("expected retryable ErrRateLimited, got: %v", err)
		}
	})

	t.Run("auth_401_and_403", func(t *testing.T) {
		for _, mode := range []string{"auth_401", "auth_403"} {
			p := newHelperCustomCLIProvider(t, mode, CustomCLIConfig{})
			_, err := p.Invoke(context.Background(), InvokeRequest{
				UserPrompt:   "hi",
				ToolPolicy:   ToolPolicyNone,
				WorkspaceDir: wsDir,
			})
			if !errors.Is(err, ErrAuth) || IsRetryable(err) {
				t.Fatalf("%s: expected non-retryable ErrAuth, got: %v", mode, err)
			}
		}
	})

	t.Run("unavailable_503", func(t *testing.T) {
		p := newHelperCustomCLIProvider(t, "unavailable_503", CustomCLIConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrUnavailable) || !IsRetryable(err) {
			t.Fatalf("expected retryable ErrUnavailable, got: %v", err)
		}
	})
}
