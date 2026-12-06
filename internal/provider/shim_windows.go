//go:build windows

package provider

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const maxCmdShimBytes = 64 << 10 // 64 KiB

func resolveClaudeBinary(binary string) (ResolvedCommand, error) {
	if binary == "" {
		binary = "claude"
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		return ResolvedCommand{}, fmt.Errorf("%w: claude binary %q not found: %v", ErrUnavailable, binary, err)
	}

	ext := strings.ToLower(filepath.Ext(resolved))
	switch ext {
	case ".exe", ".com", "":
		return ResolvedCommand{Path: resolved}, nil
	case ".cmd", ".bat":
		f, err := os.Open(resolved)
		if err != nil {
			return ResolvedCommand{}, fmt.Errorf("%w: open claude shim %q: %v", ErrUnavailable, resolved, err)
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxCmdShimBytes+1))
		if err != nil {
			return ResolvedCommand{}, fmt.Errorf("%w: read claude shim %q: %v", ErrUnavailable, resolved, err)
		}
		if len(data) > maxCmdShimBytes {
			return ResolvedCommand{}, fmt.Errorf("%w: claude shim %q exceeds %d byte limit", ErrUnavailable, resolved, maxCmdShimBytes)
		}
		return parseCmdShim(filepath.Dir(resolved), string(data), fileExistsOnDisk, exec.LookPath)
	default:
		return ResolvedCommand{}, fmt.Errorf("%w: unsupported claude shim %q (extension %q; shell wrappers are forbidden)", ErrUnavailable, resolved, ext)
	}
}

func fileExistsOnDisk(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
