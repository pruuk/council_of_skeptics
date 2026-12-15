// Package mcpserver implements the Model Context Protocol (MCP) server for
// Council of Skeptics over stdio (or any io.Reader/io.Writer / mcp.Transport).
package mcpserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

type rootEntry struct {
	absRoot   string
	canonRoot string
}

// RootAllowlist enforces optional --root host directory confinement for MCP
// tool calls. Each configured root retains both its cleaned absolute path and
// its canonical symlink/junction-resolved path.
type RootAllowlist struct {
	roots []rootEntry
}

// ParseRoots validates and canonicalizes a slice of --root directory paths.
// An empty slice returns (nil, nil), indicating no allowlist restriction.
func ParseRoots(raw []string) (*RootAllowlist, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	entries := make([]rootEntry, 0, len(raw))
	for i, r := range raw {
		if strings.TrimSpace(r) == "" {
			return nil, fmt.Errorf("%w: --root[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
		absRoot, err := filepath.Abs(r)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve --root %q: %v", secerr.ErrValidation, r, err)
		}
		absRoot = filepath.Clean(absRoot)

		info, err := os.Stat(absRoot)
		if err != nil {
			return nil, fmt.Errorf("%w: --root %q is not accessible: %v", secerr.ErrValidation, r, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: --root %q must be a directory", secerr.ErrValidation, r)
		}

		canonRoot, err := evidence.CanonicalizePath(absRoot)
		if err != nil {
			return nil, fmt.Errorf("%w: canonicalize --root %q: %v", secerr.ErrValidation, r, err)
		}
		canonInfo, err := os.Stat(canonRoot)
		if err != nil || !canonInfo.IsDir() {
			return nil, fmt.Errorf("%w: canonical --root %q must be an accessible directory", secerr.ErrValidation, r)
		}

		entries = append(entries, rootEntry{
			absRoot:   absRoot,
			canonRoot: canonRoot,
		})
	}
	return &RootAllowlist{roots: entries}, nil
}

// Active reports whether at least one --root directory is configured.
func (a *RootAllowlist) Active() bool {
	return a != nil && len(a.roots) > 0
}

const maxAllowedRootsHint = 5

// AllowedRootsHint returns a deterministic, single-line remediation hint
// listing up to 5 sorted, deduplicated, sanitized, %q-quoted canonical --root
// directories (plus " (+N more)" when more than 5 are configured).
func (a *RootAllowlist) AllowedRootsHint() string {
	const baseHint = "move or reference files inside an allowed --root directory (or ask the server operator to add the directory to --root)"
	if !a.Active() {
		return baseHint
	}
	seen := make(map[string]struct{}, len(a.roots))
	roots := make([]string, 0, len(a.roots))
	for _, r := range a.roots {
		p := r.canonRoot
		if p == "" {
			p = r.absRoot
		}
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		roots = append(roots, p)
	}
	if len(roots) == 0 {
		return baseHint
	}
	sort.Strings(roots)

	limit := len(roots)
	if limit > maxAllowedRootsHint {
		limit = maxAllowedRootsHint
	}
	quoted := make([]string, limit)
	for i := 0; i < limit; i++ {
		quoted[i] = strconv.Quote(review.SanitizeSingleLineRunes(roots[i], len(roots[i])))
	}
	list := strings.Join(quoted, ", ")
	if extra := len(roots) - limit; extra > 0 {
		list += fmt.Sprintf(" (+%d more)", extra)
	}
	return baseHint + "; allowed roots: " + list
}

// matchLexicalContainment checks whether absCand is lexically contained in
// entry.canonRoot or entry.absRoot, returning the matched base path used for
// relative path computation and the preferred canonical root path.
func matchLexicalContainment(entry rootEntry, absCand string) (matchedBase, preferredRoot string, ok bool) {
	preferredRoot = entry.canonRoot
	if preferredRoot == "" {
		preferredRoot = entry.absRoot
	}
	switch {
	case entry.canonRoot != "" && evidence.IsLexicallyContained(entry.canonRoot, absCand):
		return entry.canonRoot, preferredRoot, true
	case entry.absRoot != "" && evidence.IsLexicallyContained(entry.absRoot, absCand):
		return entry.absRoot, preferredRoot, true
	default:
		return "", "", false
	}
}

func matchContainedEntry(entry rootEntry, absCand string) (matchedRoot, relDir string, ok bool) {
	matchedBase, preferredRoot, matched := matchLexicalContainment(entry, absCand)
	if !matched {
		return "", "", false
	}
	rel, err := relPathWithinRoot(matchedBase, absCand)
	if err != nil {
		return "", "", false
	}
	return preferredRoot, rel, true
}

// MatchContainedRoot finds the first configured --root entry that lexically
// contains absCand and returns its canonical root path and the normalized
// relative path from that root to absCand.
func (a *RootAllowlist) MatchContainedRoot(absCand string) (matchedRoot, relDir string, ok bool) {
	if !a.Active() {
		return "", "", false
	}
	for _, entry := range a.roots {
		if root, rel, matched := matchContainedEntry(entry, absCand); matched {
			return root, rel, true
		}
	}
	return "", "", false
}

// RootPolicy returns an evidence.RootPolicy reflecting this allowlist.
// When --root is active, Enforce is true and Roots contains a cloned slice of
// canonical root paths; otherwise Enforce is false.
func (a *RootAllowlist) RootPolicy() evidence.RootPolicy {
	if !a.Active() {
		return evidence.RootPolicy{Enforce: false}
	}
	roots := make([]string, len(a.roots))
	for i, r := range a.roots {
		roots[i] = r.canonRoot
	}
	return evidence.RootPolicy{
		Enforce: true,
		Roots:   roots,
	}
}

// ResolveAndCheck validates that candidate resides inside at least one
// configured --root directory and returns its canonical absolute path.
//
// Security properties:
//   - Rejects empty/whitespace paths with secerr.ErrValidation.
//   - Performs a pure lexical pre-check against both absRoot and canonRoot
//     before touching the filesystem, preventing out-of-root existence oracles.
//   - On canonicalization failure, walks ancestor components from the matched
//     root down to candidate; any symlink/reparse point ancestor, outside-root
//     ancestor, or non-ErrNotExist error fails closed with secerr.ErrTrustBoundary
//     referencing only candidate (never resolved host paths).
//   - Returns secerr.ErrValidation only when every existing ancestor inside the
//     matched root is a real directory contained in canonRoot and the leaf is
//     missing (os.ErrNotExist).
func (a *RootAllowlist) ResolveAndCheck(candidate string) (string, error) {
	if strings.TrimSpace(candidate) == "" {
		return "", fmt.Errorf("%w: path must not be empty or whitespace", secerr.ErrValidation)
	}
	if !a.Active() {
		return candidate, nil
	}

	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return "", trustBoundaryPathErr(candidate)
	}
	absCand = filepath.Clean(absCand)

	// Step 3: Lexical pre-check against both absRoot and canonRoot before
	// touching the filesystem (no out-of-root existence oracle).
	type matchedRoot struct {
		entry rootEntry
		base  string
	}
	var matched []matchedRoot
	for _, r := range a.roots {
		if base, _, ok := matchLexicalContainment(r, absCand); ok {
			matched = append(matched, matchedRoot{entry: r, base: base})
		}
	}
	if len(matched) == 0 {
		return "", trustBoundaryPathErr(candidate)
	}

	// Step 4: Canonicalize and verify containment.
	canonCand, err := evidence.CanonicalizePath(absCand)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", trustBoundaryPathErr(candidate)
		}
		// Walk ancestors below each matched root to ensure no symlink/reparse
		// point ancestor or outside-root escape is hiding behind ErrNotExist.
		for _, m := range matched {
			if safeMissingLeafUnderRoot(m.base, m.entry.canonRoot, absCand) {
				return "", fmt.Errorf("%w: path %q does not exist", secerr.ErrValidation, candidate)
			}
		}
		return "", trustBoundaryPathErr(candidate)
	}

	// Step 5: Verify canonical path is contained in at least one canonRoot.
	for _, r := range a.roots {
		if evidence.IsLexicallyContained(r.canonRoot, canonCand) {
			return canonCand, nil
		}
	}
	return "", trustBoundaryPathErr(candidate)
}

func trustBoundaryPathErr(candidate string) error {
	return fmt.Errorf("%w: path %q is outside configured --root allowlist", secerr.ErrTrustBoundary, candidate)
}

// safeMissingLeafUnderRoot returns true ONLY when every existing path component
// strictly beneath matchedBase (down to absCand) is a real, non-symlink,
// non-irregular directory whose deepest existing ancestor canonicalizes inside
// canonRoot, and the first non-existent component fails with os.ErrNotExist.
func safeMissingLeafUnderRoot(matchedBase, canonRoot, absCand string) bool {
	relBase, relCand := matchedBase, absCand
	if runtime.GOOS == "windows" {
		relBase = strings.ToLower(matchedBase)
		relCand = strings.ToLower(absCand)
	}
	rel, err := filepath.Rel(relBase, relCand)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}

	parts := strings.Split(rel, string(filepath.Separator))
	cur := matchedBase
	deepestExisting := matchedBase

	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, lerr := os.Lstat(cur)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				break
			}
			return false
		}
		// Reject any symlink or irregular/reparse point (including Windows NTFS junctions).
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
		if !info.IsDir() {
			return false
		}
		deepestExisting = cur
	}

	canonDeepest, err := evidence.CanonicalizePath(deepestExisting)
	if err != nil {
		return false
	}
	if !evidence.IsLexicallyContained(canonRoot, canonDeepest) {
		return false
	}
	st, err := os.Stat(canonDeepest)
	if err != nil || !st.IsDir() {
		return false
	}
	return true
}
