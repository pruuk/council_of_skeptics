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

// safeGitRunner executes hardened git subcommands (diff and ls-files) after
// pre-scanning .git/config for executable or remote-fetch directives.
type safeGitRunner struct {
	gitBinary string
}

func newSafeGitRunner() *safeGitRunner {
	return &safeGitRunner{gitBinary: "git"}
}

// canonicalRepoRoot validates and canonicalizes repoRoot and verifies that
// .git exists directly inside repoRoot.
func canonicalRepoRoot(repoRoot string) (string, error) {
	if repoRoot == "" {
		return "", fmt.Errorf("%w: empty repo root", secerr.ErrValidation)
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("%w: resolve repo root %q: %v", secerr.ErrValidation, repoRoot, err)
	}
	canonRoot, err := filepath.EvalSymlinks(absRoot)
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

// scanGitConfig resolves .git/config (including gitfile worktrees and
// commondir/config) and fails closed with secerr.ErrTrustBoundary if any
// executable, include, or remote-fetch directive is present.
func scanGitConfig(repoRoot string) error {
	canonRoot, err := canonicalRepoRoot(repoRoot)
	if err != nil {
		return err
	}

	gitEntry := filepath.Join(canonRoot, ".git")
	info, err := os.Lstat(gitEntry)
	if err != nil {
		return fmt.Errorf("%w: lstat %q: %v", secerr.ErrTrustBoundary, gitEntry, err)
	}

	var gitDir string
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		resolved, err := CheckContainedPath(canonRoot, gitEntry)
		if err != nil {
			return fmt.Errorf("%w: .git symlink escapes repo root: %v", secerr.ErrTrustBoundary, err)
		}
		targetInfo, err := os.Stat(resolved)
		if err != nil || !targetInfo.IsDir() {
			return fmt.Errorf("%w: .git symlink target is invalid", secerr.ErrTrustBoundary)
		}
		gitDir = resolved

	case info.IsDir():
		gitDir = gitEntry

	case info.Mode().IsRegular():
		data, err := ReadStandaloneFile(gitEntry, maxGitConfigBytes)
		if err != nil {
			return fmt.Errorf("%w: read .git gitfile: %v", secerr.ErrTrustBoundary, err)
		}
		rawTarget, ok := parseGitFileDir(string(data))
		if !ok {
			return fmt.Errorf("%w: invalid .git gitfile format", secerr.ErrTrustBoundary)
		}
		candidate := rawTarget
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(canonRoot, candidate)
		}
		resolved, err := CheckContainedPath(canonRoot, candidate)
		if err != nil {
			return fmt.Errorf("%w: .git gitdir %q escapes repo root: %v", secerr.ErrTrustBoundary, rawTarget, err)
		}
		targetInfo, err := os.Stat(resolved)
		if err != nil || !targetInfo.IsDir() {
			return fmt.Errorf("%w: .git gitdir %q is not a directory", secerr.ErrTrustBoundary, rawTarget)
		}
		gitDir = resolved

	default:
		return fmt.Errorf("%w: unsupported .git file mode %s", secerr.ErrTrustBoundary, info.Mode())
	}

	if err := scanGitConfigFile(canonRoot, filepath.Join(gitDir, "config")); err != nil {
		return err
	}

	// If this is a linked worktree, also validate and scan <commondir>/config.
	commonDirFile := filepath.Join(gitDir, "commondir")
	if _, err := os.Lstat(commonDirFile); err == nil {
		if _, err := CheckContainedPath(canonRoot, commonDirFile); err != nil {
			return fmt.Errorf("%w: commondir file escapes repo root: %v", secerr.ErrTrustBoundary, err)
		}
		rawCommon, err := ReadStandaloneFile(commonDirFile, maxGitConfigBytes)
		if err != nil {
			return fmt.Errorf("%w: read commondir: %v", secerr.ErrTrustBoundary, err)
		}
		commonTarget := strings.TrimSpace(string(rawCommon))
		if commonTarget == "" {
			return fmt.Errorf("%w: empty commondir file", secerr.ErrTrustBoundary)
		}
		if !filepath.IsAbs(commonTarget) {
			commonTarget = filepath.Join(gitDir, commonTarget)
		}
		resolvedCommon, err := CheckContainedPath(canonRoot, commonTarget)
		if err != nil {
			return fmt.Errorf("%w: commondir %q escapes repo root: %v", secerr.ErrTrustBoundary, commonTarget, err)
		}
		if err := scanGitConfigFile(canonRoot, filepath.Join(resolvedCommon, "config")); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: inspect commondir: %v", secerr.ErrTrustBoundary, err)
	}

	return nil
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

func scanGitConfigFile(canonRoot, cfgPath string) error {
	if _, err := os.Lstat(cfgPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%w: inspect git config %q: %v", secerr.ErrTrustBoundary, cfgPath, err)
	}
	resolved, err := CheckContainedPath(canonRoot, cfgPath)
	if err != nil {
		return fmt.Errorf("%w: git config %q escapes repo root: %v", secerr.ErrTrustBoundary, cfgPath, err)
	}
	data, err := ReadStandaloneFile(resolved, maxGitConfigBytes)
	if err != nil {
		return fmt.Errorf("%w: read git config %q: %v", secerr.ErrTrustBoundary, cfgPath, err)
	}
	return scanGitConfigBytes(data, cfgPath)
}

// scanGitConfigBytes parses git INI config case-insensitively and fails closed
// with secerr.ErrTrustBoundary on dangerous sections or keys.
func scanGitConfigBytes(data []byte, source string) error {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var currentSection string
	var continued strings.Builder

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
				return fmt.Errorf("%w: malformed git config section header in %q", secerr.ErrTrustBoundary, source)
			}
			header := strings.TrimSpace(s[1:endIdx])
			secName := extractGitSectionName(header)
			currentSection = strings.ToLower(secName)
			if currentSection == "include" || currentSection == "includeif" {
				return fmt.Errorf("%w: forbidden git config section [%s] in %q", secerr.ErrTrustBoundary, secName, source)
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
		if err := checkForbiddenGitDirective(currentSection, key, source); err != nil {
			return err
		}
	}

	if continued.Len() > 0 {
		s := strings.TrimSpace(stripGitConfigComment(continued.String()))
		if key := extractGitKeyName(s); key != "" {
			if err := checkForbiddenGitDirective(currentSection, key, source); err != nil {
				return err
			}
		}
	}

	return nil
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

func checkForbiddenGitDirective(section, key, source string) error {
	switch section {
	case "include", "includeif":
		return fmt.Errorf("%w: forbidden git config section [%s] in %q", secerr.ErrTrustBoundary, section, source)
	case "filter":
		if key == "clean" || key == "smudge" || key == "process" {
			return fmt.Errorf("%w: forbidden git config filter.*.%s in %q", secerr.ErrTrustBoundary, key, source)
		}
	case "remote":
		if key == "promisor" {
			return fmt.Errorf("%w: forbidden git config remote.*.promisor in %q", secerr.ErrTrustBoundary, source)
		}
	case "extensions":
		if key == "partialclone" {
			return fmt.Errorf("%w: forbidden git config extensions.partialClone in %q", secerr.ErrTrustBoundary, source)
		}
	case "core":
		switch key {
		case "sshcommand", "hookspath", "gitproxy", "askpass", "fsmonitor":
			return fmt.Errorf("%w: forbidden git config core.%s in %q", secerr.ErrTrustBoundary, key, source)
		}
	case "credential":
		if key == "helper" {
			return fmt.Errorf("%w: forbidden git config credential.helper in %q", secerr.ErrTrustBoundary, source)
		}
	case "diff":
		if key == "external" || key == "command" || key == "textconv" {
			return fmt.Errorf("%w: forbidden git config diff.%s in %q", secerr.ErrTrustBoundary, key, source)
		}
	}
	return nil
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

// newCmd validates the repo root, pre-scans .git/config, and constructs a
// hardened git exec.Cmd shared by Diff and ListFiles.
func (r *safeGitRunner) newCmd(ctx context.Context, repoRoot string, args ...string) (*exec.Cmd, error) {
	canonRoot, err := canonicalRepoRoot(repoRoot)
	if err != nil {
		return nil, err
	}
	if err := scanGitConfig(canonRoot); err != nil {
		return nil, err
	}

	baseArgs := []string{
		"--no-pager",
		"-c", "safe.directory=" + filepath.ToSlash(canonRoot),
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "diff.external=",
	}
	fullArgs := append(baseArgs, args...)

	cmd := exec.CommandContext(ctx, r.gitBinary, fullArgs...)
	cmd.Dir = canonRoot
	cmd.Env = buildSafeGitEnv(filepath.Dir(canonRoot))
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

// Diff runs a hardened git diff for spec ("staged", "working", or a validated
// ref/range), excluding secret paths and killing git immediately if stdout
// exceeds maxBytes.
func (r *safeGitRunner) Diff(ctx context.Context, repoRoot, spec string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: maxBytes must be positive", secerr.ErrValidation)
	}

	var args []string
	switch spec {
	case "staged":
		args = []string{"diff", "--cached", "--no-ext-diff", "--no-textconv"}
	case "working":
		args = []string{"diff", "--no-ext-diff", "--no-textconv"}
	default:
		if err := validateDiffRef(spec); err != nil {
			return nil, err
		}
		args = []string{"diff", "--no-ext-diff", "--no-textconv", spec}
	}

	args = append(args, "--", ".")
	args = append(args, secretGitPathspecExcludes()...)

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
