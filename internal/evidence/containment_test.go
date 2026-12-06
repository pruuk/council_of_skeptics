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
