package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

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
	for _, want := range []string{"repo/app.go", "repo/keep.log", "repo/sub/root_only.txt"} {
		if !containsString(paths, want) {
			t.Errorf("expected %q in non-git CAR manifest, got: %v", want, paths)
		}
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
