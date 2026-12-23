package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestModeValidateAndDefaultCaps(t *testing.T) {
	if err := ModeBAR.Validate(); err != nil {
		t.Fatalf("ModeBAR should be valid: %v", err)
	}
	if err := ModeCAR.Validate(); err != nil {
		t.Fatalf("ModeCAR should be valid: %v", err)
	}
	if err := Mode("invalid").Validate(); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid mode, got: %v", err)
	}

	caps := DefaultCaps()
	if caps.MaxStagedFiles != 500 {
		t.Fatalf("MaxStagedFiles = %d, want 500", caps.MaxStagedFiles)
	}
	if caps.MaxFileBytes != 512<<10 {
		t.Fatalf("MaxFileBytes = %d, want %d", caps.MaxFileBytes, 512<<10)
	}
	if caps.MaxDiffBytes != 4<<20 {
		t.Fatalf("MaxDiffBytes = %d, want %d", caps.MaxDiffBytes, 4<<20)
	}
	if caps.MaxTotalStagedBytes != 16<<20 {
		t.Fatalf("MaxTotalStagedBytes = %d, want %d", caps.MaxTotalStagedBytes, 16<<20)
	}
	if caps.MaxInlineBytes != 512<<10 {
		t.Fatalf("MaxInlineBytes = %d, want %d", caps.MaxInlineBytes, 512<<10)
	}
}

func TestStageEmptyAndInvalidRequests(t *testing.T) {
	ctx := context.Background()

	// Empty request (no targets, no diff).
	if _, err := Stage(ctx, StageRequest{Mode: ModeBAR}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty request, got: %v", err)
	}

	// Invalid mode.
	if _, err := Stage(ctx, StageRequest{Mode: Mode("unknown"), Targets: []string{"a.txt"}}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid mode, got: %v", err)
	}

	// Both Task and TaskFile set.
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Stage(ctx, StageRequest{
		Mode:     ModeBAR,
		Targets:  []string{f},
		Task:     "inline task",
		TaskFile: f,
	}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation when both Task and TaskFile set, got: %v", err)
	}

	// Empty-only-diff must fail closed with ErrValidation.
	repo := initTestGitRepo(t)
	if _, err := Stage(ctx, StageRequest{
		Mode:     ModeCAR,
		RepoRoot: repo,
		DiffSpec: "working",
	}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty-only-diff, got: %v", err)
	}
}

func TestStageBARIsolationAndNamespaces(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// Create repo-like structure with .git, context.md, sibling file, duplicate basenames, and subdir.
	mustWriteFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	mustWriteFile(t, filepath.Join(root, "context.md"), "repo context should NOT leak in BAR\n")
	mustWriteFile(t, filepath.Join(root, "sibling.go"), "package sibling\n")
	mustWriteFile(t, filepath.Join(root, "a", "spec.md"), "spec A\n")
	mustWriteFile(t, filepath.Join(root, "b", "spec.md"), "spec B\n")
	mustWriteFile(t, filepath.Join(root, "rules.md"), "rule 1\n")

	// Subdir for testing `--target .` canonicalization.
	dotDir := t.TempDir()
	mustWriteFile(t, filepath.Join(dotDir, "inside.txt"), "from dot dir\n")
	mustWriteFile(t, filepath.Join(dotDir, "sub", "nested.txt"), "nested\n")

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dotDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	ws, err := Stage(ctx, StageRequest{
		Mode:     ModeBAR,
		RepoRoot: root,
		Targets:  []string{filepath.Join(root, "a", "spec.md"), filepath.Join(root, "b", "spec.md"), "."},
		Rules:    []string{filepath.Join(root, "rules.md")},
		Task:     "Review these specs",
	})
	if err != nil {
		t.Fatalf("Stage BAR failed: %v", err)
	}
	defer ws.Close()

	paths := stagedPaths(ws.Manifest)
	wantPresent := []string{
		"meta/task.md",
		"rules/01-rules.md",
		"targets/01-spec.md",
		"targets/02-spec.md",
		"targets/03-root/inside.txt",
		"targets/03-root/sub/nested.txt",
	}
	for _, w := range wantPresent {
		if !containsString(paths, w) {
			t.Errorf("expected staged path %q in manifest, got: %v", w, paths)
		}
	}

	// Verify no BAR leakage (.git, context.md, sibling.go, repo/*).
	for _, p := range paths {
		if strings.HasPrefix(p, "repo/") || strings.Contains(p, "context.md") || strings.Contains(p, "sibling.go") || strings.Contains(p, ".git") {
			t.Errorf("unexpected BAR leakage: %q", p)
		}
		if strings.Contains(p, filepath.Base(root)) {
			t.Errorf("host path prefix leaked into staged path: %q", p)
		}
	}
}

func TestStageBARTargetDirEscapingSymlinkAndJunction(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret_outside.txt")
	mustWriteFile(t, outsideFile, "outside secret\n")

	// Test escaping symlink (Unix or Windows with symlink privilege).
	t.Run("symlink", func(t *testing.T) {
		targetDir := t.TempDir()
		mustWriteFile(t, filepath.Join(targetDir, "ok.txt"), "ok\n")
		linkPath := filepath.Join(targetDir, "escape.txt")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("os.Symlink not permitted on Windows without privilege: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}

		ws, err := Stage(ctx, StageRequest{
			Mode:    ModeBAR,
			Targets: []string{targetDir},
		})
		if !errors.Is(err, secerr.ErrIsolation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("expected ErrIsolation for escaping symlink in --target <dir>, got: %v", err)
		}
	})

	// Test Windows NTFS junction (mklink /J works without admin privileges).
	if runtime.GOOS == "windows" {
		t.Run("ntfs_junction", func(t *testing.T) {
			targetDir := t.TempDir()
			mustWriteFile(t, filepath.Join(targetDir, "ok.txt"), "ok\n")
			juncPath := filepath.Join(targetDir, "junc_escape")
			cmd := exec.Command("cmd", "/c", "mklink", "/J", juncPath, outside)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("mklink /J failed: %v\n%s", err, string(out))
			}
			defer os.Remove(juncPath)

			ws, err := Stage(ctx, StageRequest{
				Mode:    ModeBAR,
				Targets: []string{targetDir},
			})
			if !errors.Is(err, secerr.ErrIsolation) {
				var m Manifest
				if ws != nil {
					m = ws.Manifest
					_ = ws.Close()
				}
				t.Fatalf("expected ErrIsolation for escaping NTFS junction in --target <dir>, got: %v (manifest=%+v)", err, m)
			}
		})
	}
}

func TestStageSecretPathFailClosed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".ENV")
	pemFile := filepath.Join(dir, "Server.PEM")
	secRule := filepath.Join(dir, "secrets.yaml")
	okFile := filepath.Join(dir, "ok.go")
	mustWriteFile(t, envFile, "FOO=bar\n")
	mustWriteFile(t, pemFile, "not really a key\n")
	mustWriteFile(t, secRule, "key: val\n")
	mustWriteFile(t, okFile, "package ok\n")

	for _, tc := range []struct {
		name string
		req  StageRequest
	}{
		{"target_.ENV", StageRequest{Mode: ModeBAR, Targets: []string{envFile}}},
		{"target_Server.PEM", StageRequest{Mode: ModeBAR, Targets: []string{pemFile}}},
		{"rules_secrets.yaml", StageRequest{Mode: ModeBAR, Targets: []string{okFile}, Rules: []string{secRule}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := Stage(ctx, tc.req)
			if !errors.Is(err, secerr.ErrIsolation) {
				if ws != nil {
					_ = ws.Close()
				}
				t.Fatalf("expected ErrIsolation for %s, got: %v", tc.name, err)
			}
		})
	}
}

func TestStageOnDiskRedactionAndBinarySkip(t *testing.T) {
	ctx := context.Background()
	targetDir := t.TempDir()
	secretContent := "line1\naws=AKIAIOSFODNN7EXAMPLE\ngithub=ghp_1234567890abcdef1234567890\nline4\n"
	mustWriteFile(t, filepath.Join(targetDir, "code.go"), secretContent)
	if err := os.WriteFile(filepath.Join(targetDir, "blob.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := Stage(ctx, StageRequest{
		Mode:    ModeBAR,
		Targets: []string{targetDir},
	})
	if err != nil {
		t.Fatalf("Stage failed: %v", err)
	}
	defer ws.Close()

	// Find code.go in manifest and read from disk to verify redaction happened BEFORE disk write.
	var stagedCode StagedFile
	found := false
	for _, sf := range ws.Manifest.StagedFiles {
		if strings.HasSuffix(sf.RelPath, "/code.go") {
			stagedCode = sf
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("code.go not found in manifest: %+v", ws.Manifest.StagedFiles)
	}
	if stagedCode.Redactions < 2 {
		t.Fatalf("expected >=2 redactions, got %d", stagedCode.Redactions)
	}

	onDisk, err := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(stagedCode.RelPath)))
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if bytes.Contains(onDisk, []byte("AKIAIOSFODNN7EXAMPLE")) || bytes.Contains(onDisk, []byte("ghp_1234567890abcdef1234567890")) {
		t.Fatalf("unredacted secret found on disk: %s", string(onDisk))
	}
	if !bytes.Contains(onDisk, []byte("[REDACTED:aws_access_key]")) || !bytes.Contains(onDisk, []byte("[REDACTED:github_token]")) {
		t.Fatalf("expected redaction markers on disk, got: %s", string(onDisk))
	}

	// Verify binary file was skipped and recorded in Excluded.
	binExcluded := false
	for _, ex := range ws.Manifest.Excluded {
		if strings.Contains(ex.Path, "blob.bin") {
			binExcluded = true
			break
		}
	}
	if !binExcluded {
		t.Fatalf("expected blob.bin in Excluded, got: %+v", ws.Manifest.Excluded)
	}
}

func TestStageCARGitRepoPriorityAndExclusions(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)
	outside := t.TempDir()
	mustWriteFile(t, filepath.Join(outside, "escaped.txt"), "do not stage\n")

	// Set up gitignore with **, !negation, trailing /.
	mustWriteFile(t, filepath.Join(repo, ".gitignore"), "# comment\n**/*.log\n!important.log\nignored_dir/\n")
	mustWriteFile(t, filepath.Join(repo, "context.md"), "root context\n")
	mustWriteFile(t, filepath.Join(repo, "pkg", "context.md"), "pkg context\n")
	mustWriteFile(t, filepath.Join(repo, "pkg", "main.go"), "package pkg\n// v1\n")
	mustWriteFile(t, filepath.Join(repo, "pkg", "changed.go"), "package pkg\n// v1\n")
	mustWriteFile(t, filepath.Join(repo, "pkg", "helper.go"), "package pkg\n")
	mustWriteFile(t, filepath.Join(repo, "aaa", "other.go"), "package aaa\n")
	mustWriteFile(t, filepath.Join(repo, "debug.log"), "ignored log\n")
	mustWriteFile(t, filepath.Join(repo, "important.log"), "kept log\n")
	mustWriteFile(t, filepath.Join(repo, "ignored_dir", "x.txt"), "ignored dir file\n")
	mustWriteFile(t, filepath.Join(repo, "skip_me.gen.go"), "generated\n")
	mustWriteFile(t, filepath.Join(repo, "rules.md"), "be thorough\n")

	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "initial")

	// Modify pkg/main.go and pkg/changed.go for working diff (main.go is excluded from diff by ExtraExcludeGlobs,
	// while still staged as explicit primary target in targets/01-main.go; pkg/changed.go keeps diff non-empty).
	mustWriteFile(t, filepath.Join(repo, "pkg", "main.go"), "package pkg\n// v2 changed\n")
	mustWriteFile(t, filepath.Join(repo, "pkg", "changed.go"), "package pkg\n// v2 changed\n")

	// Add an escaping symlink or NTFS junction inside repo (should be skipped + recorded, NOT fail closed in CAR).
	if runtime.GOOS == "windows" {
		juncPath := filepath.Join(repo, "evil_junc")
		cmd := exec.Command("cmd", "/c", "mklink", "/J", juncPath, outside)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v\n%s", err, string(out))
		}
		defer os.Remove(juncPath)
	} else {
		if err := os.Symlink(filepath.Join(outside, "escaped.txt"), filepath.Join(repo, "evil_link.txt")); err != nil {
			t.Fatalf("symlink failed: %v", err)
		}
	}

	ws, err := Stage(ctx, StageRequest{
		Mode:              ModeCAR,
		RepoRoot:          repo,
		Targets:           []string{filepath.Join(repo, "pkg", "main.go")},
		DiffSpec:          "working",
		Task:              "Audit pkg/main.go",
		Rules:             []string{filepath.Join(repo, "rules.md")},
		ExtraExcludeGlobs: []string{"*.gen.go", "main.go"}, // Must skip skip_me.gen.go in repo/, NOT primary target!
	})
	if err != nil {
		t.Fatalf("Stage CAR failed: %v", err)
	}
	defer ws.Close()

	paths := stagedPaths(ws.Manifest)

	// Verify exact priority ordering:
	// Task -> Rules -> Diff -> Targets -> context.md -> touched-dir repo files (pkg/*) -> other repo files (aaa/*).
	idx := func(p string) int {
		for i, s := range paths {
			if s == p {
				return i
			}
		}
		return -1
	}

	taskIdx := idx("meta/task.md")
	ruleIdx := idx("rules/01-rules.md")
	diffIdx := idx("diff/changes.patch")
	targetIdx := idx("targets/01-main.go")
	rootCtxIdx := idx("repo/context.md")
	pkgCtxIdx := idx("repo/pkg/context.md")
	touchedHelperIdx := idx("repo/pkg/helper.go")
	otherFileIdx := idx("repo/aaa/other.go")

	for name, i := range map[string]int{
		"task": taskIdx, "rule": ruleIdx, "diff": diffIdx, "target": targetIdx,
		"rootCtx": rootCtxIdx, "pkgCtx": pkgCtxIdx, "touchedHelper": touchedHelperIdx, "otherFile": otherFileIdx,
	} {
		if i < 0 {
			t.Fatalf("missing %s in staged paths: %v", name, paths)
		}
	}
	if !(taskIdx < ruleIdx && ruleIdx < diffIdx && diffIdx < targetIdx && targetIdx < rootCtxIdx && rootCtxIdx < touchedHelperIdx && pkgCtxIdx < touchedHelperIdx && touchedHelperIdx < otherFileIdx) {
		t.Fatalf("unexpected priority ordering in %v", paths)
	}

	// Verify .gitignore worked: debug.log & ignored_dir/x.txt excluded, important.log included.
	if containsString(paths, "repo/debug.log") {
		t.Errorf("debug.log should be gitignored")
	}
	if containsString(paths, "repo/ignored_dir/x.txt") {
		t.Errorf("ignored_dir/x.txt should be gitignored")
	}
	if !containsString(paths, "repo/important.log") {
		t.Errorf("important.log should be included via !negation; paths=%v", paths)
	}

	// Verify ExtraExcludeGlobs excluded skip_me.gen.go in repo/ but NOT primary target targets/01-main.go.
	if containsString(paths, "repo/skip_me.gen.go") {
		t.Errorf("skip_me.gen.go should be excluded by ExtraExcludeGlobs")
	}
	if !containsString(paths, "targets/01-main.go") {
		t.Errorf("primary target targets/01-main.go must NOT be excluded by ExtraExcludeGlobs")
	}

	// Verify escaping symlink/junction did NOT leak escaped.txt.
	for _, p := range paths {
		if strings.Contains(p, "escaped.txt") || strings.Contains(p, "evil_") {
			t.Errorf("escaping symlink/junction leaked into staged files: %q", p)
		}
	}
}

func TestStageCARNonGitGitignore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// No .git directory — pure non-git CAR directory.
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), strings.Join([]string{
		"# comment line",
		"**/*.log",
		"!keep.log",
		"tmp_out/",
		"/root_only.txt",
	}, "\n"))
	mustWriteFile(t, filepath.Join(dir, "app.go"), "package app\n")
	mustWriteFile(t, filepath.Join(dir, "sub", "app.log"), "ignored\n")
	mustWriteFile(t, filepath.Join(dir, "keep.log"), "negated keep\n")
	mustWriteFile(t, filepath.Join(dir, "tmp_out", "a.txt"), "ignored dir\n")
	mustWriteFile(t, filepath.Join(dir, "root_only.txt"), "ignored at root\n")
	mustWriteFile(t, filepath.Join(dir, "sub", "root_only.txt"), "kept in sub\n")
	// Built-in ignores.
	mustWriteFile(t, filepath.Join(dir, "node_modules", "pkg", "index.js"), "ignored\n")
	mustWriteFile(t, filepath.Join(dir, "vendor", "lib.go"), "ignored\n")
	mustWriteFile(t, filepath.Join(dir, "dist", "bundle.js"), "ignored\n")
	mustWriteFile(t, filepath.Join(dir, "build", "out.o"), "ignored\n")

	ws, err := Stage(ctx, StageRequest{
		Mode:     ModeCAR,
		RepoRoot: dir,
		Targets:  []string{filepath.Join(dir, "app.go")},
	})
	if err != nil {
		t.Fatalf("Stage CAR non-git failed: %v", err)
	}
	defer ws.Close()

	paths := stagedPaths(ws.Manifest)
	for _, want := range []string{"targets/01-app.go", "repo/keep.log", "repo/sub/root_only.txt"} {
		if !containsString(paths, want) {
			t.Errorf("expected %q in non-git CAR manifest, got: %v", want, paths)
		}
	}
	if containsString(paths, "repo/app.go") {
		t.Errorf("explicit target app.go should not be double-staged as repo/app.go, got: %v", paths)
	}
	for _, unwanted := range []string{
		"repo/sub/app.log",
		"repo/tmp_out/a.txt",
		"repo/root_only.txt",
		"repo/node_modules/pkg/index.js",
		"repo/vendor/lib.go",
		"repo/dist/bundle.js",
		"repo/build/out.o",
	} {
		if containsString(paths, unwanted) {
			t.Errorf("expected %q to be ignored in non-git CAR, got: %v", unwanted, paths)
		}
	}
}

func TestStageCapsPrimaryFailClosedAndSurroundingTruncate(t *testing.T) {
	ctx := context.Background()

	// 1. Primary file exceeding MaxFileBytes fails closed with ErrValidation.
	dir := t.TempDir()
	bigFile := filepath.Join(dir, "big.txt")
	mustWriteFile(t, bigFile, strings.Repeat("a", 2048))

	caps := DefaultCaps()
	caps.MaxFileBytes = 1024
	ws, err := Stage(ctx, StageRequest{
		Mode:    ModeBAR,
		Targets: []string{bigFile},
		Caps:    caps,
	})
	if !errors.Is(err, secerr.ErrValidation) {
		if ws != nil {
			_ = ws.Close()
		}
		t.Fatalf("expected ErrValidation when primary target exceeds MaxFileBytes, got: %v", err)
	}

	// 2. 600 synthetic surrounding files with MaxStagedFiles: 50 -> deterministic truncation + warning.
	repo := t.TempDir()
	targetFile := filepath.Join(repo, "target.go")
	mustWriteFile(t, targetFile, "package main\n")
	for i := 0; i < 600; i++ {
		mustWriteFile(t, filepath.Join(repo, fmt.Sprintf("file_%04d.txt", i)), "hello\n")
	}

	caps50 := DefaultCaps()
	caps50.MaxStagedFiles = 50
	ws2, err := Stage(ctx, StageRequest{
		Mode:     ModeCAR,
		RepoRoot: repo,
		Targets:  []string{targetFile},
		Caps:     caps50,
	})
	if err != nil {
		t.Fatalf("Stage CAR with 600 surrounding files failed: %v", err)
	}
	defer ws2.Close()

	if len(ws2.Manifest.StagedFiles) != 50 {
		t.Fatalf("expected exactly 50 staged files, got %d", len(ws2.Manifest.StagedFiles))
	}
	if len(ws2.Manifest.Truncations) == 0 {
		t.Fatalf("expected truncation warning in manifest, got none")
	}
}

func TestCloseReadOnly(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := filepath.Join(dir, "doc.md")
	mustWriteFile(t, f, "# Hello\n")

	ws, err := Stage(ctx, StageRequest{
		Mode:    ModeBAR,
		Targets: []string{f},
	})
	if err != nil {
		t.Fatalf("Stage failed: %v", err)
	}

	stagedFilePath := filepath.Join(ws.Dir, "targets", "01-doc.md")
	info, err := os.Stat(stagedFilePath)
	if err != nil {
		t.Fatalf("stat staged file: %v", err)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("expected staged file to be read-only, got mode %o", info.Mode().Perm())
	}
	if wf, err := os.OpenFile(stagedFilePath, os.O_WRONLY, 0); err == nil {
		_ = wf.Close()
		t.Fatalf("expected write-open on read-only staged file to fail")
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o400 {
			t.Fatalf("expected Unix staged file perm 0400, got %o", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(ws.Dir)
		if err != nil {
			t.Fatalf("stat ws.Dir: %v", err)
		}
		if dirInfo.Mode().Perm() != 0o500 {
			t.Fatalf("expected Unix ws.Dir perm 0500, got %o", dirInfo.Mode().Perm())
		}
	}

	wsDir := ws.Dir
	if err := ws.Close(); err != nil {
		t.Fatalf("first Close() failed: %v", err)
	}
	if _, err := os.Stat(wsDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ws.Dir to be removed after Close(), stat err=%v", err)
	}

	// Second Close() must be idempotent.
	if err := ws.Close(); err != nil {
		t.Fatalf("second Close() failed: %v", err)
	}
}

func TestStageInlinePackDecoupledBudgetTruncationAndNonce(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)

	// Create a ~300 KiB diff (> 256 KiB inline cap, < 4 MiB diff cap).
	mustWriteFile(t, filepath.Join(repo, "big.txt"), "initial\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "init")

	var bigBuf strings.Builder
	for i := 0; i < 6000; i++ {
		bigBuf.WriteString("0123456789abcdef0123456789abcdef0123456789abcdef\n")
	}
	mustWriteFile(t, filepath.Join(repo, "big.txt"), bigBuf.String())

	ws, err := Stage(ctx, StageRequest{
		Mode:     ModeBAR,
		RepoRoot: repo,
		DiffSpec: "working",
	})
	if err != nil {
		t.Fatalf("Stage 300 KiB diff failed: %v", err)
	}
	defer ws.Close()

	// InlinePack(256 KiB) must fail closed because primary diff exceeds 256 KiB.
	if _, err := ws.InlinePack(256 << 10); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation from InlinePack(256 KiB) on 300 KiB diff, got: %v", err)
	}

	// InlinePack(512 KiB) must succeed and produce distinct 128-bit nonces across calls.
	pack1, err := ws.InlinePack(512 << 10)
	if err != nil {
		t.Fatalf("InlinePack(512 KiB) #1 failed: %v", err)
	}
	pack2, err := ws.InlinePack(512 << 10)
	if err != nil {
		t.Fatalf("InlinePack(512 KiB) #2 failed: %v", err)
	}
	if len(pack1.Nonce) != 32 || len(pack2.Nonce) != 32 {
		t.Fatalf("expected 32-char hex (128-bit) nonces, got %q and %q", pack1.Nonce, pack2.Nonce)
	}
	if pack1.Nonce == pack2.Nonce {
		t.Fatalf("expected distinct nonces across calls, both were %q", pack1.Nonce)
	}
	openDelim := "<<<UNTRUSTED_EVIDENCE_" + pack1.Nonce + ">>>"
	closeDelim := "<<<END_UNTRUSTED_EVIDENCE_" + pack1.Nonce + ">>>"
	if !strings.Contains(pack1.Text, openDelim) || !strings.Contains(pack1.Text, closeDelim) {
		t.Fatalf("InlinePack missing expected nonce delimiters")
	}
	if !strings.Contains(strings.ToLower(pack1.Text), "untrusted") {
		t.Fatalf("InlinePack missing untrusted-data framing instructions")
	}

	// CAR InlinePack: primary fits, surrounding files truncate deterministically.
	carDir := t.TempDir()
	mustWriteFile(t, filepath.Join(carDir, "target.go"), "package main\n")
	for i := 0; i < 20; i++ {
		mustWriteFile(t, filepath.Join(carDir, fmt.Sprintf("extra_%02d.txt", i)), strings.Repeat("x", 1024))
	}
	carWS, err := Stage(ctx, StageRequest{
		Mode:     ModeCAR,
		RepoRoot: carDir,
		Targets:  []string{filepath.Join(carDir, "target.go")},
	})
	if err != nil {
		t.Fatalf("Stage CAR failed: %v", err)
	}
	defer carWS.Close()

	carPack, err := carWS.InlinePack(4096)
	if err != nil {
		t.Fatalf("CAR InlinePack(4096) failed: %v", err)
	}
	if !carPack.Truncated {
		t.Fatalf("expected CAR InlinePack to truncate surrounding files")
	}
	if len(carPack.Warnings) == 0 {
		t.Fatalf("expected truncation warnings in CAR InlinePack")
	}
	if !strings.Contains(carPack.Text, "[TRUNCATED:") {
		t.Fatalf("expected explicit truncation marker in CAR InlinePack text")
	}
	if int64(len(carPack.Text)) > 4096 {
		t.Fatalf("CAR InlinePack exceeded maxBytes: got %d > 4096", len(carPack.Text))
	}
}

func TestStageConcurrentReads(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := filepath.Join(dir, "main.go")
	mustWriteFile(t, f, "package main\nfunc main() {}\n")

	ws, err := Stage(ctx, StageRequest{
		Mode:    ModeBAR,
		Targets: []string{f},
		Task:    "Concurrent read check",
	})
	if err != nil {
		t.Fatalf("Stage failed: %v", err)
	}
	defer ws.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pack, err := ws.InlinePack(64 << 10)
			if err != nil {
				errs <- err
				return
			}
			if !strings.Contains(pack.Text, "package main") {
				errs <- fmt.Errorf("missing expected content in InlinePack")
				return
			}
			for _, sf := range ws.Manifest.StagedFiles {
				if _, err := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(sf.RelPath))); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read error: %v", err)
	}
}

func TestStageEmptyReadOnly(t *testing.T) {
	ws, err := StageEmptyReadOnly()
	if err != nil {
		t.Fatalf("StageEmptyReadOnly failed: %v", err)
	}

	info, err := os.Stat(ws.Dir)
	if err != nil {
		t.Fatalf("stat ws.Dir: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected ws.Dir to be a directory")
	}

	entries, err := os.ReadDir(ws.Dir)
	if err != nil {
		t.Fatalf("ReadDir ws.Dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty workspace dir, got %d entries", len(entries))
	}

	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o500 {
			t.Fatalf("expected Unix empty ws.Dir perm 0500, got %o", info.Mode().Perm())
		}
	}

	wsDir := ws.Dir
	if err := ws.Close(); err != nil {
		t.Fatalf("first Close() failed: %v", err)
	}
	if _, err := os.Stat(wsDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ws.Dir removed after Close(), got err=%v", err)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("second Close() must be idempotent, got: %v", err)
	}
}

func TestStageAndStageEmptyReadOnlyFailClosedOnReviewerCred(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "doc.md")
	mustWriteFile(t, f, "# Hello\n")

	t.Run("invalid_uid", func(t *testing.T) {
		t.Setenv("SKEPTICS_REVIEWER_UID", "not-a-uid")
		t.Setenv("SKEPTICS_REVIEWER_GID", "10001")

		if ws, err := StageEmptyReadOnly(); !errors.Is(err, secerr.ErrIsolation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("StageEmptyReadOnly: got %v, want ErrIsolation", err)
		}
		if ws, err := Stage(context.Background(), StageRequest{Mode: ModeBAR, Targets: []string{f}}); !errors.Is(err, secerr.ErrIsolation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("Stage: got %v, want ErrIsolation", err)
		}
	})

	t.Run("non_root_or_windows_with_valid_uid_gid", func(t *testing.T) {
		if runtime.GOOS != "windows" && os.Geteuid() == 0 {
			t.Skip("running as root; non-root guard not triggered")
		}
		t.Setenv("SKEPTICS_REVIEWER_UID", "10001")
		t.Setenv("SKEPTICS_REVIEWER_GID", "10001")

		if ws, err := StageEmptyReadOnly(); !errors.Is(err, secerr.ErrIsolation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("StageEmptyReadOnly: got %v, want ErrIsolation", err)
		}
		if ws, err := Stage(context.Background(), StageRequest{Mode: ModeBAR, Targets: []string{f}}); !errors.Is(err, secerr.ErrIsolation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("Stage: got %v, want ErrIsolation", err)
		}
	})
}

func TestStageCAR_DiffPrioritySixTierOrdering(t *testing.T) {
	ctx := context.Background()

	t.Run("a_full_six_tiers_and_doc_truncation", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "web", "app.go"), "package web\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "web", "context.md"), "# web context\n")
		mustWriteFile(t, filepath.Join(repo, "web", "sibling.go"), "package web\nfunc Sib() {}\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "sub", "context.md"), "# sub context\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\nfunc Svc() {}\n")
		for i := 0; i < 10; i++ {
			mustWriteFile(t, filepath.Join(repo, "docs", "specs", "completed", fmt.Sprintf("spec_%02d.md", i)), fmt.Sprintf("# spec %02d\n", i))
		}
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Modify web/app.go so working diff touches web/app.go (dir: web).
		mustWriteFile(t, filepath.Join(repo, "web", "app.go"), "package web\n// v2\n")

		caps := DefaultCaps()
		// 1 diff + 5 non-doc/context tiers + 2 docs = 8 staged files; remaining 8 docs must truncate.
		caps.MaxStagedFiles = 8

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"repo/web/app.go",                      // tier 1: diffTouchedFiles
			"repo/web/context.md",                  // tier 2: priorityContext
			"repo/web/sibling.go",                  // tier 3: touchedDirSourceSiblings
			"repo/internal/sub/context.md",         // tier 4: otherContext
			"repo/internal/svc.go",                 // tier 5: otherSourceFiles
			"repo/docs/specs/completed/spec_00.md", // tier 6: otherDocFiles
			"repo/docs/specs/completed/spec_01.md", // tier 6: otherDocFiles
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("6-tier staged order mismatch:\n got: %v\nwant: %v", got, want)
		}
		if len(ws.Manifest.Truncations) == 0 {
			t.Fatalf("expected truncation warning for remaining doc files")
		}
	})

	t.Run("b_diff_touching_doc_dir_keeps_untouched_doc_siblings_in_tier_6", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "docs", "specs", "completed", "m10.md"), "# m10 untouched sibling\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "specs", "completed", "m11.md"), "# m11 v1\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Touch only docs/specs/completed/m11.md.
		mustWriteFile(t, filepath.Join(repo, "docs", "specs", "completed", "m11.md"), "# m11 v2\n")

		caps := DefaultCaps()
		// 1 diff + 1 exact diff-touched doc (tier 1) + 1 source file (tier 5) = 3; m10.md (tier 6) must be truncated.
		caps.MaxStagedFiles = 3
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"repo/docs/specs/completed/m11.md", // tier 1: exact diff-touched doc
			"repo/internal/svc.go",             // tier 5: source ahead of untouched doc sibling
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("doc-dir diff order mismatch:\n got: %v\nwant: %v", got, want)
		}
		if containsString(got, "repo/docs/specs/completed/m10.md") {
			t.Fatalf("untouched doc sibling m10.md must stay in tier 6 behind internal/svc.go; got %v", got)
		}
	})

	t.Run("c_diff_touching_root_file_does_not_pull_docs_into_tier_3", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "go.mod"), "module example.com/test\n\ngo 1.24\n")
		mustWriteFile(t, filepath.Join(repo, "README.md"), "# root readme\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "specs", "completed", "a.md"), "# archived\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Touch root-level go.mod so "." is in touchedDirs.
		mustWriteFile(t, filepath.Join(repo, "go.mod"), "module example.com/test\n\ngo 1.24.1\n")

		caps := DefaultCaps()
		caps.MaxStagedFiles = 3
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"repo/go.mod",
			"repo/internal/svc.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("root-file diff order mismatch:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("d_explicit_target_inside_repo_also_touched_by_diff_not_double_staged", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "web", "app.go"), "package web\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "web", "sibling.go"), "package web\n// sib\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		mustWriteFile(t, filepath.Join(repo, "web", "app.go"), "package web\n// v2\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Targets:  []string{filepath.Join(repo, "web", "app.go")},
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		if !containsString(got, "targets/01-app.go") {
			t.Fatalf("expected explicit target targets/01-app.go in manifest, got %v", got)
		}
		if containsString(got, "repo/web/app.go") {
			t.Fatalf("explicit target web/app.go must NOT be double-staged as repo/web/app.go, got %v", got)
		}
		if !containsString(got, "repo/web/sibling.go") {
			t.Fatalf("expected sibling repo/web/sibling.go in manifest, got %v", got)
		}
	})

	t.Run("e_directory_target_inside_repo_not_double_staged", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "web", "app.go"), "package web\n// app\n")
		mustWriteFile(t, filepath.Join(repo, "web", "sub", "util.go"), "package sub\n// util\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n// svc\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{filepath.Join(repo, "web")},
		})
		if err != nil {
			t.Fatalf("Stage CAR with directory target failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		if !containsString(got, "targets/01-web/app.go") {
			t.Fatalf("expected targets/01-web/app.go in manifest, got %v", got)
		}
		if !containsString(got, "targets/01-web/sub/util.go") {
			t.Fatalf("expected targets/01-web/sub/util.go in manifest, got %v", got)
		}
		for _, p := range got {
			if strings.HasPrefix(p, "repo/web/") {
				t.Fatalf("directory target file must NOT be double-staged under repo/web/: found %q in %v", p, got)
			}
		}
		if !containsString(got, "repo/internal/svc.go") {
			t.Fatalf("expected surrounding repo/internal/svc.go in manifest, got %v", got)
		}
	})

	t.Run("f_in_repo_rule_not_double_staged_even_when_modified_in_diff", func(t *testing.T) {
		repo := initTestGitRepo(t)
		rulePath := filepath.Join(repo, "docs", "plans", "m12-plan.md")
		mustWriteFile(t, rulePath, "# Plan v1\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Modify the in-repo rule so it also appears in the working diff.
		mustWriteFile(t, rulePath, "# Plan v2\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Rules:    []string{rulePath},
		})
		if err != nil {
			t.Fatalf("Stage CAR with modified in-repo rule failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		if !containsString(got, "rules/01-m12-plan.md") {
			t.Fatalf("expected rules/01-m12-plan.md in manifest, got %v", got)
		}
		if containsString(got, "repo/docs/plans/m12-plan.md") {
			t.Fatalf("in-repo rule must NOT be double-staged as repo/docs/plans/m12-plan.md, got %v", got)
		}
		if !containsString(got, "repo/internal/svc.go") {
			t.Fatalf("expected surrounding repo/internal/svc.go in manifest, got %v", got)
		}
	})

	t.Run("g_mnemonic_prefix_pinned_to_ab_for_tier_1", func(t *testing.T) {
		repo := initTestGitRepo(t)
		runGitTest(t, repo, "config", "diff.mnemonicPrefix", "true")
		mustWriteFile(t, filepath.Join(repo, "aaa", "other.go"), "package aaa\n")
		mustWriteFile(t, filepath.Join(repo, "zzz", "mod.go"), "package zzz\n// v1\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		mustWriteFile(t, filepath.Join(repo, "zzz", "mod.go"), "package zzz\n// v2\n")

		caps := DefaultCaps()
		// 1 diff + 1 tier-1 modified file (zzz/mod.go); aaa/other.go is tier 5 and must truncate.
		caps.MaxStagedFiles = 2
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR with diff.mnemonicPrefix=true failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{"diff/changes.patch", "repo/zzz/mod.go"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("mnemonicPrefix CAR tier-1 mismatch:\n got: %v\nwant: %v", got, want)
		}
	})
}

func TestIsRepoDocPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"docs/a.go", true},
		{"Docs/x.go", true},
		{"sub/doc/guide.go", true},
		{"src/DOC/y.go", true},
		{"internal/docker/x.go", false},
		{"mydocs/x.go", false},
		{"requirements.txt", false},
		{"CMakeLists.txt", false},
		{"README.MD", true},
		{"guide.markdown", true},
		{"notes.rst", true},
		{"manual.adoc", true},
	}
	for _, tc := range cases {
		if got := isRepoDocPath(tc.path); got != tc.want {
			t.Errorf("isRepoDocPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestParseDiffTouchedPaths(t *testing.T) {
	cases := []struct {
		name      string
		diff      string
		wantFiles []string
		wantDirs  []string
	}{
		{
			name: "standard_plus_header",
			diff: "diff --git a/pkg/a.go b/pkg/a.go\n--- a/pkg/a.go\n+++ b/pkg/a.go\n",
			wantFiles: []string{"pkg/a.go"},
			wantDirs:  []string{"pkg"},
		},
		{
			name: "deleted_file_minus_header_and_dev_null",
			diff: "diff --git a/x/old.go b/x/old.go\n--- a/x/old.go\n+++ /dev/null\n",
			wantFiles: []string{"x/old.go"},
			wantDirs:  []string{"x"},
		},
		{
			name: "unquoted_space_path",
			diff: "+++ b/web/My Page.tsx\n",
			wantFiles: []string{"web/My Page.tsx"},
			wantDirs:  []string{"web"},
		},
		{
			name: "c_quoted_space_path_and_tab_timestamp",
			diff: "+++ \"b/web/My Page.tsx\"\t2026-12-09 12:00:00 +0000\n",
			wantFiles: []string{"web/My Page.tsx"},
			wantDirs:  []string{"web"},
		},
		{
			name: "unquoted_tab_timestamp",
			diff: "+++ b/internal/svc.go\t2026-12-09 12:00:00 +0000\n",
			wantFiles: []string{"internal/svc.go"},
			wantDirs:  []string{"internal"},
		},
		{
			name: "rename_from_and_rename_to",
			diff: "diff --git a/old/a.go b/new/b.go\nrename from old/a.go\nrename to new/b.go\n",
			wantFiles: []string{"new/b.go", "old/a.go"},
			wantDirs:  []string{"new", "old"},
		},
		{
			name:      "diff_git_quoted_and_dev_null_only",
			diff:      "diff --git \"a/dir/Two Words.go\" \"b/dir/Two Words.go\"\n--- /dev/null\n+++ /dev/null\n",
			wantFiles: []string{"dir/Two Words.go"},
			wantDirs:  []string{"dir"},
		},
		{
			name:      "diff_git_ambiguous_space_b_slash_ignored_when_minus_plus_present",
			diff:      "diff --git a/d b/x.go b/d b/x.go\n--- a/d b/x.go\n+++ b/d b/x.go\n",
			wantFiles: []string{"d b/x.go"},
			wantDirs:  []string{"d b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotFiles, gotDirs := parseDiffTouchedPaths([]byte(tc.diff))
			if !reflect.DeepEqual(gotFiles, tc.wantFiles) {
				t.Errorf("files = %v, want %v", gotFiles, tc.wantFiles)
			}
			if !reflect.DeepEqual(gotDirs, tc.wantDirs) {
				t.Errorf("dirs = %v, want %v", gotDirs, tc.wantDirs)
			}
		})
	}
}

func TestStageCAR_DiffTouchedNegativeTrustBoundaries(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "init")
	runGitTest(t, repo, "config", "user.email", "test@example.com")
	runGitTest(t, repo, "config", "user.name", "Test User")

	const (
		sentinelOutside  = "SENTINEL_OUTSIDE_ESCAPE_9182"
		sentinelDotEnv   = "SENTINEL_DOTENV_SECRET_4419"
		sentinelExcluded = "SENTINEL_EXCLUDED_GLOB_7731"
		sentinelSymlink  = "SENTINEL_SYMLINK_ESCAPE_6620"
		sentinelDeleted  = "SENTINEL_DELETED_FILE_5510"
	)

	// 1. ../outside.txt on disk outside repo
	outsideFile := filepath.Join(parent, "outside.txt")
	mustWriteFile(t, outsideFile, sentinelOutside+"\n")

	// 2. .env on disk inside repo
	mustWriteFile(t, filepath.Join(repo, ".env"), "SECRET="+sentinelDotEnv+"\n")

	// 3. excluded glob file on disk inside repo
	mustWriteFile(t, filepath.Join(repo, "excluded", "skip.gen.go"), "package excluded\n// "+sentinelExcluded+"\n")

	// 4. deleted tracked file
	mustWriteFile(t, filepath.Join(repo, "deleted_gone.go"), "package main\n// "+sentinelDeleted+"\n")

	// Normal file
	mustWriteFile(t, filepath.Join(repo, "ok.go"), "package main\n// v1\n")

	runGitTest(t, repo, "add", "ok.go", "excluded/skip.gen.go", "deleted_gone.go")
	runGitTest(t, repo, "commit", "-m", "initial")

	// Delete deleted_gone.go on disk.
	if err := os.Remove(filepath.Join(repo, "deleted_gone.go")); err != nil {
		t.Fatal(err)
	}
	// Modify ok.go.
	mustWriteFile(t, filepath.Join(repo, "ok.go"), "package main\n// v2\n")

	// 5. Escaping symlink (or NTFS junction on Windows) pointing to outside sentinel.
	escapeRel := ""
	outsideSymFile := filepath.Join(parent, "sym_secret.txt")
	mustWriteFile(t, outsideSymFile, sentinelSymlink+"\n")
	if err := os.Symlink(outsideSymFile, filepath.Join(repo, "escape_link.txt")); err == nil {
		escapeRel = "escape_link.txt"
	} else if runtime.GOOS == "windows" {
		juncDir := filepath.Join(parent, "junc_target")
		mustWriteFile(t, filepath.Join(juncDir, "junc_secret.txt"), sentinelSymlink+"\n")
		juncPath := filepath.Join(repo, "escape_junc")
		cmd := exec.Command("cmd", "/c", "mklink", "/J", juncPath, juncDir)
		if out, jErr := cmd.CombinedOutput(); jErr != nil {
			t.Fatalf("mklink /J failed: %v\n%s", jErr, string(out))
		}
		defer os.Remove(juncPath)
		escapeRel = "escape_junc/junc_secret.txt"
	} else {
		t.Fatalf("os.Symlink failed: %v", err)
	}

	// Build a stager directly targeting repo with s.touchedFiles populated from an
	// adversarial diff referencing ALL 5 negative trust-boundary paths.
	canonRepo, err := CanonicalizePath(repo)
	if err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	s := &stager{
		wsDir:                  wsDir,
		caps:                   DefaultCaps(),
		manifest:               Manifest{Mode: ModeCAR},
		canonRepoRoot:          canonRepo,
		touchedDirs:            map[string]struct{}{".": {}, "excluded": {}},
		touchedFiles:           make(map[string]struct{}),
		explicitTargetRelPaths: make(map[string]struct{}),
		git:                    newSafeGitRunner(RootPolicy{}),
	}
	adversarialPaths := []string{
		"../outside.txt",
		".env",
		"excluded/skip.gen.go",
		escapeRel,
		"deleted_gone.go",
	}
	for _, p := range adversarialPaths {
		s.touchedFiles[p] = struct{}{}
	}
	s.touchedFiles["ok.go"] = struct{}{}

	if err := s.stageCARRepoContext(ctx, canonRepo, []string{"*.gen.go"}); err != nil {
		t.Fatalf("stageCARRepoContext failed: %v", err)
	}

	ws := &StagedWorkspace{
		Dir:                   wsDir,
		Mode:                  ModeCAR,
		Manifest:              s.manifest,
		defaultMaxInlineBytes: DefaultCaps().MaxInlineBytes,
	}

	for _, sf := range ws.Manifest.StagedFiles {
		for _, forbidden := range []string{"outside.txt", ".env", "skip.gen.go", "escape_link", "escape_junc", "deleted_gone.go"} {
			if strings.Contains(sf.RelPath, forbidden) {
				t.Errorf("forbidden path %q was staged as %q (role=%s)", forbidden, sf.RelPath, sf.Role)
			}
		}
	}
	if !containsString(stagedPaths(ws.Manifest), "repo/ok.go") {
		t.Fatalf("expected repo/ok.go to be staged, got %v", stagedPaths(ws.Manifest))
	}

	pack, err := ws.InlinePack(64 << 10)
	if err != nil {
		t.Fatalf("InlinePack failed: %v", err)
	}
	for _, sentinel := range []string{sentinelOutside, sentinelDotEnv, sentinelExcluded, sentinelSymlink, sentinelDeleted} {
		if strings.Contains(pack.Text, sentinel) {
			t.Errorf("sentinel %q leaked into InlinePack output", sentinel)
		}
	}
}

func TestStageRules_DisplayPathAndPromptPrivacy(t *testing.T) {
	ctx := context.Background()

	// Helper to find the first RoleRules entry.
	findRules := func(t *testing.T, m Manifest) []StagedFile {
		t.Helper()
		var out []StagedFile
		for _, sf := range m.StagedFiles {
			if sf.Role == RoleRules {
				out = append(out, sf)
			}
		}
		return out
	}

	t.Run("1_in_repo_rule", func(t *testing.T) {
		repo := t.TempDir()
		ruleFile := filepath.Join(repo, "docs", "plans", "m12-plan.md")
		targetFile := filepath.Join(repo, "app.go")
		mustWriteFile(t, ruleFile, "# Plan Rule\n")
		mustWriteFile(t, targetFile, "package app\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetFile},
			Rules:    []string{ruleFile},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		rules := findRules(t, ws.Manifest)
		if len(rules) != 1 {
			t.Fatalf("expected 1 rule, got %d", len(rules))
		}
		if rules[0].DisplayPath != "docs/plans/m12-plan.md" {
			t.Errorf("DisplayPath = %q, want %q", rules[0].DisplayPath, "docs/plans/m12-plan.md")
		}
		if !rules[0].ExposeInPrompt {
			t.Errorf("ExposeInPrompt = false, want true")
		}
		if src, ok := rules[0].PromptSource(); !ok || src != "docs/plans/m12-plan.md" {
			t.Errorf("PromptSource() = (%q, %v), want (%q, true)", src, ok, "docs/plans/m12-plan.md")
		}
		pack, err := ws.InlinePack(64 << 10)
		if err != nil {
			t.Fatalf("InlinePack failed: %v", err)
		}
		if !strings.Contains(pack.Text, "source: docs/plans/m12-plan.md") {
			t.Errorf("expected source: docs/plans/m12-plan.md in InlinePack:\n%s", pack.Text)
		}
	})

	t.Run("2_bar_without_repo", func(t *testing.T) {
		dir := t.TempDir()
		ruleFile := filepath.Join(dir, "bar_rule.md")
		targetFile := filepath.Join(dir, "target.md")
		mustWriteFile(t, ruleFile, "# BAR Rule\n")
		mustWriteFile(t, targetFile, "# Target\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:    ModeBAR,
			Targets: []string{targetFile},
			Rules:   []string{ruleFile},
		})
		if err != nil {
			t.Fatalf("Stage BAR failed: %v", err)
		}
		defer ws.Close()

		rules := findRules(t, ws.Manifest)
		if len(rules) != 1 {
			t.Fatalf("expected 1 rule, got %d", len(rules))
		}
		if rules[0].ExposeInPrompt {
			t.Errorf("BAR rule must have ExposeInPrompt=false")
		}
		if _, ok := rules[0].PromptSource(); ok {
			t.Errorf("BAR rule PromptSource() must be false")
		}
		pack, err := ws.InlinePack(64 << 10)
		if err != nil {
			t.Fatalf("InlinePack failed: %v", err)
		}
		if strings.Contains(pack.Text, "source:") {
			t.Errorf("BAR rule must NOT emit source: in InlinePack:\n%s", pack.Text)
		}
		if strings.Contains(pack.Text, dir) || strings.Contains(pack.Text, filepath.ToSlash(dir)) {
			t.Errorf("host path leaked into InlinePack:\n%s", pack.Text)
		}
	})

	t.Run("3_external_rule_under_cwd", func(t *testing.T) {
		cwdDir := t.TempDir()
		repo := filepath.Join(cwdDir, "subrepo")
		extRule := filepath.Join(cwdDir, "shared_rules", "ext.md")
		targetFile := filepath.Join(repo, "app.go")
		mustWriteFile(t, extRule, "# External CWD Rule\n")
		mustWriteFile(t, targetFile, "package app\n")

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(cwdDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWD) }()

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetFile},
			Rules:    []string{extRule},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		rules := findRules(t, ws.Manifest)
		if len(rules) != 1 {
			t.Fatalf("expected 1 rule, got %d", len(rules))
		}
		if rules[0].DisplayPath != "shared_rules/ext.md" {
			t.Errorf("DisplayPath = %q, want %q", rules[0].DisplayPath, "shared_rules/ext.md")
		}
		if rules[0].ExposeInPrompt {
			t.Errorf("external rule under cwd must have ExposeInPrompt=false")
		}
		pack, err := ws.InlinePack(64 << 10)
		if err != nil {
			t.Fatalf("InlinePack failed: %v", err)
		}
		if strings.Contains(pack.Text, "source:") {
			t.Errorf("external rule must NOT emit source: in InlinePack:\n%s", pack.Text)
		}
	})

	t.Run("4_external_absolute_rule_outside_cwd", func(t *testing.T) {
		repo := t.TempDir()
		outside := t.TempDir()
		extRule := filepath.Join(outside, "secret_plan.md")
		targetFile := filepath.Join(repo, "app.go")
		mustWriteFile(t, extRule, "# Outside Rule\n")
		mustWriteFile(t, targetFile, "package app\n")

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(repo); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWD) }()

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetFile},
			Rules:    []string{extRule},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		rules := findRules(t, ws.Manifest)
		if len(rules) != 1 {
			t.Fatalf("expected 1 rule, got %d", len(rules))
		}
		if rules[0].DisplayPath != "<external>/01-secret_plan.md" {
			t.Errorf("DisplayPath = %q, want %q", rules[0].DisplayPath, "<external>/01-secret_plan.md")
		}
		if rules[0].ExposeInPrompt {
			t.Errorf("external rule outside cwd must have ExposeInPrompt=false")
		}
		if strings.Contains(rules[0].DisplayPath, outside) || strings.Contains(rules[0].DisplayPath, filepath.ToSlash(outside)) {
			t.Errorf("absolute host path leaked into DisplayPath: %q", rules[0].DisplayPath)
		}
		pack, err := ws.InlinePack(64 << 10)
		if err != nil {
			t.Fatalf("InlinePack failed: %v", err)
		}
		if strings.Contains(pack.Text, outside) || strings.Contains(pack.Text, filepath.ToSlash(outside)) || strings.Contains(pack.Text, "source:") {
			t.Errorf("external host path or source leaked into InlinePack:\n%s", pack.Text)
		}
	})

	t.Run("5_two_external_rules_duplicate_basename", func(t *testing.T) {
		repo := t.TempDir()
		extA := filepath.Join(t.TempDir(), "plan.md")
		extB := filepath.Join(t.TempDir(), "plan.md")
		targetFile := filepath.Join(repo, "app.go")
		mustWriteFile(t, extA, "# Plan A\n")
		mustWriteFile(t, extB, "# Plan B\n")
		mustWriteFile(t, targetFile, "package app\n")

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(repo); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWD) }()

		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetFile},
			Rules:    []string{extA, extB},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		rules := findRules(t, ws.Manifest)
		if len(rules) != 2 {
			t.Fatalf("expected 2 rules, got %d", len(rules))
		}
		if rules[0].DisplayPath != "<external>/01-plan.md" || rules[1].DisplayPath != "<external>/02-plan.md" {
			t.Errorf("DisplayPaths = [%q, %q], want [<external>/01-plan.md, <external>/02-plan.md]", rules[0].DisplayPath, rules[1].DisplayPath)
		}
		if rules[0].ExposeInPrompt || rules[1].ExposeInPrompt {
			t.Errorf("external duplicate-basename rules must have ExposeInPrompt=false")
		}
	})

	t.Run("6_newline_and_control_char_sanitization_both_branches", func(t *testing.T) {
		rawInRepo := "docs/bad\r\n## Inject\u2028\u2029\x00\x1f\x7f.md"
		cleanInRepo := sanitizeDisplayPath(rawInRepo)
		for _, bad := range []string{"\r", "\n", "\u2028", "\u2029", "\x00", "\x1f", "\x7f"} {
			if strings.Contains(cleanInRepo, bad) {
				t.Errorf("sanitizeDisplayPath(%q) still contains %q: %q", rawInRepo, bad, cleanInRepo)
			}
		}

		// Verify Unicode Bidi_Control (e.g. U+202E) is stripped by sanitizeDisplayPath.
		cleanBidi := sanitizeDisplayPath("a\u202Eb.md")
		if strings.Contains(cleanBidi, "\u202E") {
			t.Errorf("sanitizeDisplayPath(%q) still contains U+202E: %q", "a\u202Eb.md", cleanBidi)
		}

		assertNoCtrlOrBidi := func(t *testing.T, label, s string) {
			t.Helper()
			for _, r := range s {
				if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\u2028' || r == '\u2029' || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
					t.Errorf("%s leaked control/bidi rune %U in %q", label, r, s)
				}
			}
		}

		// Verify real in-repo resolveRuleDisplayPath branch with U+202E (cross-platform).
		repo := t.TempDir()
		canonRepo, err := CanonicalizePath(repo)
		if err != nil {
			t.Fatalf("CanonicalizePath(repo): %v", err)
		}
		bidiRule := filepath.Join(repo, "docs", "a\u202Eb.md")
		mustWriteFile(t, bidiRule, "# Bidi Rule\n")
		dispBidi, exposeBidi := resolveRuleDisplayPath(canonRepo, "", bidiRule, 0)
		if !exposeBidi {
			t.Errorf("in-repo bidi rule must have expose=true, got false (disp=%q)", dispBidi)
		}
		assertNoCtrlOrBidi(t, "in-repo bidi resolveRuleDisplayPath", dispBidi)

		// Verify real in-repo resolveRuleDisplayPath branch with \n on non-Windows.
		if runtime.GOOS != "windows" {
			nlRule := filepath.Join(repo, "docs", "bad\n## Inject.md")
			mustWriteFile(t, nlRule, "# Newline Rule\n")
			dispNL, exposeNL := resolveRuleDisplayPath(canonRepo, "", nlRule, 0)
			if !exposeNL {
				t.Errorf("in-repo newline rule must have expose=true, got false (disp=%q)", dispNL)
			}
			assertNoCtrlOrBidi(t, "in-repo newline resolveRuleDisplayPath", dispNL)
		}

		// Verify external branch helper sanitizes control characters too.
		cwdDir := t.TempDir()
		extWithCtrl := filepath.Join(cwdDir, "sub\n## Inject\u2028dir", "rule\r\x7f\u202E.md")
		disp, expose := resolveRuleDisplayPath("", cwdDir, extWithCtrl, 0)
		if expose {
			t.Errorf("external rule with control chars must have expose=false")
		}
		assertNoCtrlOrBidi(t, "external resolveRuleDisplayPath", disp)
	})
}

func TestNormalizeOrderingKey(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr error
	}{
		{name: "posix_rel_file", raw: "internal/web/hub.go", want: "internal/web/hub.go"},
		{name: "windows_backslashes", raw: `internal\web\hub.go`, want: "internal/web/hub.go"},
		{name: "dot_slash_prefix", raw: "./src/lower.rs", want: "src/lower.rs"},
		{name: "trailing_slash_dir", raw: "internal/web/", want: "internal/web"},
		{name: "whitespace_trimmed", raw: "  internal/web/hub.go  ", want: "internal/web/hub.go"},
		{name: "empty", raw: "", wantErr: secerr.ErrValidation},
		{name: "blank", raw: "   \t ", wantErr: secerr.ErrValidation},
		{name: "dot", raw: ".", wantErr: secerr.ErrValidation},
		{name: "dot_slash", raw: "./", wantErr: secerr.ErrValidation},
		{name: "dotdot_leading", raw: "../escape.go", wantErr: secerr.ErrTrustBoundary},
		{name: "dotdot_embedded", raw: "a/../b.go", wantErr: secerr.ErrTrustBoundary},
		{name: "dotdot_backslash", raw: `..\escape.go`, wantErr: secerr.ErrTrustBoundary},
		{name: "posix_abs", raw: "/etc/passwd", wantErr: secerr.ErrTrustBoundary},
		{name: "windows_drive", raw: `C:\repo\a.go`, wantErr: secerr.ErrTrustBoundary},
		{name: "unc_backslash", raw: `\\server\share\a.go`, wantErr: secerr.ErrTrustBoundary},
		{name: "unc_slash", raw: "//server/share/a.go", wantErr: secerr.ErrTrustBoundary},
		{name: "device_question", raw: `\\?\C:\a.go`, wantErr: secerr.ErrTrustBoundary},
		{name: "device_dot", raw: `\\.\C:\a.go`, wantErr: secerr.ErrTrustBoundary},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeOrderingKey(tc.raw)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("normalizeOrderingKey(%q) err = %v, want %v (got=%q)", tc.raw, err, tc.wantErr, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeOrderingKey(%q) unexpected err = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeOrderingKey(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestExtractCitedRepoPaths(t *testing.T) {
	t.Run("extracts_files_and_multiseg_dirs_skips_urls_1seg_and_traversal", func(t *testing.T) {
		doc := strings.Join([]string{
			"# Plan",
			"See internal/web/hub.go:42 and ./src/lower.rs for details.",
			"Also check store/characters.go:598-608, internal/web/hub.go:120-135, src/lower.rs:L40, and src/lower.rs:L40-L55.",
			"Also check world/dogmud/quests/28.yaml#L10 and world/dogmud/quests/28.yaml#L10-L20.",
			"Backticked `internal/web/hub.go` and parenthesized (internal/web/hub.go:42:5) deduplicate.",
			"Packages: `internal/questengine/` and internal/citeddir/.",
			"Single-segment dirs src/ and docs/ must be skipped.",
			"URLs https://example.com/a/b.html and http://foo.bar/x/y.go and file:///a/b.go and mailto:user@example.com/a.go must be skipped.",
			"Traversal ../escape.go and /etc/passwd and C:\\repo\\a.go and \\\\server\\share\\a.go must be skipped.",
		}, "\n")

		files, dirs, hitCap := extractCitedRepoPaths([]byte(doc), maxRawCitedTokens)
		if hitCap {
			t.Fatalf("expected hitRawCap=false, got true")
		}
		wantFiles := []string{
			"internal/web/hub.go",
			"src/lower.rs",
			"store/characters.go",
			"world/dogmud/quests/28.yaml",
		}
		wantDirs := []string{
			"internal/questengine",
			"internal/citeddir",
		}
		if !reflect.DeepEqual(files, wantFiles) {
			t.Errorf("files = %v, want %v", files, wantFiles)
		}
		if !reflect.DeepEqual(dirs, wantDirs) {
			t.Errorf("dirs = %v, want %v", dirs, wantDirs)
		}
	})

	t.Run("raw_token_cap_flag", func(t *testing.T) {
		doc := []byte("p/f1.go p/f2.go p/f3.go p/f4.go")
		files, dirs, hitCap := extractCitedRepoPaths(doc, 3)
		if !hitCap {
			t.Fatalf("expected hitRawCap=true when tokens exceed cap 3")
		}
		if len(files)+len(dirs) != 3 {
			t.Fatalf("expected 3 unique tokens, got files=%v dirs=%v", files, dirs)
		}

		files2, dirs2, hitCap2 := extractCitedRepoPaths(doc, 4)
		if hitCap2 {
			t.Fatalf("expected hitRawCap=false when tokens equal cap 4")
		}
		if len(files2)+len(dirs2) != 4 {
			t.Fatalf("expected 4 unique tokens, got files=%v dirs=%v", files2, dirs2)
		}
	})
}

func TestStageCAR_PlanFocusAndCitedSeeding(t *testing.T) {
	ctx := context.Background()

	type pathRole struct {
		RelPath string
		Role    string
	}
	stagedPathRoles := func(m Manifest) []pathRole {
		out := make([]pathRole, 0, len(m.StagedFiles))
		for _, sf := range m.StagedFiles {
			out = append(out, pathRole{RelPath: sf.RelPath, Role: sf.Role})
		}
		return out
	}

	buildSevenTierRepo := func(t *testing.T) (repo string, planPath string) {
		t.Helper()
		repo = initTestGitRepo(t)

		// Tier 1 (FocusPaths: ["internal/web"]):
		mustWriteFile(t, filepath.Join(repo, "internal", "web", "hub.go"), "package web\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "web", "context.md"), "# web context\n") // -> Tier 3 RoleContext!
		// Segment boundary check (must NOT match "internal/web"):
		mustWriteFile(t, filepath.Join(repo, "internal", "webhooks", "other.go"), "package webhooks\n")

		// Tier 2 (target-cited file + multi-segment dir):
		mustWriteFile(t, filepath.Join(repo, "internal", "questengine", "engine.go"), "package questengine\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "questengine", "context.md"), "# questengine context\n") // -> Tier 3
		mustWriteFile(t, filepath.Join(repo, "internal", "questengine", "sibling.go"), "package questengine\n")   // -> Tier 4
		mustWriteFile(t, filepath.Join(repo, "internal", "citeddir", "code.go"), "package citeddir\n")            // -> Tier 2
		mustWriteFile(t, filepath.Join(repo, "internal", "citeddir", "notes.md"), "# citeddir notes\n")           // -> Tier 7 (cited doc)

		// Tiers 5-6 (untouched/unmatched):
		mustWriteFile(t, filepath.Join(repo, "internal", "other", "context.md"), "# other context\n") // -> Tier 5
		mustWriteFile(t, filepath.Join(repo, "internal", "other", "svc.go"), "package other\n")       // -> Tier 6
		mustWriteFile(t, filepath.Join(repo, "internal", "taskonly", "only_in_task.go"), "package taskonly\n")

		// Tier 7 (docs):
		mustWriteFile(t, filepath.Join(repo, "docs", "cited.md"), "# cited doc\n")

		// Plan target citing internal/questengine/engine.go, internal/citeddir/,
		// missing internal/other/missing.go, and doc docs/cited.md.
		planPath = filepath.Join(repo, "docs", "plans", "plan.md")
		planBody := strings.Join([]string{
			"# Plan",
			"Modify `internal/questengine/engine.go:42` and package `internal/citeddir/`.",
			"Also references nonexistent `internal/other/missing.go` and doc `docs/cited.md`.",
		}, "\n")
		mustWriteFile(t, planPath, planBody)

		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")
		return repo, planPath
	}

	t.Run("A_uncapped_full_seven_tier_exact_order", func(t *testing.T) {
		repo, planPath := buildSevenTierRepo(t)

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			Task:       "Review plan; note internal/taskonly/only_in_task.go is only mentioned in task.",
			FocusPaths: []string{"internal/web"},
		})
		if err != nil {
			t.Fatalf("Stage Plan CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPathRoles(ws.Manifest)
		want := []pathRole{
			{"meta/task.md", RoleTask},
			{"targets/01-plan.md", RoleTarget},
			// Tier 2a: citedExactFiles (from task + targets, including exact cited docs)
			{"repo/docs/cited.md", RoleRepo},
			{"repo/internal/questengine/engine.go", RoleRepo},
			{"repo/internal/taskonly/only_in_task.go", RoleRepo},
			// Tier 3: priorityContext
			{"repo/internal/questengine/context.md", RoleContext},
			{"repo/internal/web/context.md", RoleContext},
			// Tier 4a: touchedDirCodeSiblings
			{"repo/internal/questengine/sibling.go", RoleRepo},
			// Tier 4b: citedDirCodeFiles
			{"repo/internal/citeddir/code.go", RoleRepo},
			// Tier 4c: focusDirCodeFiles
			{"repo/internal/web/hub.go", RoleRepo},
			// Tier 5: otherContext
			{"repo/internal/other/context.md", RoleContext},
			// Tier 6: otherSourceFiles
			{"repo/internal/other/svc.go", RoleRepo},
			{"repo/internal/webhooks/other.go", RoleRepo},
			// Tier 7: otherDocFiles
			{"repo/internal/citeddir/notes.md", RoleRepo},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("7-tier order mismatch:\n got: %+v\nwant: %+v", got, want)
		}
		if len(ws.Manifest.Warnings) != 0 {
			t.Fatalf("expected zero warnings, got %v", ws.Manifest.Warnings)
		}
	})

	t.Run("B_tight_cap_tiers_1_to_4_survive_filler_truncated", func(t *testing.T) {
		repo, planPath := buildSevenTierRepo(t)
		for i := 0; i < 30; i++ {
			mustWriteFile(t, filepath.Join(repo, "_datafiles", "world", "default", "items", fmt.Sprintf("item_%02d.yaml", i)), "id: 1\n")
		}
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "add filler")

		caps := DefaultCaps()
		// 1 target + 1 Tier 1 + 2 Tier 2 + 2 Tier 3 + 1 Tier 4 = 7 files; filler in Tier 6 must truncate.
		caps.MaxStagedFiles = 7
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"internal/web"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage tight-cap Plan CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"targets/01-plan.md",
			"repo/docs/cited.md",
			"repo/internal/questengine/engine.go",
			"repo/internal/questengine/context.md",
			"repo/internal/web/context.md",
			"repo/internal/questengine/sibling.go",
			"repo/internal/citeddir/code.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("tight-cap order mismatch:\n got: %v\nwant: %v", got, want)
		}
		if len(ws.Manifest.Truncations) == 0 {
			t.Fatalf("expected truncation entry for filler files")
		}
	})

	t.Run("C_explicitly_focused_doc_dir_promotes_to_tier_1", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "docs", "arch", "overview.md"), "# Arch Overview\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n")
		planPath := filepath.Join(repo, "plan.md")
		mustWriteFile(t, planPath, "# Plan\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "init")

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"docs/arch"},
		})
		if err != nil {
			t.Fatalf("Stage focused doc dir failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"targets/01-plan.md",
			"repo/docs/arch/overview.md", // promoted to Tier 1 ahead of internal/svc.go
			"repo/internal/svc.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("focused doc dir order mismatch:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("D_unmatched_focus_paths_nonfatal_single_O1_warning", func(t *testing.T) {
		repo, planPath := buildSevenTierRepo(t)

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"internal/web", "internal/typo1", "internal/typo2", "internal/typo3"},
		})
		if err != nil {
			t.Fatalf("Stage with unmatched focus_paths must not fail, got: %v", err)
		}
		defer ws.Close()

		if len(ws.Manifest.Truncations) != 0 {
			t.Fatalf("unmatched focus_paths must not mark workspace truncated: %v", ws.Manifest.Truncations)
		}
		if len(ws.Manifest.Warnings) != 1 {
			t.Fatalf("expected strictly 1 O(1) warning for 3 unmatched focus keys, got %d: %v", len(ws.Manifest.Warnings), ws.Manifest.Warnings)
		}
		if !strings.Contains(ws.Manifest.Warnings[0], "3") {
			t.Fatalf("expected warning to carry exact unmatched count 3, got %q", ws.Manifest.Warnings[0])
		}
	})

	t.Run("D2_focus_path_matching_explicit_target_produces_zero_unmatched_warnings", func(t *testing.T) {
		repo := initTestGitRepo(t)
		planPath := filepath.Join(repo, "docs", "plan.md")
		mustWriteFile(t, planPath, "# Plan\n\nFocus includes the target file itself.\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "svc.go"), "package internal\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "init")

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"docs/plan.md"},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		if len(ws.Manifest.Warnings) != 0 {
			t.Fatalf("expected zero unmatched-focus warnings when focus_paths matches explicit target, got %v", ws.Manifest.Warnings)
		}
	})

	t.Run("E_diff_CAR_isolation_and_diff_CAR_focus_paths", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "internal", "diffed", "mod.go"), "package diffed\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pinned", "pin.go"), "package pinned\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "questengine", "engine.go"), "package questengine\n")
		mustWriteFile(t, filepath.Join(repo, "aaa", "other.go"), "package aaa\n")
		planPath := filepath.Join(repo, "plan.md")
		mustWriteFile(t, planPath, "Cites `internal/questengine/engine.go`.\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "init")

		mustWriteFile(t, filepath.Join(repo, "internal", "diffed", "mod.go"), "package diffed\n// v2\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			DiffSpec:   "working",
			Targets:    []string{planPath},
			FocusPaths: []string{"internal/pinned/pin.go"},
		})
		if err != nil {
			t.Fatalf("Stage diff CAR with FocusPaths failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"targets/01-plan.md",
			// Tier 1a/1b: diff-touched + explicit FocusPaths
			"repo/internal/diffed/mod.go",
			"repo/internal/pinned/pin.go",
			// Tier 2a: cited seeding is enabled in diff CAR (Spec 4.1.1), staging ahead of uncited aaa/other.go
			"repo/internal/questengine/engine.go",
			// Tier 6: uncited otherSourceFiles
			"repo/aaa/other.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("diff CAR isolation/focus order mismatch:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("F_post_walk_200_cap_antistarvation_and_single_cap_warning", func(t *testing.T) {
		t.Run("250_fake_before_real_still_seeds_real", func(t *testing.T) {
			repo := initTestGitRepo(t)
			mustWriteFile(t, filepath.Join(repo, "aaa", "filler.go"), "package aaa\n")
			mustWriteFile(t, filepath.Join(repo, "internal", "real", "a.go"), "package real\n")
			var b strings.Builder
			for i := 1; i <= 250; i++ {
				fmt.Fprintf(&b, "See fake/p%03d.go\n", i)
			}
			b.WriteString("And real internal/real/a.go\n")
			planPath := filepath.Join(repo, "plan.md")
			mustWriteFile(t, planPath, b.String())
			runGitTest(t, repo, "add", ".")
			runGitTest(t, repo, "commit", "-m", "init")

			ws, err := Stage(ctx, StageRequest{
				Mode:     ModeCAR,
				RepoRoot: repo,
				Targets:  []string{planPath},
			})
			if err != nil {
				t.Fatalf("Stage failed: %v", err)
			}
			defer ws.Close()

			got := stagedPaths(ws.Manifest)
			want := []string{
				"targets/01-plan.md",
				"repo/internal/real/a.go", // Tier 2 ahead of aaa/filler.go
				"repo/aaa/filler.go",      // Tier 6
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("anti-starvation order mismatch:\n got: %v\nwant: %v", got, want)
			}
			if len(ws.Manifest.Warnings) != 0 {
				t.Fatalf("expected 0 warnings when matched count (1) < 200 and raw count (251) < 4096, got %v", ws.Manifest.Warnings)
			}
		})

		t.Run("205_existing_cited_files_in_separate_dirs_caps_tier_2_at_200_and_drops_overflow_to_tier_6", func(t *testing.T) {
			repo := t.TempDir()
			mustWriteFile(t, filepath.Join(repo, "aaa", "uncited.go"), "package aaa\n")
			var b strings.Builder
			for i := 0; i < 205; i++ {
				dir := fmt.Sprintf("d%03d", i)
				rel := dir + "/f.go"
				mustWriteFile(t, filepath.Join(repo, dir, "f.go"), "package "+dir+"\n")
				mustWriteFile(t, filepath.Join(repo, dir, "sib.go"), "package "+dir+"\n")
				fmt.Fprintf(&b, "See %s\n", rel)
			}
			planPath := filepath.Join(t.TempDir(), "plan.md")
			mustWriteFile(t, planPath, b.String())

			caps := DefaultCaps()
			caps.MaxStagedFiles = 600
			ws, err := Stage(ctx, StageRequest{
				Mode:     ModeCAR,
				RepoRoot: repo,
				Targets:  []string{planPath},
				Caps:     caps,
			})
			if err != nil {
				t.Fatalf("Stage failed: %v", err)
			}
			defer ws.Close()

			paths := stagedPaths(ws.Manifest)
			// index 0: targets/01-plan.md
			// indices 1..200: Tier 2 (d000/f.go..d199/f.go)
			// indices 201..400: Tier 4 (d000/sib.go..d199/sib.go)
			// index 401: Tier 6 starts with aaa/uncited.go, followed by d200/f.go..d204/sib.go
			if len(paths) != 1+205*2+1 {
				t.Fatalf("expected %d staged files, got %d", 1+205*2+1, len(paths))
			}
			if paths[1] != "repo/d000/f.go" || paths[200] != "repo/d199/f.go" {
				t.Fatalf("expected Tier 2 to contain d000/f.go..d199/f.go, got [1]=%q [200]=%q", paths[1], paths[200])
			}
			if paths[201] != "repo/d000/sib.go" || paths[400] != "repo/d199/sib.go" {
				t.Fatalf("expected Tier 4 to contain d000/sib.go..d199/sib.go, got [201]=%q [400]=%q", paths[201], paths[400])
			}
			if paths[401] != "repo/aaa/uncited.go" || paths[402] != "repo/d200/f.go" {
				t.Fatalf("expected overflow files d200/f.go..d204/f.go in Tier 6 after aaa/uncited.go, got [401]=%q [402]=%q", paths[401], paths[402])
			}
			if len(ws.Manifest.Warnings) != 1 {
				t.Fatalf("expected strictly 1 O(1) warning for >200 matched cited files, got %d: %v", len(ws.Manifest.Warnings), ws.Manifest.Warnings)
			}
		})

		t.Run("exact_cited_file_not_starved_by_broad_cited_dir_expansion", func(t *testing.T) {
			repo := t.TempDir()
			for i := 0; i < 205; i++ {
				mustWriteFile(t, filepath.Join(repo, "aaa", "big", fmt.Sprintf("f%03d.go", i)), "package big\n")
			}
			mustWriteFile(t, filepath.Join(repo, "mmm", "uncited.go"), "package mmm\n")
			mustWriteFile(t, filepath.Join(repo, "zzz", "exact.go"), "package zzz\n")
			planPath := filepath.Join(t.TempDir(), "plan.md")
			mustWriteFile(t, planPath, "Cites broad dir `aaa/big/` and exact file `zzz/exact.go`.\n")

			caps := DefaultCaps()
			caps.MaxStagedFiles = 300
			ws, err := Stage(ctx, StageRequest{
				Mode:     ModeCAR,
				RepoRoot: repo,
				Targets:  []string{planPath},
				Caps:     caps,
			})
			if err != nil {
				t.Fatalf("Stage failed: %v", err)
			}
			defer ws.Close()

			paths := stagedPaths(ws.Manifest)
			// index 0: targets/01-plan.md
			// index 1: zzz/exact.go (Tier 2a: exact cited file stages ahead of broad cited dir!)
			if len(paths) < 201 {
				t.Fatalf("expected at least 201 staged files, got %d", len(paths))
			}
			if paths[1] != "repo/zzz/exact.go" {
				t.Fatalf("expected zzz/exact.go at index 1 (Tier 2a), got [1]=%q", paths[1])
			}
			if len(ws.Manifest.Warnings) != 1 {
				t.Fatalf("expected 1 cap warning, got %v", ws.Manifest.Warnings)
			}
		})

		t.Run("raw_token_cap_alone_with_under_200_matched_emits_single_warning_with_raw_limit", func(t *testing.T) {
			repo := t.TempDir()
			mustWriteFile(t, filepath.Join(repo, "internal", "real.go"), "package internal\n")
			var b strings.Builder
			b.WriteString("See internal/real.go\n")
			for i := 0; i < 4200; i++ {
				fmt.Fprintf(&b, "fake/tok%04d.go\n", i)
			}
			planPath := filepath.Join(t.TempDir(), "plan.md")
			mustWriteFile(t, planPath, b.String())

			ws, err := Stage(ctx, StageRequest{
				Mode:     ModeCAR,
				RepoRoot: repo,
				Targets:  []string{planPath},
			})
			if err != nil {
				t.Fatalf("Stage failed: %v", err)
			}
			defer ws.Close()

			if len(ws.Manifest.Warnings) != 1 {
				t.Fatalf("expected strictly 1 warning for raw token cap, got %d: %v", len(ws.Manifest.Warnings), ws.Manifest.Warnings)
			}
			if !strings.Contains(ws.Manifest.Warnings[0], "raw_limit=4096") {
				t.Fatalf("expected warning to mention raw_limit=4096, got %q", ws.Manifest.Warnings[0])
			}
		})

		t.Run("two_target_citation_accumulation_seeds_both_in_tier_2", func(t *testing.T) {
			repo := t.TempDir()
			mustWriteFile(t, filepath.Join(repo, "aaa", "filler.go"), "package aaa\n")
			mustWriteFile(t, filepath.Join(repo, "internal", "alpha", "a.go"), "package alpha\n")
			mustWriteFile(t, filepath.Join(repo, "internal", "beta", "b.go"), "package beta\n")

			targetDir := t.TempDir()
			t1 := filepath.Join(targetDir, "part1.md")
			t2 := filepath.Join(targetDir, "part2.md")
			mustWriteFile(t, t1, "Part 1 references `internal/alpha/a.go`.\n")
			mustWriteFile(t, t2, "Part 2 references `internal/beta/b.go`.\n")

			ws, err := Stage(ctx, StageRequest{
				Mode:     ModeCAR,
				RepoRoot: repo,
				Targets:  []string{t1, t2},
			})
			if err != nil {
				t.Fatalf("Stage failed: %v", err)
			}
			defer ws.Close()

			got := stagedPaths(ws.Manifest)
			want := []string{
				"targets/01-part1.md",
				"targets/02-part2.md",
				"repo/internal/alpha/a.go",
				"repo/internal/beta/b.go",
				"repo/aaa/filler.go",
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("two-target accumulation order mismatch:\n got: %v\nwant: %v", got, want)
			}
		})
	})
}

func TestStageCAR_FocusAndCitedTrustBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("request_1_lexically_valid_hostile_sentinels_never_staged", func(t *testing.T) {
		parent := t.TempDir()
		repo := filepath.Join(parent, "repo")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}

		const (
			sentinelDotEnv   = "SENTINEL_FOCUS_DOTENV_8812"
			sentinelExcluded = "SENTINEL_FOCUS_EXCLUDED_9923"
			sentinelSymlink  = "SENTINEL_FOCUS_SYMLINK_7734"
			sentinelOutside  = "SENTINEL_CITED_OUTSIDE_6645"
		)

		mustWriteFile(t, filepath.Join(repo, "config", ".env"), "SECRET="+sentinelDotEnv+"\n")
		mustWriteFile(t, filepath.Join(repo, "excluded", "gen.go"), "package excluded\n// "+sentinelExcluded+"\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "ok.go"), "package internal\n")
		mustWriteFile(t, filepath.Join(parent, "outside.txt"), sentinelOutside+"\n")

		// Create escaping symlink or Windows NTFS junction at repo/link/escape.go.
		outsideFile := filepath.Join(parent, "outside_secret.go")
		mustWriteFile(t, outsideFile, "package secret\n// "+sentinelSymlink+"\n")
		if err := os.MkdirAll(filepath.Join(repo, "link"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, filepath.Join(repo, "link", "escape.go")); err != nil {
			if runtime.GOOS != "windows" {
				t.Fatalf("os.Symlink failed: %v", err)
			}
			// Fall back to Windows NTFS junction at repo/link -> juncTarget containing escape.go.
			_ = os.RemoveAll(filepath.Join(repo, "link"))
			juncTarget := filepath.Join(parent, "junc_target")
			mustWriteFile(t, filepath.Join(juncTarget, "escape.go"), "package secret\n// "+sentinelSymlink+"\n")
			juncPath := filepath.Join(repo, "link")
			cmd := exec.Command("cmd", "/c", "mklink", "/J", juncPath, juncTarget)
			if out, jErr := cmd.CombinedOutput(); jErr != nil {
				t.Fatalf("mklink /J failed: %v\n%s", jErr, string(out))
			}
			defer os.Remove(juncPath)
		}

		planPath := filepath.Join(parent, "plan.md")
		mustWriteFile(t, planPath, "Target cites config/.env, excluded/gen.go, link/escape.go, ../outside.txt, and internal/ok.go.\n")

		assertNoHostileLeaks := func(t *testing.T, label string, ws *StagedWorkspace) {
			t.Helper()
			for _, sf := range ws.Manifest.StagedFiles {
				for _, forbidden := range []string{".env", "gen.go", "escape.go", "outside.txt"} {
					if strings.Contains(sf.RelPath, forbidden) {
						t.Errorf("%s: forbidden path %q was staged as %q (role=%s)", label, forbidden, sf.RelPath, sf.Role)
					}
				}
			}
			if !containsString(stagedPaths(ws.Manifest), "repo/internal/ok.go") {
				t.Fatalf("%s: expected repo/internal/ok.go to be staged, got %v", label, stagedPaths(ws.Manifest))
			}

			pack, err := ws.InlinePack(64 << 10)
			if err != nil {
				t.Fatalf("%s: InlinePack failed: %v", label, err)
			}
			for _, sentinel := range []string{sentinelDotEnv, sentinelExcluded, sentinelSymlink, sentinelOutside} {
				if strings.Contains(pack.Text, sentinel) {
					t.Errorf("%s: sentinel %q leaked into InlinePack output", label, sentinel)
				}
			}
		}

		ws, err := Stage(ctx, StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			Targets:           []string{planPath},
			FocusPaths:        []string{"config/.env", "excluded/gen.go", "link/escape.go", "internal/ok.go"},
			ExtraExcludeGlobs: []string{"excluded/*.go"},
		})
		if err != nil {
			t.Fatalf("Stage (focus + cited) failed: %v", err)
		}
		defer ws.Close()
		assertNoHostileLeaks(t, "focus_and_cited", ws)

		// Dedicated cited-only request (FocusPaths: nil) verifies the isCited branch independently.
		wsCitedOnly, err := Stage(ctx, StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			Targets:           []string{planPath},
			FocusPaths:        nil,
			ExtraExcludeGlobs: []string{"excluded/*.go"},
		})
		if err != nil {
			t.Fatalf("Stage (cited-only) failed: %v", err)
		}
		defer wsCitedOnly.Close()
		assertNoHostileLeaks(t, "cited_only", wsCitedOnly)
	})

	t.Run("request_2_rejected_and_exact_limit_focus_paths", func(t *testing.T) {
		repo := t.TempDir()
		targetFile := filepath.Join(repo, "app.go")
		mustWriteFile(t, targetFile, "package app\n")

		// BAR rejects non-empty FocusPaths with ErrValidation.
		if ws, err := Stage(ctx, StageRequest{
			Mode:       ModeBAR,
			Targets:    []string{targetFile},
			FocusPaths: []string{"app.go"},
		}); !errors.Is(err, secerr.ErrValidation) {
			if ws != nil {
				_ = ws.Close()
			}
			t.Fatalf("BAR with FocusPaths: got %v, want ErrValidation", err)
		}

		// Validation rejections: ".", blank, 201 entries, 1025-byte entry.
		tooMany := make([]string, 201)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("pkg/f%03d.go", i)
		}
		tooLong := strings.Repeat("a", 1025)
		for _, tc := range []struct {
			name  string
			paths []string
		}{
			{"dot", []string{"."}},
			{"blank", []string{"   "}},
			{"201_entries", tooMany},
			{"1025_bytes", []string{tooLong}},
		} {
			t.Run("validation_"+tc.name, func(t *testing.T) {
				if ws, err := Stage(ctx, StageRequest{
					Mode:       ModeCAR,
					RepoRoot:   repo,
					Targets:    []string{targetFile},
					FocusPaths: tc.paths,
				}); !errors.Is(err, secerr.ErrValidation) {
					if ws != nil {
						_ = ws.Close()
					}
					t.Fatalf("FocusPaths %s: got %v, want ErrValidation", tc.name, err)
				}
			})
		}

		// Exact limits: 200 entries and 1024-byte entry must be accepted.
		exact200 := make([]string, 200)
		for i := range exact200 {
			exact200[i] = fmt.Sprintf("pkg/f%03d.go", i)
		}
		if ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{targetFile},
			FocusPaths: exact200,
		}); err != nil {
			t.Fatalf("exact 200 FocusPaths should be accepted, got: %v", err)
		} else {
			_ = ws.Close()
		}

		exact1024 := strings.Repeat("a", 1024)
		if ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{targetFile},
			FocusPaths: []string{exact1024},
		}); err != nil {
			t.Fatalf("exact 1024-byte FocusPath should be accepted, got: %v", err)
		} else {
			_ = ws.Close()
		}

		// Trust-boundary rejections.
		for _, bad := range []string{
			"../outside.go",
			`..\outside.go`,
			"/abs/path.go",
			`C:\abs\path.go`,
			`\\server\share\a.go`,
			`\\.\C:\a.go`,
		} {
			t.Run("trust_"+bad, func(t *testing.T) {
				if ws, err := Stage(ctx, StageRequest{
					Mode:       ModeCAR,
					RepoRoot:   repo,
					Targets:    []string{targetFile},
					FocusPaths: []string{bad},
				}); !errors.Is(err, secerr.ErrTrustBoundary) {
					if ws != nil {
						_ = ws.Close()
					}
					t.Fatalf("FocusPaths %q: got %v, want ErrTrustBoundary", bad, err)
				}
			})
		}
	})
}

func TestCARStagingPriority_FullTierCapSweepAndDedup(t *testing.T) {
	ctx := context.Background()

	t.Run("diff_car_tier_sweep_and_dedup", func(t *testing.T) {
		repo := initTestGitRepo(t)

		// Reverse-alphabetical fixture naming at every boundary so merging tiers fails:
		// Tier 1a (diffFiles): pkg/z_diff_1.go (also in focus_paths -> dedup!), pkg/z_diff_2.go
		// Tier 1b (focusExactFiles): m_exact_1.go, m_exact_2.go
		// Tier 1c (focusDirFiles): a_focus/f1.go, a_focus/f2.go
		// Tier 3  (priorityContext): pkg/context.md
		// Tier 4a (touchedDirCodeSiblings): pkg/testdata/sub/case.json, pkg/z_diff_test.go
		// Tier 4b (touchedDirAssetSiblings): pkg/a_asset.txt, pkg/a_view.template, pkg/b_data.yaml
		// Tier 5  (otherContext): other/context.md
		// Tier 6  (otherSourceFiles): b_other/svc.go
		// Tier 7  (otherDocFiles): docs/a_doc.md
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_1.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_2.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "m_exact_1.go"), "package main\n")
		mustWriteFile(t, filepath.Join(repo, "m_exact_2.go"), "package main\n")
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f1.go"), "package afocus\n")
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f2.go"), "package afocus\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "context.md"), "# pkg context\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_test.go"), "package pkg\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "testdata", "sub", "case.json"), `{"ok":true}`+"\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "a_asset.txt"), "asset text\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "a_view.template"), "<div>{{.}}</div>\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "b_data.yaml"), "key: val\n")
		mustWriteFile(t, filepath.Join(repo, "other", "context.md"), "# other context\n")
		mustWriteFile(t, filepath.Join(repo, "b_other", "svc.go"), "package bother\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "a_doc.md"), "# doc\n")

		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_1.go"), "package pkg\n// v2\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_2.go"), "package pkg\n// v2\n")

		fullOrder := []string{
			"diff/changes.patch",
			// Tier 1a: diffFiles (never starved by a_focus!)
			"repo/pkg/z_diff_1.go",
			"repo/pkg/z_diff_2.go",
			// Tier 1b: focusExactFiles
			"repo/m_exact_1.go",
			"repo/m_exact_2.go",
			// Tier 3: priorityContext
			"repo/pkg/context.md",
			// Tier 4a: touchedDirCodeSiblings (nested testdata + *_test.go)
			"repo/pkg/testdata/sub/case.json",
			"repo/pkg/z_diff_test.go",
			// Tier 4c: focusDirCodeFiles
			"repo/a_focus/f1.go",
			"repo/a_focus/f2.go",
			// Assets: touchedDirAssetSiblings (after code siblings! includes unlisted .template)
			"repo/pkg/a_asset.txt",
			"repo/pkg/a_view.template",
			"repo/pkg/b_data.yaml",
			// Tier 5: otherContext
			"repo/other/context.md",
			// Tier 6: otherSourceFiles
			"repo/b_other/svc.go",
			// Tier 7: otherDocFiles
			"repo/docs/a_doc.md",
		}

		// Sweep MaxStagedFiles across every tier boundary:
		sweepCases := []struct {
			maxFiles int
			want     []string
		}{
			{3, fullOrder[:3]},   // diff/changes.patch + Tier 1a (2)
			{5, fullOrder[:5]},   // + Tier 1b (2)
			{6, fullOrder[:6]},   // + Tier 3 (1)
			{7, fullOrder[:7]},   // + Tier 4a (1)
			{8, fullOrder[:8]},   // + Tier 4a (2)
			{10, fullOrder[:10]}, // + Tier 4c (2)
			{13, fullOrder[:13]}, // + touchedDirAssetSiblings (3, including .template)
			{14, fullOrder[:14]}, // + otherContext (1)
			{15, fullOrder[:15]}, // + otherSourceFiles (1)
			{16, fullOrder[:16]}, // + otherDocFiles (1) — full dedup check
		}

		for _, tc := range sweepCases {
			t.Run(fmt.Sprintf("cap_%02d", tc.maxFiles), func(t *testing.T) {
				caps := DefaultCaps()
				caps.MaxStagedFiles = tc.maxFiles
				ws, err := Stage(ctx, StageRequest{
					Mode:       ModeCAR,
					RepoRoot:   repo,
					DiffSpec:   "working",
					FocusPaths: []string{"pkg/z_diff_1.go", "m_exact_1.go", "m_exact_2.go", "a_focus"},
					Caps:       caps,
				})
				if err != nil {
					t.Fatalf("Stage failed: %v", err)
				}
				defer ws.Close()

				got := stagedPaths(ws.Manifest)
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("cap=%d staged order mismatch:\n got: %v\nwant: %v", tc.maxFiles, got, tc.want)
				}
				// Verify zero duplicate paths.
				seen := make(map[string]struct{}, len(got))
				for _, p := range got {
					if _, dup := seen[p]; dup {
						t.Fatalf("duplicate staged path %q in %v", p, got)
					}
					seen[p] = struct{}{}
				}
			})
		}
	})

	t.Run("plan_car_cited_and_nested_testdata_tier_order", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "m_exact.go"), "package main\n")
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f1.go"), "package afocus\n")
		mustWriteFile(t, filepath.Join(repo, "k_cited", "cited.go"), "package kcited\n")
		mustWriteFile(t, filepath.Join(repo, "k_cited", "context.md"), "# cited context\n")
		mustWriteFile(t, filepath.Join(repo, "k_cited", "z_cited_test.go"), "package kcited\n")
		mustWriteFile(t, filepath.Join(repo, "k_cited", "testdata", "sub", "case.json"), `{}`+"\n")
		mustWriteFile(t, filepath.Join(repo, "k_cited", "a_asset.yaml"), "a: 1\n")
		mustWriteFile(t, filepath.Join(repo, "b_other", "svc.go"), "package bother\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "a_doc.md"), "# doc\n")

		planPath := filepath.Join(repo, "docs", "plans", "p.md")
		mustWriteFile(t, planPath, "Cites `k_cited/cited.go`.\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"m_exact.go", "a_focus"},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"targets/01-p.md",
			"repo/m_exact.go",                     // Tier 1b: focusExact
			"repo/k_cited/cited.go",               // Tier 2a: citedExact
			"repo/k_cited/context.md",             // Tier 3: priorityContext
			"repo/k_cited/testdata/sub/case.json", // Tier 4a: nested testdata
			"repo/k_cited/z_cited_test.go",        // Tier 4a: same-pkg test
			"repo/a_focus/f1.go",                  // Tier 4c: focusDirCode
			"repo/k_cited/a_asset.yaml",           // touchedDirAssetSiblings
			"repo/b_other/svc.go",                 // otherSourceFiles
			"repo/docs/a_doc.md",                  // otherDocFiles
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("plan CAR tier order mismatch:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("diff_touched_context_md_tier1a_role_and_dropped_warning", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "context.md"), "# root context\n")
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f1.go"), "package afocus\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "context.md"), "# pkg context v1\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff.go"), "package pkg\n// v1\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Modify both pkg/context.md and pkg/z_diff.go so pkg/context.md is diff-touched.
		mustWriteFile(t, filepath.Join(repo, "pkg", "context.md"), "# pkg context v2\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff.go"), "package pkg\n// v2\n")

		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			DiffSpec:   "working",
			FocusPaths: []string{"a_focus"},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"repo/pkg/context.md", // Tier 1a: diff-touched context.md ahead of focus_paths & untouched context.md
			"repo/pkg/z_diff.go",  // Tier 1a
			"repo/context.md",     // Tier 3: untouched root priorityContext
			"repo/a_focus/f1.go",  // Tier 4c: focusDirCode
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("diff-touched context.md order mismatch:\n got: %v\nwant: %v", got, want)
		}
		var ctxRole string
		for _, sf := range ws.Manifest.StagedFiles {
			if sf.RelPath == "repo/pkg/context.md" {
				ctxRole = sf.Role
				break
			}
		}
		if ctxRole != RoleContext {
			t.Fatalf("diff-touched context.md Role = %q, want %q", ctxRole, RoleContext)
		}

		// When capped at 1 (only diff/changes.patch fits), diff-touched pkg/context.md
		// must be covered by the dropped-priority warning as part of diff=2.
		caps := DefaultCaps()
		caps.MaxStagedFiles = 1
		wsCapped, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			DiffSpec:   "working",
			FocusPaths: []string{"a_focus"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage(capped) failed: %v", err)
		}
		defer wsCapped.Close()

		if len(wsCapped.Manifest.Warnings) != 1 {
			t.Fatalf("expected 1 dropped-priority warning, got %v", wsCapped.Manifest.Warnings)
		}
		w := wsCapped.Manifest.Warnings[0]
		if !strings.Contains(w, "diff=2") || !strings.Contains(w, `"pkg/context.md"`) {
			t.Fatalf("dropped-priority warning should include diff-touched pkg/context.md (diff=2), got %q", w)
		}
	})
}

func TestCARStagingPriority_BroadFocusDirReserveAndBackfill(t *testing.T) {
	ctx := context.Background()

	t.Run("SubtestA_broad_focus_dir_reserves_for_inside_tests_and_backfills_before_assets", func(t *testing.T) {
		repo := initTestGitRepo(t)

		// 30 focus files inside internal/a_mod/ (sorting BEFORE internal/pkg/z_*).
		for i := 0; i < 30; i++ {
			mustWriteFile(t, filepath.Join(repo, "internal", "a_mod", fmt.Sprintf("f%02d.go", i)), fmt.Sprintf("package amod\n// %02d\n", i))
		}
		// 2 priorityContext files inside focus/touched dirs: reserveCandidates must include
		// len(priorityContext) so Tier 3 context.md never steals slots reserved for Tier 4a!
		mustWriteFile(t, filepath.Join(repo, "internal", "context.md"), "# internal context\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "context.md"), "# internal/pkg context\n")
		// 2 diff files: one inside internal/pkg/ and one in pkg/ (outside internal/ so pkg/a_template.tmpl is strictly Tier 4b).
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "z_diff_1.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_2.go"), "package pkg\n// v1\n")
		// 4 stageable same-package test / nested testdata files INSIDE internal/pkg/ (inside focus_paths: ["internal/"]!),
		// plus 1 binary file in testdata/ so reserveCandidates = 2 (priorityContext) + 5 (Tier 4a) = 7:
		// with remainingSlots=17 -> reserve=7, initialLimit=10, 2 context + 4 tests stage, and 1 focus file backfills!
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "z_helper_test.go"), "package pkg\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "z_main_test.go"), "package pkg\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "testdata", "case1.json"), `{"id":1}`+"\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "testdata", "sub", "case2.yaml"), "id: 2\n")
		if err := os.WriteFile(filepath.Join(repo, "internal", "pkg", "testdata", "blob.bin"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
			t.Fatal(err)
		}
		// Tier 4b asset in touched dir pkg/ (outside internal/) + Tier 6/7 files: none must stage!
		mustWriteFile(t, filepath.Join(repo, "pkg", "a_template.tmpl"), "template\n")
		mustWriteFile(t, filepath.Join(repo, "_datafiles", "item.yaml"), "item: 1\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "guide.md"), "# guide\n")

		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "z_diff_1.go"), "package pkg\n// v2\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_2.go"), "package pkg\n// v2\n")

		// MaxStagedFiles = 20: 1 diff/changes.patch + 19 repo slots (2 diff + 17 remaining ->
		// floor(0.6*17)=10 focus + 2 priorityContext + 4 tests + 1 backfilled focus).
		caps := DefaultCaps()
		caps.MaxStagedFiles = 20
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			DiffSpec:   "working",
			FocusPaths: []string{"internal/"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			// 2 diff files (Tier 1a)
			"repo/internal/pkg/z_diff_1.go",
			"repo/pkg/z_diff_2.go",
			// 2 priorityContext files (Tier 3) — always ahead of focusDir!
			"repo/internal/context.md",
			"repo/internal/pkg/context.md",
			// All 4 same-package tests & nested testdata (Tier 4a) — always ahead of focusDir!
			"repo/internal/pkg/testdata/case1.json",
			"repo/internal/pkg/testdata/sub/case2.yaml",
			"repo/internal/pkg/z_helper_test.go",
			"repo/internal/pkg/z_main_test.go",
			// Remaining 11 slots go to focusDirCodeFiles (Tier 4c, before assets!)
			"repo/internal/a_mod/f00.go",
			"repo/internal/a_mod/f01.go",
			"repo/internal/a_mod/f02.go",
			"repo/internal/a_mod/f03.go",
			"repo/internal/a_mod/f04.go",
			"repo/internal/a_mod/f05.go",
			"repo/internal/a_mod/f06.go",
			"repo/internal/a_mod/f07.go",
			"repo/internal/a_mod/f08.go",
			"repo/internal/a_mod/f09.go",
			"repo/internal/a_mod/f10.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("broad focus reserve/backfill mismatch:\n got: %v\nwant: %v", got, want)
		}
		for _, forbidden := range []string{"repo/pkg/a_template.tmpl", "repo/_datafiles/item.yaml", "repo/docs/guide.md"} {
			if containsString(got, forbidden) {
				t.Errorf("tier 4b-7 file %q must not stage ahead of backfilled focus files", forbidden)
			}
		}
		if len(ws.Manifest.Warnings) != 1 {
			t.Fatalf("expected exactly 1 dropped-priority warning, got %d: %v", len(ws.Manifest.Warnings), ws.Manifest.Warnings)
		}
		if !strings.Contains(ws.Manifest.Warnings[0], "focus_dir=19") {
			t.Errorf("expected warning to contain focus_dir=19, got %q", ws.Manifest.Warnings[0])
		}
		if strings.Contains(ws.Manifest.Warnings[0], "touched_tests=") {
			t.Errorf("binary testdata file must not be counted as dropped touched_tests, got %q", ws.Manifest.Warnings[0])
		}
	})

	t.Run("SubtestB_priority_context_only_does_not_trigger_reserve", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "context.md"), "# root context\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "context.md"), "# internal context\n")
		for i := 0; i < 6; i++ {
			mustWriteFile(t, filepath.Join(repo, "internal", fmt.Sprintf("f%02d.go", i)), "package internal\n")
		}
		planPath := filepath.Join(t.TempDir(), "plan.md")
		mustWriteFile(t, planPath, "# Plan with no repo citations\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// 1 target + 6 focus files = 7; 0 Tier 2/4a candidates -> reserve must NOT trigger for priorityContext!
		caps := DefaultCaps()
		caps.MaxStagedFiles = 7
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{planPath},
			FocusPaths: []string{"internal/"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"targets/01-plan.md",
			"repo/context.md",
			"repo/internal/context.md",
			"repo/internal/f00.go",
			"repo/internal/f01.go",
			"repo/internal/f02.go",
			"repo/internal/f03.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("priorityContext-before-focusDir mismatch:\n got: %v\nwant: %v", got, want)
		}
		if len(ws.Manifest.Warnings) != 1 || !strings.Contains(ws.Manifest.Warnings[0], "focus_dir=2") {
			t.Fatalf("expected 1 dropped-priority warning for focus_dir=2, got %v", ws.Manifest.Warnings)
		}
	})
}

func TestCARStagingPriority_DroppedPriorityWarning_Matrix(t *testing.T) {
	ctx := context.Background()

	buildFiveTierPriorityRepo := func(t *testing.T) (string, string) {
		t.Helper()
		repo := t.TempDir()
		body := strings.Repeat("x", 90) + "\n"
		// 3 diff files (pkg/z_diff_1..3.go)
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_1.go"), "package pkg\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_2.go"), "package pkg\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_diff_3.go"), "package pkg\n// "+body)
		// 2 focus_exact files
		mustWriteFile(t, filepath.Join(repo, "m_exact_1.go"), "package m\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "m_exact_2.go"), "package m\n// "+body)
		// 2 focus_dir files
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f1.go"), "package a\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "a_focus", "f2.go"), "package a\n// "+body)
		// 2 cited files
		mustWriteFile(t, filepath.Join(repo, "c_cited", "c1.go"), "package c\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "c_cited", "c2.go"), "package c\n// "+body)
		// 2 touched_tests files
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_t1_test.go"), "package pkg\n// "+body)
		mustWriteFile(t, filepath.Join(repo, "pkg", "z_t2_test.go"), "package pkg\n// "+body)

		canonRepo, err := CanonicalizePath(repo)
		if err != nil {
			t.Fatal(err)
		}
		return repo, canonRepo
	}

	runFiveTierStager := func(t *testing.T, canonRepo string, caps Caps) Manifest {
		t.Helper()
		s := &stager{
			wsDir:         t.TempDir(),
			caps:          caps,
			manifest:      Manifest{Mode: ModeCAR},
			canonRepoRoot: canonRepo,
			touchedDirs:   map[string]struct{}{"pkg": {}},
			touchedFiles: map[string]struct{}{
				"pkg/z_diff_1.go": {},
				"pkg/z_diff_2.go": {},
				"pkg/z_diff_3.go": {},
			},
			focusKeys: map[string]struct{}{
				"m_exact_1.go": {},
				"m_exact_2.go": {},
				"a_focus":      {},
			},
			citedFileKeys: map[string]struct{}{
				"c_cited/c1.go": {},
				"c_cited/c2.go": {},
			},
			citedDirKeys:           make(map[string]struct{}),
			explicitTargetRelPaths: make(map[string]struct{}),
			git:                    newSafeGitRunner(RootPolicy{}),
		}
		if err := s.stageCARRepoContext(ctx, canonRepo, nil); err != nil {
			t.Fatalf("stageCARRepoContext failed: %v", err)
		}
		return s.manifest
	}

	assertDroppedWarningAllFiveTiers := func(t *testing.T, m Manifest) {
		t.Helper()
		if len(m.Warnings) != 1 {
			t.Fatalf("expected strictly 1 dropped-priority warning, got %d: %v", len(m.Warnings), m.Warnings)
		}
		w := m.Warnings[0]
		if strings.ContainsAny(w, "\r\n") {
			t.Errorf("warning must be single-line, got %q", w)
		}
		for _, wantSub := range []string{
			"diff=1",
			"focus_exact=2",
			"focus_dir=2",
			"cited=2",
			"touched_tests=2",
			"(+4 more)",
			"narrow focus_paths or split the diff",
		} {
			if !strings.Contains(w, wantSub) {
				t.Errorf("warning missing %q: %q", wantSub, w)
			}
		}
		// Exact diff-first listing order for the 5 sampled quoted paths:
		// 1 diff + 2 focus_exact + 2 focus_dir = 5 paths.
		wantOrdered := []string{
			strconv.Quote("pkg/z_diff_3.go"),
			strconv.Quote("m_exact_1.go"),
			strconv.Quote("m_exact_2.go"),
			strconv.Quote("a_focus/f1.go"),
			strconv.Quote("a_focus/f2.go"),
		}
		lastIdx := -1
		for _, q := range wantOrdered {
			idx := strings.Index(w, q)
			if idx < 0 {
				t.Fatalf("warning missing quoted path %s: %q", q, w)
			}
			if idx <= lastIdx {
				t.Errorf("warning path %s out of priority order in %q", q, w)
			}
			lastIdx = idx
		}
		// 6th dropped path must NOT appear (capped at 5 + (+4 more)).
		if strings.Contains(w, "c_cited/c1.go") {
			t.Errorf("warning exceeded 5-path cap by including 6th path: %q", w)
		}
	}

	t.Run("SubtestA_file_count_cap", func(t *testing.T) {
		_, canonRepo := buildFiveTierPriorityRepo(t)
		caps := DefaultCaps()
		caps.MaxStagedFiles = 2 // Only 2 of 3 diff files fit -> 9 prioritized files dropped across all 5 tiers.
		m := runFiveTierStager(t, canonRepo, caps)
		if len(m.StagedFiles) != 2 {
			t.Fatalf("expected 2 staged files, got %d", len(m.StagedFiles))
		}
		assertDroppedWarningAllFiveTiers(t, m)
	})

	t.Run("SubtestB_byte_cap_only", func(t *testing.T) {
		_, canonRepo := buildFiveTierPriorityRepo(t)
		caps := DefaultCaps()
		caps.MaxStagedFiles = 500
		// Each diff file is ~106 bytes; 2 fit (~212 bytes), 3rd exceeds 250-byte cap.
		caps.MaxTotalStagedBytes = 250
		m := runFiveTierStager(t, canonRepo, caps)
		if len(m.StagedFiles) != 2 {
			t.Fatalf("expected 2 staged files under byte cap, got %d", len(m.StagedFiles))
		}
		if len(m.StagedFiles) >= caps.MaxStagedFiles {
			t.Fatalf("expected byte-cap-only stop, not file-count cap")
		}
		assertDroppedWarningAllFiveTiers(t, m)
	})

	t.Run("SubtestC_unstageable_exclusions_zero_warning", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "ok.go"), "package main\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "deleted.go"), "package main\n// gone\n")
		if err := os.WriteFile(filepath.Join(repo, "blob.bin"), []byte{0x00, 0x01}, 0o644); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(repo, "huge.go"), "package main\n// v1\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Modify ok.go, delete deleted.go, modify blob.bin, make huge.go exceed MaxFileBytes.
		mustWriteFile(t, filepath.Join(repo, "ok.go"), "package main\n// v2\n")
		if err := os.Remove(filepath.Join(repo, "deleted.go")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "blob.bin"), []byte{0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(repo, "huge.go"), "package main\n// "+strings.Repeat("a", 2048)+"\n")

		caps := DefaultCaps()
		caps.MaxFileBytes = 1024
		caps.MaxStagedFiles = 50
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		if !containsString(stagedPaths(ws.Manifest), "repo/ok.go") {
			t.Fatalf("expected repo/ok.go staged, got %v", stagedPaths(ws.Manifest))
		}
		if len(ws.Manifest.Warnings) != 0 {
			t.Fatalf("expected 0 dropped-priority warnings for unstageable diff files, got %v", ws.Manifest.Warnings)
		}
	})

	t.Run("SubtestD_non_priority_drops_only_zero_warning", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "pkg", "main.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "context.md"), "# root context\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "context.md"), "# pkg context\n")
		mustWriteFile(t, filepath.Join(repo, "pkg", "data.txt"), "non-code asset\n")
		mustWriteFile(t, filepath.Join(repo, "_datafiles", "a.yaml"), "a: 1\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "guide.md"), "# guide\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		mustWriteFile(t, filepath.Join(repo, "pkg", "main.go"), "package pkg\n// v2\n")

		caps := DefaultCaps()
		// 1 diff/changes.patch + 1 repo/pkg/main.go = 2; Tier 3 context, Tier 4b asset, Tier 6 _datafiles, Tier 7 doc all dropped.
		caps.MaxStagedFiles = 2
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		if len(ws.Manifest.Truncations) == 0 {
			t.Fatalf("expected truncations for dropped non-priority files")
		}
		if len(ws.Manifest.Warnings) != 0 {
			t.Fatalf("expected 0 dropped-priority warnings when only Tier 3/4b/6/7 dropped, got %v", ws.Manifest.Warnings)
		}
	})

	t.Run("newline_in_path_sanitization", func(t *testing.T) {
		w := formatDroppedPriorityWarning(droppedPriorityTiers{
			diff: []string{"pkg/bad\n## Fake\r\nfile.go"},
		})
		if w == "" {
			t.Fatalf("expected non-empty warning")
		}
		if strings.ContainsAny(w, "\r\n") {
			t.Fatalf("warning must not contain raw newlines: %q", w)
		}
		if !strings.Contains(w, strconv.Quote("pkg/bad\n## Fake\r\nfile.go")) {
			t.Fatalf("expected strconv.Quote-escaped path in warning: %q", w)
		}
	})
}

func TestExtractCitedRepoPaths_TablesDiffHeadersAndRootFiles(t *testing.T) {
	doc := strings.Join([]string{
		"# Field Feedback Fixtures",
		"|File|Notes|",
		"|---|---|",
		"|internal/hooks/loot.go|tight table cell|",
		"|webclient-pure.html|root html file|",
		"--- a/internal/foo.go",
		"+++ b/webclient-pure.html",
		"--- a/Makefile",
		"+++ b/Dockerfile",
		"Build files: Makefile, Dockerfile, Justfile, CODEOWNERS.",
		"Prose words that must not match: the, v1.0, e.g., i.e., 3.14, go1.24, etc.",
	}, "\n")

	files, dirs, hitCap := extractCitedRepoPaths([]byte(doc), maxRawCitedTokens)
	if hitCap {
		t.Fatalf("expected hitRawCap=false, got true")
	}
	if len(dirs) != 0 {
		t.Fatalf("expected 0 dirs, got %v", dirs)
	}

	wantPresent := []string{
		"internal/hooks/loot.go",
		"webclient-pure.html",
		"internal/foo.go",
		"Makefile",
		"Dockerfile",
		"Justfile",
		"CODEOWNERS",
	}
	for _, want := range wantPresent {
		if !containsString(files, want) {
			t.Errorf("expected extracted file %q, got %v", want, files)
		}
	}

	wantAbsent := []string{
		"the",
		"v1.0",
		"e.g",
		"e.g.",
		"i.e",
		"i.e.",
		"3.14",
		"go1.24",
		"etc",
	}
	for _, bad := range wantAbsent {
		if containsString(files, bad) {
			t.Errorf("prose token %q must NOT be extracted, got %v", bad, files)
		}
	}
}

func TestStageCAR_TaskTargetsRulesCitationOrderAndDocFiles(t *testing.T) {
	ctx := context.Background()

	t.Run("diff_car_scans_task_targets_rules_and_stages_exact_cited_doc", func(t *testing.T) {
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "pkg", "diffed.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "auth", "session.go"), "package auth\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "billing", "invoice.go"), "package billing\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "cache", "store.go"), "package cache\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "rulings.md"), "# Owner Rulings\n")
		mustWriteFile(t, filepath.Join(repo, "docs", "other.md"), "# Uncited Doc\n")
		mustWriteFile(t, filepath.Join(repo, "aaa", "filler.go"), "package aaa\n")

		targetPath := filepath.Join(repo, "docs", "target_notes.md")
		mustWriteFile(t, targetPath, "Target references `internal/billing/invoice.go`.\n")
		rulePath := filepath.Join(repo, "docs", "plan.md")
		mustWriteFile(t, rulePath, "Rule plan references `internal/cache/store.go`.\n")

		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "initial")

		// Modify pkg/diffed.go so diffSpec != "".
		mustWriteFile(t, filepath.Join(repo, "pkg", "diffed.go"), "package pkg\n// v2\n")

		caps := DefaultCaps()
		// 1 task + 1 rule + 1 diff + 1 target + 1 diffed.go + 4 citedExact (docs/rulings.md,
		// internal/auth/session.go, internal/billing/invoice.go, internal/cache/store.go) = 9.
		// aaa/filler.go and docs/other.md must truncate behind Tier 2a!
		caps.MaxStagedFiles = 9
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
			Targets:  []string{targetPath},
			Rules:    []string{rulePath},
			Task:     "Verify internal/auth/session.go and docs/rulings.md.",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		for _, want := range []string{
			"repo/pkg/diffed.go",
			"repo/docs/rulings.md",
			"repo/internal/auth/session.go",
			"repo/internal/billing/invoice.go",
			"repo/internal/cache/store.go",
		} {
			if !containsString(got, want) {
				t.Errorf("expected %q staged in Tier 1a/2a, got %v", want, got)
			}
		}
		for _, unwanted := range []string{"repo/aaa/filler.go", "repo/docs/other.md"} {
			if containsString(got, unwanted) {
				t.Errorf("uncited %q must not displace Tier 2a exact citations, got %v", unwanted, got)
			}
		}
	})

	t.Run("task_then_targets_then_rules_order_and_single_raw_cap_warning", func(t *testing.T) {
		repo := t.TempDir()
		mustWriteFile(t, filepath.Join(repo, "internal", "from_task", "t.go"), "package fromtask\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "from_target", "tgt.go"), "package fromtarget\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "from_rule", "r.go"), "package fromrule\n")
		mustWriteFile(t, filepath.Join(repo, "aaa", "filler.go"), "package aaa\n")

		// Rule file floods > maxRawCitedTokens (4096) fake paths before citing internal/from_rule/r.go.
		// Because scan order is task -> targets -> rules, task and target citations MUST survive!
		var ruleBuf strings.Builder
		for i := 0; i < 4200; i++ {
			fmt.Fprintf(&ruleBuf, "fake/rule_tok_%04d.go\n", i)
		}
		ruleBuf.WriteString("And late internal/from_rule/r.go\n")

		extDir := t.TempDir()
		targetPath := filepath.Join(extDir, "target.md")
		rule1Path := filepath.Join(extDir, "rule1.md")
		rule2Path := filepath.Join(extDir, "rule2.md")
		mustWriteFile(t, targetPath, "Target cites `internal/from_target/tgt.go`.\n")
		mustWriteFile(t, rule1Path, ruleBuf.String())
		mustWriteFile(t, rule2Path, "Second rule also floods fake/extra_1.go fake/extra_2.go\n")

		caps := DefaultCaps()
		// 1 task + 2 rules + 1 target + 2 surviving citedExact (from_task, from_target) = 6.
		caps.MaxStagedFiles = 6
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetPath},
			Rules:    []string{rule1Path, rule2Path},
			Task:     "Check internal/from_task/t.go",
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage CAR failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		if !containsString(got, "repo/internal/from_task/t.go") {
			t.Errorf("task citation must survive rule flood (task->targets->rules order), got %v", got)
		}
		if !containsString(got, "repo/internal/from_target/tgt.go") {
			t.Errorf("target citation must survive rule flood (task->targets->rules order), got %v", got)
		}
		if containsString(got, "repo/internal/from_rule/r.go") {
			t.Errorf("late rule citation past raw cap should not be prioritized, got %v", got)
		}

		// Exactly ONE raw-cap warning across task + target + 2 rules (no duplicates).
		rawCapWarnings := 0
		for _, w := range ws.Manifest.Warnings {
			if strings.Contains(w, "raw_limit=4096") {
				rawCapWarnings++
			}
		}
		if rawCapWarnings != 1 {
			t.Fatalf("expected exactly 1 raw-cap warning, got %d in %v", rawCapWarnings, ws.Manifest.Warnings)
		}
	})
}

func TestStageBAR_CitationIsolationPreserved(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)
	mustWriteFile(t, filepath.Join(repo, "internal", "secret_logic", "auth.go"), "package secretlogic\n")
	mustWriteFile(t, filepath.Join(repo, "docs", "rulings.md"), "# Rulings\n")
	targetPath := filepath.Join(repo, "spec.md")
	rulePath := filepath.Join(repo, "rules.md")
	mustWriteFile(t, targetPath, "Cites `internal/secret_logic/auth.go` and `docs/rulings.md`.\n")
	mustWriteFile(t, rulePath, "Rule cites `internal/secret_logic/auth.go`.\n")
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "initial")

	ws, err := Stage(ctx, StageRequest{
		Mode:     ModeBAR,
		RepoRoot: repo,
		Targets:  []string{targetPath},
		Rules:    []string{rulePath},
		Task:     "Audit internal/secret_logic/auth.go and docs/rulings.md",
	})
	if err != nil {
		t.Fatalf("Stage BAR failed: %v", err)
	}
	defer ws.Close()

	for _, p := range stagedPaths(ws.Manifest) {
		if strings.HasPrefix(p, "repo/") {
			t.Fatalf("BAR mode must stage zero cited repo files, found %q in %v", p, stagedPaths(ws.Manifest))
		}
	}
}

func TestStageCAR_CitedExactBeatsFocusDirUnderFileAndByteCaps(t *testing.T) {
	ctx := context.Background()

	t.Run("cited_exact_beats_focus_dir_under_file_cap", func(t *testing.T) {
		repo := t.TempDir()
		for i := 0; i < 10; i++ {
			mustWriteFile(t, filepath.Join(repo, "a_focus", fmt.Sprintf("f%02d.go", i)), "package afocus\n")
		}
		mustWriteFile(t, filepath.Join(repo, "z_task", "from_task.go"), "package ztask\n")
		mustWriteFile(t, filepath.Join(repo, "z_target", "from_target.go"), "package ztarget\n")
		mustWriteFile(t, filepath.Join(repo, "z_rule", "from_rule.go"), "package zrule\n")

		extDir := t.TempDir()
		targetPath := filepath.Join(extDir, "target.md")
		rulePath := filepath.Join(extDir, "rule.md")
		mustWriteFile(t, targetPath, "Target cites `z_target/from_target.go`.\n")
		mustWriteFile(t, rulePath, "Rule cites `z_rule/from_rule.go`.\n")

		caps := DefaultCaps()
		// 1 task + 1 rule + 1 target + 3 citedExact + 2 focusDir = 8.
		caps.MaxStagedFiles = 8
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{targetPath},
			Rules:      []string{rulePath},
			Task:       "Check z_task/from_task.go",
			FocusPaths: []string{"a_focus"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"meta/task.md",
			"rules/01-rule.md",
			"targets/01-target.md",
			// Tier 2a: all 3 citedExact files BEFORE focusDir!
			"repo/z_rule/from_rule.go",
			"repo/z_target/from_target.go",
			"repo/z_task/from_task.go",
			// Tier 4c: remaining 2 slots go to focusDir
			"repo/a_focus/f00.go",
			"repo/a_focus/f01.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("file-cap order mismatch:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("cited_exact_beats_focus_dir_under_byte_cap", func(t *testing.T) {
		repo := t.TempDir()
		bigBody := "package afocus\n// " + strings.Repeat("A", 400) + "\n"
		for i := 0; i < 6; i++ {
			mustWriteFile(t, filepath.Join(repo, "a_focus", fmt.Sprintf("f%02d.go", i)), bigBody)
		}
		mustWriteFile(t, filepath.Join(repo, "z_cited", "exact.go"), "package zcited\n// exact\n")

		extDir := t.TempDir()
		targetPath := filepath.Join(extDir, "target.md")
		mustWriteFile(t, targetPath, "Cites `z_cited/exact.go`.\n")

		caps := DefaultCaps()
		caps.MaxStagedFiles = 50
		// Enough for target (~26B) + z_cited/exact.go (~24B) + 1 focus file (~420B), NOT 6 focus files (~2520B).
		caps.MaxTotalStagedBytes = 600
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{targetPath},
			FocusPaths: []string{"a_focus"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		if !containsString(got, "repo/z_cited/exact.go") {
			t.Fatalf("citedExact z_cited/exact.go must survive tight byte cap ahead of focusDir, got %v", got)
		}
		if got[1] != "repo/z_cited/exact.go" {
			t.Fatalf("expected z_cited/exact.go at index 1 ahead of focusDir, got %v", got)
		}
	})

	t.Run("symmetric_60_40_slot_and_byte_reserve_backfill_and_oversized_skip", func(t *testing.T) {
		// Part A: Slot-cap 60/40 split with remSlots=5 -> citedSlots=3 (60%), focusSlots=2 (40%).
		repoA := t.TempDir()
		for i := 0; i < 5; i++ {
			mustWriteFile(t, filepath.Join(repoA, "internal", "cdir", fmt.Sprintf("c%02d.go", i)), "package cdir\n")
			mustWriteFile(t, filepath.Join(repoA, "internal", "fdir", fmt.Sprintf("f%02d.go", i)), "package fdir\n")
		}
		// Assets in citedDir and focusDir must defer below code siblings!
		mustWriteFile(t, filepath.Join(repoA, "internal", "cdir", "a_asset.yaml"), "a: 1\n")
		mustWriteFile(t, filepath.Join(repoA, "internal", "fdir", "a_asset.yaml"), "b: 2\n")

		extDir := t.TempDir()
		targetA := filepath.Join(extDir, "planA.md")
		mustWriteFile(t, targetA, "Cites dir `internal/cdir/`.\n")

		capsA := DefaultCaps()
		// 1 target + 5 remaining slots -> 3 citedDirCode (60%) + 2 focusDirCode (40%).
		capsA.MaxStagedFiles = 6
		wsA, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repoA,
			Targets:    []string{targetA},
			FocusPaths: []string{"internal/fdir"},
			Caps:       capsA,
		})
		if err != nil {
			t.Fatalf("Stage slot-split failed: %v", err)
		}
		defer wsA.Close()

		gotA := stagedPaths(wsA.Manifest)
		wantA := []string{
			"targets/01-planA.md",
			"repo/internal/cdir/c00.go",
			"repo/internal/cdir/c01.go",
			"repo/internal/cdir/c02.go",
			"repo/internal/fdir/f00.go",
			"repo/internal/fdir/f01.go",
		}
		if !reflect.DeepEqual(gotA, wantA) {
			t.Fatalf("60/40 slot-split order mismatch:\n got: %v\nwant: %v", gotA, wantA)
		}

		// Part B: Byte-cap 60/40 split with oversized file skipped to backfill without aborting tier.
		// Target is ~26 bytes. Set MaxTotalStagedBytes = 1026 -> remBytes = ~1000.
		// Tier 4b byte reserve = 600 bytes; Tier 4c byte reserve = 400 bytes.
		// c00_big.go is 700 bytes (> 600 tier reserve -> skipped to deferredCited without aborting!),
		// c01_small.go is 150 bytes (fits in Tier 4b!).
		// f00_small.go is 150 bytes (fits in Tier 4c!).
		// Remaining global bytes after Tier 4b+4c: ~1000 - 150 - 150 = ~700 bytes ->
		// Tier 4d backfill stages c00_big.go (700 bytes) if it fits, or skips to next smaller file!
		repoB := t.TempDir()
		mustWriteFile(t, filepath.Join(repoB, "internal", "cdir", "c00_big.go"), "package cdir\n// "+strings.Repeat("C", 650)+"\n")
		mustWriteFile(t, filepath.Join(repoB, "internal", "cdir", "c01_small.go"), "package cdir\n// "+strings.Repeat("c", 100)+"\n")
		mustWriteFile(t, filepath.Join(repoB, "internal", "fdir", "f00_small.go"), "package fdir\n// "+strings.Repeat("f", 100)+"\n")
		mustWriteFile(t, filepath.Join(repoB, "internal", "cdir", "a_asset.yaml"), "k: v\n")
		mustWriteFile(t, filepath.Join(repoB, "internal", "fdir", "a_asset.yaml"), "k: v\n")

		targetB := filepath.Join(extDir, "planB.md")
		mustWriteFile(t, targetB, "Cites dir `internal/cdir/`.\n")

		capsB := DefaultCaps()
		capsB.MaxStagedFiles = 50
		capsB.MaxTotalStagedBytes = 1050
		wsB, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repoB,
			Targets:    []string{targetB},
			FocusPaths: []string{"internal/fdir"},
			Caps:       capsB,
		})
		if err != nil {
			t.Fatalf("Stage byte-split failed: %v", err)
		}
		defer wsB.Close()

		gotB := stagedPaths(wsB.Manifest)
		wantB := []string{
			"targets/01-planB.md",
			"repo/internal/cdir/c01_small.go", // Tier 4b: c00_big skipped without aborting!
			"repo/internal/fdir/f00_small.go", // Tier 4c: focusDir gets its 40% byte reserve!
			"repo/internal/cdir/c00_big.go",   // Tier 4d backfill: deferredCited fits in remaining global bytes!
			"repo/internal/cdir/a_asset.yaml", // citedDirAssetFiles after code siblings
			"repo/internal/fdir/a_asset.yaml", // focusDirAssetFiles after citedDirAssetFiles
		}
		if !reflect.DeepEqual(gotB, wantB) {
			t.Fatalf("60/40 byte-split + backfill order mismatch:\n got: %v\nwant: %v", gotB, wantB)
		}

		// Part C: remSlots == 1 -> citedDirCodeFiles gets min 1 slot when remSlots > 0.
		capsC := DefaultCaps()
		capsC.MaxStagedFiles = 2 // 1 target + 1 remaining slot -> min 1 slot for citedDirCodeFiles
		wsC, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repoA,
			Targets:    []string{targetA},
			FocusPaths: []string{"internal/fdir"},
			Caps:       capsC,
		})
		if err != nil {
			t.Fatalf("Stage remSlots=1 failed: %v", err)
		}
		defer wsC.Close()

		gotC := stagedPaths(wsC.Manifest)
		wantC := []string{
			"targets/01-planA.md",
			"repo/internal/cdir/c00.go",
		}
		if !reflect.DeepEqual(gotC, wantC) {
			t.Fatalf("remSlots=1 min-1-slot mismatch:\n got: %v\nwant: %v", gotC, wantC)
		}
	})

	t.Run("dropped_priority_warning_lists_cited_exact_before_cited_dir", func(t *testing.T) {
		repo := t.TempDir()
		mustWriteFile(t, filepath.Join(repo, "internal", "aaa_dir", "d1.go"), "package aaadir\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "aaa_dir", "d2.go"), "package aaadir\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "zzz_exact", "e1.go"), "package zzzexact\n")

		extDir := t.TempDir()
		targetPath := filepath.Join(extDir, "plan.md")
		mustWriteFile(t, targetPath, "Cites `internal/aaa_dir/` and exact `internal/zzz_exact/e1.go`.\n")

		caps := DefaultCaps()
		caps.MaxStagedFiles = 1 // Only target fits -> all 3 cited files dropped.
		ws, err := Stage(ctx, StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			Targets:  []string{targetPath},
			Caps:     caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		if len(ws.Manifest.Warnings) != 1 {
			t.Fatalf("expected 1 dropped-priority warning, got %v", ws.Manifest.Warnings)
		}
		w := ws.Manifest.Warnings[0]
		exactIdx := strings.Index(w, strconv.Quote("internal/zzz_exact/e1.go"))
		dirIdx := strings.Index(w, strconv.Quote("internal/aaa_dir/d1.go"))
		if exactIdx < 0 || dirIdx < 0 {
			t.Fatalf("warning missing expected cited paths: %q", w)
		}
		if exactIdx >= dirIdx {
			t.Fatalf("expected citedExact before citedDir in warning, got %q", w)
		}
	})

	t.Run("cited_dir_overflow_past_200_does_not_jump_into_tier_4a_ahead_of_tier_4b_4c", func(t *testing.T) {
		repo := t.TempDir()
		// Create 205 files in a cited directory (exceeding maxMatchedCitedFiles=200).
		for i := 0; i < 205; i++ {
			mustWriteFile(t, filepath.Join(repo, "internal", "bigcited", fmt.Sprintf("c%03d.go", i)), "package bigcited\n")
		}
		// Create 5 files in a focus directory.
		for i := 0; i < 5; i++ {
			mustWriteFile(t, filepath.Join(repo, "internal", "focuspkg", fmt.Sprintf("f%02d.go", i)), "package focuspkg\n")
		}

		extDir := t.TempDir()
		targetPath := filepath.Join(extDir, "plan.md")
		mustWriteFile(t, targetPath, "Cites broad directory `internal/bigcited/`.\n")

		caps := DefaultCaps()
		// 1 target + 10 remaining slots -> 6 citedDirCode (60%: c000..c005) + 4 focusDirCode (40%: f00..f03).
		// Overflow files c200..c204 must NOT jump into Tier 4a ahead of Tier 4b/4c!
		caps.MaxStagedFiles = 11
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			Targets:    []string{targetPath},
			FocusPaths: []string{"internal/focuspkg"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"targets/01-plan.md",
			"repo/internal/bigcited/c000.go",
			"repo/internal/bigcited/c001.go",
			"repo/internal/bigcited/c002.go",
			"repo/internal/bigcited/c003.go",
			"repo/internal/bigcited/c004.go",
			"repo/internal/bigcited/c005.go",
			"repo/internal/focuspkg/f00.go",
			"repo/internal/focuspkg/f01.go",
			"repo/internal/focuspkg/f02.go",
			"repo/internal/focuspkg/f03.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("citedDir overflow leaked ahead of Tier 4b/4c:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("diff_touched_dir_also_cited_keeps_same_package_test_in_tier_4a_ahead_of_4b_4c", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not found in PATH")
		}
		repo := initTestGitRepo(t)
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "mod.go"), "package pkg\n// v1\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "z_mod_test.go"), "package pkg\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "othercited", "a0.go"), "package othercited\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "othercited", "a1.go"), "package othercited\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "focuspkg", "f0.go"), "package focuspkg\n")
		mustWriteFile(t, filepath.Join(repo, "internal", "focuspkg", "f1.go"), "package focuspkg\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "init")

		// Modify internal/pkg/mod.go so internal/pkg is diff-touched.
		mustWriteFile(t, filepath.Join(repo, "internal", "pkg", "mod.go"), "package pkg\n// v2\n")

		extDir := t.TempDir()
		planPath := filepath.Join(extDir, "plan.md")
		// Cite both internal/pkg/ (the diff-touched dir) and internal/othercited/.
		mustWriteFile(t, planPath, "Cites `internal/pkg/` and `internal/othercited/`.\n")

		caps := DefaultCaps()
		// 1 diff + 1 target + 1 diffFile (mod.go) + 1 Tier 4a (z_mod_test.go) + 1 Tier 4b (a0.go) + 1 Tier 4c (f0.go) = 6 slots.
		caps.MaxStagedFiles = 6
		ws, err := Stage(ctx, StageRequest{
			Mode:       ModeCAR,
			RepoRoot:   repo,
			DiffSpec:   "working",
			Targets:    []string{planPath},
			FocusPaths: []string{"internal/focuspkg"},
			Caps:       caps,
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		got := stagedPaths(ws.Manifest)
		want := []string{
			"diff/changes.patch",
			"targets/01-plan.md",
			"repo/internal/pkg/mod.go",        // Tier 1a: diff file
			"repo/internal/pkg/z_mod_test.go", // Tier 4a: untouched same-package test stays ahead of Tier 4b/4c!
			"repo/internal/othercited/a0.go",  // Tier 4b: citedDirCodeFiles
			"repo/internal/focuspkg/f0.go",    // Tier 4c: focusDirCodeFiles
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("diff-touched dir also cited demoted same-package test:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("exclude_globs_empty_diff_fail_closed_diff_only_vs_warn_with_target", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not found in PATH")
		}
		repo := initTestGitRepo(t)
		appPath := filepath.Join(repo, "app.go")
		mustWriteFile(t, appPath, "package app\n")
		mustWriteFile(t, filepath.Join(repo, "fixtures", "only.json"), "{\"v\":1}\n")
		runGitTest(t, repo, "add", ".")
		runGitTest(t, repo, "commit", "-m", "init")

		mustWriteFile(t, filepath.Join(repo, "fixtures", "only.json"), "{\"v\":2}\n")

		// diffOnly == true must fail closed with secerr.ErrValidation mentioning exclude_globs.
		wsFail, err := Stage(ctx, StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			DiffSpec:          "working",
			ExtraExcludeGlobs: []string{"fixtures/*.json"},
		})
		if wsFail != nil {
			_ = wsFail.Close()
		}
		if !errors.Is(err, secerr.ErrValidation) || !strings.Contains(err.Error(), "exclude_globs") {
			t.Fatalf("diffOnly with all changes excluded: got %v, want ErrValidation mentioning exclude_globs", err)
		}

		// !diffOnly (explicit target + diff) must succeed with empty-diff warning and ExcludedItem.
		ws, err := Stage(ctx, StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			DiffSpec:          "working",
			Targets:           []string{appPath},
			ExtraExcludeGlobs: []string{"fixtures/*.json"},
		})
		if err != nil {
			t.Fatalf("target + diff with all diff changes excluded: unexpected error: %v", err)
		}
		defer ws.Close()

		var sawWarn, sawExcluded bool
		for _, w := range ws.Manifest.Warnings {
			lower := strings.ToLower(w)
			if strings.Contains(lower, "empty") && strings.Contains(lower, "exclude_globs") {
				sawWarn = true
				break
			}
		}
		for _, ex := range ws.Manifest.Excluded {
			if ex.Path == "diff/changes.patch" && strings.Contains(ex.Reason, "exclude_globs") {
				sawExcluded = true
				break
			}
		}
		if !sawWarn {
			t.Fatalf("expected empty-diff warning mentioning exclude_globs, got %v", ws.Manifest.Warnings)
		}
		if !sawExcluded {
			t.Fatalf("expected ExcludedItem for diff/changes.patch mentioning exclude_globs, got %+v", ws.Manifest.Excluded)
		}
	})
}

// --- Test Helpers ---

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stagedPaths(m Manifest) []string {
	out := make([]string, 0, len(m.StagedFiles))
	for _, sf := range m.StagedFiles {
		out = append(out, sf.RelPath)
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitTest(t, dir, "init")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "user.name", "Test User")
	return dir
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}
