package evidence

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestContainReadContainedFileNormalAndLimits(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	data, err := ReadContainedFile(root, "hello.txt", 1024)
	if err != nil {
		t.Fatalf("ReadContainedFile failed: %v", err)
	}
	if string(data) != "hello world" {
		t.Fatalf("got %q, want %q", string(data), "hello world")
	}

	// Exceeding maxBytes must fail closed with ErrValidation.
	_, err = ReadContainedFile(root, "hello.txt", 5)
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation on overflow, got: %v", err)
	}
}

func TestContainRejectsTraversalAndDirectory(t *testing.T) {
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Traversal must fail closed with ErrIsolation.
	if _, err := ReadContainedFile(root, "../secret.txt", 1024); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation on ../escape, got: %v", err)
	}

	// Directory must fail closed with ErrIsolation.
	if _, err := ReadContainedFile(root, "subdir", 1024); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation on directory, got: %v", err)
	}

	// ReadStandaloneFile on directory must also fail closed with ErrIsolation.
	if _, err := ReadStandaloneFile(filepath.Join(dir, "subdir"), 1024); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation on standalone directory, got: %v", err)
	}
}

func TestContainRejectsEscapingSymlinkAndJunction(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "escape.txt")
	if err := os.WriteFile(outsideFile, []byte("escaped"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Symlink escape test (skip only if OS denies symlink creation without privilege).
	linkPath := filepath.Join(dir, "link.txt")
	if err := os.Symlink(outsideFile, linkPath); err == nil {
		if _, err := ReadContainedFile(root, "link.txt", 1024); !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected ErrIsolation on escaping symlink, got: %v", err)
		}
		if _, err := CheckContainedPath(dir, linkPath); !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected CheckContainedPath ErrIsolation on escaping symlink, got: %v", err)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("os.Symlink failed on %s: %v", runtime.GOOS, err)
	}

	// Windows NTFS junction escape test (mklink /J works without admin privileges).
	if runtime.GOOS == "windows" {
		junctionPath := filepath.Join(dir, "junc")
		cmd := exec.Command("cmd", "/c", "mklink", "/J", junctionPath, outside)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v\n%s", err, string(out))
		}
		defer os.Remove(junctionPath)

		if _, err := ReadContainedFile(root, filepath.Join("junc", "escape.txt"), 1024); !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected ErrIsolation on escaping NTFS junction, got: %v", err)
		}
		if _, err := CheckContainedPath(dir, filepath.Join(junctionPath, "escape.txt")); !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected CheckContainedPath ErrIsolation on escaping NTFS junction, got: %v", err)
		}
	}
}

func TestContainCheckContainedPathPrefixTrap(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "repo")
	siblingDir := filepath.Join(base, "repo-evil")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	siblingFile := filepath.Join(siblingDir, "a.txt")
	if err := os.WriteFile(siblingFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(rootDir, "ok.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Sibling with shared string prefix must be rejected!
	if _, err := CheckContainedPath(rootDir, siblingFile); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for prefix-trap sibling %q, got: %v", siblingFile, err)
	}

	got, err := CheckContainedPath(rootDir, insideFile)
	if err != nil {
		t.Fatalf("expected insideFile to pass CheckContainedPath, got: %v", err)
	}
	if got == "" {
		t.Fatal("expected non-empty canonical path")
	}
}

func TestCanonicalizePath_MissingPreservesErrNotExist(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist", "file.txt")

	_, err := CanonicalizePath(missing)
	if err == nil {
		t.Fatal("expected error for missing path")
	}
	if !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected secerr.ErrIsolation, got: %v", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist preserved alongside ErrIsolation, got: %v", err)
	}

	_, err = CheckContainedPath(dir, missing)
	if !errors.Is(err, secerr.ErrIsolation) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CheckContainedPath missing path: expected ErrIsolation + os.ErrNotExist, got: %v", err)
	}

	_, err = CanonicalizePath("")
	if !errors.Is(err, secerr.ErrIsolation) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CanonicalizePath empty: expected ErrIsolation + os.ErrNotExist, got: %v", err)
	}
}

func TestCanonicalizePath_MultiHopSymlinkEscapeAndCycle(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	hop2 := filepath.Join(root, "hop2.txt")
	hop1 := filepath.Join(root, "hop1.txt")

	if err := os.Symlink(outsideFile, hop2); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("os.Symlink unavailable without privilege on Windows: %v", err)
		}
		t.Fatalf("os.Symlink hop2: %v", err)
	}
	if err := os.Symlink(hop2, hop1); err != nil {
		t.Fatalf("os.Symlink hop1: %v", err)
	}

	// Multi-hop symlink chain escaping root must fail closed with ErrIsolation.
	if _, err := CheckContainedPath(root, hop1); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for multi-hop symlink escape, got: %v", err)
	}

	// CanonicalizePath must resolve the multi-hop chain to the true final target.
	wantOutside, err := CanonicalizePath(outsideFile)
	if err != nil {
		t.Fatalf("CanonicalizePath(outsideFile): %v", err)
	}
	gotHop1, err := CanonicalizePath(hop1)
	if err != nil {
		t.Fatalf("CanonicalizePath(hop1): %v", err)
	}
	if gotHop1 != wantOutside {
		t.Fatalf("CanonicalizePath(hop1) = %q, want %q", gotHop1, wantOutside)
	}

	// Symlink cycle (a -> b -> a) must fail closed with ErrIsolation.
	cycA := filepath.Join(root, "cycA")
	cycB := filepath.Join(root, "cycB")
	if err := os.Symlink(cycB, cycA); err != nil {
		t.Fatalf("os.Symlink cycA: %v", err)
	}
	if err := os.Symlink(cycA, cycB); err != nil {
		t.Fatalf("os.Symlink cycB: %v", err)
	}
	if _, err := CanonicalizePath(cycA); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation on symlink cycle, got: %v", err)
	}
	if _, err := CheckContainedPath(root, cycA); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected CheckContainedPath ErrIsolation on symlink cycle, got: %v", err)
	}
}

func TestIsLexicallyContained_Matrix(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	projEvil := filepath.Join(base, "proj-evil")

	cases := []struct {
		name string
		base string
		cand string
		want bool
	}{
		{name: "exact match", base: proj, cand: proj, want: true},
		{name: "nested subpath", base: proj, cand: filepath.Join(proj, "a", "b.go"), want: true},
		{name: "prefix collision dir", base: proj, cand: projEvil, want: false},
		{name: "prefix collision file", base: proj, cand: filepath.Join(projEvil, "main.go"), want: false},
		{name: "dotdot traversal", base: proj, cand: filepath.Join(proj, "..", "secret.txt"), want: false},
		{name: "cleaned dotdot staying inside", base: proj, cand: filepath.Join(proj, "sub", "..", "main.go"), want: true},
		{name: "empty base", base: "", cand: proj, want: false},
		{name: "empty cand", base: proj, cand: "", want: false},
		{name: "relative cand", base: proj, cand: "main.go", want: false},
	}

	if runtime.GOOS == "windows" {
		cases = append(cases,
			struct {
				name string
				base string
				cand string
				want bool
			}{name: "windows mixed-case dir segments", base: `C:\Workspace\Repo`, cand: `c:\workspace\repo\pkg\main.go`, want: true},
			struct {
				name string
				base string
				cand string
				want bool
			}{name: "windows mixed-case prefix collision", base: `C:\Workspace`, cand: `c:\workspace-evil\main.go`, want: false},
			struct {
				name string
				base string
				cand string
				want bool
			}{name: "windows different drive", base: `C:\Workspace`, cand: `D:\Workspace\main.go`, want: false},
		)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsLexicallyContained(tc.base, tc.cand); got != tc.want {
				t.Fatalf("IsLexicallyContained(%q, %q) = %v, want %v", tc.base, tc.cand, got, tc.want)
			}
		})
	}
}

func TestCanonicalizePath_WindowsIntermediateAndChainedJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows NTFS junction test")
	}

	outside := t.TempDir()
	outsideSecret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantOutsideDir, err := CanonicalizePath(outside)
	if err != nil {
		t.Fatalf("CanonicalizePath(outside): %v", err)
	}
	wantOutsideFile, err := CanonicalizePath(outsideSecret)
	if err != nil {
		t.Fatalf("CanonicalizePath(outsideSecret): %v", err)
	}

	root := t.TempDir()

	// 1. Intermediate NTFS junction: root\junc -> outside, access root\junc\secret.txt.
	junc := filepath.Join(root, "junc")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J junc failed: %v\n%s", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junc) })

	intermFile := filepath.Join(junc, "secret.txt")
	gotInterm, err := CanonicalizePath(intermFile)
	if err != nil {
		t.Fatalf("CanonicalizePath(intermFile): %v", err)
	}
	if gotInterm != wantOutsideFile {
		t.Fatalf("CanonicalizePath(intermFile) = %q, want %q", gotInterm, wantOutsideFile)
	}
	if _, err := CheckContainedPath(root, intermFile); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for intermediate NTFS junction %q, got: %v", intermFile, err)
	}

	// 2. 2-hop chained NTFS junction: root\j1 -> root\j2 -> outside.
	j2 := filepath.Join(root, "j2")
	j1 := filepath.Join(root, "j1")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j2, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J j2 failed: %v\n%s", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(j2) })
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j1, j2).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J j1 failed: %v\n%s", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(j1) })

	// Trailing 2-hop junction itself must resolve to outside and fail containment.
	gotJ1Dir, err := CanonicalizePath(j1)
	if err != nil {
		t.Fatalf("CanonicalizePath(j1): %v", err)
	}
	if gotJ1Dir != wantOutsideDir {
		t.Fatalf("CanonicalizePath(j1) = %q, want %q", gotJ1Dir, wantOutsideDir)
	}
	if _, err := CheckContainedPath(root, j1); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for 2-hop chained NTFS junction dir %q, got: %v", j1, err)
	}

	// File through 2-hop chained junction must also resolve to outside and fail containment.
	j1File := filepath.Join(j1, "secret.txt")
	gotJ1File, err := CanonicalizePath(j1File)
	if err != nil {
		t.Fatalf("CanonicalizePath(j1File): %v", err)
	}
	if gotJ1File != wantOutsideFile {
		t.Fatalf("CanonicalizePath(j1File) = %q, want %q", gotJ1File, wantOutsideFile)
	}
	if _, err := CheckContainedPath(root, j1File); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for 2-hop chained NTFS junction file %q, got: %v", j1File, err)
	}
}
