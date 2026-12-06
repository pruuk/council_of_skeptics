package evidence

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// CheckContainedPath canonicalizes canonicalRoot and candidatePath via
// filepath.EvalSymlinks and verifies via filepath.Rel (never strings.HasPrefix)
// that candidatePath stays inside canonicalRoot.
func CheckContainedPath(canonicalRoot, candidatePath string) (string, error) {
	absRoot, err := filepath.Abs(canonicalRoot)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root %q: %v", secerr.ErrIsolation, canonicalRoot, err)
	}
	canonRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize root %q: %v", secerr.ErrIsolation, canonicalRoot, err)
	}

	absCand, err := filepath.Abs(candidatePath)
	if err != nil {
		return "", fmt.Errorf("%w: resolve path %q: %v", secerr.ErrIsolation, candidatePath, err)
	}
	canonCand, err := filepath.EvalSymlinks(absCand)
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize path %q: %v", secerr.ErrIsolation, candidatePath, err)
	}

	rel, err := filepath.Rel(canonRoot, canonCand)
	if err != nil {
		return "", fmt.Errorf("%w: path %q is outside root %q: %v", secerr.ErrIsolation, candidatePath, canonicalRoot, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: path %q escapes root %q", secerr.ErrIsolation, candidatePath, canonicalRoot)
	}
	return canonCand, nil
}

// ReadContainedFile safely reads a regular file confined to root up to maxBytes.
// It checks root.Stat before opening (preventing FIFO/device hangs), opens with
// O_NONBLOCK on Unix, re-checks f.Stat().Mode().IsRegular() against TOCTOU,
// and fails closed with secerr.ErrIsolation on escape/non-regular files or
// secerr.ErrValidation on size overflow.
func ReadContainedFile(root *os.Root, rel string, maxBytes int64) ([]byte, error) {
	if root == nil {
		return nil, fmt.Errorf("%w: nil root", secerr.ErrValidation)
	}
	if rel == "" {
		return nil, fmt.Errorf("%w: empty relative path", secerr.ErrValidation)
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("%w: negative maxBytes %d", secerr.ErrValidation, maxBytes)
	}

	info, err := root.Stat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: stat %q inside root: %v", secerr.ErrIsolation, rel, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file (mode %s)", secerr.ErrIsolation, rel, info.Mode())
	}

	f, err := openContainedNonBlock(root, rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: open %q inside root: %v", secerr.ErrIsolation, rel, err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: fstat %q: %v", secerr.ErrIsolation, rel, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file after open (mode %s)", secerr.ErrIsolation, rel, fi.Mode())
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", rel, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %q exceeds max size of %d bytes", secerr.ErrValidation, rel, maxBytes)
	}
	return data, nil
}

// ReadStandaloneFile safely reads a standalone regular file up to maxBytes,
// guarding against non-regular files (FIFOs/devices/directories) before and
// after open.
func ReadStandaloneFile(path string, maxBytes int64) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: empty file path", secerr.ErrValidation)
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("%w: negative maxBytes %d", secerr.ErrValidation, maxBytes)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file (mode %s)", secerr.ErrIsolation, path, info.Mode())
	}

	f, err := openStandaloneNonBlock(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file after open (mode %s)", secerr.ErrIsolation, path, fi.Mode())
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %q exceeds max size of %d bytes", secerr.ErrValidation, path, maxBytes)
	}
	return data, nil
}
