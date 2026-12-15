package evidence

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// IsRelativePath reports whether rawPath is a non-empty relative path candidate
// eligible for repo-relative resolution. Empty strings, absolute paths,
// drive/volume-relative paths (e.g. Windows "C:a.md"), and rooted paths
// starting with "/" or "\" (e.g. Windows "\a.md") return false.
func IsRelativePath(rawPath string) bool {
	if rawPath == "" {
		return false
	}
	if filepath.IsAbs(rawPath) || filepath.VolumeName(rawPath) != "" {
		return false
	}
	if strings.HasPrefix(rawPath, "/") || strings.HasPrefix(rawPath, "\\") {
		return false
	}
	return true
}

// ResolveRepoRelativePath resolves rawPath against repoRoot in a mode-free
// manner shared by CLI, service, and MCP callers:
//   - If repoRoot == "" or rawPath is not relative (per IsRelativePath),
//     returns (rawPath, false).
//   - Computes repoJoined := filepath.Join(repoRoot, rawPath).
//   - If os.Lstat(repoJoined) succeeds, returns (repoJoined, false) — the
//     repo/worktree copy always wins when both exist.
//   - Else if os.Lstat(rawPath) succeeds, returns (rawPath, true) so callers
//     can emit a CWD-fallback warning.
//   - Else (missing in both), returns (repoJoined, false) so downstream
//     missing-path errors report the repo-joined path.
func ResolveRepoRelativePath(repoRoot, rawPath string) (resolved string, usedCWDFallback bool) {
	if repoRoot == "" || !IsRelativePath(rawPath) {
		return rawPath, false
	}
	repoJoined := filepath.Join(repoRoot, rawPath)
	if _, err := os.Lstat(repoJoined); err == nil {
		return repoJoined, false
	}
	if _, err := os.Lstat(rawPath); err == nil {
		return rawPath, true
	}
	return repoJoined, false
}

// FormatCWDFallbackWarning formats a single-line, strconv.Quote-sanitized
// warning noting that a relative target or rule path was not found under
// repoRoot and fell back to the current working directory.
func FormatCWDFallbackWarning(label, rawPath, repoRoot string) string {
	return fmt.Sprintf(
		"%s %s was not found under repo %s; fell back to current working directory",
		label, strconv.Quote(rawPath), strconv.Quote(repoRoot),
	)
}
