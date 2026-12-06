package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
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
			name:             "N=4 default BAR",
			args:             []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile},
			wantMode:         "bar",
			wantCharters:     4,
			wantFindings:     1,
			wantConcerns:     1,
			wantObservations: 1,
			wantDismissed:    1,
		},
		{
			name:             "N=5 default CAR",
			args:             []string{"review", "--profile", "ci", "--mode", "car", "--repo", dir, "--target", filepath.Join(dir, "main.go")},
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
			name: "charters test-integrity in BAR mode",
			args: []string{"review", "--profile", "ci", "--mode", "bar", "--target", specFile, "--charters", "test-integrity"},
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
	r := newTestRunner(t)

	loaded, err := loadTwoPhaseConfig(r, twoPhaseConfigOptions{
		policy:       policyCAROnly,
		modeFlag:     "bar",
		providerName: "mock",
		modelFlag:    "custom-model",
		timeoutFlag:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("loadTwoPhaseConfig failed: %v", err)
	}

	defProf, ok := loaded.cfg.Profiles[loaded.cfg.DefaultProfile]
	if !ok {
		t.Fatalf("default profile %q missing", loaded.cfg.DefaultProfile)
	}
	wantDef := config.DefaultConfig().Profiles[loaded.cfg.DefaultProfile]
	if defProf.Model != wantDef.Model {
		t.Errorf("DefaultProfile.Model was mutated to %q, want %q", defProf.Model, wantDef.Model)
	}
	if defProf.Timeout != wantDef.Timeout {
		t.Errorf("DefaultProfile.Timeout was mutated to %s, want %s", defProf.Timeout, wantDef.Timeout)
	}

	// Also verify end-to-end that --provider mock --model custom --timeout 5s passes
	// those values into ProviderFactory.
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")
	var gotProvCfg provider.ProviderConfig
	r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		gotProvCfg = cfg
		return provider.New(cfg)
	}
	var stdout, stderr bytes.Buffer
	err = r.Run(context.Background(), []string{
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

	baseMock := defaultReviewMockConfig([]string{"intent-requirements"})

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

		r := newTestRunner(t)
		loaded, err := loadTwoPhaseConfig(r, twoPhaseConfigOptions{
			policy:     policyCAROnly,
			configPath: trustedCfgPath,
			repoRoot:   repoDir,
		})
		if err != nil {
			t.Fatalf("loadTwoPhaseConfig failed: %v", err)
		}
		if loaded.effectiveMode != "bar" {
			t.Fatalf("expected effectiveMode=bar after repo downgrade, got %q", loaded.effectiveMode)
		}
		for _, rp := range loaded.effectiveRules {
			if strings.HasPrefix(rp, repoDir) {
				t.Fatalf("relative cfg.Rules was resolved against repo root after CAR->BAR downgrade: %q", rp)
			}
		}

		// Also verify end-to-end stage fails to find the relative rule rather than silently loading repoDir/repo-only-rule.md.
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
