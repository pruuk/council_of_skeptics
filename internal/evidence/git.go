package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	maxGitConfigBytes   = 1 << 20  // 1 MiB cap for .git/config and gitfile reads
	maxGitStderrBytes   = 64 << 10 // 64 KiB cap for stderr capture
	maxGitListFileBytes = 32 << 20 // 32 MiB cap for ls-files output
)

var allowedGitEnvKeys = map[string]struct{}{
	"PATH":        {},
	"SYSTEMROOT":  {},
	"TEMP":        {},
	"TMP":         {},
	"HOME":        {},
	"USERPROFILE": {},
}

var (
	errGitDirOutsideRoots    = fmt.Errorf("%w: linked worktree gitdir is outside allowed roots; include the parent repository root in --root", secerr.ErrTrustBoundary)
	errCommonDirOutsideRoots = fmt.Errorf("%w: linked worktree commondir is outside allowed roots; include the parent repository root in --root", secerr.ErrTrustBoundary)
)

// gitLayout holds the validated, immutable git directory layout resolved once
// per safeGitRunner/repo for the duration of a single Stage call.
type gitLayout struct {
	canonRoot string
	gitDir    string
	commonDir string
	safeDirs  []string
}

// safeGitRunner executes hardened git subcommands (diff and ls-files) after
// pre-scanning git configuration files for executable or remote-fetch
// directives. A fresh runner is constructed per Stage call so layouts are
// reused across Diff and ListFiles within one request without cross-request
// caching.
type safeGitRunner struct {
	gitBinary string
	policy    RootPolicy

	resolved     bool
	resolvedRepo string
	layout       gitLayout
}

func newSafeGitRunner(policy RootPolicy) *safeGitRunner {
	return &safeGitRunner{
		gitBinary: "git",
		policy:    policy,
	}
}

// canonicalRepoRoot validates and canonicalizes repoRoot and verifies that
// .git exists directly inside repoRoot.
func canonicalRepoRoot(repoRoot string) (string, error) {
	if repoRoot == "" {
		return "", fmt.Errorf("%w: empty repo root", secerr.ErrValidation)
	}
	canonRoot, err := CanonicalizePath(repoRoot)
	if err != nil {
		return "", fmt.Errorf("%w: canonicalize repo root %q: %v", secerr.ErrValidation, repoRoot, err)
	}
	gitPath := filepath.Join(canonRoot, ".git")
	if _, err := os.Lstat(gitPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %q is not a git repository root (missing direct .git)", secerr.ErrValidation, repoRoot)
		}
		return "", fmt.Errorf("%w: inspect .git in %q: %v", secerr.ErrTrustBoundary, repoRoot, err)
	}
	return canonRoot, nil
}

func isWithinAnyRoot(candAbs string, canonRoots []string) bool {
	for _, root := range canonRoots {
		if IsLexicallyContained(root, candAbs) {
			return true
		}
	}
	return false
}

func sameCanonicalPath(a, b string) bool {
	return IsLexicallyContained(a, b) && IsLexicallyContained(b, a)
}

// resolveAndScanGitLayout validates the .git entry (plain directory, contained
// symlink, Case A contained gitfile, or Case B linked git worktree) against
// policy, enforces worktree invariants, scans all 4 config files (config and
// config.worktree in gitDir and commonDir), and returns the immutable gitLayout.
func resolveAndScanGitLayout(repoRoot string, policy RootPolicy) (gitLayout, error) {
	var canonRoots, absRoots []string
	if policy.Enforce {
		if len(policy.Roots) == 0 {
			return gitLayout{}, fmt.Errorf("%w: root policy enforces containment with no allowed roots", secerr.ErrTrustBoundary)
		}
		canonRoots = make([]string, 0, len(policy.Roots))
		absRoots = make([]string, 0, len(policy.Roots))
		for _, r := range policy.Roots {
			// Retain cleaned absRoots alongside canonRoots so lexical pre-checks
			// accept Windows 8.3 short-path spellings (e.g. CALABE~1 vs Calabe Davis)
			// before post-canonicalization containment against canonRoots runs.
			ar, err := filepath.Abs(r)
			if err != nil {
				return gitLayout{}, fmt.Errorf("%w: resolve allowed root %q: %v", secerr.ErrTrustBoundary, r, err)
			}
			cr, err := CanonicalizePath(r)
			if err != nil {
				return gitLayout{}, fmt.Errorf("%w: canonicalize allowed root %q: %v", secerr.ErrTrustBoundary, r, err)
			}
			absRoots = append(absRoots, filepath.Clean(ar))
			canonRoots = append(canonRoots, cr)
		}
	}

	canonRoot, err := canonicalRepoRoot(repoRoot)
	if err != nil {
		return gitLayout{}, err
	}

	gitEntry := filepath.Join(canonRoot, ".git")
	info, err := os.Lstat(gitEntry)
	if err != nil {
		return gitLayout{}, fmt.Errorf("%w: lstat %q: %v", secerr.ErrTrustBoundary, gitEntry, err)
	}

	var gitDir, commonDir string
	switch {
	case isSymlinkOrReparse(info.Mode()):
		resolved, err := CheckContainedPath(canonRoot, gitEntry)
		if err != nil {
			return gitLayout{}, fmt.Errorf("%w: .git symlink escapes repo root: %v", secerr.ErrTrustBoundary, err)
		}
		targetInfo, err := os.Stat(resolved)
		if err != nil || !targetInfo.IsDir() {
			return gitLayout{}, fmt.Errorf("%w: .git symlink target is invalid", secerr.ErrTrustBoundary)
		}
		gitDir = resolved
		commonDir, err = resolveContainedCommonDir(canonRoot, gitDir)
		if err != nil {
			return gitLayout{}, err
		}

	case info.IsDir():
		gitDir = gitEntry
		commonDir, err = resolveContainedCommonDir(canonRoot, gitDir)
		if err != nil {
			return gitLayout{}, err
		}

	case info.Mode().IsRegular():
		data, err := ReadStandaloneFile(gitEntry, maxGitConfigBytes)
		if err != nil {
			return gitLayout{}, fmt.Errorf("%w: read .git gitfile: %v", secerr.ErrTrustBoundary, err)
		}
		rawTarget, ok := parseGitFileDir(string(data))
		if !ok {
			return gitLayout{}, fmt.Errorf("%w: invalid .git gitfile format", secerr.ErrTrustBoundary)
		}
		candidate := filepath.FromSlash(rawTarget)
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(canonRoot, candidate)
		}
		candidate = filepath.Clean(candidate)

		if IsLexicallyContained(canonRoot, candidate) {
			// Case A: gitdir inside canonRoot.
			resolved, err := CheckContainedPath(canonRoot, candidate)
			if err != nil {
				return gitLayout{}, fmt.Errorf("%w: .git gitdir escapes repo root: %v", secerr.ErrTrustBoundary, err)
			}
			targetInfo, err := os.Stat(resolved)
			if err != nil || !targetInfo.IsDir() {
				return gitLayout{}, fmt.Errorf("%w: .git gitdir is not a directory", secerr.ErrTrustBoundary)
			}
			gitDir = resolved
			commonDir, err = resolveContainedCommonDir(canonRoot, gitDir)
			if err != nil {
				return gitLayout{}, err
			}
		} else {
			// Case B: linked git worktree outside canonRoot (strict allowlist-first order).
			gitDir, commonDir, err = resolveLinkedWorktree(canonRoot, candidate, policy.Enforce, canonRoots, absRoots)
			if err != nil {
				return gitLayout{}, err
			}
		}

	default:
		return gitLayout{}, fmt.Errorf("%w: unsupported .git file mode %s", secerr.ErrTrustBoundary, info.Mode())
	}

	// Scan all 4 config files (gitDir + commonDir; config + config.worktree)
	// and aggregate all forbidden-directive violations into one bounded error.
	type cfgTarget struct {
		ownerDir string
		path     string
		label    string
	}
	hasSeparateCommon := commonDir != "" && !sameCanonicalPath(commonDir, gitDir)
	targets := []cfgTarget{
		{ownerDir: gitDir, path: filepath.Join(gitDir, "config"), label: "config"},
		{ownerDir: gitDir, path: filepath.Join(gitDir, "config.worktree"), label: "config.worktree"},
	}
	if hasSeparateCommon {
		targets[0].label = "worktree config"
		targets[1].label = "worktree config.worktree"
		targets = append(targets,
			cfgTarget{ownerDir: commonDir, path: filepath.Join(commonDir, "config"), label: "common config"},
			cfgTarget{ownerDir: commonDir, path: filepath.Join(commonDir, "config.worktree"), label: "common config.worktree"},
		)
	}

	var violations []string
	for _, tgt := range targets {
		v, err := scanGitConfigFile(tgt.ownerDir, tgt.path, tgt.label)
		if err != nil {
			return gitLayout{}, err
		}
		violations = append(violations, v...)
	}
	if len(violations) > 0 {
		return gitLayout{}, secerr.FormatTrustBoundaryViolations(
			"forbidden git config directive(s)",
			violations,
			"remove or comment these directives in git config, or review from a clean clone without them",
		)
	}

	safeDirs := []string{canonRoot}
	if commonDir != "" {
		safeDirs = append(safeDirs, gitDir, commonDir)
	}
	return gitLayout{
		canonRoot: canonRoot,
		gitDir:    gitDir,
		commonDir: commonDir,
		safeDirs:  safeDirs,
	}, nil
}

// resolveContainedCommonDir probes <gitDir>/commondir for plain .git/ dirs,
// .git symlinks, and Case A gitfiles. If present, commondir must be a regular
// file inside gitDir whose target resolves inside canonRoot.
func resolveContainedCommonDir(canonRoot, gitDir string) (string, error) {
	commonDirFile := filepath.Join(gitDir, "commondir")
	info, err := os.Lstat(commonDirFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("%w: inspect commondir: %v", secerr.ErrTrustBoundary, err)
	}
	if isSymlinkOrReparse(info.Mode()) || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: commondir must be a regular file", secerr.ErrTrustBoundary)
	}
	if _, err := CheckContainedPath(gitDir, commonDirFile); err != nil {
		return "", fmt.Errorf("%w: commondir file escapes gitdir: %v", secerr.ErrTrustBoundary, err)
	}
	rawCommon, err := ReadStandaloneFile(commonDirFile, maxGitConfigBytes)
	if err != nil {
		return "", fmt.Errorf("%w: read commondir: %v", secerr.ErrTrustBoundary, err)
	}
	commonTarget := strings.TrimSpace(string(rawCommon))
	if commonTarget == "" {
		return "", fmt.Errorf("%w: empty commondir file", secerr.ErrTrustBoundary)
	}
	commonCandidate := filepath.FromSlash(commonTarget)
	if !filepath.IsAbs(commonCandidate) {
		commonCandidate = filepath.Join(gitDir, commonCandidate)
	}
	resolvedCommon, err := CheckContainedPath(canonRoot, commonCandidate)
	if err != nil {
		return "", fmt.Errorf("%w: commondir escapes repo root: %v", secerr.ErrTrustBoundary, err)
	}
	commonInfo, err := os.Stat(resolvedCommon)
	if err != nil || !commonInfo.IsDir() {
		return "", fmt.Errorf("%w: commondir target is not a directory", secerr.ErrTrustBoundary)
	}
	return resolvedCommon, nil
}

// resolveLinkedWorktree validates a Case B linked git worktree in strict
// allowlist-first order to prevent out-of-root existence oracles and cross-repo
// worktree borrowing.
func resolveLinkedWorktree(canonRoot, candidate string, enforce bool, canonRoots, absRoots []string) (string, string, error) {
	// 1. Allowlist check on gitDir BEFORE any filesystem stat/canonicalization.
	if enforce && !isWithinAnyRoot(candidate, canonRoots) && !isWithinAnyRoot(candidate, absRoots) {
		return "", "", errGitDirOutsideRoots
	}
	resolvedGitDir, err := CanonicalizePath(candidate)
	if err != nil {
		if enforce {
			return "", "", errGitDirOutsideRoots
		}
		return "", "", fmt.Errorf("%w: resolve linked worktree gitdir: %v", secerr.ErrTrustBoundary, err)
	}
	if enforce && !isWithinAnyRoot(resolvedGitDir, canonRoots) {
		return "", "", errGitDirOutsideRoots
	}
	gitDirInfo, err := os.Stat(resolvedGitDir)
	if err != nil || !gitDirInfo.IsDir() {
		return "", "", fmt.Errorf("%w: linked worktree gitdir is not a directory", secerr.ErrTrustBoundary)
	}

	// 2. Read <gitDir>/commondir (regular file inside gitDir) and allowlist-check commonDir.
	commonDirFile := filepath.Join(resolvedGitDir, "commondir")
	cdInfo, err := os.Lstat(commonDirFile)
	if err != nil {
		return "", "", fmt.Errorf("%w: linked worktree missing commondir file: %v", secerr.ErrTrustBoundary, err)
	}
	if isSymlinkOrReparse(cdInfo.Mode()) || !cdInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: linked worktree commondir must be a regular file", secerr.ErrTrustBoundary)
	}
	if _, err := CheckContainedPath(resolvedGitDir, commonDirFile); err != nil {
		return "", "", fmt.Errorf("%w: linked worktree commondir escapes gitdir: %v", secerr.ErrTrustBoundary, err)
	}
	rawCommonBytes, err := ReadStandaloneFile(commonDirFile, maxGitConfigBytes)
	if err != nil {
		return "", "", fmt.Errorf("%w: read linked worktree commondir: %v", secerr.ErrTrustBoundary, err)
	}
	rawCommon := strings.TrimSpace(string(rawCommonBytes))
	if rawCommon == "" {
		return "", "", fmt.Errorf("%w: empty linked worktree commondir file", secerr.ErrTrustBoundary)
	}
	commonCandidate := filepath.FromSlash(rawCommon)
	if !filepath.IsAbs(commonCandidate) {
		commonCandidate = filepath.Join(resolvedGitDir, commonCandidate)
	}
	commonCandidate = filepath.Clean(commonCandidate)

	if enforce && !isWithinAnyRoot(commonCandidate, canonRoots) && !isWithinAnyRoot(commonCandidate, absRoots) {
		return "", "", errCommonDirOutsideRoots
	}
	resolvedCommonDir, err := CanonicalizePath(commonCandidate)
	if err != nil {
		if enforce {
			return "", "", errCommonDirOutsideRoots
		}
		return "", "", fmt.Errorf("%w: resolve linked worktree commondir: %v", secerr.ErrTrustBoundary, err)
	}
	if enforce && !isWithinAnyRoot(resolvedCommonDir, canonRoots) {
		return "", "", errCommonDirOutsideRoots
	}
	commonInfo, err := os.Stat(resolvedCommonDir)
	if err != nil || !commonInfo.IsDir() {
		return "", "", fmt.Errorf("%w: linked worktree commondir is not a directory", secerr.ErrTrustBoundary)
	}

	// 3. Exact parent invariant: filepath.Dir(gitDir) == <commonDir>/worktrees.
	gitDirParent, err := CanonicalizePath(filepath.Dir(resolvedGitDir))
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve worktrees parent directory: %v", secerr.ErrTrustBoundary, err)
	}
	expectedWorktreesDir, err := CanonicalizePath(filepath.Join(resolvedCommonDir, "worktrees"))
	if err != nil || !sameCanonicalPath(gitDirParent, expectedWorktreesDir) {
		return "", "", fmt.Errorf("%w: linked worktree gitdir must reside directly under <commondir>/worktrees", secerr.ErrTrustBoundary)
	}

	// 4. Back-link invariant: <gitDir>/gitdir must resolve to <canonRoot>/.git.
	backLinkFile := filepath.Join(resolvedGitDir, "gitdir")
	blInfo, err := os.Lstat(backLinkFile)
	if err != nil {
		return "", "", fmt.Errorf("%w: linked worktree gitdir back-link missing (run git worktree repair): %v", secerr.ErrTrustBoundary, err)
	}
	if isSymlinkOrReparse(blInfo.Mode()) || !blInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: linked worktree gitdir back-link must be a regular file", secerr.ErrTrustBoundary)
	}
	if _, err := CheckContainedPath(resolvedGitDir, backLinkFile); err != nil {
		return "", "", fmt.Errorf("%w: linked worktree gitdir back-link escapes gitdir: %v", secerr.ErrTrustBoundary, err)
	}
	rawBackLinkBytes, err := ReadStandaloneFile(backLinkFile, maxGitConfigBytes)
	if err != nil {
		return "", "", fmt.Errorf("%w: read linked worktree gitdir back-link: %v", secerr.ErrTrustBoundary, err)
	}
	rawBackLink := strings.TrimSpace(string(rawBackLinkBytes))
	if rawBackLink == "" {
		return "", "", fmt.Errorf("%w: empty linked worktree gitdir back-link (run git worktree repair)", secerr.ErrTrustBoundary)
	}
	backLinkCandidate := filepath.FromSlash(rawBackLink)
	if !filepath.IsAbs(backLinkCandidate) {
		backLinkCandidate = filepath.Join(resolvedGitDir, backLinkCandidate)
	}
	resolvedBackLink, err := CanonicalizePath(backLinkCandidate)
	if err != nil {
		return "", "", fmt.Errorf("%w: linked worktree gitdir back-link does not resolve to this worktree (run git worktree repair)", secerr.ErrTrustBoundary)
	}
	expectedDotGit, err := CanonicalizePath(filepath.Join(canonRoot, ".git"))
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve worktree .git file: %v", secerr.ErrTrustBoundary, err)
	}
	if !sameCanonicalPath(resolvedBackLink, expectedDotGit) {
		return "", "", fmt.Errorf("%w: linked worktree gitdir back-link mismatch (run git worktree repair)", secerr.ErrTrustBoundary)
	}

	// 5. Common git dir structure: HEAD regular file + objects directory.
	headPath := filepath.Join(resolvedCommonDir, "HEAD")
	headInfo, err := os.Lstat(headPath)
	if err != nil {
		return "", "", fmt.Errorf("%w: linked worktree commondir missing HEAD: %v", secerr.ErrTrustBoundary, err)
	}
	if isSymlinkOrReparse(headInfo.Mode()) || !headInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: linked worktree commondir HEAD must be a regular file", secerr.ErrTrustBoundary)
	}
	if _, err := CheckContainedPath(resolvedCommonDir, headPath); err != nil {
		return "", "", fmt.Errorf("%w: linked worktree commondir HEAD escapes commondir: %v", secerr.ErrTrustBoundary, err)
	}

	objectsPath := filepath.Join(resolvedCommonDir, "objects")
	objInfo, err := os.Lstat(objectsPath)
	if err != nil {
		return "", "", fmt.Errorf("%w: linked worktree commondir missing objects directory: %v", secerr.ErrTrustBoundary, err)
	}
	if isSymlinkOrReparse(objInfo.Mode()) || !objInfo.IsDir() {
		return "", "", fmt.Errorf("%w: linked worktree commondir objects must be a directory", secerr.ErrTrustBoundary)
	}
	if _, err := CheckContainedPath(resolvedCommonDir, objectsPath); err != nil {
		return "", "", fmt.Errorf("%w: linked worktree commondir objects escapes commondir: %v", secerr.ErrTrustBoundary, err)
	}

	return resolvedGitDir, resolvedCommonDir, nil
}

func parseGitFileDir(content string) (string, bool) {
	line := strings.TrimSpace(content)
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	const prefix = "gitdir:"
	if len(line) < len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return "", false
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return "", false
	}
	return target, true
}

func scanGitConfigFile(ownerDir, cfgPath, label string) ([]string, error) {
	info, err := os.Lstat(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: inspect git config %s: %v", secerr.ErrTrustBoundary, label, err)
	}
	if isSymlinkOrReparse(info.Mode()) {
		return nil, fmt.Errorf("%w: git config %s must not be a symlink", secerr.ErrTrustBoundary, label)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: git config %s must be a regular file", secerr.ErrTrustBoundary, label)
	}
	resolved, err := CheckContainedPath(ownerDir, cfgPath)
	if err != nil {
		return nil, fmt.Errorf("%w: git config %s escapes owning git dir: %v", secerr.ErrTrustBoundary, label, err)
	}
	data, err := ReadStandaloneFile(resolved, maxGitConfigBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: read git config %s: %v", secerr.ErrTrustBoundary, label, err)
	}
	return collectGitConfigViolations(data, label)
}

// collectGitConfigViolations parses git INI config case-insensitively and
// returns all forbidden directive violations (by key class + sanitized file
// basename only, never echoing raw config values or subsection strings).
func collectGitConfigViolations(data []byte, label string) ([]string, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var currentSection string
	var continued strings.Builder
	var violations []string

	for _, rawLine := range lines {
		line := rawLine
		if continued.Len() > 0 {
			continued.WriteString(line)
			line = continued.String()
			continued.Reset()
		}

		// Handle trailing backslash line continuation (outside comments).
		trimmedRight := strings.TrimRight(line, " \t")
		if strings.HasSuffix(trimmedRight, `\`) && !strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.HasPrefix(strings.TrimSpace(line), ";") {
			continued.WriteString(strings.TrimSuffix(trimmedRight, `\`))
			continue
		}

		s := strings.TrimSpace(stripGitConfigComment(line))
		if s == "" {
			continue
		}

		// Section header: [section] or [section "sub"] or [section.sub]
		if strings.HasPrefix(s, "[") {
			endIdx := findSectionHeaderEnd(s)
			if endIdx < 0 {
				return nil, fmt.Errorf("%w: malformed git config section header in %s", secerr.ErrTrustBoundary, label)
			}
			header := strings.TrimSpace(s[1:endIdx])
			secName := extractGitSectionName(header)
			currentSection = strings.ToLower(secName)
			switch currentSection {
			case "include":
				violations = append(violations, "[include] in "+label)
			case "includeif":
				violations = append(violations, "[includeIf] in "+label)
			}
			rest := strings.TrimSpace(s[endIdx+1:])
			if rest == "" {
				continue
			}
			s = rest
		}

		key := extractGitKeyName(s)
		if key == "" {
			continue
		}
		if v := checkForbiddenGitDirective(currentSection, key, label); v != "" {
			violations = append(violations, v)
		}
	}

	if continued.Len() > 0 {
		s := strings.TrimSpace(stripGitConfigComment(continued.String()))
		if key := extractGitKeyName(s); key != "" {
			if v := checkForbiddenGitDirective(currentSection, key, label); v != "" {
				violations = append(violations, v)
			}
		}
	}

	return violations, nil
}

func stripGitConfigComment(line string) string {
	inQuotes := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuotes {
			escaped = true
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && (c == '#' || c == ';') {
			return line[:i]
		}
	}
	return line
}

func findSectionHeaderEnd(s string) int {
	inQuotes := false
	escaped := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuotes {
			escaped = true
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && c == ']' {
			return i
		}
	}
	return -1
}

func extractGitSectionName(header string) string {
	for i := 0; i < len(header); i++ {
		c := header[i]
		if c == ' ' || c == '\t' || c == '"' || c == '.' {
			return header[:i]
		}
	}
	return header
}

func extractGitKeyName(line string) string {
	if idx := strings.IndexByte(line, '='); idx >= 0 {
		return strings.ToLower(strings.TrimSpace(line[:idx]))
	}
	return strings.ToLower(strings.TrimSpace(line))
}

func checkForbiddenGitDirective(section, key, label string) string {
	switch section {
	case "filter":
		if key == "clean" || key == "smudge" || key == "process" {
			return fmt.Sprintf("filter.*.%s in %s", key, label)
		}
	case "remote":
		if key == "promisor" {
			return "remote.*.promisor in " + label
		}
	case "extensions":
		if key == "partialclone" {
			return "extensions.partialClone in " + label
		}
	case "core":
		switch key {
		case "sshcommand":
			return "core.sshCommand in " + label
		case "gitproxy":
			return "core.gitProxy in " + label
		case "askpass":
			return "core.askPass in " + label
		case "fsmonitor":
			return "core.fsmonitor in " + label
		case "worktree":
			return "core.worktree in " + label
		}
	case "credential":
		if key == "helper" {
			return "credential.helper in " + label
		}
	case "diff":
		switch key {
		case "external":
			return "diff.external in " + label
		case "command":
			return "diff.*.command in " + label
		case "textconv":
			return "diff.*.textconv in " + label
		}
	}
	return ""
}

// buildSafeGitEnv constructs a minimal allowlisted environment stripping all
// inherited GIT_* variables and pinning hardened git env vars.
func buildSafeGitEnv(parentDir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		lookup := k
		if runtime.GOOS == "windows" {
			lookup = strings.ToUpper(k)
		}
		if _, allowed := allowedGitEnvKeys[lookup]; allowed {
			env = append(env, kv)
		}
	}
	env = append(env,
		"GIT_ALLOW_PROTOCOL=",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CEILING_DIRECTORIES="+parentDir,
	)
	return env
}

func (r *safeGitRunner) resolveLayout(repoRoot string) (gitLayout, error) {
	canonRoot, err := canonicalRepoRoot(repoRoot)
	if err != nil {
		return gitLayout{}, err
	}
	if r.resolved && r.resolvedRepo == canonRoot {
		return r.layout, nil
	}
	layout, err := resolveAndScanGitLayout(canonRoot, r.policy)
	if err != nil {
		return gitLayout{}, err
	}
	r.resolved = true
	r.resolvedRepo = canonRoot
	r.layout = layout
	return layout, nil
}

// newCmd validates the repo root (once per runner/repo), pre-scans git config,
// and constructs a hardened git exec.Cmd pinned to the validated gitLayout.
func (r *safeGitRunner) newCmd(ctx context.Context, repoRoot string, args ...string) (*exec.Cmd, error) {
	layout, err := r.resolveLayout(repoRoot)
	if err != nil {
		return nil, err
	}

	baseArgs := []string{
		"--git-dir=" + filepath.ToSlash(layout.gitDir),
		"--work-tree=" + filepath.ToSlash(layout.canonRoot),
		"--no-pager",
	}
	for _, dir := range layout.safeDirs {
		baseArgs = append(baseArgs, "-c", "safe.directory="+filepath.ToSlash(dir))
	}
	baseArgs = append(baseArgs,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "diff.external=",
	)
	fullArgs := append(baseArgs, args...)

	cmd := exec.CommandContext(ctx, r.gitBinary, fullArgs...)
	cmd.Dir = layout.canonRoot
	cmd.Env = buildSafeGitEnv(filepath.Dir(layout.canonRoot))
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// validateDiffRef rejects empty refs, leading '-', whitespace, and control
// characters to prevent option injection.
func validateDiffRef(ref string) error {
	if ref == "" {
		return fmt.Errorf("%w: git diff ref must not be empty", secerr.ErrValidation)
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("%w: git diff ref %q must not start with '-'", secerr.ErrValidation, ref)
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: git diff ref %q contains forbidden whitespace or control character", secerr.ErrValidation, ref)
		}
	}
	return nil
}

func buildDiffBaseArgs(spec string, quiet bool) ([]string, error) {
	var args []string
	if quiet {
		switch spec {
		case "staged":
			args = []string{"diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv"}
		case "working":
			args = []string{"diff", "--quiet", "--no-ext-diff", "--no-textconv"}
		default:
			if err := validateDiffRef(spec); err != nil {
				return nil, err
			}
			args = []string{"diff", "--quiet", "--no-ext-diff", "--no-textconv", spec}
		}
		return args, nil
	}

	switch spec {
	case "staged":
		args = []string{"diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
	case "working":
		args = []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
	default:
		if err := validateDiffRef(spec); err != nil {
			return nil, err
		}
		args = []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", spec}
	}
	return args, nil
}

// Diff runs a hardened git diff for spec ("staged", "working", or a validated
// ref/range), excluding secret paths and any validated extraExcludes globs, and
// killing git immediately if stdout exceeds maxBytes.
func (r *safeGitRunner) Diff(ctx context.Context, repoRoot, spec string, maxBytes int64, extraExcludes []string) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: maxBytes must be positive", secerr.ErrValidation)
	}
	validatedExcludes, err := ValidateExcludeGlobs(extraExcludes)
	if err != nil {
		return nil, err
	}

	args, err := buildDiffBaseArgs(spec, false)
	if err != nil {
		return nil, err
	}

	args = append(args, "--", ".")
	args = append(args, secretGitPathspecExcludes()...)
	args = append(args, excludeGlobsToGitPathspecs(validatedExcludes)...)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd, err := r.newCmd(runCtx, repoRoot, args...)
	if err != nil {
		return nil, err
	}

	stdout, stderr, overflow, err := runBounded(cmd, cancel, maxBytes, maxGitStderrBytes)
	if overflow {
		return nil, fmt.Errorf("%w: git diff output exceeds max size of %d bytes", secerr.ErrValidation, maxBytes)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("git diff %q failed: %w (%s)", spec, err, msg)
		}
		return nil, fmt.Errorf("git diff %q failed: %w", spec, err)
	}
	return stdout, nil
}

// HasDiffChanges reports whether git diff for spec has any non-secret changes
// using `git diff --quiet` (zero stdout bytes: exit 0 = false, exit 1 = true,
// exit > 1 = error).
func (r *safeGitRunner) HasDiffChanges(ctx context.Context, repoRoot, spec string) (bool, error) {
	args, err := buildDiffBaseArgs(spec, true)
	if err != nil {
		return false, err
	}
	args = append(args, "--", ".")
	args = append(args, secretGitPathspecExcludes()...)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd, err := r.newCmd(runCtx, repoRoot, args...)
	if err != nil {
		return false, err
	}

	_, stderr, _, err := runBounded(cmd, cancel, 1024, maxGitStderrBytes)
	if err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	msg := strings.TrimSpace(string(stderr))
	if msg != "" {
		return false, fmt.Errorf("git diff --quiet %q failed: %w (%s)", spec, err, msg)
	}
	return false, fmt.Errorf("git diff --quiet %q failed: %w", spec, err)
}

// ListFiles enumerates tracked and non-ignored untracked files via
// `git ls-files -z --cached --others --exclude-standard`.
func (r *safeGitRunner) ListFiles(ctx context.Context, repoRoot string) ([]string, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd, err := r.newCmd(runCtx, repoRoot, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}

	stdout, stderr, overflow, err := runBounded(cmd, cancel, maxGitListFileBytes, maxGitStderrBytes)
	if overflow {
		return nil, fmt.Errorf("%w: git ls-files output exceeds max size of %d bytes", secerr.ErrValidation, maxGitListFileBytes)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("git ls-files failed: %w (%s)", err, msg)
		}
		return nil, fmt.Errorf("git ls-files failed: %w", err)
	}

	if len(stdout) == 0 {
		return nil, nil
	}
	parts := bytes.Split(stdout, []byte{0})
	files := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		files = append(files, string(p))
	}
	return files, nil
}

var errGitOutputOverflow = errors.New("git output overflow")

type boundedStdoutWriter struct {
	limit    int64
	buf      bytes.Buffer
	overflow atomic.Bool
	onLimit  func()
}

func (w *boundedStdoutWriter) Write(p []byte) (int, error) {
	if int64(w.buf.Len()+len(p)) > w.limit {
		if w.overflow.CompareAndSwap(false, true) && w.onLimit != nil {
			w.onLimit()
		}
		return 0, errGitOutputOverflow
	}
	return w.buf.Write(p)
}

type cappedStderrWriter struct {
	limit int64
	buf   bytes.Buffer
}

func (w *cappedStderrWriter) Write(p []byte) (int, error) {
	rem := int(w.limit) - w.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// runBounded executes cmd with concurrent bounded stdout and stderr writers.
// When stdout exceeds maxStdout, it cancels/kills cmd immediately and returns
// errGitOutputOverflow so os/exec closes the stdout pipe read-end (waking any
// wrapper/child process with broken pipe) and cmd.WaitDelay bounds reaping.
func runBounded(cmd *exec.Cmd, cancel context.CancelFunc, maxStdout, maxStderr int64) ([]byte, []byte, bool, error) {
	stdoutW := &boundedStdoutWriter{
		limit: maxStdout,
		onLimit: func() {
			cancel()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		},
	}
	stderrW := &cappedStderrWriter{limit: maxStderr}

	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	err := cmd.Run()
	if stdoutW.overflow.Load() {
		return nil, stderrW.buf.Bytes(), true, nil
	}
	if err != nil {
		return stdoutW.buf.Bytes(), stderrW.buf.Bytes(), false, err
	}
	return stdoutW.buf.Bytes(), stderrW.buf.Bytes(), false, nil
}
