# Spec: M4 — Multi-CLI Expansion & Reliability Controls

- **Issue / Epic:** `#5` (Parent: `#1`)
- **Status:** `Approved`
- **Go Module:** `github.com/pruuk/council_of_skeptics`

## 1. Intent
Make Council of Skeptics genuinely multi-provider and resilient under real-world subscription rate limits and local-GPU contention:
- Add a first-class **`gemini` CLI adapter** (subscription OAuth, zero paid API billing) alongside `claude`, `ollama`, and `mock`.
- Extract a shared headless **`CLIRunner`** and expose a trusted-only declarative **`cli` provider** so users can plug in `codex` or future agent CLIs via `config.yaml` without writing Go code.
- Activate **`Profile.Roles` per-charter and `adjudicator` provider routing** (enabling `mixed` profiles, e.g., `gemini`/`ollama` investigators + `claude` Adjudicator).
- Add production **reliability controls**: provider-aware concurrency caps (`--max-concurrency` / `config.yaml`, defaulting to `3` for subscription CLIs and `1` for local `ollama`), exponential backoff + jitter retries for transient `ErrRateLimited` and retryable `ErrUnavailable` errors, and configurable schema-repair retry limits.

## 2. Verified Facts
- **Local `gemini` CLI (`0.29.5`):** Installed via npm shim `C:\Users\Calabe Davis\AppData\Roaming\npm\gemini.cmd` → `"%_prog%" "%dp0%\node_modules\@google\gemini-cli\dist\index.js" %*` (directly compatible with M1's `internal/provider/shim.go` `parseCmdShim`).
  - Verified flags (`gemini --help` & `gemini-cli/dist/src/config/config.js`):
    - `-p/--prompt`, `-m/--model`, `-o/--output-format json`.
    - `--approval-mode default`: works out of the box, overrides any user `settings.general.defaultApprovalMode: "auto_edit"`, and in non-interactive mode applies `defaultExcludes` (`SHELL_TOOL_NAME`, `EDIT_TOOL_NAME`, `WRITE_FILE_TOOL_NAME`, `WEB_FETCH_TOOL_NAME`). **Critical verified constraint:** `--approval-mode plan` crashes at startup unless the user manually enabled `experimental.plan: true` in `~/.gemini/settings.json`; therefore `GeminiProvider` **must use `--approval-mode default`**, NOT `plan`.
    - `--allowed-mcp-server-names ""` and `--extensions none`: `yargs` array coercion splits on `,` and trims, disabling all user-configured MCP servers and extensions in headless runs.
    - `NO_BROWSER=1`: verified in `config.js:588` — prevents headless runs from hanging on interactive OAuth browser login when credentials are missing/expired.
    - Additional billing/model env vars read by `gemini-cli`: `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_PROJECT_ID`, `GOOGLE_CLOUD_LOCATION`, `GOOGLE_GENAI_USE_VERTEXAI`, `GEMINI_MODEL`.
    - **No `--json-schema` or `--system-prompt` flags:** System instructions and JSON Schema go via `stdin`; JSON is extracted and validated via `provider.ValidateJSON`.
    - **Verified JSON envelope (`@google/gemini-cli-core/dist/src/output/json-formatter.js`):** `{ "session_id": "...", "response": "...", "stats": {...}, "error": { "type": "...", "message": "...", "code": <number|string> } }` (note `error.code` is polymorphic — number `429` OR string `"RESOURCE_EXHAUSTED"`).
- **Local `codex` CLI:** Not installed locally; declarative `cli` provider is tested via Go's `TestHelperProcess` subprocess pattern.
- **`internal/provider/claude.go`, `shim.go`, `proc_windows.go`, `proc_unix.go`, `ollama.go`:**
  - `shim_windows.go` / `shim_other.go` / `ollama.go:208` currently wrap permanent local errors (missing binary, bad `.cmd` shim, Ollama HTTP 404 model not found) in `ErrUnavailable` — must be distinguished from transient retryable `ErrUnavailable` so `RetryProvider` never wastes ~14s retrying missing binaries or typos.
  - `proc_unix.go:37-39` currently has a no-op `Close()` (only kills `-pgid` on timeout/cancel); updating `Close()` to reap `-pgid` after `cmd.Wait()` guarantees Unix process-tree cleanup on normal exit too.
- **`internal/config/config.go`, `load.go`, `validate.go`:**
  - `applyEnvOverrides` (`load.go:284-304`) currently only updates top-level `Profile` fields and ignores `Profile.Roles` — must be extended to propagate `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`, `SKEPTICS_GEMINI_BINARY` into matching `RoleOverride` entries.
  - `Profile.Validate` (`validate.go:140`) currently checks `role.Model == "" && p.Model == ""` even across different providers — must be fixed so parent `Model` is inherited ONLY when `effProvider == p.Provider`.
- **`internal/review/orchestrator.go`, `diag.go`, `types.go`:**
  - `ValidateCharterPromptBudget` runs unconditionally in `validateRequest` (and is tested with `mock` in `orchestrator_test.go:1422, 1459`) — must stay unconditional for cross-provider portability.
  - `diagLogger` uses a private `sync.Mutex`; `RetryProvider.OnRetry` and `review.Request.Stderr` must share a single mutex-synchronized `io.Writer` wrapper created in `internal/cli` to prevent `-race` data races on `stderr`.
  - `orchestrator.go:71` currently runs upfront `InlinePack(0)` pre-check only when default provider has `!toolsEnabled` — must run whenever **any** active role resolves to `ToolPolicyNone`.
- **`internal/cli/bootstrap.go`, `probe.go`, `estimate.go`:**
  - `prepareReviewPanel` stages at line 556 and runs `estimator.Estimate` at line 561 (after staging); `probe.go:193` hardcodes `"Use your Read tool"` (must generalize to `"Use your file-reading tool"` for Gemini/custom CLIs).

## 3. Prior Art & Unification Plan
- **Extract `internal/provider/cli_runner.go`:** Factor out shim resolution, case-insensitive env filtering, Windows Job Object / Unix process-group reaping (`proc_*.go`), bounded stdout/stderr capture (`boundedWriter`), and timeout/cancel handling from `claude.go` into a shared `CLIRunner` reused by `ClaudeProvider`, `GeminiProvider`, and `CustomCLIProvider`.
- **Shared `ExtractJSONPayload` (`internal/provider/schema.go`):** Safe JSON extraction (if `json.Valid(trimmed)` return as-is; else unwrap outer ` ```json ... ``` ` / ` ```JSON ... ``` ` / untagged ` ``` ... ``` ` fence handling CRLF without corrupting inner code fences inside JSON strings) shared by `GeminiProvider` and `CustomCLIProvider`.
- **Non-retryable permanent error marker (`internal/provider/provider.go`) + `RetryProvider` (`internal/provider/retry.go`):** Mark permanent local setup errors (`exec.ErrNotFound`, bad `.cmd` shim, Ollama HTTP 404) as non-retryable (`IsRetryable(err) bool`), so `RetryProvider` retries ONLY transient `ErrRateLimited` and retryable `ErrUnavailable`.
- **Shared mutex-synchronized `stderr` writer in `internal/cli`:** Created once in `runReview` and passed to both `RetryProvider.OnRetry` and `review.Request.Stderr` (zero `-race` races).
- **Activate existing `config.Profile.Roles` & `review.Request.MaxConcurrency`:** Wire M1/M2 scaffolds directly with zero parallel mechanisms.

## 4. User Rulings
- **Q:** How should `GeminiProvider` handle CAR mode evidence delivery in M4? → **Ruling:** `SupportsReadOnlyTools: true` — allow `gemini` to explore `ws.Dir` read-only in CAR like `claude`, and use bounded `InlinePack` in BAR. *(Native-host cwd confinement caveat is acceptable until M5 Docker confinement lands.)*
- **Q:** What should the generic CLI adapter pattern cover in M4? → **Ruling:** Both a shared internal `CLIRunner` helper AND a declarative, trusted-only `cli` provider in `config.yaml` (so users can wire `codex` or other CLIs via YAML without Go code).
- **Q:** What default concurrency cap should M4 use? → **Ruling:** Provider-aware defaults — **`3`** for subscription CLIs (`claude`, `gemini`, `cli`, `mock`) and **`1`** for local `ollama` (overridable via `--max-concurrency` and trusted `config.yaml`).
- **Q:** Which transient provider errors should M4's retry/backoff loop retry? → **Ruling:** Retry **`ErrRateLimited` + retryable `ErrUnavailable`** with exponential backoff + jitter (default `3` retries, `2s` initial backoff, `30s` max backoff; never retry permanent local errors, `ErrAuth`, `ErrTimeout`, `ErrValidation`, `ErrIsolation`, `ErrSchemaValidation`, or `context.Canceled`).

## 5. What the User Gets
1. **`gemini` Provider (`--provider gemini` or `--profile gemini`):**
   - Runs headless `gemini` CLI on Google OAuth subscription (`--approval-mode default --allowed-mcp-server-names "" --extensions none -o json -p ""`, `NO_BROWSER=1`, stripping all `GEMINI_API_KEY`/`GOOGLE_*` billing env vars).
   - Supports `skeptics probe --provider gemini`, `skeptics estimate --profile gemini`, and `skeptics review --profile gemini` in both BAR and CAR modes (`SupportsReadOnlyTools: true`).
   - Built-in `gemini` profile + `SKEPTICS_GEMINI_BINARY` env override.
2. **Declarative Generic `cli` Provider (Trusted Config Only):**
   - Configure any headless CLI (native `.exe`, npm `.cmd` shim, or interpreter + script like `binary: python`, `args: ["script.py"]`) in trusted `config.yaml` (`provider: cli`).
   - Never runs through a shell (`cmd /c` / `sh -c`), enforces non-empty `WorkspaceDir`, reaps child process trees cleanly, and validates structured JSON via `ExtractJSONPayload` + `ValidateJSON`.
   - Strictly forbidden in untrusted repo-local `skeptics.yaml` (`secerr.ErrTrustBoundary`, exit `3`).
3. **Per-Role / Per-Charter Provider Routing (`Profile.Roles` — `mixed` Profiles):**
   - Assign distinct providers/models/timeouts to specific charters and/or `adjudicator` inside a named profile.
   - Under `--access auto`, each role uses its own provider's capability; under `--access read-only`, fails closed if any active role lacks read-only tools.
   - `skeptics estimate` (text and `--json`) displays per-role resolved provider, model, and access (including `adjudicator` and `resolved_access: "mixed"` when CAR `--access auto` mixes tool-capable and inline-only roles).
4. **Reliability Controls:**
   - **Concurrency cap:** `--max-concurrency <n>` and trusted `config.yaml` `max_concurrency` (defaulting to `1` if any active **Stage 2/3** provider is `ollama`, else `3`).
   - **Rate-limit & transient retry with backoff + jitter:** Retries transient `ErrRateLimited` and retryable `ErrUnavailable` up to `retry.max_retries` (default `3`, range `0..10`; overridable via `--max-retries <n>` including `--max-retries 0`), starting at `2s` and capped at `30s`, with bounded jitter and `ctx.Done()` cancellation awareness, logging every retry safely to `stderr`.
   - **Configurable repair retry limit:** Trusted `config.yaml` `max_repair_retries` (default `1`, range `0..3`).

## 6. Design Outline

### Package Architecture (Strictly Acyclic — Zero New Packages Needed)
- `internal/secerr` — Unchanged leaf package.
- `internal/config` — Extend `ProviderType` (`gemini`, `cli`), add `GeminiOptions`, `CustomCLIOptions`, `RetryConfig`, `MaxConcurrency`, `MaxRepairRetries`, `SKEPTICS_GEMINI_BINARY`, `RoleOverride` (`Gemini`, `CLI`, `*time.Duration` timeout validation, strict `^[a-z0-9-]+$` keys), `applyEnvOverrides` propagation into `Profile.Roles`, cross-provider non-inheritance fix in `Profile.Validate`, and `*int` `CLIOverrides.MaxRetries` / `MaxConcurrency`. Keep untrusted `repoConfigRaw` strictly 3 fields (`ErrTrustBoundary` on any new fields).
- `internal/provider` — Extract `cli_runner.go`, update `proc_unix.go` `Close()` to reap `-pgid` on normal exit, refactor `claude.go` onto `CLIRunner`, add `gemini.go` (`GeminiProvider`), `custom_cli.go` (`CustomCLIProvider`), `retry.go` (`RetryProvider` + `IsRetryable` / permanent error wrapper), `ExtractJSONPayload` in `schema.go`, and update `factory.go` (`New`).
- `internal/review` — Add `RoleProvider` / `Request.RoleProviders`, `Request.MaxRepairRetries` (`*int`, nil defaults to `1`, range `0..3`), per-role `ResolveToolPolicy`, upfront `InlinePack(0)` pre-check whenever **any** active role uses `ToolPolicyNone`, unconditional `ValidateCharterPromptBudget`, per-role `diagLogger` provider/model attribution, multi-attempt repair loop feeding the latest error/output into the next attempt, and mixed-provider `Result.Provider` / `Result.Model` / `EstimateSummary` (`Adjudicator` + per-selection `Provider`/`Model`/`Access`).
- `internal/report` — Renders `Result.Provider` / `Result.Model` cleanly (omitting `(model)` when `Result.Model == ""` on multi-model mixed runs) and additive `EstimateSummary` fields in `schema_version: 1` JSON.
- `internal/cli` — Shared mutex-synchronized `stderr` writer; `--max-concurrency` and `--max-retries` flags; two-point `--access read-only` validation (pre-staging for BAR/default/`adjudicator`/explicit `--charters`, post-estimate for Estimator-selected roles closing `ws` cleanly on failure); `defaultReviewMockConfig` attached to ALL `mock` role configs; provider-aware default `MaxConcurrency` from active Stage 2/3 roles; generalized CAR probe prompt (`"Use your file-reading tool"`), `probe --provider gemini` & `--profile <cli|mixed>` (probing default provider, wrapped in `RetryProvider` with `--max-retries`); `estimate` per-role + `adjudicator` display.

### Shared `CLIRunner` (`internal/provider/cli_runner.go`)
- Unified headless subprocess execution shared by `claude`, `gemini`, and `cli`:
  - Resolves binary / npm `.cmd` shim via `shim.go` (never invokes `cmd /c` or `sh -c`; marks missing binary / unrecognized shim as **non-retryable** `ErrUnavailable`).
  - Fails closed (`secerr.ErrIsolation`) if `WorkspaceDir == ""`.
  - Case-insensitive env allowlist filtering (`filterEnv`), always stripping paid-API/cloud-billing vars unless explicitly allowlisted by a trusted `cli` profile.
  - Pipes `stdin`, captures bounded `stdout`/`stderr` concurrently (default 8 MiB), attaches Windows Job Object / Unix process-group isolation (`proc_*.go`), and reaps child process trees on both timeout/cancel AND normal exit before returning.

### `GeminiProvider` (`internal/provider/gemini.go`)
- `Name() == "gemini"`, `Capabilities() == Capabilities{SupportsReadOnlyTools: true}`.
- Invocation args: `--approval-mode default`, `--allowed-mcp-server-names ""`, `--extensions none`, `-o json`, `-p ""`, plus optional `-m <model>` (validated non-leading-`-`).
  - Residual BAR note (documented until M5 Docker): `gemini 0.29.5` disables write/shell/web-fetch tools in headless default mode and disables MCP/extensions via flags, while BAR tool avoidance for built-in read tools is guided by prompt instructions and isolated to the read-only staged temp dir `ws.Dir`.
- Env filtering: sets `NO_BROWSER=1`, preserves OS runtime/OAuth cache vars (`Path`/`PATH`, `SystemRoot`, `HOME`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `XDG_*`, `TEMP`/`TMP`), and explicitly strips `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_PROJECT_ID`, `GOOGLE_CLOUD_LOCATION`, `GOOGLE_GENAI_USE_VERTEXAI`, `GEMINI_MODEL`.
- Prompt delivery via `stdin`: combines `SystemPrompt`, minified `JSONSchema` output contract (when `len(req.JSONSchema) > 0`), and `UserPrompt`.
- Envelope & error parsing:
  - Decodes `{session_id, response, stats, error}` where `error.code` is `json.RawMessage` (handling both numeric `429` and string `"RESOURCE_EXHAUSTED"`).
  - Classifies 429 / `RESOURCE_EXHAUSTED` / rate-limit / quota → `ErrRateLimited`; 401/403/auth/login → `ErrAuth`; 500/502/503/504/network/transient unavailable → retryable `ErrUnavailable`.
  - Extracts JSON via `ExtractJSONPayload(env.Response)` and validates via `ValidateJSON`; on mismatch, preserves full unstripped `env.Response` in `*SchemaValidationError.RawOutput`.

### Declarative `CustomCLIProvider` (`internal/provider/custom_cli.go`)
- Trusted `config.yaml` only (`provider: cli`); validated strictly in `internal/config`:
  - `binary`: required, non-empty, no NUL (`\x00`) or `\r`/`\n` (permits valid Windows paths like `C:\Program Files (x86)\...`; executed directly via `exec.CommandContext`, never a shell).
  - `args`: optional static CLI args list (and optional `bar_args` / `car_args` if needed, or static `args`; when `supports_read_only_tools == false`, `Invoke` rejects `req.ToolPolicy == ToolPolicyReadOnly` with `secerr.ErrValidation` as defense-in-depth).
  - `model_flag`: optional; if set, must start with `-` and contain no whitespace/NUL; if `model` is set while `model_flag == ""`, fail closed with `secerr.ErrValidation` (never silently ignore `--model`).
  - `output_format`: `raw_json` (default) | `json_envelope` (requires `envelope_field`; `envelope_field` forbidden when `output_format == raw_json`). Top-level key lookup supporting both JSON string values (extracted via `ExtractJSONPayload`) and direct JSON object/array values.
  - `env_allowlist`: optional extra env var names matching `^[A-Za-z_][A-Za-z0-9_]*$` (rejects `=`, `*`, whitespace, empty).
  - Preserves full unstripped `stdout` (or extracted string) in `*SchemaValidationError.RawOutput` on schema mismatch.

### `RetryProvider` (`internal/provider/retry.go`)
- Wraps any `Provider` (preserving `Name()` and `Capabilities()`); does NOT add a second outer timeout wrapper (relies on inner provider's per-attempt `effectiveDeadline` bounded by parent `ctx`).
- Config: `MaxRetries` (default `3`, range `0..10`), `InitialBackoff` (default `2s`, `> 0`), `MaxBackoff` (default `30s`, `>= InitialBackoff`), optional `OnRetry(attempt, maxRetries, delay, err)` hook, injectable `sleep` / `jitter` seams.
- Iterative overflow-safe backoff (`delay = min(delay*2, maxBackoff)`) with concurrency-safe `math/rand/v2` equal jitter strictly bounded by `[delay/2, delay]` (never exceeding `MaxBackoff`).
- Retries ONLY when `IsRetryable(err)` is true (`ErrRateLimited` or retryable `ErrUnavailable`, NEVER permanent local errors like missing binary / bad shim / Ollama 404, and NEVER `ErrAuth`, `ErrTimeout`, `ErrValidation`, `ErrIsolation`, `ErrSchemaValidation`, or `ctx.Err() != nil`).
- If `ctx` cancels or expires during backoff sleep, returns `ctx.Err()` immediately (allowing CLI `TranslateSignalError` to map `SIGINT` → exit `130`).

### Per-Role Routing, Concurrency & Mixed Metadata (`internal/config`, `internal/review`, `internal/cli`)
- **Role keys & inheritance:** `Profile.Roles` keys match `^[a-z0-9-]+$` (charter IDs or `"adjudicator"`). When `RoleOverride.Provider` is empty or equals parent `Profile.Provider`, unspecified fields inherit from parent; when `RoleOverride.Provider` switches to a different provider, parent `Model` and parent provider-specific options do NOT inherit (e.g., `ollama` role must declare its own `model`; `cli` role must declare its own `cli.binary`).
- **CLI `--model` / `--timeout` interaction:** `--timeout` overrides both parent and role timeouts (user asked for an explicit deadline cap); `--model` applies ONLY to roles sharing the parent's provider (never injecting a Claude model name into an Ollama role override).
- **Default `MaxConcurrency`:** Computed after `estimator.Estimate` strictly from active **Stage 2/3** role providers when user didn't explicitly set `--max-concurrency` or `config.max_concurrency`: `1` if any active Stage 2/3 provider is `ollama`, else `3`.
- **Mixed-provider `Result` & `Estimate` metadata:**
  - `Result.Provider`: single name (e.g., `"claude"`) when uniform, or `"mixed (<sorted unique providers>)"` when multiple providers participate.
  - `Result.Model`: single model when all active roles share the same model, or `""` when multiple distinct models participate (so Markdown never prints a misleading single model next to `mixed (...)`).
  - `EstimateSummary` & `EstimateJSON`: add optional `Provider`, `Model`, `Access` fields on `EstimateSelection` / `EstimateSelectionJSON`, optional `Adjudicator` selection entry, and `resolved_access: "mixed"` when CAR `--access auto` mixes tool-capable and inline-only roles (additive and backward-compatible with `schema_version: 1`).

## 7. Agent Post-Brainstorm Decisions
- **Built-in `gemini` profile in `DefaultConfig()`:** Adds `"gemini"` (`provider: gemini`, `timeout: 3m`) alongside `"daytime"`, `"overnight"`, and `"ci"`.
- **Use `--approval-mode default` (not `plan`) for `gemini 0.29.5`:** Verified from `gemini-cli/dist/src/config/config.js:378-383` that `plan` crashes without `experimental.plan: true`, while `default` already enforces headless read-only tool exclusions.
- **Non-retryable permanent `ErrUnavailable` marker:** Prevents 14-second retry storms on missing binaries, bad shims, and Ollama HTTP 404 model-not-found errors.
- **Two-point `--access read-only` validation for mixed profiles:** Validates BAR, default provider, `adjudicator`, and explicit `--charters` pre-staging (`observedWS == ""`), and validates Estimator-selected roles post-estimate (closing `ws` cleanly on failure).
- **No bare `--provider cli`:** Requires a named profile in trusted `config.yaml` (`cli.binary` / `args`).

## 8. Scope / Out of Scope
- **In scope (M4):**
  - Shared `CLIRunner` + Unix `proc_unix.go` `Close()` reaping + `ClaudeProvider` refactor + `GeminiProvider` (`SupportsReadOnlyTools: true`) + declarative trusted-only `CustomCLIProvider` (`cli`) + `ExtractJSONPayload`.
  - `RetryProvider` (bounded jitter backoff for transient `ErrRateLimited` + retryable `ErrUnavailable`, `--max-retries` including `0`, shared mutex-synchronized `stderr`).
  - `Profile.Roles` activation (per-charter + `adjudicator`, env override propagation, cross-provider non-inheritance, mixed-profile `Result`/`Estimate` metadata, `defaultReviewMockConfig` for `mock` roles).
  - Provider-aware `max_concurrency` (`1` for Stage 2/3 `ollama`, `3` for CLIs, `--max-concurrency` override) and `max_repair_retries` (`0..3`, default `1`).
  - `skeptics probe` for `gemini` & `cli` (via `--profile`), generalized CAR probe wording, and `skeptics estimate` per-role preview.
- **Out of scope (deferred to M5–M6):**
  - Docker container packaging, read-only mounts, and container-enforced isolation tests (M5).
  - MCP server mode (M6).
  - Dedicated first-party `codex.go` Go adapter (covered declaratively via `cli` provider).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Strictly acyclic package graph verified by Go compiler + `go vet ./...`.
  - Compile-time interface assertions: `var _ Provider = (*GeminiProvider)(nil)`, `(*CustomCLIProvider)(nil)`, `(*RetryProvider)(nil)`.
  - `GeminiProvider` sets `NO_BROWSER=1`, passes `--approval-mode default --allowed-mcp-server-names "" --extensions none -o json -p ""`, strips all `GEMINI_API_KEY`/`GOOGLE_*`/`GEMINI_MODEL` vars, and enforces non-empty `WorkspaceDir` (`ErrIsolation`).
  - `CustomCLIProvider` rejects NUL/`\r`/`\n` in `binary`, validates `model_flag` / `env_allowlist` / `envelope_field`, rejects `model` when `model_flag == ""`, and rejects `ToolPolicyReadOnly` when `SupportsReadOnlyTools == false`.
  - Trust-boundary guards: repo-local `skeptics.yaml` rejects `max_concurrency`, `max_repair_retries`, `retry`, `gemini`, `cli`, `roles` with `secerr.ErrTrustBoundary` (exit `3`).
  - `ValidateCharterPromptBudget` remains unconditional across all providers.
  - Shared mutex-synchronized `stderr` writer between `RetryProvider.OnRetry` and `review.diagLogger` (verified under `-race`).
  - Two-point `--access read-only` guard (pre-staging `observedWS == ""` + post-estimate clean `ws.Close()`).
- **Tests:**
  - `internal/provider`:
    - `gemini_test.go` (`TestHelperProcess`): args, `NO_BROWSER=1`, env stripping, polymorphic `error.code` (numeric `429` & string `"RESOURCE_EXHAUSTED"`), `ExtractJSONPayload` (plain JSON, ` ```json `, ` ```JSON `, untagged ` ``` `, CRLF, inner fences preserved), `SchemaValidationError.RawOutput` preservation, error classification, empty `WorkspaceDir` → `ErrIsolation`, process-tree reaping.
    - `custom_cli_test.go` (`TestHelperProcess`): `raw_json` & `json_envelope` (string & object values), `model_flag`, `env_allowlist`, `ToolPolicyReadOnly` rejection when `SupportsReadOnlyTools == false`, missing binary → non-retryable `ErrUnavailable`, empty `WorkspaceDir` → `ErrIsolation`.
    - `retry_test.go`: retries transient `ErrRateLimited` & retryable `ErrUnavailable` with overflow-safe bounded jitter backoff; fails fast (1 attempt) on permanent `ErrUnavailable` (missing binary, Ollama 404), `ErrAuth`, `ErrTimeout`, `ErrValidation`, `ErrIsolation`, `ErrSchemaValidation`; aborts backoff immediately on `ctx.Done()`; concurrent `-race` invocation test.
    - `claude_test.go`: full non-regression after refactoring onto `CLIRunner`.
  - `internal/config`: `gemini`/`cli` providers, built-in `gemini` profile, `applyEnvOverrides` propagating `OLLAMA_HOST`/`SKEPTICS_CLAUDE_BINARY`/`SKEPTICS_GEMINI_BINARY` into `Profile.Roles`, cross-provider `RoleOverride` non-inheritance (`claude` parent + `ollama` role without `model` fails validation), `max_concurrency` (`*int`), `retry` (`*int` `max_retries` `0..10`, `*time.Duration` backoff `> 0` & `initial <= max`), `--max-retries 0` CLI override, `max_repair_retries` (`0..3`), and repo-local `skeptics.yaml` rejecting all new keys with `ErrTrustBoundary`.
  - `internal/review`: `RoleProviders` routing, mixed-capability CAR run (`claude`-like + `ollama`-like with upfront `InlinePack(0)` pre-check & warning propagation), `--access read-only` rejection on mixed profile, `MaxRepairRetries` (`0`, `1`, `2` feeding latest error/output, invalid `<0`/`>3`), `Result.Provider` (`"mixed (...)"`) & `Result.Model` (`""` on multi-model), concurrent `RetryProvider` + `review.Run` `-race` test.
  - `internal/cli`: `--max-concurrency` & `--max-retries` (`0` allowed, `<0` rejected), Stage 2/3 provider-aware default concurrency, `mixed` profile end-to-end in `review` & `estimate` (including `adjudicator` and `resolved_access: "mixed"`), two-point `--access read-only` tests (pre-staging `observedWS == ""` and post-estimate clean cleanup), `probe --provider gemini` & `--profile <cli|mixed>`, `--provider cli` without profile → `ErrValidation`.
  - **Smoke tests:**
    - Offline: `skeptics probe`, `skeptics estimate`, and `skeptics review` with `--profile ci` and a synthetic `mixed` profile.
    - Live-provider smoke (local DoD): `skeptics probe --provider gemini` + live `skeptics review --profile gemini --mode bar --target docs/prd.md --max-reviewers 2` verifying real Google OAuth auth, `--approval-mode default`, JSON envelope extraction, and schema validation end-to-end.

## 10. Definition of Done

M4 is done when a user can run reviews across `claude`, `gemini`, `ollama`, and custom YAML-defined CLIs — including `mixed` per-role panels — with reliable concurrency caps and automatic rate-limit recovery:

### User-Facing Outcomes (Must Be Observable & Verified)
- [ ] **`gemini` CLI works end-to-end on subscription OAuth:** `skeptics probe --provider gemini` and `skeptics review --profile gemini` run cleanly with `NO_BROWSER=1` and stripped `GEMINI_API_KEY`/`GOOGLE_*` env vars, extract structured JSON from `gemini -o json`, and produce a valid 3-tier Markdown report.
- [ ] **Generic declarative `cli` provider works from trusted `config.yaml`:** A user can define a `provider: cli` profile in trusted `config.yaml` without modifying Go code, and untrusted repo-local `skeptics.yaml` cannot define or alter it (exit `3`).
- [ ] **Mixed per-role/charter routing works cleanly:** A `mixed` profile assigning distinct providers/models to specific charters and/or `adjudicator` runs end-to-end in `skeptics review` and previews per-role provider/model/access (including `adjudicator`) accurately in `skeptics estimate`, respecting per-role capabilities under `--access auto` and failing closed under `--access read-only` if any active role lacks read-only tools.
- [ ] **Reliability controls prevent rate-limit & GPU meltdowns:** Stage 2/3 provider-aware concurrency caps (`1` for `ollama`, `3` for CLIs) and `--max-concurrency` bound parallel execution; transient `ErrRateLimited` and retryable `ErrUnavailable` errors retry automatically with bounded jitter backoff and `-race`-safe `stderr` diagnostics, while permanent local errors (missing binary, Ollama 404) and non-retryable errors (`ErrAuth`, `ErrTimeout`, `ErrValidation`, `ErrIsolation`, `SIGINT`) fail fast immediately.
- [ ] **Live-provider smoke check passed:** Verified locally against the installed `gemini 0.29.5` CLI (`skeptics probe --provider gemini` and a live `skeptics review` run).

### Engineering & Release Gates
- [ ] All planned stages implemented and reviewed with zero weakened tests or guards.
- [ ] `go vet ./...`, `go test -count=1 ./...` (and `-race` in CI), and cross-platform Linux build check pass cleanly.
- [ ] `context.md` updated in every touched package (`internal/config`, `internal/provider`, `internal/review`, `internal/cli`).
- [ ] GitHub CI green on `ubuntu-latest` and `windows-latest`, and Issue `#5` updated/closed.
