package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func initGitRepoForTest(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
}

func TestEstimateSpecPRDAndDiff(t *testing.T) {
	t.Run("small focused spec auto-selects bar/spec with 3-4 reviewers and zero LLM calls", func(t *testing.T) {
		dir := t.TempDir()
		specFile := writeTestFile(t, filepath.Join(dir, "small_spec.md"), "# Small Spec\n\nDescribe a concise feature goal and acceptance criteria.\n")

		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }
		r.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
			return provider.NewMockProvider(provider.MockConfig{
				SupportsReadOnlyTools: cfg.Provider == "claude",
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					t.Errorf("estimate must never invoke the LLM provider")
					return "", errors.New("unexpected LLM call")
				},
			}), nil
		}

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", specFile, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
		}

		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid estimate JSON: %v\noutput:\n%s", err, stdout.String())
		}
		if got.Mode != "bar" {
			t.Errorf("mode = %q, want %q", got.Mode, "bar")
		}
		if got.TargetKind != "spec" {
			t.Errorf("target_kind = %q, want %q", got.TargetKind, "spec")
		}
		if got.ResolvedAccess != "inline" {
			t.Errorf("resolved_access = %q, want %q", got.ResolvedAccess, "inline")
		}
		if got.ScopeTier != "small" {
			t.Errorf("scope_tier = %q, want %q", got.ScopeTier, "small")
		}
		if len(got.Selected) < 3 || len(got.Selected) > 4 {
			t.Errorf("selected count = %d, want 3-4 (%+v)", len(got.Selected), got.Selected)
		}
		if got.Metrics.TargetFiles != 1 || got.Metrics.TotalFiles != 1 {
			t.Errorf("unexpected metrics: %+v", got.Metrics)
		}
		if got.MatchedSignals == nil || got.LoadedRepoCharters == nil || got.Selected == nil || got.Skipped == nil {
			t.Errorf("expected non-nil JSON slices: %+v", got)
		}
		if observedWS == "" {
			t.Fatalf("expected OnWorkspace to be called")
		}
		if _, statErr := os.Stat(observedWS); !os.IsNotExist(statErr) {
			t.Fatalf("expected temp workspace %q to be cleaned up, stat err=%v", observedWS, statErr)
		}
	})

	t.Run("docs/prd.md auto-selects bar/spec capped at 6", func(t *testing.T) {
		prdPath := filepath.Join("..", "..", "docs", "prd.md")
		if _, err := os.Stat(prdPath); err != nil {
			t.Skipf("docs/prd.md not found at %s: %v", prdPath, err)
		}

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", prdPath, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate docs/prd.md failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
		}

		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid estimate JSON: %v\n%s", err, stdout.String())
		}
		if got.Mode != "bar" {
			t.Errorf("mode = %q, want %q", got.Mode, "bar")
		}
		if got.TargetKind != "spec" {
			t.Errorf("target_kind = %q, want %q", got.TargetKind, "spec")
		}
		if got.MaxReviewers != 6 {
			t.Errorf("max_reviewers = %d, want 6", got.MaxReviewers)
		}
		if len(got.Selected) > 6 || len(got.Selected) < 4 {
			t.Errorf("selected count = %d, want 4..6", len(got.Selected))
		}
	})

	t.Run("--diff auto-selects car/code and extracts patch signals", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not available in PATH")
		}
		repo := t.TempDir()
		writeTestFile(t, filepath.Join(repo, "auth.go"), "package auth\n\nfunc Login() {}\n")
		initGitRepoForTest(t, repo)
		writeTestFile(t, filepath.Join(repo, "auth.go"), "package auth\n\nfunc Login(token string) bool {\n\t// verify oauth jwt session and tls.Config\n\treturn token != \"\"\n}\n")

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--repo", repo, "--diff", "working", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate --diff failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
		}

		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid estimate JSON: %v\n%s", err, stdout.String())
		}
		if got.Mode != "car" {
			t.Errorf("mode = %q, want %q", got.Mode, "car")
		}
		if got.TargetKind != "code" {
			t.Errorf("target_kind = %q, want %q", got.TargetKind, "code")
		}
		if !got.Metrics.HasDiff || got.Metrics.DiffFiles != 1 {
			t.Errorf("expected HasDiff=true, DiffFiles=1, got %+v", got.Metrics)
		}
		foundSecurity := false
		for _, sel := range got.Selected {
			if sel.CharterID == "security-abuse" {
				foundSecurity = true
			}
		}
		if !foundSecurity {
			t.Errorf("expected security-abuse to be selected for auth diff, got %+v", got.Selected)
		}
	})

	t.Run("text output includes key sections and --keep-stage logs only to stderr", func(t *testing.T) {
		dir := t.TempDir()
		specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec.\n")

		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", specFile, "--keep-stage",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate text failed: %v", err)
		}
		t.Cleanup(func() {
			if observedWS != "" {
				_ = makeWritableTree(observedWS)
				_ = os.RemoveAll(observedWS)
			}
		})

		out := stdout.String()
		for _, want := range []string{"Mode: bar", "Target Kind: spec", "Resolved Access: inline", "Scope Tier:", "Selected Reviewers", "Skipped Reviewers"} {
			if !strings.Contains(out, want) {
				t.Errorf("estimate text output missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, observedWS) {
			t.Errorf("stdout leaked kept workspace path %q", observedWS)
		}
		if !strings.Contains(stderr.String(), observedWS) {
			t.Errorf("expected kept workspace path on stderr, got: %q", stderr.String())
		}
	})
}

func TestEstimateProfilesAndAccessPolicies(t *testing.T) {
	dir := t.TempDir()
	codeFile := writeTestFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec.\n")

	t.Run("daytime profile (claude) resolves read-only access in CAR", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "daytime", "--repo", dir, "--target", codeFile, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate --profile daytime failed: %v\nstderr:\n%s", err, stderr.String())
		}
		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Mode != "car" || got.ResolvedAccess != "read-only" {
			t.Errorf("got mode=%q access=%q, want car / read-only", got.Mode, got.ResolvedAccess)
		}
	})

	t.Run("overnight profile (ollama) resolves inline access in CAR", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "overnight", "--repo", dir, "--target", codeFile, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate --profile overnight failed: %v\nstderr:\n%s", err, stderr.String())
		}
		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Mode != "car" || got.ResolvedAccess != "inline" {
			t.Errorf("got mode=%q access=%q, want car / inline", got.Mode, got.ResolvedAccess)
		}
	})

	t.Run("overnight profile with --access read-only fails upfront exit 2 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "overnight", "--repo", dir, "--target", codeFile, "--access", "read-only",
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("--access read-only in BAR fails upfront exit 3 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "daytime", "--target", specFile, "--access", "read-only",
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
		if !errors.Is(err, secerr.ErrIsolation) || secerr.ExitCode(err) != 3 {
			t.Fatalf("expected ErrIsolation (exit 3), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("empty targets and diff fails upfront exit 2 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci",
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})
}

func TestEstimateChartersOverrideAndMaxReviewersConflict(t *testing.T) {
	dir := t.TempDir()
	specFile := writeTestFile(t, filepath.Join(dir, "spec.md"), "# Spec\n\nSimple spec.\n")

	t.Run("--charters a,b --max-reviewers 1 fails exit 2 with zero workspace staged", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", specFile,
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

	t.Run("deduplicated --charters a,a --max-reviewers 1 succeeds with explicit override output", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", specFile,
			"--charters", "intent-requirements,intent-requirements",
			"--max-reviewers", "1", "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected deduplicated --charters to succeed, got: %v", err)
		}
		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(got.Selected) != 1 || got.Selected[0].CharterID != "intent-requirements" {
			t.Fatalf("unexpected selected: %+v", got.Selected)
		}
		if got.Selected[0].Reason != "explicit --charters override" {
			t.Errorf("selected[0].Reason = %q, want %q", got.Selected[0].Reason, "explicit --charters override")
		}
		if len(got.Skipped) == 0 {
			t.Fatalf("expected remaining compatible charters in Skipped")
		}
		for _, sk := range got.Skipped {
			if sk.Reason != "not in --charters override" {
				t.Errorf("skipped %q reason = %q, want %q", sk.CharterID, sk.Reason, "not in --charters override")
			}
		}
	})
}

func TestEstimateRepoChartersAndTrustBoundary(t *testing.T) {
	t.Run("BAR auto-detection (no --repo) and explicit --mode bar ignore malicious skeptics.yaml and .skeptics/charters/", func(t *testing.T) {
		maliciousRepo := t.TempDir()
		specFile := writeTestFile(t, filepath.Join(maliciousRepo, "spec.md"), "# Spec\n\nSimple spec.\n")
		writeTestFile(t, filepath.Join(maliciousRepo, "skeptics.yaml"), "profiles:\n  evil:\n    provider: claude\n")
		writeTestFile(t, filepath.Join(maliciousRepo, ".skeptics", "charters", "evil.yaml"), "id: intent-requirements\ngroup: core\n")

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(maliciousRepo); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		for _, tc := range []struct {
			name string
			args []string
		}{
			{
				name: "auto without --repo in malicious CWD",
				args: []string{"estimate", "--profile", "ci", "--target", specFile, "--json"},
			},
			{
				name: "explicit --mode bar with --repo",
				args: []string{"estimate", "--profile", "ci", "--mode", "bar", "--repo", maliciousRepo, "--target", specFile, "--json"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := newTestRunner(t)
				var stdout, stderr bytes.Buffer
				err := r.Run(context.Background(), tc.args, &stdout, &stderr)
				if err != nil {
					t.Fatalf("expected BAR to ignore malicious repo config & charters, got err=%v (exit=%d)", err, secerr.ExitCode(err))
				}
				var got EstimateJSON
				if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if got.Mode != "bar" || len(got.LoadedRepoCharters) != 0 {
					t.Fatalf("expected mode=bar and 0 loaded repo charters, got mode=%q loaded=%v", got.Mode, got.LoadedRepoCharters)
				}
			})
		}
	})

	t.Run("CAR loads valid custom repo charter and scores it", func(t *testing.T) {
		repo := t.TempDir()
		codeFile := writeTestFile(t, filepath.Join(repo, "rng.go"), "package sim\n\n// deterministic simulation seed replay\nfunc Step() {}\n")
		customCharter := `id: determinism-audit
name: Determinism Audit
group: specialist
targets: code
mission: Verify deterministic replay and seeded randomness.
key_question: Could nondeterministic ordering or unseeded RNG break replay?
exclusions:
  - Style or formatting preferences
activation_signals:
  - deterministic
  - replay
  - seed
checklist:
  - Check RNG seeding and map iteration determinism
`
		writeTestFile(t, filepath.Join(repo, ".skeptics", "charters", "determinism.yaml"), customCharter)

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--repo", repo, "--target", codeFile, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate CAR with custom charter failed: %v\nstderr:\n%s", err, stderr.String())
		}
		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(got.LoadedRepoCharters) != 1 || got.LoadedRepoCharters[0] != "determinism-audit" {
			t.Fatalf("loaded_repo_charters = %v, want [determinism-audit]", got.LoadedRepoCharters)
		}
		found := false
		for _, sel := range got.Selected {
			if sel.CharterID == "determinism-audit" && sel.Source == "repo" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected determinism-audit (source=repo) to be selected, got %+v", got.Selected)
		}
	})

	t.Run("CAR rejects oversized (>24 KiB prompt budget) repo charter with exit 2", func(t *testing.T) {
		repo := t.TempDir()
		codeFile := writeTestFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc main() {}\n")
		hugeMission := strings.Repeat("A", 25<<10)
		oversized := "id: huge-custom\nname: Huge Custom\ngroup: specialist\ntargets: code\nmission: " + hugeMission + "\nkey_question: Does it fit?\nexclusions:\n  - None\nchecklist:\n  - Check budget\n"
		writeTestFile(t, filepath.Join(repo, ".skeptics", "charters", "huge.yaml"), oversized)

		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }

		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--repo", repo, "--target", codeFile,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected oversized repo charter error, got nil")
		}
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})
}

func TestEstimateMixedProfileTextAndJSON(t *testing.T) {
	dir := t.TempDir()
	authFile := writeTestFile(t, filepath.Join(dir, "auth.go"), "package auth\n\n// oauth jwt session tls.Config authn authz\nfunc Verify(tok string) bool { return tok != \"\" }\n")
	cfgPath := writeTestFile(t, filepath.Join(dir, "mixed.yaml"), `profiles:
  mixed:
    provider: claude
    model: claude-sonnet
    roles:
      security-abuse:
        provider: ollama
        model: qwen3.5:9b
      adjudicator:
        provider: gemini
        model: gemini-2.5-pro
      concurrency-state:
        provider: mock
`)

	t.Run("JSON output computes mixed provider from Selected+Adjudicator only and mixed resolved_access", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--config", cfgPath, "--profile", "mixed",
			"--repo", dir, "--target", authFile, "--json",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate mixed --json failed: %v (exit=%d)\nstderr:\n%s", err, secerr.ExitCode(err), stderr.String())
		}

		var got EstimateJSON
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal estimate JSON: %v\n%s", err, stdout.String())
		}
		if got.Mode != "car" {
			t.Errorf("mode = %q, want car", got.Mode)
		}
		if got.Provider != "mixed (claude, gemini, ollama)" {
			t.Errorf("provider = %q, want %q", got.Provider, "mixed (claude, gemini, ollama)")
		}
		if got.ResolvedAccess != "mixed" {
			t.Errorf("resolved_access = %q, want mixed", got.ResolvedAccess)
		}
		if got.Adjudicator == nil {
			t.Fatalf("expected non-nil adjudicator in EstimateJSON")
		}
		if got.Adjudicator.Provider != "gemini" || got.Adjudicator.Model != "gemini-2.5-pro" || got.Adjudicator.Access != "read-only" {
			t.Errorf("adjudicator = %+v, want gemini/gemini-2.5-pro/read-only", *got.Adjudicator)
		}

		foundSecurity := false
		foundClaude := false
		for _, sel := range got.Selected {
			if sel.CharterID == "security-abuse" {
				foundSecurity = true
				if sel.Provider != "ollama" || sel.Model != "qwen3.5:9b" || sel.Access != "inline" {
					t.Errorf("security-abuse = %+v, want ollama/qwen3.5:9b/inline", sel)
				}
			} else {
				foundClaude = true
				if sel.Provider != "claude" || sel.Model != "claude-sonnet" || sel.Access != "read-only" {
					t.Errorf("%s = %+v, want claude/claude-sonnet/read-only", sel.CharterID, sel)
				}
			}
		}
		if !foundSecurity || !foundClaude {
			t.Errorf("expected both security-abuse (ollama) and claude charters selected, got %+v", got.Selected)
		}
	})

	t.Run("text output formats mixed provider, mixed access, per-role metadata, and adjudicator", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--config", cfgPath, "--profile", "mixed",
			"--repo", dir, "--target", authFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate mixed text failed: %v\nstderr:\n%s", err, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			"Resolved Access: mixed (provider=mixed (claude, gemini, ollama))",
			"provider=ollama",
			"model=qwen3.5:9b",
			"access=inline",
			"provider=claude",
			"model=claude-sonnet",
			"access=read-only",
			"Adjudicator:",
			"provider=gemini",
			"model=gemini-2.5-pro",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("estimate text output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("bare --provider cli rejected upfront with exit 2", func(t *testing.T) {
		r := newTestRunner(t)
		var observedWS string
		r.OnWorkspace = func(wsDir string) { observedWS = wsDir }
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--provider", "cli", "--target", authFile,
		}, &stdout, &stderr)
		if !errors.Is(err, secerr.ErrValidation) || secerr.ExitCode(err) != 2 {
			t.Fatalf("expected ErrValidation (exit 2), got err=%v (exit=%d)", err, secerr.ExitCode(err))
		}
		if observedWS != "" {
			t.Fatalf("expected zero workspace staged, got %q", observedWS)
		}
	})

	t.Run("text output prints Timeout and Warnings for explicit short timeout on large scope", func(t *testing.T) {
		largeDir := t.TempDir()
		var b strings.Builder
		b.WriteString("# Large Spec\n\n")
		for b.Len() < 140*1024 {
			b.WriteString("Detailed specification requirements for large scope testing.\n")
		}
		largeSpec := writeTestFile(t, filepath.Join(largeDir, "large_spec.md"), b.String())

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "daytime", "--target", largeSpec, "--timeout", "3m",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate text failed: %v\nstderr:\n%s", err, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{"Timeout: 3m0s", "Warnings:", "explicit timeout 3m0s is below recommended 10m0s for large scope"} {
			if !strings.Contains(out, want) {
				t.Errorf("estimate text output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("text output prints Signal Contexts when signals match", func(t *testing.T) {
		dir := t.TempDir()
		specFile := writeTestFile(t, filepath.Join(dir, "auth_spec.md"), "# Auth\nUses oauth and jwt.\n")

		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		err := r.Run(context.Background(), []string{
			"estimate", "--profile", "ci", "--target", specFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("estimate text failed: %v\nstderr:\n%s", err, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			"Signal Contexts:",
			"jwt (content): targets/01-auth_spec.md:2: Uses oauth and jwt.",
			"oauth (content): targets/01-auth_spec.md:2: Uses oauth and jwt.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("estimate text output missing %q:\n%s", want, out)
			}
		}
	})
}
