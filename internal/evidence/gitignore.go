package evidence

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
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
