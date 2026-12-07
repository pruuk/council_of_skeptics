//go:build windows

package evidence

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// CanonicalizePath resolves path to its cleaned, kernel-canonical absolute path
// using Windows GetFinalPathNameByHandle with FILE_FLAG_BACKUP_SEMANTICS. This
// resolves both intermediate and trailing symlinks and multi-hop NTFS junctions
// for files and directories. Errors are wrapped with secerr.ErrIsolation while
// preserving underlying OS errors via %w (e.g. os.ErrNotExist).
func CanonicalizePath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: empty path: %w", secerr.ErrIsolation, os.ErrNotExist)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: abs %q: %w", secerr.ErrIsolation, path, err)
	}
	p16, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return "", fmt.Errorf("%w: utf16 %q: %w", secerr.ErrIsolation, path, err)
	}

	h, err := windows.CreateFile(
		p16,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", fmt.Errorf("%w: open %q: %w", secerr.ErrIsolation, path, err)
	}
	defer windows.CloseHandle(h)

	return getFinalPathName(h, path)
}

// Win32 GetFinalPathNameByHandle flags: FILE_NAME_NORMALIZED (0x0) | VOLUME_NAME_DOS (0x0).
const fileNameNormalized uint32 = 0x0

func getFinalPathName(h windows.Handle, origPath string) (string, error) {
	buf := make([]uint16, 260)
	for attempt := 0; attempt < 4; attempt++ {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
		if err != nil {
			return "", fmt.Errorf("%w: final path %q: %w", secerr.ErrIsolation, origPath, err)
		}
		if int(n) < len(buf) {
			return normalizeWindowsFinalPath(windows.UTF16ToString(buf[:n]), origPath)
		}
		buf = make([]uint16, n+1)
	}
	return "", fmt.Errorf("%w: final path buffer did not converge for %q", secerr.ErrIsolation, origPath)
}

func normalizeWindowsFinalPath(raw, origPath string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty final path for %q", secerr.ErrIsolation, origPath)
	}
	if strings.HasPrefix(raw, `\\?\UNC\`) {
		return filepath.Clean(`\\` + raw[len(`\\?\UNC\`):]), nil
	}
	if strings.HasPrefix(raw, `\\?\`) {
		rest := raw[len(`\\?\`):]
		if len(rest) >= 2 && isASCIIAlpha(rest[0]) && rest[1] == ':' && (len(rest) == 2 || rest[2] == '\\') {
			return filepath.Clean(rest), nil
		}
		return "", fmt.Errorf("%w: unresolvable volume or device path for %q", secerr.ErrIsolation, origPath)
	}
	if strings.HasPrefix(raw, `\\.\`) {
		return "", fmt.Errorf("%w: unresolvable device path for %q", secerr.ErrIsolation, origPath)
	}
	return filepath.Clean(raw), nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
