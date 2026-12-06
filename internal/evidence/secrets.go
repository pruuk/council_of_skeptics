// Package evidence implements Stage 1 evidence security primitives: secret
// path denylisting, binary detection, line-preserving secret redaction,
// hardened git execution, and TOCTOU/FIFO-safe path containment.
package evidence

import (
	"bytes"
	"regexp"
	"strings"
)

const binaryCheckBytes = 8192

var (
	secretExactBasenames = map[string]string{
		".env":             "basename:.env",
		"id_rsa":           "basename:id_rsa",
		"id_ed25519":       "basename:id_ed25519",
		"id_ecdsa":         "basename:id_ecdsa",
		"id_dsa":           "basename:id_dsa",
		".npmrc":           "basename:.npmrc",
		".pypirc":          "basename:.pypirc",
		".netrc":           "basename:.netrc",
		"kubeconfig":       "basename:kubeconfig",
		"secrets.yaml":     "basename:secrets.yaml",
		"secrets.yml":      "basename:secrets.yml",
		"secrets.json":     "basename:secrets.json",
		"credentials.json": "basename:credentials.json",
	}

	secretPrefixBasenames = []struct {
		prefix string
		rule   string
	}{
		{".env.", "basename:.env.*"},
		{"id_rsa.", "basename:id_rsa.*"},
		{"id_ed25519.", "basename:id_ed25519.*"},
		{"id_ecdsa.", "basename:id_ecdsa.*"},
		{"id_dsa.", "basename:id_dsa.*"},
	}

	secretSuffixBasenames = []struct {
		suffix string
		rule   string
	}{
		{".pem", "basename:*.pem"},
		{".key", "basename:*.key"},
		{".p12", "basename:*.p12"},
		{".pfx", "basename:*.pfx"},
		{".jks", "basename:*.jks"},
		{".kdbx", "basename:*.kdbx"},
		{".tfstate", "basename:*.tfstate"},
	}

	secretSubpaths = []struct {
		subpath string
		rule    string
	}{
		{".aws/credentials", "subpath:.aws/credentials"},
		{".kube/config", "subpath:.kube/config"},
		{".docker/config.json", "subpath:.docker/config.json"},
	}

	// secretGitExcludePatterns mirrors the secret denylist for git diff pathspec exclusions.
	secretGitExcludePatterns = []string{
		".env",
		".env.*",
		"*.pem",
		"*.key",
		"*.p12",
		"*.pfx",
		"*.jks",
		"*.kdbx",
		"id_rsa",
		"id_rsa.*",
		"id_ed25519",
		"id_ed25519.*",
		"id_ecdsa",
		"id_ecdsa.*",
		"id_dsa",
		"id_dsa.*",
		".npmrc",
		".pypirc",
		".netrc",
		"kubeconfig",
		"secrets.yaml",
		"secrets.yml",
		"secrets.json",
		"credentials.json",
		"*.tfstate",
		"*.tfstate.*",
		".aws/credentials",
		".kube/config",
		".docker/config.json",
	}
)

// IsSecretPath reports whether relPath matches the case-insensitive secret
// denylist and returns the matching rule identifier.
func IsSecretPath(relPath string) (bool, string) {
	norm := strings.ToLower(strings.ReplaceAll(relPath, "\\", "/"))
	rawSegs := strings.Split(norm, "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		if s == "" || s == "." {
			continue
		}
		if s == ".git" {
			return true, "segment:.git"
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return false, ""
	}

	base := segs[len(segs)-1]
	if rule, ok := secretExactBasenames[base]; ok {
		return true, rule
	}
	for _, p := range secretPrefixBasenames {
		if strings.HasPrefix(base, p.prefix) {
			return true, p.rule
		}
	}
	for _, s := range secretSuffixBasenames {
		if strings.HasSuffix(base, s.suffix) {
			return true, s.rule
		}
	}
	if strings.Contains(base, ".tfstate.") {
		return true, "basename:*.tfstate.*"
	}

	joined := strings.Join(segs, "/")
	for _, sub := range secretSubpaths {
		if joined == sub.subpath || strings.HasSuffix(joined, "/"+sub.subpath) {
			return true, sub.rule
		}
	}

	return false, ""
}

// secretGitPathspecExcludes returns case-insensitive git pathspec exclusion
// arguments matching the secret denylist.
func secretGitPathspecExcludes() []string {
	out := make([]string, 0, len(secretGitExcludePatterns))
	for _, pat := range secretGitExcludePatterns {
		out = append(out, ":(icase,exclude,glob)**/"+pat)
	}
	return out
}

// IsBinary reports whether sample appears to be binary by checking for a NUL
// byte within the first 8 KiB.
func IsBinary(sample []byte) bool {
	n := len(sample)
	if n > binaryCheckBytes {
		n = binaryCheckBytes
	}
	return bytes.IndexByte(sample[:n], 0) >= 0
}

// RedactionHit records a single secret redaction occurrence.
type RedactionHit struct {
	Rule string
	Line int
}

type redactionPattern struct {
	rule        string
	re          *regexp.Regexp
	replacement func(match []byte) []byte
}

var redactionPatterns = []redactionPattern{
	{
		rule: "pem_private_key",
		re:   regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		replacement: func(match []byte) []byte {
			newlines := bytes.Count(match, []byte{'\n'})
			var buf bytes.Buffer
			buf.Grow(len("[REDACTED:pem_private_key]") + newlines)
			buf.WriteString("[REDACTED:pem_private_key]")
			for i := 0; i < newlines; i++ {
				buf.WriteByte('\n')
			}
			return buf.Bytes()
		},
	},
	{
		rule: "aws_access_key",
		re:   regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		replacement: func(_ []byte) []byte {
			return []byte("[REDACTED:aws_access_key]")
		},
	},
	{
		rule: "github_token",
		re:   regexp.MustCompile(`\b(?:ghp_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,})\b`),
		replacement: func(_ []byte) []byte {
			return []byte("[REDACTED:github_token]")
		},
	},
	{
		rule: "bearer_token",
		re:   regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]{16,}`),
		replacement: func(_ []byte) []byte {
			return []byte("Bearer [REDACTED:bearer_token]")
		},
	},
	{
		rule: "api_key",
		re:   regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
		replacement: func(_ []byte) []byte {
			return []byte("[REDACTED:api_key]")
		},
	},
}

// RedactSecrets redacts secret patterns from content while preserving the exact
// newline count so file:line references remain accurate.
func RedactSecrets(content []byte) ([]byte, []RedactionHit) {
	if len(content) == 0 {
		return content, nil
	}

	cur := content
	var hits []RedactionHit

	for _, pat := range redactionPatterns {
		locs := pat.re.FindAllIndex(cur, -1)
		if len(locs) == 0 {
			continue
		}

		var out bytes.Buffer
		out.Grow(len(cur))
		last := 0
		for _, loc := range locs {
			line := bytes.Count(cur[:loc[0]], []byte{'\n'}) + 1
			hits = append(hits, RedactionHit{
				Rule: pat.rule,
				Line: line,
			})
			out.Write(cur[last:loc[0]])
			out.Write(pat.replacement(cur[loc[0]:loc[1]]))
			last = loc[1]
		}
		out.Write(cur[last:])
		cur = out.Bytes()
	}

	return cur, hits
}
