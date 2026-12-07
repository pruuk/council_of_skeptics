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

	runner := newSafeGitRunner()
	ctx := context.Background()

	// 1. Range diff HEAD~1..HEAD
	rangeDiff, err := runner.Diff(ctx, repo, "HEAD~1..HEAD", 1<<20)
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
	stagedDiff, err := runner.Diff(ctx, repo, "staged", 1<<20)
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
	workingDiff, err := runner.Diff(ctx, repo, "working", 1<<20)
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
		{"core_hooksPath", "\n[core]\n\thooksPath = /tmp/evil\n"},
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

	runner := newSafeGitRunner()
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

			_, err = runner.Diff(ctx, repo, "working", 1<<20)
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

	runner := newSafeGitRunner()
	diff, err := runner.Diff(context.Background(), repo, "working", 1<<20)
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

	runner := newSafeGitRunner()
	start := time.Now()
	_, err := runner.Diff(context.Background(), repo, "working", 64<<10)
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

	runner := newSafeGitRunner()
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

	runner := newSafeGitRunner()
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

	runner := newSafeGitRunner()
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

	runner := newSafeGitRunner()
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

	if cmd2, err := runner.newCmd(context.Background(), repo, "status"); !errors.Is(err, secerr.ErrTrustBoundary) || cmd2 != nil {
		t.Fatalf("expected (nil, ErrTrustBoundary) for dangerous .git/config, got (%v, %v)", cmd2, err)
	}
}
