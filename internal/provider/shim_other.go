//go:build !windows

package provider

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

func resolveClaudeBinary(binary string) (ResolvedCommand, error) {
	if binary == "" {
		binary = "claude"
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		return ResolvedCommand{}, fmt.Errorf("%w: claude binary %q not found: %v", ErrUnavailable, binary, err)
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == ".cmd" || ext == ".bat" || ext == ".ps1" {
		return ResolvedCommand{}, fmt.Errorf("%w: unsupported claude shim %q on non-Windows host", ErrUnavailable, resolved)
	}
	return ResolvedCommand{Path: resolved}, nil
}
