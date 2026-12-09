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
	if caps.MaxInlineBytes != 256<<10 {
		t.Fatalf("MaxInlineBytes = %d, want %d", caps.MaxInlineBytes, 256<<10)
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
		Mode:              ModeBAR,
		RepoRoot:          root,
		Targets:           []string{filepath.Join(root, "a", "spec.md"), filepath.Join(root, "b", "spec.md"), "."},
		Rules:             []string{filepath.Join(root, "rules.md")},
		Task:              "Review these specs",
		ExtraExcludeGlobs: []string{"*.md", "inside.txt"}, // Must NOT exclude primary targets!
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
	mustWriteFile(t, filepath.Join(repo, "pkg", "helper.go"), "package pkg\n")
	mustWriteFile(t, filepath.Join(repo, "aaa", "other.go"), "package aaa\n")
	mustWriteFile(t, filepath.Join(repo, "debug.log"), "ignored log\n")
	mustWriteFile(t, filepath.Join(repo, "important.log"), "kept log\n")
	mustWriteFile(t, filepath.Join(repo, "ignored_dir", "x.txt"), "ignored dir file\n")
	mustWriteFile(t, filepath.Join(repo, "skip_me.gen.go"), "generated\n")
	mustWriteFile(t, filepath.Join(repo, "rules.md"), "be thorough\n")

	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-m", "initial")

	// Modify pkg/main.go for working diff.
	mustWriteFile(t, filepath.Join(repo, "pkg", "main.go"), "package pkg\n// v2 changed\n")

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
