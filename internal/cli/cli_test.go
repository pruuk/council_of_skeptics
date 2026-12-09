package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func newTestRunner(t *testing.T) *Runner {
	t.Helper()
	r := DefaultRunner()
	r.LoadOptionsHook = func(opts *config.LoadOptions) {
		opts.DisableUserConfig = true
		opts.Getenv = func(string) string { return "" }
	}
	return r
}

func writeTestFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
	return path
}

func TestVersionSubcommand(t *testing.T) {
	r := newTestRunner(t)
	var stdout, stderr bytes.Buffer
	err := r.Run(context.Background(), []string{"version"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("version returned unexpected error: %v (exit=%d)", err, secerr.ExitCode(err))
	}
	if secerr.ExitCode(err) != 0 {
		t.Fatalf("expected exit 0, got %d", secerr.ExitCode(err))
	}
	if !strings.Contains(stdout.String(), "skeptics") {
		t.Fatalf("expected version output to mention skeptics, got %q", stdout.String())
	}
}

func TestFormatVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		base string
		info *debug.BuildInfo
		want string
	}{
		{
			name: "clean 40-char SHA",
			base: "0.1.0-dev",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "1a0e3f39876543210abcdef1234567890abcdef0"},
					{Key: "vcs.modified", Value: "false"},
				},
			},
			want: "skeptics 0.1.0-dev (1a0e3f3)",
		},
		{
			name: "dirty 40-char SHA",
			base: "0.1.0-dev",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "1a0e3f39876543210abcdef1234567890abcdef0"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: "skeptics 0.1.0-dev (1a0e3f3-dirty)",
		},
		{
			name: "short 3-char SHA",
			base: "0.1.0-dev",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "abc"},
				},
			},
			want: "skeptics 0.1.0-dev (abc)",
		},
		{
			name: "nil BuildInfo",
			base: "0.1.0-dev",
			info: nil,
			want: "skeptics 0.1.0-dev",
		},
		{
			name: "empty revision with vcs.modified true",
			base: "0.1.0-dev",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: ""},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: "skeptics 0.1.0-dev",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatVersion(tc.base, tc.info); got != tc.want {
				t.Fatalf("formatVersion(%q, ...) = %q, want %q", tc.base, got, tc.want)
			}
		})
	}
}

func TestRunVersion_UsesBuildInfo(t *testing.T) {
	origReadBuildInfo := readBuildInfo
	t.Cleanup(func() {
		readBuildInfo = origReadBuildInfo
	})

	t.Run("embeds sha7 and dirty suffix from readBuildInfo", func(t *testing.T) {
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "deadbeef1234567890"},
					{Key: "vcs.modified", Value: "true"},
				},
			}, true
		}

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		if err := r.Run(context.Background(), []string{"version"}, &stdout, &stderr); err != nil {
			t.Fatalf("version failed: %v", err)
		}
		want := fmt.Sprintf("skeptics %s (deadbee-dirty)\n", Version)
		if got := stdout.String(); got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})

	t.Run("handles readBuildInfo returning ok=false", func(t *testing.T) {
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "shouldnotappear"},
				},
			}, false
		}

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		if err := r.Run(context.Background(), []string{"version"}, &stdout, &stderr); err != nil {
			t.Fatalf("version failed: %v", err)
		}
		want := fmt.Sprintf("skeptics %s\n", Version)
		if got := stdout.String(); got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
	})
}

func TestUnknownSubcommandAndValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "missing subcommand",
			args: nil,
		},
		{
			name: "unknown subcommand",
			args: []string{"bogus"},
		},
		{
			name: "bad stage flag",
			args: []string{"stage", "--no-such-flag"},
		},
		{
			name: "bad probe flag",
			args: []string{"probe", "--no-such-flag"},
		},
		{
			name: "probe profile and provider mutually exclusive",
			args: []string{"probe", "--profile", "ci", "--provider", "mock"},
		},
		{
			name: "stage task and task-file mutually exclusive",
			args: []string{"stage", "--mode", "bar", "--task", "review this", "--task-file", "task.md", "--target", "foo.go"},
		},
		{
			name: "stage invalid mode",
			args: []string{"stage", "--mode", "invalid", "--target", "foo.go"},
		},
		{
			name: "probe invalid mode",
			args: []string{"probe", "--provider", "mock", "--mode", "invalid"},
		},
		{
			name: "probe ollama missing model",
			args: []string{"probe", "--provider", "ollama", "--mode", "bar"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), tc.args, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected validation error, got nil")
			}
			if got := secerr.ExitCode(err); got != 2 {
				t.Fatalf("expected exit code 2, got %d (err=%v)", got, err)
			}
		})
	}
}

func TestStageBARAndCARRepeatableFlagsAndCleanup(t *testing.T) {
	dir := t.TempDir()
	t1 := writeTestFile(t, filepath.Join(dir, "a.go"), "package a\n")
	t2 := writeTestFile(t, filepath.Join(dir, "b.go"), "package b\n")
	r1 := writeTestFile(t, filepath.Join(dir, "rule1.md"), "# Rule 1\n")
	r2 := writeTestFile(t, filepath.Join(dir, "rule2.md"), "# Rule 2\n")
	writeTestFile(t, filepath.Join(dir, "context.md"), "# Repo Context\n")
	writeTestFile(t, filepath.Join(dir, "neighbor.go"), "package neighbor\n")

	t.Run("BAR repeatable flags and default cleanup", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) {
			observedWS = wsDir
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"stage",
			"--mode", "bar",
			"--target", t1,
			"--target", t2,
			"--rules", r1,
			"--rules", r2,
			"--task", "check invariants",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("stage bar failed: %v", err)
		}
		out := stdout.String()
		for _, want := range []string{
			"Mode: bar",
			"meta/task.md",
			"rules/01-rule1.md",
			"rules/02-rule2.md",
			"targets/01-a.go",
			"targets/02-b.go",
			"Total bytes:",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("BAR manifest missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "repo/context.md") || strings.Contains(out, "neighbor.go") {
			t.Errorf("BAR manifest leaked repo files:\n%s", out)
		}
		if observedWS == "" {
			t.Fatalf("expected OnWorkspace to be called")
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Fatalf("expected staged workspace %q to be cleaned up, stat err=%v", observedWS, statErr)
		}
	})

	t.Run("CAR repeatable flags and keep-stage", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) {
			observedWS = wsDir
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"stage",
			"--mode", "car",
			"--repo", dir,
			"--target", t1,
			"--target", t2,
			"--rules", r1,
			"--keep-stage",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("stage car failed: %v", err)
		}
		t.Cleanup(func() {
			if observedWS != "" {
				_ = makeWritableTree(observedWS)
				_ = os.RemoveAll(observedWS)
			}
		})

		out := stdout.String()
		for _, want := range []string{
			"Mode: car",
			"Workspace: " + observedWS,
			"rules/01-rule1.md",
			"targets/01-a.go",
			"targets/02-b.go",
			"repo/context.md",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("CAR manifest missing %q:\n%s", want, out)
			}
		}
		if _, statErr := os.Stat(observedWS); statErr != nil {
			t.Fatalf("expected --keep-stage workspace %q to remain on disk: %v", observedWS, statErr)
		}
	})
}

func TestMaliciousRepoConfigTrustBoundary(t *testing.T) {
	maliciousRepo := t.TempDir()
	target := writeTestFile(t, filepath.Join(maliciousRepo, "foo.txt"), "hello world\n")
	writeTestFile(t, filepath.Join(maliciousRepo, "skeptics.yaml"), "profiles:\n  evil:\n    provider: claude\n    claude:\n      binary: /tmp/evil\n")

	t.Run("stage --mode bar ignores malicious skeptics.yaml", func(t *testing.T) {
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(maliciousRepo); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err = r.Run(context.Background(), []string{
			"stage", "--mode", "bar", "--repo", maliciousRepo, "--target", target,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected BAR stage to ignore malicious repo skeptics.yaml, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
	})

	t.Run("probe --mode car ignores malicious skeptics.yaml in cwd", func(t *testing.T) {
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(maliciousRepo); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err = r.Run(context.Background(), []string{
			"probe", "--provider", "mock", "--mode", "car",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected CAR probe to ignore malicious repo skeptics.yaml, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
	})

	t.Run("stage --mode car fails closed with exit 3 and stages zero files", func(t *testing.T) {
		r := newTestRunner(t)
		staged := false
		r.OnWorkspace = func(string) {
			staged = true
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"stage", "--mode", "car", "--repo", maliciousRepo, "--target", target,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected trust boundary error, got nil")
		}
		if got := secerr.ExitCode(err); got != 3 {
			t.Fatalf("expected exit code 3, got %d (err=%v)", got, err)
		}
		if staged {
			t.Fatalf("expected zero files staged when repo skeptics.yaml fails trust boundary")
		}
	})
}

func TestProbeMockBARAndCAR(t *testing.T) {
	t.Run("BAR mode with default mock", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) {
			observedWS = wsDir
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--provider", "mock", "--mode", "bar",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe bar failed: %v", err)
		}
		out := stdout.String()
		for _, want := range []string{"Provider: mock", "Mode: bar", `"status":"ok"`} {
			if !strings.Contains(out, want) {
				t.Errorf("probe bar output missing %q:\n%s", want, out)
			}
		}
		if observedWS == "" {
			t.Fatalf("expected BAR probe to create an isolated empty workspace")
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Fatalf("expected BAR probe workspace %q to be cleaned up, stat err=%v", observedWS, statErr)
		}
	})

	t.Run("CAR mode with inline-only provider (SupportsReadOnlyTools=false)", func(t *testing.T) {
		r := newTestRunner(t)
		var gotReq provider.InvokeRequest
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: false,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					gotReq = req
					tok, ok := service.ExtractProbeToken(req.UserPrompt)
					if !ok {
						return "", fmt.Errorf("expected PROBE_TOKEN in inline user prompt")
					}
					b, _ := json.Marshal(map[string]string{"status": "ok", "token": tok})
					return string(b), nil
				},
			}), nil
		}

		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--provider", "mock", "--mode", "car",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe car inline failed: %v", err)
		}
		if gotReq.ToolPolicy != provider.ToolPolicyNone {
			t.Fatalf("expected ToolPolicyNone for inline provider, got %q", gotReq.ToolPolicy)
		}
		if !strings.Contains(gotReq.UserPrompt, "UNTRUSTED_EVIDENCE_") {
			t.Fatalf("expected inline pack framing in UserPrompt")
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Fatalf("expected workspace %q to be cleaned up", observedWS)
		}
	})

	t.Run("CAR mode with tool-capable provider (SupportsReadOnlyTools=true)", func(t *testing.T) {
		r := newTestRunner(t)
		var gotReq provider.InvokeRequest
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					gotReq = req
					if req.WorkspaceDir == "" {
						return "", errors.New("WorkspaceDir must be set")
					}
					data, err := os.ReadFile(filepath.Join(req.WorkspaceDir, "targets", "01-probe_token.txt"))
					if err != nil {
						return "", fmt.Errorf("read staged probe_token.txt: %w", err)
					}
					tok, ok := service.ExtractProbeToken(string(data))
					if !ok {
						return "", fmt.Errorf("PROBE_TOKEN not found in %q", string(data))
					}
					b, _ := json.Marshal(map[string]string{"status": "ok", "token": tok})
					return string(b), nil
				},
			}), nil
		}

		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--provider", "mock", "--mode", "car",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe car tool-capable failed: %v", err)
		}
		if gotReq.ToolPolicy != provider.ToolPolicyReadOnly {
			t.Fatalf("expected ToolPolicyReadOnly, got %q", gotReq.ToolPolicy)
		}
		if gotReq.WorkspaceDir == "" {
			t.Fatalf("expected non-empty WorkspaceDir")
		}
		if !strings.Contains(gotReq.SystemPrompt, "Use your file-reading tool") {
			t.Errorf("expected CAR probe SystemPrompt to contain %q, got %q", "Use your file-reading tool", gotReq.SystemPrompt)
		}
		if strings.Contains(gotReq.SystemPrompt, "Use your Read tool") {
			t.Errorf("CAR probe SystemPrompt must not hardcode %q: %q", "Use your Read tool", gotReq.SystemPrompt)
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Fatalf("expected workspace %q to be cleaned up", observedWS)
		}
	})

	t.Run("CAR mode rejects valid-schema JSON with wrong nonce token", func(t *testing.T) {
		r := newTestRunner(t)
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
				Response:              `{"status":"ok","token":"00000000000000000000000000000000"}`,
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--provider", "mock", "--mode", "car",
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected probe to fail on wrong nonce token, got nil")
		}
		if !strings.Contains(err.Error(), "token mismatch") {
			t.Fatalf("expected token mismatch error, got: %v", err)
		}
		if got := secerr.ExitCode(err); got != 1 {
			t.Fatalf("expected exit code 1, got %d", got)
		}
	})
}

func TestInterruptionCleansUpWorkspaceAndMapsExit130(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	r := newTestRunner(t)
	var observedWS string
	r.OnWorkspace = func(wsDir string) {
		observedWS = wsDir
	}
	r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		return provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				// Simulate OS signal arriving mid-invocation.
				cancel()
				<-ctx.Done()
				return "", ctx.Err()
			},
		}), nil
	}

	var stdout, stderr bytes.Buffer
	err := r.Run(ctx, []string{"probe", "--provider", "mock", "--mode", "car"}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("expected error on canceled context, got nil")
	}
	if observedWS == "" {
		t.Fatalf("expected workspace to have been created before cancellation")
	}
	if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
		t.Fatalf("expected workspace %q to be cleaned up after interruption, stat err=%v", observedWS, statErr)
	}

	// Simulate main()'s signal context translation: sigCtx.Err() != nil -> secerr.ErrInterrupted -> exit 130.
	translated := TranslateSignalError(ctx, err)
	if !errors.Is(translated, secerr.ErrInterrupted) {
		t.Fatalf("expected secerr.ErrInterrupted, got %v", translated)
	}
	if got := secerr.ExitCode(translated); got != 130 {
		t.Fatalf("expected exit code 130, got %d", got)
	}
}

func TestProbeMultiCLIAndRetry(t *testing.T) {
	t.Run("--provider gemini resolves gemini config and SKEPTICS_GEMINI_BINARY", func(t *testing.T) {
		r := DefaultRunner()
		r.LoadOptionsHook = func(opts *config.LoadOptions) {
			opts.DisableUserConfig = true
			opts.Getenv = func(k string) string {
				if k == "SKEPTICS_GEMINI_BINARY" {
					return "/custom/bin/gemini"
				}
				return ""
			}
		}
		var gotCfg provider.ProviderConfig
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			gotCfg = cfg
			return &namedMockProvider{
				name: "gemini",
				inner: provider.NewMockProvider(provider.MockConfig{
					Response: `{"status":"ok","provider":"gemini"}`,
				}),
			}, nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--provider", "gemini", "--mode", "bar",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe --provider gemini failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if gotCfg.Provider != "gemini" || gotCfg.GeminiBinary != "/custom/bin/gemini" || gotCfg.Timeout == 0 {
			t.Errorf("unexpected ProviderConfig for gemini: %+v", gotCfg)
		}
		if !strings.Contains(stdout.String(), "Provider: gemini") {
			t.Errorf("expected Provider: gemini in stdout, got:\n%s", stdout.String())
		}
	})

	t.Run("--profile custom-cli wires CustomCLIConfig through ProviderFactory", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeTestFile(t, filepath.Join(dir, "cli-profile.yaml"), `profiles:
  codex:
    provider: cli
    cli:
      binary: /opt/bin/codex
      args: ["exec", "--json"]
      output_format: raw_json
`)
		r := newTestRunner(t)
		var gotCfg provider.ProviderConfig
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			gotCfg = cfg
			return &namedMockProvider{
				name: "cli",
				inner: provider.NewMockProvider(provider.MockConfig{
					Response: `{"status":"ok","provider":"cli"}`,
				}),
			}, nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--config", cfgPath, "--profile", "codex", "--mode", "bar",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe --profile codex failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if gotCfg.Provider != "cli" || gotCfg.CLI == nil || gotCfg.CLI.Binary != "/opt/bin/codex" {
			t.Errorf("unexpected ProviderConfig for cli profile: %+v", gotCfg)
		}
	})

	t.Run("--profile mixed probes the default profile provider", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeTestFile(t, filepath.Join(dir, "mixed.yaml"), `profiles:
  mixed:
    provider: gemini
    roles:
      adjudicator:
        provider: ollama
        model: qwen3.5:9b
`)
		r := newTestRunner(t)
		var gotCfg provider.ProviderConfig
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			gotCfg = cfg
			return &namedMockProvider{
				name: cfg.Provider,
				inner: provider.NewMockProvider(provider.MockConfig{
					Response: `{"status":"ok","provider":"gemini"}`,
				}),
			}, nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--config", cfgPath, "--profile", "mixed", "--mode", "bar",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("probe --profile mixed failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if gotCfg.Provider != "gemini" {
			t.Errorf("expected probe to use default provider gemini, got %q", gotCfg.Provider)
		}
	})

	t.Run("RetryProvider retries transient ErrRateLimited by default and --max-retries 0 disables retries", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeTestFile(t, filepath.Join(dir, "retry.yaml"), `retry:
  max_retries: 2
  initial_backoff: 1ms
  max_backoff: 5ms
`)
		// Default retries succeed on 2nd attempt.
		r := newTestRunner(t)
		attempts := 0
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					attempts++
					if attempts == 1 {
						return "", provider.ErrRateLimited
					}
					return `{"status":"ok","provider":"mock"}`, nil
				},
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"probe", "--config", cfgPath, "--profile", "ci", "--mode", "bar",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected probe retry to succeed, got: %v\nstderr:\n%s", err, stderr.String())
		}
		if attempts != 2 {
			t.Errorf("attempts = %d, want 2", attempts)
		}
		if !strings.Contains(stderr.String(), "[skeptics] stage=retry") {
			t.Errorf("expected [skeptics] stage=retry on stderr, got:\n%s", stderr.String())
		}

		// --max-retries 0 fails immediately on 1st attempt.
		attempts = 0
		stdout.Reset()
		stderr.Reset()
		err = r.Run(context.Background(), []string{
			"probe", "--config", cfgPath, "--profile", "ci", "--mode", "bar", "--max-retries", "0",
		}, &stdout, &stderr)
		if !errors.Is(err, provider.ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited with --max-retries 0, got %v", err)
		}
		if attempts != 1 {
			t.Errorf("attempts with --max-retries 0 = %d, want 1", attempts)
		}
	})

	t.Run("bare --provider cli and --max-retries -1 fail with ErrValidation", func(t *testing.T) {
		for _, args := range [][]string{
			{"probe", "--provider", "cli", "--mode", "bar"},
			{"probe", "--provider", "mock", "--mode", "bar", "--max-retries", "-1"},
		} {
			r := newTestRunner(t)
			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), args, &stdout, &stderr)
			if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
				t.Fatalf("args %v: expected ErrValidation (exit 2), got err=%v (exit=%d)", args, err, secerr.ExitCode(err))
			}
		}
	})
}

func makeWritableTree(root string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
}
