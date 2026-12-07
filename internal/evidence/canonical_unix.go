//go:build !windows

package evidence

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// CanonicalizePath resolves path to its cleaned, symlink-free absolute path.
// Errors are wrapped with secerr.ErrIsolation while preserving underlying OS
// errors via %w (e.g. os.ErrNotExist).
func CanonicalizePath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: empty path: %w", secerr.ErrIsolation, os.ErrNotExist)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: abs %q: %w", secerr.ErrIsolation, path, err)
	}
	eval, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize %q: %w", secerr.ErrIsolation, path, err)
	}
	return filepath.Clean(eval), nil
}
