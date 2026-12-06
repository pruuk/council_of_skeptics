//go:build windows

package evidence

import (
	"io/fs"
	"os"
	"path/filepath"
)

// lockDownWorkspace sets the Windows read-only attribute on all staged files
// bottom-up after staging completes.
func lockDownWorkspace(rootDir string) error {
	var files []string
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := os.Chmod(f, 0o444); err != nil {
			return err
		}
	}
	return nil
}

// makeWritableForCleanup clears the Windows read-only attribute top-down so
// os.RemoveAll does not fail with Access is denied.
func makeWritableForCleanup(rootDir string) error {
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
