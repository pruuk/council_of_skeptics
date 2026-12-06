# `internal/provider` Context

## Purpose
Owns the pluggable LLM provider abstraction (`Provider` interface with `Name()`, `Capabilities()`, and `Invoke()`), provider factory `New(ProviderConfig)`, shared JSON Schema validation helper (`ValidateJSON`), and concrete adapters (`claude`, `ollama`, `mock`). Deliberately does **not** import `internal/config` or `internal/evidence` so the package graph stays strictly acyclic.

## Key Files & Entry Points
- `provider.go`: `Provider` interface, `Capabilities`, `ToolPolicy` enum (`Validate()`), canonical `InvokeRequest`/`InvokeResponse`, typed sentinel errors (`ErrRateLimited`, `ErrAuth`, `ErrUnavailable`, `ErrTimeout`, `ErrSchemaValidation`), `*SchemaValidationError`, and `effectiveDeadline`.
- `factory.go`: `ProviderConfig` and `New(ProviderConfig) (Provider, error)` dispatcher.
- `schema.go`: Shared `ValidateJSON(schemaBytes, payload []byte) error` backed by `github.com/santhosh-tekuri/jsonschema/v6`.
- `mock.go`: `MockProvider` with configurable `SupportsReadOnlyTools`, deterministic JSON/custom responses, and injectable sentinel errors.
- `ollama.go`: `OllamaProvider` (`SupportsReadOnlyTools: false`), `NormalizeOllamaHost`, hardened `http.Client` (no redirects, 8 MiB response cap), `POST /api/chat` (`stream: false`, `think: false` when `JSONSchema` is set), and timeout/404/schema error mapping.
- `claude.go`: `ClaudeProvider` (`SupportsReadOnlyTools: true`), exported `MaxClaudeFlagBytes` (`24 << 10`), strict headless isolation flags (`buildClaudeArgs` / `validateClaudeArgs`), case-insensitive Windows/Unix env allowlist (`filterClaudeEnv`), bounded concurrent stdout/stderr capture (`boundedWriter`), and Claude JSON envelope parsing.
- `shim.go`, `shim_windows.go`, `shim_other.go`: Pure OS-independent `.cmd` shim parser (`parseCmdShim`) and platform binary resolution (never invokes `cmd /c` or `powershell`).
- `proc_windows.go`, `proc_unix.go`: Process-tree isolation and reaping (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` Windows Job Object / Unix `Setpgid` + `syscall.Kill(-pid, SIGKILL)`).

## Invariants & Guards
- Compile-time interface assertions: `var _ Provider = (*MockProvider)(nil)`, `(*OllamaProvider)(nil)`, `(*ClaudeProvider)(nil)`.
- `ClaudeProvider.Invoke` fails closed (`secerr.ErrIsolation`) if `req.WorkspaceDir == ""` (never inherits host CWD).
- `buildClaudeArgs` / `validateClaudeArgs` return typed errors (never panic) if `--bare` is present, any required isolation flag is missing, or `--system-prompt` + `--json-schema` exceeds `MaxClaudeFlagBytes` (`24 << 10`, 24 KiB).
- `filterClaudeEnv` matches keys case-insensitively (`strings.ToUpper`) to preserve Windows mixed-case essentials (`Path`, `SystemRoot`) while explicitly stripping `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, and non-allowlisted host secrets.
- `ClaudeProvider.Invoke` always reaps the child process tree (`cmd.Wait()` bounded by `WaitDelay` + Job Object / process-group kill) **before returning**, so immediate `os.RemoveAll(wsDir)` succeeds on Windows.
- `OllamaProvider` checks `!strings.Contains(raw, "://")` before `url.Parse`, normalizes `0.0.0.0` → `127.0.0.1`, disables HTTP redirects, caps response bodies at 8 MiB, and maps both `*url.Error` and direct `context.DeadlineExceeded` body-read errors to `ErrTimeout`.

## Dependencies & Shared Helpers
- Reuses `internal/secerr` (`ErrValidation`, `ErrIsolation`) only — zero imports of `internal/config` or `internal/evidence`.
- `ValidateJSON` and `effectiveDeadline` are shared across `claude`, `ollama`, and `mock`.
- External dependencies: `github.com/santhosh-tekuri/jsonschema/v6` (JSON Schema validation), `golang.org/x/sys/windows` (Windows Job Objects).

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/provider` (and `go test -race ./internal/provider` when CGO/MinGW is available).
- `claude_test.go` uses Go's `TestHelperProcess` pattern (zero live Claude calls); `ollama_test.go` uses `httptest.Server`; `shim_test.go` tests `.cmd` shim parsing cross-platform on both Linux and Windows.
- Verify Unix build-tagged files from Windows via `GOOS=linux GOARCH=amd64 go vet ./internal/provider && GOOS=linux GOARCH=amd64 go test -c -o ... ./internal/provider`.
