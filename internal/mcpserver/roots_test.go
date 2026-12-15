package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

// makeDirLink creates a directory symlink, falling back to an NTFS junction
// via mklink /J on Windows when unprivileged symlink creation is disallowed.
func makeDirLink(t *testing.T, target, linkPath string) {
	t.Helper()
	if err := os.Symlink(target, linkPath); err == nil {
		return
	} else if runtime.GOOS != "windows" {
		t.Fatalf("os.Symlink(%q, %q) failed: %v", target, linkPath, err)
	}
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %q %q failed: %v\n%s", linkPath, target, err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func TestParseRootsValidation(t *testing.T) {
	// Empty slice -> inactive allowlist.
	al, err := ParseRoots(nil)
	if err != nil {
		t.Fatalf("ParseRoots(nil) unexpected error: %v", err)
	}
	if al.Active() {
		t.Fatal("expected inactive allowlist for empty roots")
	}

	// Empty and whitespace entries rejected with ErrValidation.
	for _, bad := range []string{"", "   ", "\t\n"} {
		if _, err := ParseRoots([]string{bad}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("ParseRoots(%q) expected ErrValidation, got: %v", bad, err)
		}
	}

	// Non-existent path rejected with ErrValidation.
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := ParseRoots([]string{missing}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("ParseRoots(missing) expected ErrValidation, got: %v", err)
	}

	// Regular file rejected with ErrValidation.
	filePath := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRoots([]string{filePath}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("ParseRoots(regular file) expected ErrValidation, got: %v", err)
	}
}

func TestRootAllowlistSymlinkedRootAcceptsAbsAndCanon(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real_root")
	if err := os.Mkdir(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(realRoot, "spec.md")
	if err := os.WriteFile(targetFile, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkRoot := filepath.Join(base, "link_root")
	makeDirLink(t, realRoot, linkRoot)

	al, err := ParseRoots([]string{linkRoot})
	if err != nil {
		t.Fatalf("ParseRoots(linkRoot) failed: %v", err)
	}

	expectedCanon, err := evidence.CanonicalizePath(targetFile)
	if err != nil {
		t.Fatalf("CanonicalizePath(targetFile) failed: %v", err)
	}

	// Access via absRoot (through the symlinked root).
	gotViaAbs, err := al.ResolveAndCheck(filepath.Join(linkRoot, "spec.md"))
	if err != nil {
		t.Fatalf("ResolveAndCheck via absRoot failed: %v", err)
	}
	if gotViaAbs != expectedCanon {
		t.Fatalf("got %q, want %q", gotViaAbs, expectedCanon)
	}

	// Access via canonRoot.
	gotViaCanon, err := al.ResolveAndCheck(expectedCanon)
	if err != nil {
		t.Fatalf("ResolveAndCheck via canonRoot failed: %v", err)
	}
	if gotViaCanon != expectedCanon {
		t.Fatalf("got %q, want %q", gotViaCanon, expectedCanon)
	}

	// Missing leaf under real subdir of symlinked root returns ErrValidation (not ErrTrustBoundary).
	_, err = al.ResolveAndCheck(filepath.Join(linkRoot, "missing.md"))
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for missing leaf inside symlinked root, got: %v", err)
	}
}

func TestRootAllowlistNoExistenceOracleAndNoHostLeakage(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideExisting := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideExisting, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideMissing := filepath.Join(outside, "nonexistent.txt")

	al, err := ParseRoots([]string{root})
	if err != nil {
		t.Fatal(err)
	}

	// Both existing and missing outside-root paths must fail identically with ErrTrustBoundary.
	for _, cand := range []string{outsideExisting, outsideMissing} {
		_, err := al.ResolveAndCheck(cand)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ResolveAndCheck(%q) expected ErrTrustBoundary, got: %v", cand, err)
		}
		if strings.Contains(err.Error(), root) {
			t.Fatalf("error leaked configured root %q: %v", root, err)
		}
	}

	// Symlink escape inside root must NOT leak resolved target host path in error message.
	escapeLink := filepath.Join(root, "escape_dir")
	makeDirLink(t, outside, escapeLink)

	candExistingViaLink := filepath.Join(escapeLink, "secret.txt")
	_, err = al.ResolveAndCheck(candExistingViaLink)
	if !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf("expected ErrTrustBoundary on symlink escape, got: %v", err)
	}
	if strings.Contains(err.Error(), outside) {
		t.Fatalf("error leaked resolved outside target %q: %v", outside, err)
	}

	// Intermediate symlink escape to non-existent leaf must ALSO return ErrTrustBoundary
	// (closing outside-root existence oracle).
	candMissingViaLink := filepath.Join(escapeLink, "nonexistent.txt")
	_, err = al.ResolveAndCheck(candMissingViaLink)
	if !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf("expected ErrTrustBoundary on intermediate symlink escape to missing leaf, got: %v", err)
	}
	if strings.Contains(err.Error(), outside) {
		t.Fatalf("error leaked resolved outside target %q: %v", outside, err)
	}

	// Intermediate dangling symlink/junction must ALSO return ErrTrustBoundary.
	ephemeralOutside := filepath.Join(outside, "ephemeral")
	if err := os.Mkdir(ephemeralOutside, 0o755); err != nil {
		t.Fatal(err)
	}
	danglingLink := filepath.Join(root, "dangling")
	makeDirLink(t, ephemeralOutside, danglingLink)
	if err := os.Remove(ephemeralOutside); err != nil {
		t.Fatal(err)
	}

	for _, cand := range []string{danglingLink, filepath.Join(danglingLink, "sub")} {
		_, err := al.ResolveAndCheck(cand)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ResolveAndCheck(%q) expected ErrTrustBoundary on dangling link, got: %v", cand, err)
		}
		if strings.Contains(err.Error(), ephemeralOutside) {
			t.Fatalf("error leaked dangling target %q: %v", ephemeralOutside, err)
		}
	}
}

func TestRootAllowlistPrefixCollisionTraversalAndWindows2HopJunction(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	projEvil := filepath.Join(base, "proj-evil")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(projEvil, 0o755); err != nil {
		t.Fatal(err)
	}
	evilFile := filepath.Join(projEvil, "secret.go")
	if err := os.WriteFile(evilFile, []byte("package evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	al, err := ParseRoots([]string{proj})
	if err != nil {
		t.Fatal(err)
	}

	// Prefix collision (/tmp/proj-evil vs /tmp/proj).
	if _, err := al.ResolveAndCheck(evilFile); !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf("prefix collision expected ErrTrustBoundary, got: %v", err)
	}

	// .. traversal out of root.
	traversal := filepath.Join(proj, "..", "proj-evil", "secret.go")
	if _, err := al.ResolveAndCheck(traversal); !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf(".. traversal expected ErrTrustBoundary, got: %v", err)
	}

	// Windows 2-hop chained NTFS junction escape: proj\j1 -> proj\j2 -> proj-evil.
	if runtime.GOOS == "windows" {
		j2 := filepath.Join(proj, "j2")
		j1 := filepath.Join(proj, "j1")
		cmd2 := exec.Command("cmd", "/c", "mklink", "/J", j2, projEvil)
		if out, err := cmd2.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J j2 failed: %v\n%s", err, string(out))
		}
		t.Cleanup(func() { _ = os.Remove(j2) })

		cmd1 := exec.Command("cmd", "/c", "mklink", "/J", j1, j2)
		if out, err := cmd1.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J j1 failed: %v\n%s", err, string(out))
		}
		t.Cleanup(func() { _ = os.Remove(j1) })

		cand := filepath.Join(j1, "secret.go")
		if _, err := al.ResolveAndCheck(cand); !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("2-hop NTFS junction escape expected ErrTrustBoundary, got: %v", err)
		}
	}
}

type modeTrackingBackend struct {
	modeCalled   bool
	lastModeReq  service.ModeCheckRequest
	modeToReturn evidence.Mode
	modeErr      error
}

func (b *modeTrackingBackend) ValidateTrustedConfig(string) error { return nil }
func (b *modeTrackingBackend) ResolveEffectiveMode(req service.ModeCheckRequest) (evidence.Mode, error) {
	b.modeCalled = true
	b.lastModeReq = req
	return b.modeToReturn, b.modeErr
}
func (b *modeTrackingBackend) Review(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
	return service.ReviewOutput{}, nil
}
func (b *modeTrackingBackend) Estimate(context.Context, service.EstimateRequest, io.Writer) (service.EstimateJSON, error) {
	return service.EstimateJSON{}, nil
}
func (b *modeTrackingBackend) Probe(context.Context, service.ProbeRequest, io.Writer) (service.ProbeResult, error) {
	return service.ProbeResult{}, nil
}
func (b *modeTrackingBackend) ListCharters(service.ListChartersRequest) (service.ListChartersResult, error) {
	return service.ListChartersResult{}, nil
}

func TestResolveAndCheckStagePathsOrderingAndImplicitCWD(t *testing.T) {
	allowedRoot := t.TempDir()
	outsideDir := t.TempDir()

	specFile := filepath.Join(allowedRoot, "design.md")
	if err := os.WriteFile(specFile, []byte("# Design\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	codeFile := filepath.Join(allowedRoot, "main.go")
	if err := os.WriteFile(codeFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "outside.md")
	if err := os.WriteFile(outsideFile, []byte("# Outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Move process CWD outside allowedRoot to test implicit-CWD guard.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(outsideDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// 1. Out-of-root target MUST be rejected BEFORE ResolveEffectiveMode is called.
	t.Run("explicit_target_rejected_before_ResolveEffectiveMode", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeBAR}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, fb, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err = srv.resolveAndCheckStagePaths("", []string{outsideFile}, nil, "", "auto", "")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary, got: %v", err)
		}
		if fb.modeCalled {
			t.Fatal("ResolveEffectiveMode MUST NOT be called when explicit target fails allowlist")
		}
	})

	// 2. repo == "" + CAR mode fails with ErrTrustBoundary when CWD is outside --root.
	t.Run("implicit_cwd_rejected_for_CAR", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeCAR}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, fb, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err = srv.resolveAndCheckStagePaths("", []string{codeFile}, nil, "", "auto", "")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary for implicit CWD in CAR mode, got: %v", err)
		}
		if !fb.modeCalled {
			t.Fatal("expected ResolveEffectiveMode to be called for repo==\"\" with empty diff")
		}
		// Verify canonicalized target was passed to ResolveEffectiveMode.
		canonCode, _ := evidence.CanonicalizePath(codeFile)
		if len(fb.lastModeReq.Targets) != 1 || fb.lastModeReq.Targets[0] != canonCode {
			t.Fatalf("ResolveEffectiveMode targets = %v, want [%q]", fb.lastModeReq.Targets, canonCode)
		}
	})

	// 3. repo == "" + non-empty diff fails with ErrTrustBoundary when CWD is outside --root.
	t.Run("implicit_cwd_rejected_for_diff", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeBAR}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, fb, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err = srv.resolveAndCheckStagePaths("", []string{specFile}, nil, "HEAD~1..HEAD", "auto", "")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary for implicit CWD with diff, got: %v", err)
		}
	})

	// 4. repo == "" + mode: "auto" on .md spec succeeds when CWD is outside --root (resolves to BAR via real Service).
	t.Run("implicit_cwd_allowed_for_BAR_spec_auto", func(t *testing.T) {
		realSvc := &service.Service{
			LoadOptionsHook: func(opts *config.LoadOptions) {
				opts.DisableUserConfig = true
				opts.Getenv = func(string) string { return "" }
			},
		}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, realSvc, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, resolvedTargets, _, resolvedMode, _, err := srv.resolveAndCheckStagePaths("", []string{specFile}, nil, "", "auto", "")
		if err != nil {
			t.Fatalf("expected BAR auto spec review to succeed when CWD is outside --root, got: %v", err)
		}
		if resolvedMode != string(evidence.ModeBAR) {
			t.Fatalf("resolvedMode = %q, want %q (pinned BAR to prevent downstream CWD flip)", resolvedMode, evidence.ModeBAR)
		}
		canonSpec, _ := evidence.CanonicalizePath(specFile)
		if len(resolvedTargets) != 1 || resolvedTargets[0] != canonSpec {
			t.Fatalf("resolvedTargets = %v, want [%q]", resolvedTargets, canonSpec)
		}
	})

	// 5. Whitespace-only diff: "   " does NOT trigger implicit-CWD guard for BAR spec.
	t.Run("whitespace_diff_does_not_trigger_implicit_cwd", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeBAR}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, fb, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err = srv.resolveAndCheckStagePaths("", []string{specFile}, nil, "   \t  ", "auto", "")
		if err != nil {
			t.Fatalf("expected whitespace-only diff not to trigger implicit-CWD guard, got: %v", err)
		}
	})

	// 6. Active --root allowlist, CWD outside allowlist, .go target inside allowlist, no repo:
	//    kind="code" resolves to BAR with no error; kind="auto" fails with ErrTrustBoundary.
	t.Run("code_target_no_repo_kind_code_vs_auto_outside_cwd", func(t *testing.T) {
		realSvc := &service.Service{
			LoadOptionsHook: func(opts *config.LoadOptions) {
				opts.DisableUserConfig = true
				opts.Getenv = func(string) string { return "" }
			},
		}
		srv, err := NewServer(Config{Roots: []string{allowedRoot}}, realSvc, io.Discard)
		if err != nil {
			t.Fatal(err)
		}

		_, _, _, resolvedMode, _, err := srv.resolveAndCheckStagePaths("", []string{codeFile}, nil, "", "auto", "code")
		if err != nil {
			t.Fatalf("kind=code with .go target inside allowlist and no repo expected no error, got: %v", err)
		}
		if resolvedMode != string(evidence.ModeBAR) {
			t.Fatalf("kind=code resolvedMode = %q, want %q", resolvedMode, evidence.ModeBAR)
		}

		_, _, _, _, _, err = srv.resolveAndCheckStagePaths("", []string{codeFile}, nil, "", "auto", "auto")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("kind=auto with .go target inside allowlist, no repo, and CWD outside allowlist expected ErrTrustBoundary, got: %v", err)
		}
	})
}

func TestRootAllowlistWindowsMixedCaseMissingLeaf(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only case-folding test")
	}
	root := t.TempDir()
	al, err := ParseRoots([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	missingMixedCase := filepath.Join(strings.ToLower(root), "does-not-exist.go")
	_, err = al.ResolveAndCheck(missingMixedCase)
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for genuinely missing leaf with differing Windows case, got: %v", err)
	}
}

func TestRootAllowlistRootPolicy(t *testing.T) {
	// Nil/inactive allowlist returns Enforce: false.
	var nilAL *RootAllowlist
	if pol := nilAL.RootPolicy(); pol.Enforce || len(pol.Roots) != 0 {
		t.Fatalf("nil RootAllowlist.RootPolicy() = %+v, want Enforce:false, empty Roots", pol)
	}

	r1 := t.TempDir()
	r2 := t.TempDir()
	al, err := ParseRoots([]string{r1, r2})
	if err != nil {
		t.Fatalf("ParseRoots failed: %v", err)
	}

	c1, err := evidence.CanonicalizePath(r1)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := evidence.CanonicalizePath(r2)
	if err != nil {
		t.Fatal(err)
	}

	pol := al.RootPolicy()
	if !pol.Enforce {
		t.Fatalf("expected Enforce=true, got false")
	}
	if len(pol.Roots) != 2 || pol.Roots[0] != c1 || pol.Roots[1] != c2 {
		t.Fatalf("pol.Roots = %v, want [%q, %q]", pol.Roots, c1, c2)
	}

	// Mutating returned slice must not affect subsequent RootPolicy() calls.
	pol.Roots[0] = "mutated"
	pol2 := al.RootPolicy()
	if pol2.Roots[0] != c1 {
		t.Fatalf("RootPolicy() did not clone Roots: got %q, want %q", pol2.Roots[0], c1)
	}
}

func TestRootAllowlistAllowedRootsHint_SevenRootsCapAndSanitization(t *testing.T) {
	base := t.TempDir()
	rawDirs := make([]string, 7)
	canonDirs := make([]string, 7)
	// Create in unsorted order to verify deterministic lexicographical sorting.
	names := []string{"root-g", "root-b", "root-f", "root-a", "root-e", "root-c", "root-d"}
	for i, name := range names {
		d := filepath.Join(base, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		rawDirs[i] = d
		c, err := evidence.CanonicalizePath(d)
		if err != nil {
			t.Fatal(err)
		}
		canonDirs[i] = c
	}

	al, err := ParseRoots(rawDirs)
	if err != nil {
		t.Fatalf("ParseRoots failed: %v", err)
	}

	hint := al.AllowedRootsHint()
	sort.Strings(canonDirs)

	if !strings.Contains(hint, "move or reference files inside an allowed --root directory") {
		t.Fatalf("hint missing base guidance: %q", hint)
	}
	if !strings.Contains(hint, "allowed roots: ") {
		t.Fatalf("hint missing allowed roots prefix: %q", hint)
	}
	if !strings.Contains(hint, "(+2 more)") {
		t.Fatalf("hint missing (+2 more) suffix for 7 roots: %q", hint)
	}

	// First 5 sorted roots must appear in order, quoted with %q; 6th and 7th must NOT appear.
	prevIdx := -1
	for i := 0; i < 5; i++ {
		q := strconv.Quote(canonDirs[i])
		idx := strings.Index(hint, q)
		if idx < 0 {
			t.Fatalf("hint missing sorted root[%d] %s: %q", i, q, hint)
		}
		if idx <= prevIdx {
			t.Fatalf("hint roots not sorted lexicographically: %s appeared before previous root in %q", q, hint)
		}
		prevIdx = idx
	}
	for i := 5; i < 7; i++ {
		if strings.Contains(hint, canonDirs[i]) {
			t.Fatalf("hint must cap at 5 roots, but included root[%d] %q in %q", i, canonDirs[i], hint)
		}
	}

	// Newline / control / U+2028 sanitization in root entry.
	hostileAL := &RootAllowlist{
		roots: []rootEntry{
			{canonRoot: "/tmp/evil\n## Injected\r\u2028root"},
		},
	}
	sanitized := hostileAL.AllowedRootsHint()
	if strings.ContainsAny(sanitized, "\r\n\u2028\u2029") {
		t.Fatalf("AllowedRootsHint must be single-line sanitized, got %q", sanitized)
	}
	if strings.Contains(sanitized, `\n`) || strings.Contains(sanitized, `\r`) {
		t.Fatalf("AllowedRootsHint should strip control/newline runes before quoting, got %q", sanitized)
	}
}

// TestResolveAndCheckStagePaths_RepoRelativeTargetsRulesTraversalSymlinkAndHint
// runs serially (no t.Parallel) because it mutates process CWD.
func TestResolveAndCheckStagePaths_RepoRelativeTargetsRulesTraversalSymlinkAndHint(t *testing.T) {
	base := t.TempDir()
	allowedRoot := filepath.Join(base, "allowed")
	worktree := filepath.Join(allowedRoot, "worktree")
	cwdDir := filepath.Join(base, "outside-cwd")
	outsideDir := filepath.Join(base, "outside")
	for _, d := range []string{
		filepath.Join(worktree, "docs"),
		cwdDir,
		outsideDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	targetFile := filepath.Join(worktree, "docs", "plan.md")
	ruleFile := filepath.Join(worktree, "docs", "rulings.md")
	outsideSecret := filepath.Join(outsideDir, "secret.md")
	outsideCWDOnly := filepath.Join(cwdDir, "cwd-secret.md")
	for p, body := range map[string]string{
		targetFile:     "# Plan\nWORKTREE_PLAN\n",
		ruleFile:       "# Rulings\nWORKTREE_RULE\n",
		outsideSecret:  "TOP_SECRET\n",
		outsideCWDOnly: "CWD_OUTSIDE_SECRET\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwdDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	fb := &modeTrackingBackend{modeToReturn: evidence.ModeCAR}
	srv, err := NewServer(Config{Roots: []string{allowedRoot}}, fb, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	canonRoot, err := evidence.CanonicalizePath(allowedRoot)
	if err != nil {
		t.Fatal(err)
	}
	canonWorktree, err := evidence.CanonicalizePath(worktree)
	if err != nil {
		t.Fatal(err)
	}
	canonTarget, err := evidence.CanonicalizePath(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	canonRule, err := evidence.CanonicalizePath(ruleFile)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Repo-relative targets AND rules resolve cleanly and forward canonical absolute paths.
	t.Run("repo_relative_targets_and_rules_resolve_canonical", func(t *testing.T) {
		gotRepo, gotTargets, gotRules, _, gotWarns, err := srv.resolveAndCheckStagePaths(
			worktree,
			[]string{"docs/plan.md"},
			[]string{"docs/rulings.md"},
			"", "car", "",
		)
		if err != nil {
			t.Fatalf("resolveAndCheckStagePaths failed: %v", err)
		}
		if gotRepo != canonWorktree {
			t.Fatalf("resolvedRepo = %q, want %q", gotRepo, canonWorktree)
		}
		if len(gotTargets) != 1 || gotTargets[0] != canonTarget {
			t.Fatalf("resolvedTargets = %v, want [%q]", gotTargets, canonTarget)
		}
		if len(gotRules) != 1 || gotRules[0] != canonRule {
			t.Fatalf("resolvedRules = %v, want [%q]", gotRules, canonRule)
		}
		if len(gotWarns) != 0 {
			t.Fatalf("unexpected fallback warnings: %v", gotWarns)
		}
	})

	// 2. Lexical traversal in targets AND rules fails closed with ErrTrustBoundary + allowed roots hint + raw -> repoJoined.
	t.Run("lexical_traversal_targets_and_rules_blocked_with_hint", func(t *testing.T) {
		_, _, _, _, _, err := srv.resolveAndCheckStagePaths(
			worktree,
			[]string{"../../outside/secret.md"},
			[]string{"../../outside/secret.md"},
			"", "car", "",
		)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary, got: %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, strconv.Quote(canonRoot)) {
			t.Fatalf("ErrTrustBoundary missing quoted allowed root %s: %s", strconv.Quote(canonRoot), msg)
		}
		if !strings.Contains(msg, "->") {
			t.Fatalf("ErrTrustBoundary missing raw -> repoJoined detail: %s", msg)
		}
		if !strings.Contains(msg, "rules[0]") || !strings.Contains(msg, "targets[0]") {
			t.Fatalf("ErrTrustBoundary should report both targets[0] and rules[0]: %s", msg)
		}
	})

	// 3. Real symlink escape <worktree>/docs/evil.md -> <outside>/secret.md fails closed with ErrTrustBoundary.
	// NEVER skipped on Linux; only skip on Windows if os.Symlink fails due to privilege restrictions.
	t.Run("symlink_escape_target_and_rule_blocked", func(t *testing.T) {
		evilLink := filepath.Join(worktree, "docs", "evil.md")
		if err := os.Symlink(outsideSecret, evilLink); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("skipping file symlink test on Windows without symlink privilege: %v", err)
			}
			t.Fatalf("os.Symlink failed on %s: %v", runtime.GOOS, err)
		}
		t.Cleanup(func() { _ = os.Remove(evilLink) })

		for _, tc := range []struct {
			name    string
			targets []string
			rules   []string
		}{
			{"target_symlink", []string{"docs/evil.md"}, nil},
			{"rule_symlink", []string{"docs/plan.md"}, []string{"docs/evil.md"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, _, _, _, err := srv.resolveAndCheckStagePaths(worktree, tc.targets, tc.rules, "", "car", "")
				if !errors.Is(err, secerr.ErrTrustBoundary) {
					t.Fatalf("%s: expected ErrTrustBoundary, got: %v", tc.name, err)
				}
				if strings.Contains(err.Error(), outsideDir) {
					t.Fatalf("%s: error leaked outside symlink target %q: %v", tc.name, outsideDir, err)
				}
			})
		}
	})

	// 4. Outside-root rules path emits ErrTrustBoundary with %q-quoted allowed roots hint.
	t.Run("outside_root_rule_includes_allowed_roots_hint", func(t *testing.T) {
		_, _, _, _, _, err := srv.resolveAndCheckStagePaths(
			worktree,
			[]string{"docs/plan.md"},
			[]string{outsideSecret},
			"", "car", "",
		)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary, got: %v", err)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("allowed roots: %s", strconv.Quote(canonRoot))) {
			t.Fatalf("expected allowed roots hint with %s, got: %v", strconv.Quote(canonRoot), err)
		}
	})

	// 5. No outside-root CWD existence oracle (A-014 & A-004):
	// When CWD is outside --root, an existing CWD-only file and a missing file must NOT
	// leak whether the CWD-only file exists outside --root.
	t.Run("no_outside_root_cwd_existence_oracle", func(t *testing.T) {
		_, _, _, _, _, errExisting := srv.resolveAndCheckStagePaths(worktree, []string{"cwd-secret.md"}, nil, "", "car", "")
		_, _, _, _, _, errMissing := srv.resolveAndCheckStagePaths(worktree, []string{"cwd-nonexistent.md"}, nil, "", "car", "")
		if !errors.Is(errExisting, secerr.ErrValidation) || !errors.Is(errMissing, secerr.ErrValidation) {
			t.Fatalf("expected both to fail uniformly with ErrValidation (repo-joined missing), got existing=%v missing=%v", errExisting, errMissing)
		}
		if strings.Contains(errExisting.Error(), cwdDir) {
			t.Fatalf("error leaked outside CWD path %q: %v", cwdDir, errExisting)
		}
		normExisting := strings.ReplaceAll(errExisting.Error(), "cwd-secret.md", "<FILE>")
		normMissing := strings.ReplaceAll(errMissing.Error(), "cwd-nonexistent.md", "<FILE>")
		if normExisting != normMissing {
			t.Fatalf("outside-root CWD existence oracle: errors differ after normalizing filename:\n existing: %s\n  missing: %s", normExisting, normMissing)
		}

		// A-004: When CWD is INSIDE --root and contains a matching relative file,
		// a repoJoined path that lexically escapes --root MUST still fail closed with
		// ErrTrustBoundary BEFORE os.Lstat or CWD fallback, regardless of whether the
		// outside-root target exists.
		inRootCWD := filepath.Join(allowedRoot, "deep", "nested", "cwd")
		inRootFallbackDir := filepath.Join(allowedRoot, "deep", "outside")
		for _, d := range []string{inRootCWD, inRootFallbackDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"secret.md", "absent.md"} {
			if err := os.WriteFile(filepath.Join(inRootFallbackDir, name), []byte("IN_ROOT_CWD_FALLBACK\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		prevWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(inRootCWD); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(prevWD) })

		_, _, _, _, _, errOutExist := srv.resolveAndCheckStagePaths(worktree, []string{"../../outside/secret.md"}, nil, "", "car", "")
		_, _, _, _, _, errOutMissing := srv.resolveAndCheckStagePaths(worktree, []string{"../../outside/absent.md"}, nil, "", "car", "")
		if !errors.Is(errOutExist, secerr.ErrTrustBoundary) || !errors.Is(errOutMissing, secerr.ErrTrustBoundary) {
			t.Fatalf("expected both outside-root repoJoined paths to fail with ErrTrustBoundary (even with in-root CWD fallback), got existing=%v missing=%v", errOutExist, errOutMissing)
		}
		normOutExist := strings.ReplaceAll(errOutExist.Error(), "secret.md", "<FILE>")
		normOutMissing := strings.ReplaceAll(errOutMissing.Error(), "absent.md", "<FILE>")
		if normOutExist != normOutMissing {
			t.Fatalf("in-root CWD fallback existence oracle: errors differ after normalizing filename:\n existing: %s\n  missing: %s", normOutExist, normOutMissing)
		}
	})
}
