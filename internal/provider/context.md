# `internal/provider` Context

## Purpose
Provides the pluggable LLM provider interface (`Provider` with `Name()`, `Capabilities()`, `Invoke()`), factory (`New`), shared headless CLI subprocess runner (`cli_runner.go`), retry/backoff wrapper (`RetryProvider`), JSON Schema validation (`ValidateJSON`), and concrete adapters for `claude`, `gemini`, `agy`, `ollama`, custom `cli`, and `mock`.

Deliberately does **not** import `internal/config` or `internal/evidence` so package dependencies stay acyclic.

## Key Files & Entry Points
- `provider.go`: `Provider` interface, `Capabilities`, `ToolPolicy`, `InvokeRequest`/`InvokeResponse`, sentinel errors (`ErrRateLimited`, `ErrAuth`, `ErrUnavailable`, `ErrTimeout`, `ErrSchemaValidation`), and `IsRetryable`.
- `factory.go`: `ProviderConfig` and `New(ProviderConfig)` dispatcher for `claude`, `gemini`, `agy`, `ollama`, `cli`, and `mock`.
- `cli_runner.go`: Shared headless subprocess runner used by `claude`, `gemini`, `agy`, and custom `cli`. Enforces env allowlists/denylists, optional Linux UID/GID drop (`procutil.ReviewerCredentialFromEnv`), `XDG_*` / `SKEPTICS_REVIEWER_*` scrubbing, bounded output capture, and process-tree reaping.
- `claude.go`: `ClaudeProvider` (`SupportsReadOnlyTools: true`), 24 KiB `MaxClaudeFlagBytes` cap, strict headless isolation flags, billing env denylist (`CLAUDE_CODE_OAUTH_TOKEN` allowlisted for headless subscription auth), and Claude JSON envelope parsing.
- `gemini.go`: `GeminiProvider` (`SupportsReadOnlyTools: true`), headless OAuth flags, `NO_BROWSER=1`, Google/Gemini API-key denylist, and JSON envelope parsing.
- `agy.go`: `AgyProvider` (`SupportsReadOnlyTools: true`), headless `stream-json` stdin/stdout transport (`--disable-slash-commands`, `--json-schema` inline or temp-file >24 KiB), Windows `%LOCALAPPDATA%\agy\bin\agy.exe` fallback, `NO_BROWSER=1`, API-key denylist, and `structured_output`/`response` envelope extraction.
- `custom_cli.go`: Declarative trusted-only `CustomCLIProvider` supporting `raw_json` and `json_envelope` formats with strict binary/flag/env validation.
- `ollama.go`: `OllamaProvider` (`SupportsReadOnlyTools: false`), hardened `http.Client` (no redirects, 8 MiB response cap), `POST /api/chat` (`stream: false`, `think: false` when `JSONSchema` is set).
- `retry.go`: `RetryProvider` wrapping any `Provider` with overflow-safe exponential backoff + jitter for transient `ErrRateLimited` and retryable `ErrUnavailable`.
- `schema.go`: Shared `ExtractJSONPayload` and `ValidateJSON` (backed by `jsonschema/v6`).
- `mock.go`: Deterministic offline `MockProvider` for tests and `--profile ci`.
- `shim*.go` & `proc_*.go`: Cross-platform `.cmd` shim resolution (no `cmd /c`) and process-tree isolation/reaping (Windows Job Objects; Unix process groups + optional `syscall.Credential` UID drop + `CAP_KILL` error surfacing).

## Invariants & Guards
- **Fail-closed workspace isolation:** Every CLI provider fails closed (`secerr.ErrIsolation`) if `WorkspaceDir == ""` (never inherits host CWD) and always reaps child process trees before returning.
- **Retry discipline:** `IsRetryable` returns `true` ONLY for transient `ErrRateLimited` or retryable `ErrUnavailable` — never for missing binaries, auth errors, timeouts, validation/isolation errors, or cancellation.
- **No accidental paid API billing:** `claude` and `gemini` adapters strip paid API-key environment variables by default.

## Testing Notes
- Run tests: `go test -count=1 -v ./internal/provider/...` (uses `TestHelperProcess` and `httptest.Server`, zero live CLI calls).
- Verify Unix build-tagged files from Windows: `GOOS=linux GOARCH=amd64 go vet ./internal/provider`.
