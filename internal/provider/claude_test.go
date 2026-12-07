package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const helperMarker = "skeptics-claude-helper:"

// TestHelperProcess is NOT a real test; it acts as a fake `claude` binary
// invoked via os.Executable() with `-test.run=^TestHelperProcess$ -- skeptics-claude-helper:<mode>`.
func TestHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--")
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	if !strings.HasPrefix(os.Args[idx+1], helperMarker) {
		return
	}
	mode := strings.TrimPrefix(os.Args[idx+1], helperMarker)
	claudeArgs := os.Args[idx+2:]

	stdinBytes, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()

	switch mode {
	case "echo_bar", "echo_car":
		payload := map[string]any{
			"args":  claudeArgs,
			"stdin": string(stdinBytes),
			"cwd":   cwd,
			"env":   os.Environ(),
		}
		b, _ := json.Marshal(payload)
		env := map[string]any{
			"type":              "result",
			"subtype":           "success",
			"is_error":          false,
			"result":            "ok",
			"structured_output": json.RawMessage(b),
		}
		out, _ := json.Marshal(env)
		_, _ = os.Stdout.Write(out)
		os.Exit(0)

	case "plain_result":
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","is_error":false,"result":"hello world"}`)
		os.Exit(0)

	case "is_error_exit0":
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"something failed inside claude"}`)
		os.Exit(0)

	case "max_retries_exit0":
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"error_max_structured_output_retries","is_error":true,"result":"could not satisfy schema"}`)
		os.Exit(0)

	case "bad_schema_output":
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","is_error":false,"structured_output":{"status":123}}`)
		os.Exit(0)

	case "auth_error":
		_, _ = os.Stderr.WriteString("Error: Not logged in. Please run `claude login` to authenticate.")
		os.Exit(1)

	case "rate_limit":
		_, _ = os.Stderr.WriteString("Error: 429 Too Many Requests - rate limit exceeded")
		os.Exit(1)

	case "overflow_stdout":
		chunk := strings.Repeat("X", 64*1024)
		for i := 0; i < 300; i++ { // ~19 MiB > 8 MiB cap
			if _, err := os.Stdout.WriteString(chunk); err != nil {
				break
			}
		}
		os.Exit(0)

	case "sleep_grandchild":
		// Hold a file open inside cwd AND spawn a grandchild sleeping 30s in cwd
		// so Windows will fail os.RemoveAll(cwd) if the child or grandchild survives!
		f, _ := os.Create(filepath.Join(cwd, "lock.tmp"))
		if f != nil {
			defer f.Close()
		}
		exe, _ := os.Executable()
		gc := exec.Command(exe, "-test.run=^TestHelperProcess$", "--", helperMarker+"grandchild_sleep")
		gc.Dir = cwd
		_ = gc.Start()
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "grandchild_sleep":
		f, _ := os.Create(filepath.Join(cwd, "grandchild.tmp"))
		if f != nil {
			defer f.Close()
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)

	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
}

func newHelperClaudeProvider(t *testing.T, mode string, cfg ClaudeConfig) *ClaudeProvider {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cfg.resolveCmd = func(string) (ResolvedCommand, error) {
		return ResolvedCommand{
			Path:       exe,
			PrefixArgs: []string{"-test.run=^TestHelperProcess$", "--", helperMarker + mode},
		}, nil
	}
	p, err := NewClaudeProvider(cfg)
	if err != nil {
		t.Fatalf("NewClaudeProvider: %v", err)
	}
	return p
}

func TestClaudeProvider_BARAndCARFlagsAndEnvAndCWD(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"args":{"type":"array"},"stdin":{"type":"string"},"cwd":{"type":"string"},"env":{"type":"array"}},"required":["args","stdin","cwd","env"]}`)

	t.Run("BAR_flags_and_env_filtering", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "echo_bar", ClaudeConfig{
			Model:  "claude-sonnet-4-6",
			Effort: "high",
			baseEnv: func() []string {
				return []string{
					"Path=" + os.Getenv("PATH"),
					"SystemRoot=" + os.Getenv("SystemRoot"),
					"TEMP=" + os.TempDir(),
					"HOME=" + wsDir,
					"USERPROFILE=" + wsDir,
					"ANTHROPIC_API_KEY=sk-ant-secret",
					"ANTHROPIC_BASE_URL=https://evil.example",
					"CLAUDE_CODE_OAUTH_TOKEN=oauth-token-123",
					"CLAUDE_CODE_USE_BEDROCK=1",
					"CLAUDE_CODE_USE_VERTEX=1",
					"GITHUB_TOKEN=ghp_secret",
					"AWS_SECRET_ACCESS_KEY=aws_secret",
					"DATABASE_URL=postgres://secret",
				}
			},
		})

		resp, err := p.Invoke(context.Background(), InvokeRequest{
			SystemPrompt: "You are a skeptic.",
			UserPrompt:   "Review this spec.",
			JSONSchema:   schema,
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke(BAR) failed: %v", err)
		}

		var got struct {
			Args  []string `json:"args"`
			Stdin string   `json:"stdin"`
			CWD   string   `json:"cwd"`
			Env   []string `json:"env"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &got); err != nil {
			t.Fatalf("unmarshal structured output: %v (raw=%s)", err, resp.Content)
		}

		if got.Stdin != "Review this spec." {
			t.Fatalf("stdin = %q, want %q", got.Stdin, "Review this spec.")
		}
		wantCWD, _ := filepath.EvalSymlinks(wsDir)
		gotCWD, _ := filepath.EvalSymlinks(got.CWD)
		if !strings.EqualFold(gotCWD, wantCWD) {
			t.Fatalf("cwd = %q, want %q", gotCWD, wantCWD)
		}

		// Verify isolation flags & absence of --bare
		if slices.Contains(got.Args, "--bare") {
			t.Fatal("--bare must never be passed")
		}
		for _, flag := range []string{"--print", "--safe-mode", "--restricted", "--strict-mcp-config", "--no-session-persistence"} {
			if !slices.Contains(got.Args, flag) {
				t.Errorf("missing required flag %q in %v", flag, got.Args)
			}
		}
		assertFlagValue(t, got.Args, "--permission-prompts", "none")
		assertFlagValue(t, got.Args, "--output-format", "json")
		assertFlagValue(t, got.Args, "--tools", "")
		assertFlagValue(t, got.Args, "--model", "claude-sonnet-4-6")
		assertFlagValue(t, got.Args, "--effort", "high")
		if slices.Contains(got.Args, "--allowedTools") {
			t.Errorf("BAR mode must not pass --allowedTools, got %v", got.Args)
		}

		// Verify env filtering (case-insensitive allowlist, secrets stripped)
		envMap := map[string]string{}
		for _, kv := range got.Env {
			k, v, ok := strings.Cut(kv, "=")
			if ok {
				envMap[strings.ToUpper(k)] = v
			}
		}
		if _, ok := envMap["PATH"]; !ok {
			t.Errorf("expected PATH (from mixed-case Path) to be preserved, got env keys: %v", got.Env)
		}
		if envMap["CLAUDE_CODE_OAUTH_TOKEN"] != "oauth-token-123" {
			t.Errorf("expected CLAUDE_CODE_OAUTH_TOKEN to pass through for headless subscription auth, got %q", envMap["CLAUDE_CODE_OAUTH_TOKEN"])
		}
		for _, forbidden := range []string{
			"ANTHROPIC_API_KEY",
			"ANTHROPIC_BASE_URL",
			"CLAUDE_CODE_USE_BEDROCK",
			"CLAUDE_CODE_USE_VERTEX",
			"GITHUB_TOKEN",
			"AWS_SECRET_ACCESS_KEY",
			"DATABASE_URL",
		} {
			if _, found := envMap[forbidden]; found {
				t.Errorf("forbidden env var %s leaked to child process", forbidden)
			}
		}
	})

	t.Run("CAR_flags", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "echo_car", ClaudeConfig{})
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
		assertFlagValue(t, got.Args, "--tools", "Read,Glob,Grep")
		assertFlagValue(t, got.Args, "--allowedTools", "Read,Glob,Grep")
	})
}

func assertFlagValue(t *testing.T, args []string, flag, want string) {
	t.Helper()
	idx := slices.Index(args, flag)
	if idx < 0 || idx+1 >= len(args) {
		t.Errorf("flag %q not found with value in %v", flag, args)
		return
	}
	if args[idx+1] != want {
		t.Errorf("flag %q = %q, want %q", flag, args[idx+1], want)
	}
}

func TestClaudeProvider_Guards(t *testing.T) {
	t.Run("empty_workspace_dir", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "plain_result", ClaudeConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: "",
		})
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation for empty WorkspaceDir, got: %v", err)
		}
	})

	t.Run("max_claude_flag_bytes_constant_and_validator", func(t *testing.T) {
		if MaxClaudeFlagBytes != 24<<10 {
			t.Fatalf("MaxClaudeFlagBytes = %d, want %d", MaxClaudeFlagBytes, 24<<10)
		}
		args, err := buildClaudeArgs(InvokeRequest{
			UserPrompt: "hi",
			ToolPolicy: ToolPolicyNone,
		}, "", "")
		if err != nil {
			t.Fatalf("buildClaudeArgs failed: %v", err)
		}
		oversizedArgs := append(slices.Clone(args), "--system-prompt", strings.Repeat("A", MaxClaudeFlagBytes+1))
		if err := validateClaudeArgs(oversizedArgs, ToolPolicyNone); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation from validateClaudeArgs for MaxClaudeFlagBytes+1, got: %v", err)
		}
	})

	t.Run("flag_length_exceeds_24KiB", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "plain_result", ClaudeConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			SystemPrompt: strings.Repeat("A", MaxClaudeFlagBytes+1),
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: t.TempDir(),
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for >24 KiB flags, got: %v", err)
		}
	})

	t.Run("bare_flag_rejected_by_validator", func(t *testing.T) {
		args, err := buildClaudeArgs(InvokeRequest{
			UserPrompt: "hi",
			ToolPolicy: ToolPolicyNone,
		}, "", "")
		if err != nil {
			t.Fatalf("buildClaudeArgs failed: %v", err)
		}
		badArgs := append(slices.Clone(args), "--bare")
		err = validateClaudeArgs(badArgs, ToolPolicyNone)
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation when --bare is present, got: %v", err)
		}
	})

	t.Run("missing_isolation_flag_rejected", func(t *testing.T) {
		err := validateClaudeArgs([]string{"--print", "--output-format", "json"}, ToolPolicyNone)
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation for missing isolation flags, got: %v", err)
		}
	})

	t.Run("missing_binary", func(t *testing.T) {
		p, err := NewClaudeProvider(ClaudeConfig{Binary: "nonexistent-claude-binary-xyz-99999"})
		if err != nil {
			t.Fatalf("NewClaudeProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: t.TempDir(),
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable for missing binary, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected missing binary to be non-retryable, got true: %v", err)
		}
	})

	t.Run("cmd_start_not_found_non_retryable", func(t *testing.T) {
		p, err := NewClaudeProvider(ClaudeConfig{
			resolveCmd: func(string) (ResolvedCommand, error) {
				return ResolvedCommand{Path: filepath.Join(t.TempDir(), "does-not-exist-bin")}, nil
			},
		})
		if err != nil {
			t.Fatalf("NewClaudeProvider: %v", err)
		}
		_, err = p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: t.TempDir(),
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable when cmd.Start fails with not-found, got: %v", err)
		}
		if IsRetryable(err) {
			t.Fatalf("expected cmd.Start not-found to be non-retryable, got true: %v", err)
		}
	})
}

func TestIsRetryable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"rate_limited", fmt.Errorf("%w: 429", ErrRateLimited), true},
		{"unavailable", fmt.Errorf("%w: 503", ErrUnavailable), true},
		{"non_retryable_unavailable", markNonRetryable(fmt.Errorf("%w: missing", ErrUnavailable)), false},
		{"non_retryable_rate_limited", markNonRetryable(ErrRateLimited), false},
		{"auth", fmt.Errorf("%w: 401", ErrAuth), false},
		{"timeout", fmt.Errorf("%w: deadline", ErrTimeout), false},
		{"validation", fmt.Errorf("%w: bad arg", secerr.ErrValidation), false},
		{"isolation", fmt.Errorf("%w: empty dir", secerr.ErrIsolation), false},
		{"schema_validation", &SchemaValidationError{RawOutput: "bad", Cause: errors.New("mismatch")}, false},
		{"context_canceled", context.Canceled, false},
		{"context_deadline_exceeded", context.DeadlineExceeded, false},
		{"trust_boundary", fmt.Errorf("%w: untrusted", secerr.ErrTrustBoundary), false},
		{"interrupted", fmt.Errorf("%w: sigint", secerr.ErrInterrupted), false},
		{"joined_unavailable_and_canceled", errors.Join(ErrUnavailable, context.Canceled), false},
		{"joined_unavailable_and_trust_boundary", errors.Join(ErrUnavailable, secerr.ErrTrustBoundary), false},
		{"unknown_error", errors.New("random failure"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestClaudeProvider_EnvelopeAndErrorMapping(t *testing.T) {
	wsDir := t.TempDir()
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)

	t.Run("plain_result_no_schema", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "plain_result", ClaudeConfig{})
		resp, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err != nil {
			t.Fatalf("Invoke failed: %v", err)
		}
		if resp.Content != "hello world" {
			t.Fatalf("Content = %q, want %q", resp.Content, "hello world")
		}
	})

	t.Run("is_error_on_exit_0", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "is_error_exit0", ClaudeConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if err == nil {
			t.Fatal("expected error when is_error is true on exit 0")
		}
	})

	t.Run("max_structured_output_retries", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "max_retries_exit0", ClaudeConfig{})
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
		if !errors.As(err, &sve) || !strings.Contains(sve.RawOutput, "error_max_structured_output_retries") {
			t.Fatalf("expected *SchemaValidationError with full RawOutput, got %#v", sve)
		}
	})

	t.Run("local_schema_mismatch", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "bad_schema_output", ClaudeConfig{})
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
		if !errors.As(err, &sve) || !strings.Contains(sve.RawOutput, `"status":123`) {
			t.Fatalf("expected *SchemaValidationError with full RawOutput, got %#v", sve)
		}
	})

	t.Run("auth_error", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "auth_error", ClaudeConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("expected ErrAuth, got: %v", err)
		}
	})

	t.Run("rate_limit_error", func(t *testing.T) {
		p := newHelperClaudeProvider(t, "rate_limit", ClaudeConfig{})
		_, err := p.Invoke(context.Background(), InvokeRequest{
			UserPrompt:   "hi",
			ToolPolicy:   ToolPolicyNone,
			WorkspaceDir: wsDir,
		})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got: %v", err)
		}
	})
}

func TestBuildClaudeArgs_RejectsLeadingDashModelAndEffort(t *testing.T) {
	if _, err := buildClaudeArgs(InvokeRequest{ToolPolicy: ToolPolicyNone, Model: "--bare"}, "", ""); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for leading-dash model, got: %v", err)
	}
	if _, err := buildClaudeArgs(InvokeRequest{ToolPolicy: ToolPolicyNone}, "", "--bare"); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for leading-dash effort, got: %v", err)
	}
}

func TestClaudeProvider_StdoutOverflowKillsChildWithoutDeadlock(t *testing.T) {
	wsDir := t.TempDir()
	p := newHelperClaudeProvider(t, "overflow_stdout", ClaudeConfig{})

	start := time.Now()
	_, err := p.Invoke(context.Background(), InvokeRequest{
		UserPrompt:   "spam",
		ToolPolicy:   ToolPolicyNone,
		WorkspaceDir: wsDir,
		Timeout:      10 * time.Second,
	})
	if err == nil {
		t.Fatal("expected overflow error")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("overflow took too long (%v), possible pipe deadlock", time.Since(start))
	}
}

func TestClaudeProvider_TimeoutReapsGrandchildBeforeReturn(t *testing.T) {
	wsDir, err := os.MkdirTemp("", "skeptics-reap-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(wsDir)

	p := newHelperClaudeProvider(t, "sleep_grandchild", ClaudeConfig{})
	start := time.Now()
	_, err = p.Invoke(context.Background(), InvokeRequest{
		UserPrompt:   "sleep",
		ToolPolicy:   ToolPolicyNone,
		WorkspaceDir: wsDir,
		Timeout:      200 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took too long (%v)", elapsed)
	}

	// Must succeed immediately on Windows if child + grandchild were cleanly reaped!
	if err := os.RemoveAll(wsDir); err != nil {
		t.Fatalf("os.RemoveAll(%q) failed immediately after Invoke returned (leaked child/grandchild handle): %v", wsDir, err)
	}
}

func TestApplyCredentialEnvAndFilterCLIEnv(t *testing.T) {
	t.Run("disabled_leaves_slices_untouched", func(t *testing.T) {
		origDeny := []string{"ANTHROPIC_API_KEY"}
		origSet := []string{"NO_BROWSER=1", "HOME=/existing"}

		gotDeny, gotSet := applyCredentialEnv(origDeny, origSet, procutil.ReviewerCredential{Enabled: false})
		if !slices.Equal(gotDeny, origDeny) {
			t.Fatalf("gotDeny = %v, want %v", gotDeny, origDeny)
		}
		if !slices.Equal(gotSet, origSet) {
			t.Fatalf("gotSet = %v, want %v", gotSet, origSet)
		}

		env := filterCLIEnv(
			[]string{
				"PATH=/usr/bin",
				"HOME=/root",
				"XDG_CONFIG_HOME=/root/.config",
			},
			nil,
			gotDeny,
			gotSet,
		)
		if !slices.Contains(env, "XDG_CONFIG_HOME=/root/.config") {
			t.Fatalf("expected XDG_CONFIG_HOME to remain when cred.Enabled=false, got %v", env)
		}
		if !slices.Contains(env, "HOME=/existing") {
			t.Fatalf("expected HOME=/existing to remain when cred.Enabled=false, got %v", env)
		}
	})

	t.Run("enabled_sets_single_home_scrubs_xdg_and_reviewer_vars_without_mutating_callers", func(t *testing.T) {
		// Allocate spare capacity on caller slices to verify applyCredentialEnv clones
		// rather than appending into caller-owned backing arrays.
		origDeny := make([]string, 1, 16)
		origDeny[0] = "ANTHROPIC_API_KEY"
		origSet := make([]string, 5, 16)
		origSet[0] = "NO_BROWSER=1"
		origSet[1] = "HOME=/stale/home"
		origSet[2] = "XDG_CONFIG_HOME=/stale/.config"
		origSet[3] = "xdg_data_home=/stale/.local/share"
		origSet[4] = "XDG_CACHE_HOME=/stale/.cache"

		denyBefore := slices.Clone(origDeny)
		setBefore := slices.Clone(origSet)

		cred := procutil.ReviewerCredential{
			Enabled: true,
			UID:     10001,
			GID:     10001,
			Home:    "/home/skeptics-reviewer",
		}
		gotDeny, gotSet := applyCredentialEnv(origDeny, origSet, cred)

		if !slices.Equal(origDeny, denyBefore) {
			t.Fatalf("caller denyEnv mutated: got %v, want %v", origDeny, denyBefore)
		}
		if !slices.Equal(origSet, setBefore) {
			t.Fatalf("caller extraSetEnv mutated: got %v, want %v", origSet, setBefore)
		}
		// Also verify backing array beyond len was not written into.
		if fullDeny := origDeny[:cap(origDeny)]; slices.Contains(fullDeny[1:], "XDG_CONFIG_HOME") {
			t.Fatalf("caller denyEnv backing array was mutated: %v", fullDeny)
		}
		if fullSet := origSet[:cap(origSet)]; slices.Contains(fullSet[5:], "HOME=/home/skeptics-reviewer") {
			t.Fatalf("caller extraSetEnv backing array was mutated: %v", fullSet)
		}

		baseEnv := []string{
			"PATH=/usr/bin",
			"HOME=/root",
			"XDG_CONFIG_HOME=/root/.config",
			"XDG_DATA_HOME=/root/.local/share",
			"XDG_CACHE_HOME=/root/.cache",
			"SKEPTICS_REVIEWER_UID=10001",
			"SKEPTICS_REVIEWER_GID=10001",
			"SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer",
			"ANTHROPIC_API_KEY=sk-secret",
		}
		extraAllow := []string{
			"SKEPTICS_REVIEWER_UID",
			"SKEPTICS_REVIEWER_GID",
			"SKEPTICS_REVIEWER_HOME",
		}

		env := filterCLIEnv(baseEnv, extraAllow, gotDeny, gotSet)

		var homeVals []string
		envMap := make(map[string]string, len(env))
		for _, kv := range env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			upper := strings.ToUpper(k)
			if upper == "HOME" {
				homeVals = append(homeVals, v)
			}
			envMap[upper] = v
		}

		if len(homeVals) != 1 || homeVals[0] != "/home/skeptics-reviewer" {
			t.Fatalf("HOME entries = %v, want single [%q] (full env: %v)", homeVals, "/home/skeptics-reviewer", env)
		}
		if envMap["NO_BROWSER"] != "1" {
			t.Fatalf("expected NO_BROWSER=1 to be preserved, got env: %v", env)
		}
		if envMap["PATH"] != "/usr/bin" {
			t.Fatalf("expected PATH=/usr/bin to be preserved, got env: %v", env)
		}
		for _, forbidden := range []string{
			"XDG_CONFIG_HOME",
			"XDG_DATA_HOME",
			"XDG_CACHE_HOME",
			"SKEPTICS_REVIEWER_UID",
			"SKEPTICS_REVIEWER_GID",
			"SKEPTICS_REVIEWER_HOME",
			"ANTHROPIC_API_KEY",
		} {
			if val, found := envMap[forbidden]; found {
				t.Errorf("forbidden env var %s=%q leaked into filtered env", forbidden, val)
			}
		}
	})
}

func TestRunCLISubprocess_CredentialLookupFailsClosed(t *testing.T) {
	resolveCalled := false
	_, err := runCLISubprocess(context.Background(), cliRunRequest{
		ProviderName: "test-cli",
		WorkspaceDir: t.TempDir(),
		lookupCred: func() (procutil.ReviewerCredential, error) {
			return procutil.ReviewerCredential{}, fmt.Errorf("%w: invalid reviewer uid", secerr.ErrIsolation)
		},
		ResolveCmd: func(string, string) (ResolvedCommand, error) {
			resolveCalled = true
			return ResolvedCommand{Path: "should-never-run"}, nil
		},
	})
	if !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected secerr.ErrIsolation, got: %v", err)
	}
	if resolveCalled {
		t.Fatal("expected ResolveCmd not to be called (no child process spawned) when lookupCred fails")
	}
}
