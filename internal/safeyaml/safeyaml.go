// Package safeyaml provides shared fail-closed trust-boundary helpers for
// verifying confined directories, reading bounded regular files under an
// os.Root, and decoding single-document alias-free YAML with strict fields.
package safeyaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// DefaultMaxUntrustedBytes is the default 64 KiB read cap for untrusted repo YAML files.
const DefaultMaxUntrustedBytes int64 = 64 << 10

// VerifyConfinedDir verifies that relDir inside root/repoRoot is a real,
// non-symlink, non-junction directory whose canonical path equals
// filepath.Join(canonRoot, cleanRel). Missing directories return os.ErrNotExist;
// all trust-boundary violations return secerr.ErrTrustBoundary.
func VerifyConfinedDir(root *os.Root, repoRoot, relDir string) error {
	if root == nil {
		return fmt.Errorf("%w: nil root handle", secerr.ErrTrustBoundary)
	}
	cleanRel, err := cleanConfinedRelPath(relDir)
	if err != nil {
		return err
	}
	sourcePath := filepath.Join(repoRoot, cleanRel)

	linfo, err := root.Lstat(cleanRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return err
		}
		return fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s: symlink directory is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}
	if linfo.Mode()&os.ModeIrregular != 0 {
		return fmt.Errorf("%w: %s: irregular directory or junction is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}
	if !linfo.IsDir() {
		return fmt.Errorf("%w: %s: expected directory", secerr.ErrTrustBoundary, sourcePath)
	}

	canonRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return fmt.Errorf("%w: canonicalize repo root %q: %v", secerr.ErrTrustBoundary, repoRoot, err)
	}
	canonDir, err := filepath.EvalSymlinks(filepath.Join(repoRoot, cleanRel))
	if err != nil {
		return fmt.Errorf("%w: %s: canonicalize directory: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	expected := filepath.Join(canonRoot, cleanRel)
	if canonDir != expected {
		return fmt.Errorf("%w: %s: directory resolves to %q, expected %q", secerr.ErrTrustBoundary, sourcePath, canonDir, expected)
	}
	return nil
}

// ReadConfinedRegularFile reads a bounded regular file under root/repoRoot.
// Missing files return os.ErrNotExist; symlinks (live or dangling), non-regular
// files, redirected parent directories, and files exceeding maxBytes return
// secerr.ErrTrustBoundary.
func ReadConfinedRegularFile(root *os.Root, repoRoot, relPath string, maxBytes int64) ([]byte, error) {
	if root == nil {
		return nil, fmt.Errorf("%w: nil root handle", secerr.ErrTrustBoundary)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxUntrustedBytes
	}
	cleanRel, err := cleanConfinedRelPath(relPath)
	if err != nil {
		return nil, err
	}
	sourcePath := filepath.Join(repoRoot, cleanRel)

	linfo, err := root.Lstat(cleanRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s: symlink is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s: non-regular file is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}

	f, err := openRootReadOnly(root, cleanRel)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: %s: stat open file: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s: non-regular file is not permitted", secerr.ErrTrustBoundary, sourcePath)
	}

	canonRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: canonicalize repo root %q: %v", secerr.ErrTrustBoundary, repoRoot, err)
	}
	canonFile, err := filepath.EvalSymlinks(filepath.Join(repoRoot, cleanRel))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: canonicalize file: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	expected := filepath.Join(canonRoot, cleanRel)
	if canonFile != expected {
		return nil, fmt.Errorf("%w: %s: file resolves to %q, expected %q", secerr.ErrTrustBoundary, sourcePath, canonFile, expected)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: read failed: %v", secerr.ErrTrustBoundary, sourcePath, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s: exceeds maximum size of %d bytes", secerr.ErrTrustBoundary, sourcePath, maxBytes)
	}
	return data, nil
}

// DecodeSingleDocNoAliases decodes single-document YAML without aliases into out
// using KnownFields(true). Empty or comment-only YAML returns nil leaving out
// untouched/zeroed. All syntax, multi-doc, alias, and unknown-field failures are
// wrapped with sentinel (defaulting to secerr.ErrTrustBoundary).
func DecodeSingleDocNoAliases(data []byte, out any, sentinel error) error {
	if sentinel == nil {
		sentinel = secerr.ErrTrustBoundary
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}

	nodeDec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := nodeDec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("%w: invalid YAML: %v", sentinel, err)
	}
	var extra yaml.Node
	if err := nodeDec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: multi-document YAML is not permitted", sentinel)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil
	}
	if hasAliasNode(&doc) {
		return fmt.Errorf("%w: YAML aliases are not permitted", sentinel)
	}

	strictDec := yaml.NewDecoder(bytes.NewReader(data))
	strictDec.KnownFields(true)
	if err := strictDec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: disallowed or invalid field: %v", sentinel, err)
	}
	return nil
}

func cleanConfinedRelPath(relPath string) (string, error) {
	if relPath == "" {
		return "", fmt.Errorf("%w: empty relative path", secerr.ErrTrustBoundary)
	}
	if filepath.IsAbs(relPath) || filepath.VolumeName(relPath) != "" || hasDrivePrefix(relPath) ||
		strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) {
		return "", fmt.Errorf("%w: path %q must be relative", secerr.ErrTrustBoundary, relPath)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(relPath, `\`, "/")))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path %q escapes root", secerr.ErrTrustBoundary, relPath)
	}
	return cleanRel, nil
}

func hasDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func hasAliasNode(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.AliasNode {
		return true
	}
	for _, child := range n.Content {
		if hasAliasNode(child) {
			return true
		}
	}
	return false
}
