package provider

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// ResolvedCommand is the direct executable path and optional prefix arguments
// (e.g. a JS entrypoint for `node`) resolved without any shell wrapper.
type ResolvedCommand struct {
	Path       string
	PrefixArgs []string
}

var (
	// Matches quoted or unquoted paths anchored at %dp0% or %~dp0 ending in .exe, .js, .mjs, or .cjs.
	cmdShimPathRe = regexp.MustCompile(`(?i)(?:"(%~?dp0%?[\\/][^"]+)"|(%~?dp0%?[\\/][^\s"&|<>]+))`)
)

// parseCmdShim parses a Windows npm `.cmd` shim in an OS-independent way (no
// shell execution) so it can be unit-tested on both Linux and Windows.
// Resolution order:
//  1. Native `.exe` binary referenced via `%dp0%` / `%~dp0` (e.g. Claude Code native binary).
//  2. `node` + `.js`/`.mjs`/`.cjs` entrypoint referenced via `%dp0%` / `%~dp0`.
//  3. Fail closed with ErrUnavailable on any unrecognized shim.
func parseCmdShim(
	shimDir, content string,
	fileExists func(string) bool,
	lookPath func(string) (string, error),
) (ResolvedCommand, error) {
	var exeCandidates []string
	var jsCandidates []string

	for _, match := range cmdShimPathRe.FindAllStringSubmatch(content, -1) {
		raw := match[1]
		if raw == "" {
			raw = match[2]
		}
		rel := stripDp0Prefix(raw)
		if rel == "" {
			continue
		}
		joined := joinShimRelative(shimDir, rel)
		ext := strings.ToLower(filepath.Ext(joined))
		switch ext {
		case ".exe":
			// Skip bundled node.exe check lines (IF EXIST "%dp0%\node.exe") as direct target;
			// node.exe is handled in the JS fallback below.
			if strings.EqualFold(filepath.Base(joined), "node.exe") {
				continue
			}
			exeCandidates = append(exeCandidates, joined)
		case ".js", ".mjs", ".cjs":
			jsCandidates = append(jsCandidates, joined)
		}
	}

	for _, exe := range exeCandidates {
		if fileExists(exe) {
			return ResolvedCommand{Path: exe}, nil
		}
	}

	for _, js := range jsCandidates {
		if !fileExists(js) {
			continue
		}
		bundledNode := filepath.Join(shimDir, "node.exe")
		if fileExists(bundledNode) {
			return ResolvedCommand{Path: bundledNode, PrefixArgs: []string{js}}, nil
		}
		nodePath, err := lookPath("node")
		if err != nil {
			return ResolvedCommand{}, markNonRetryable(fmt.Errorf("%w: .cmd shim references %q but node was not found on PATH: %v", ErrUnavailable, js, err))
		}
		return ResolvedCommand{Path: nodePath, PrefixArgs: []string{js}}, nil
	}

	return ResolvedCommand{}, markNonRetryable(fmt.Errorf("%w: unrecognized .cmd shim in %q (shell wrappers are forbidden)", ErrUnavailable, shimDir))
}

func stripDp0Prefix(raw string) string {
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "%dp0%"):
		raw = raw[len("%dp0%"):]
	case strings.HasPrefix(lower, "%~dp0"):
		raw = raw[len("%~dp0"):]
	default:
		return ""
	}
	raw = strings.TrimLeft(raw, `\/`)
	return raw
}

// joinShimRelative splits Windows-style backslashes and forward slashes so the
// parser produces OS-native paths cleanly on both Linux and Windows.
func joinShimRelative(shimDir, rel string) string {
	normalized := strings.ReplaceAll(rel, `\`, "/")
	parts := strings.Split(normalized, "/")
	elems := make([]string, 0, len(parts)+1)
	elems = append(elems, shimDir)
	for _, p := range parts {
		if p != "" {
			elems = append(elems, p)
		}
	}
	return filepath.Join(elems...)
}
