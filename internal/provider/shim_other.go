//go:build !windows

package provider

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

func resolveCLIBinary(binary, defaultBinary string) (ResolvedCommand, error) {
	if binary == "" {
		binary = defaultBinary
	}
	if binary == "" {
		return ResolvedCommand{}, markNonRetryable(fmt.Errorf("%w: CLI binary name is empty", ErrUnavailable))
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		return ResolvedCommand{}, markNonRetryable(fmt.Errorf("%w: CLI binary %q not found: %v", ErrUnavailable, binary, err))
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == ".cmd" || ext == ".bat" || ext == ".ps1" {
		return ResolvedCommand{}, markNonRetryable(fmt.Errorf("%w: unsupported CLI shim %q on non-Windows host", ErrUnavailable, resolved))
	}
	return ResolvedCommand{Path: resolved}, nil
}
