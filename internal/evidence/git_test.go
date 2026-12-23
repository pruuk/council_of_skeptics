package evidence

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func runGitHelper(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitHelper(t, dir, "init", "-b", "main")
	runGitHelper(t, dir, "config", "user.name", "Test")
	runGitHelper(t, dir, "config", "user.email", "test@example.com")
	// Disable autocrlf so diffs are deterministic across OSes.
	runGitHelper(t, dir, "config", "core.autocrlf", "false")
	return dir
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGitDiffModesAndSecretExclusion(t *testing.T) {
	repo := initTestRepo(t)
	writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc main() {}\n")
	writeTestFile(t, filepath.Join(repo, ".env"), "SECRET=initial\n")
	writeTestFile(t, filepath.Join(repo, "sub", ".ENV"), "SUB_SECRET=initial\n")
	runGitHelper(t, repo, "add", ".")
	runGitHelper(t, repo, "commit", "-m", "initial")

	// Commit 2 for range diff.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc main() { println(1) }\n")
	writeTestFile(t, filepath.Join(repo, ".env"), "SECRET=commit2\n")
	runGitHelper(t, repo, "add", ".")
	runGitHelper(t, repo, "commit", "-m", "second")

	// Staged change.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc main() { println(2) }\n")
	writeTestFile(t, filepath.Join(repo, "sub", ".ENV"), "SUB_SECRET=staged\n")
	runGitHelper(t, repo, "add", ".")

	// Working-tree change.
	writeTestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc main() { println(3) }\n")
	writeTestFile(t, filepath.Join(repo, ".env"), "SECRET=working\n")

	runner := newSafeGitRunner(RootPolicy{})
	ctx := context.Background()

	// 1. Range diff HEAD~1..HEAD
	rangeDiff, err := runner.Diff(ctx, repo, "HEAD~1..HEAD", 1<<20, nil)
	if err != nil {
		t.Fatalf("Diff(HEAD~1..HEAD) failed: %v", err)
	}
	if !strings.Contains(string(rangeDiff), "println(1)") {
		t.Errorf("expected println(1) in range diff:\n%s", string(rangeDiff))
	}
	if strings.Contains(string(rangeDiff), "SECRET=commit2") {
		t.Errorf("range diff leaked .env secret:\n%s", string(rangeDiff))
	}

	// 2. Staged diff
	stagedDiff, err := runner.Diff(ctx, repo, "staged", 1<<20, nil)
	if err != nil {
		t.Fatalf("Diff(staged) failed: %v", err)
	}
	if !strings.Contains(string(stagedDiff), "println(2)") {
		t.Errorf("expected println(2) in staged diff:\n%s", string(stagedDiff))
	}
	if strings.Contains(string(stagedDiff), "SUB_SECRET=staged") {
		t.Errorf("staged diff leaked sub/.ENV secret:\n%s", string(stagedDiff))
	}

	// 3. Working diff
	workingDiff, err := runner.Diff(ctx, repo, "working", 1<<20, nil)
	if err != nil {
		t.Fatalf("Diff(working) failed: %v", err)
	}
	if !strings.Contains(string(workingDiff), "println(3)") {
		t.Errorf("expected println(3) in working diff:\n%s", string(workingDiff))
	}
	if strings.Contains(string(workingDiff), "SECRET=working") {
		t.Errorf("working diff leaked .env secret:\n%s", string(workingDiff))
	}
}

func TestGitValidateDiffRefRejectsMaliciousRefs(t *testing.T) {
	badRefs := []string{
		"",
		"-u",
		"--ext-diff",
		"--output=/tmp/pwn",
		"HEAD --no-index",
		"HEAD\tmain",
		"HEAD\nmain",
		"HEAD\x00main",
		"HEAD\x1f",
	}
	for _, ref := range badRefs {
		err := validateDiffRef(ref)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("validateDiffRef(%q) = %v, want ErrValidation", ref, err)
		}
	}

	goodRefs := []string{"HEAD", "HEAD~1..HEAD", "main...feature/x", "v1.0.0"}
	for _, ref := range goodRefs {
		if err := validateDiffRef(ref); err != nil {
			t.Errorf("validateDiffRef(%q) unexpected error: %v", ref, err)
		}
	}
}

func TestGitScanConfigFailsClosedOnDangerousDirectives(t *testing.T) {
	cases := []struct {
		name   string
		append string
	}{
		{"filter_clean", "\n[filter \"evil\"]\n\tclean = echo pwned\n"},
		{"filter_smudge", "\n[filter \"evil\"]\n\tsmudge = echo pwned\n"},
		{"filter_process", "\n[filter \"evil\"]\n\tprocess = echo pwned\n"},
		{"diff_textconv", "\n[diff \"evil\"]\n\ttextconv = echo pwned\n"},
		{"diff_command", "\n[diff \"evil\"]\n\tcommand = echo pwned\n"},
		{"diff_external", "\n[diff]\n\texternal = echo pwned\n"},
		{"core_fsmonitor", "\n[core]\n\tfsmonitor = echo pwned\n"},
		{"core_sshCommand", "\n[core]\n\tsshCommand = echo pwned\n"},
		{"core_worktree", "\n[core]\n\tworktree = /tmp/evil\n"},
		{"core_gitProxy", "\n[core]\n\tgitProxy = echo pwned\n"},
		{"core_askPass", "\n[core]\n\taskPass = echo pwned\n"},
		{"credential_helper", "\n[credential]\n\thelper = !echo pwned\n"},
		{"remote_promisor", "\n[remote \"origin\"]\n\tpromisor = true\n"},
		{"extensions_partialClone", "\n[extensions]\n\tpartialClone = origin\n"},
		{"include", "\n[include]\n\tpath = /etc/passwd\n"},
		{"includeIf", "\n[includeIf \"gitdir:./\"]\n\tpath = evil.cfg\n"},
		{"mixed_case_include", "\n[InClUdE]\n\tpath = evil.cfg\n"},
		{"mixed_case_diff_external", "\n[DIFF]\n\tExternal = echo pwned\n"},
	}

	runner := newSafeGitRunner(RootPolicy{})
	ctx := context.Background()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := initTestRepo(t)
			writeTestFile(t, filepath.Join(repo, "a.txt"), "hello\n")
			runGitHelper(t, repo, "add", ".")
			runGitHelper(t, repo, "commit", "-m", "init")

			cfgPath := filepath.Join(repo, ".git", "config")
			f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(tc.append); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()

			_, err = runner.Diff(ctx, repo, "working", 1<<20, nil)
			if !errors.Is(err, secerr.ErrTrustBoundary) {
				t.Fatalf("Diff with %s: got %v, want ErrTrustBoundary", tc.name, err)
			}

			_, err = runner.ListFiles(ctx, repo)
			if !errors.Is(err, secerr.ErrTrustBoundary) {
				t.Fatalf("ListFiles with %s: got %v, want ErrTrustBoundary", tc.name, err)
			}
		})
	}
}

func TestGitStripsInheritedGitEnv(t *testing.T) {
	repo := initTestRepo(t)
	writeTestFile(t, filepath.Join(repo, "a.txt"), "v1\n")
	runGitHelper(t, repo, "add", ".")
	runGitHelper(t, repo, "commit", "-m", "init")
	writeTestFile(t, filepath.Join(repo, "a.txt"), "v2\n")

	// Set a hostile GIT_EXTERNAL_DIFF that would fail or write a marker if executed.
	marker := filepath.Join(t.TempDir(), "pwned")
	t.Setenv("GIT_EXTERNAL_DIFF", "nonexistent_evil_binary_that_would_fail "+marker)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'diff.external=false'")

	runner := newSafeGitRunner(RootPolicy{})
	diff, err := runner.Diff(context.Background(), repo, "working", 1<<20, nil)
	if err != nil {
		t.Fatalf("Diff failed when hostile GIT_EXTERNAL_DIFF was in env: %v", err)
	}
	if !strings.Contains(string(diff), "+v2") {
		t.Errorf("expected +v2 in diff:\n%s", string(diff))
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("hostile GIT_EXTERNAL_DIFF appears to have executed")
	}
}

func TestGitDiffOverflowKillsPromptly(t *testing.T) {
	repo := initTestRepo(t)
	writeTestFile(t, filepath.Join(repo, "big.txt"), "start\n")
	runGitHelper(t, repo, "add", ".")
	runGitHelper(t, repo, "commit", "-m", "init")

	// Generate ~2 MiB diff.
	line := strings.Repeat("x", 1023) + "\n"
	big := strings.Repeat(line, 2048) // 2 MiB
	writeTestFile(t, filepath.Join(repo, "big.txt"), big)

	runner := newSafeGitRunner(RootPolicy{})
	start := time.Now()
	_, err := runner.Diff(context.Background(), repo, "working", 64<<10, nil)
	elapsed := time.Since(start)

	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation on diff overflow, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("diff overflow took too long (%v); possible pipe deadlock", elapsed)
	}
}

func TestGitListFilesHandlesSpacesUnicodeDeletedAndSubmodule(t *testing.T) {
	repo := initTestRepo(t)
	writeTestFile(t, filepath.Join(repo, "normal.txt"), "ok\n")
	writeTestFile(t, filepath.Join(repo, "dir with spaces", "file name.txt"), "spaces\n")
	writeTestFile(t, filepath.Join(repo, "café.txt"), "unicode\n")
	writeTestFile(t, filepath.Join(repo, "deleted.txt"), "will be deleted\n")
	writeTestFile(t, filepath.Join(repo, ".gitignore"), "ignored.log\n")
	writeTestFile(t, filepath.Join(repo, "ignored.log"), "skip me\n")
	writeTestFile(t, filepath.Join(repo, "untracked.txt"), "new\n")
	runGitHelper(t, repo, "add", "normal.txt", "dir with spaces/file name.txt", "café.txt", "deleted.txt", ".gitignore")
	runGitHelper(t, repo, "commit", "-m", "init")

	// Delete tracked file from working tree (still in index).
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}

	// Add a gitlink (submodule entry) in index via update-index without network.
	subRepo := initTestRepo(t)
	writeTestFile(t, filepath.Join(subRepo, "sub.txt"), "sub\n")
	runGitHelper(t, subRepo, "add", ".")
	runGitHelper(t, subRepo, "commit", "-m", "sub")
	subSHA := strings.TrimSpace(runGitHelper(t, subRepo, "rev-parse", "HEAD"))
	runGitHelper(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+subSHA+",submod")

	runner := newSafeGitRunner(RootPolicy{})
	files, err := runner.ListFiles(context.Background(), repo)
	if err != nil {
		t.Fatalf("ListFiles failed: %v", err)
	}

	wantPresent := []string{
		"normal.txt",
		"dir with spaces/file name.txt",
		"café.txt",
		"deleted.txt",
		"untracked.txt",
		"submod",
	}
	for _, w := range wantPresent {
		if !slices.Contains(files, w) {
			t.Errorf("ListFiles missing %q; got %v", w, files)
		}
	}
	if slices.Contains(files, "ignored.log") {
		t.Errorf("ListFiles included ignored.log; got %v", files)
	}
}

func TestGitRequiresDirectDotGit(t *testing.T) {
	parent := initTestRepo(t)
	sub := filepath.Join(parent, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(sub, "a.txt"), "hi\n")

	runner := newSafeGitRunner(RootPolicy{})
	if _, err := runner.ListFiles(context.Background(), sub); err == nil {
		t.Fatalf("expected error when repoRoot has no direct .git (must not walk up to parent)")
	}
}

func TestGitWorktreeGitfileContainment(t *testing.T) {
	// Test that a .git gitfile pointing outside repoRoot fails closed with ErrTrustBoundary.
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "config"), "[core]\n\tfsmonitor = evil\n")

	repo := t.TempDir()
	writeTestFile(t, filepath.Join(repo, ".git"), "gitdir: "+outside+"\n")

	runner := newSafeGitRunner(RootPolicy{})
	_, err := runner.ListFiles(context.Background(), repo)
	if !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf("expected ErrTrustBoundary for escaping gitdir, got: %v", err)
	}

	// Test valid contained gitfile + commondir scanning.
	repo2 := t.TempDir()
	commonDir := filepath.Join(repo2, ".realgit")
	wtDir := filepath.Join(commonDir, "worktrees", "wt1")
	writeTestFile(t, filepath.Join(commonDir, "config"), "[diff]\n\texternal = evil\n")
	writeTestFile(t, filepath.Join(wtDir, "config"), "[core]\n\trepositoryformatversion = 0\n")
	writeTestFile(t, filepath.Join(wtDir, "commondir"), "../..\n")
	writeTestFile(t, filepath.Join(repo2, ".git"), "gitdir: .realgit/worktrees/wt1\n")

	_, err = runner.ListFiles(context.Background(), repo2)
	if !errors.Is(err, secerr.ErrTrustBoundary) {
		t.Fatalf("expected ErrTrustBoundary for dangerous directive in commondir/config (os=%s), got: %v", runtime.GOOS, err)
	}
}

func TestGitNewCmdIncludesScopedSafeDirectory(t *testing.T) {
	repo := initTestRepo(t)
	canonRoot, err := canonicalRepoRoot(repo)
	if err != nil {
		t.Fatalf("canonicalRepoRoot failed: %v", err)
	}

	runner := newSafeGitRunner(RootPolicy{})
	cmd, err := runner.newCmd(context.Background(), repo, "status")
	if err != nil {
		t.Fatalf("newCmd failed: %v", err)
	}

	wantSafeDir := "safe.directory=" + filepath.ToSlash(canonRoot)
	found := false
	for i := 0; i < len(cmd.Args)-1; i++ {
		if cmd.Args[i] == "-c" && cmd.Args[i+1] == wantSafeDir {
			found = true
		}
		if cmd.Args[i+1] == "safe.directory=*" {
			t.Fatalf("newCmd must never pass wildcard safe.directory=*, got args: %v", cmd.Args)
		}
	}
	if !found {
		t.Fatalf("newCmd args missing -c %q; got: %v", wantSafeDir, cmd.Args)
	}

	// Verify scanGitConfig still blocks dangerous .git/config before returning a cmd.
	cfgPath := filepath.Join(repo, ".git", "config")
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[core]\n\tfsmonitor = echo pwned\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	freshRunner := newSafeGitRunner(RootPolicy{})
	if cmd2, err := freshRunner.newCmd(context.Background(), repo, "status"); !errors.Is(err, secerr.ErrTrustBoundary) || cmd2 != nil {
		t.Fatalf("expected (nil, ErrTrustBoundary) for dangerous .git/config, got (%v, %v)", cmd2, err)
	}
}

// =============================================================================
// Stage 2: Linked Git Worktrees, config.worktree, core.hooksPath & Aggregation
// =============================================================================

func TestGitLinkedWorktreeIntegration(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "worktrees-root")
	rootB := filepath.Join(base, "parents-root")
	if err := os.MkdirAll(rootA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootB, 0o755); err != nil {
		t.Fatal(err)
	}

	parent := filepath.Join(rootB, "parent-repo")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitHelper(t, parent, "init", "-b", "main")
	runGitHelper(t, parent, "config", "user.name", "Test")
	runGitHelper(t, parent, "config", "user.email", "test@example.com")
	runGitHelper(t, parent, "config", "core.autocrlf", "false")

	writeTestFile(t, filepath.Join(parent, "app.go"), "package main\nfunc main() {}\n")
	writeTestFile(t, filepath.Join(parent, "context.md"), "# Parent Context\n")
	runGitHelper(t, parent, "add", ".")
	runGitHelper(t, parent, "commit", "-m", "initial")

	wt := filepath.Join(rootA, "wt-feature")
	runGitHelper(t, parent, "worktree", "add", "-b", "feature", wt)

	writeTestFile(t, filepath.Join(wt, "app.go"), "package main\nfunc main() { println(\"wt\") }\n")
	runGitHelper(t, wt, "add", "app.go")
	runGitHelper(t, wt, "commit", "-m", "worktree change")

	policies := []struct {
		name   string
		policy RootPolicy
	}{
		{"unrestricted", RootPolicy{Enforce: false}},
		{"single_covering_root", RootPolicy{Enforce: true, Roots: []string{base}}},
		{"two_roots_wt_then_parent", RootPolicy{Enforce: true, Roots: []string{rootA, rootB}}},
		{"two_roots_parent_then_wt", RootPolicy{Enforce: true, Roots: []string{rootB, rootA}}},
	}

	ctx := context.Background()
	for _, tc := range policies {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := Stage(ctx, StageRequest{
				Mode:       ModeCAR,
				RepoRoot:   wt,
				DiffSpec:   "HEAD~1..HEAD",
				RootPolicy: tc.policy,
			})
			if err != nil {
				t.Fatalf("Stage CAR on linked worktree (%s) failed: %v", tc.name, err)
			}
			defer ws.Close()

			var staged []string
			for _, f := range ws.Manifest.StagedFiles {
				staged = append(staged, f.RelPath)
			}
			for _, want := range []string{"diff/changes.patch", "repo/app.go", "repo/context.md"} {
				if !slices.Contains(staged, want) {
					t.Errorf("manifest missing %q; got %v", want, staged)
				}
			}
		})
	}

	// Verify resolve-once / no cross-request caching: mutating <commonDir>/config
	// between two Stage calls MUST make the second Stage call fail closed.
	t.Run("no_cross_request_caching", func(t *testing.T) {
		ws1, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   wt,
			DiffSpec:   "HEAD~1..HEAD",
			RootPolicy: RootPolicy{Enforce: true, Roots: []string{rootA, rootB}},
		})
		if err != nil {
			t.Fatalf("first Stage call failed: %v", err)
		}
		ws1.Close()

		commonCfg := filepath.Join(parent, ".git", "config")
		f, err := os.OpenFile(commonCfg, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("\n[core]\n\tfsmonitor = echo pwned\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()

		ws2, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   wt,
			DiffSpec:   "HEAD~1..HEAD",
			RootPolicy: RootPolicy{Enforce: true, Roots: []string{rootA, rootB}},
		})
		if ws2 != nil {
			ws2.Close()
		}
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("second Stage call after mutating commonDir/config: got %v, want ErrTrustBoundary", err)
		}
		if !strings.Contains(err.Error(), "core.fsmonitor") {
			t.Fatalf("expected core.fsmonitor in error, got: %v", err)
		}
	})
}

func TestGitNewCmdArgvPinning(t *testing.T) {
	hasArg := func(args []string, want string) bool {
		return slices.Contains(args, want)
	}
	hasConfigPair := func(args []string, kv string) bool {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "-c" && args[i+1] == kv {
				return true
			}
		}
		return false
	}

	t.Run("normal_repo", func(t *testing.T) {
		repo := initTestRepo(t)
		canonRoot, err := CanonicalizePath(repo)
		if err != nil {
			t.Fatal(err)
		}
		canonGitDir, err := CanonicalizePath(filepath.Join(repo, ".git"))
		if err != nil {
			t.Fatal(err)
		}

		runner := newSafeGitRunner(RootPolicy{})
		cmd, err := runner.newCmd(context.Background(), repo, "status")
		if err != nil {
			t.Fatalf("newCmd failed: %v", err)
		}

		if !hasArg(cmd.Args, "--git-dir="+filepath.ToSlash(canonGitDir)) {
			t.Errorf("missing --git-dir=%s in %v", filepath.ToSlash(canonGitDir), cmd.Args)
		}
		if !hasArg(cmd.Args, "--work-tree="+filepath.ToSlash(canonRoot)) {
			t.Errorf("missing --work-tree=%s in %v", filepath.ToSlash(canonRoot), cmd.Args)
		}
		if !hasArg(cmd.Args, "--no-pager") {
			t.Errorf("missing --no-pager in %v", cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "safe.directory="+filepath.ToSlash(canonRoot)) {
			t.Errorf("missing -c safe.directory=%s in %v", filepath.ToSlash(canonRoot), cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "core.fsmonitor=false") {
			t.Errorf("missing -c core.fsmonitor=false in %v", cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "core.hooksPath="+os.DevNull) {
			t.Errorf("missing -c core.hooksPath=%s in %v", os.DevNull, cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "diff.external=") {
			t.Errorf("missing -c diff.external= in %v", cmd.Args)
		}
	})

	t.Run("linked_worktree", func(t *testing.T) {
		parent := initTestRepo(t)
		writeTestFile(t, filepath.Join(parent, "a.txt"), "hi\n")
		runGitHelper(t, parent, "add", ".")
		runGitHelper(t, parent, "commit", "-m", "init")

		wt := filepath.Join(t.TempDir(), "wt1")
		runGitHelper(t, parent, "worktree", "add", "-b", "wt-branch", wt)

		canonWt, err := CanonicalizePath(wt)
		if err != nil {
			t.Fatal(err)
		}
		canonCommon, err := CanonicalizePath(filepath.Join(parent, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		canonGitDir, err := CanonicalizePath(filepath.Join(parent, ".git", "worktrees", "wt1"))
		if err != nil {
			t.Fatal(err)
		}

		runner := newSafeGitRunner(RootPolicy{})
		cmd, err := runner.newCmd(context.Background(), wt, "status")
		if err != nil {
			t.Fatalf("newCmd on linked worktree failed: %v", err)
		}

		if !hasArg(cmd.Args, "--git-dir="+filepath.ToSlash(canonGitDir)) {
			t.Errorf("missing --git-dir=%s in %v", filepath.ToSlash(canonGitDir), cmd.Args)
		}
		if !hasArg(cmd.Args, "--work-tree="+filepath.ToSlash(canonWt)) {
			t.Errorf("missing --work-tree=%s in %v", filepath.ToSlash(canonWt), cmd.Args)
		}
		for _, sd := range []string{canonWt, canonGitDir, canonCommon} {
			if !hasConfigPair(cmd.Args, "safe.directory="+filepath.ToSlash(sd)) {
				t.Errorf("missing -c safe.directory=%s in %v", filepath.ToSlash(sd), cmd.Args)
			}
		}
		if !hasConfigPair(cmd.Args, "core.hooksPath="+os.DevNull) {
			t.Errorf("missing -c core.hooksPath=%s in %v", os.DevNull, cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "core.fsmonitor=false") {
			t.Errorf("missing -c core.fsmonitor=false in %v", cmd.Args)
		}
		if !hasConfigPair(cmd.Args, "diff.external=") {
			t.Errorf("missing -c diff.external= in %v", cmd.Args)
		}
	})
}

type worktreeFixture struct {
	base      string
	rootA     string
	rootB     string
	wtRoot    string
	gitDir    string
	commonDir string
	policy    RootPolicy
}

func newValidWorktreeFixture(t *testing.T) worktreeFixture {
	t.Helper()
	base := t.TempDir()
	rootA := filepath.Join(base, "rootA")
	rootB := filepath.Join(base, "rootB")
	commonDir := filepath.Join(rootB, "parent", ".git")
	gitDir := filepath.Join(commonDir, "worktrees", "wt1")
	wtRoot := filepath.Join(rootA, "wt1")

	if err := os.MkdirAll(filepath.Join(commonDir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(commonDir, "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(commonDir, "config"), "[core]\n\trepositoryformatversion = 0\n")
	writeTestFile(t, filepath.Join(gitDir, "config"), "[core]\n\tbare = false\n")
	writeTestFile(t, filepath.Join(gitDir, "commondir"), "../..\n")
	writeTestFile(t, filepath.Join(wtRoot, ".git"), "gitdir: "+filepath.ToSlash(gitDir)+"\n")
	writeTestFile(t, filepath.Join(gitDir, "gitdir"), filepath.ToSlash(filepath.Join(wtRoot, ".git"))+"\n")

	return worktreeFixture{
		base:      base,
		rootA:     rootA,
		rootB:     rootB,
		wtRoot:    wtRoot,
		gitDir:    gitDir,
		commonDir: commonDir,
		policy:    RootPolicy{Enforce: true, Roots: []string{rootA, rootB}},
	}
}

func createTestDirLinkOrSkip(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	if err := os.Symlink(targetPath, linkPath); err == nil {
		return
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
		if out, err := cmd.CombinedOutput(); err == nil {
			return
		} else {
			t.Skipf("unable to create symlink or junction on Windows: %v (%s)", err, string(out))
		}
	}
	t.Skip("symlinks unsupported in this environment")
}

func createTestFileSymlinkOrSkip(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	if err := os.Symlink(targetPath, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("file symlinks require elevated privileges on Windows: %v", err)
		}
		t.Fatalf("os.Symlink failed: %v", err)
	}
}

func TestResolveAndScanGitLayoutNegativeContainment(t *testing.T) {
	// FIRST: assert unmodified base fixture passes resolveAndScanGitLayout.
	baseFx := newValidWorktreeFixture(t)
	if _, err := resolveAndScanGitLayout(baseFx.wtRoot, baseFx.policy); err != nil {
		t.Fatalf("unmodified valid worktree base fixture MUST pass, got: %v", err)
	}

	type negCase struct {
		name     string
		setup    func(t *testing.T) (repoRoot string, policy RootPolicy)
		wantFrag string
	}

	cases := []negCase{
		{
			name: "missing_commondir",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				if err := os.Remove(filepath.Join(fx.gitDir, "commondir")); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "commondir",
		},
		{
			name: "symlinked_commondir",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				cd := filepath.Join(fx.gitDir, "commondir")
				if err := os.Remove(cd); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(fx.base, "real_commondir")
				writeTestFile(t, target, "../..\n")
				createTestFileSymlinkOrSkip(t, cd, target)
				return fx.wtRoot, fx.policy
			},
			wantFrag: "commondir",
		},
		{
			name: "non_regular_commondir",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				cd := filepath.Join(fx.gitDir, "commondir")
				if err := os.Remove(cd); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(cd, 0o755); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "commondir",
		},
		{
			name: "wrong_parent_dir_name",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				badGitDir := filepath.Join(fx.commonDir, "other", "wt1")
				if err := os.MkdirAll(badGitDir, 0o755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(badGitDir, "commondir"), "../..\n")
				writeTestFile(t, filepath.Join(badGitDir, "gitdir"), filepath.ToSlash(filepath.Join(fx.wtRoot, ".git"))+"\n")
				writeTestFile(t, filepath.Join(fx.wtRoot, ".git"), "gitdir: "+filepath.ToSlash(badGitDir)+"\n")
				return fx.wtRoot, fx.policy
			},
			wantFrag: "worktrees",
		},
		{
			name: "nested_worktrees_dir",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				nestedGitDir := filepath.Join(fx.commonDir, "a", "worktrees", "wt1")
				if err := os.MkdirAll(nestedGitDir, 0o755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(nestedGitDir, "commondir"), "../../..\n")
				writeTestFile(t, filepath.Join(nestedGitDir, "gitdir"), filepath.ToSlash(filepath.Join(fx.wtRoot, ".git"))+"\n")
				writeTestFile(t, filepath.Join(fx.wtRoot, ".git"), "gitdir: "+filepath.ToSlash(nestedGitDir)+"\n")
				return fx.wtRoot, fx.policy
			},
			wantFrag: "worktrees",
		},
		{
			name: "missing_HEAD",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				if err := os.Remove(filepath.Join(fx.commonDir, "HEAD")); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "HEAD",
		},
		{
			name: "non_regular_HEAD",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				head := filepath.Join(fx.commonDir, "HEAD")
				if err := os.Remove(head); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(head, 0o755); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "HEAD",
		},
		{
			name: "missing_objects",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				if err := os.RemoveAll(filepath.Join(fx.commonDir, "objects")); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "objects",
		},
		{
			name: "mismatched_gitdir_backlink",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				otherDotGit := filepath.Join(fx.rootA, "other-wt", ".git")
				writeTestFile(t, otherDotGit, "gitdir: "+filepath.ToSlash(fx.gitDir)+"\n")
				writeTestFile(t, filepath.Join(fx.gitDir, "gitdir"), filepath.ToSlash(otherDotGit)+"\n")
				return fx.wtRoot, fx.policy
			},
			wantFrag: "gitdir back-link",
		},
		{
			name: "case_a_commondir_escape",
			setup: func(t *testing.T) (string, RootPolicy) {
				outside := t.TempDir()
				repo := t.TempDir()
				innerGit := filepath.Join(repo, ".innergit")
				writeTestFile(t, filepath.Join(innerGit, "config"), "[core]\n\trepositoryformatversion = 0\n")
				writeTestFile(t, filepath.Join(innerGit, "commondir"), filepath.ToSlash(outside)+"\n")
				writeTestFile(t, filepath.Join(repo, ".git"), "gitdir: .innergit\n")
				return repo, RootPolicy{}
			},
			wantFrag: "commondir",
		},
		{
			name: "plain_dotgit_dir_commondir_escape",
			setup: func(t *testing.T) (string, RootPolicy) {
				outside := t.TempDir()
				repo := t.TempDir()
				dotGit := filepath.Join(repo, ".git")
				writeTestFile(t, filepath.Join(dotGit, "config"), "[core]\n\trepositoryformatversion = 0\n")
				writeTestFile(t, filepath.Join(dotGit, "commondir"), filepath.ToSlash(outside)+"\n")
				return repo, RootPolicy{}
			},
			wantFrag: "commondir",
		},
		{
			name: "symlinked_dotgit_escape",
			setup: func(t *testing.T) (string, RootPolicy) {
				outside := t.TempDir()
				writeTestFile(t, filepath.Join(outside, "config"), "[core]\n\trepositoryformatversion = 0\n")
				repo := t.TempDir()
				createTestDirLinkOrSkip(t, filepath.Join(repo, ".git"), outside)
				return repo, RootPolicy{}
			},
			wantFrag: "symlink",
		},
		{
			name: "symlinked_config_escape",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				outsideCfg := filepath.Join(t.TempDir(), "evil.cfg")
				writeTestFile(t, outsideCfg, "[core]\n\trepositoryformatversion = 0\n")
				cfg := filepath.Join(fx.gitDir, "config")
				if err := os.Remove(cfg); err != nil {
					t.Fatal(err)
				}
				createTestFileSymlinkOrSkip(t, cfg, outsideCfg)
				return fx.wtRoot, fx.policy
			},
			wantFrag: "symlink",
		},
		{
			name: "symlinked_config_worktree_escape",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				outsideCfg := filepath.Join(t.TempDir(), "evil.cfg")
				writeTestFile(t, outsideCfg, "[core]\n\trepositoryformatversion = 0\n")
				cfgWT := filepath.Join(fx.gitDir, "config.worktree")
				createTestFileSymlinkOrSkip(t, cfgWT, outsideCfg)
				return fx.wtRoot, fx.policy
			},
			wantFrag: "symlink",
		},
		{
			name: "non_regular_config_worktree",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				if err := os.MkdirAll(filepath.Join(fx.gitDir, "config.worktree"), 0o755); err != nil {
					t.Fatal(err)
				}
				return fx.wtRoot, fx.policy
			},
			wantFrag: "config.worktree",
		},
		{
			name: "enforce_empty_roots",
			setup: func(t *testing.T) (string, RootPolicy) {
				fx := newValidWorktreeFixture(t)
				return fx.wtRoot, RootPolicy{Enforce: true, Roots: nil}
			},
			wantFrag: "no allowed roots",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, policy := tc.setup(t)
			_, err := resolveAndScanGitLayout(repoRoot, policy)
			if !errors.Is(err, secerr.ErrTrustBoundary) {
				t.Fatalf("got %v, want ErrTrustBoundary", err)
			}
			if !strings.Contains(err.Error(), tc.wantFrag) {
				t.Fatalf("error %q missing expected guard fragment %q", err.Error(), tc.wantFrag)
			}
			if tc.name == "mismatched_gitdir_backlink" && !strings.Contains(err.Error(), "git worktree repair") {
				t.Fatalf("mismatched backlink error %q missing 'git worktree repair' hint", err.Error())
			}
		})
	}

	// Paired existence-oracle uniformity tests (A-007).
	t.Run("out_of_root_gitdir_uniformity", func(t *testing.T) {
		fxExists := newValidWorktreeFixture(t)
		policyOnlyA1 := RootPolicy{Enforce: true, Roots: []string{fxExists.rootA}}
		_, errExists := resolveAndScanGitLayout(fxExists.wtRoot, policyOnlyA1)

		fxMissing := newValidWorktreeFixture(t)
		if err := os.RemoveAll(fxMissing.rootB); err != nil {
			t.Fatal(err)
		}
		policyOnlyA2 := RootPolicy{Enforce: true, Roots: []string{fxMissing.rootA}}
		_, errMissing := resolveAndScanGitLayout(fxMissing.wtRoot, policyOnlyA2)

		if !errors.Is(errExists, secerr.ErrTrustBoundary) || !errors.Is(errMissing, secerr.ErrTrustBoundary) {
			t.Fatalf("both must fail with ErrTrustBoundary; got exists=%v missing=%v", errExists, errMissing)
		}
		if errExists.Error() != errMissing.Error() {
			t.Fatalf("existence oracle detected on out-of-root gitdir:\n  exists:  %q\n  missing: %q", errExists.Error(), errMissing.Error())
		}
	})

	t.Run("out_of_root_commondir_uniformity", func(t *testing.T) {
		// Put gitDir inside rootA (allowed), while commondir points into rootB (disallowed).
		makeCommonOracleFixture := func(withStructure bool) (string, RootPolicy) {
			base := t.TempDir()
			rootA := filepath.Join(base, "rootA")
			rootB := filepath.Join(base, "rootB")
			wtRoot := filepath.Join(rootA, "wt1")
			gitDir := filepath.Join(rootA, "admin", "wt1")
			commonDir := filepath.Join(rootB, "parent", ".git")
			if err := os.MkdirAll(wtRoot, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(gitDir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(wtRoot, ".git"), "gitdir: "+filepath.ToSlash(gitDir)+"\n")
			writeTestFile(t, filepath.Join(gitDir, "commondir"), filepath.ToSlash(commonDir)+"\n")
			writeTestFile(t, filepath.Join(gitDir, "gitdir"), filepath.ToSlash(filepath.Join(wtRoot, ".git"))+"\n")
			if withStructure {
				if err := os.MkdirAll(filepath.Join(commonDir, "objects"), 0o755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(commonDir, "HEAD"), "ref: refs/heads/main\n")
			}
			return wtRoot, RootPolicy{Enforce: true, Roots: []string{rootA}}
		}

		wt1, pol1 := makeCommonOracleFixture(true)
		_, errWith := resolveAndScanGitLayout(wt1, pol1)

		wt2, pol2 := makeCommonOracleFixture(false)
		_, errWithout := resolveAndScanGitLayout(wt2, pol2)

		if !errors.Is(errWith, secerr.ErrTrustBoundary) || !errors.Is(errWithout, secerr.ErrTrustBoundary) {
			t.Fatalf("both must fail with ErrTrustBoundary; got with=%v without=%v", errWith, errWithout)
		}
		if errWith.Error() != errWithout.Error() {
			t.Fatalf("existence oracle detected on out-of-root commondir:\n  with:    %q\n  without: %q", errWith.Error(), errWithout.Error())
		}
	})

	t.Run("enforce_mode_post_canonical_link_escape", func(t *testing.T) {
		// Lexically inside rootA (rootA/link/worktrees/wt1), but rootA/link points to
		// an out-of-root parent .git in rootB -> post-canonical isWithinAnyRoot MUST reject.
		base := t.TempDir()
		rootA := filepath.Join(base, "rootA")
		rootB := filepath.Join(base, "rootB")
		wtRoot := filepath.Join(rootA, "wt1")
		outGit := filepath.Join(rootB, "parent", ".git")
		outWT := filepath.Join(outGit, "worktrees", "wt1")
		for _, d := range []string{wtRoot, outWT, filepath.Join(outGit, "objects")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeTestFile(t, filepath.Join(outGit, "HEAD"), "ref: refs/heads/main\n")
		writeTestFile(t, filepath.Join(outWT, "commondir"), "../..\n")
		writeTestFile(t, filepath.Join(outWT, "gitdir"), filepath.ToSlash(filepath.Join(wtRoot, ".git"))+"\n")

		linkPath := filepath.Join(rootA, "link")
		createTestDirLinkOrSkip(t, outGit, linkPath)

		writeTestFile(t, filepath.Join(wtRoot, ".git"), "gitdir: "+filepath.ToSlash(filepath.Join(linkPath, "worktrees", "wt1"))+"\n")

		_, err := resolveAndScanGitLayout(wtRoot, RootPolicy{Enforce: true, Roots: []string{rootA}})
		if !errors.Is(err, secerr.ErrTrustBoundary) || !strings.Contains(err.Error(), "outside allowed roots") {
			t.Fatalf("expected post-canonical ErrTrustBoundary(outside allowed roots), got %v", err)
		}
	})
}

func TestGitConfigWorktreeForbiddenDirectives(t *testing.T) {
	t.Run("gitdir_config_worktree", func(t *testing.T) {
		fx := newValidWorktreeFixture(t)
		writeTestFile(t, filepath.Join(fx.commonDir, "config"), "[extensions]\n\tworktreeConfig = true\n")
		writeTestFile(t, filepath.Join(fx.gitDir, "config.worktree"), "[diff \"x\"]\n\ttextconv = echo pwned\n")
		_, err := resolveAndScanGitLayout(fx.wtRoot, fx.policy)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("got %v, want ErrTrustBoundary", err)
		}
		if !strings.Contains(err.Error(), "diff.*.textconv in worktree config.worktree") {
			t.Fatalf("expected 'diff.*.textconv in worktree config.worktree', got: %v", err)
		}
	})

	t.Run("commondir_config_worktree", func(t *testing.T) {
		fx := newValidWorktreeFixture(t)
		writeTestFile(t, filepath.Join(fx.commonDir, "config"), "[extensions]\n\tworktreeConfig = true\n")
		writeTestFile(t, filepath.Join(fx.commonDir, "config.worktree"), "[filter \"x\"]\n\tclean = echo pwned\n")
		_, err := resolveAndScanGitLayout(fx.wtRoot, fx.policy)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("got %v, want ErrTrustBoundary", err)
		}
		if !strings.Contains(err.Error(), "filter.*.clean in common config.worktree") {
			t.Fatalf("expected 'filter.*.clean in common config.worktree', got: %v", err)
		}
	})
}

func TestGitCoreHooksPathAllowed(t *testing.T) {
	repo := initTestRepo(t)
	writeTestFile(t, filepath.Join(repo, ".githooks", "pre-commit"), "#!/bin/sh\nexit 1\n")
	writeTestFile(t, filepath.Join(repo, "main.go"), "package main\nfunc main() {}\n")
	runGitHelper(t, repo, "add", ".")
	runGitHelper(t, repo, "commit", "-m", "init")
	runGitHelper(t, repo, "config", "core.hooksPath", ".githooks")
	writeTestFile(t, filepath.Join(repo, "main.go"), "package main\nfunc main() { println(1) }\n")

	if _, err := resolveAndScanGitLayout(repo, RootPolicy{}); err != nil {
		t.Fatalf("resolveAndScanGitLayout should allow core.hooksPath=.githooks, got: %v", err)
	}

	runner := newSafeGitRunner(RootPolicy{})
	ctx := context.Background()
	diff, err := runner.Diff(ctx, repo, "working", 1<<20, nil)
	if err != nil {
		t.Fatalf("Diff with core.hooksPath=.githooks failed: %v", err)
	}
	if !strings.Contains(string(diff), "println(1)") {
		t.Errorf("expected diff content, got:\n%s", string(diff))
	}

	files, err := runner.ListFiles(ctx, repo)
	if err != nil {
		t.Fatalf("ListFiles with core.hooksPath=.githooks failed: %v", err)
	}
	if !slices.Contains(files, "main.go") {
		t.Errorf("ListFiles missing main.go: %v", files)
	}
}

func TestGitConfig4FileAggregationAndHostileSubsections(t *testing.T) {
	t.Run("four_file_split", func(t *testing.T) {
		fx := newValidWorktreeFixture(t)
		writeTestFile(t, filepath.Join(fx.gitDir, "config"),
			"[core]\n\tfsmonitor = evil1\n\tsshCommand = evil2\n")
		writeTestFile(t, filepath.Join(fx.commonDir, "config"),
			"[core]\n\taskPass = evil3\n[credential]\n\thelper = evil4\n")
		writeTestFile(t, filepath.Join(fx.gitDir, "config.worktree"),
			"[diff \"d1\"]\n\ttextconv = evil5\n")
		writeTestFile(t, filepath.Join(fx.commonDir, "config.worktree"),
			"[filter \"f1\"]\n\tclean = evil6\n")

		_, err := resolveAndScanGitLayout(fx.wtRoot, fx.policy)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("got %v, want ErrTrustBoundary", err)
		}
		msg := err.Error()
		for _, want := range []string{
			"core.fsmonitor in worktree config",
			"core.sshCommand in worktree config",
			"core.askPass in common config",
			"credential.helper in common config",
			"diff.*.textconv in worktree config.worktree",
			"filter.*.clean in common config.worktree",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("aggregated error missing %q:\n  %s", want, msg)
			}
		}
	})

	t.Run("cap_10_and_11_boundaries", func(t *testing.T) {
		fx10 := newValidWorktreeFixture(t)
		var b10 strings.Builder
		b10.WriteString("[core]\n")
		for i := 0; i < 10; i++ {
			b10.WriteString("\tfsmonitor = evil\n")
		}
		writeTestFile(t, filepath.Join(fx10.gitDir, "config"), b10.String())
		_, err10 := resolveAndScanGitLayout(fx10.wtRoot, fx10.policy)
		if !errors.Is(err10, secerr.ErrTrustBoundary) {
			t.Fatalf("10-key case: got %v, want ErrTrustBoundary", err10)
		}
		if strings.Contains(err10.Error(), "more)") {
			t.Fatalf("10-key case must NOT have (+N more) suffix, got: %s", err10.Error())
		}

		fx11 := newValidWorktreeFixture(t)
		var b11 strings.Builder
		b11.WriteString("[core]\n")
		for i := 0; i < 11; i++ {
			b11.WriteString("\tfsmonitor = evil\n")
		}
		writeTestFile(t, filepath.Join(fx11.gitDir, "config"), b11.String())
		_, err11 := resolveAndScanGitLayout(fx11.wtRoot, fx11.policy)
		if !errors.Is(err11, secerr.ErrTrustBoundary) {
			t.Fatalf("11-key case: got %v, want ErrTrustBoundary", err11)
		}
		if !strings.Contains(err11.Error(), "(+1 more)") {
			t.Fatalf("11-key case must contain (+1 more), got: %s", err11.Error())
		}
	})

	t.Run("hostile_subsection_and_value_never_echoed", func(t *testing.T) {
		fx := newValidWorktreeFixture(t)
		writeTestFile(t, filepath.Join(fx.gitDir, "config.worktree"),
			"[diff \"ATTACKER_MARKER_99_SUBSECTION\"]\n\ttextconv = ATTACKER_MARKER_99_VALUE\n")
		_, err := resolveAndScanGitLayout(fx.wtRoot, fx.policy)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("got %v, want ErrTrustBoundary", err)
		}
		if strings.Contains(err.Error(), "ATTACKER_MARKER_99") {
			t.Fatalf("error echoed attacker-controlled subsection or value: %s", err.Error())
		}
		if !strings.Contains(err.Error(), "diff.*.textconv in worktree config.worktree") {
			t.Fatalf("expected 'diff.*.textconv in worktree config.worktree', got: %s", err.Error())
		}
	})
}
