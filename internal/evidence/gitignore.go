package evidence

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	// MaxExcludeGlobs is the maximum number of deduplicated exclude_globs patterns
	// permitted after merging config/repo extra_exclude_globs and per-call exclude_globs.
	MaxExcludeGlobs = 64
	// maxExcludeGlobBytes caps the byte length of any single exclude glob pattern.
	maxExcludeGlobBytes = 256
)

var builtinNonGitIgnores = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"vendor":       {},
	"dist":         {},
	"build":        {},
}

type gitignoreRule struct {
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
}

// gitignoreMatcher matches forward-slash-normalized relative paths against
// built-in non-git directory ignores and parsed .gitignore rules.
type gitignoreMatcher struct {
	rules       []gitignoreRule
	hasNegation bool
}

func newGitignoreMatcher(content []byte) *gitignoreMatcher {
	m := &gitignoreMatcher{}
	if len(content) == 0 {
		return m
	}

	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		var r gitignoreRule
		if strings.HasPrefix(line, "!") {
			r.negated = true
			line = line[1:]
			if line == "" {
				continue
			}
			m.hasNegation = true
		}

		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
			if line == "" {
				continue
			}
		}

		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			// Per gitignore semantics, a slash anywhere before the trailing slash
			// anchors the pattern to the root directory.
			r.anchored = true
		}

		if line == "" {
			continue
		}
		r.pattern = line
		m.rules = append(m.rules, r)
	}

	return m
}

// isBuiltinIgnored reports whether any path segment matches built-in non-git ignores.
func isBuiltinIgnored(relSlash string) bool {
	for _, seg := range strings.Split(relSlash, "/") {
		if _, ok := builtinNonGitIgnores[seg]; ok {
			return true
		}
	}
	return false
}

// Match reports whether relPath (forward-slash normalized relative to repo root)
// should be ignored.
func (m *gitignoreMatcher) Match(relPath string, isDir bool) bool {
	rel := normalizeSlashPath(relPath)
	if rel == "" || rel == "." {
		return false
	}
	if isBuiltinIgnored(rel) {
		return true
	}

	ignored := false
	for _, r := range m.rules {
		if matchGitignoreRule(r, rel, isDir) {
			ignored = !r.negated
		}
	}
	return ignored
}

// CanPruneDir reports whether a directory can safely be skipped during WalkDir
// without missing negated child files.
func (m *gitignoreMatcher) CanPruneDir(relPath string) bool {
	rel := normalizeSlashPath(relPath)
	if rel == "" || rel == "." {
		return false
	}
	if isBuiltinIgnored(rel) {
		return true
	}
	if m.hasNegation {
		return false
	}
	return m.Match(rel, true)
}

func matchGitignoreRule(r gitignoreRule, rel string, isDir bool) bool {
	// If dirOnly, the rule matches a directory itself, or any ancestor directory
	// of a file/subdir (for non-negated rules).
	if r.dirOnly {
		if isDir && matchSinglePattern(r, rel) {
			return true
		}
		if !r.negated {
			return matchAnyParentDir(r, rel)
		}
		return false
	}

	if matchSinglePattern(r, rel) {
		return true
	}
	if !r.negated {
		return matchAnyParentDir(r, rel)
	}
	return false
}

func matchAnyParentDir(r gitignoreRule, rel string) bool {
	dir := path.Dir(rel)
	for dir != "." && dir != "/" && dir != "" {
		if matchSinglePattern(r, dir) {
			return true
		}
		next := path.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	return false
}

func matchSinglePattern(r gitignoreRule, candidate string) bool {
	if r.anchored {
		ok, err := doublestar.Match(r.pattern, candidate)
		return err == nil && ok
	}
	// Unanchored pattern without '/': match against basename or at any depth.
	if ok, err := doublestar.Match(r.pattern, path.Base(candidate)); err == nil && ok {
		return true
	}
	ok, err := doublestar.Match("**/"+r.pattern, candidate)
	return err == nil && ok
}

// ValidateExcludeGlobs validates, normalizes, and deduplicates portable exclude
// glob patterns shared across config/repo extra_exclude_globs and per-call
// exclude_globs. It rejects empty/whitespace patterns, NUL/control characters,
// leading '-' or ':' or '/', Windows backslashes, '.' or '..' or empty interior
// path segments, '{...}' brace alternation, patterns exceeding 256 bytes, invalid
// doublestar syntax, and more than 64 unique patterns. A single trailing '/' is
// normalized to '/**'.
func ValidateExcludeGlobs(globs []string) ([]string, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(globs))
	seen := make(map[string]struct{}, len(globs))

	for i, raw := range globs {
		if len(raw) > maxExcludeGlobBytes {
			return nil, fmt.Errorf("%w: exclude_globs[%d] exceeds maximum length of %d bytes", secerr.ErrValidation, i, maxExcludeGlobBytes)
		}
		for _, r := range raw {
			if r == 0 || r < 0x20 || r == 0x7f || unicode.IsControl(r) {
				return nil, fmt.Errorf("%w: exclude_globs[%d] contains forbidden control character", secerr.ErrValidation, i)
			}
		}
		pat := strings.TrimSpace(raw)
		if pat == "" {
			return nil, fmt.Errorf("%w: exclude_globs[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
		if strings.HasPrefix(pat, "-") {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not start with '-'", secerr.ErrValidation, i, raw)
		}
		if strings.HasPrefix(pat, ":") {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not start with ':'", secerr.ErrValidation, i, raw)
		}
		if strings.HasPrefix(pat, "/") {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not start with '/'", secerr.ErrValidation, i, raw)
		}
		if strings.Contains(pat, "\\") {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q must use forward slashes (backslashes are not allowed)", secerr.ErrValidation, i, raw)
		}
		if strings.ContainsAny(pat, "{}") {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not contain brace alternation '{...}'", secerr.ErrValidation, i, raw)
		}
		pat = normalizeTrailingSlashGlob(pat)
		if pat == "" {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q is invalid", secerr.ErrValidation, i, raw)
		}
		for _, seg := range strings.Split(pat, "/") {
			switch seg {
			case "..":
				return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not contain '..' path traversal", secerr.ErrValidation, i, raw)
			case ".":
				return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not contain '.' path segment", secerr.ErrValidation, i, raw)
			case "":
				return nil, fmt.Errorf("%w: exclude_globs[%d] %q must not contain empty path segment", secerr.ErrValidation, i, raw)
			}
		}
		if !doublestar.ValidatePattern(pat) {
			return nil, fmt.Errorf("%w: exclude_globs[%d] %q is not a valid glob pattern", secerr.ErrValidation, i, raw)
		}
		if _, dup := seen[pat]; dup {
			continue
		}
		if len(out) >= MaxExcludeGlobs {
			return nil, fmt.Errorf("%w: exclude_globs exceeds maximum of %d unique patterns", secerr.ErrValidation, MaxExcludeGlobs)
		}
		seen[pat] = struct{}{}
		out = append(out, pat)
	}
	return out, nil
}

// MergeExcludeGlobs merges config/repo globs with per-call globs, deduplicates
// them preserving order, and validates all patterns and the post-merge 64-pattern cap.
func MergeExcludeGlobs(configGlobs, callGlobs []string) ([]string, error) {
	if len(configGlobs) == 0 && len(callGlobs) == 0 {
		return nil, nil
	}
	combined := make([]string, 0, len(configGlobs)+len(callGlobs))
	combined = append(combined, configGlobs...)
	combined = append(combined, callGlobs...)
	return ValidateExcludeGlobs(combined)
}

// excludeGlobsToGitPathspecs converts validated portable globs into git pathspec
// exclusion arguments placed strictly after "-- .". Bare filename globs (no '/')
// match at any depth via ":(exclude,glob)**/<pat>" to match doublestar semantics.
func excludeGlobsToGitPathspecs(validated []string) []string {
	if len(validated) == 0 {
		return nil
	}
	out := make([]string, 0, len(validated))
	for _, pat := range validated {
		if !strings.Contains(pat, "/") {
			out = append(out, ":(exclude,glob)**/"+pat)
		} else {
			out = append(out, ":(exclude,glob)"+pat)
		}
	}
	return out
}

// normalizeTrailingSlashGlob strips a single trailing '/' from a directory glob
// ("dir/") and appends "/**" ("dir/**"). Returns "" if pat is "/".
func normalizeTrailingSlashGlob(pat string) string {
	if !strings.HasSuffix(pat, "/") {
		return pat
	}
	trimmed := strings.TrimSuffix(pat, "/")
	if trimmed == "" {
		return ""
	}
	return trimmed + "/**"
}

// matchExtraExcludeGlobs reports whether relSlash matches any glob in globs.
func matchExtraExcludeGlobs(relSlash string, globs []string) (bool, string) {
	rel := normalizeSlashPath(relSlash)
	base := path.Base(rel)
	for _, raw := range globs {
		pat := strings.TrimSpace(filepath.ToSlash(raw))
		if pat == "" {
			continue
		}
		pat = strings.TrimPrefix(pat, "/")
		pat = normalizeTrailingSlashGlob(pat)
		if pat == "" {
			continue
		}
		if !strings.Contains(pat, "/") {
			if ok, err := doublestar.Match(pat, base); err == nil && ok {
				return true, raw
			}
			if ok, err := doublestar.Match("**/"+pat, rel); err == nil && ok {
				return true, raw
			}
			continue
		}
		if ok, err := doublestar.Match(pat, rel); err == nil && ok {
			return true, raw
		}
	}
	return false, ""
}

func normalizeSlashPath(p string) string {
	s := filepath.ToSlash(p)
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSuffix(s, "/")
	return s
}
