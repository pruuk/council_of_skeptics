//go:build !windows

package evidence

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// lockDownWorkspace applies read-only permissions bottom-up:
//   - Standard mode (!cred.Enabled): owner-only 0400 files, 0500 dirs.
//   - UID-drop mode (cred.Enabled): verifies parent dir traversability without
//     mutating /tmp, then sets 0:cred.GID ownership with 0440 files and 0550 dirs
//     so the dropped reviewer can read via group bits, gets EACCES on write and
//     EPERM on chmod, while the UID 0 orchestrator retains ownership for cleanup.
func lockDownWorkspace(rootDir string, cred procutil.ReviewerCredential) error {
	if cred.Enabled {
		if err := verifyDirTraversable(filepath.Dir(rootDir), cred); err != nil {
			return err
		}
	}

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

	fileMode := fs.FileMode(0o400)
	dirMode := fs.FileMode(0o500)
	if cred.Enabled {
		fileMode = 0o440
		dirMode = 0o550
	}

	for _, f := range files {
		if cred.Enabled {
			if err := os.Lchown(f, 0, int(cred.GID)); err != nil {
				return fmt.Errorf("%w: lchown file %q to 0:%d: %v", secerr.ErrIsolation, f, cred.GID, err)
			}
		}
		if err := os.Chmod(f, fileMode); err != nil {
			return err
		}
	}

	// Lock directories deepest-first so parent directories remain searchable/modifiable
	// while children are locked, ending with rootDir itself.
	sort.Slice(dirs, func(i, j int) bool {
		return len(dirs[i]) > len(dirs[j])
	})
	for _, d := range dirs {
		if cred.Enabled {
			if err := os.Lchown(d, 0, int(cred.GID)); err != nil {
				return fmt.Errorf("%w: lchown dir %q to 0:%d: %v", secerr.ErrIsolation, d, cred.GID, err)
			}
		}
		if err := os.Chmod(d, dirMode); err != nil {
			return err
		}
	}
	return nil
}

func verifyDirTraversable(dir string, cred procutil.ReviewerCredential) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%w: stat parent directory %q: %v", secerr.ErrIsolation, dir, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: unable to inspect ownership of parent directory %q", secerr.ErrIsolation, dir)
	}
	return checkStatTraversable(st, info.Mode(), dir, cred)
}

func checkStatTraversable(st *syscall.Stat_t, mode fs.FileMode, dir string, cred procutil.ReviewerCredential) error {
	perm := mode.Perm()
	if perm&0o001 != 0 ||
		(st.Gid == cred.GID && perm&0o010 != 0) ||
		(st.Uid == cred.UID && perm&0o100 != 0) {
		return nil
	}
	return fmt.Errorf("%w: parent directory %q (mode=%04o uid=%d gid=%d) is not traversable by reviewer %d:%d",
		secerr.ErrIsolation, dir, perm, st.Uid, st.Gid, cred.UID, cred.GID)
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
