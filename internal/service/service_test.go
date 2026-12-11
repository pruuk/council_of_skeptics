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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/estimator"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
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
		name        string
		base        time.Duration
		provider    string
		explicit    bool
		tier        estimator.ScopeTier
		wantTimeout time.Duration
		wantWarn    bool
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
		if est.Adjudicator == nil || est.Adjudicator.Timeout != "10m0s" {
			t.Errorf("Adjudicator = %+v, want Timeout=10m0s", est.Adjudicator)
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

	assertAllStageTimeouts := func(t *testing.T, providers []*recordingFakeProvider, want time.Duration) {
		t.Helper()
		var s2, s3, s4 int
		for _, p := range providers {
			for _, req := range p.Requests() {
				switch {
				case bytes.Equal(req.JSONSchema, stage2Schema):
					s2++
				case bytes.Equal(req.JSONSchema, stage3Schema):
					s3++
				case bytes.Equal(req.JSONSchema, stage4Schema):
					s4++
				}
				if req.Timeout != want {
					t.Errorf("provider %q InvokeRequest.Timeout = %s, want %s", p.name, req.Timeout, want)
				}
			}
		}
		if s2 != len(charters) || s3 != len(charters) || s4 != 1 {
			t.Fatalf("unexpected stage call counts: stage2=%d stage3=%d stage4=%d (want %d/%d/1)", s2, s3, s4, len(charters), len(charters))
		}
	}

	t.Run("default daytime profile scales to 10m on Stage 2, 3, and 4", func(t *testing.T) {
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
		assertAllStageTimeouts(t, *created, 10*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on default profile: %q", w)
			}
		}
	})

	t.Run("per-role provider scales roleProviders Timeout to 10m on Stage 2, 3, and 4", func(t *testing.T) {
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
		assertAllStageTimeouts(t, *created, 10*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on implicit-timeout role profile: %q", w)
			}
		}
	})

	t.Run("direct --provider claude scales to 10m on Stage 2, 3, and 4", func(t *testing.T) {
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
		assertAllStageTimeouts(t, *created, 10*time.Minute)
		for _, w := range out.Result.Warnings {
			if strings.Contains(w, "explicit timeout") {
				t.Errorf("unexpected explicit timeout warning on direct provider: %q", w)
			}
		}
	})

	t.Run("explicit timeout 3m in YAML keeps 3m and surfaces warning in Result.Warnings", func(t *testing.T) {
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
		assertAllStageTimeouts(t, *created, 3*time.Minute)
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

	t.Run("oversized copy 512 KiB boundary fails closed without silent truncation", func(t *testing.T) {
		const exactLimit = 512 << 10
		exactPath := writeTestFile(t, filepath.Join(dir, "exact_512k.md"), strings.Repeat("a", exactLimit))
		overPath := writeTestFile(t, filepath.Join(dir, "over_512k.md"), strings.Repeat("a", exactLimit+1))

		cases := []struct {
			name    string
			op      string
			target  string
			wantErr bool
		}{
			{name: "Estimate/exact_512KiB_accepted", op: "estimate", target: exactPath, wantErr: false},
			{name: "Estimate/512KiB_plus_1_rejected", op: "estimate", target: overPath, wantErr: true},
			{name: "Review/exact_512KiB_accepted", op: "review", target: exactPath, wantErr: false},
			{name: "Review/512KiB_plus_1_rejected", op: "review", target: overPath, wantErr: true},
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
						MaxInlineBytes: 1 << 20, // isolate MaxFileBytes exact 512 KiB boundary
					}, io.Discard)
				case "review":
					_, err = s.Review(context.Background(), ReviewRequest{
						Profile:        "ci",
						Kind:           "copy",
						Targets:        []string{tc.target},
						Charters:       []string{"copy-ai-tells"},
						MaxInlineBytes: 1 << 20, // isolate MaxFileBytes exact 512 KiB boundary
					}, io.Discard)
				}
				if tc.wantErr {
					if !errors.Is(err, secerr.ErrValidation) {
						t.Fatalf("expected ErrValidation for >512 KiB copy, got %v", err)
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
