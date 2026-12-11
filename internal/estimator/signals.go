package estimator

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// normalizePath converts both OS-native and Windows backslash paths to clean
// forward-slash form so path matching works identically on Windows and Unix.
func normalizePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = filepath.ToSlash(p)
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = path.Clean(p)
	if p == "." {
		return ""
	}
	return p
}

// extractDiffPaths streams an entire unified/git diff reader line-by-line
// (without any 64 KiB cap) and extracts unique, normalized, unquoted file
// paths from patch headers while ignoring hunk bodies and /dev/null.
func extractDiffPaths(r io.Reader) ([]string, error) {
	br := bufio.NewReader(r)
	seen := make(map[string]struct{})
	inHunk := false

	addPath := func(raw string, stripPrefix string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if idx := strings.IndexByte(raw, '\t'); idx >= 0 {
			raw = raw[:idx]
		}
		raw = unquoteGitPath(raw)
		if raw == "" || raw == "/dev/null" {
			return
		}
		if stripPrefix != "" && strings.HasPrefix(raw, stripPrefix) {
			raw = strings.TrimPrefix(raw, stripPrefix)
		}
		norm := normalizePath(raw)
		if norm == "" || norm == "/dev/null" {
			return
		}
		seen[norm] = struct{}{}
	}

	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")

			if strings.HasPrefix(line, "diff --git ") {
				inHunk = false
				aPath, bPath := parseDiffGitHeader(strings.TrimPrefix(line, "diff --git "))
				addPath(aPath, "a/")
				addPath(bPath, "b/")
			} else if strings.HasPrefix(line, "diff --cc ") || strings.HasPrefix(line, "diff --combined ") {
				inHunk = false
			} else if strings.HasPrefix(line, "@@ ") || line == "@@" {
				inHunk = true
			} else if !inHunk {
				switch {
				case strings.HasPrefix(line, "--- "):
					addPath(strings.TrimPrefix(line, "--- "), "a/")
				case strings.HasPrefix(line, "+++ "):
					addPath(strings.TrimPrefix(line, "+++ "), "b/")
				case strings.HasPrefix(line, "rename from "):
					addPath(strings.TrimPrefix(line, "rename from "), "")
				case strings.HasPrefix(line, "rename to "):
					addPath(strings.TrimPrefix(line, "rename to "), "")
				case strings.HasPrefix(line, "copy from "):
					addPath(strings.TrimPrefix(line, "copy from "), "")
				case strings.HasPrefix(line, "copy to "):
					addPath(strings.TrimPrefix(line, "copy to "), "")
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}

	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// parseDiffGitHeader splits the remainder of a "diff --git <aPath> <bPath>"
// line, supporting git double-quoted tokens as well as unquoted paths that
// contain spaces (which git does not C-quote).
func parseDiffGitHeader(rest string) (string, string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", ""
	}
	if rest[0] == '"' {
		first, rem := nextDiffToken(rest)
		second, _ := nextDiffToken(strings.TrimSpace(rem))
		return first, second
	}
	// Unquoted git diff header: "a/<pathA> b/<pathB>" (paths may contain spaces).
	if strings.HasPrefix(rest, "a/") {
		const sep = " b/"
		// First check for the common case where pathA == pathB.
		searchFrom := 2
		for {
			idx := strings.Index(rest[searchFrom:], sep)
			if idx < 0 {
				break
			}
			splitAt := searchFrom + idx
			aRel := rest[2:splitAt]
			bRel := rest[splitAt+len(sep):]
			if aRel == bRel {
				return rest[:splitAt], rest[splitAt+1:]
			}
			searchFrom = splitAt + 1
		}
		// Fallback for unquoted renames with spaces when " b/" appears once.
		if firstIdx := strings.Index(rest, sep); firstIdx > 2 && strings.LastIndex(rest, sep) == firstIdx {
			return rest[:firstIdx], rest[firstIdx+1:]
		}
	}
	first, rem := nextDiffToken(rest)
	second, _ := nextDiffToken(strings.TrimSpace(rem))
	return first, second
}

func nextDiffToken(s string) (token string, rest string) {
	if s == "" {
		return "", ""
	}
	if s[0] == '"' {
		escaped := false
		for i := 1; i < len(s); i++ {
			if escaped {
				escaped = false
				continue
			}
			if s[i] == '\\' {
				escaped = true
				continue
			}
			if s[i] == '"' {
				return s[:i+1], s[i+1:]
			}
		}
		return s, ""
	}
	if idx := strings.IndexByte(s, ' '); idx >= 0 {
		return s[:idx], s[idx+1:]
	}
	return s, ""
}

// unquoteGitPath decodes git's C-style double-quoted path format (including
// octal UTF-8 byte escapes like \303\251). Unquoted paths are returned as-is.
func unquoteGitPath(raw string) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return raw
	}
	inner := raw[1 : len(raw)-1]
	var out bytes.Buffer
	out.Grow(len(inner))
	for i := 0; i < len(inner); i++ {
		if inner[i] != '\\' || i+1 >= len(inner) {
			out.WriteByte(inner[i])
			continue
		}
		i++
		switch inner[i] {
		case '\\', '"':
			out.WriteByte(inner[i])
		case 'a':
			out.WriteByte('\a')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'v':
			out.WriteByte('\v')
		default:
			if inner[i] >= '0' && inner[i] <= '7' && i+2 < len(inner) &&
				inner[i+1] >= '0' && inner[i+1] <= '7' &&
				inner[i+2] >= '0' && inner[i+2] <= '7' {
				val := (inner[i]-'0')*64 + (inner[i+1]-'0')*8 + (inner[i+2] - '0')
				out.WriteByte(val)
				i += 2
			} else {
				out.WriteByte(inner[i])
			}
		}
	}
	return out.String()
}

// touchesSkepticsConfig reports whether any slash-normalized extracted path
// touches .skeptics/ or skeptics.yaml (triggering Tier 1 security priority).
func touchesSkepticsConfig(paths []string) bool {
	for _, p := range paths {
		lower := strings.ToLower(p)
		if strings.Contains("/"+lower, "/.skeptics/") {
			return true
		}
		base := path.Base(lower)
		if base == "skeptics.yaml" || base == ".skeptics" {
			return true
		}
	}
	return false
}

const (
	SignalKindPath    = "path"
	SignalKindContent = "content"

	maxSignalContextRunes = 120
)

type scannedFile struct {
	relPath string
	content string
}

// matchSignal evaluates a single charter activation signal against normalized
// extracted paths and per-file scanned content chunks (already redacted by Stage 1):
//   - Signals containing "/" match case-insensitively against slash-normalized
//     extracted paths on segment boundaries (Context: "path:<relPath>").
//   - Signals without "/" match case-insensitively against normalized path
//     segments/basenames first (Context: "path:<relPath>"), then against scanned
//     content lines using a smart word-boundary regex (Context: "<relPath>:<line>: <snippet>").
func matchSignal(signal string, lowerPaths, origPaths []string, pathSegments map[string]string, files []scannedFile) (SignalMatch, bool) {
	sig := strings.TrimSpace(signal)
	if sig == "" {
		return SignalMatch{}, false
	}
	lowerSig := strings.ToLower(sig)

	if strings.Contains(lowerSig, "/") {
		needle := lowerSig
		if !strings.HasPrefix(needle, "/") {
			needle = "/" + needle
		}
		for i, lp := range lowerPaths {
			if strings.Contains("/"+lp, needle) {
				rel := lp
				if i < len(origPaths) && origPaths[i] != "" {
					rel = origPaths[i]
				}
				return SignalMatch{
					Signal:  sig,
					Kind:    SignalKindPath,
					Context: sanitizeContextSnippet("path:" + rel),
				}, true
			}
		}
		return SignalMatch{}, false
	}

	// Non-slash signal: check normalized path segments/basenames first.
	if rel, ok := pathSegments[lowerSig]; ok {
		return SignalMatch{
			Signal:  sig,
			Kind:    SignalKindPath,
			Context: sanitizeContextSnippet("path:" + rel),
		}, true
	}

	if len(files) == 0 {
		return SignalMatch{}, false
	}
	re, err := compileSmartSignalRegex(sig)
	if err != nil {
		return SignalMatch{}, false
	}
	for _, f := range files {
		if f.content == "" || !re.MatchString(f.content) {
			continue
		}
		lines := strings.Split(f.content, "\n")
		for idx, rawLine := range lines {
			line := strings.TrimRight(rawLine, "\r")
			if re.MatchString(line) {
				trimmed := strings.TrimSpace(line)
				ctx := fmt.Sprintf("%s:%d: %s", f.relPath, idx+1, trimmed)
				return SignalMatch{
					Signal:  sig,
					Kind:    SignalKindContent,
					Context: sanitizeContextSnippet(ctx),
				}, true
			}
		}
	}
	return SignalMatch{}, false
}

func isAbsLikePath(raw, norm string) bool {
	return filepath.IsAbs(raw) || strings.HasPrefix(norm, "/") || (len(norm) >= 2 && norm[1] == ':')
}

// stripRepoRootPrefix strips repoRoot from an absolute raw path when raw
// resides inside repoRoot, returning the clean repo-relative slash path.
func stripRepoRootPrefix(raw, repoRoot string) (string, bool) {
	normRaw := normalizePath(raw)
	if normRaw == "" || !isAbsLikePath(raw, normRaw) {
		return "", false
	}
	normRepo := normalizePath(repoRoot)
	if normRepo == "" {
		return "", false
	}

	// 1. Lexical prefix check when both paths are already absolute (handles
	//    synthetic cross-OS paths in tests without requiring disk existence).
	if isAbsLikePath(repoRoot, normRepo) {
		prefix := strings.TrimRight(normRepo, "/")
		if prefix != "" {
			prefixWithSlash := prefix + "/"
			isWinDrive := len(prefix) >= 2 && prefix[1] == ':'
			if isWinDrive {
				if len(normRaw) > len(prefixWithSlash) && strings.EqualFold(normRaw[:len(prefixWithSlash)], prefixWithSlash) {
					return normRaw[len(prefixWithSlash):], true
				}
			} else if strings.HasPrefix(normRaw, prefixWithSlash) && len(normRaw) > len(prefixWithSlash) {
				return normRaw[len(prefixWithSlash):], true
			}
		}
	}

	// 2. OS-resolved fallback (handles relative repoRoot like "." or symlinks).
	absRepo, errRepo := filepath.Abs(repoRoot)
	absRaw, errRaw := filepath.Abs(raw)
	if errRepo != nil || errRaw != nil {
		return "", false
	}
	if evalRepo, err := filepath.EvalSymlinks(absRepo); err == nil {
		absRepo = evalRepo
	}
	if evalRaw, err := filepath.EvalSymlinks(absRaw); err == nil {
		absRaw = evalRaw
	}
	rel, err := filepath.Rel(absRepo, absRaw)
	if err != nil {
		return "", false
	}
	normRel := normalizePath(rel)
	if normRel == "" || normRel == ".." || strings.HasPrefix(normRel, "../") || isAbsLikePath(rel, normRel) {
		return "", false
	}
	return normRel, true
}

// nonCodeSafeTargetPath sanitizes an OriginalTargets entry for non-code kinds
// (TargetSpec, TargetCopy). When repoRoot is provided and raw resides inside
// repoRoot, the repo-root prefix is stripped so legitimate in-repo relative
// segments (e.g. "quests/goblin.md", "world/harbor.md") remain matchable
// without leaking host ancestor directories. Otherwise it falls back to
// specSafeTargetPath, reducing absolute host paths outside any repo to their
// basename.
func nonCodeSafeTargetPath(raw, repoRoot string) string {
	if repoRoot != "" {
		if rel, ok := stripRepoRootPrefix(raw, repoRoot); ok {
			return specSafeTargetPath(rel)
		}
	}
	return specSafeTargetPath(raw)
}

// specSafeTargetPath sanitizes an OriginalTargets entry for non-code kinds so:
//   - absolute host paths (POSIX /... or Windows C:/... or UNC //...) reduce to
//     their basename only (preventing host ancestor directories from leaking into
//     signal_contexts or falsely activating specialists), and
//   - a leading "docs/" prefix is stripped so standard docs/plans/... layouts do
//     not falsely trigger specialists whose signals include "docs/".
func specSafeTargetPath(raw string) string {
	norm := normalizePath(raw)
	if norm == "" {
		return ""
	}
	if isAbsLikePath(raw, norm) {
		return path.Base(norm)
	}
	if strings.HasPrefix(strings.ToLower(norm), "docs/") {
		return norm[len("docs/"):]
	}
	return norm
}

func isDisallowedControlRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
}

// sanitizeContextSnippet collapses newlines, tabs, control characters (ASCII, C1,
// U+2028/U+2029, and Unicode bidi controls) into single spaces, trims surrounding
// whitespace, and truncates on UTF-8 rune boundaries to at most maxSignalContextRunes (120) runes.
func sanitizeContextSnippet(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	inSpace := true
	for _, r := range raw {
		if isDisallowedControlRune(r) || r == ' ' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	s := strings.TrimRight(b.String(), " ")
	if utf8.RuneCountInString(s) <= maxSignalContextRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimRight(string(runes[:maxSignalContextRunes-3]), " ") + "..."
}

func compileSmartSignalRegex(sig string) (*regexp.Regexp, error) {
	escaped := regexp.QuoteMeta(sig)
	var b strings.Builder
	b.WriteString("(?i)")
	if isASCIIWordByte(sig[0]) {
		b.WriteString(`\b`)
	}
	b.WriteString(escaped)
	if isASCIIWordByte(sig[len(sig)-1]) {
		b.WriteString(`\b`)
	}
	return regexp.Compile(b.String())
}

func isASCIIWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}
