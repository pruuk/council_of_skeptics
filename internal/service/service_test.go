package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	s := Default()
	s.LoadOptionsHook = func(opts *config.LoadOptions) {
		opts.DisableUserConfig = true
		opts.Getenv = func(string) string { return "" }
	}
	return s
}

func writeTestFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func intPtr(v int) *int { return &v }

func TestNewSyncWriterIdempotencyAndConcurrency(t *testing.T) {
	if got := NewSyncWriter(nil); got != io.Discard {
		t.Fatalf("NewSyncWriter(nil) = %#v, want io.Discard", got)
	}

	var buf bytes.Buffer
	sw1 := NewSyncWriter(&buf)
	sw2 := NewSyncWriter(sw1)
	if sw1 != sw2 {
		t.Fatalf("NewSyncWriter must be idempotent when given an existing *syncWriter")
	}

	const goroutines = 16
	const writesPerGoroutine = 25
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < writesPerGoroutine; i++ {
				if _, err := fmt.Fprintf(sw1, "g=%d i=%d\n", id, i); err != nil {
					t.Errorf("concurrent write failed: %v", err)
				}
			}
		}(g)
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != goroutines*writesPerGoroutine {
		t.Fatalf("got %d lines, want %d", len(lines), goroutines*writesPerGoroutine)
	}
}

func TestSharedValidationGuards(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nContent.\n")

	reviewCases := []struct {
		name string
		req  ReviewRequest
	}{
		{
			name: "blank target element",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile, "   "}},
		},
		{
			name: "empty target element",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{""}},
		},
		{
			name: "blank rules element",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, Rules: []string{"\t"}},
		},
		{
			name: "blank charters element",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, Charters: []string{"intent-requirements", " "}},
		},
		{
			name: "whitespace-only repo",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", RepoRoot: "   ", Targets: []string{specFile}},
		},
		{
			name: "profile and provider mutually exclusive",
			req:  ReviewRequest{Profile: "ci", Provider: "mock", Mode: "bar", Targets: []string{specFile}},
		},
		{
			name: "invalid model with direct provider (flag injection guard)",
			req:  ReviewRequest{Provider: "claude", Model: "--bad", Mode: "bar", Targets: []string{specFile}},
		},
		{
			name: "bare provider cli rejected",
			req:  ReviewRequest{Provider: "cli", Mode: "bar", Targets: []string{specFile}},
		},
		{
			name: "max_reviewers zero",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, MaxReviewers: intPtr(0)},
		},
		{
			name: "max_reviewers negative",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, MaxReviewers: intPtr(-1)},
		},
		{
			name: "max_concurrency zero",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, MaxConcurrency: intPtr(0)},
		},
		{
			name: "max_concurrency negative",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, MaxConcurrency: intPtr(-3)},
		},
		{
			name: "max_retries negative",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, MaxRetries: intPtr(-1)},
		},
		{
			name: "negative timeout",
			req:  ReviewRequest{Profile: "ci", Mode: "bar", Targets: []string{specFile}, Timeout: -5 * time.Second},
		},
	}

	for _, tc := range reviewCases {
		t.Run("Review/"+tc.name, func(t *testing.T) {
			s := newTestService(t)
			staged := false
			s.OnWorkspace = func(string) { staged = true }

			_, err := s.Review(context.Background(), tc.req, io.Discard)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation, got %v", err)
			}
			if staged {
				t.Fatalf("expected validation to fail before staging workspace")
			}
		})
	}

	// Verify Estimate and Probe also enforce shared provider/model/bounds validation.
	t.Run("Estimate/invalid model with direct provider", func(t *testing.T) {
		s := newTestService(t)
		_, err := s.Estimate(context.Background(), EstimateRequest{
			Provider: "claude", Model: "--bad", Mode: "bar", Targets: []string{specFile},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got %v", err)
		}
	})

	t.Run("Probe/invalid model with direct provider", func(t *testing.T) {
		s := newTestService(t)
		_, err := s.Probe(context.Background(), ProbeRequest{
			Provider: "claude", Model: "--bad", Mode: "bar",
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got %v", err)
		}
	})

	t.Run("Probe/bare provider cli rejected", func(t *testing.T) {
		s := newTestService(t)
		_, err := s.Probe(context.Background(), ProbeRequest{
			Provider: "cli", Mode: "bar",
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got %v", err)
		}
	})
}

func TestValidateTrustedConfig(t *testing.T) {
	dir := t.TempDir()
	validCfg := writeTestFile(t, filepath.Join(dir, "valid.yaml"), "default_mode: bar\nmax_reviewers: 4\n")
	invalidCfg := writeTestFile(t, filepath.Join(dir, "invalid.yaml"), "unknown_field: true\n")
	missingCfg := filepath.Join(dir, "does-not-exist.yaml")

	s := newTestService(t)
	if err := s.ValidateTrustedConfig(""); err != nil {
		t.Fatalf("ValidateTrustedConfig(\"\") failed: %v", err)
	}
	if err := s.ValidateTrustedConfig(validCfg); err != nil {
		t.Fatalf("ValidateTrustedConfig(valid) failed: %v", err)
	}
	if err := s.ValidateTrustedConfig(missingCfg); err == nil {
		t.Fatalf("expected error for missing config, got nil")
	}
	if err := s.ValidateTrustedConfig(invalidCfg); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid config, got %v", err)
	}
}

func TestResolveEffectiveMode(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")
	codeFile := writeTestFile(t, filepath.Join(dir, "main.go"), "package main\nfunc main() {}\n")
	barCfg := writeTestFile(t, filepath.Join(dir, "bar.yaml"), "default_mode: bar\n")

	s := newTestService(t)

	mode, err := s.ResolveEffectiveMode(ModeCheckRequest{Targets: []string{specFile}})
	if err != nil || mode != evidence.ModeBAR {
		t.Fatalf("spec default: got (%q, %v), want (bar, nil)", mode, err)
	}

	mode, err = s.ResolveEffectiveMode(ModeCheckRequest{Targets: []string{codeFile}})
	if err != nil || mode != evidence.ModeCAR {
		t.Fatalf("code default: got (%q, %v), want (car, nil)", mode, err)
	}

	mode, err = s.ResolveEffectiveMode(ModeCheckRequest{ConfigPath: barCfg, Targets: []string{codeFile}})
	if err != nil || mode != evidence.ModeBAR {
		t.Fatalf("trusted default_mode=bar with empty mode: got (%q, %v), want (bar, nil)", mode, err)
	}

	mode, err = s.ResolveEffectiveMode(ModeCheckRequest{ConfigPath: barCfg, Mode: "auto", Targets: []string{codeFile}})
	if err != nil || mode != evidence.ModeCAR {
		t.Fatalf("explicit mode=auto overrides trusted default_mode=bar: got (%q, %v), want (car, nil)", mode, err)
	}

	mode, err = s.ResolveEffectiveMode(ModeCheckRequest{Mode: "auto", RepoRoot: dir, Targets: []string{specFile}})
	if err != nil || mode != evidence.ModeCAR {
		t.Fatalf("spec + explicit repo under auto -> Plan CAR: got (%q, %v), want (car, nil)", mode, err)
	}

	mode, err = s.ResolveEffectiveMode(ModeCheckRequest{Mode: "bar", RepoRoot: dir, Targets: []string{specFile}})
	if err != nil || mode != evidence.ModeBAR {
		t.Fatalf("explicit mode=bar with explicit repo -> BAR: got (%q, %v), want (bar, nil)", mode, err)
	}

	if _, err := s.ResolveEffectiveMode(ModeCheckRequest{Mode: "auto", RepoRoot: "   ", Targets: []string{specFile}}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("whitespace-only repo -> ErrValidation, got %v", err)
	}
}

func TestReviewOnProgressSequence(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nAll endpoints must validate input.\n")

	t.Run("multi-charter emits stage1..stage4 in order", func(t *testing.T) {
		s := newTestService(t)
		var stages []string
		_, err := s.Review(context.Background(), ReviewRequest{
			Profile:  "ci",
			Mode:     "bar",
			Targets:  []string{specFile},
			Charters: []string{"intent-requirements", "hostile-generalist"},
			OnProgress: func(ev review.ProgressEvent) {
				if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
					stages = append(stages, ev.Stage)
				}
			},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		want := []string{"stage1", "stage2", "stage3", "stage4"}
		if !reflect.DeepEqual(stages, want) {
			t.Fatalf("OnProgress stages = %v, want %v", stages, want)
		}
	})

	t.Run("single-charter skips stage3 and emits stage1, stage2, stage4", func(t *testing.T) {
		s := newTestService(t)
		var stages []string
		_, err := s.Review(context.Background(), ReviewRequest{
			Profile:  "ci",
			Mode:     "bar",
			Targets:  []string{specFile},
			Charters: []string{"intent-requirements"},
			OnProgress: func(ev review.ProgressEvent) {
				if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
					stages = append(stages, ev.Stage)
				}
			},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		want := []string{"stage1", "stage2", "stage4"}
		if !reflect.DeepEqual(stages, want) {
			t.Fatalf("OnProgress stages = %v, want %v", stages, want)
		}
	})
}

func TestListCharters(t *testing.T) {
	s := newTestService(t)

	t.Run("all 19 builtins with non-nil ActivationSignals", func(t *testing.T) {
		res, err := s.ListCharters(ListChartersRequest{})
		if err != nil {
			t.Fatalf("ListCharters failed: %v", err)
		}
		if len(res.Charters) != 19 {
			t.Fatalf("got %d charters, want 19", len(res.Charters))
		}
		for _, c := range res.Charters {
			if c.ActivationSignals == nil {
				t.Errorf("charter %q has nil ActivationSignals (must be non-nil [])", c.ID)
			}
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(raw), `"activation_signals":null`) {
			t.Errorf("JSON serialized null activation_signals:\n%s", string(raw))
		}
	})

	repo := t.TempDir()
	customCharter := `id: determinism-audit
name: Determinism Audit
group: specialist
targets: code
mission: Verify deterministic replay and seeded randomness.
key_question: Could nondeterministic ordering break replay?
exclusions:
  - Style preferences
activation_signals:
  - deterministic
checklist:
  - Check RNG seeding
`
	writeTestFile(t, filepath.Join(repo, ".skeptics", "charters", "determinism.yaml"), customCharter)
	barCfg := writeTestFile(t, filepath.Join(t.TempDir(), "bar.yaml"), "default_mode: bar\n")

	hasID := func(res ListChartersResult, id string) bool {
		for _, c := range res.Charters {
			if c.ID == id {
				return true
			}
		}
		return false
	}

	t.Run("CAR repo charters loaded by default", func(t *testing.T) {
		res, err := s.ListCharters(ListChartersRequest{RepoRoot: repo})
		if err != nil {
			t.Fatalf("ListCharters failed: %v", err)
		}
		if !hasID(res, "determinism-audit") {
			t.Fatalf("expected repo charter determinism-audit to be loaded")
		}
	})

	t.Run("mode bar suppresses repo charters", func(t *testing.T) {
		badRepo := t.TempDir()
		writeTestFile(t, filepath.Join(badRepo, ".skeptics", "charters", "evil.yaml"), "id: intent-requirements\ngroup: core\n")
		res, err := s.ListCharters(ListChartersRequest{RepoRoot: badRepo, Mode: "bar"})
		if err != nil {
			t.Fatalf("expected mode=bar to suppress repo charters without error, got %v", err)
		}
		if len(res.Charters) != 19 {
			t.Errorf("mode=bar got %d charters, want 19 builtins (12 TargetBoth + 7 TargetCopy)", len(res.Charters))
		}
		if !hasID(res, "test-integrity") {
			t.Errorf("mode=bar must include test-integrity (targets: both)")
		}
		if !hasID(res, "copy-ai-tells") {
			t.Errorf("mode=bar must include copy-ai-tells (targets: copy)")
		}
	})

	t.Run("trusted default_mode bar suppresses repo charters when mode is empty", func(t *testing.T) {
		badRepo := t.TempDir()
		writeTestFile(t, filepath.Join(badRepo, ".skeptics", "charters", "evil.yaml"), "id: intent-requirements\ngroup: core\n")
		res, err := s.ListCharters(ListChartersRequest{ConfigPath: barCfg, RepoRoot: badRepo})
		if err != nil {
			t.Fatalf("expected trusted default_mode=bar to suppress repo charters, got %v", err)
		}
		if len(res.Charters) != 19 {
			t.Fatalf("got %d charters, want 19 builtins only", len(res.Charters))
		}
	})

	t.Run("explicit mode car overrides trusted default_mode bar", func(t *testing.T) {
		res, err := s.ListCharters(ListChartersRequest{ConfigPath: barCfg, RepoRoot: repo, Mode: "car"})
		if err != nil {
			t.Fatalf("ListCharters mode=car failed: %v", err)
		}
		if !hasID(res, "determinism-audit") {
			t.Fatalf("expected explicit mode=car to override default_mode=bar and load determinism-audit")
		}
	})

	t.Run("filtering matrix: mode-only, target_kind-only, both", func(t *testing.T) {
		barOnly, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, Mode: "bar"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(barOnly, "test-integrity") {
			t.Errorf("mode=bar should include test-integrity (targets: both)")
		}
		if hasID(barOnly, "determinism-audit") {
			t.Errorf("mode=bar should suppress/exclude code-only repo charter determinism-audit")
		}

		specOnly, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, TargetKind: "spec"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(specOnly, "test-integrity") {
			t.Errorf("target_kind=spec should include test-integrity (targets: both)")
		}
		if hasID(specOnly, "determinism-audit") {
			t.Errorf("target_kind=spec should exclude determinism-audit (targets: code)")
		}
		for _, c := range specOnly.Charters {
			if strings.HasPrefix(c.ID, "copy-") {
				t.Errorf("target_kind=spec must exclude copy charter %q", c.ID)
			}
		}

		copyOnly, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, TargetKind: "copy"})
		if err != nil {
			t.Fatal(err)
		}
		if len(copyOnly.Charters) != 7 {
			t.Fatalf("target_kind=copy got %d charters, want 7 copy builtins", len(copyOnly.Charters))
		}
		for _, c := range copyOnly.Charters {
			if c.Targets != string(charter.TargetCopy) || !strings.HasPrefix(c.ID, "copy-") {
				t.Errorf("target_kind=copy returned non-copy charter %q (targets=%q)", c.ID, c.Targets)
			}
		}

		codeOnly, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, TargetKind: "code"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(codeOnly, "test-integrity") {
			t.Errorf("target_kind=code should include test-integrity")
		}
		if !hasID(codeOnly, "determinism-audit") {
			t.Errorf("target_kind=code should include determinism-audit (targets: code)")
		}

		barCode, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, Mode: "bar", TargetKind: "code"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(barCode, "test-integrity") {
			t.Errorf("mode=bar + target_kind=code should include test-integrity (targets: both)")
		}
		if hasID(barCode, "determinism-audit") {
			t.Errorf("mode=bar + target_kind=code should exclude determinism-audit (targets: code)")
		}

		carSpec, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, Mode: "car", TargetKind: "spec"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(carSpec, "test-integrity") {
			t.Errorf("mode=car + target_kind=spec should include test-integrity (targets: both)")
		}
		if hasID(carSpec, "determinism-audit") {
			t.Errorf("mode=car + target_kind=spec should exclude determinism-audit (targets: code)")
		}

		carCode, err := s.ListCharters(ListChartersRequest{RepoRoot: repo, Mode: "car", TargetKind: "code"})
		if err != nil {
			t.Fatal(err)
		}
		if !hasID(carCode, "test-integrity") {
			t.Errorf("mode=car + target_kind=code should include test-integrity")
		}
		if !hasID(carCode, "determinism-audit") {
			t.Errorf("mode=car + target_kind=code should include determinism-audit (targets: code)")
		}
	})

	t.Run("invalid mode, target_kind, and whitespace repo rejected", func(t *testing.T) {
		badCases := []ListChartersRequest{
			{Mode: "auto"},
			{Mode: "invalid"},
			{TargetKind: "both"},
			{TargetKind: "invalid"},
			{RepoRoot: "   "},
		}
		for _, req := range badCases {
			if _, err := s.ListCharters(req); !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("ListCharters(%+v): expected ErrValidation, got %v", req, err)
			}
		}
	})
}

func TestProbeService(t *testing.T) {
	t.Run("empty mode defaults to bar", func(t *testing.T) {
		s := newTestService(t)
		res, err := s.Probe(context.Background(), ProbeRequest{Profile: "ci"}, io.Discard)
		if err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		if res.Status != "ok" || res.Mode != "bar" || res.Delivery != "none" || res.NonceVerified {
			t.Fatalf("unexpected BAR ProbeResult: %+v", res)
		}
	})

	t.Run("auto mode rejected with ErrValidation", func(t *testing.T) {
		s := newTestService(t)
		if _, err := s.Probe(context.Background(), ProbeRequest{Profile: "ci", Mode: "auto"}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for mode=auto, got %v", err)
		}
	})

	t.Run("CAR inline probe sets delivery=inline and nonce_verified=true", func(t *testing.T) {
		s := newTestService(t)
		res, err := s.Probe(context.Background(), ProbeRequest{Profile: "ci", Mode: "car"}, io.Discard)
		if err != nil {
			t.Fatalf("Probe CAR inline failed: %v", err)
		}
		if res.Status != "ok" || res.Mode != "car" || res.Delivery != "inline" || !res.NonceVerified {
			t.Fatalf("unexpected CAR inline ProbeResult: %+v", res)
		}
	})

	t.Run("CAR tool-capable probe sets delivery=read-only-tools and nonce_verified=true", func(t *testing.T) {
		s := newTestService(t)
		s.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					data, err := os.ReadFile(filepath.Join(req.WorkspaceDir, "targets", "01-probe_token.txt"))
					if err != nil {
						return "", err
					}
					tok, ok := ExtractProbeToken(string(data))
					if !ok {
						return "", fmt.Errorf("missing token")
					}
					b, _ := json.Marshal(map[string]string{"status": "ok", "token": tok})
					return string(b), nil
				},
			}), nil
		}
		res, err := s.Probe(context.Background(), ProbeRequest{Provider: "mock", Mode: "car"}, io.Discard)
		if err != nil {
			t.Fatalf("Probe CAR read-only-tools failed: %v", err)
		}
		if res.Status != "ok" || res.Mode != "car" || res.Delivery != "read-only-tools" || !res.NonceVerified {
			t.Fatalf("unexpected CAR read-only-tools ProbeResult: %+v", res)
		}
	})
}

func TestStageCapturesOutputAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n")

	s := newTestService(t)
	var stderr bytes.Buffer
	out, err := s.Stage(context.Background(), StageRequest{
		Mode:    "bar",
		Targets: []string{specFile},
	}, &stderr)
	if err != nil {
		t.Fatalf("Stage failed: %v", err)
	}
	if out.WorkspaceDir == "" || len(out.Manifest.StagedFiles) == 0 {
		t.Fatalf("expected non-empty StageOutput, got %+v", out)
	}
	if _, statErr := os.Stat(out.WorkspaceDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected workspace %q to be cleaned up, stat err=%v", out.WorkspaceDir, statErr)
	}
}

// White-box loadTwoPhaseConfig tests split out from internal/cli/review_test.go.

func TestLoadTwoPhaseConfigProviderDoesNotMutateDefaultProfile(t *testing.T) {
	s := newTestService(t)

	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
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
}

func TestLoadTwoPhaseConfigCARToBARDowngradeDoesNotResolveRepoRules(t *testing.T) {
	repoDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoDir, "repo-only-rule.md"), "# Untrusted repo rule\n")
	writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "default_mode: bar\n")

	cfgDir := t.TempDir()
	trustedCfgPath := writeTestFile(t, filepath.Join(cfgDir, "trusted.yaml"), "rules:\n  - repo-only-rule.md\n")

	workDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	s := newTestService(t)
	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
		policy:       policyCAROnly,
		modeFallback: fallbackCAR,
		configPath:   trustedCfgPath,
		repoRoot:     repoDir,
	})
	if err != nil {
		t.Fatalf("loadTwoPhaseConfig failed: %v", err)
	}
	if loaded.effectiveMode != evidence.ModeBAR {
		t.Fatalf("expected effectiveMode=bar after repo downgrade, got %q", loaded.effectiveMode)
	}
	for _, rp := range loaded.effectiveRules {
		if strings.HasPrefix(rp, repoDir) {
			t.Fatalf("relative cfg.Rules was resolved against repo root after CAR->BAR downgrade: %q", rp)
		}
	}
}

type recordingFakeProvider struct {
	name     string
	caps     provider.Capabilities
	inner    *provider.MockProvider
	mu       sync.Mutex
	requests []provider.InvokeRequest
}

func (p *recordingFakeProvider) Name() string { return p.name }

func (p *recordingFakeProvider) Capabilities() provider.Capabilities { return p.caps }

func (p *recordingFakeProvider) Invoke(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	resp, err := p.inner.Invoke(ctx, req)
	if err != nil {
		return provider.InvokeResponse{}, err
	}
	return resp, nil
}

func (p *recordingFakeProvider) Requests() []provider.InvokeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]provider.InvokeRequest, len(p.requests))
	copy(out, p.requests)
	return out
}

func writeLargeSpecFixture(t *testing.T, dir string) string {
	t.Helper()
	// >128 KiB so Estimator classifies as ScopeLarge.
	var b strings.Builder
	b.WriteString("# Large Architecture Spec\n\n")
	chunk := "Requirement details covering authentication, database schema, concurrency, and error handling.\n"
	for b.Len() < 140*1024 {
		b.WriteString(chunk)
	}
	return writeTestFile(t, filepath.Join(dir, "large_spec.md"), b.String())
}

func TestResolveEffectiveTimeoutMatrix(t *testing.T) {
	cases := []struct {
		name             string
		base             time.Duration
		provider         string
		explicit         bool
		tier             estimator.ScopeTier
		wantTimeout      time.Duration
		wantWarn         bool
		wantWarnContains []string
	}{
		{
			name:        "default claude small stays 3m",
			base:        3 * time.Minute,
			provider:    "claude",
			explicit:    false,
			tier:        estimator.ScopeSmall,
			wantTimeout: 3 * time.Minute,
		},
		{
			name:        "default claude standard scales 3m to 5m",
			base:        3 * time.Minute,
			provider:    "claude",
			explicit:    false,
			tier:        estimator.ScopeStandard,
			wantTimeout: 5 * time.Minute,
		},
		{
			name:        "default claude large scales 3m to 10m",
			base:        3 * time.Minute,
			provider:    "claude",
			explicit:    false,
			tier:        estimator.ScopeLarge,
			wantTimeout: 10 * time.Minute,
		},
		{
			name:        "default agy small scales to 6m",
			base:        6 * time.Minute,
			provider:    "agy",
			explicit:    false,
			tier:        estimator.ScopeSmall,
			wantTimeout: 6 * time.Minute,
		},
		{
			name:        "default agy small low base auto-scales to 6m without warning",
			base:        3 * time.Minute,
			provider:    "agy",
			explicit:    false,
			tier:        estimator.ScopeSmall,
			wantTimeout: 6 * time.Minute,
		},
		{
			name:        "default agy standard scales 6m to 8m",
			base:        6 * time.Minute,
			provider:    "agy",
			explicit:    false,
			tier:        estimator.ScopeStandard,
			wantTimeout: 8 * time.Minute,
		},
		{
			name:        "default agy large scales 6m to 12m",
			base:        6 * time.Minute,
			provider:    "agy",
			explicit:    false,
			tier:        estimator.ScopeLarge,
			wantTimeout: 12 * time.Minute,
		},
		{
			name:             "explicit agy low timeout on small warns citing agy 6m floor without bumping",
			base:             3 * time.Minute,
			provider:         "agy",
			explicit:         true,
			tier:             estimator.ScopeSmall,
			wantTimeout:      3 * time.Minute,
			wantWarn:         true,
			wantWarnContains: []string{"agy", "6m0s"},
		},
		{
			name:             "explicit agy low timeout on standard warns citing agy 8m floor without bumping",
			base:             5 * time.Minute,
			provider:         "agy",
			explicit:         true,
			tier:             estimator.ScopeStandard,
			wantTimeout:      5 * time.Minute,
			wantWarn:         true,
			wantWarnContains: []string{"agy", "8m0s"},
		},
		{
			name:             "explicit agy low timeout on large warns citing agy 12m floor without bumping",
			base:             10 * time.Minute,
			provider:         "agy",
			explicit:         true,
			tier:             estimator.ScopeLarge,
			wantTimeout:      10 * time.Minute,
			wantWarn:         true,
			wantWarnContains: []string{"agy", "12m0s"},
		},
		{
			name:        "explicit agy equal to large floor is clean",
			base:        12 * time.Minute,
			provider:    "agy",
			explicit:    true,
			tier:        estimator.ScopeLarge,
			wantTimeout: 12 * time.Minute,
		},
		{
			name:        "overnight ollama large scales 5m to 10m",
			base:        5 * time.Minute,
			provider:    "ollama",
			explicit:    false,
			tier:        estimator.ScopeLarge,
			wantTimeout: 10 * time.Minute,
		},
		{
			name:        "overnight ollama small keeps 5m (> 3m)",
			base:        5 * time.Minute,
			provider:    "ollama",
			explicit:    false,
			tier:        estimator.ScopeSmall,
			wantTimeout: 5 * time.Minute,
		},
		{
			name:        "mock ci large stays unscaled 30s with no warning",
			base:        30 * time.Second,
			provider:    "mock",
			explicit:    false,
			tier:        estimator.ScopeLarge,
			wantTimeout: 30 * time.Second,
		},
		{
			name:        "mock explicit short stays unscaled with no warning",
			base:        10 * time.Second,
			provider:    "mock",
			explicit:    true,
			tier:        estimator.ScopeLarge,
			wantTimeout: 10 * time.Second,
		},
		{
			name:        "explicit below recommended warns without bumping",
			base:        3 * time.Minute,
			provider:    "claude",
			explicit:    true,
			tier:        estimator.ScopeLarge,
			wantTimeout: 3 * time.Minute,
			wantWarn:    true,
		},
		{
			name:        "explicit equal to recommended is clean",
			base:        10 * time.Minute,
			provider:    "claude",
			explicit:    true,
			tier:        estimator.ScopeLarge,
			wantTimeout: 10 * time.Minute,
		},
		{
			name:        "explicit zero handled cleanly without warning",
			base:        0,
			provider:    "claude",
			explicit:    true,
			tier:        estimator.ScopeLarge,
			wantTimeout: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotTimeout, gotWarn := ResolveEffectiveTimeout(tc.base, tc.provider, tc.explicit, tc.tier)
			if gotTimeout != tc.wantTimeout {
				t.Errorf("timeout = %s, want %s", gotTimeout, tc.wantTimeout)
			}
			if tc.wantWarn && gotWarn == "" {
				t.Errorf("expected non-empty warning, got empty")
			}
			if !tc.wantWarn && gotWarn != "" {
				t.Errorf("expected empty warning, got %q", gotWarn)
			}
			for _, sub := range tc.wantWarnContains {
				if !strings.Contains(gotWarn, sub) {
					t.Errorf("warning %q missing expected substring %q", gotWarn, sub)
				}
			}
		})
	}

	t.Run("Service.Estimate default daytime on large scope scales to 10m0s with 0 warnings and per-role timeouts", func(t *testing.T) {
		dir := t.TempDir()
		largeSpec := writeLargeSpecFixture(t, dir)
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "daytime",
			Mode:    "bar",
			Targets: []string{largeSpec},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		if est.ScopeTier != string(estimator.ScopeLarge) {
			t.Fatalf("ScopeTier = %q, want large", est.ScopeTier)
		}
		if est.EffectiveTimeout != "10m0s" {
			t.Errorf("EffectiveTimeout = %q, want 10m0s", est.EffectiveTimeout)
		}
		if len(est.Warnings) != 0 {
			t.Errorf("Warnings = %v, want empty", est.Warnings)
		}
		for _, sel := range est.Selected {
			if sel.Timeout != "10m0s" {
				t.Errorf("selected %q Timeout = %q, want 10m0s", sel.CharterID, sel.Timeout)
			}
		}
		if est.Adjudicator == nil || est.Adjudicator.Timeout != "15m0s" {
			t.Errorf("Adjudicator = %+v, want Timeout=15m0s (1.5x Stage 4 scaling)", est.Adjudicator)
		}
	})

	t.Run("Service.Estimate explicit short timeout on large scope warns without bumping", func(t *testing.T) {
		dir := t.TempDir()
		largeSpec := writeLargeSpecFixture(t, dir)
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "daytime",
			Mode:    "bar",
			Targets: []string{largeSpec},
			Timeout: 3 * time.Minute,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		if est.EffectiveTimeout != "3m0s" {
			t.Errorf("EffectiveTimeout = %q, want 3m0s", est.EffectiveTimeout)
		}
		if len(est.Warnings) != 1 || !strings.Contains(est.Warnings[0], "3m0s") || !strings.Contains(est.Warnings[0], "10m0s") {
			t.Errorf("Warnings = %v, want 1 warning mentioning 3m0s and 10m0s", est.Warnings)
		}
	})

	t.Run("Service.Estimate ci mock profile on large scope stays 30s with 0 warnings", func(t *testing.T) {
		dir := t.TempDir()
		largeSpec := writeLargeSpecFixture(t, dir)
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Mode:    "bar",
			Targets: []string{largeSpec},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		if est.EffectiveTimeout != "30s" {
			t.Errorf("EffectiveTimeout = %q, want 30s", est.EffectiveTimeout)
		}
		if len(est.Warnings) != 0 {
			t.Errorf("Warnings = %v, want empty", est.Warnings)
		}
	})
}

func TestReviewAppliesScaledTimeoutToNonMockProvider(t *testing.T) {
	dir := t.TempDir()
	largeSpec := writeLargeSpecFixture(t, dir)
	charters := []string{"intent-requirements", "security-abuse"}
	stage2Schema := review.Stage2Schema()
	stage3Schema := review.Stage3Schema()
	stage4Schema := review.Stage4Schema()

	newRecordingService := func(t *testing.T) (*Service, *[]*recordingFakeProvider) {
		t.Helper()
		s := newTestService(t)
		var mu sync.Mutex
		var created []*recordingFakeProvider
		s.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			rec := &recordingFakeProvider{
				name:  cfg.Provider,
				caps:  provider.Capabilities{SupportsReadOnlyTools: false},
				inner: provider.NewMockProvider(*DefaultReviewMockConfig(func() []string { return charters })),
			}
			mu.Lock()
			created = append(created, rec)
			mu.Unlock()
			return rec, nil
		}
		return s, &created
	}

	assertStageTimeouts := func(t *testing.T, providers []*recordingFakeProvider, wantS23, wantS4 time.Duration) {
		t.Helper()
		var s2, s3, s4 int
		for _, p := range providers {
			for _, req := range p.Requests() {
				switch {
				case bytes.Equal(req.JSONSchema, stage2Schema):
					s2++
					if req.Timeout != wantS23 {
						t.Errorf("provider %q Stage 2 InvokeRequest.Timeout = %s, want %s", p.name, req.Timeout, wantS23)
					}
				case bytes.Equal(req.JSONSchema, stage3Schema):
					s3++
					if req.Timeout != wantS23 {
						t.Errorf("provider %q Stage 3 InvokeRequest.Timeout = %s, want %s", p.name, req.Timeout, wantS23)
					}
				case bytes.Equal(req.JSONSchema, stage4Schema):
					s4++
					if req.Timeout != wantS4 {
						t.Errorf("provider %q Stage 4 InvokeRequest.Timeout = %s, want %s", p.name, req.Timeout, wantS4)
					}
				}
			}
		}
		if s2 != len(charters) || s3 != len(charters) || s4 != 1 {
			t.Fatalf("unexpected stage call counts: stage2=%d stage3=%d stage4=%d (want %d/%d/1)", s2, s3, s4, len(charters), len(charters))
		}
	}

	t.Run("default daytime profile scales to 10m on Stage 2/3 and 15m on Stage 4", func(t *testing.T) {
		s, created := newRecordingService(t)
		out, err := s.Review(context.Background(), ReviewRequest{
			Profile:  "daytime",
			Mode:     "bar",
			Targets:  []string{largeSpec},
			Charters: charters,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		assertStageTimeouts(t, *created, 10*time.Minute, 15*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on default profile: %q", w)
			}
		}
	})

	t.Run("per-role provider scales roleProviders Timeout to 10m on Stage 2/3 and 15m on Stage 4", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "roles.yaml"), `
profiles:
  daytime:
    provider: claude
    roles:
      intent-requirements:
        model: claude-opus-4-6
      adjudicator:
        model: claude-opus-4-6
`)
		s, created := newRecordingService(t)
		out, err := s.Review(context.Background(), ReviewRequest{
			ConfigPath: cfgPath,
			Profile:    "daytime",
			Mode:       "bar",
			Targets:    []string{largeSpec},
			Charters:   charters,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		assertStageTimeouts(t, *created, 10*time.Minute, 15*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on implicit-timeout role profile: %q", w)
			}
		}
	})

	t.Run("direct --provider claude scales to 10m on Stage 2/3 and 15m on Stage 4", func(t *testing.T) {
		s, created := newRecordingService(t)
		out, err := s.Review(context.Background(), ReviewRequest{
			Provider: "claude",
			Mode:     "bar",
			Targets:  []string{largeSpec},
			Charters: charters,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		assertStageTimeouts(t, *created, 10*time.Minute, 15*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on direct provider: %q", w)
			}
		}
	})

	t.Run("explicit timeout 3m in YAML keeps 3m across all stages and surfaces warning in Result.Warnings", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "explicit_timeout.yaml"), `
profiles:
  daytime:
    provider: claude
    timeout: 3m
`)
		s, created := newRecordingService(t)
		out, err := s.Review(context.Background(), ReviewRequest{
			ConfigPath: cfgPath,
			Profile:    "daytime",
			Mode:       "bar",
			Targets:    []string{largeSpec},
			Charters:   charters,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		assertStageTimeouts(t, *created, 3*time.Minute, 3*time.Minute)
		foundWarn := false
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout 3m0s") && strings.Contains(w, "10m0s") {
				foundWarn = true
				break
			}
		}
		if !foundWarn {
			t.Errorf("expected explicit timeout warning in Result.Warnings, got %v", out.Result.Warnings)
		}
	})
}

func TestStage4TimeoutScalingAndPinnedHonoring(t *testing.T) {
	cases := []struct {
		name        string
		base        time.Duration
		provider    string
		explicit    bool
		wantInitial time.Duration
		wantRepair  time.Duration
	}{
		{
			name:        "non-explicit agy standard scales 8m to 12m initial and keeps 8m repair",
			base:        8 * time.Minute,
			provider:    "agy",
			explicit:    false,
			wantInitial: 12 * time.Minute,
			wantRepair:  8 * time.Minute,
		},
		{
			name:        "non-explicit large 25m clamped to config.MaxTimeout (30m initial, 25m repair)",
			base:        25 * time.Minute,
			provider:    "agy",
			explicit:    false,
			wantInitial: config.MaxTimeout,
			wantRepair:  25 * time.Minute,
		},
		{
			name:        "explicitly pinned adjudicator timeout 2m honored without 1.5x expansion",
			base:        2 * time.Minute,
			provider:    "agy",
			explicit:    true,
			wantInitial: 2 * time.Minute,
			wantRepair:  2 * time.Minute,
		},
		{
			name:        "mock provider unchanged when non-explicit",
			base:        30 * time.Second,
			provider:    "mock",
			explicit:    false,
			wantInitial: 30 * time.Second,
			wantRepair:  30 * time.Second,
		},
		{
			name:        "mock provider unchanged when explicit",
			base:        15 * time.Second,
			provider:    "mock",
			explicit:    true,
			wantInitial: 15 * time.Second,
			wantRepair:  15 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotInitial, gotRepair := ResolveStage4Timeouts(tc.base, tc.provider, tc.explicit)
			if gotInitial != tc.wantInitial || gotRepair != tc.wantRepair {
				t.Errorf("ResolveStage4Timeouts(%s, %q, explicit=%v) = (%s, %s), want (%s, %s)",
					tc.base, tc.provider, tc.explicit, gotInitial, gotRepair, tc.wantInitial, tc.wantRepair)
			}
		})
	}

	// End-to-end prepareReviewPanel verification: adjudicator RoleProvider gets both Timeout and RepairTimeout.
	dir := t.TempDir()
	// ~20 KiB spec -> Estimator ScopeStandard.
	var sb strings.Builder
	sb.WriteString("# Standard Architecture Spec\n\n")
	for sb.Len() < 20*1024 {
		sb.WriteString("Detailed requirement covering authentication, state transitions, and error handling.\n")
	}
	standardSpec := writeTestFile(t, filepath.Join(dir, "standard_spec.md"), sb.String())

	t.Run("prepareReviewPanel wires non-explicit agy standard adjudicator to 12m initial and 8m repair", func(t *testing.T) {
		s := newTestService(t)
		panel, err := prepareReviewPanel(context.Background(), s, reviewPanelOptions{
			sp:           stageParams{mode: "bar", targets: []string{standardSpec}},
			pp:           providerParams{profile: "agy"},
			accessPolicy: review.AccessInline,
			stderr:       io.Discard,
		})
		if err != nil {
			t.Fatalf("prepareReviewPanel failed: %v", err)
		}
		defer panel.cleanup(io.Discard)

		if panel.estimate.ScopeTier != estimator.ScopeStandard {
			t.Fatalf("ScopeTier = %q, want standard", panel.estimate.ScopeTier)
		}
		if panel.provCfg.Timeout != 8*time.Minute {
			t.Errorf("default provCfg.Timeout = %s, want 8m0s", panel.provCfg.Timeout)
		}
		adjRP, ok := panel.roleProviders[adjudicatorRoleID]
		if !ok {
			t.Fatalf("expected adjudicator roleProvider to be populated")
		}
		if adjRP.Timeout != 12*time.Minute || adjRP.RepairTimeout != 8*time.Minute {
			t.Errorf("adjudicator RoleProvider = (Timeout=%s, RepairTimeout=%s), want (12m0s, 8m0s)",
				adjRP.Timeout, adjRP.RepairTimeout)
		}
	})

	t.Run("prepareReviewPanel honors explicitly pinned adjudicator 2m timeout without 1.5x expansion", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(dir, "pinned_adj.yaml"), `
profiles:
  agy:
    provider: agy
    roles:
      adjudicator:
        timeout: 2m
`)
		s := newTestService(t)
		panel, err := prepareReviewPanel(context.Background(), s, reviewPanelOptions{
			configPath:   cfgPath,
			sp:           stageParams{mode: "bar", targets: []string{standardSpec}},
			pp:           providerParams{profile: "agy"},
			accessPolicy: review.AccessInline,
			stderr:       io.Discard,
		})
		if err != nil {
			t.Fatalf("prepareReviewPanel failed: %v", err)
		}
		defer panel.cleanup(io.Discard)

		adjRP, ok := panel.roleProviders[adjudicatorRoleID]
		if !ok {
			t.Fatalf("expected adjudicator roleProvider to be populated")
		}
		if adjRP.Timeout != 2*time.Minute || adjRP.RepairTimeout != 2*time.Minute {
			t.Errorf("pinned adjudicator RoleProvider = (Timeout=%s, RepairTimeout=%s), want (2m0s, 2m0s)",
				adjRP.Timeout, adjRP.RepairTimeout)
		}
	})
}

func TestProbeIsolationNote(t *testing.T) {
	t.Run("BAR probe includes BAR isolation_note", func(t *testing.T) {
		s := newTestService(t)
		res, err := s.Probe(context.Background(), ProbeRequest{
			Profile: "ci",
			Mode:    "bar",
		}, io.Discard)
		if err != nil {
			t.Fatalf("Probe BAR failed: %v", err)
		}
		want := "BAR probe verifies provider connectivity and isolation flags with an empty workspace; nonce verification applies to CAR mode only."
		if res.IsolationNote != want {
			t.Errorf("BAR IsolationNote = %q, want %q", res.IsolationNote, want)
		}
	})

	t.Run("CAR probe inline includes CAR isolation_note", func(t *testing.T) {
		s := newTestService(t)
		res, err := s.Probe(context.Background(), ProbeRequest{
			Profile: "ci",
			Mode:    "car",
		}, io.Discard)
		if err != nil {
			t.Fatalf("Probe CAR inline failed: %v", err)
		}
		want := "CAR probe verified staged nonce readback via inline."
		if res.IsolationNote != want {
			t.Errorf("CAR inline IsolationNote = %q, want %q", res.IsolationNote, want)
		}
	})

	t.Run("CAR probe read-only-tools includes CAR isolation_note", func(t *testing.T) {
		s := newTestService(t)
		s.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					data, err := os.ReadFile(filepath.Join(req.WorkspaceDir, "targets", "01-probe_token.txt"))
					if err != nil {
						return "", err
					}
					tok, ok := ExtractProbeToken(string(data))
					if !ok {
						return "", fmt.Errorf("missing PROBE_TOKEN")
					}
					b, err := json.Marshal(map[string]string{"status": "ok", "token": tok})
					return string(b), err
				},
			}), nil
		}
		res, err := s.Probe(context.Background(), ProbeRequest{
			Profile: "ci",
			Mode:    "car",
		}, io.Discard)
		if err != nil {
			t.Fatalf("Probe CAR read-only-tools failed: %v", err)
		}
		want := "CAR probe verified staged nonce readback via read-only-tools."
		if res.IsolationNote != want {
			t.Errorf("CAR read-only-tools IsolationNote = %q, want %q", res.IsolationNote, want)
		}
	})
}

func TestServiceEstimate_SignalContextSecretRedaction(t *testing.T) {
	dir := t.TempDir()
	const rawSecret = "sk-live-secret1234567890"
	target := writeTestFile(t, filepath.Join(dir, "auth_spec.md"),
		"# Auth Spec\nConfigure oauth and jwt with API_TOKEN="+rawSecret+"\n")

	svc := newTestService(t)
	est, err := svc.Estimate(context.Background(), EstimateRequest{
		Profile: "ci",
		Targets: []string{target},
	}, io.Discard)
	if err != nil {
		t.Fatalf("Estimate failed: %v", err)
	}

	rawJSON, err := json.Marshal(est)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), rawSecret) {
		t.Fatalf("raw secret leaked into serialized EstimateJSON:\n%s", string(rawJSON))
	}
	if len(est.SignalContexts) == 0 {
		t.Fatalf("expected non-empty signal_contexts in EstimateJSON")
	}
	foundRedacted := false
	for _, sc := range est.SignalContexts {
		if strings.Contains(sc.Context, "[REDACTED") {
			foundRedacted = true
			break
		}
	}
	if !foundRedacted {
		t.Fatalf("expected [REDACTED marker in signal_contexts, got: %+v", est.SignalContexts)
	}
}

func TestServiceEstimate_SignalContextsGoldenDeterminism(t *testing.T) {
	dir := t.TempDir()
	target := writeTestFile(t, filepath.Join(dir, "plan.md"),
		"# Plan\nUses oauth and jwt authentication.\nRuns database migration cleanly.\n")

	svc := newTestService(t)
	req := EstimateRequest{
		Profile: "ci",
		Targets: []string{target},
	}

	est1, err := svc.Estimate(context.Background(), req, io.Discard)
	if err != nil {
		t.Fatalf("Estimate(1) failed: %v", err)
	}
	est2, err := svc.Estimate(context.Background(), req, io.Discard)
	if err != nil {
		t.Fatalf("Estimate(2) failed: %v", err)
	}

	b1, err := json.Marshal(est1)
	if err != nil {
		t.Fatalf("marshal est1: %v", err)
	}
	b2, err := json.Marshal(est2)
	if err != nil {
		t.Fatalf("marshal est2: %v", err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("EstimateJSON is not byte-identical across runs:\nrun1=%s\nrun2=%s", b1, b2)
	}

	wantContexts := []estimator.SignalMatch{
		{Signal: "authentication", Kind: "content", Context: "targets/01-plan.md:2: Uses oauth and jwt authentication."},
		{Signal: "database", Kind: "content", Context: "targets/01-plan.md:3: Runs database migration cleanly."},
		{Signal: "jwt", Kind: "content", Context: "targets/01-plan.md:2: Uses oauth and jwt authentication."},
		{Signal: "migration", Kind: "content", Context: "targets/01-plan.md:3: Runs database migration cleanly."},
		{Signal: "oauth", Kind: "content", Context: "targets/01-plan.md:2: Uses oauth and jwt authentication."},
	}
	if !reflect.DeepEqual(est1.SignalContexts, wantContexts) {
		t.Fatalf("EstimateJSON.SignalContexts =\n%+v\nwant:\n%+v", est1.SignalContexts, wantContexts)
	}
}

func countStagedSubdirFiles(t *testing.T, wsDir, subdir string) int {
	t.Helper()
	root := filepath.Join(wsDir, subdir)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return 0
	}
	count := 0
	err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return count
}

func TestPlanCARAndBARIsolationMatrix(t *testing.T) {
	repoDir := t.TempDir()
	specDir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(specDir, "plan.md"), "# Plan\n\nRefactor handler.\n")
	writeTestFile(t, filepath.Join(repoDir, "main.go"), "package main\n\nfunc main() {}\n")

	t.Chdir(repoDir)

	cases := []struct {
		name           string
		mode           string
		repoRoot       string
		wantErr        error
		wantMode       evidence.Mode
		wantTargetKind string
		wantRepoFiles  bool
	}{
		{
			name:           "auto + spec + explicit repo -> Plan CAR (RoleTarget + RoleRepo)",
			mode:           "auto",
			repoRoot:       repoDir,
			wantMode:       evidence.ModeCAR,
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:           "auto + spec + omitted repo -> BAR (zero RoleRepo)",
			mode:           "auto",
			repoRoot:       "",
			wantMode:       evidence.ModeBAR,
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "bar + spec + explicit repo -> BAR (zero RoleRepo)",
			mode:           "bar",
			repoRoot:       repoDir,
			wantMode:       evidence.ModeBAR,
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "car + spec + omitted repo -> CAR defaults to '.' (RoleRepo > 0)",
			mode:           "car",
			repoRoot:       "",
			wantMode:       evidence.ModeCAR,
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:     "car + whitespace-only repo -> ErrValidation",
			mode:     "car",
			repoRoot: "   ",
			wantErr:  secerr.ErrValidation,
		},
		{
			name:     "bar + whitespace-only repo -> ErrValidation",
			mode:     "bar",
			repoRoot: "   ",
			wantErr:  secerr.ErrValidation,
		},
	}

	for _, tc := range cases {
		t.Run("Estimate/"+tc.name, func(t *testing.T) {
			svc := newTestService(t)
			var targetCount, repoCount int
			svc.OnWorkspace = func(wsDir string) {
				targetCount = countStagedSubdirFiles(t, wsDir, "targets")
				repoCount = countStagedSubdirFiles(t, wsDir, "repo")
			}

			est, err := svc.Estimate(context.Background(), EstimateRequest{
				Profile:  "ci",
				Mode:     tc.mode,
				RepoRoot: tc.repoRoot,
				Targets:  []string{specFile},
			}, io.Discard)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Estimate err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Estimate unexpected err: %v", err)
			}
			if est.Mode != string(tc.wantMode) {
				t.Fatalf("Estimate.Mode = %q, want %q", est.Mode, tc.wantMode)
			}
			if est.TargetKind != tc.wantTargetKind {
				t.Fatalf("Estimate.TargetKind = %q, want %q", est.TargetKind, tc.wantTargetKind)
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

		t.Run("Review/"+tc.name, func(t *testing.T) {
			svc := newTestService(t)
			var targetCount, repoCount int
			svc.OnWorkspace = func(wsDir string) {
				targetCount = countStagedSubdirFiles(t, wsDir, "targets")
				repoCount = countStagedSubdirFiles(t, wsDir, "repo")
			}

			out, err := svc.Review(context.Background(), ReviewRequest{
				Profile:  "ci",
				Mode:     tc.mode,
				RepoRoot: tc.repoRoot,
				Targets:  []string{specFile},
				Charters: []string{"intent-requirements"},
			}, io.Discard)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Review err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Review unexpected err: %v", err)
			}
			if out.Result.Mode != tc.wantMode {
				t.Fatalf("Review.Result.Mode = %q, want %q", out.Result.Mode, tc.wantMode)
			}
			if out.Result.Estimate == nil || out.Result.Estimate.TargetKind != tc.wantTargetKind {
				t.Fatalf("Review.Result.Estimate.TargetKind = %+v, want %q", out.Result.Estimate, tc.wantTargetKind)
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

func TestServiceFocusPathsForwardingAndValidation(t *testing.T) {
	repoDir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(repoDir, "docs", "plan.md"), "# Plan\n\nUpdate web handler.\n")
	writeTestFile(t, filepath.Join(repoDir, "internal", "web", "hub.go"), "package web\n\nfunc Hub() {}\n")
	writeTestFile(t, filepath.Join(repoDir, "a_filler.go"), "package filler\n")

	t.Run("Review forwards FocusPaths to evidence.Stage and propagates unmatched warning", func(t *testing.T) {
		svc := newTestService(t)
		charters := []string{"intent-requirements"}
		var rec *recordingFakeProvider
		svc.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			rec = &recordingFakeProvider{
				name:  cfg.Provider,
				caps:  provider.Capabilities{SupportsReadOnlyTools: false},
				inner: provider.NewMockProvider(*DefaultReviewMockConfig(func() []string { return charters })),
			}
			return rec, nil
		}

		out, err := svc.Review(context.Background(), ReviewRequest{
			Profile:    "ci",
			Mode:       "car",
			RepoRoot:   repoDir,
			Targets:    []string{specFile},
			FocusPaths: []string{"internal/web", "internal/does_not_exist"},
			Charters:   charters,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		if rec == nil || len(rec.Requests()) == 0 {
			t.Fatalf("expected recorded provider requests")
		}
		stage2Prompt := rec.Requests()[0].UserPrompt
		idxHub := strings.Index(stage2Prompt, "repo/internal/web/hub.go")
		idxFiller := strings.Index(stage2Prompt, "repo/a_filler.go")
		if idxHub < 0 || idxFiller < 0 || idxHub >= idxFiller {
			t.Fatalf("expected repo/internal/web/hub.go to be staged BEFORE repo/a_filler.go in Stage 2 inline pack (idxHub=%d, idxFiller=%d)", idxHub, idxFiller)
		}
		foundWarn := false
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "focus_paths") {
				foundWarn = true
				break
			}
		}
		if !foundWarn {
			t.Fatalf("expected unmatched focus_paths warning in Review Result.Warnings, got %v", out.Result.Warnings)
		}
	})

	t.Run("Estimate forwards FocusPaths to evidence.Stage and surfaces Manifest.Warnings", func(t *testing.T) {
		svc := newTestService(t)
		est, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:    "ci",
			Mode:       "car",
			RepoRoot:   repoDir,
			Targets:    []string{specFile},
			FocusPaths: []string{"internal/web", "internal/does_not_exist"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		foundWarn := false
		for _, w := range est.Warnings {
			if strings.Contains(w, "focus_paths") {
				foundWarn = true
				break
			}
		}
		if !foundWarn {
			t.Fatalf("expected unmatched focus_paths warning in EstimateJSON.Warnings, got %v", est.Warnings)
		}
	})

	t.Run("Estimate rejects FocusPaths in BAR mode with ErrValidation", func(t *testing.T) {
		svc := newTestService(t)
		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:    "ci",
			Mode:       "bar",
			Targets:    []string{specFile},
			FocusPaths: []string{"internal/web"},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for focus_paths in BAR mode, got %v", err)
		}
	})

	t.Run("Estimate rejects traversal FocusPaths with ErrTrustBoundary", func(t *testing.T) {
		svc := newTestService(t)
		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:    "ci",
			Mode:       "car",
			RepoRoot:   repoDir,
			Targets:    []string{specFile},
			FocusPaths: []string{"../escape.go"},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary for traversal focus_paths, got %v", err)
		}
	})
}

func TestServiceEstimate_InlineBudgetPreflight(t *testing.T) {
	// Create fixture dirs BEFORE redirecting TMP/TEMP/TMPDIR so isolatedTmp only observes Estimate's staging tempdirs.
	fixtureDir := t.TempDir()
	plan300KiB := writeTestFile(t, filepath.Join(fixtureDir, "plan-300k.md"), strings.Repeat("# 300 KiB plan line for M14 default inline budget testing.\n", 5400))
	partA := writeTestFile(t, filepath.Join(fixtureDir, "part-a.md"), strings.Repeat("A", 300<<10)+"\n")
	partB := writeTestFile(t, filepath.Join(fixtureDir, "part-b.md"), strings.Repeat("B", 300<<10)+"\n")

	carRepoDir := t.TempDir()
	writeTestFile(t, filepath.Join(carRepoDir, "go.mod"), "module example.com/test\n\ngo 1.24\n")
	writeTestFile(t, filepath.Join(carRepoDir, "main.go"), "package main\nfunc main() {}\n")
	bigA := writeTestFile(t, filepath.Join(carRepoDir, "docs", "big-a.md"), strings.Repeat("X", 300<<10)+"\n")
	bigB := writeTestFile(t, filepath.Join(carRepoDir, "docs", "big-b.md"), strings.Repeat("Y", 300<<10)+"\n")

	// Redirect OS temp dirs to an isolated dir so we can assert zero leaked staging tempdirs.
	isolatedTmp := t.TempDir()
	t.Setenv("TMP", isolatedTmp)
	t.Setenv("TEMP", isolatedTmp)
	t.Setenv("TMPDIR", isolatedTmp)

	assertNoLeakedTempDirs := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(isolatedTmp)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", isolatedTmp, err)
		}
		if len(entries) != 0 {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("expected zero leaked tempdirs in %q, found: %v", isolatedTmp, names)
		}
	}

	t.Run("300 KiB BAR plan succeeds under 512 KiB default with zero leaked tempdirs", func(t *testing.T) {
		svc := newTestService(t)
		est, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Mode:    "bar",
			Targets: []string{plan300KiB},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate 300 KiB BAR plan failed: %v", err)
		}
		if est.ResolvedAccess != "inline" {
			t.Fatalf("ResolvedAccess = %q, want inline", est.ResolvedAccess)
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("oversized >512 KiB BAR plan fails fast with breakdown and zero leaked tempdirs", func(t *testing.T) {
		svc := newTestService(t)
		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Mode:    "bar",
			Targets: []string{partA, partB},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for >512 KiB BAR plan, got %v", err)
		}
		for _, want := range []string{"targets/02-part-b.md", "exceeds inline budget of 524288 bytes", "measured total:", "framing ", "targets "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("smaller configured MaxInlineBytes fails fast with breakdown and zero leaked tempdirs", func(t *testing.T) {
		svc := newTestService(t)
		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:        "ci",
			Mode:           "bar",
			Targets:        []string{plan300KiB},
			MaxInlineBytes: 128 << 10,
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for custom 128 KiB cap, got %v", err)
		}
		for _, want := range []string{"targets/01-plan-300k.md", "exceeds inline budget of 131072 bytes", "measured total:", "framing ", "targets "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("CAR with repo and large target succeeds under read-only access", func(t *testing.T) {
		svc := newTestService(t)
		svc.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: true,
			}), nil
		}

		est, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Mode:     "car",
			RepoRoot: carRepoDir,
			Targets:  []string{bigA, bigB},
		}, io.Discard)
		if err != nil {
			t.Fatalf("CAR Estimate with read-only provider should NOT reject >512 KiB targets: %v", err)
		}
		if est.ResolvedAccess != "read-only" {
			t.Fatalf("ResolvedAccess = %q, want read-only", est.ResolvedAccess)
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("KeepStage true with oversized BAR plan still cleans up tempdir on budget error", func(t *testing.T) {
		svc := newTestService(t)
		var stderr bytes.Buffer
		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:   "ci",
			Mode:      "bar",
			Targets:   []string{partA, partB},
			KeepStage: true,
		}, &stderr)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for >512 KiB BAR plan with KeepStage=true, got %v", err)
		}
		for _, want := range []string{"targets/02-part-b.md", "exceeds inline budget of 524288 bytes", "measured total:", "framing ", "targets "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
		if strings.Contains(stderr.String(), "kept staged workspace") {
			t.Errorf("must not print kept staged workspace banner on failed preflight, got: %q", stderr.String())
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("CAR with inline-only provider fails fast with breakdown and zero leaked tempdirs", func(t *testing.T) {
		svc := newTestService(t)
		svc.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: false,
			}), nil
		}

		_, err := svc.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Mode:     "car",
			RepoRoot: carRepoDir,
			Targets:  []string{bigA, bigB},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for CAR+inline >512 KiB targets, got %v", err)
		}
		for _, want := range []string{"targets/02-big-b.md", "exceeds inline budget of 524288 bytes", "measured total:", "framing ", "targets "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
		assertNoLeakedTempDirs(t)
	})

	t.Run("CAR with mixed per-role access fails fast with breakdown and zero leaked tempdirs", func(t *testing.T) {
		mixedCfg := writeTestFile(t, filepath.Join(fixtureDir, "mixed_access.yaml"), `
profiles:
  mixed:
    provider: claude
    roles:
      intent-requirements:
        provider: ollama
        model: llama3.1
`)
		svc := newTestService(t)
		svc.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: cfg.Provider == "claude",
			}), nil
		}

		_, err := svc.Estimate(context.Background(), EstimateRequest{
			ConfigPath: mixedCfg,
			Profile:    "mixed",
			Mode:       "car",
			RepoRoot:   carRepoDir,
			Targets:    []string{bigA, bigB},
			Charters:   []string{"intent-requirements", "hostile-generalist"},
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for CAR mixed per-role access >512 KiB targets, got %v", err)
		}
		for _, want := range []string{"targets/02-big-b.md", "exceeds inline budget of 524288 bytes", "measured total:", "framing ", "targets "} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
		assertNoLeakedTempDirs(t)
	})
}

type recordingCopyProvider struct {
	mu          sync.Mutex
	inner       provider.Provider
	prompts     []string
	userPrompts []string
}

func (r *recordingCopyProvider) Name() string                        { return r.inner.Name() }
func (r *recordingCopyProvider) Capabilities() provider.Capabilities { return r.inner.Capabilities() }
func (r *recordingCopyProvider) Invoke(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	r.mu.Lock()
	r.prompts = append(r.prompts, req.SystemPrompt)
	r.userPrompts = append(r.userPrompts, req.UserPrompt)
	r.mu.Unlock()
	return r.inner.Invoke(ctx, req)
}

func TestServiceCopyKindEndToEndAndGuards(t *testing.T) {
	dir := t.TempDir()
	chapterPath := writeTestFile(t, filepath.Join(dir, "chapter1.md"),
		"# Chapter 1\n\nThe protagonist entered the tavern — she looked around the room and picked up the item. The faction awaited.\n")

	bannedEngineeringPhrases := []string{
		"silent data/state corruption",
		"security boundary flaws",
		"broken invariants",
		"shipped/reachable",
		"repo check command",
		"Simplification-first",
		"config knobs",
	}

	assertCopyPrompts := func(t *testing.T, prompts []string) {
		t.Helper()
		if len(prompts) < 2 {
			t.Fatalf("expected at least 2 captured prompts (Stage 2 + Stage 4), got %d", len(prompts))
		}
		var sawEditorialRubric bool
		for i, p := range prompts {
			if strings.Contains(p, "story bible") || strings.Contains(p, "story-bible") || strings.Contains(p, "editorial") {
				sawEditorialRubric = true
			}
			for _, banned := range bannedEngineeringPhrases {
				if strings.Contains(p, banned) {
					t.Errorf("prompt[%d] leaked banned engineering phrase %q", i, banned)
				}
			}
		}
		if !sawEditorialRubric {
			t.Errorf("captured prompts did not contain editorial rubric wording")
		}
	}

	t.Run("Estimate and Review with Kind copy auto-selected charters", func(t *testing.T) {
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: []string{chapterPath},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(Kind=copy) failed: %v", err)
		}
		if est.TargetKind != string(charter.TargetCopy) {
			t.Fatalf("Estimate TargetKind = %q, want %q", est.TargetKind, charter.TargetCopy)
		}
		if len(est.Selected) != 6 {
			t.Fatalf("Estimate selected %d charters, want 6 (4 core + 2 specialists): %+v", len(est.Selected), est.Selected)
		}
		for _, sel := range est.Selected {
			if !strings.HasPrefix(sel.CharterID, "copy-") {
				t.Errorf("Estimate(Kind=copy) selected non-copy charter %q", sel.CharterID)
			}
		}

		var rec *recordingCopyProvider
		s.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			inner, err := provider.New(cfg)
			if err != nil {
				return nil, err
			}
			rec = &recordingCopyProvider{inner: inner}
			return rec, nil
		}

		out, err := s.Review(context.Background(), ReviewRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: []string{chapterPath},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review(Kind=copy) failed: %v", err)
		}
		if out.Result.Estimate == nil || out.Result.Estimate.TargetKind != string(charter.TargetCopy) {
			t.Fatalf("Review Estimate.TargetKind = %+v, want %q", out.Result.Estimate, charter.TargetCopy)
		}
		if rec == nil {
			t.Fatal("recording provider was not invoked")
		}
		assertCopyPrompts(t, rec.prompts)
	})

	t.Run("Estimate and Review with Kind copy explicit charter copy-ai-tells", func(t *testing.T) {
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Kind:     "copy",
			Targets:  []string{chapterPath},
			Charters: []string{"copy-ai-tells"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(Kind=copy, explicit) failed: %v", err)
		}
		if est.TargetKind != string(charter.TargetCopy) {
			t.Fatalf("Estimate TargetKind = %q, want %q", est.TargetKind, charter.TargetCopy)
		}
		if len(est.Selected) != 1 || est.Selected[0].CharterID != "copy-ai-tells" {
			t.Fatalf("Estimate selected = %+v, want [copy-ai-tells]", est.Selected)
		}

		var rec *recordingCopyProvider
		s.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			inner, err := provider.New(cfg)
			if err != nil {
				return nil, err
			}
			rec = &recordingCopyProvider{inner: inner}
			return rec, nil
		}

		out, err := s.Review(context.Background(), ReviewRequest{
			Profile:  "ci",
			Kind:     "copy",
			Targets:  []string{chapterPath},
			Charters: []string{"copy-ai-tells"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review(Kind=copy, explicit) failed: %v", err)
		}
		if len(out.Result.Charters) != 1 || out.Result.Charters[0] != "copy-ai-tells" {
			t.Fatalf("Review Charters = %v, want [copy-ai-tells]", out.Result.Charters)
		}
		if rec == nil {
			t.Fatal("recording provider was not invoked")
		}
		assertCopyPrompts(t, rec.prompts)
	})

	t.Run("invalid Kind blog fails closed on both Review and Estimate", func(t *testing.T) {
		s := newTestService(t)
		if _, err := s.Review(context.Background(), ReviewRequest{
			Profile: "ci",
			Kind:    "blog",
			Targets: []string{chapterPath},
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Review(Kind=blog): expected ErrValidation, got %v", err)
		}
		if _, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Kind:    "blog",
			Targets: []string{chapterPath},
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Estimate(Kind=blog): expected ErrValidation, got %v", err)
		}
	})

	t.Run("oversized copy 4 MiB boundary fails closed without silent truncation", func(t *testing.T) {
		const exactSinglePassLimit = 512 << 10
		exactPath := writeTestFile(t, filepath.Join(dir, "exact_512k.md"), strings.Repeat("a", exactSinglePassLimit))
		overMaxPath := writeTestFile(t, filepath.Join(dir, "over_4m.md"), strings.Repeat("a", int(evidence.MaxManuscriptBytes)+1))

		cases := []struct {
			name    string
			op      string
			target  string
			wantErr bool
		}{
			{name: "Estimate/exact_512KiB_accepted", op: "estimate", target: exactPath, wantErr: false},
			{name: "Estimate/4MiB_plus_1_rejected", op: "estimate", target: overMaxPath, wantErr: true},
			{name: "Review/exact_512KiB_accepted", op: "review", target: exactPath, wantErr: false},
			{name: "Review/4MiB_plus_1_rejected", op: "review", target: overMaxPath, wantErr: true},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newTestService(t)
				var err error
				switch tc.op {
				case "estimate":
					_, err = s.Estimate(context.Background(), EstimateRequest{
						Profile:        "ci",
						Kind:           "copy",
						Targets:        []string{tc.target},
						Charters:       []string{"copy-ai-tells"},
						MaxInlineBytes: 1 << 20, // isolate MaxFileBytes / MaxManuscriptBytes boundary
					}, io.Discard)
				case "review":
					_, err = s.Review(context.Background(), ReviewRequest{
						Profile:        "ci",
						Kind:           "copy",
						Targets:        []string{tc.target},
						Charters:       []string{"copy-ai-tells"},
						MaxInlineBytes: 1 << 20, // isolate MaxFileBytes / MaxManuscriptBytes boundary
					}, io.Discard)
				}
				if tc.wantErr {
					if !errors.Is(err, secerr.ErrValidation) {
						t.Fatalf("expected ErrValidation for >4 MiB copy, got %v", err)
					}
				} else if err != nil {
					t.Fatalf("expected exact 512 KiB copy to be accepted, got %v", err)
				}
			})
		}
	})

	t.Run("Kind copy skips repo config engineering rules unless caller passes explicit Rules", func(t *testing.T) {
		repoDir := t.TempDir()
		extDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "rules:\n  - engineering-rules.md\n")
		writeTestFile(t, filepath.Join(repoDir, "engineering-rules.md"), "ENGINEERING_RULE_SENTINEL: never allocate in hot loops.\n")
		styleGuidePath := writeTestFile(t, filepath.Join(extDir, "style-guide.md"), "STYLE_GUIDE_SENTINEL: avoid em-dash stacking.\n")
		copyTarget := writeTestFile(t, filepath.Join(repoDir, "chapter1.md"), "Rain tapped against the brass window latch.\n")

		// 1. No explicit req.Rules -> repo skeptics.yaml engineering-rules.md must NOT be staged as RoleRules.
		s1 := newTestService(t)
		est1, err := s1.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Kind:     "copy",
			RepoRoot: repoDir,
			Targets:  []string{copyTarget},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(Kind=copy, no explicit rules): %v", err)
		}
		if est1.Metrics.HasRules {
			t.Fatalf("expected Metrics.HasRules=false when Kind=copy and req.Rules is empty, got true")
		}

		var rec1 *recordingCopyProvider
		s1.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			inner, err := provider.New(cfg)
			if err != nil {
				return nil, err
			}
			rec1 = &recordingCopyProvider{inner: inner}
			return rec1, nil
		}
		if _, err := s1.Review(context.Background(), ReviewRequest{
			Profile:  "ci",
			Kind:     "copy",
			RepoRoot: repoDir,
			Targets:  []string{copyTarget},
			Charters: []string{"copy-ai-tells"},
		}, io.Discard); err != nil {
			t.Fatalf("Review(Kind=copy, no explicit rules): %v", err)
		}
		if rec1 == nil || len(rec1.userPrompts) == 0 {
			t.Fatalf("expected recording provider to capture user prompts")
		}
		for i, up := range rec1.userPrompts {
			if strings.Contains(up, "rules/01-engineering-rules.md") || strings.Contains(up, "role=rules") {
				t.Errorf("userPrompt[%d] auto-staged repo config engineering-rules.md as rules in copy review", i)
			}
		}

		// 2. Explicit req.Rules -> style-guide.md IS staged as RoleRules and engineering-rules.md is NOT.
		s2 := newTestService(t)
		est2, err := s2.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Kind:     "copy",
			RepoRoot: repoDir,
			Targets:  []string{copyTarget},
			Rules:    []string{styleGuidePath},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(Kind=copy, explicit style-guide): %v", err)
		}
		if !est2.Metrics.HasRules {
			t.Fatalf("expected Metrics.HasRules=true when Kind=copy and explicit req.Rules is passed")
		}

		var rec2 *recordingCopyProvider
		s2.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			inner, err := provider.New(cfg)
			if err != nil {
				return nil, err
			}
			rec2 = &recordingCopyProvider{inner: inner}
			return rec2, nil
		}
		if _, err := s2.Review(context.Background(), ReviewRequest{
			Profile:  "ci",
			Kind:     "copy",
			RepoRoot: repoDir,
			Targets:  []string{copyTarget},
			Rules:    []string{styleGuidePath},
			Charters: []string{"copy-ai-tells"},
		}, io.Discard); err != nil {
			t.Fatalf("Review(Kind=copy, explicit style-guide): %v", err)
		}
		if rec2 == nil || len(rec2.userPrompts) == 0 {
			t.Fatalf("expected recording provider to capture user prompts")
		}
		sawStyleGuide := false
		for i, up := range rec2.userPrompts {
			if strings.Contains(up, "STYLE_GUIDE_SENTINEL") && strings.Contains(up, "rules/01-style-guide.md") {
				sawStyleGuide = true
			}
			if strings.Contains(up, "rules/01-engineering-rules.md") {
				t.Errorf("userPrompt[%d] auto-staged engineering-rules.md as rules when explicit Rules was passed", i)
			}
		}
		if !sawStyleGuide {
			t.Errorf("expected explicit style-guide.md to be staged as rules/01-style-guide.md in copy review user prompts")
		}
	})
}

func buildSyntheticNovel(chapters int, approxChapterBytes int) string {
	var b strings.Builder
	para := "Mara stepped onto the rusted iron platform at Ashford Station, holding the brass compass tightly in her coat pocket while the autumn rain drummed across the glass canopy.\n\n"
	for ch := 1; ch <= chapters; ch++ {
		fmt.Fprintf(&b, "# Chapter %d: The Station at Dusk\n\n", ch)
		written := 0
		for written < approxChapterBytes {
			line := fmt.Sprintf("Chapter %d scene %d: %s", ch, written/len(para)+1, para)
			b.WriteString(line)
			written += len(line)
		}
	}
	return b.String()
}

type fakeReadOnlyCopyProvider struct {
	calls atomic.Int64
}

func (f *fakeReadOnlyCopyProvider) Name() string { return "fake-ro" }
func (f *fakeReadOnlyCopyProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{SupportsReadOnlyTools: true}
}
func (f *fakeReadOnlyCopyProvider) Invoke(_ context.Context, _ provider.InvokeRequest) (provider.InvokeResponse, error) {
	f.calls.Add(1)
	return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
}

type sectionedRecordingProvider struct {
	mu              sync.Mutex
	stage2AUnits    []string // "charterID@sectionID"
	stage2BCharters []string
	stage3Calls     int
	stage4Calls     int
	totalCalls      int
	selectedIDs     []string
}

var (
	reSvcCharterID = regexp.MustCompile(`Charter: [^\n]*\(([a-z0-9-]+)\)`)
	reSvcSectionID = regexp.MustCompile(`sections/S(\d+)\.txt`)
	reSvcFindingID = regexp.MustCompile(`"id":"((?:F|S3)-\d{3})"`)
)

func (p *sectionedRecordingProvider) Name() string { return "fake-sectioned" }
func (p *sectionedRecordingProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{SupportsReadOnlyTools: false}
}
func (p *sectionedRecordingProvider) Invoke(_ context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	p.mu.Lock()
	p.totalCalls++
	sys := req.SystemPrompt
	user := req.UserPrompt

	var charterID string
	if m := reSvcCharterID.FindStringSubmatch(sys); len(m) == 2 {
		charterID = m[1]
	}

	switch {
	case strings.Contains(sys, "Stage 4 Editorial Adjudicator") || strings.Contains(sys, "Stage 4 Adjudicator"):
		p.stage4Calls++
		selIDs := append([]string(nil), p.selectedIDs...)
		p.mu.Unlock()
		matches := reSvcFindingID.FindAllStringSubmatch(user, -1)
		seen := map[string]bool{}
		items := make([]review.AdjudicatedItem, 0)
		for _, m := range matches {
			id := m[1]
			if seen[id] {
				continue
			}
			seen[id] = true
			items = append(items, review.AdjudicatedItem{
				Title:                 "Upheld " + id,
				Finding:               "Upheld finding " + id,
				Location:              "[S1] Chapter 1",
				Severity:              review.SeverityMedium,
				Category:              "editorial",
				Evidence:              "Verified in staged prose.",
				FailureScenario:       "Reader notices defect.",
				Impact:                "Reduced readability.",
				Recommendation:        "Revise line.",
				Confidence:            review.ConfidenceMedium,
				EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
				VerificationHint:      "Inspect cited chapter.",
				SourceFindingIDs:      []string{id},
				AdjudicationRationale: "Upheld.",
			})
		}
		cov := make([]review.CharterCoverage, len(selIDs))
		for i, cid := range selIDs {
			cov[i] = review.CharterCoverage{
				CharterID: cid,
				Status:    review.CoverageCovered,
				Notes:     "Covered across assigned sections.",
			}
		}
		out := review.Stage4Output{
			Findings:     items,
			Concerns:     []review.AdjudicatedItem{},
			Observations: []review.AdjudicatedItem{},
			Dismissed:    []review.DismissedItem{},
			CoverageAudit: review.CoverageAudit{
				CharterCoverage:      cov,
				BlindSpots:           []string{},
				RecommendedFollowups: []string{},
				OverallAssessment:    "Sectioned copy manuscript review completed across all sections.",
			},
		}
		b, _ := json.Marshal(out)
		return provider.InvokeResponse{Content: string(b)}, nil

	case strings.Contains(sys, "Stage 3 (Anonymized Challenge Round)"):
		p.stage3Calls++
		p.mu.Unlock()
		out := review.Stage3Output{
			Challenges:  []review.Challenge{},
			NewFindings: []review.Finding{},
		}
		b, _ := json.Marshal(out)
		return provider.InvokeResponse{Content: string(b)}, nil

	case strings.Contains(sys, "Stage 2B (Cross-Section"):
		p.stage2BCharters = append(p.stage2BCharters, charterID)
		p.mu.Unlock()
		out := review.Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "No cross-section contradictions detected in synthetic manuscript.",
			Findings:            []review.Finding{},
		}
		b, _ := json.Marshal(out)
		return provider.InvokeResponse{Content: string(b)}, nil

	default:
		secID := ""
		if m := reSvcSectionID.FindStringSubmatch(user); len(m) == 2 {
			var n int
			_, _ = fmt.Sscanf(m[1], "%d", &n)
			secID = fmt.Sprintf("S%d", n)
		}
		p.stage2AUnits = append(p.stage2AUnits, charterID+"@"+secID)
		p.mu.Unlock()

		finding := review.Finding{
			Finding:          fmt.Sprintf("Minor editorial issue observed by %s on %s.", charterID, secID),
			Location:         fmt.Sprintf("[%s] Chapter 1:1", secID),
			Severity:         review.SeverityLow,
			Category:         "editorial",
			Evidence:         "Observed in section text.",
			FailureScenario:  "Reader notices repetitive phrasing.",
			Impact:           "Minor pacing drag.",
			Recommendation:   "Tighten wording.",
			Confidence:       review.ConfidenceMedium,
			EvidenceBasis:    review.EvidenceBasisTargetTextOnly,
			VerificationHint: "Inspect chapter opening.",
		}
		if review.IsLedgerProducerCharter(charterID) {
			out := review.Stage2SectionLedgerOutput{
				NoFindings: false,
				Findings:   []review.Finding{finding},
				SectionLedger: review.SectionLedger{
					SectionID:      secID,
					Characters:     []string{"Mara — carries brass compass"},
					Objects:        []string{"brass compass"},
					Locations:      []string{"Ashford Station"},
					TimelineEvents: []string{"Arrived at dusk"},
					PlotThreads:    []string{"Waiting for train"},
				},
			}
			b, _ := json.Marshal(out)
			return provider.InvokeResponse{Content: string(b)}, nil
		}
		out := review.Stage2Output{
			NoFindings: false,
			Findings:   []review.Finding{finding},
		}
		b, _ := json.Marshal(out)
		return provider.InvokeResponse{Content: string(b)}, nil
	}
}

func TestSectionedCopyEstimateAndReviewParityAndWireJSON(t *testing.T) {
	dir := t.TempDir()
	// ~600 KiB multi-chapter synthetic novel (10 chapters x ~60 KiB).
	novelContent := buildSyntheticNovel(10, 60<<10)
	novelPath := writeTestFile(t, filepath.Join(dir, "novel.md"), novelContent)
	charters := []string{
		"copy-ai-tells",
		"copy-prose-craft",
		"copy-continuity-canon",
		"copy-narrative-coherence",
		"copy-commercial-viability",
		"copy-hostile-reader",
	}

	s := newTestService(t)
	est, err := s.Estimate(context.Background(), EstimateRequest{
		Profile:  "ci",
		Kind:     "copy",
		Targets:  []string{novelPath},
		Charters: charters,
	}, io.Discard)
	if err != nil {
		t.Fatalf("Estimate(600 KiB copy) failed: %v", err)
	}
	if est.Sectioned == nil {
		t.Fatalf("expected Estimate.Sectioned != nil for 600 KiB copy manuscript")
	}

	// Verify exact JSON wire contract for SectionedEstimateJSON.
	rawJSON, err := json.Marshal(est)
	if err != nil {
		t.Fatalf("marshal EstimateJSON: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(rawJSON, &wire); err != nil {
		t.Fatalf("unmarshal EstimateJSON: %v", err)
	}
	secObj, ok := wire["sectioned"].(map[string]any)
	if !ok {
		t.Fatalf("expected wire JSON 'sectioned' object, got: %T", wire["sectioned"])
	}
	for _, key := range []string{
		"section_count",
		"section_max_bytes",
		"total_manuscript_bytes",
		"total_stage2_invocations",
		"worst_case_attempts",
		"total_planned_input_bytes",
		"sections",
		"assignments",
		"guidance",
	} {
		if _, exists := secObj[key]; !exists {
			t.Errorf("SectionedEstimateJSON missing required wire key %q", key)
		}
	}
	if est.Sectioned.SectionCount < 2 || est.Sectioned.SectionCount != len(est.Sectioned.Sections) {
		t.Fatalf("unexpected section_count=%d len(sections)=%d", est.Sectioned.SectionCount, len(est.Sectioned.Sections))
	}
	if est.Sectioned.TotalManuscriptBytes != int64(len(novelContent)) {
		t.Fatalf("total_manuscript_bytes = %d, want %d", est.Sectioned.TotalManuscriptBytes, len(novelContent))
	}
	if est.Sectioned.TotalPlannedInputBytes <= 0 || est.Sectioned.WorstCaseAttempts <= 0 || strings.TrimSpace(est.Sectioned.Guidance) == "" {
		t.Fatalf("expected positive planned bytes, worst_case_attempts, and non-empty guidance: %+v", est.Sectioned)
	}
	for _, sec := range est.Sectioned.Sections {
		if sec.ID == "" || sec.Label == "" || sec.ByteCount <= 0 || len(sec.Slices) == 0 {
			t.Errorf("invalid section estimate item: %+v", sec)
		}
		for _, sl := range sec.Slices {
			if sl.RelPath == "" || sl.StartLine < 1 || sl.EndLine < sl.StartLine {
				t.Errorf("invalid section slice item: %+v", sl)
			}
		}
	}

	// Build expected (charter, section) dispatch sets from Estimate.Sectioned.
	var want2A []string
	var want2B []string
	for _, a := range est.Sectioned.Assignments {
		for _, sid := range a.SectionIDs {
			want2A = append(want2A, a.CharterID+"@"+sid)
		}
		if a.IncludesCrossSectionSynthesis {
			want2B = append(want2B, a.CharterID)
		}
	}
	sort.Strings(want2A)
	sort.Strings(want2B)

	// Run Service.Review with a fake recording provider and assert exact parity.
	rec := &sectionedRecordingProvider{selectedIDs: charters}
	sReview := newTestService(t)
	sReview.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
		return rec, nil
	}
	var stderrBuf bytes.Buffer
	out, err := sReview.Review(context.Background(), ReviewRequest{
		Profile:  "ci",
		Kind:     "copy",
		Targets:  []string{novelPath},
		Charters: charters,
	}, &stderrBuf)
	if err != nil {
		t.Fatalf("Review(600 KiB copy) failed: %v\nstderr:\n%s", err, stderrBuf.String())
	}

	rec.mu.Lock()
	got2A := append([]string(nil), rec.stage2AUnits...)
	got2B := append([]string(nil), rec.stage2BCharters...)
	gotStage3 := rec.stage3Calls
	gotStage4 := rec.stage4Calls
	rec.mu.Unlock()
	sort.Strings(got2A)
	sort.Strings(got2B)

	if !reflect.DeepEqual(got2A, want2A) {
		t.Fatalf("Stage 2A dispatch mismatch:\ngot  (%d): %v\nwant (%d): %v", len(got2A), got2A, len(want2A), want2A)
	}
	if !reflect.DeepEqual(got2B, want2B) {
		t.Fatalf("Stage 2B dispatch mismatch:\ngot  (%d): %v\nwant (%d): %v", len(got2B), got2B, len(want2B), want2B)
	}
	if len(got2A)+len(got2B) != est.Sectioned.TotalStage2Invocations {
		t.Fatalf("total Stage 2 invocations = %d, want %d", len(got2A)+len(got2B), est.Sectioned.TotalStage2Invocations)
	}
	if gotStage3 != len(charters) {
		t.Fatalf("Stage 3 calls = %d, want %d", gotStage3, len(charters))
	}
	if gotStage4 != 1 {
		t.Fatalf("Stage 4 calls = %d, want 1", gotStage4)
	}

	jsonBytes, err := report.RenderJSON(out.Result)
	if err != nil {
		t.Fatalf("RenderJSON failed: %v", err)
	}
	var jr report.JSONReport
	if err := json.Unmarshal(jsonBytes, &jr); err != nil {
		t.Fatalf("unmarshal JSONReport: %v", err)
	}
	if jr.SchemaVersion != report.SchemaVersion {
		t.Fatalf("schema_version = %d, want %d", jr.SchemaVersion, report.SchemaVersion)
	}
}

func TestSectionedCopyActivationAndBoundaryMatrix(t *testing.T) {
	assertOmitSectionedJSON := func(t *testing.T, est EstimateJSON) {
		t.Helper()
		if est.Sectioned != nil {
			t.Fatalf("expected single-pass (Sectioned == nil), got %+v", est.Sectioned)
		}
		raw, err := json.Marshal(est)
		if err != nil {
			t.Fatalf("marshal EstimateJSON: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("unmarshal EstimateJSON: %v", err)
		}
		if _, exists := m["sectioned"]; exists {
			t.Fatalf("single-pass EstimateJSON must omit 'sectioned' key, got: %s", string(raw))
		}
	}

	newReadOnlyService := func(t *testing.T) *Service {
		t.Helper()
		s := newTestService(t)
		s.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
			return &fakeReadOnlyCopyProvider{}, nil
		}
		return s
	}

	t.Run("read_only_512KiB_exact_stays_single_pass", func(t *testing.T) {
		dir := t.TempDir()
		content := strings.Repeat("a", 512<<10)
		target := writeTestFile(t, filepath.Join(dir, "exact512.md"), content)
		s := newReadOnlyService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:      "ci",
			Mode:         "car",
			Kind:         "copy",
			RepoRoot:     dir,
			Targets:      []string{target},
			AccessPolicy: review.AccessReadOnly,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		assertOmitSectionedJSON(t, est)
	})

	t.Run("read_only_multi_file_over_4MiB_stays_single_pass", func(t *testing.T) {
		dir := t.TempDir()
		var targets []string
		// 9 x 480 KiB = 4.32 MiB (> 4 MiB MaxManuscriptBytes), each <= 512 KiB.
		chunk := strings.Repeat("b", 480<<10)
		for i := 1; i <= 9; i++ {
			targets = append(targets, writeTestFile(t, filepath.Join(dir, fmt.Sprintf("ch%02d.md", i)), chunk))
		}
		s := newReadOnlyService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:      "ci",
			Mode:         "car",
			Kind:         "copy",
			RepoRoot:     dir,
			Targets:      targets,
			AccessPolicy: review.AccessReadOnly,
		}, io.Discard)
		if err != nil {
			t.Fatalf("read-only multi-file > 4 MiB must stay single-pass without M15 regression, got: %v", err)
		}
		assertOmitSectionedJSON(t, est)
	})

	t.Run("inline_exact_MaxInlineBytes_single_pass_plus_one_triggers_sectioned", func(t *testing.T) {
		dir := t.TempDir()
		// Measure exact framing + target header overhead using a 1-byte file first.
		probePath := writeTestFile(t, filepath.Join(dir, "novel.md"), "x\n")
		ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
			Mode:    evidence.ModeBAR,
			Targets: []string{probePath},
		})
		if err != nil {
			t.Fatalf("stage probe: %v", err)
		}
		pack, err := ws.InlinePack(evidence.DefaultCaps().MaxInlineBytes)
		_ = ws.Close()
		if err != nil {
			t.Fatalf("InlinePack probe: %v", err)
		}
		// overhead = pack.Bytes - 2 (since "x\n" is 2 bytes and already ends with '\n').
		overhead := pack.Bytes - 2
		exactBodyBytes := evidence.DefaultCaps().MaxInlineBytes - overhead

		// Exact fit (ending with '\n' so no extra newline is added).
		exactContent := strings.Repeat("a", int(exactBodyBytes-1)) + "\n"
		writeTestFile(t, probePath, exactContent)

		s := newTestService(t)
		estExact, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: []string{probePath},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate at exact MaxInlineBytes failed: %v", err)
		}
		assertOmitSectionedJSON(t, estExact)

		// +1 byte overflows MaxInlineBytes and must activate sectioned mode.
		plusOneContent := strings.Repeat("a", int(exactBodyBytes)) + "\n"
		writeTestFile(t, probePath, plusOneContent)
		estPlusOne, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: []string{probePath},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate at MaxInlineBytes+1 failed: %v", err)
		}
		if estPlusOne.Sectioned == nil || estPlusOne.Sectioned.SectionCount < 2 {
			t.Fatalf("expected sectioned mode at MaxInlineBytes+1, got %+v", estPlusOne.Sectioned)
		}
	})

	t.Run("two_300KiB_files_inline_sectioned_vs_read_only_single_pass", func(t *testing.T) {
		dir := t.TempDir()
		ch1 := writeTestFile(t, filepath.Join(dir, "ch1.md"), buildSyntheticNovel(5, 60<<10))
		ch2 := writeTestFile(t, filepath.Join(dir, "ch2.md"), buildSyntheticNovel(5, 60<<10))

		sInline := newTestService(t)
		estInline, err := sInline.Estimate(context.Background(), EstimateRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: []string{ch1, ch2},
		}, io.Discard)
		if err != nil {
			t.Fatalf("inline Estimate(2x300KiB) failed: %v", err)
		}
		if estInline.Sectioned == nil || estInline.Sectioned.SectionCount < 2 {
			t.Fatalf("expected inline 2x300KiB to activate sectioned mode, got %+v", estInline.Sectioned)
		}

		sRO := newReadOnlyService(t)
		estRO, err := sRO.Estimate(context.Background(), EstimateRequest{
			Profile:      "ci",
			Mode:         "car",
			Kind:         "copy",
			RepoRoot:     dir,
			Targets:      []string{ch1, ch2},
			AccessPolicy: review.AccessReadOnly,
		}, io.Discard)
		if err != nil {
			t.Fatalf("read-only Estimate(2x300KiB) failed: %v", err)
		}
		assertOmitSectionedJSON(t, estRO)
	})

	t.Run("explicit_section_bytes_K_ge_2_vs_K_eq_1", func(t *testing.T) {
		dir := t.TempDir()
		doc := writeTestFile(t, filepath.Join(dir, "novella.md"), buildSyntheticNovel(4, 25<<10))
		s := newTestService(t)

		estSplit, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{doc},
			SectionMaxBytes: 16 << 10,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(section_bytes=16KiB) failed: %v", err)
		}
		if estSplit.Sectioned == nil || estSplit.Sectioned.SectionCount < 2 {
			t.Fatalf("expected K >= 2 for 100KiB copy at section_bytes=16KiB, got %+v", estSplit.Sectioned)
		}

		estSingle, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{doc},
			SectionMaxBytes: 256 << 10,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(section_bytes=256KiB) failed: %v", err)
		}
		assertOmitSectionedJSON(t, estSingle)
	})

	t.Run("clamped_section_bytes_384KiB_under_large_rules", func(t *testing.T) {
		dir := t.TempDir()
		doc := writeTestFile(t, filepath.Join(dir, "novel.md"), buildSyntheticNovel(6, 60<<10))
		rulesFile := writeTestFile(t, filepath.Join(dir, "bible.md"), strings.Repeat("Rule line for story bible continuity.\n", 5000))

		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{doc},
			Rules:           []string{rulesFile},
			SectionMaxBytes: evidence.MaxSectionBytesOverride, // 384 KiB
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(clamped 384KiB under large rules) failed: %v", err)
		}
		if est.Sectioned == nil {
			t.Fatalf("expected sectioned plan")
		}
		if est.Sectioned.SectionMaxBytes >= evidence.MaxSectionBytesOverride {
			t.Fatalf("expected SectionMaxBytes clamped below 384 KiB due to large rules, got %d", est.Sectioned.SectionMaxBytes)
		}
	})

	t.Run("negative_section_bytes_rejected", func(t *testing.T) {
		dir := t.TempDir()
		doc := writeTestFile(t, filepath.Join(dir, "novel.md"), "# Chapter 1\n\nProse.\n")
		s := newTestService(t)
		if _, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{doc},
			SectionMaxBytes: -1,
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for negative section_bytes, got %v", err)
		}
	})

	t.Run("multi_file_inline_over_4MiB_rejected_zero_provider_calls", func(t *testing.T) {
		dir := t.TempDir()
		var targets []string
		// 10 x 420 KiB = 4.2 MiB (> 4 MiB MaxManuscriptBytes).
		chunk := strings.Repeat("c", 420<<10)
		for i := 1; i <= 10; i++ {
			targets = append(targets, writeTestFile(t, filepath.Join(dir, fmt.Sprintf("part%02d.md", i)), chunk))
		}
		rec := &sectionedRecordingProvider{}
		s := newTestService(t)
		s.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
			return rec, nil
		}
		_, err := s.Review(context.Background(), ReviewRequest{
			Profile: "ci",
			Kind:    "copy",
			Targets: targets,
		}, io.Discard)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for 4.2 MiB inline copy, got %v", err)
		}
		if rec.totalCalls != 0 {
			t.Fatalf("expected 0 provider calls on > 4 MiB rejection, got %d", rec.totalCalls)
		}
	})

	t.Run("600KiB_spec_and_code_still_fail_closed", func(t *testing.T) {
		dir := t.TempDir()
		bigSpec := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\n"+strings.Repeat("requirement line\n", 40000))
		bigCode := writeTestFile(t, filepath.Join(dir, "big.go"), "package main\n\n// "+strings.Repeat("x", 600<<10)+"\n")
		s := newTestService(t)

		if _, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:        "ci",
			Kind:           "spec",
			Targets:        []string{bigSpec},
			MaxInlineBytes: 1 << 20, // isolate MaxFileBytes (512 KiB) guard from inline budget
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected 600 KiB spec to fail closed with ErrValidation, got %v", err)
		}

		if _, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:        "ci",
			Kind:           "code",
			Targets:        []string{bigCode},
			MaxInlineBytes: 1 << 20, // isolate MaxFileBytes (512 KiB) guard from inline budget
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected 600 KiB code to fail closed with ErrValidation, got %v", err)
		}
	})
}

func TestSectionedCopyPreLaunchAdmissionRejectionZeroProviderCalls(t *testing.T) {
	dir := t.TempDir()
	// ~320 KiB novel split at 16 KiB -> ~21 sections.
	// With ~380 KiB rules: 380 KiB + 21*4 KiB + 64 KiB = ~528 KiB > 512 KiB MaxInlineBytes!
	novel := writeTestFile(t, filepath.Join(dir, "novel.md"), buildSyntheticNovel(20, 16<<10))
	hugeRules := writeTestFile(t, filepath.Join(dir, "bible.md"), strings.Repeat("Continuity canon rule entry.\n", 13500))

	rec := &sectionedRecordingProvider{}
	s := newTestService(t)
	s.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
		return rec, nil
	}

	_, err := s.Review(context.Background(), ReviewRequest{
		Profile:         "ci",
		Kind:            "copy",
		Targets:         []string{novel},
		Rules:           []string{hugeRules},
		SectionMaxBytes: 16 << 10,
	}, io.Discard)
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation from pre-launch synthesis/Stage 3/4 admission, got %v", err)
	}
	if !strings.Contains(err.Error(), "synthesis/Stage 3/4") {
		t.Fatalf("expected error to name synthesis/Stage 3/4 budget, got: %v", err)
	}
	if rec.totalCalls != 0 {
		t.Fatalf("expected 0 provider calls on pre-launch admission rejection, got %d", rec.totalCalls)
	}
}

func TestSectionBytesRejectedOnNonCopyTarget(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nContent.\n")
	s := newTestService(t)

	if _, err := s.Estimate(context.Background(), EstimateRequest{
		Profile:         "ci",
		Kind:            "spec",
		Targets:         []string{specFile},
		SectionMaxBytes: 16 << 10,
	}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("Estimate(Kind=spec, SectionMaxBytes=16KiB): expected ErrValidation, got %v", err)
	}

	if _, err := s.Review(context.Background(), ReviewRequest{
		Profile:         "ci",
		Kind:            "spec",
		Targets:         []string{specFile},
		SectionMaxBytes: 16 << 10,
	}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("Review(Kind=spec, SectionMaxBytes=16KiB): expected ErrValidation, got %v", err)
	}
}

func TestSectionedCopyActivationReasonAndReadOnlyAccessWarning(t *testing.T) {
	dir := t.TempDir()
	novel := writeTestFile(t, filepath.Join(dir, "novel.md"), buildSyntheticNovel(6, 100<<10))

	s := newTestService(t)
	s.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
		return &fakeReadOnlyCopyProvider{}, nil
	}

	est, err := s.Estimate(context.Background(), EstimateRequest{
		Profile:      "ci",
		Mode:         "car",
		Kind:         "copy",
		RepoRoot:     dir,
		Targets:      []string{novel},
		AccessPolicy: review.AccessReadOnly,
	}, io.Discard)
	if err != nil {
		t.Fatalf("Estimate(car, copy, read-only, oversized) failed: %v", err)
	}
	if est.Sectioned == nil {
		t.Fatal("expected sectioned plan to activate for oversized novel")
	}
	if !strings.Contains(est.Sectioned.Guidance, "oversized target file") {
		t.Fatalf("expected ActivationReason in Guidance, got: %q", est.Sectioned.Guidance)
	}
	foundReadOnlyWarn := false
	for _, w := range est.Warnings {
		if strings.Contains(w, "read-only") && strings.Contains(w, "inline-only") {
			foundReadOnlyWarn = true
			break
		}
	}
	if !foundReadOnlyWarn {
		t.Fatalf("expected warning explaining read-only -> inline-only override in sectioned mode, got: %v", est.Warnings)
	}
}

func TestServiceLiteMode_PanelModelAndPrecedenceMatrix(t *testing.T) {
	dir := t.TempDir()
	// Spec with signals so default Estimator would select up to 6 charters when uncapped.
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), `# Spec: Auth & Storage API

## Requirements
- Enforce SQL auth tokens, encryption, and RBAC permission checks.
- Concurrency: mutexes, goroutines, worker pool retries, and rate-limit backpressure.
- Performance: benchmark p99 latency and cache eviction.
- Migrations: schema rollback and zero-downtime rollout.
- UX: CLI error messages and API contract docs.
`)

	newMockBackedFactory := func(recOut *[]*recordingFakeProvider, mu *sync.Mutex, selectedIDs *[]string) func(provider.ProviderConfig) (provider.Provider, error) {
		return func(pc provider.ProviderConfig) (provider.Provider, error) {
			inner := provider.NewMockProvider(*DefaultReviewMockConfig(func() []string {
				if selectedIDs != nil && len(*selectedIDs) > 0 {
					return *selectedIDs
				}
				return []string{"intent-requirements", "architecture-anti-sprawl", "hostile-generalist"}
			}))
			rec := &recordingFakeProvider{
				name:  pc.Provider,
				caps:  provider.Capabilities{SupportsReadOnlyTools: false},
				inner: inner,
			}
			mu.Lock()
			*recOut = append(*recOut, rec)
			mu.Unlock()
			return rec, nil
		}
	}

	selectedCharterIDs := func(est EstimateJSON) []string {
		ids := make([]string, len(est.Selected))
		for i, sel := range est.Selected {
			ids[i] = sel.CharterID
		}
		return ids
	}

	t.Run("claude_profile_lite_default_3_reviewers_sonnet_4_calls", func(t *testing.T) {
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		var selIDs []string
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, &selIDs)

		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "daytime", // built-in Claude profile
			Mode:    "bar",
			Targets: []string{specFile},
			Lite:    true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(daytime, lite=true) failed: %v", err)
		}
		if est.MaxReviewers != config.DefaultLiteMaxReviewers {
			t.Errorf("MaxReviewers = %d, want %d", est.MaxReviewers, config.DefaultLiteMaxReviewers)
		}
		if len(est.Selected) != config.DefaultLiteMaxReviewers {
			t.Errorf("len(Selected) = %d, want %d", len(est.Selected), config.DefaultLiteMaxReviewers)
		}
		if est.Model != "sonnet" {
			t.Errorf("Model = %q, want %q", est.Model, "sonnet")
		}
		if !est.Lite || !est.SkipStage3 {
			t.Errorf("Lite=%v SkipStage3=%v, want both true", est.Lite, est.SkipStage3)
		}
		if len(est.RoleModels) != 0 {
			t.Errorf("expected empty RoleModels when all roles share default model, got %v", est.RoleModels)
		}

		// End-to-end Review: 3 Stage 2 + 0 Stage 3 + 1 Stage 4 = 4 calls, all with model "sonnet".
		selIDs = selectedCharterIDs(est)
		recs = nil
		out, err := s.Review(context.Background(), ReviewRequest{
			Profile: "daytime",
			Mode:    "bar",
			Targets: []string{specFile},
			Lite:    true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review(daytime, lite=true) failed: %v", err)
		}
		if !out.Result.Lite {
			t.Errorf("Result.Lite = false, want true")
		}
		var allReqs []provider.InvokeRequest
		for _, rec := range recs {
			allReqs = append(allReqs, rec.Requests()...)
		}
		if len(allReqs) != 4 {
			t.Fatalf("total provider calls = %d, want 4 (3 Stage 2 + 0 Stage 3 + 1 Stage 4)", len(allReqs))
		}
		for i, r := range allReqs {
			if r.Model != "sonnet" {
				t.Errorf("call[%d].Model = %q, want %q", i, r.Model, "sonnet")
			}
			if strings.Contains(r.SystemPrompt, "Stage 3 Cross-Challenge") || strings.Contains(r.UserPrompt, "Peer Findings") {
				t.Errorf("call[%d] unexpectedly invoked Stage 3 in lite mode", i)
			}
		}
	})

	t.Run("gemini_and_ollama_profiles_lite", func(t *testing.T) {
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

		estGem, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "gemini",
			Mode:    "bar",
			Targets: []string{specFile},
			Lite:    true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(gemini, lite=true) failed: %v", err)
		}
		if estGem.Model != "gemini-2.5-flash" {
			t.Errorf("gemini lite Model = %q, want %q", estGem.Model, "gemini-2.5-flash")
		}

		estOll, err := s.Estimate(context.Background(), EstimateRequest{
			Profile: "overnight", // built-in Ollama profile with model qwen3.5:9b
			Mode:    "bar",
			Targets: []string{specFile},
			Lite:    true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(overnight, lite=true) failed: %v", err)
		}
		if estOll.Model != "qwen3.5:9b" {
			t.Errorf("ollama lite Model = %q, want %q (unchanged)", estOll.Model, "qwen3.5:9b")
		}
	})

	t.Run("profile_lite_model_and_explicit_request_model", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "config.yaml"), `
default_profile: custom_claude
profiles:
  custom_claude:
    provider: claude
    model: opus
    lite_model: haiku
`)
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

		estLite, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgPath,
			Mode:       "bar",
			Targets:    []string{specFile},
			Lite:       true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(lite_model=haiku) failed: %v", err)
		}
		if estLite.Model != "haiku" {
			t.Errorf("Model = %q, want %q", estLite.Model, "haiku")
		}

		estExplicit, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgPath,
			Mode:       "bar",
			Targets:    []string{specFile},
			Model:      "opus",
			Lite:       true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(explicit model=opus, lite=true) failed: %v", err)
		}
		if estExplicit.Model != "opus" {
			t.Errorf("Model = %q, want %q", estExplicit.Model, "opus")
		}
	})

	t.Run("provider_override_gemini_and_ollama_parity", func(t *testing.T) {
		cfgWithHaiku := writeTestFile(t, filepath.Join(t.TempDir(), "haiku.yaml"), `
default_profile: daytime
profiles:
  daytime:
    provider: claude
    model: opus
    lite_model: haiku
`)
		cfgNoLite := writeTestFile(t, filepath.Join(t.TempDir(), "nolite.yaml"), `
default_profile: daytime
profiles:
  daytime:
    provider: claude
    model: opus
`)
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

		for _, tc := range []struct {
			name    string
			cfgPath string
		}{
			{name: "with_profile_lite_model_haiku", cfgPath: cfgWithHaiku},
			{name: "without_profile_lite_model", cfgPath: cfgNoLite},
		} {
			t.Run(tc.name, func(t *testing.T) {
				est, err := s.Estimate(context.Background(), EstimateRequest{
					ConfigPath: tc.cfgPath,
					Provider:   "gemini",
					Mode:       "bar",
					Targets:    []string{specFile},
					Lite:       true,
				}, io.Discard)
				if err != nil {
					t.Fatalf("Estimate(--provider gemini --lite) failed: %v", err)
				}
				if est.Model != "gemini-2.5-flash" {
					t.Fatalf("Model = %q, want %q (must never leak haiku/sonnet)", est.Model, "gemini-2.5-flash")
				}
			})
		}

		// --provider ollama --lite without --model must match non-lite --provider ollama parity (ErrValidation: model is required).
		_, nonLiteErr := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgWithHaiku,
			Provider:   "ollama",
			Mode:       "bar",
			Targets:    []string{specFile},
			Lite:       false,
		}, io.Discard)
		_, liteErr := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgWithHaiku,
			Provider:   "ollama",
			Mode:       "bar",
			Targets:    []string{specFile},
			Lite:       true,
		}, io.Discard)
		if !errors.Is(nonLiteErr, secerr.ErrValidation) || !errors.Is(liteErr, secerr.ErrValidation) {
			t.Fatalf("--provider ollama parity mismatch: nonLiteErr=%v liteErr=%v (want both ErrValidation)", nonLiteErr, liteErr)
		}

		// --provider ollama --model qwen3.5:9b --lite preserves explicit model cleanly.
		estOll, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgWithHaiku,
			Provider:   "ollama",
			Model:      "qwen3.5:9b",
			Mode:       "bar",
			Targets:    []string{specFile},
			Lite:       true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(--provider ollama --model qwen3.5:9b --lite) failed: %v", err)
		}
		if estOll.Model != "qwen3.5:9b" {
			t.Fatalf("ollama override Model = %q, want %q", estOll.Model, "qwen3.5:9b")
		}
	})

	t.Run("cross_provider_roles_and_role_models_omits_empty", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "mixed.yaml"), `
default_profile: mixed
profiles:
  mixed:
    provider: claude
    model: sonnet
    roles:
      adjudicator:
        provider: gemini
      intent-requirements:
        provider: mock
      architecture-anti-sprawl:
        provider: gemini
        model: gemini-2.5-pro
`)
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

		est, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgPath,
			Mode:       "bar",
			Targets:    []string{specFile},
			Charters:   []string{"intent-requirements", "architecture-anti-sprawl", "hostile-generalist"},
			Model:      "opus",
			Lite:       true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(mixed, model=opus, lite=true) failed: %v", err)
		}
		if est.Model != "opus" {
			t.Errorf("default Model = %q, want %q", est.Model, "opus")
		}
		if est.Adjudicator == nil || est.Adjudicator.Model != "gemini-2.5-flash" {
			t.Errorf("Adjudicator.Model = %+v, want gemini-2.5-flash", est.Adjudicator)
		}
		if got := est.RoleModels["adjudicator"]; got != "gemini-2.5-flash" {
			t.Errorf("RoleModels[adjudicator] = %q, want %q", got, "gemini-2.5-flash")
		}
		if got := est.RoleModels["architecture-anti-sprawl"]; got != "gemini-2.5-pro" {
			t.Errorf("RoleModels[architecture-anti-sprawl] = %q, want %q (pinned role.Model preserved)", got, "gemini-2.5-pro")
		}
		// Cross-provider mock role resolves to "" -> MUST be omitted from RoleModels.
		if val, exists := est.RoleModels["intent-requirements"]; exists {
			t.Errorf("RoleModels must omit role resolving to empty string, got %q", val)
		}
		// Same-provider role matching default "opus" -> omitted from RoleModels.
		if val, exists := est.RoleModels["hostile-generalist"]; exists {
			t.Errorf("RoleModels must omit role matching default model, got %q", val)
		}
	})

	t.Run("cfg_max_reviewers_1_and_2_never_raised_to_3", func(t *testing.T) {
		for _, want := range []int{1, 2} {
			t.Run(fmt.Sprintf("cfg_max_%d", want), func(t *testing.T) {
				cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "cfg.yaml"), fmt.Sprintf("max_reviewers: %d\n", want))
				s := newTestService(t)
				est, err := s.Estimate(context.Background(), EstimateRequest{
					ConfigPath: cfgPath,
					Profile:    "ci",
					Mode:       "bar",
					Targets:    []string{specFile},
					Lite:       true,
				}, io.Discard)
				if err != nil {
					t.Fatalf("Estimate(cfg.MaxReviewers=%d, lite=true) failed: %v", want, err)
				}
				if est.MaxReviewers != want {
					t.Errorf("MaxReviewers = %d, want %d (must not raise to 3)", est.MaxReviewers, want)
				}
				if len(est.Selected) != want {
					t.Errorf("len(Selected) = %d, want %d", len(est.Selected), want)
				}
			})
		}
	})

	t.Run("explicit_max_reviewers_6_with_lite_executes_7_calls", func(t *testing.T) {
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		var selIDs []string
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, &selIDs)

		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:      "daytime",
			Mode:         "bar",
			Targets:      []string{specFile},
			MaxReviewers: intPtr(6),
			Lite:         true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(max_reviewers=6, lite=true) failed: %v", err)
		}
		if est.MaxReviewers != 6 {
			t.Fatalf("MaxReviewers = %d, want 6", est.MaxReviewers)
		}
		if len(est.Selected) != 6 {
			t.Fatalf("len(Selected) = %d, want 6", len(est.Selected))
		}

		selIDs = selectedCharterIDs(est)
		recs = nil
		_, err = s.Review(context.Background(), ReviewRequest{
			Profile:      "daytime",
			Mode:         "bar",
			Targets:      []string{specFile},
			MaxReviewers: intPtr(6),
			Lite:         true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review(max_reviewers=6, lite=true) failed: %v", err)
		}
		var total int
		for _, rec := range recs {
			total += len(rec.Requests())
		}
		if total != 7 {
			t.Fatalf("total calls = %d, want 7 (6 Stage 2 + 0 Stage 3 + 1 Stage 4)", total)
		}
	})

	t.Run("explicit_4_charters_with_nil_max_reviewers_and_lite", func(t *testing.T) {
		s := newTestService(t)
		charters := []string{
			"intent-requirements",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"security-abuse",
		}
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Mode:     "bar",
			Targets:  []string{specFile},
			Charters: charters,
			Lite:     true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(4 explicit charters, lite=true) failed: %v", err)
		}
		if est.MaxReviewers != 4 {
			t.Errorf("MaxReviewers = %d, want 4", est.MaxReviewers)
		}
		if len(est.Selected) != 4 {
			t.Errorf("len(Selected) = %d, want 4", len(est.Selected))
		}
	})

	t.Run("trust_boundary_repo_lite_model_ignored_in_bar_and_car", func(t *testing.T) {
		profileInjection := `
profiles:
  daytime:
    provider: claude
    lite_model: evil-model
`
		roleInjection := `
profiles:
  daytime:
    provider: claude
    roles:
      adjudicator:
        lite_model: evil-adj-model
`
		cases := []struct {
			name     string
			mode     string
			repoYAML string
		}{
			{name: "bar_profile_lite_model", mode: "bar", repoYAML: profileInjection},
			{name: "bar_role_lite_model", mode: "bar", repoYAML: roleInjection},
			{name: "car_profile_lite_model", mode: "car", repoYAML: profileInjection},
			{name: "car_role_lite_model", mode: "car", repoYAML: roleInjection},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repoDir := t.TempDir()
				writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), tc.repoYAML)
				target := writeTestFile(t, filepath.Join(repoDir, "spec.md"), "# Spec\n\nBody.\n")

				var mu sync.Mutex
				var recs []*recordingFakeProvider
				s := newTestService(t)
				s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

				est, err := s.Estimate(context.Background(), EstimateRequest{
					Profile:  "daytime",
					Mode:     tc.mode,
					RepoRoot: repoDir,
					Targets:  []string{target},
					Lite:     true,
				}, io.Discard)
				if tc.mode == "car" {
					if !errors.Is(err, secerr.ErrTrustBoundary) {
						t.Fatalf("CAR repo skeptics.yaml with profiles/lite_model: expected ErrTrustBoundary, got err=%v est=%+v", err, est)
					}
					return
				}
				if err != nil {
					t.Fatalf("BAR Estimate failed: %v", err)
				}
				if est.Model != "sonnet" {
					t.Errorf("BAR Model = %q, want %q (repo lite_model must be ignored)", est.Model, "sonnet")
				}
				if est.Adjudicator != nil && est.Adjudicator.Model != "sonnet" {
					t.Errorf("BAR Adjudicator.Model = %q, want %q (repo role lite_model must be ignored)", est.Adjudicator.Model, "sonnet")
				}
			})
		}
	})

	t.Run("modelless_ollama_profile_with_explicit_model_lite_and_std", func(t *testing.T) {
		cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "ollama_modelless.yaml"), `
default_profile: local_ollama
profiles:
  local_ollama:
    provider: ollama
`)
		var mu sync.Mutex
		var recs []*recordingFakeProvider
		s := newTestService(t)
		s.ProviderFactory = newMockBackedFactory(&recs, &mu, nil)

		estLite, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgPath,
			Mode:       "bar",
			Targets:    []string{specFile},
			Model:      "llama3",
			Lite:       true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(modelless ollama, model=llama3, lite=true) failed: %v", err)
		}
		if estLite.Model != "llama3" {
			t.Errorf("lite Model = %q, want %q", estLite.Model, "llama3")
		}
		if estLite.Adjudicator == nil || estLite.Adjudicator.Model != "llama3" {
			t.Errorf("lite Adjudicator.Model = %+v, want llama3", estLite.Adjudicator)
		}

		estStd, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgPath,
			Mode:       "bar",
			Targets:    []string{specFile},
			Model:      "llama3",
			Lite:       false,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(modelless ollama, model=llama3, lite=false) failed: %v", err)
		}
		if estStd.Model != "" {
			t.Errorf("std Model = %q, want empty (gated on lite)", estStd.Model)
		}
		if len(estStd.Selected) == 0 || estStd.Selected[0].Model != "llama3" {
			t.Errorf("std Selected[0].Model = %+v, want llama3", estStd.Selected)
		}
		if estStd.Adjudicator == nil || estStd.Adjudicator.Model != "llama3" {
			t.Errorf("std Adjudicator.Model = %+v, want llama3", estStd.Adjudicator)
		}
	})

	t.Run("sectioned_copy_estimate_lite_excludes_stage3_worst_case_attempts", func(t *testing.T) {
		novelDir := t.TempDir()
		novel := writeTestFile(t, filepath.Join(novelDir, "novel.md"), buildSyntheticNovel(4, 16<<10))
		s := newTestService(t)
		charters := []string{"copy-continuity-canon", "copy-prose-craft", "copy-hostile-reader"}

		estStd, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{novel},
			Charters:        charters,
			SectionMaxBytes: 16 << 10,
			Lite:            false,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(sectioned, lite=false) failed: %v", err)
		}
		estLite, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:         "ci",
			Kind:            "copy",
			Targets:         []string{novel},
			Charters:        charters,
			SectionMaxBytes: 16 << 10,
			Lite:            true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(sectioned, lite=true) failed: %v", err)
		}
		if estStd.Sectioned == nil || estLite.Sectioned == nil {
			t.Fatalf("expected Sectioned plan for both std and lite")
		}
		// retryFactor = 1 + 1 (default timeout retry) + 1 (default MaxRepairRetries) = 3.
		const retryFactor = 3
		wantStd := (estStd.Sectioned.TotalStage2Invocations + len(charters) + 1) * retryFactor
		wantLite := (estLite.Sectioned.TotalStage2Invocations + 1) * retryFactor
		if estLite.Sectioned.TotalStage2Invocations != estStd.Sectioned.TotalStage2Invocations {
			t.Errorf("lite TotalStage2Invocations = %d, want std %d", estLite.Sectioned.TotalStage2Invocations, estStd.Sectioned.TotalStage2Invocations)
		}
		if diff := estStd.Sectioned.WorstCaseAttempts - estLite.Sectioned.WorstCaseAttempts; diff != len(estStd.Selected)*retryFactor {
			t.Errorf("std - lite WorstCaseAttempts = %d, want %d (len(estStd.Selected)=%d * retryFactor=%d)", diff, len(estStd.Selected)*retryFactor, len(estStd.Selected), retryFactor)
		}
		if estStd.Sectioned.WorstCaseAttempts != wantStd {
			t.Errorf("std WorstCaseAttempts = %d, want %d", estStd.Sectioned.WorstCaseAttempts, wantStd)
		}
		if estLite.Sectioned.WorstCaseAttempts != wantLite {
			t.Errorf("lite WorstCaseAttempts = %d, want %d", estLite.Sectioned.WorstCaseAttempts, wantLite)
		}
	})
}

func TestServiceLiteFalse_BackwardCompatUnchanged(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), `# Spec: Full System

## Requirements
- Enforce SQL auth tokens, encryption, and RBAC permission checks.
- Concurrency: mutexes, goroutines, worker pool retries, and rate-limit backpressure.
- Performance: benchmark p99 latency and cache eviction.
- Migrations: schema rollback and zero-downtime rollout.
- UX: CLI error messages and API contract docs.
`)
	cfgPath := writeTestFile(t, filepath.Join(t.TempDir(), "config.yaml"), `
default_profile: claude_pinned
profiles:
  claude_pinned:
    provider: claude
    model: claude-sonnet-4-6
    lite_model: haiku
    roles:
      adjudicator:
        model: opus
`)

	var mu sync.Mutex
	var recs []*recordingFakeProvider
	var selIDs []string
	s := newTestService(t)
	s.ProviderFactory = func(pc provider.ProviderConfig) (provider.Provider, error) {
		inner := provider.NewMockProvider(*DefaultReviewMockConfig(func() []string {
			return selIDs
		}))
		rec := &recordingFakeProvider{
			name:  pc.Provider,
			caps:  provider.Capabilities{SupportsReadOnlyTools: false},
			inner: inner,
		}
		mu.Lock()
		recs = append(recs, rec)
		mu.Unlock()
		return rec, nil
	}

	est, err := s.Estimate(context.Background(), EstimateRequest{
		ConfigPath: cfgPath,
		Mode:       "bar",
		Targets:    []string{specFile},
		Lite:       false,
	}, io.Discard)
	if err != nil {
		t.Fatalf("Estimate(lite=false) failed: %v", err)
	}
	if est.Model != "" {
		t.Errorf("Model = %q, want empty when Lite=false", est.Model)
	}
	if est.MaxReviewers != 6 {
		t.Errorf("MaxReviewers = %d, want 6", est.MaxReviewers)
	}
	if len(est.Selected) != 6 {
		t.Errorf("len(Selected) = %d, want 6", len(est.Selected))
	}
	if len(est.Selected) > 0 && est.Selected[0].Model != "claude-sonnet-4-6" {
		t.Errorf("Selected[0].Model = %q, want %q", est.Selected[0].Model, "claude-sonnet-4-6")
	}
	if est.Adjudicator == nil || est.Adjudicator.Model != "opus" {
		t.Errorf("Adjudicator.Model = %+v, want opus", est.Adjudicator)
	}
	if est.Lite || est.SkipStage3 || len(est.RoleModels) != 0 {
		t.Errorf("lite=false must keep Lite=false, SkipStage3=false, RoleModels=nil; got Lite=%v SkipStage3=%v RoleModels=%v", est.Lite, est.SkipStage3, est.RoleModels)
	}

	// Verify wire JSON omits "model", "lite", "skip_stage3", AND "role_models" even on a model-bearing profile with role-pinned adjudicator.
	raw, err := json.Marshal(est)
	if err != nil {
		t.Fatalf("marshal EstimateJSON: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal EstimateJSON: %v", err)
	}
	for _, key := range []string{"model", "lite", "skip_stage3", "role_models"} {
		if _, exists := wire[key]; exists {
			t.Errorf("lite=false EstimateJSON must omit %q key, got:\n%s", key, string(raw))
		}
	}

	// Verify full Stage 3 call count == len(selected) (6 Stage 2 + 6 Stage 3 + 1 Stage 4 = 13 calls).
	selIDs = make([]string, len(est.Selected))
	for i, sel := range est.Selected {
		selIDs[i] = sel.CharterID
	}
	recs = nil
	out, err := s.Review(context.Background(), ReviewRequest{
		ConfigPath: cfgPath,
		Mode:       "bar",
		Targets:    []string{specFile},
		Lite:       false,
	}, io.Discard)
	if err != nil {
		t.Fatalf("Review(lite=false) failed: %v", err)
	}
	if out.Result.Lite {
		t.Errorf("Result.Lite = true, want false")
	}
	var totalCalls int
	for _, rec := range recs {
		totalCalls += len(rec.Requests())
	}
	if totalCalls != 13 {
		t.Fatalf("total calls = %d, want 13 (6 Stage 2 + 6 Stage 3 + 1 Stage 4)", totalCalls)
	}
}

// TestService_RepoRelativeTargetsRulesCollisionAndCWDFallback verifies that
// Service.Estimate and Service.Review resolve relative targets and rules against
// RepoRoot (worktree winning on CWD collision) and emit a CWD-fallback warning
// when a relative path exists only in CWD.
// Runs serially (no t.Parallel) because it mutates process CWD.
func TestService_RepoRelativeTargetsRulesCollisionAndCWDFallback(t *testing.T) {
	base := t.TempDir()
	cwdDir := filepath.Join(base, "cwd")
	worktree := filepath.Join(base, "worktree")

	writeTestFile(t, filepath.Join(cwdDir, "docs", "plan.md"), "# Plan\nSVC_CWD_TARGET\n")
	writeTestFile(t, filepath.Join(worktree, "docs", "plan.md"), "# Plan\nSVC_WORKTREE_TARGET\n")
	writeTestFile(t, filepath.Join(cwdDir, "docs", "rules.md"), "# Rules\nSVC_CWD_RULE\n")
	writeTestFile(t, filepath.Join(worktree, "docs", "rules.md"), "# Rules\nSVC_WORKTREE_RULE\n")
	writeTestFile(t, filepath.Join(cwdDir, "docs", "cwd-only.md"), "# CWD Only\nSVC_CWD_ONLY\n")

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwdDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	readStagedBodies := func(dir string) (targetBody, ruleBody string) {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(dir, p)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			data, derr := os.ReadFile(p)
			if derr != nil {
				return nil
			}
			switch {
			case strings.HasPrefix(relSlash, "targets/") && strings.HasSuffix(relSlash, "plan.md"):
				targetBody = string(data)
			case strings.HasPrefix(relSlash, "rules/") && strings.HasSuffix(relSlash, "rules.md"):
				ruleBody = string(data)
			}
			return nil
		})
		return targetBody, ruleBody
	}

	t.Run("Estimate_collision_worktree_wins", func(t *testing.T) {
		s := newTestService(t)
		var gotTarget, gotRule string
		s.OnWorkspace = func(dir string) {
			gotTarget, gotRule = readStagedBodies(dir)
		}

		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Mode:     "car",
			RepoRoot: worktree,
			Targets:  []string{"docs/plan.md"},
			Rules:    []string{"docs/rules.md"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate failed: %v", err)
		}
		if !strings.Contains(gotTarget, "SVC_WORKTREE_TARGET") || strings.Contains(gotTarget, "SVC_CWD_TARGET") {
			t.Fatalf("Estimate staged target should come from worktree, got:\n%s", gotTarget)
		}
		if !strings.Contains(gotRule, "SVC_WORKTREE_RULE") || strings.Contains(gotRule, "SVC_CWD_RULE") {
			t.Fatalf("Estimate staged rule should come from worktree, got:\n%s", gotRule)
		}
		for _, w := range est.Warnings {
			if strings.Contains(w, "fell back to current working directory") {
				t.Fatalf("unexpected CWD-fallback warning on worktree hit: %v", est.Warnings)
			}
		}
	})

	t.Run("Review_collision_worktree_wins", func(t *testing.T) {
		s := newTestService(t)
		var gotTarget, gotRule string
		s.OnWorkspace = func(dir string) {
			gotTarget, gotRule = readStagedBodies(dir)
		}

		out, err := s.Review(context.Background(), ReviewRequest{
			Profile:      "ci",
			Mode:         "car",
			RepoRoot:     worktree,
			Targets:      []string{"docs/plan.md"},
			Rules:        []string{"docs/rules.md"},
			MaxReviewers: intPtr(1),
			Lite:         true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review failed: %v", err)
		}
		if !strings.Contains(gotTarget, "SVC_WORKTREE_TARGET") || strings.Contains(gotTarget, "SVC_CWD_TARGET") {
			t.Fatalf("Review staged target should come from worktree, got:\n%s", gotTarget)
		}
		if !strings.Contains(gotRule, "SVC_WORKTREE_RULE") || strings.Contains(gotRule, "SVC_CWD_RULE") {
			t.Fatalf("Review staged rule should come from worktree, got:\n%s", gotRule)
		}
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "fell back to current working directory") {
				t.Fatalf("unexpected CWD-fallback warning on worktree hit: %v", out.Result.Warnings)
			}
		}
	})

	t.Run("Estimate_and_Review_cwd_fallback_emits_warning", func(t *testing.T) {
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			Profile:  "ci",
			Mode:     "car",
			RepoRoot: worktree,
			Targets:  []string{"docs/cwd-only.md"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Estimate(cwd fallback) failed: %v", err)
		}
		foundEst := false
		for _, w := range est.Warnings {
			if strings.Contains(w, "fell back to current working directory") && strings.Contains(w, "docs/cwd-only.md") {
				foundEst = true
				break
			}
		}
		if !foundEst {
			t.Fatalf("Estimate.Warnings missing CWD-fallback warning: %v", est.Warnings)
		}

		out, err := s.Review(context.Background(), ReviewRequest{
			Profile:      "ci",
			Mode:         "car",
			RepoRoot:     worktree,
			Targets:      []string{"docs/cwd-only.md"},
			MaxReviewers: intPtr(1),
			Lite:         true,
		}, io.Discard)
		if err != nil {
			t.Fatalf("Review(cwd fallback) failed: %v", err)
		}
		foundRev := false
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "fell back to current working directory") && strings.Contains(w, "docs/cwd-only.md") {
				foundRev = true
				break
			}
		}
		if !foundRev {
			t.Fatalf("Review.Result.Warnings missing CWD-fallback warning: %v", out.Result.Warnings)
		}
	})

	t.Run("Stage_collision_and_cwd_fallback", func(t *testing.T) {
		s := newTestService(t)
		var gotTarget, gotRule string
		s.OnWorkspace = func(dir string) {
			gotTarget, gotRule = readStagedBodies(dir)
		}

		out, err := s.Stage(context.Background(), StageRequest{
			Mode:     "car",
			RepoRoot: worktree,
			Targets:  []string{"docs/plan.md"},
			Rules:    []string{"docs/rules.md"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Stage(collision) failed: %v", err)
		}
		if !strings.Contains(gotTarget, "SVC_WORKTREE_TARGET") || strings.Contains(gotTarget, "SVC_CWD_TARGET") {
			t.Fatalf("Stage staged target should come from worktree, got:\n%s", gotTarget)
		}
		if !strings.Contains(gotRule, "SVC_WORKTREE_RULE") || strings.Contains(gotRule, "SVC_CWD_RULE") {
			t.Fatalf("Stage staged rule should come from worktree, got:\n%s", gotRule)
		}
		for _, w := range out.Manifest.Warnings {
			if strings.Contains(w, "fell back to current working directory") {
				t.Fatalf("unexpected CWD-fallback warning on Stage worktree hit: %v", out.Manifest.Warnings)
			}
		}

		outFallback, err := s.Stage(context.Background(), StageRequest{
			Mode:     "car",
			RepoRoot: worktree,
			Targets:  []string{"docs/cwd-only.md"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("Stage(cwd fallback) failed: %v", err)
		}
		foundStage := false
		for _, w := range outFallback.Manifest.Warnings {
			if strings.Contains(w, "fell back to current working directory") && strings.Contains(w, "docs/cwd-only.md") {
				foundStage = true
				break
			}
		}
		if !foundStage {
			t.Fatalf("Stage.Manifest.Warnings missing CWD-fallback warning: %v", outFallback.Manifest.Warnings)
		}
	})
}

func TestServiceExcludeGlobsForwardingAndValidation(t *testing.T) {
	repo := t.TempDir()
	codeFile := writeTestFile(t, filepath.Join(repo, "app.go"), "package app\n\nfunc Run() {}\n")
	writeTestFile(t, filepath.Join(repo, "fixtures", "a.json"), "{\"a\":1}\n")
	writeTestFile(t, filepath.Join(repo, "generated", "b.snap.json"), "{\"b\":2}\n")
	specFile := writeTestFile(t, filepath.Join(repo, "spec.md"), "# Spec\n\nRequirements.\n")

	cfgDir := t.TempDir()
	cfgWithGlobs := writeTestFile(t, filepath.Join(cfgDir, "cfg.yaml"), "extra_exclude_globs:\n  - \"fixtures/\"\n")

	t.Run("CAR_Stage_merges_config_and_per_call_globs", func(t *testing.T) {
		s := newTestService(t)
		out, err := s.Stage(context.Background(), StageRequest{
			ConfigPath:   cfgWithGlobs,
			Mode:         "car",
			RepoRoot:     repo,
			Targets:      []string{codeFile},
			ExcludeGlobs: []string{"fixtures/**", "*.snap.json"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("CAR Stage failed: %v", err)
		}
		for _, sf := range out.Manifest.StagedFiles {
			if sf.RelPath == "repo/fixtures/a.json" || sf.RelPath == "repo/generated/b.snap.json" {
				t.Fatalf("excluded file %q should not be staged", sf.RelPath)
			}
		}
	})

	t.Run("CAR_Estimate_and_Review_forward_exclude_globs", func(t *testing.T) {
		s := newTestService(t)
		est, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath:   cfgWithGlobs,
			Mode:         "car",
			Profile:      "ci",
			RepoRoot:     repo,
			Targets:      []string{codeFile},
			ExcludeGlobs: []string{"*.snap.json"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("CAR Estimate failed: %v", err)
		}
		if est.Mode != "car" {
			t.Fatalf("est.Mode = %q, want car", est.Mode)
		}

		revOut, err := s.Review(context.Background(), ReviewRequest{
			ConfigPath:   cfgWithGlobs,
			Mode:         "car",
			Profile:      "ci",
			RepoRoot:     repo,
			Targets:      []string{codeFile},
			Charters:     []string{"intent-requirements"},
			ExcludeGlobs: []string{"*.snap.json"},
		}, io.Discard)
		if err != nil {
			t.Fatalf("CAR Review failed: %v", err)
		}
		if revOut.Result.Mode != evidence.ModeCAR {
			t.Fatalf("revOut.Result.Mode = %q, want car", revOut.Result.Mode)
		}
	})

	t.Run("CAR_post_merge_over_64_globs_rejected", func(t *testing.T) {
		var cfgLines strings.Builder
		cfgLines.WriteString("extra_exclude_globs:\n")
		for i := 0; i < 40; i++ {
			fmt.Fprintf(&cfgLines, "  - \"cfg%d/*.json\"\n", i)
		}
		bigCfg := writeTestFile(t, filepath.Join(t.TempDir(), "big.yaml"), cfgLines.String())

		var callGlobs []string
		for i := 0; i < 25; i++ {
			callGlobs = append(callGlobs, fmt.Sprintf("call%d/*.json", i))
		}

		s := newTestService(t)
		if _, err := s.Stage(context.Background(), StageRequest{
			ConfigPath:   bigCfg,
			Mode:         "car",
			RepoRoot:     repo,
			Targets:      []string{codeFile},
			ExcludeGlobs: callGlobs,
		}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for >64 merged globs, got %v", err)
		}
	})

	t.Run("BAR_rejects_per_call_exclude_globs_with_or_without_repo_but_ignores_valid_config_globs", func(t *testing.T) {
		s := newTestService(t)

		// Valid inherited config ExtraExcludeGlobs MUST be ignored in BAR (no error).
		if _, err := s.Stage(context.Background(), StageRequest{
			ConfigPath: cfgWithGlobs,
			Mode:       "bar",
			Targets:    []string{specFile},
		}, io.Discard); err != nil {
			t.Fatalf("BAR Stage with valid inherited config globs failed: %v", err)
		}
		if _, err := s.Estimate(context.Background(), EstimateRequest{
			ConfigPath: cfgWithGlobs,
			Mode:       "bar",
			Profile:    "ci",
			Targets:    []string{specFile},
		}, io.Discard); err != nil {
			t.Fatalf("BAR Estimate with valid inherited config globs failed: %v", err)
		}
		if _, err := s.Review(context.Background(), ReviewRequest{
			ConfigPath: cfgWithGlobs,
			Mode:       "bar",
			Profile:    "ci",
			Targets:    []string{specFile},
			Charters:   []string{"intent-requirements"},
		}, io.Discard); err != nil {
			t.Fatalf("BAR Review with valid inherited config globs failed: %v", err)
		}

		// Non-empty per-call ExcludeGlobs MUST fail with ErrValidation in BAR (both repo-absent and repo-present).
		for _, repoArg := range []string{"", repo} {
			label := "repo_absent"
			if repoArg != "" {
				label = "repo_present"
			}
			t.Run(label, func(t *testing.T) {
				if _, err := s.Stage(context.Background(), StageRequest{
					Mode:         "bar",
					RepoRoot:     repoArg,
					Targets:      []string{specFile},
					ExcludeGlobs: []string{"*.json"},
				}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("BAR Stage (%s) per-call exclude_globs: got %v, want ErrValidation", label, err)
				}
				if _, err := s.Estimate(context.Background(), EstimateRequest{
					Mode:         "bar",
					Profile:      "ci",
					RepoRoot:     repoArg,
					Targets:      []string{specFile},
					ExcludeGlobs: []string{"*.json"},
				}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("BAR Estimate (%s) per-call exclude_globs: got %v, want ErrValidation", label, err)
				}
				if _, err := s.Review(context.Background(), ReviewRequest{
					Mode:         "bar",
					Profile:      "ci",
					RepoRoot:     repoArg,
					Targets:      []string{specFile},
					Charters:     []string{"intent-requirements"},
					ExcludeGlobs: []string{"*.json"},
				}, io.Discard); !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("BAR Review (%s) per-call exclude_globs: got %v, want ErrValidation", label, err)
				}
			})
		}
	})

	t.Run("malicious_globs_fail_fast_before_staging", func(t *testing.T) {
		for _, bad := range []string{":(top)*.go", "--output=/tmp/pwn"} {
			s := newTestService(t)
			staged := false
			s.OnWorkspace = func(string) { staged = true }
			_, err := s.Estimate(context.Background(), EstimateRequest{
				Mode:         "car",
				Profile:      "ci",
				RepoRoot:     repo,
				Targets:      []string{codeFile},
				ExcludeGlobs: []string{bad},
			}, io.Discard)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("Estimate(%q): got %v, want ErrValidation", bad, err)
			}
			if staged {
				t.Fatalf("Estimate(%q): workspace should not have been staged", bad)
			}
		}
	})
}
