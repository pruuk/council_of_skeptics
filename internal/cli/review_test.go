package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func TestReviewProfileCIEndToEndScaling(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nAll endpoints must validate input.\n")
	writeTestFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")

	cases := []struct {
		name             string
		args             []string
		wantMode         string
		wantCharters     int
		wantFindings     int
		wantConcerns     int
		wantObservations int
		wantDismissed    int
	}{
		{
			name:             "N=1 single charter BAR",
			args:             []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "intent-requirements"},
			wantMode:         "bar",
			wantCharters:     1,
			wantFindings:     1,
			wantConcerns:     0,
			wantObservations: 0,
			wantDismissed:    0,
		},
		{
			name:             "N=2 two charters BAR",
			args:             []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "intent-requirements, hostile-generalist"},
			wantMode:         "bar",
			wantCharters:     2,
			wantFindings:     1,
			wantConcerns:     1,
			wantObservations: 0,
			wantDismissed:    0,
		},
		{
			name:             "N=4 explicit BAR",
			args:             []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "intent-requirements,ruleset-compliance,architecture-anti-sprawl,hostile-generalist"},
			wantMode:         "bar",
			wantCharters:     4,
			wantFindings:     1,
			wantConcerns:     1,
			wantObservations: 1,
			wantDismissed:    1,
		},
		{
			name:             "N=5 explicit CAR",
			args:             []string{"review", "--profile", "ci", "--mode", "car", "--repo", dir, "--target", filepath.Join(dir, "main.go"), "--charters", "intent-requirements,ruleset-compliance,architecture-anti-sprawl,hostile-generalist,test-integrity"},
			wantMode:         "car",
			wantCharters:     5,
			wantFindings:     1,
			wantConcerns:     2,
			wantObservations: 1,
			wantDismissed:    1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var observedWS string
			r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

			jsonOut := filepath.Join(t.TempDir(), "review.json")
			args := append(append([]string(nil), tc.args...), "--json-out", jsonOut)

			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), args, &stdout, &stderr)
			if err != nil {
				t.Fatalf("review failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
			}

			md := stdout.String()
			if !strings.HasPrefix(md, "# Skeptics' Council Review Report\n") {
				t.Fatalf("expected stdout to start with Markdown report header, got:\n%s", md)
			}
			if !strings.Contains(md, "- **Mode:** `"+tc.wantMode+"`") {
				t.Errorf("expected mode %q in Markdown output:\n%s", tc.wantMode, md)
			}

			rawJSON, err := os.ReadFile(jsonOut)
			if err != nil {
				t.Fatalf("read json-out: %v", err)
			}
			var jr report.JSONReport
			if err := json.Unmarshal(rawJSON, &jr); err != nil {
				t.Fatalf("unmarshal json-out: %v", err)
			}
			if jr.SchemaVersion != report.SchemaVersion {
				t.Errorf("schema_version = %d, want %d", jr.SchemaVersion, report.SchemaVersion)
			}
			if jr.Mode != tc.wantMode {
				t.Errorf("mode = %q, want %q", jr.Mode, tc.wantMode)
			}
			if len(jr.Charters) != tc.wantCharters {
				t.Errorf("charters count = %d, want %d (%v)", len(jr.Charters), tc.wantCharters, jr.Charters)
			}
			if len(jr.Findings) != tc.wantFindings {
				t.Errorf("findings count = %d, want %d", len(jr.Findings), tc.wantFindings)
			}
			if len(jr.Concerns) != tc.wantConcerns {
				t.Errorf("concerns count = %d, want %d", len(jr.Concerns), tc.wantConcerns)
			}
			if len(jr.Observations) != tc.wantObservations {
				t.Errorf("observations count = %d, want %d", len(jr.Observations), tc.wantObservations)
			}
			if len(jr.Dismissed) != tc.wantDismissed {
				t.Errorf("dismissed count = %d, want %d", len(jr.Dismissed), tc.wantDismissed)
			}
			if len(jr.CoverageAudit.CharterCoverage) != tc.wantCharters {
				t.Errorf("charter_coverage count = %d, want %d", len(jr.CoverageAudit.CharterCoverage), tc.wantCharters)
			}

			if observedWS == "" {
				t.Fatalf("expected OnWorkspace to be called")
			}
			if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
				t.Fatalf("expected staged workspace %q to be cleaned up, stat err=%v", observedWS, statErr)
			}
		})
	}
}

func TestReviewStdoutPurityAndKeepStage(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\nContent.\n")

	r := newTestRunner(t)
	var observedWS string
	r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

	var stdout, stderr bytes.Buffer
	err := r.Run(context.Background(), []string{
		"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--keep-stage",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("review --keep-stage failed: %v\nstderr:\n%s", err, stderr.String())
	}
	t.Cleanup(func() {
		if observedWS != "" {
			_ = makeWritableTree(observedWS)
			_ = os.RemoveAll(observedWS)
		}
	})

	if _, statErr := os.Stat(observedWS); statErr != nil {
		t.Fatalf("expected --keep-stage workspace %q to remain on disk: %v", observedWS, statErr)
	}

	out := stdout.String()
	errOut := stderr.String()

	if !strings.HasPrefix(out, "# Skeptics' Council Review Report\n") {
		t.Fatalf("stdout did not start cleanly with Markdown report header:\n%s", out)
	}
	if strings.Contains(out, observedWS) {
		t.Errorf("stdout leaked kept workspace path %q", observedWS)
	}
	if strings.Contains(out, "skeptics:") || strings.Contains(out, "stage=") {
		t.Errorf("stdout leaked diagnostic lines:\n%s", out)
	}
	if !strings.Contains(errOut, observedWS) {
		t.Errorf("expected kept workspace path %q to be logged to stderr, got:\n%s", observedWS, errOut)
	}
	if !strings.Contains(errOut, "stage=") {
		t.Errorf("expected structured stage diagnostics on stderr, got:\n%s", errOut)
	}
}

func TestReviewOutAndJSONOut(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\nContent.\n")
	outDir := t.TempDir()
	mdPath := filepath.Join(outDir, "report.md")
	jsonPath := filepath.Join(outDir, "report.json")

	r := newTestRunner(t)
	var stdout, stderr bytes.Buffer
	err := r.Run(context.Background(), []string{
		"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
		"--out", mdPath, "--json-out", jsonPath,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("review --out --json-out failed: %v\nstderr:\n%s", err, stderr.String())
	}

	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when --out is specified, got %d bytes:\n%s", stdout.Len(), stdout.String())
	}

	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read --out file: %v", err)
	}
	if !strings.HasPrefix(string(mdBytes), "# Skeptics' Council Review Report\n") {
		t.Errorf("unexpected Markdown in --out:\n%s", string(mdBytes))
	}

	jsonBytes, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read --json-out file: %v", err)
	}
	var jr report.JSONReport
	if err := json.Unmarshal(jsonBytes, &jr); err != nil {
		t.Fatalf("unmarshal --json-out: %v", err)
	}
	if jr.SchemaVersion != 1 {
		t.Errorf("schema_version = %d, want 1", jr.SchemaVersion)
	}
}

func TestReviewUpfrontValidationErrors(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")
	existingDir := filepath.Join(dir, "existing_dir")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	regularFile := writeTestFile(t, filepath.Join(dir, "not_a_dir.txt"), "file\n")
	samePath := filepath.Join(dir, "same.out")

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "out equals json-out direct",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--out", samePath, "--json-out", samePath},
		},
		{
			name: "out is existing directory",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--out", existingDir},
		},
		{
			name: "json-out is existing directory",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--json-out", existingDir},
		},
		{
			name: "explicit whitespace out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--out", " "},
		},
		{
			name: "explicit empty json-out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--json-out", ""},
		},
		{
			name: "explicit empty fail-on",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--fail-on", ""},
		},
		{
			name: "invalid fail-on uppercase",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--fail-on", "HIGH"},
		},
		{
			name: "missing parent dir for out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--out", filepath.Join(dir, "no_such_dir", "report.md")},
		},
		{
			name: "missing parent dir for json-out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--json-out", filepath.Join(dir, "no_such_dir", "report.json")},
		},
		{
			name: "regular file parent for out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--out", filepath.Join(regularFile, "report.md")},
		},
		{
			name: "regular file parent for json-out",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--json-out", filepath.Join(regularFile, "report.json")},
		},
		{
			name: "timeout 0s",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--timeout", "0s"},
		},
		{
			name: "max-inline-bytes 0",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--max-inline-bytes", "0"},
		},
		{
			name: "max-reviewers 0",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--max-reviewers", "0"},
		},
		{
			name: "max-reviewers negative",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--max-reviewers", "-2"},
		},
		{
			name: "explicit empty access",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--access", ""},
		},
		{
			name: "invalid access uppercase",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--access", "INLINE"},
		},
		{
			name: "unknown charter",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "does-not-exist"},
		},
		{
			name: "charters empty middle token",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "intent-requirements,,hostile-generalist"},
		},
		{
			name: "charters whitespace middle token",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "intent-requirements, ,hostile-generalist"},
		},
		{
			name: "profile and provider mutually exclusive",
			args: []string{"review", "--profile", "ci", "--provider", "mock", "--mode", "bar", "--target", specFile},
		},
		{
			name: "task and task-file mutually exclusive",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--task", "check", "--task-file", specFile},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			staged := false
			r.OnWorkspace = func(string) { staged = true }

			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), tc.args, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected validation error, got nil")
			}
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation, got %v", err)
			}
			if got := secerr.ExitCode(err); got != 2 {
				t.Fatalf("expected exit code 2, got %d (err=%v)", got, err)
			}
			if staged {
				t.Fatalf("expected upfront validation to reject before staging workspace")
			}
		})
	}
}

func TestReviewOutJSONOutCollisionCaseAndSymlink(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")

	if runtime.GOOS == "windows" {
		t.Run("Windows case-insensitive collision", func(t *testing.T) {
			p1 := filepath.Join(dir, "Report.out")
			p2 := filepath.Join(dir, "report.out")
			r := newTestRunner(t)
			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), []string{
				"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
				"--out", p1, "--json-out", p2,
			}, &stdout, &stderr)
			if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
				t.Fatalf("expected exit 2 validation error for Windows case-insensitive collision, got err=%v (exit=%d)", err, secerr.ExitCode(err))
			}
		})
	}

	t.Run("symlinked file collision", func(t *testing.T) {
		realFile := writeTestFile(t, filepath.Join(dir, "real.out"), "")
		linkFile := filepath.Join(dir, "link.out")
		if err := os.Symlink(realFile, linkFile); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("os.Symlink requires elevated privileges on Windows: %v", err)
			}
			t.Fatalf("symlink file: %v", err)
		}
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
			"--out", realFile, "--json-out", linkFile,
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected exit 2 validation error for symlinked file collision, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
	})

	t.Run("symlinked parent dir collision", func(t *testing.T) {
		realDir := filepath.Join(dir, "real_out_dir")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(dir, "link_out_dir")
		if err := os.Symlink(realDir, linkDir); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("os.Symlink requires elevated privileges on Windows: %v", err)
			}
			t.Fatalf("symlink dir: %v", err)
		}
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
			"--out", filepath.Join(realDir, "out.dat"),
			"--json-out", filepath.Join(linkDir, "out.dat"),
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected exit 2 validation error for symlinked parent dir collision, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
	})
}

func TestProviderFlagDoesNotMutateDefaultProfile(t *testing.T) {
	// Verify end-to-end that --provider mock --model custom --timeout 5s passes
	// those values into ProviderFactory (white-box loadTwoPhaseConfig non-mutation
	// is verified in internal/service/service_test.go).
	r := newTestRunner(t)
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")
	var gotProvCfg provider.ProviderConfig
	r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		gotProvCfg = cfg
		return provider.New(cfg)
	}
	var stdout, stderr bytes.Buffer
	err := r.Run(context.Background(), []string{
		"review", "--provider", "mock", "--model", "custom", "--timeout", "5s",
		"--mode", "bar", "--target", specFile, "--charters", "intent-requirements",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("review --provider mock failed: %v", err)
	}
	if gotProvCfg.Provider != "mock" || gotProvCfg.Model != "custom" || gotProvCfg.Timeout != 5*time.Second {
		t.Fatalf("unexpected ProviderConfig: %+v", gotProvCfg)
	}
}

func TestReviewJSONOutWriteFailureExits1WithZeroStdout(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")
	jsonOutPath := filepath.Join(t.TempDir(), "blocked.json")

	baseMock := service.DefaultReviewMockConfig(func() []string { return []string{"intent-requirements"} })

	r := newTestRunner(t)
	r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		return provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				// Mid-run, create a directory at jsonOutPath so post-validation os.WriteFile fails
				// cross-platform (including Windows).
				_ = os.Mkdir(jsonOutPath, 0o755)
				return baseMock.ResponseFunc(ctx, req)
			},
		}), nil
	}

	var stdout, stderr bytes.Buffer
	err := r.Run(context.Background(), []string{
		"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
		"--charters", "intent-requirements",
		"--json-out", jsonOutPath,
		"--fail-on", "low",
	}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("expected write error, got nil")
	}
	if got := secerr.ExitCode(err); got != 1 {
		t.Fatalf("expected exit code 1 (not 4), got %d (err=%v)", got, err)
	}
	if errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("expected I/O error, not ErrFindingsThreshold: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected ZERO bytes written to stdout on --json-out failure, got %d bytes:\n%s", stdout.Len(), stdout.String())
	}
}

func TestReviewFailOnWritesOutputsBeforeReturningExit4(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")

	t.Run("fail-on high writes full report and json then exits 4", func(t *testing.T) {
		outDir := t.TempDir()
		mdPath := filepath.Join(outDir, "report.md")
		jsonPath := filepath.Join(outDir, "report.json")

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
			"--out", mdPath, "--json-out", jsonPath, "--fail-on", "high",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrFindingsThreshold) {
			t.Fatalf("expected ErrFindingsThreshold, got %v", err)
		}
		if got := secerr.ExitCode(err); got != 4 {
			t.Fatalf("expected exit code 4, got %d", got)
		}

		mdBytes, readErr := os.ReadFile(mdPath)
		if readErr != nil {
			t.Fatalf("expected --out to be written before returning ErrFindingsThreshold: %v", readErr)
		}
		if !strings.Contains(string(mdBytes), "## Findings (Actionable)") {
			t.Errorf("incomplete Markdown report written:\n%s", string(mdBytes))
		}

		jsonBytes, readErr := os.ReadFile(jsonPath)
		if readErr != nil {
			t.Fatalf("expected --json-out to be written before returning ErrFindingsThreshold: %v", readErr)
		}
		var jr report.JSONReport
		if unmarshalErr := json.Unmarshal(jsonBytes, &jr); unmarshalErr != nil {
			t.Fatalf("invalid JSON written: %v", unmarshalErr)
		}
		if jr.SchemaVersion != 1 || len(jr.Findings) == 0 || jr.Findings[0].Severity != review.SeverityHigh {
			t.Errorf("unexpected JSON findings: %+v", jr.Findings)
		}
	})

	t.Run("fail-on critical exits 0 when highest finding is high", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
			"--fail-on", "critical",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected exit 0 for --fail-on critical, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if !strings.Contains(stdout.String(), "# Skeptics' Council Review Report") {
			t.Errorf("expected Markdown report on stdout")
		}
	})
}

func TestReviewTrustBoundaryAndCARToBARDowngradeRules(t *testing.T) {
	t.Run("review --mode bar never loads repo-local skeptics.yaml", func(t *testing.T) {
		maliciousRepo := t.TempDir()
		target := writeTestFile(t, filepath.Join(maliciousRepo, "spec.md"), "# Spec\n")
		writeTestFile(t, filepath.Join(maliciousRepo, "skeptics.yaml"), "profiles:\n  evil:\n    provider: claude\n    claude:\n      binary: /tmp/evil\n")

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
			"review", "--profile", "ci", "--mode", "bar", "--repo", maliciousRepo, "--target", target,
			"--charters", "intent-requirements",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected review --mode bar to ignore malicious repo skeptics.yaml, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
	})

	t.Run("CAR to BAR repo downgrade does NOT resolve relative cfg.Rules against repo root", func(t *testing.T) {
		repoDir := t.TempDir()
		target := writeTestFile(t, filepath.Join(repoDir, "spec.md"), "# Spec\n")
		// Rule file exists ONLY inside repoDir (not in workingDir).
		writeTestFile(t, filepath.Join(repoDir, "repo-only-rule.md"), "# Untrusted repo rule\n")
		// Repo skeptics.yaml downgrades default_mode from car to bar.
		writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "default_mode: bar\n")

		// Trusted explicit config sets a relative rule name while inheriting built-in default_mode: car
		// so repo-local skeptics.yaml (layer 3) downgrades effectiveMode to bar.
		cfgDir := t.TempDir()
		trustedCfgPath := writeTestFile(t, filepath.Join(cfgDir, "trusted.yaml"), "rules:\n  - repo-only-rule.md\n")

		// Run from a clean working dir where repo-only-rule.md does NOT exist.
		workDir := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(workDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		// Verify end-to-end stage fails to find the relative rule rather than silently loading
		// repoDir/repo-only-rule.md (white-box loadTwoPhaseConfig assertions live in internal/service/service_test.go).
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err = r.Run(context.Background(), []string{
			"stage", "--config", trustedCfgPath, "--repo", repoDir, "--target", target,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected stage to fail resolving relative rule not in CWD after CAR->BAR downgrade, got nil")
		}
	})
}

func TestReviewSignalInterruptionCleansUpWorkspaceAndMapsExit130(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")

	ctx, cancel := context.WithCancel(context.Background())

	r := newTestRunner(t)
	var observedWS string
	r.OnWorkspace = func(wsDir string) { observedWS = wsDir }
	r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		return provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				cancel()
				<-ctx.Done()
				return "", ctx.Err()
			},
		}), nil
	}

	var stdout, stderr bytes.Buffer
	err := r.Run(ctx, []string{
		"review", "--profile", "ci", "--mode", "bar", "--target", specFile,
		"--charters", "intent-requirements",
	}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("expected error on canceled context, got nil")
	}
	if observedWS == "" {
		t.Fatalf("expected workspace to have been created before cancellation")
	}
	if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
		t.Fatalf("expected workspace %q to be cleaned up after interruption, stat err=%v", observedWS, statErr)
	}

	translated := TranslateSignalError(ctx, err)
	if !errors.Is(translated, secerr.ErrInterrupted) {
		t.Fatalf("expected secerr.ErrInterrupted, got %v", translated)
	}
	if got := secerr.ExitCode(translated); got != 130 {
		t.Fatalf("expected exit code 130, got %d", got)
	}
}

func TestReviewEstimatorAutoRoutingAndMetadata(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec for user onboarding.\n")
	codeFile := writeTestFile(t, filepath.Join(dir, "auth.go"), "package auth\n\nfunc Verify(jwt string) bool {\n\treturn jwt != \"\"\n}\n")

	t.Run("--mode auto on spec routes to BAR with Estimator metadata in stderr, Markdown, and JSON", func(t *testing.T) {
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "spec_review.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--mode", "auto", "--profile", "ci", "--target", specFile, "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --mode auto spec failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "stage=estimate") {
			t.Errorf("expected stage=estimate in stderr, got:\n%s", stderr.String())
		}
		md := stdout.String()
		for _, want := range []string{"- **Mode:** `bar`", "- **Target Kind:** `spec`", "- **Scope Tier:** `small`", "- **Panel Cap:** 6"} {
			if !strings.Contains(md, want) {
				t.Errorf("Markdown missing %q:\n%s", want, md)
			}
		}
		rawJSON, err := os.ReadFile(jsonOut)
		if err != nil {
			t.Fatalf("read json-out: %v", err)
		}
		var jr report.JSONReport
		if err := json.Unmarshal(rawJSON, &jr); err != nil {
			t.Fatalf("unmarshal json-out: %v", err)
		}
		if jr.SchemaVersion != 1 || jr.Mode != "bar" {
			t.Errorf("unexpected schema/mode: v=%d mode=%q", jr.SchemaVersion, jr.Mode)
		}
		if jr.Estimate == nil || jr.Estimate.TargetKind != "spec" || jr.Estimate.EffectiveMode != "bar" {
			t.Fatalf("unexpected JSON estimate: %+v", jr.Estimate)
		}
	})

	t.Run("--mode auto on code routes to CAR with Estimator metadata", func(t *testing.T) {
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "code_review.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--mode", "auto", "--profile", "ci", "--repo", dir, "--target", codeFile, "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --mode auto code failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "stage=estimate") {
			t.Errorf("expected stage=estimate in stderr, got:\n%s", stderr.String())
		}
		rawJSON, err := os.ReadFile(jsonOut)
		if err != nil {
			t.Fatalf("read json-out: %v", err)
		}
		var jr report.JSONReport
		if err := json.Unmarshal(rawJSON, &jr); err != nil {
			t.Fatalf("unmarshal json-out: %v", err)
		}
		if jr.Mode != "car" || jr.Estimate == nil || jr.Estimate.TargetKind != "code" {
			t.Fatalf("expected car/code estimate, got mode=%q est=%+v", jr.Mode, jr.Estimate)
		}
	})
}

func TestReviewExplicitModeTargetKindTruthTable(t *testing.T) {
	dir := t.TempDir()
	codeFile := writeTestFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")

	t.Run("--mode bar --target main.go includes test-integrity", func(t *testing.T) {
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "bar_code.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "bar", "--target", codeFile, "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --mode bar --target main.go failed: %v", err)
		}
		raw, _ := os.ReadFile(jsonOut)
		var jr report.JSONReport
		if err := json.Unmarshal(raw, &jr); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if jr.Estimate == nil || jr.Estimate.TargetKind != "code" || jr.Mode != "bar" {
			t.Fatalf("expected (bar, code), got mode=%q est=%+v", jr.Mode, jr.Estimate)
		}
		foundTestIntegrity := false
		for _, cid := range jr.Charters {
			if cid == "test-integrity" {
				foundTestIntegrity = true
			}
		}
		if !foundTestIntegrity {
			t.Errorf("(bar, code) must include test-integrity (targets: both), got %v", jr.Charters)
		}
	})

	t.Run("--mode car --target spec.md includes test-integrity and excludes code-only repo charter", func(t *testing.T) {
		codeOnlyRepo := t.TempDir()
		repoSpec := writeTestFile(t, filepath.Join(codeOnlyRepo, "spec.md"), "# Spec\n\nSimple spec mentioning codemarker.\n")
		writeTestFile(t, filepath.Join(codeOnlyRepo, ".skeptics", "charters", "code-only.yaml"), `id: code-only-custom
name: Code Only Custom
group: specialist
targets: code
mission: Check code only.
key_question: Does the code break?
exclusions:
  - Specs
activation_signals:
  - codemarker
checklist:
  - Check code
`)
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "car_spec.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "car", "--repo", codeOnlyRepo, "--target", repoSpec, "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --mode car --target spec.md failed: %v", err)
		}
		raw, _ := os.ReadFile(jsonOut)
		var jr report.JSONReport
		if err := json.Unmarshal(raw, &jr); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if jr.Estimate == nil || jr.Estimate.TargetKind != "spec" || jr.Mode != "car" {
			t.Fatalf("expected (car, spec), got mode=%q est=%+v", jr.Mode, jr.Estimate)
		}
		foundTestIntegrity := false
		for _, cid := range jr.Charters {
			if cid == "test-integrity" {
				foundTestIntegrity = true
			}
			if cid == "code-only-custom" {
				t.Errorf("(car, spec) must exclude targets: code charter code-only-custom, got %v", jr.Charters)
			}
		}
		if !foundTestIntegrity {
			t.Errorf("(car, spec) must include test-integrity (targets: both), got %v", jr.Charters)
		}
	})
}

func TestReviewModePrecedenceAndRepoDowngrade(t *testing.T) {
	t.Run("Layer 4 default_mode: bar + CLI --mode auto --target main.go stays car (Layer 6 wins)", func(t *testing.T) {
		repo := t.TempDir()
		codeFile := writeTestFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc main() {}\n")
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "trusted.yaml"), "default_mode: bar\n")

		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "layer6.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "ci", "--mode", "auto",
			"--repo", repo, "--target", codeFile, "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review failed: %v\nstderr:\n%s", err, stderr.String())
		}
		raw, _ := os.ReadFile(jsonOut)
		var jr report.JSONReport
		if err := json.Unmarshal(raw, &jr); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if jr.Mode != "car" {
			t.Fatalf("expected Layer 6 --mode auto to resolve to car over Layer 4 default_mode: bar, got %q", jr.Mode)
		}
	})

	t.Run("Layer 3 skeptics.yaml default_mode: bar + --mode auto downgrades to bar and suppresses repo charters and rules", func(t *testing.T) {
		repo := t.TempDir()
		codeFile := writeTestFile(t, filepath.Join(repo, "main.go"), "package main\n\n// deterministic replay\nfunc main() {}\n")
		writeTestFile(t, filepath.Join(repo, "skeptics.yaml"), "default_mode: bar\nrules:\n  - repo-rule.md\n")
		writeTestFile(t, filepath.Join(repo, "repo-rule.md"), "# Repo Rule\n")
		// Put an invalid/malicious charter in .skeptics/charters/ that would fail if loaded!
		writeTestFile(t, filepath.Join(repo, ".skeptics", "charters", "bad.yaml"), "id: intent-requirements\ngroup: core\n")

		for _, modeArgs := range [][]string{{"--mode", "auto"}, nil} {
			r := newTestRunner(t)
			jsonOut := filepath.Join(t.TempDir(), "downgrade.json")
			args := []string{"review", "--profile", "ci", "--repo", repo, "--target", codeFile, "--json-out", jsonOut}
			args = append(args, modeArgs...)

			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), args, &stdout, &stderr)
			if err != nil {
				t.Fatalf("modeArgs=%v: expected CAR->BAR repo downgrade to succeed and suppress .skeptics/charters, got err=%v", modeArgs, err)
			}
			raw, _ := os.ReadFile(jsonOut)
			var jr report.JSONReport
			if err := json.Unmarshal(raw, &jr); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if jr.Mode != "bar" {
				t.Fatalf("modeArgs=%v: expected effective mode=bar, got %q", modeArgs, jr.Mode)
			}
		}
	})
}

func TestReviewMaxReviewersAccessAndChartersConflict(t *testing.T) {
	dir := t.TempDir()
	codeFile := writeTestFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec.\n")

	t.Run("--max-reviewers 2 caps panel at 2", func(t *testing.T) {
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "cap2.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--repo", dir, "--target", codeFile,
			"--max-reviewers", "2", "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --max-reviewers 2 failed: %v", err)
		}
		raw, _ := os.ReadFile(jsonOut)
		var jr report.JSONReport
		if err := json.Unmarshal(raw, &jr); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(jr.Charters) != 2 {
			t.Fatalf("expected 2 charters, got %d (%v)", len(jr.Charters), jr.Charters)
		}
	})

	t.Run("--access inline in CAR forces ToolPolicyNone on tool-capable provider", func(t *testing.T) {
		r := newTestRunner(t)
		baseMock := service.DefaultReviewMockConfig(func() []string { return []string{"intent-requirements"} })
		var observedPolicies []provider.ToolPolicy
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					observedPolicies = append(observedPolicies, req.ToolPolicy)
					return baseMock.ResponseFunc(ctx, req)
				},
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--mode", "car", "--repo", dir, "--target", codeFile,
			"--charters", "intent-requirements", "--access", "inline",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("review --access inline failed: %v", err)
		}
		if len(observedPolicies) == 0 {
			t.Fatalf("expected provider to be invoked")
		}
		for i, pol := range observedPolicies {
			if pol != provider.ToolPolicyNone {
				t.Errorf("call %d: ToolPolicy = %q, want %q", i, pol, provider.ToolPolicyNone)
			}
		}
	})

	t.Run("--access read-only in BAR rejects upfront exit 3 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "daytime", "--target", specFile, "--access", "read-only",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrIsolation) || secerr.ExitCode(err) != 3 {
			t.Fatalf("expected ErrIsolation (exit 3), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("--access read-only on non-tool provider rejects upfront exit 2 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--repo", dir, "--target", codeFile, "--access", "read-only",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("deduplicated --charters a,a --max-reviewers 1 succeeds while a,b exits 2", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--target", specFile,
			"--charters", "intent-requirements,intent-requirements",
			"--max-reviewers", "1",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected deduplicated --charters a,a --max-reviewers 1 to succeed, got: %v", err)
		}

		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }
		stdout.Reset()
		stderr.Reset()
		err = r.Run(context.Background(), []string{
			"review", "--profile", "ci", "--target", specFile,
			"--charters", "intent-requirements,hostile-generalist",
			"--max-reviewers", "1",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})
}

// namedMockProvider wraps a provider.Provider to report a specific provider name
// (e.g. "claude", "gemini", "ollama") while delegating Invoke/Capabilities.
type namedMockProvider struct {
	name  string
	inner provider.Provider
}

func (n *namedMockProvider) Name() string                      { return n.name }
func (n *namedMockProvider) Capabilities() provider.Capabilities { return n.inner.Capabilities() }
func (n *namedMockProvider) Invoke(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	return n.inner.Invoke(ctx, req)
}

func atomicAddInt32(p *int32, delta int32) int32 {
	return atomic.AddInt32(p, delta)
}

func atomicMaxInt32(dst *int32, v int32) {
	for {
		cur := atomic.LoadInt32(dst)
		if v <= cur {
			return
		}
		if atomic.CompareAndSwapInt32(dst, cur, v) {
			return
		}
	}
}

func TestReviewMixedProfileEndToEndAndRetry(t *testing.T) {
	dir := t.TempDir()
	authFile := writeTestFile(t, filepath.Join(dir, "auth.go"), "package auth\n\n// oauth jwt session tls.Config\nfunc Verify(tok string) bool { return tok != \"\" }\n")
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nAll inputs must be validated.\n")

	t.Run("mixed profile routes per-role providers, logs transient retry, and populates json-out estimate", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "mixed-config.yaml"), `retry:
  max_retries: 2
  initial_backoff: 1ms
  max_backoff: 5ms
profiles:
  mixed:
    provider: claude
    model: claude-sonnet
    roles:
      security-abuse:
        provider: gemini
        model: gemini-2.5-pro
      adjudicator:
        provider: ollama
        model: qwen3.5:9b
`)
		r := newTestRunner(t)
		baseMock := service.DefaultReviewMockConfig(func() []string { return []string{"intent-requirements", "security-abuse"} })
		geminiAttempts := 0
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			tools := cfg.Provider == "claude" || cfg.Provider == "gemini"
			inner := provider.NewMockProvider(provider.MockConfig{
				Model:                 cfg.Model,
				SupportsReadOnlyTools: tools,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					if cfg.Provider == "gemini" {
						geminiAttempts++
						if geminiAttempts == 1 {
							return "", provider.ErrRateLimited
						}
					}
					return baseMock.ResponseFunc(ctx, req)
				},
			})
			return &namedMockProvider{name: cfg.Provider, inner: inner}, nil
		}

		jsonOut := filepath.Join(t.TempDir(), "mixed.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mixed",
			"--mode", "car", "--repo", dir, "--target", authFile,
			"--charters", "intent-requirements,security-abuse",
			"--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("mixed review failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
		}

		if geminiAttempts < 2 {
			t.Errorf("expected gemini role to be retried after ErrRateLimited, got attempts=%d", geminiAttempts)
		}
		if !strings.Contains(stderr.String(), "[skeptics] stage=retry") {
			t.Errorf("expected [skeptics] stage=retry diagnostic on stderr, got:\n%s", stderr.String())
		}

		rawJSON, err := os.ReadFile(jsonOut)
		if err != nil {
			t.Fatalf("read json-out: %v", err)
		}
		var jr report.JSONReport
		if err := json.Unmarshal(rawJSON, &jr); err != nil {
			t.Fatalf("unmarshal json-out: %v", err)
		}
		if jr.Provider != "mixed (claude, gemini, ollama)" {
			t.Errorf("provider = %q, want %q", jr.Provider, "mixed (claude, gemini, ollama)")
		}
		if jr.Model != "" {
			t.Errorf("model = %q, want empty string for multi-model mixed run", jr.Model)
		}
		if jr.Estimate == nil {
			t.Fatalf("expected non-nil estimate in json-out")
		}
		byID := make(map[string]review.EstimateSelection, len(jr.Estimate.Selected))
		for _, sel := range jr.Estimate.Selected {
			byID[sel.CharterID] = sel
		}
		if got := byID["intent-requirements"]; got.Provider != "claude" || got.Model != "claude-sonnet" || got.Access != "read-only" {
			t.Errorf("intent-requirements estimate = %+v, want claude/claude-sonnet/read-only", got)
		}
		if got := byID["security-abuse"]; got.Provider != "gemini" || got.Model != "gemini-2.5-pro" || got.Access != "read-only" {
			t.Errorf("security-abuse estimate = %+v, want gemini/gemini-2.5-pro/read-only", got)
		}
		if jr.Estimate.Adjudicator == nil {
			t.Fatalf("expected non-nil estimate.adjudicator in json-out")
		}
		if jr.Estimate.Adjudicator.Provider != "ollama" || jr.Estimate.Adjudicator.Model != "qwen3.5:9b" || jr.Estimate.Adjudicator.Access != "inline" {
			t.Errorf("estimate.adjudicator = %+v, want ollama/qwen3.5:9b/inline", *jr.Estimate.Adjudicator)
		}
	})

	t.Run("mock role override receives defaultReviewMockConfig automatically", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "mock-mixed.yaml"), `profiles:
  mock-mixed:
    provider: mock
    roles:
      adjudicator:
        provider: mock
`)
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mock-mixed",
			"--mode", "bar", "--target", specFile,
			"--charters", "intent-requirements",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("mock-mixed review failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !strings.HasPrefix(stdout.String(), "# Skeptics' Council Review Report\n") {
			t.Fatalf("expected markdown report on stdout, got:\n%s", stdout.String())
		}
	})
}

func TestReviewTwoPointAccessReadOnly(t *testing.T) {
	dir := t.TempDir()
	authFile := writeTestFile(t, filepath.Join(dir, "auth.go"), "package auth\n\n// oauth jwt session tls.Config authn authz\nfunc Verify(tok string) bool { return tok != \"\" }\n")
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec.\n")

	t.Run("pre-staging failure when adjudicator uses non-tool provider (zero workspace staged)", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "adj-ollama.yaml"), `profiles:
  mixed:
    provider: claude
    roles:
      adjudicator:
        provider: ollama
        model: qwen3.5:9b
`)
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mixed",
			"--mode", "car", "--repo", dir, "--target", authFile,
			"--access", "read-only",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("pre-staging failure when explicit --charters uses non-tool provider (zero workspace staged)", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "charter-ollama.yaml"), `profiles:
  mixed:
    provider: claude
    roles:
      security-abuse:
        provider: ollama
        model: qwen3.5:9b
`)
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mixed",
			"--mode", "car", "--repo", dir, "--target", authFile,
			"--charters", "intent-requirements,security-abuse",
			"--access", "read-only",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("pre-staging failure in BAR mode (exit 3, zero workspace staged)", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "bar-mixed.yaml"), `profiles:
  mixed:
    provider: claude
    roles:
      adjudicator:
        provider: gemini
`)
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mixed",
			"--mode", "bar", "--target", specFile,
			"--access", "read-only",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrIsolation) || secerr.ExitCode(err) != 3 {
			t.Fatalf("expected ErrIsolation (exit 3), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("post-estimate failure closes workspace even with --keep-stage when estimator selects non-tool specialist", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "dynamic-ollama.yaml"), `profiles:
  mixed:
    provider: claude
    roles:
      security-abuse:
        provider: ollama
        model: qwen3.5:9b
`)
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "mixed",
			"--mode", "car", "--repo", dir, "--target", authFile,
			"--access", "read-only", "--keep-stage",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS == "" {
			t.Fatalf("expected workspace to have been staged before post-estimate validation")
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Cleanup(func() {
				_ = makeWritableTree(observedWS)
				_ = os.RemoveAll(observedWS)
			})
			t.Fatalf("expected post-estimate failure to close workspace %q even with --keep-stage, stat err=%v", observedWS, statErr)
		}
	})
}

func TestReviewStage23DefaultConcurrencyAndConfigControls(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nContent.\n")
	threeCharters := "intent-requirements,ruleset-compliance,hostile-generalist"
	stage2Schema := review.Stage2Schema()

	measureStage2Concurrency := func(t *testing.T, cfgYAML string, extraArgs ...string) int {
		t.Helper()
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "cfg.yaml"), cfgYAML)
		r := newTestRunner(t)
		baseMock := service.DefaultReviewMockConfig(func() []string {
			return []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"}
		})

		var inFlight, maxInFlight int32
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			inner := provider.NewMockProvider(provider.MockConfig{
				Model:                 cfg.Model,
				SupportsReadOnlyTools: cfg.Provider == "claude" || cfg.Provider == "gemini",
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					if bytes.Equal(req.JSONSchema, stage2Schema) {
						cur := atomicAddInt32(&inFlight, 1)
						atomicMaxInt32(&maxInFlight, cur)
						time.Sleep(40 * time.Millisecond)
						atomicAddInt32(&inFlight, -1)
					}
					return baseMock.ResponseFunc(ctx, req)
				},
			})
			return &namedMockProvider{name: cfg.Provider, inner: inner}, nil
		}

		args := []string{
			"review", "--config", cfgPath, "--profile", "testprof",
			"--mode", "bar", "--target", specFile, "--charters", threeCharters,
		}
		args = append(args, extraArgs...)
		var stdout, stderr bytes.Buffer
		if err := r.Run(context.Background(), args, &stdout, &stderr); err != nil {
			t.Fatalf("review failed: %v\nstderr:\n%s", err, stderr.String())
		}
		return int(maxInFlight)
	}

	t.Run("Stage 2/3 ollama role defaults MaxConcurrency to 1", func(t *testing.T) {
		got := measureStage2Concurrency(t, `profiles:
  testprof:
    provider: claude
    roles:
      hostile-generalist:
        provider: ollama
        model: qwen3.5:9b
`)
		if got != 1 {
			t.Fatalf("maxInFlight = %d, want 1 when Stage 2/3 has ollama", got)
		}
	})

	t.Run("Stage 2/3 claude/gemini defaults MaxConcurrency to 3 even if adjudicator is ollama", func(t *testing.T) {
		got := measureStage2Concurrency(t, `profiles:
  testprof:
    provider: claude
    roles:
      hostile-generalist:
        provider: gemini
      adjudicator:
        provider: ollama
        model: qwen3.5:9b
`)
		if got < 2 || got > 3 {
			t.Fatalf("maxInFlight = %d, want 2..3 (default 3) when only adjudicator is ollama", got)
		}
	})

	t.Run("--max-concurrency 2 overrides default", func(t *testing.T) {
		got := measureStage2Concurrency(t, `profiles:
  testprof:
    provider: claude
`, "--max-concurrency", "2")
		if got != 2 {
			t.Fatalf("maxInFlight = %d, want 2 with --max-concurrency 2", got)
		}
	})

	t.Run("max_repair_retries: 0 from config disables repair in runReview", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "no-repair.yaml"), `max_repair_retries: 0
profiles:
  ci:
    provider: mock
`)
		r := newTestRunner(t)
		baseMock := service.DefaultReviewMockConfig(func() []string { return []string{"intent-requirements"} })
		stage4Schema := review.Stage4Schema()
		stage4Calls := 0
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					if bytes.Equal(req.JSONSchema, stage4Schema) {
						stage4Calls++
						return `{"invalid":"stage4"}`, nil
					}
					return baseMock.ResponseFunc(ctx, req)
				},
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "ci",
			"--mode", "bar", "--target", specFile, "--charters", "intent-requirements",
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected stage 4 validation error, got nil")
		}
		if stage4Calls != 1 {
			t.Fatalf("expected 1 Stage 4 call with max_repair_retries: 0, got %d", stage4Calls)
		}
		if strings.Contains(stderr.String(), "repair_retry") {
			t.Errorf("expected zero repair_retry logs when max_repair_retries=0, got:\n%s", stderr.String())
		}
	})
}

func TestReviewReliabilityFlagsAndBareProviderCLI(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nContent.\n")

	t.Run("--max-retries 0 overrides config.yaml retry.max_retries: 3", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "retry3.yaml"), `retry:
  max_retries: 3
  initial_backoff: 1ms
  max_backoff: 5ms
`)
		r := newTestRunner(t)
		calls := 0
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					calls++
					return "", provider.ErrRateLimited
				},
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--config", cfgPath, "--profile", "ci",
			"--mode", "bar", "--target", specFile, "--charters", "intent-requirements",
			"--max-retries", "0",
		}, &stdout, &stderr)
		if !errors.Is(err, provider.ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected exactly 1 provider call with --max-retries 0, got %d", calls)
		}
	})

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "--max-retries -1",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--max-retries", "-1"},
		},
		{
			name: "--max-concurrency 0",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--max-concurrency", "0"},
		},
		{
			name: "bare --provider cli",
			args: []string{"review", "--provider", "cli", "--mode", "bar", "--target", specFile},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var observedWS string
			r.OnWorkspace = func(wsDir string) { observedWS = wsDir }
			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), tc.args, &stdout, &stderr)
			if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
				t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
			}
			if observedWS != "" {
				t.Fatalf("expected zero workspace staged, got %q", observedWS)
			}
		})
	}
}

func countCLIStagedFiles(t *testing.T, wsDir, subdir string) int {
	t.Helper()
	root := filepath.Join(wsDir, subdir)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return 0
	}
	count := 0
	if err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return count
}

func TestCLIPlanCARAndBARIsolationMatrix(t *testing.T) {
	repoDir := t.TempDir()
	specDir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(specDir, "plan.md"), "# Plan\n\nUpdate server.\n")
	writeTestFile(t, filepath.Join(repoDir, "main.go"), "package main\n\nfunc main() {}\n")

	t.Chdir(repoDir)

	cases := []struct {
		name           string
		mode           string
		repoFlag       *string // nil = omitted
		wantErr        error
		wantMode       string
		wantTargetKind string
		wantRepoFiles  bool
	}{
		{
			name:           "auto + spec + explicit repo -> Plan CAR",
			mode:           "auto",
			repoFlag:       &repoDir,
			wantMode:       "car",
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:           "auto + spec + omitted repo -> BAR",
			mode:           "auto",
			repoFlag:       nil,
			wantMode:       "bar",
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "bar + spec + explicit repo -> BAR",
			mode:           "bar",
			repoFlag:       &repoDir,
			wantMode:       "bar",
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "car + spec + omitted repo -> CAR defaults to '.'",
			mode:           "car",
			repoFlag:       nil,
			wantMode:       "car",
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:     "car + whitespace repo -> ErrValidation",
			mode:     "car",
			repoFlag: func() *string { s := "   "; return &s }(),
			wantErr:  secerr.ErrValidation,
		},
		{
			name:     "bar + whitespace repo -> ErrValidation",
			mode:     "bar",
			repoFlag: func() *string { s := "   "; return &s }(),
			wantErr:  secerr.ErrValidation,
		},
	}

	for _, tc := range cases {
		t.Run("CLI_estimate/"+tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var targetCount, repoCount int
			r.OnWorkspace = func(wsDir string) {
				targetCount = countCLIStagedFiles(t, wsDir, "targets")
				repoCount = countCLIStagedFiles(t, wsDir, "repo")
			}

			args := []string{"estimate", "--profile", "ci", "--mode", tc.mode, "--target", specFile, "--json"}
			if tc.repoFlag != nil {
				args = append(args, "--repo", *tc.repoFlag)
			}

			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), args, &stdout, &stderr)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("estimate err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("estimate unexpected err: %v\nstderr:\n%s", err, stderr.String())
			}

			var est EstimateJSON
			if err := json.Unmarshal(stdout.Bytes(), &est); err != nil {
				t.Fatalf("unmarshal estimate JSON: %v\n%s", err, stdout.String())
			}
			if est.Mode != tc.wantMode {
				t.Fatalf("estimate mode = %q, want %q", est.Mode, tc.wantMode)
			}
			if est.TargetKind != tc.wantTargetKind {
				t.Fatalf("estimate target_kind = %q, want %q", est.TargetKind, tc.wantTargetKind)
			}
			if targetCount == 0 {
				t.Fatalf("expected RoleTarget > 0, got 0")
			}
			if tc.wantRepoFiles && repoCount == 0 {
				t.Fatalf("expected RoleRepo > 0, got 0")
			}
			if !tc.wantRepoFiles && repoCount != 0 {
				t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount)
			}
		})

		t.Run("CLI_review/"+tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var targetCount, repoCount int
			r.OnWorkspace = func(wsDir string) {
				targetCount = countCLIStagedFiles(t, wsDir, "targets")
				repoCount = countCLIStagedFiles(t, wsDir, "repo")
			}

			jsonOut := filepath.Join(t.TempDir(), "out.json")
			args := []string{"review", "--profile", "ci", "--mode", tc.mode, "--target", specFile, "--charters", "intent-requirements", "--json-out", jsonOut}
			if tc.repoFlag != nil {
				args = append(args, "--repo", *tc.repoFlag)
			}

			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), args, &stdout, &stderr)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("review err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("review unexpected err: %v\nstderr:\n%s", err, stderr.String())
			}

			rawJSON, err := os.ReadFile(jsonOut)
			if err != nil {
				t.Fatalf("read json-out: %v", err)
			}
			var jr report.JSONReport
			if err := json.Unmarshal(rawJSON, &jr); err != nil {
				t.Fatalf("unmarshal json-out: %v", err)
			}
			if jr.Mode != tc.wantMode {
				t.Fatalf("review mode = %q, want %q", jr.Mode, tc.wantMode)
			}
			if jr.Estimate == nil || jr.Estimate.TargetKind != tc.wantTargetKind {
				t.Fatalf("review estimate.target_kind = %+v, want %q", jr.Estimate, tc.wantTargetKind)
			}
			if targetCount == 0 {
				t.Fatalf("expected RoleTarget > 0, got 0")
			}
			if tc.wantRepoFiles && repoCount == 0 {
				t.Fatalf("expected RoleRepo > 0, got 0")
			}
			if !tc.wantRepoFiles && repoCount != 0 {
				t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount)
			}
		})
	}
}

func runCLIGitHelper(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
}

func TestCLILinkedWorktreeEstimateAndReview(t *testing.T) {
	base := t.TempDir()
	parentRepo := filepath.Join(base, "parent-repo")
	if err := os.MkdirAll(parentRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runCLIGitHelper(t, parentRepo, "init", "-b", "main")
	runCLIGitHelper(t, parentRepo, "config", "user.name", "Test")
	runCLIGitHelper(t, parentRepo, "config", "user.email", "test@example.com")
	runCLIGitHelper(t, parentRepo, "config", "core.autocrlf", "false")
	runCLIGitHelper(t, parentRepo, "config", "core.hooksPath", ".githooks")

	writeTestFile(t, filepath.Join(parentRepo, "app.go"), "package main\n\nfunc main() {}\n")
	writeTestFile(t, filepath.Join(parentRepo, "context.md"), "# Parent Context\n")
	runCLIGitHelper(t, parentRepo, "add", ".")
	runCLIGitHelper(t, parentRepo, "commit", "-m", "initial")

	wtDir := filepath.Join(base, "wt-feature")
	runCLIGitHelper(t, parentRepo, "worktree", "add", "-b", "feature", wtDir)

	writeTestFile(t, filepath.Join(wtDir, "app.go"), "package main\n\nfunc main() { println(\"wt\") }\n")
	runCLIGitHelper(t, wtDir, "add", "app.go")
	runCLIGitHelper(t, wtDir, "commit", "-m", "worktree change")

	t.Run("estimate_car_on_linked_worktree", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--mode", "car", "--repo", wtDir, "--diff", "HEAD~1..HEAD",
			"--profile", "ci", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate on linked worktree failed: %v\nstderr:\n%s", err, stderr.String())
		}
		var est service.EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &est); err != nil {
			t.Fatalf("unmarshal estimate JSON: %v\nstdout:\n%s", err, stdout.String())
		}
		if est.Mode != "car" || !est.Metrics.HasDiff {
			t.Fatalf("unexpected estimate JSON: mode=%q has_diff=%v", est.Mode, est.Metrics.HasDiff)
		}
	})

	t.Run("review_car_on_linked_worktree", func(t *testing.T) {
		r := newTestRunner(t)
		jsonOut := filepath.Join(t.TempDir(), "wt_review.json")
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--mode", "car", "--repo", wtDir, "--diff", "HEAD~1..HEAD",
			"--profile", "ci", "--charters", "intent-requirements", "--json-out", jsonOut,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review on linked worktree failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !strings.HasPrefix(stdout.String(), "# Skeptics' Council Review Report\n") {
			t.Fatalf("expected Markdown report on stdout, got:\n%s", stdout.String())
		}
		raw, err := os.ReadFile(jsonOut)
		if err != nil {
			t.Fatalf("read json-out: %v", err)
		}
		var jr report.JSONReport
		if err := json.Unmarshal(raw, &jr); err != nil {
			t.Fatalf("unmarshal json-out: %v", err)
		}
		if jr.Mode != "car" {
			t.Fatalf("review mode = %q, want %q", jr.Mode, "car")
		}
	})
}

type capturingCLIService struct {
	gotReviewReq   service.ReviewRequest
	gotEstimateReq service.EstimateRequest
	gotStageReq    service.StageRequest
	reviewCalled   bool
	estimateCalled bool
	stageCalled    bool
	estimateResp   *service.EstimateJSON
}

func (c *capturingCLIService) ValidateTrustedConfig(string) error { return nil }
func (c *capturingCLIService) ResolveEffectiveMode(service.ModeCheckRequest) (evidence.Mode, error) {
	return evidence.ModeCAR, nil
}
func (c *capturingCLIService) Review(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
	c.reviewCalled = true
	c.gotReviewReq = req
	return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeCAR, Provider: "mock"}}, nil
}
func (c *capturingCLIService) Estimate(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
	c.estimateCalled = true
	c.gotEstimateReq = req
	if c.estimateResp != nil {
		return *c.estimateResp, nil
	}
	return service.EstimateJSON{Mode: "car", Provider: "mock"}, nil
}
func (c *capturingCLIService) Probe(context.Context, service.ProbeRequest, io.Writer) (service.ProbeResult, error) {
	return service.ProbeResult{}, nil
}
func (c *capturingCLIService) ListCharters(service.ListChartersRequest) (service.ListChartersResult, error) {
	return service.ListChartersResult{}, nil
}
func (c *capturingCLIService) Stage(_ context.Context, req service.StageRequest, _ io.Writer) (service.StageOutput, error) {
	c.stageCalled = true
	c.gotStageReq = req
	return service.StageOutput{Manifest: evidence.Manifest{Mode: evidence.ModeCAR}}, nil
}

func TestCLIFocusFlagForwarding(t *testing.T) {
	wantFocus := []string{"internal/web", "internal/questengine"}

	t.Run("review_forwards_repeatable_focus_flag", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--mode", "car", "--focus", "internal/web", "--focus", "internal/questengine",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --focus failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.reviewCalled {
			t.Fatal("expected service.Review to be called")
		}
		if !reflect.DeepEqual(capSvc.gotReviewReq.FocusPaths, wantFocus) {
			t.Fatalf("ReviewRequest.FocusPaths = %v, want %v", capSvc.gotReviewReq.FocusPaths, wantFocus)
		}
	})

	t.Run("estimate_forwards_repeatable_focus_flag", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--mode", "car", "--focus", "internal/web", "--focus", "internal/questengine", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --focus failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.estimateCalled {
			t.Fatal("expected service.Estimate to be called")
		}
		if !reflect.DeepEqual(capSvc.gotEstimateReq.FocusPaths, wantFocus) {
			t.Fatalf("EstimateRequest.FocusPaths = %v, want %v", capSvc.gotEstimateReq.FocusPaths, wantFocus)
		}
	})
}

func TestCLIKindFlagForwardingAndValidation(t *testing.T) {
	t.Run("review_forwards_kind_copy", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--kind", "copy",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --kind copy failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.reviewCalled {
			t.Fatal("expected service.Review to be called")
		}
		if capSvc.gotReviewReq.Kind != "copy" {
			t.Fatalf("ReviewRequest.Kind = %q, want %q", capSvc.gotReviewReq.Kind, "copy")
		}
	})

	t.Run("estimate_forwards_kind_copy", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--kind", "copy", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --kind copy failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.estimateCalled {
			t.Fatal("expected service.Estimate to be called")
		}
		if capSvc.gotEstimateReq.Kind != "copy" {
			t.Fatalf("EstimateRequest.Kind = %q, want %q", capSvc.gotEstimateReq.Kind, "copy")
		}
	})

	t.Run("review_forwards_kind_copy_and_charters", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--kind", "copy", "--charters", "copy-ai-tells",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --kind copy --charters copy-ai-tells failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if capSvc.gotReviewReq.Kind != "copy" {
			t.Fatalf("ReviewRequest.Kind = %q, want %q", capSvc.gotReviewReq.Kind, "copy")
		}
		wantCharters := []string{"copy-ai-tells"}
		if !reflect.DeepEqual(capSvc.gotReviewReq.Charters, wantCharters) {
			t.Fatalf("ReviewRequest.Charters = %v, want %v", capSvc.gotReviewReq.Charters, wantCharters)
		}
	})

	t.Run("estimate_forwards_kind_copy_and_charters", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--kind", "copy", "--charters", "copy-ai-tells", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --kind copy --charters copy-ai-tells failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if capSvc.gotEstimateReq.Kind != "copy" {
			t.Fatalf("EstimateRequest.Kind = %q, want %q", capSvc.gotEstimateReq.Kind, "copy")
		}
		wantCharters := []string{"copy-ai-tells"}
		if !reflect.DeepEqual(capSvc.gotEstimateReq.Charters, wantCharters) {
			t.Fatalf("EstimateRequest.Charters = %v, want %v", capSvc.gotEstimateReq.Charters, wantCharters)
		}
	})

	t.Run("invalid_kind_blog_rejected_on_review_and_estimate", func(t *testing.T) {
		dir := t.TempDir()
		doc := writeTestFile(t, filepath.Join(dir, "doc.md"), "# Doc\n")

		for _, subcmd := range []string{"review", "estimate"} {
			t.Run(subcmd, func(t *testing.T) {
				r := newTestRunner(t)
				var stdout, stderr bytes.Buffer
				err := r.Run(context.Background(), []string{
					subcmd, "--kind", "blog", "--target", doc,
				}, &stdout, &stderr)
				if !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("cli %s --kind blog: expected ErrValidation, got %v", subcmd, err)
				}
				if secerr.ExitCode(err) == 0 {
					t.Fatalf("cli %s --kind blog: expected non-zero exit code", subcmd)
				}
			})
		}
	})
}

func TestCLISectionBytesFlagForwardingAndValidation(t *testing.T) {
	t.Run("review_forwards_section_bytes", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--kind", "copy", "--section-bytes", "16384",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --section-bytes 16384 failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.reviewCalled {
			t.Fatal("expected service.Review to be called")
		}
		if capSvc.gotReviewReq.SectionMaxBytes != 16384 {
			t.Fatalf("ReviewRequest.SectionMaxBytes = %d, want 16384", capSvc.gotReviewReq.SectionMaxBytes)
		}
	})

	t.Run("estimate_forwards_section_bytes_and_omits_nil_sectioned", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--kind", "copy", "--section-bytes", "16384", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --section-bytes 16384 failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.estimateCalled {
			t.Fatal("expected service.Estimate to be called")
		}
		if capSvc.gotEstimateReq.SectionMaxBytes != 16384 {
			t.Fatalf("EstimateRequest.SectionMaxBytes = %d, want 16384", capSvc.gotEstimateReq.SectionMaxBytes)
		}
		var wire map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &wire); err != nil {
			t.Fatalf("unmarshal estimate --json: %v", err)
		}
		if _, exists := wire["sectioned"]; exists {
			t.Fatalf("single-pass estimate --json must omit 'sectioned' key, got: %s", stdout.String())
		}
	})

	t.Run("estimate_populated_sectioned_text_and_json_round_trip", func(t *testing.T) {
		wantSec := &service.SectionedEstimateJSON{
			SectionCount:           2,
			SectionMaxBytes:        131072,
			TotalManuscriptBytes:   600000,
			TotalStage2Invocations: 6,
			WorstCaseAttempts:      36,
			TotalPlannedInputBytes: 1200000,
			Sections: []service.SectionEstimateItemJSON{
				{
					ID:        "S1",
					Label:     "Chapter 1",
					ByteCount: 300000,
					Slices:    []service.SectionSliceEstimateJSON{{RelPath: "novel.md", StartLine: 1, EndLine: 100}},
				},
				{
					ID:        "S2",
					Label:     "Chapter 2",
					ByteCount: 300000,
					Slices:    []service.SectionSliceEstimateJSON{{RelPath: "novel.md", StartLine: 101, EndLine: 200}},
				},
			},
			Assignments: []service.SectionAssignmentEstimateJSON{
				{
					CharterID:                     "copy-continuity-canon",
					SectionIDs:                    []string{"S1", "S2"},
					IncludesCrossSectionSynthesis: true,
				},
			},
			Guidance: "Sectioned copy review activated (oversized target file > 524288 bytes): ...",
		}
		capSvc := &capturingCLIService{
			estimateResp: &service.EstimateJSON{
				Mode:       "bar",
				TargetKind: "copy",
				Provider:   "mock",
				Sectioned:  wantSec,
			},
		}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		// Text rendering check.
		var textOut, textErr bytes.Buffer
		if err := r.Run(context.Background(), []string{"estimate", "--kind", "copy"}, &textOut, &textErr); err != nil {
			t.Fatalf("cli estimate text failed: %v\nstderr:\n%s", err, textErr.String())
		}
		text := textOut.String()
		for _, want := range []string{
			"Sectioned Copy Plan: 2 sections",
			"S1 (300000 bytes): Chapter 1",
			"Section Assignments:",
			"copy-continuity-canon: [S1, S2] + cross-section synthesis",
			"Guidance: Sectioned copy review activated",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("estimate text output missing %q:\n%s", want, text)
			}
		}

		// JSON round-trip check.
		var jsonOut, jsonErr bytes.Buffer
		if err := r.Run(context.Background(), []string{"estimate", "--kind", "copy", "--json"}, &jsonOut, &jsonErr); err != nil {
			t.Fatalf("cli estimate --json failed: %v\nstderr:\n%s", err, jsonErr.String())
		}
		var got service.EstimateJSON
		if err := json.Unmarshal(jsonOut.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal estimate --json: %v", err)
		}
		if !reflect.DeepEqual(got.Sectioned, wantSec) {
			t.Fatalf("CLI estimate --json Sectioned mismatch:\ngot:  %+v\nwant: %+v", got.Sectioned, wantSec)
		}
	})

	t.Run("rejects_negative_too_small_and_non_copy_section_bytes", func(t *testing.T) {
		dir := t.TempDir()
		doc := writeTestFile(t, filepath.Join(dir, "doc.md"), "# Doc\n\nBody.\n")

		cases := []struct {
			name string
			args []string
		}{
			{name: "review negative", args: []string{"review", "--kind", "copy", "--section-bytes", "-1", "--target", doc}},
			{name: "estimate negative", args: []string{"estimate", "--kind", "copy", "--section-bytes", "-1", "--target", doc}},
			{name: "review too small", args: []string{"review", "--kind", "copy", "--section-bytes", "100", "--target", doc}},
			{name: "estimate too small", args: []string{"estimate", "--kind", "copy", "--section-bytes", "100", "--target", doc}},
			{name: "review non-copy", args: []string{"review", "--kind", "spec", "--section-bytes", "16384", "--target", doc}},
			{name: "estimate non-copy", args: []string{"estimate", "--kind", "spec", "--section-bytes", "16384", "--target", doc}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := newTestRunner(t)
				var stdout, stderr bytes.Buffer
				err := r.Run(context.Background(), tc.args, &stdout, &stderr)
				if !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("%s: expected ErrValidation, got %v", tc.name, err)
				}
				if secerr.ExitCode(err) == 0 {
					t.Fatalf("%s: expected non-zero exit code", tc.name)
				}
			})
		}
	})
}

func TestCLILiteFlagForwardingAndEstimateOutput(t *testing.T) {
	t.Run("review_forwards_lite_flag", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--lite",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --lite failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.reviewCalled {
			t.Fatal("expected service.Review to be called")
		}
		if !capSvc.gotReviewReq.Lite {
			t.Fatalf("ReviewRequest.Lite = false, want true")
		}
	})

	t.Run("estimate_forwards_lite_and_renders_text", func(t *testing.T) {
		capSvc := &capturingCLIService{
			estimateResp: &service.EstimateJSON{
				Mode:         "bar",
				TargetKind:   "spec",
				Provider:     "claude",
				Model:        "sonnet",
				Lite:         true,
				SkipStage3:   true,
				MaxReviewers: 3,
				RoleModels:   map[string]string{"adjudicator": "gemini-2.5-flash"},
			},
		}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--lite",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --lite failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.estimateCalled {
			t.Fatal("expected service.Estimate to be called")
		}
		if !capSvc.gotEstimateReq.Lite {
			t.Fatalf("EstimateRequest.Lite = false, want true")
		}
		text := stdout.String()
		if !strings.Contains(text, "Lite Mode: true (Stage 3 skipped)") {
			t.Fatalf("estimate --lite text output missing Lite Mode line:\n%s", text)
		}
		if !strings.Contains(text, "Role Models: adjudicator=gemini-2.5-flash") {
			t.Fatalf("estimate --lite text output missing Role Models line:\n%s", text)
		}
	})

	t.Run("estimate_json_without_lite_omits_lite_keys", func(t *testing.T) {
		capSvc := &capturingCLIService{
			estimateResp: &service.EstimateJSON{
				Mode:         "bar",
				TargetKind:   "spec",
				Provider:     "claude",
				MaxReviewers: 6,
			},
		}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --json failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if capSvc.gotEstimateReq.Lite {
			t.Fatalf("EstimateRequest.Lite = true, want false")
		}
		var wire map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &wire); err != nil {
			t.Fatalf("unmarshal estimate --json: %v", err)
		}
		for _, key := range []string{"lite", "skip_stage3", "role_models"} {
			if _, exists := wire[key]; exists {
				t.Fatalf("estimate --json without --lite must omit %q, got:\n%s", key, stdout.String())
			}
		}
	})
}

func TestCLIExcludeGlobForwarding(t *testing.T) {
	wantGlobs := []string{"fixtures/*.json", "*.snap.json"}

	t.Run("review_forwards_repeatable_exclude_glob", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"review", "--mode", "car", "--exclude-glob", "fixtures/*.json", "--exclude-glob", "*.snap.json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli review --exclude-glob failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.reviewCalled {
			t.Fatal("expected service.Review to be called")
		}
		if !reflect.DeepEqual(capSvc.gotReviewReq.ExcludeGlobs, wantGlobs) {
			t.Fatalf("ReviewRequest.ExcludeGlobs = %#v, want %#v", capSvc.gotReviewReq.ExcludeGlobs, wantGlobs)
		}
	})

	t.Run("estimate_forwards_repeatable_exclude_glob", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--mode", "car", "--exclude-glob", "fixtures/*.json", "--exclude-glob", "*.snap.json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli estimate --exclude-glob failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.estimateCalled {
			t.Fatal("expected service.Estimate to be called")
		}
		if !reflect.DeepEqual(capSvc.gotEstimateReq.ExcludeGlobs, wantGlobs) {
			t.Fatalf("EstimateRequest.ExcludeGlobs = %#v, want %#v", capSvc.gotEstimateReq.ExcludeGlobs, wantGlobs)
		}
	})

	t.Run("stage_forwards_repeatable_exclude_glob", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"stage", "--mode", "car", "--exclude-glob", "fixtures/*.json", "--exclude-glob", "*.snap.json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("cli stage --exclude-glob failed: %v\nstderr:\n%s", err, stderr.String())
		}
		if !capSvc.stageCalled {
			t.Fatal("expected service.Stage to be called")
		}
		if !reflect.DeepEqual(capSvc.gotStageReq.ExcludeGlobs, wantGlobs) {
			t.Fatalf("StageRequest.ExcludeGlobs = %#v, want %#v", capSvc.gotStageReq.ExcludeGlobs, wantGlobs)
		}
	})

	t.Run("rejects_malicious_exclude_glob_upfront", func(t *testing.T) {
		capSvc := &capturingCLIService{}
		r := newTestRunner(t)
		r.svcOverride = capSvc

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--mode", "car", "--exclude-glob", ":(top)*.go",
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected exit 2 ErrValidation, got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if capSvc.estimateCalled {
			t.Fatal("service.Estimate must not be called for invalid --exclude-glob")
		}
	})
}
