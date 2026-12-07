package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// baseCLIEnvAllowlist lists OS essentials permitted in headless CLI subprocess
// environments. Keys are matched case-insensitively via strings.ToUpper(key).
var baseCLIEnvAllowlist = map[string]bool{
	"PATH":            true,
	"HOME":            true,
	"USERPROFILE":     true,
	"HOMEDRIVE":       true,
	"HOMEPATH":        true,
	"APPDATA":         true,
	"LOCALAPPDATA":    true,
	"PROGRAMDATA":     true,
	"SYSTEMROOT":      true,
	"SYSTEMDRIVE":     true,
	"WINDIR":          true,
	"TEMP":            true,
	"TMP":             true,
	"TMPDIR":          true,
	"COMSPEC":         true,
	"PATHEXT":         true,
	"LANG":            true,
	"SSL_CERT_FILE":   true,
	"SSL_CERT_DIR":    true,
	"XDG_CONFIG_HOME": true,
	"XDG_DATA_HOME":   true,
	"XDG_CACHE_HOME":  true,
}

// filterCLIEnv retains only OS-essential environment variables (plus any
// explicitly allowlisted keys and LC_* locale vars), matched case-insensitively
// to handle Windows mixed-case keys like `Path` and `SystemRoot`. Keys in
// denylist are always stripped, and extraSet entries (KEY=VAL) are appended
// (replacing any same-named key from baseEnv).
func filterCLIEnv(baseEnv, extraAllow, denylist, extraSet []string) []string {
	denyMap := make(map[string]bool, len(denylist))
	for _, k := range denylist {
		if u := strings.ToUpper(strings.TrimSpace(k)); u != "" {
			denyMap[u] = true
		}
	}

	extraAllowMap := make(map[string]bool, len(extraAllow))
	for _, k := range extraAllow {
		if u := strings.ToUpper(strings.TrimSpace(k)); u != "" {
			extraAllowMap[u] = true
		}
	}

	overrideSet := make(map[string]bool, len(extraSet))
	for _, kv := range extraSet {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			overrideSet[strings.ToUpper(k)] = true
		}
	}

	out := make([]string, 0, len(baseCLIEnvAllowlist)+len(extraAllow)+len(extraSet))
	for _, kv := range baseEnv {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			continue
		}
		upper := strings.ToUpper(key)
		if denyMap[upper] || overrideSet[upper] {
			continue
		}
		if baseCLIEnvAllowlist[upper] || extraAllowMap[upper] || strings.HasPrefix(upper, "LC_") {
			out = append(out, kv)
		}
	}

	for _, kv := range extraSet {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			out = append(out, kv)
		}
	}
	return out
}

// applyCredentialEnv clones and augments denyEnv and extraSetEnv when Unix
// UID-drop credentials are enabled so reviewer subprocesses receive a single
// HOME=<cred.Home>, cannot inherit /root XDG_* paths, and do not see
// SKEPTICS_REVIEWER_* control variables. Caller slices are never mutated.
func applyCredentialEnv(denyEnv, extraSetEnv []string, cred procutil.ReviewerCredential) ([]string, []string) {
	if !cred.Enabled {
		return denyEnv, extraSetEnv
	}

	nextDeny := make([]string, len(denyEnv), len(denyEnv)+6)
	copy(nextDeny, denyEnv)
	nextDeny = append(nextDeny,
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"XDG_CACHE_HOME",
		"SKEPTICS_REVIEWER_UID",
		"SKEPTICS_REVIEWER_GID",
		"SKEPTICS_REVIEWER_HOME",
	)

	nextSet := make([]string, 0, len(extraSetEnv)+1)
	for _, kv := range extraSetEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		upper := strings.ToUpper(k)
		if upper == "HOME" || strings.HasPrefix(upper, "XDG_") || strings.HasPrefix(upper, "SKEPTICS_REVIEWER_") {
			continue
		}
		nextSet = append(nextSet, kv)
	}
	nextSet = append(nextSet, "HOME="+cred.Home)
	return nextDeny, nextSet
}

// cliRunRequest describes a single headless CLI subprocess invocation.
type cliRunRequest struct {
	ProviderName   string
	Binary         string
	DefaultBinary  string
	Args           []string
	Stdin          string
	WorkspaceDir   string
	Timeout        time.Duration
	DefaultTimeout time.Duration
	MaxOutputBytes int64
	BaseEnv        func() []string
	ExtraAllowEnv  []string
	DenyEnv        []string
	ExtraSetEnv    []string
	ResolveCmd     func(binary, defaultBinary string) (ResolvedCommand, error)
	lookupCred     func() (procutil.ReviewerCredential, error)
}

// cliRunResult holds captured subprocess outputs and exit status.
type cliRunResult struct {
	Stdout  string
	Stderr  string
	WaitErr error
}

// runCLISubprocess executes a headless CLI binary directly (never via a shell),
// enforcing WorkspaceDir isolation, case-insensitive env filtering, bounded
// stdout/stderr capture, Job Object / Unix process-group reaping before return,
// and timeout/cancellation classification.
func runCLISubprocess(ctx context.Context, req cliRunRequest) (cliRunResult, error) {
	name := req.ProviderName
	if name == "" {
		name = "cli"
	}
	if strings.TrimSpace(req.WorkspaceDir) == "" {
		return cliRunResult{}, fmt.Errorf("%w: %s provider requires a non-empty WorkspaceDir (never inherits host CWD)", secerr.ErrIsolation, name)
	}

	lookupCredFn := req.lookupCred
	if lookupCredFn == nil {
		lookupCredFn = procutil.ReviewerCredentialFromEnv
	}
	cred, err := lookupCredFn()
	if err != nil {
		return cliRunResult{}, err
	}

	resolveFn := req.ResolveCmd
	if resolveFn == nil {
		resolveFn = resolveCLIBinary
	}
	resolved, err := resolveFn(req.Binary, req.DefaultBinary)
	if err != nil {
		return cliRunResult{}, err
	}

	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	baseEnvFn := req.BaseEnv
	if baseEnvFn == nil {
		baseEnvFn = os.Environ
	}

	ctx, cancel := effectiveDeadline(ctx, req.Timeout, req.DefaultTimeout)
	defer cancel()

	fullArgs := make([]string, 0, len(resolved.PrefixArgs)+len(req.Args))
	fullArgs = append(fullArgs, resolved.PrefixArgs...)
	fullArgs = append(fullArgs, req.Args...)

	denyEnv, extraSetEnv := applyCredentialEnv(req.DenyEnv, req.ExtraSetEnv, cred)

	cmd := exec.CommandContext(ctx, resolved.Path, fullArgs...)
	cmd.Dir = req.WorkspaceDir
	cmd.Env = filterCLIEnv(baseEnvFn(), req.ExtraAllowEnv, denyEnv, extraSetEnv)
	cmd.Stdin = strings.NewReader(req.Stdin)

	reaper, err := prepareProcessGroup(cmd, cred)
	if err != nil {
		return cliRunResult{}, err
	}
	stdoutBuf := newBoundedWriter(maxBytes, func() { _ = reaper.Kill() })
	stderrBuf := newBoundedWriter(maxBytes, func() { _ = reaper.Kill() })
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return cliRunResult{}, markNonRetryable(fmt.Errorf("%w: start %s binary %q: %v", ErrUnavailable, name, resolved.Path, err))
		}
		return cliRunResult{}, fmt.Errorf("%s: start failed: %w", name, err)
	}

	// Attach Job Object immediately on Windows; on failure kill & reap cleanly.
	if err := reaper.Attach(); err != nil {
		killErr := reaper.Kill()
		_ = cmd.Wait()
		closeErr := reaper.Close()
		if errors.Is(killErr, secerr.ErrIsolation) {
			return cliRunResult{}, killErr
		}
		if errors.Is(closeErr, secerr.ErrIsolation) {
			return cliRunResult{}, closeErr
		}
		return cliRunResult{}, fmt.Errorf("%s: process-tree isolation attach failed: %w", name, err)
	}

	// Always reap child AND close Job Object / process group BEFORE returning
	// so immediate os.RemoveAll(wsDir) succeeds on Windows and no grandchildren leak.
	waitErr := cmd.Wait()
	closeErr := reaper.Close()

	if errors.Is(waitErr, secerr.ErrIsolation) {
		return cliRunResult{}, waitErr
	}
	if errors.Is(closeErr, secerr.ErrIsolation) {
		return cliRunResult{}, closeErr
	}

	if stdoutBuf.Overflowed() {
		return cliRunResult{}, fmt.Errorf("%s: stdout exceeded %d byte limit", name, maxBytes)
	}
	if stderrBuf.Overflowed() {
		return cliRunResult{}, fmt.Errorf("%s: stderr exceeded %d byte limit", name, maxBytes)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return cliRunResult{}, fmt.Errorf("%w: %s invocation timed out", ErrTimeout, name)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return cliRunResult{}, ctx.Err()
	}

	return cliRunResult{
		Stdout:  stdoutBuf.String(),
		Stderr:  stderrBuf.String(),
		WaitErr: waitErr,
	}, nil
}

// boundedWriter captures up to limit bytes safely across concurrent writes.
// On overflow, it invokes onOverflow once (killing the child process tree so
// cmd.Wait() never deadlocks) and discards further bytes.
type boundedWriter struct {
	limit      int64
	mu         sync.Mutex
	buf        bytes.Buffer
	overflowed atomic.Bool
	onOverflow func()
	once       sync.Once
}

func newBoundedWriter(limit int64, onOverflow func()) *boundedWriter {
	return &boundedWriter{
		limit:      limit,
		onOverflow: onOverflow,
	}
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	remaining := w.limit - int64(w.buf.Len())
	if int64(len(p)) <= remaining {
		_, _ = w.buf.Write(p)
		w.mu.Unlock()
		return len(p), nil
	}
	if remaining > 0 {
		_, _ = w.buf.Write(p[:remaining])
	}
	w.overflowed.Store(true)
	w.mu.Unlock()

	if w.onOverflow != nil {
		w.once.Do(w.onOverflow)
	}
	return len(p), nil
}

func (w *boundedWriter) Overflowed() bool {
	return w.overflowed.Load()
}

func (w *boundedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// buildStdinPrompt assembles SystemPrompt, optional BAR no-tools guidance,
// minified JSONSchema output contract (failing closed with secerr.ErrValidation
// if JSONSchema is not valid JSON), and UserPrompt for CLIs that receive system
// instructions and schema contracts via stdin.
func buildStdinPrompt(req InvokeRequest, barNoToolsHint bool) (string, error) {
	var parts []string
	if s := strings.TrimSpace(req.SystemPrompt); s != "" {
		parts = append(parts, "SYSTEM INSTRUCTIONS:\n"+s)
	}
	if barNoToolsHint && req.ToolPolicy == ToolPolicyNone {
		parts = append(parts, "TOOL POLICY:\nDo NOT call any tools or read external files. Rely strictly on the prompt content below.")
	}
	if len(req.JSONSchema) > 0 {
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, req.JSONSchema); err != nil {
			return "", fmt.Errorf("%w: invalid JSONSchema: %v", secerr.ErrValidation, err)
		}
		parts = append(parts, "OUTPUT CONTRACT:\nRespond with ONLY a single valid JSON object conforming strictly to this JSON Schema (no markdown fences or surrounding prose):\n"+compacted.String())
	}
	if strings.TrimSpace(req.UserPrompt) != "" {
		parts = append(parts, req.UserPrompt)
	}
	return strings.Join(parts, "\n\n"), nil
}
