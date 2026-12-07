# `internal/provider` Context

## Purpose
Owns the pluggable LLM provider abstraction (`Provider` interface with `Name()`, `Capabilities()`, and `Invoke()`), provider factory `New(ProviderConfig)`, shared JSON Schema validation and JSON extraction helpers (`ValidateJSON`, `ExtractJSONPayload`), shared headless subprocess runner (`cli_runner.go`), retry decorator (`RetryProvider`), and concrete adapters (`claude`, `gemini`, `ollama`, `cli`, `mock`). Deliberately does **not** import `internal/config` or `internal/evidence` so the package graph stays strictly acyclic.

## Key Files & Entry Points
- `provider.go`: `Provider` interface, `Capabilities`, `ToolPolicy` enum (`Validate()`), canonical `InvokeRequest`/`InvokeResponse`, typed sentinel errors (`ErrRateLimited`, `ErrAuth`, `ErrUnavailable`, `ErrTimeout`, `ErrSchemaValidation`), permanent non-retryable marker (`markNonRetryable` / `IsRetryable`), `*SchemaValidationError`, and `effectiveDeadline`.
- `cli_runner.go`: Shared headless CLI subprocess engine (`baseCLIEnvAllowlist`, `filterCLIEnv`, `runCLISubprocess`, `boundedWriter`, and `buildStdinPrompt`) reused by `ClaudeProvider`, `GeminiProvider`, and `CustomCLIProvider`.
- `factory.go`: `ProviderConfig` and `New(ProviderConfig) (Provider, error)` dispatcher supporting `claude`, `gemini`, `ollama`, `cli`, and `mock`.
- `schema.go`: Shared `ExtractJSONPayload(text string) []byte` (safe fence extraction preserving valid JSON with inner fences) and `ValidateJSON(schemaBytes, payload []byte) error` backed by `github.com/santhosh-tekuri/jsonschema/v6`.
- `retry.go`: `RetryProvider` (`NewRetryProvider`, `RetryConfig`, `RetryObserver`) wrapping any `Provider` with overflow-safe iterative exponential backoff and `math/rand/v2` equal jitter for transient `ErrRateLimited` and retryable `ErrUnavailable`.
- `claude.go`: `ClaudeProvider` (`SupportsReadOnlyTools: true`), exported `MaxClaudeFlagBytes` (`24 << 10`), strict headless isolation flags (`buildClaudeArgs` / `validateClaudeArgs`), Claude billing env denylist, and Claude JSON envelope parsing.
- `gemini.go`: `GeminiProvider` (`SupportsReadOnlyTools: true`), headless OAuth flags (`--approval-mode default`, `--allowed-mcp-server-names ""`, `--extensions none`, `-o json`, `-p ""`, optional `-m`), `NO_BROWSER=1`, Google/Gemini billing env denylist, stdin prompt+schema assembly, and polymorphic `error.code` (numeric & string) envelope parsing.
- `custom_cli.go`: Declarative trusted-only `CustomCLIProvider` (`Name() == "cli"`), supporting `raw_json` and `json_envelope` (string and direct object/array fields), validated `Binary`/`ModelFlag`/`EnvAllowlist`, empty env denylist (allowing explicit `EnvAllowlist` keys while stripping unallowlisted host vars), and `ToolPolicyReadOnly` guard when `!SupportsReadOnlyTools`.
- `ollama.go`: `OllamaProvider` (`SupportsReadOnlyTools: false`), `NormalizeOllamaHost`, hardened `http.Client` (no redirects, 8 MiB response cap), `POST /api/chat` (`stream: false`, `think: false` when `JSONSchema` is set), and timeout/404 (non-retryable)/schema error mapping.
- `mock.go`: `MockProvider` with configurable `SupportsReadOnlyTools`, deterministic JSON/custom responses, and injectable sentinel errors.
- `shim.go`, `shim_windows.go`, `shim_other.go`: Pure OS-independent `.cmd` shim parser (`parseCmdShim`) and generalized `resolveCLIBinary(binary, defaultBinary)` (never invokes `cmd /c` or `powershell`; marks missing binary / bad shim non-retryable).
- `proc_windows.go`, `proc_unix.go`: Process-tree isolation and reaping (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` Windows Job Object / Unix `Setpgid` + idempotent `syscall.Kill(-pid, SIGKILL)` on both `Kill()` and `Close()`).

## Invariants & Guards
- Compile-time interface assertions: `var _ Provider = (*MockProvider)(nil)`, `(*OllamaProvider)(nil)`, `(*ClaudeProvider)(nil)`, `(*GeminiProvider)(nil)`, `(*CustomCLIProvider)(nil)`, `(*RetryProvider)(nil)`.
- All CLI providers (`claude`, `gemini`, `cli`) fail closed (`secerr.ErrIsolation`) if `req.WorkspaceDir == ""` (never inherit host CWD) and always reap child process trees before returning.
- `IsRetryable(err)` returns `true` ONLY for transient `ErrRateLimited` or retryable `ErrUnavailable`, never for permanent local setup errors (`markNonRetryable`), `ErrAuth`, `ErrTimeout`, `ErrValidation`, `ErrIsolation`, `ErrSchemaValidation`, `ErrTrustBoundary`, `ErrInterrupted`, or context cancellation/deadline.
- `GeminiProvider` sets `NO_BROWSER=1` and explicitly denies `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_PROJECT_ID`, `GOOGLE_CLOUD_LOCATION`, `GOOGLE_GENAI_USE_VERTEXAI`, and `GEMINI_MODEL`.
- `CustomCLIProvider` validates `Binary` (no NUL/CR/LF; allows Windows paths with spaces/parens), `ModelFlag` (`^--?[A-Za-z0-9][A-Za-z0-9_-]*$`), `EnvAllowlist` (`^[A-Za-z_][A-Za-z0-9_]*$`), rejects `model` without `ModelFlag` and leading-`-` models, forbids `EnvelopeField` on `raw_json`, and rejects `ToolPolicyReadOnly` when `SupportsReadOnlyTools == false`.
- `RetryProvider` preserves explicit `MaxRetries: 0`, uses overflow-safe iterative backoff (`if delay >= maxBackoff/2 { delay = maxBackoff } else { delay *= 2 }`) with bounded `[delay/2, delay]` jitter, and aborts sleep immediately on `ctx.Done()`.

## Dependencies & Shared Helpers
- Reuses `internal/secerr` (`ErrValidation`, `ErrIsolation`, `ErrTrustBoundary`, `ErrInterrupted`) only — zero imports of `internal/config` or `internal/evidence`.
- `runCLISubprocess`, `filterCLIEnv`, `buildStdinPrompt`, `ExtractJSONPayload`, `ValidateJSON`, and `effectiveDeadline` are shared across providers.
- External dependencies: `github.com/santhosh-tekuri/jsonschema/v6` (JSON Schema validation), `golang.org/x/sys/windows` (Windows Job Objects).

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/provider` (and `go test -race ./internal/provider` when CGO/MinGW is available).
- `claude_test.go`, `gemini_test.go`, and `custom_cli_test.go` use Go's `TestHelperProcess` pattern (zero live CLI calls); `ollama_test.go` uses `httptest.Server`; `retry_test.go` uses injectable sleep seams and concurrent tests; `shim_test.go` tests `.cmd` shim parsing cross-platform.
- Verify Unix build-tagged files from Windows via `GOOS=linux GOARCH=amd64 go vet ./internal/provider && GOOS=linux GOARCH=amd64 go test -c -o NUL ./internal/provider`.
