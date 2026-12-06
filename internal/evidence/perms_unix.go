//go:build !windows

package evidence

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// lockDownWorkspace applies owner-only read-only permissions bottom-up:
// files 0400, directories 0500 (including rootDir itself).
func lockDownWorkspace(rootDir string) error {
	var files []string
	var dirs []string

	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			dirs = append(dirs, p)
		} else {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, f := range files {
		if err := os.Chmod(f, 0o400); err != nil {
			return err
		}
	}

	// Lock directories deepest-first so parent directories remain searchable/modifiable
	// while children are locked, ending with rootDir itself.
	sort.Slice(dirs, func(i, j int) bool {
		return len(dirs[i]) > len(dirs[j])
	})
	for _, d := range dirs {
		if err := os.Chmod(d, 0o500); err != nil {
			return err
		}
	}
	return nil
}

// makeWritableForCleanup restores owner-writable permissions top-down
// (0700 for directories, 0600 for files) so os.RemoveAll succeeds.
func makeWritableForCleanup(rootDir string) error {
	if err := os.Chmod(rootDir, 0o700); err != nil && !os.IsNotExist(err) {
		return err
	}
	return filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	})
}
