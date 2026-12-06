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
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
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
					tok, ok := extractProbeToken(req.UserPrompt)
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
					tok, ok := extractProbeToken(string(data))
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
