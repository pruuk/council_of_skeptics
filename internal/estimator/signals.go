package estimator

import (
	"bufio"
	"bytes"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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

// matchSignal evaluates a single charter activation signal against normalized
// extracted paths and scanned content:
//   - Signals containing "/" match case-insensitively against slash-normalized
//     extracted paths on segment boundaries.
//   - Signals without "/" match case-insensitively against BOTH normalized path
//     segments/basenames AND scanned content using a smart word-boundary regex
//     (adding \b only on leading/trailing ASCII word characters).
func matchSignal(signal string, lowerPaths []string, pathSegments map[string]struct{}, content string) bool {
	sig := strings.TrimSpace(signal)
	if sig == "" {
		return false
	}
	lowerSig := strings.ToLower(sig)

	if strings.Contains(lowerSig, "/") {
		needle := lowerSig
		if !strings.HasPrefix(needle, "/") {
			needle = "/" + needle
		}
		for _, lp := range lowerPaths {
			if strings.Contains("/"+lp, needle) {
				return true
			}
		}
		return false
	}

	// Non-slash signal: check normalized path segments/basenames first.
	if _, ok := pathSegments[lowerSig]; ok {
		return true
	}

	if content == "" {
		return false
	}
	re, err := compileSmartSignalRegex(sig)
	if err != nil {
		return false
	}
	return re.MatchString(content)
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
