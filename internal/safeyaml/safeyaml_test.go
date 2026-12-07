package safeyaml

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestDefaultMaxUntrustedBytes(t *testing.T) {
	if DefaultMaxUntrustedBytes != 64<<10 {
		t.Fatalf("DefaultMaxUntrustedBytes = %d, want %d", DefaultMaxUntrustedBytes, 64<<10)
	}
}

func TestVerifyConfinedDir(t *testing.T) {
	t.Run("valid directory", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, ".skeptics", "charters"), 0o755); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		if err := VerifyConfinedDir(root, repoDir, ".skeptics"); err != nil {
			t.Fatalf("VerifyConfinedDir(.skeptics) unexpected error: %v", err)
		}
		if err := VerifyConfinedDir(root, repoDir, ".skeptics/charters"); err != nil {
			t.Fatalf("VerifyConfinedDir(.skeptics/charters) unexpected error: %v", err)
		}
	})

	t.Run("missing directory returns os.ErrNotExist", func(t *testing.T) {
		repoDir := t.TempDir()
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		err = VerifyConfinedDir(root, repoDir, ".skeptics")
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("VerifyConfinedDir(missing) = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("regular file instead of directory rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeFile(t, filepath.Join(repoDir, ".skeptics"), "not a dir\n")
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		err = VerifyConfinedDir(root, repoDir, ".skeptics")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("VerifyConfinedDir(regular file) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("escaping symlink or NTFS junction rejected", func(t *testing.T) {
		outer := t.TempDir()
		outsideDir := filepath.Join(outer, "outside")
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, outsideDir, filepath.Join(repoDir, ".skeptics"))

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		err = VerifyConfinedDir(root, repoDir, ".skeptics")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("VerifyConfinedDir(escaping link) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("in-repo symlink or NTFS junction redirect rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		targetDir := filepath.Join(repoDir, "real-dir")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, targetDir, filepath.Join(repoDir, ".skeptics"))

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		err = VerifyConfinedDir(root, repoDir, ".skeptics")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("VerifyConfinedDir(in-repo redirect) = %v, want ErrTrustBoundary", err)
		}
	})
}

func TestReadConfinedRegularFile(t *testing.T) {
	t.Run("valid regular file", func(t *testing.T) {
		repoDir := t.TempDir()
		writeFile(t, filepath.Join(repoDir, "skeptics.yaml"), "default_mode: car\n")
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		data, err := ReadConfinedRegularFile(root, repoDir, "skeptics.yaml", DefaultMaxUntrustedBytes)
		if err != nil {
			t.Fatalf("ReadConfinedRegularFile unexpected error: %v", err)
		}
		if string(data) != "default_mode: car\n" {
			t.Fatalf("data = %q, want %q", string(data), "default_mode: car\n")
		}
	})

	t.Run("missing file returns os.ErrNotExist", func(t *testing.T) {
		repoDir := t.TempDir()
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "missing.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ReadConfinedRegularFile(missing) = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("directory rejected as non-regular", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, "skeptics.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "skeptics.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ReadConfinedRegularFile(dir) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("live leaf symlink rejected", func(t *testing.T) {
		outer := t.TempDir()
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outer, "outside.yaml")
		writeFile(t, outsideFile, "default_mode: car\n")
		linkPath := filepath.Join(repoDir, "skeptics.yaml")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("file symlink creation unavailable on Windows: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "skeptics.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ReadConfinedRegularFile(live symlink) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("dangling leaf symlink rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		linkPath := filepath.Join(repoDir, "dangling.yaml")
		if err := os.Symlink(filepath.Join(repoDir, "does-not-exist.yaml"), linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("file symlink creation unavailable on Windows: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "dangling.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ReadConfinedRegularFile(dangling symlink) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("in-repo redirected parent dir rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		realDir := filepath.Join(repoDir, "real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(realDir, "c.yaml"), "name: ok\n")
		createDirLink(t, realDir, filepath.Join(repoDir, "alias"))

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "alias/c.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ReadConfinedRegularFile(redirected parent) = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("exceeding maxBytes cap rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		payload := strings.Repeat("a", int(DefaultMaxUntrustedBytes)+1)
		writeFile(t, filepath.Join(repoDir, "big.yaml"), payload)

		root, err := os.OpenRoot(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		_, err = ReadConfinedRegularFile(root, repoDir, "big.yaml", DefaultMaxUntrustedBytes)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("ReadConfinedRegularFile(>64KiB) = %v, want ErrTrustBoundary", err)
		}
	})
}

func TestDecodeSingleDocNoAliases(t *testing.T) {
	type sample struct {
		Name string   `yaml:"name"`
		Tags []string `yaml:"tags"`
	}

	t.Run("valid yaml", func(t *testing.T) {
		var out sample
		err := DecodeSingleDocNoAliases([]byte("name: test\ntags:\n  - a\n"), &out, secerr.ErrTrustBoundary)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Name != "test" || len(out.Tags) != 1 || out.Tags[0] != "a" {
			t.Fatalf("unexpected decoded value: %+v", out)
		}
	})

	t.Run("empty and comment-only yaml returns nil leaving out zeroed", func(t *testing.T) {
		for _, input := range []string{"", "   \n\t\n", "# comment only\n   # second line\n"} {
			var out sample
			if err := DecodeSingleDocNoAliases([]byte(input), &out, secerr.ErrTrustBoundary); err != nil {
				t.Fatalf("input %q: unexpected error: %v", input, err)
			}
			if out.Name != "" || len(out.Tags) != 0 {
				t.Fatalf("input %q: expected zeroed out, got %+v", input, out)
			}
		}
	})

	t.Run("multi-document yaml rejected", func(t *testing.T) {
		var out sample
		err := DecodeSingleDocNoAliases([]byte("name: one\n---\nname: two\n"), &out, secerr.ErrTrustBoundary)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("multi-doc err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("alias bomb (<1 KiB) rejected", func(t *testing.T) {
		bomb := "a: &a [\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\"]\n" +
			"b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\n" +
			"c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]\n" +
			"tags: [*c]\n"
		var out sample
		err := DecodeSingleDocNoAliases([]byte(bomb), &out, secerr.ErrTrustBoundary)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("alias bomb err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("alias inside allowed field rejected", func(t *testing.T) {
		yamlText := "tags:\n  - &t foo\n  - *t\n"
		var out sample
		err := DecodeSingleDocNoAliases([]byte(yamlText), &out, secerr.ErrTrustBoundary)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("alias in field err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("unknown field rejected", func(t *testing.T) {
		var out sample
		err := DecodeSingleDocNoAliases([]byte("name: ok\nextra_field: bad\n"), &out, secerr.ErrTrustBoundary)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("unknown field err = %v, want ErrTrustBoundary", err)
		}
	})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writeFile(%s): %v", path, err)
	}
}

func createDirLink(t *testing.T, targetDir, linkPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J %s %s failed: %v (%s)", linkPath, targetDir, err, string(out))
		}
		return
	}
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink(%s, %s) failed: %v", targetDir, linkPath, err)
	}
}
