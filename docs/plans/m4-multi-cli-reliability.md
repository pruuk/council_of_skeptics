# Plan: M4 — Multi-CLI Expansion & Reliability Controls

- **Spec:** [docs/specs/m4-multi-cli-reliability.md](../specs/m4-multi-cli-reliability.md)
- **Issue / Epic:** `#5` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan builds M4 in 5 discrete, independently reviewable Red/Green/Refactor stages with **zero new external `go.mod` dependencies** and **zero new internal packages**, keeping `go vet ./... && go test -count=1 ./...` **100% green at the end of every stage**:
1. **Stage 1:** Shared `CLIRunner`, generalized `resolveCLIBinary`, hardened Unix `proc_unix.go` `Close()` reaping, permanent non-retryable error marker (`IsRetryable`), `ExtractJSONPayload`, and `ClaudeProvider` refactor (`internal/provider`).
2. **Stage 2:** `GeminiProvider`, declarative `CustomCLIProvider`, `RetryProvider` (overflow-safe bounded jitter backoff), and `factory.New` wiring (`internal/provider`).
3. **Stage 3:** Multi-CLI, `Profile.Roles` field-level merging + unified `ResolveRole`/`Validate`, `applyEnvOverrides` role propagation, `RetryConfig`, `MaxConcurrency`, and `MaxRepairRetries` (`internal/config`).
4. **Stage 4:** Per-role `RoleProviders` routing, multi-attempt repair loop, mixed-capability `InlinePack(0)` pre-check, mixed `Result`/`EstimateSummary` metadata, and `internal/report` tests (`internal/review`, `internal/report`).
5. **Stage 5:** Shared mutex-synchronized `stderr` writer, `--max-concurrency`/`--max-retries`, `MaxRepairRetries` & `toEstimateSummary` wiring, two-point mixed `--access read-only` guard, Stage 2/3 default concurrency, `estimate` per-role preview, and `probe` `gemini`/`cli`/`mixed` support (`internal/cli`).

**Package dependency graph (unchanged, strictly acyclic):**
`cmd/skeptics` → `internal/cli` → `{internal/config, internal/evidence, internal/provider, internal/charter, internal/estimator, internal/review, internal/report, internal/secerr}`;
`internal/provider` imports ONLY `internal/secerr`, stdlib, `santhosh-tekuri/jsonschema/v6`, and `golang.org/x/sys/windows`.

**Shared helpers & unification targets:**
- `internal/provider/cli_runner.go` — Single headless subprocess engine (generalized `resolveCLIBinary`, shared `baseCLIEnvAllowlist`, Job Object / Unix process-group reaping, bounded stdout/stderr, timeout/cancel) shared by `ClaudeProvider`, `GeminiProvider`, and `CustomCLIProvider`.
- `internal/provider/schema.go` (`ExtractJSONPayload`) — Single safe JSON fence extractor shared by `GeminiProvider` and `CustomCLIProvider`.
- `internal/provider/retry.go` (`RetryProvider` + `IsRetryable`) — Single decorator wrapping any `Provider` cleanly.
- `internal/config/config.go` (`Profile.ResolveRole`) — Single role-inheritance resolver shared by `Profile.Validate` and `internal/cli`.
- `internal/cli/bootstrap.go` (`syncWriter`, `profileToProviderConfig`, `prepareReviewPanel`) — Single mutex-synchronized `stderr` writer and unified provider/panel bootstrap across `review`, `estimate`, and `probe`.

---

## Stage 1: Shared `CLIRunner`, Generalized `resolveCLIBinary`, Unix Reaping, `IsRetryable` & `ExtractJSONPayload` (`internal/provider`)
**Files touched:** `internal/provider/provider.go`, `internal/provider/cli_runner.go`, `internal/provider/proc_unix.go`, `internal/provider/schema.go`, `internal/provider/shim.go`, `internal/provider/shim_windows.go`, `internal/provider/shim_other.go`, `internal/provider/ollama.go`, `internal/provider/claude.go`, `internal/provider/schema_test.go`, `internal/provider/claude_test.go`, `internal/provider/ollama_test.go`

1. **Red (Tests & Guards First)**
   - Guards:
     - **Permanent non-retryable marker (`provider.go`):** `markNonRetryable(err error) error` (preserving `errors.Is(err, ErrUnavailable)`) + exported `IsRetryable(err error) bool` returning `true` ONLY when `(errors.Is(err, ErrRateLimited) || errors.Is(err, ErrUnavailable))` AND NOT marked non-retryable AND NOT `ErrAuth`/`ErrTimeout`/`ErrValidation`/`ErrIsolation`/`ErrSchemaValidation`/`context.Canceled`/`context.DeadlineExceeded`/`secerr.ErrTrustBoundary`/`secerr.ErrInterrupted`.
     - Mark permanent local setup errors non-retryable: missing binary / bad `.cmd` shim in `shim.go`, `shim_windows.go`, `shim_other.go`, `cli_runner.go` (`cmd.Start()` `exec.ErrNotFound`/`os.ErrNotExist`), AND Ollama HTTP 404 model-not-found in `ollama.go:208`.
     - **Generalized `resolveCLIBinary(binary, defaultBinary string)` (`shim_windows.go`, `shim_other.go`):** Replaces hardcoded `"claude"` fallback and error strings so `claude`, `gemini`, and `cli` report their own binary names cleanly.
     - **Hardened Unix process-group reaping (`proc_unix.go`):** Guard `r.cmd.Process == nil || r.cmd.Process.Pid <= 0` before `syscall.Kill(-pid, SIGKILL)`, track `killed atomic.Bool` so `Kill()` is idempotent, and invoke `Kill()` in `Close()` (if not already killed) to reap orphaned grandchildren on normal exit too.
     - **`ExtractJSONPayload(text string) []byte` (`schema.go`):** Trim whitespace; if `json.Valid(trimmed)` return as-is (never corrupting JSON strings containing inner code fences!); else unwrap a single markdown code fence (` ```json `, ` ```JSON `, or untagged ` ``` `, handling `\n` and `\r\n`, including brief leading/trailing prose around a single fenced JSON block); fallback to `trimmed`.
     - **`CLIRunner` (`cli_runner.go`):** Shared `baseCLIEnvAllowlist` (unifying `claudeEnvAllowlist` + `SYSTEMDRIVE`), `filterCLIEnv(baseEnv, extraAllow, denylist, extraSet)`, and `runCLISubprocess(ctx, cliRunRequest) (cliRunResult, error)` encapsulating `ProviderName`, `WorkspaceDir != ""` guard (`secerr.ErrIsolation`), binary/shim resolution, env filtering, `stdin` piping, `boundedWriter` stdout/stderr capture, Job Object / process-group setup + reap before return, and timeout/cancel classification.
   - Failing tests:
     - `schema_test.go`: `TestExtractJSONPayload` (plain JSON, JSON containing inner triple backticks preserved untouched, ` ```json ` fence, ` ```JSON ` fence, untagged ` ``` ` fence, CRLF endings, prose + single fenced JSON block, invalid text fallback).
     - `ollama_test.go`: assert Ollama 404 model-not-found satisfies `errors.Is(err, ErrUnavailable)` AND `!IsRetryable(err)`, while 503/connection-refused satisfies `IsRetryable(err)`.
     - `claude_test.go`: assert missing binary satisfies `errors.Is(err, ErrUnavailable)` AND `!IsRetryable(err)`; assert `IsRetryable` excludes `context.Canceled`/`context.DeadlineExceeded`/`secerr.ErrTrustBoundary`; full existing `claude_test.go` suite passes unchanged after refactoring onto `CLIRunner`.
   - Interface / pseudocode:
     ```go
     // internal/provider/provider.go
     func IsRetryable(err error) bool

     // internal/provider/schema.go
     func ExtractJSONPayload(text string) []byte

     // internal/provider/cli_runner.go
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
     }
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily remove `json.Valid(trimmed)` short-circuit in `ExtractJSONPayload` and drop `markNonRetryable` on Ollama 404; verify `schema_test.go` (inner-fence JSON test) and `ollama_test.go` (`!IsRetryable`) fail immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement `IsRetryable` / `markNonRetryable`, `resolveCLIBinary`, `ExtractJSONPayload`, hardened `proc_unix.go`, and `cli_runner.go`, and refactor `claude.go` onto `cli_runner.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...` + Linux cross-compile check on `internal/provider`.
4. **Refactor & Stage Exit**
   - Verify zero duplicated subprocess/`boundedWriter` code remains in `claude.go`.

---

## Stage 2: `GeminiProvider`, `CustomCLIProvider`, `RetryProvider` & Factory (`internal/provider`)
**Files touched:** `internal/provider/gemini.go`, `internal/provider/gemini_test.go`, `internal/provider/custom_cli.go`, `internal/provider/custom_cli_test.go`, `internal/provider/retry.go`, `internal/provider/retry_test.go`, `internal/provider/factory.go`, `internal/provider/factory_test.go`, `internal/provider/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - Compile-time interface assertions: `var _ Provider = (*GeminiProvider)(nil)`, `(*CustomCLIProvider)(nil)`, `(*RetryProvider)(nil)`.
     - Shared `buildStdinPrompt(req InvokeRequest, barNoToolsHint bool) (string, error)` helper (in `cli_runner.go`) validating/minifying `req.JSONSchema` (`secerr.ErrValidation` on invalid JSON) and combining `SystemPrompt`, minified `JSONSchema` contract, and `UserPrompt` — reused by both `GeminiProvider` and `CustomCLIProvider`.
     - **`GeminiProvider` (`gemini.go`):**
       - `Name() == "gemini"`, `Capabilities() == Capabilities{SupportsReadOnlyTools: true}`.
       - Args: `--approval-mode default`, `--allowed-mcp-server-names ""`, `--extensions none`, `-o json`, `-p ""`, plus optional `-m <model>` (reject leading `-`).
       - Env: uses `baseCLIEnvAllowlist`, sets `NO_BROWSER=1`, explicitly denies `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_PROJECT_ID`, `GOOGLE_CLOUD_LOCATION`, `GOOGLE_GENAI_USE_VERTEXAI`, `GEMINI_MODEL`.
       - Envelope: `{session_id, response, stats, error: {type, message, code json.RawMessage}}` — handles numeric `429` AND string `"RESOURCE_EXHAUSTED"` → `ErrRateLimited`; 401/403/auth/login → `ErrAuth`; 5xx/network/transient → retryable `ErrUnavailable`.
       - Schema validation: `ExtractJSONPayload(env.Response)` → `ValidateJSON`; on failure returns `*SchemaValidationError{RawOutput: env.Response, Cause: err}` (preserving full unstripped response).
     - **`CustomCLIProvider` (`custom_cli.go`):**
       - `Name() == "cli"`, `Capabilities() == Capabilities{SupportsReadOnlyTools: p.supportsReadOnlyTools}`.
       - Validates `Binary` (non-empty, no `\x00`/`\r`/`\n`; allows Windows spaces/parentheses), `ModelFlag` (if set: matches `^--?[A-Za-z0-9][A-Za-z0-9_-]*$`; if `model != ""` and `ModelFlag == ""` → `secerr.ErrValidation`; rejects `strings.HasPrefix(model, "-")`), `OutputFormat` (`""`/`raw_json` or `json_envelope`; `EnvelopeField` required iff `json_envelope`), `EnvAllowlist` (`^[A-Za-z_][A-Za-z0-9_]*$`).
       - Uses `baseCLIEnvAllowlist` + `EnvAllowlist` with **empty** denylist (so trusted `cli.env_allowlist` can pass e.g. `OPENAI_API_KEY` while all unallowlisted host vars stay excluded).
       - Rejects `req.ToolPolicy == ToolPolicyReadOnly` when `!SupportsReadOnlyTools` (`secerr.ErrValidation`) and empty `WorkspaceDir` (`secerr.ErrIsolation`).
       - Delivers prompt via `buildStdinPrompt` on `stdin`; classifies non-zero exit / stderr (`429`/`rate limit` → `ErrRateLimited`, `401`/`403`/`unauthorized` → `ErrAuth`, `502`/`503`/`504`/unavailable → retryable `ErrUnavailable`); `json_envelope` extracts top-level `EnvelopeField` (both JSON string via `ExtractJSONPayload` and direct JSON object/array) preserving full raw output in `*SchemaValidationError.RawOutput`.
     - **`RetryProvider` (`retry.go`):**
       - `NewRetryProvider(inner Provider, cfg RetryConfig) (*RetryProvider, error)` validates `inner != nil`, `MaxRetries ∈ [0,10]` (never overwriting explicit `0`), `InitialBackoff > 0`, `MaxBackoff >= InitialBackoff`.
       - Preserves inner `Name()` and `Capabilities()`; does NOT add an outer timeout wrapper.
       - Overflow-safe iterative backoff (`if delay >= maxBackoff/2 { delay = maxBackoff } else { delay *= 2 }`) + concurrency-safe `math/rand/v2` equal jitter with `span := int64(delay - half); if span > 0` strictly bounded in `[delay/2, delay]`.
       - Retries ONLY when `IsRetryable(err) && ctx.Err() == nil`; aborts backoff immediately on `ctx.Done()` returning `ctx.Err()`.
     - **`factory.go` (`New`):** Adds `"gemini"` and `"cli"` (returning `secerr.ErrValidation` if `cfg.Provider == "cli" && cfg.CLI == nil`).
   - Failing tests:
     - `gemini_test.go` (`TestHelperProcess`): BAR/CAR args, `NO_BROWSER=1`, env stripping, polymorphic `error.code` (numeric `429` & string `"RESOURCE_EXHAUSTED"`), fenced JSON extraction + `SchemaValidationError.RawOutput` preservation, `ErrAuth`, retryable `ErrUnavailable`, missing binary → `!IsRetryable`, empty `WorkspaceDir` → `ErrIsolation`.
     - `custom_cli_test.go` (`TestHelperProcess`): `raw_json`, `json_envelope` (string & object values), `model_flag` + error when `model` set without `model_flag` + leading `-` model rejected, `env_allowlist` allowing explicit key while stripping unallowlisted vars, `ToolPolicyReadOnly` rejection when `SupportsReadOnlyTools == false`, Windows path with spaces/parens accepted, missing binary → `!IsRetryable`, empty `WorkspaceDir` → `ErrIsolation`.
     - `retry_test.go`: retries `ErrRateLimited` & retryable `ErrUnavailable`, succeeds on attempt 3, caps delay at `MaxBackoff` without `int64` overflow (including large `MaxBackoff`), fails fast (1 attempt) on non-retryable `ErrUnavailable` / `ErrAuth` / `ErrTimeout` / `ErrValidation` / `ErrIsolation` / `ErrSchemaValidation`, aborts sleep immediately on `ctx.Done()`, `MaxRetries: 0` runs exactly once, concurrent `-race` test.
     - `factory_test.go`: constructs `gemini` and `cli` providers, rejects `cli` with `CLI == nil` or invalid config.
2. **Deliberate Break / Stress Check**
   - Temporarily remove `GEMINI_API_KEY` from the denylist in `gemini.go`, allow `ToolPolicyReadOnly` when `!SupportsReadOnlyTools` in `custom_cli.go`, and retry `ErrAuth` in `retry.go`; confirm `go test -count=1 ./internal/provider` fails immediately on all three. Restore.
3. **Green (Minimal Implementation)**
   - Implement `buildStdinPrompt`, `gemini.go`, `custom_cli.go`, `retry.go`, and `factory.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Update `internal/provider/context.md`.

---

## Stage 3: Multi-CLI, Roles, Retry & Reliability Config (`internal/config`)
**Files touched:** `internal/config/config.go`, `internal/config/load.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `internal/config/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - `ProviderType`: add `ProviderGemini = "gemini"` and `ProviderCLI = "cli"`.
     - New option structs: `GeminiOptions{Binary string}`, `CustomCLIOptions{Binary, Args, ModelFlag, OutputFormat, EnvelopeField, SupportsReadOnlyTools, EnvAllowlist}` (with `customCLIOptionsRaw` using `*bool` for `SupportsReadOnlyTools` so field-level merging preserves explicit `false` vs unset), `RetryConfig{MaxRetries int, InitialBackoff time.Duration, MaxBackoff time.Duration}` (`retryConfigRaw` using `*int` / `*time.Duration`).
     - **`mergeTrustedConfig` returns `error`:** Immediately rejects explicit `*raw.MaxConcurrency <= 0`, explicit `*roleRaw.Timeout <= 0`, explicit `*retryRaw.InitialBackoff <= 0`, and explicit `*retryRaw.MaxBackoff <= 0` with `secerr.ErrValidation` (never losing explicit `0` when copying into `int`/`time.Duration`!).
     - `Config` additions (trusted layers ONLY, NEVER in `repoConfigRaw`):
       - `MaxConcurrency int` (`yaml:"max_concurrency,omitempty"`, `0` = unset / provider-aware default in CLI).
       - `MaxRepairRetries int` (`yaml:"max_repair_retries,omitempty"`, `*int` in `trustedConfigRaw`, default `1`, valid range `0..3`).
       - `Retry RetryConfig` (`yaml:"retry,omitempty"`, defaults: `MaxRetries: 3`, `InitialBackoff: 2s`, `MaxBackoff: 30s`; valid: `MaxRetries ∈ [0,10]`, `InitialBackoff > 0`, `MaxBackoff >= InitialBackoff`).
     - Built-in `"gemini"` profile in `DefaultConfig()` (`Provider: ProviderGemini`, `Timeout: 3 * time.Minute`).
     - `RoleOverride`: add `Gemini GeminiOptions`, `CLI CustomCLIOptions`; validate role keys against `^[a-z0-9-]+$` (charter IDs or `"adjudicator"`); implement `Profile.ResolveRole(role string) Profile` (same-provider roles inherit unset fields from parent; cross-provider roles do NOT inherit parent `Model` or provider options); **unify `Profile.Validate`** to validate role keys + raw fields AND validate `p.ResolveRole(rName)` (single source of truth for cross-provider `ollama` model and `cli.binary` / `model_flag` rules!).
     - `applyEnvOverrides`: add `SKEPTICS_GEMINI_BINARY`, and propagate `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`, `SKEPTICS_GEMINI_BINARY` into **both** top-level `Profile` AND every `Profile.Roles` entry whose **effective provider** matches!
     - `CLIOverrides`: add `MaxConcurrency int` (check `!= 0` so negative values fail `Validate()`, matching `MaxReviewers`) and `MaxRetries *int` (so `--max-retries 0` overrides `config.yaml`'s `3`); `--timeout` overrides both parent and role timeouts; `--model` applies ONLY to parent and roles whose effective provider equals parent's provider (never leaking into cross-provider roles).
     - Untrusted repo-local `skeptics.yaml` rejects `max_concurrency`, `max_repair_retries`, `retry`, `gemini`, `cli`, `roles` with `secerr.ErrTrustBoundary`.
   - Failing tests in `internal/config/config_test.go`:
     - Built-in `"gemini"` profile + `DefaultConfig()` retry/repair defaults.
     - `SKEPTICS_GEMINI_BINARY`, `SKEPTICS_CLAUDE_BINARY`, `OLLAMA_HOST` propagation into `Profile.Roles` (both explicit-provider and inherited-provider roles).
     - Cross-provider `RoleOverride` non-inheritance (`parent: claude, model: sonnet` → `role: ollama, model: ""` fails `ErrValidation`; `ResolveRole` drops parent `Model`/`Claude` options on provider switch; same-provider role preserves `SupportsReadOnlyTools: true` via `*bool`).
     - Explicit `roles.<k>.timeout: 0s` and `-1s` → `ErrValidation`; invalid role key (`"Bad_Key"`) → `ErrValidation`.
     - `CLIOverrides` `--model` (applies only to parent + same-provider roles, never cross-provider roles), `--timeout` (overrides both parent and roles), `MaxRetries = ptr(0)` overriding YAML `3`, `MaxConcurrency = -1` → `ErrValidation`.
     - `CustomCLIOptions` validation (`binary` NUL/newline, `model_flag`, `output_format`/`envelope_field`, `env_allowlist`, `model` without `model_flag`).
     - `max_concurrency: 0` → `ErrValidation`; `max_repair_retries: 0..3` valid, `-1`/`4` → `ErrValidation`; `retry.max_retries: 0` overrides default `3`, `11` → `ErrValidation`, `initial_backoff: 0s` / `max_backoff: 0s` / `initial_backoff > max_backoff` → `ErrValidation`.
     - Repo-local `skeptics.yaml` rejecting all new keys with `secerr.ErrTrustBoundary`.
2. **Deliberate Break / Stress Check**
   - Temporarily allow parent `claude` `model` to satisfy an `ollama` role in `ResolveRole`/`Validate` and skip `Profile.Roles` in `applyEnvOverrides`; verify `config_test.go` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement Stage 3 in `internal/config/{config.go,load.go,validate.go}`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Update `internal/config/context.md`.

---

## Stage 4: Per-Role Routing, Multi-Repair & Mixed Metadata (`internal/review`, `internal/report`)
**Files touched:** `internal/review/types.go`, `internal/review/normalize.go`, `internal/review/orchestrator.go`, `internal/review/orchestrator_test.go`, `internal/review/context.md`, `internal/report/report_test.go`, `internal/report/context.md`

1. **Red (Tests & Guards First)**
   - Guards in `internal/review`:
     - `RoleProvider{Provider provider.Provider, Model string, Timeout time.Duration}` + `Request.RoleProviders map[string]RoleProvider` (keyed by charter ID or `"adjudicator"`; absent or `Provider == nil` falls back to `req.Provider`/`req.Model`/`req.Timeout`; `rp.Timeout < 0` → `secerr.ErrValidation`).
     - `Request.MaxRepairRetries *int`: `nil` defaults to `1`; validated in `validateRequest` to `[0, 3]` (`secerr.ErrValidation`).
     - `validateRequest`: validates `ResolveToolPolicy` for **every** active charter AND `"adjudicator"` against its resolved `RoleProvider`; keeps `ValidateCharterPromptBudget` **unconditional** across all charters.
     - **Upfront `InlinePack(0)` pre-check:** Runs whenever **any** active role (selected charter OR `"adjudicator"`) resolves to `ToolPolicyNone` (so mixed CAR runs with 1 `ollama` role capture inline truncation warnings and fail fast on inline budget errors!).
     - **Multi-attempt repair loop (`invokeWithRepair`):** Runs up to `maxRepairRetries` attempts (`0` skips repair cleanly without logging `repair_retry` or saying `"after repair retry"`); each attempt feeds the **latest** validation error and extracted raw output into the next repair prompt; runtime/transport/cancellation errors on any attempt still fail fast immediately.
     - **Per-role diagnostics & mixed `Result` metadata:** Every `diagLogger` call (Stage 2, Stage 3, Stage 4, and repair) logs the resolved role's provider name and model (and all-Stage-2-unrepairable logs the aggregate provider summary). `Result.Provider` is `"<name>"` if all active roles share one provider, else `"mixed (<sorted unique names>)"`; `Result.Model` is `"<model>"` if all active roles share one non-empty model (preserving runtime-observed `resp.Model` when `req.Model == ""` on uniform runs), else `""`.
     - **`EstimateSummary` additive fields:** Add optional `Provider`, `Model`, `Access` (`omitempty`) on `EstimateSelection`, and `Adjudicator *EstimateSelection` (`omitempty`) on `EstimateSummary`. In `cloneEstimateSummary` (`normalize.go`), clone `Adjudicator` **before** any `len(in.Selected) == 0` early return, copy `Provider`/`Model`/`Access` on all selections and `Adjudicator`, and normalize all `MatchedSignals` slices to non-nil `[]`.
   - Guards in `internal/report`:
     - `report/markdown.go` already omits `(\`%s\`)` when `norm.Model == ""`; verify with explicit tests alongside additive `schema_version: 1` `estimate` JSON round-trip.
   - Failing tests:
     - `orchestrator_test.go`: `RoleProviders` routing across **Stage 2, Stage 3, AND Stage 4** (distinct providers per charter + `adjudicator`), mixed-capability CAR run (`SupportsReadOnlyTools: true` + `false` verifying upfront `InlinePack(0)` warnings propagate!), `AccessReadOnly` failing when ONLY `"adjudicator"` lacks read-only tools, `MaxRepairRetries` = `0` (no repair), `1`, `2` (feeds attempt #1's error into attempt #2), `-1`/`4` → `ErrValidation`, `Result.Provider` (`"mixed (claude, ollama)"`) + `Result.Model == ""`, single-provider multi-model (`Result.Provider == "claude"`, `Result.Model == ""`), uniform `req.Model == ""` preserving `resp.Model`, `NormalizeResult` cloning `Adjudicator` even when `Selected` is empty, concurrent `RetryProvider` + `review.Run` `-race` test using a shared mutex-wrapped `stderr`.
     - `report_test.go`: mixed `Result.Provider` with `Result.Model == ""` renders cleanly without empty parens; `EstimateSummary.Adjudicator` and per-selection `Provider`/`Model`/`Access` round-trip in JSON with non-nil `[]`.
2. **Deliberate Break / Stress Check**
   - Temporarily run upfront `InlinePack(0)` only on `req.Provider` (ignoring `RoleProviders`) and allow `MaxRepairRetries = 5`; confirm `orchestrator_test.go` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement Stage 4 in `internal/review/`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 5: CLI Reliability Flags, Mixed Profiles, Shared `stderr` Sync, `estimate` & `probe` (`internal/cli`)
**Files touched:** `internal/cli/bootstrap.go`, `internal/cli/review.go`, `internal/cli/estimate.go`, `internal/cli/probe.go`, `internal/cli/review_test.go`, `internal/cli/estimate_test.go`, `internal/cli/cli_test.go`, `internal/cli/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - **Shared `syncWriter` (`bootstrap.go`):** Mutex-synchronized `io.Writer` created once in `runReview` / `runProbe`, passed into `reviewPanelOptions.Stderr` (for `RetryProvider.OnRetry` formatted `[skeptics] stage=retry ...`) AND `review.Request.Stderr` (zero `-race` races).
     - **Provider config unification (`bootstrap.go`):**
       - Update `--provider` flag help text to include `gemini` (`claude, gemini, ollama, or mock`).
       - Reject bare `--provider cli` uniformly in `providerFlags.validate` (`secerr.ErrValidation`, guarding `review`, `estimate`, and `probe`).
       - Extract shared `profileToProviderConfig(p config.Profile)` mapping `Claude`, `Ollama`, `Gemini.Binary`, and `CLI` (`*provider.CustomCLIConfig`) for both parent profiles and `Profile.Roles`, and add `case config.ProviderGemini:` in `resolveProviderConfig` (reading `SKEPTICS_GEMINI_BINARY` and `defaults["gemini"].Timeout`).
     - **Reliability flags (`--max-concurrency`, `--max-retries`):**
       - `fs.Visit` rejects `--max-concurrency <= 0` and `--max-retries < 0` (`secerr.ErrValidation`), while allowing `--max-retries 0` (passed as `*int` in `CLIOverrides`).
     - **Per-role provider construction, `defaultReviewMockConfig` & `MaxRepairRetries` wiring:**
       - `prepareReviewPanel` resolves `adjudicator` + all role overrides from `Profile.Roles` via `profile.ResolveRole(role)`, wraps every constructed provider in `provider.NewRetryProvider` (with `syncWriter` `OnRetry`), and attaches `defaultReviewMockConfig(selectedIDsFn)` to **every** `mock` provider (both parent and `mock` roles!).
       - `runReview` wires `MaxRepairRetries: &panel.loaded.cfg.MaxRepairRetries`, `RoleProviders: panel.roleProviders`, `MaxConcurrency: panel.maxConcurrency`, and `Stderr: syncStderr` into `review.Request`.
       - Update `toEstimateSummary` (`bootstrap.go:611`) to populate per-selection `Provider`/`Model`/`Access` and `Adjudicator` so `review --json-out` includes full mixed-profile estimate metadata!
     - **Two-point `--access read-only` validation:**
       - Pre-staging (`observedWS == ""`): validates BAR (`ErrIsolation`), default provider, `adjudicator` role provider, and any explicit `--charters` role providers.
       - Post-estimate (inside `prepareReviewPanel`, calling `_ = ws.Close()` directly on failure so even `--keep-stage` never leaks temp dirs): validates every Estimator-selected charter's resolved role provider.
     - **Stage 2/3 provider-aware default `MaxConcurrency`:** If neither `--max-concurrency` nor `config.max_concurrency` was explicitly set, inspect active **Stage 2/3** selected charters' resolved `ProviderConfig.Provider`: `1` if any is `"ollama"`, else `3`.
     - **`skeptics estimate` (`estimate.go`):** Computes `EstimateJSON.Provider` (`"mixed (<sorted unique>)"` from `Selected` + `Adjudicator` only), sets `ResolvedAccess: "mixed"` when CAR `--access auto` mixes `read-only` and `inline` roles, adds per-selection `Provider`/`Model`/`Access` and `Adjudicator *EstimateSelectionJSON`, and formats them cleanly in `writeEstimateText`.
     - **`skeptics probe` (`probe.go`):** Supports `--provider gemini`, `--profile <gemini|cli|mixed>` (probing default provider), `--max-retries`, wraps provider in `RetryProvider`, and generalizes CAR probe prompt from `"Use your Read tool"` to `"Use your file-reading tool"`.
   - Failing tests in `review_test.go`, `estimate_test.go`, `cli_test.go`:
     - `mixed` profile end-to-end in `review` (per-role routing, `Result.Provider`, `--json-out` asserting `estimate.selected[*].{provider,model,access}` + `estimate.adjudicator`, `RetryProvider` retry + `stderr` log).
     - `mixed` profile in `estimate` (text + `--json`: `provider: "mixed (...)"`, `resolved_access: "mixed"`, per-role fields + `adjudicator`).
     - Two-point `--access read-only`: pre-staging failure (`observedWS == ""`) when `adjudicator` or explicit `--charters` uses `ollama`; post-estimate failure (workspace closed even with `--keep-stage`) when Estimator dynamically selects an `ollama`-overridden specialist.
     - Default `MaxConcurrency` end-to-end (`1` when Stage 2/3 has `ollama`, `3` when Stage 2/3 is `claude`/`gemini` even if `adjudicator` is `ollama`, overridden by `--max-concurrency 2`) and `max_repair_retries: 0` from config disabling repair in `runReview`.
     - `--max-retries 0` overrides `config.yaml` `retry.max_retries: 3`; `--max-retries -1` and `--max-concurrency 0` fail with `ErrValidation`.
     - `probe --provider gemini`, `probe --profile <custom-cli>`, `probe --profile <mixed>`, `probe --max-retries 0` (vs default retries), `--provider cli` → `ErrValidation`, CAR probe prompt uses `"Use your file-reading tool"`.
2. **Deliberate Break / Stress Check**
   - Temporarily omit `defaultReviewMockConfig` on `mock` role overrides and skip pre-staging `--access read-only` validation on `adjudicator`; confirm `review_test.go` and `estimate_test.go` fail immediately (including `observedWS == ""`). Restore.
3. **Green (Minimal Implementation)**
   - Implement Stage 5 in `internal/cli/`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Run `go mod tidy` and verify zero diff to `go.mod`/`go.sum`.
   - Update `internal/cli/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test (local, Windows `pwsh`):**
  - `go vet ./...`
  - `go test -count=1 ./...`
  - Cross-platform Linux compile check:
    ```pwsh
    $env:GOOS="linux"; $env:GOARCH="amd64"
    go vet ./...
    foreach ($pkg in (go list ./...)) { go test -c -o NUL $pkg; if ($LASTEXITCODE -ne 0) { break } }
    Remove-Item Env:GOOS, Env:GOARCH
    ```
  - Build binary: `go build -o skeptics.exe ./cmd/skeptics` (remove before commit/EOD).
- **Smoke-Test Punchlist (user-facing):**
  1. **Offline CI & mixed estimate/review:** `./skeptics.exe estimate --profile ci --target docs/prd.md` and `./skeptics.exe review --profile ci --mode auto --target docs/prd.md --max-concurrency 2 --max-retries 0` → exits `0`.
  2. **Live `gemini` probe (BAR):** `./skeptics.exe probe --provider gemini --mode bar` → verifies `NO_BROWSER=1`, `--approval-mode default`, stripped billing env vars, Google OAuth auth, and JSON envelope extraction.
  3. **Live `gemini` review (BAR):** `./skeptics.exe review --profile gemini --mode bar --target docs/prd.md --max-reviewers 2 --out tmp_live_gemini.md` → verifies real 5-stage `gemini` review produces a valid 3-tier Markdown report.
  4. **Cleanup:** Remove `skeptics.exe` and `tmp_live_gemini.md`.
- **CI & Ship:**
  - Commit cleanly referencing `#5`, push to `origin/master`, watch GitHub Actions (`gh run watch`) on `ubuntu-latest` and `windows-latest` (`-race`), and close Issue `#5`.
- **Expected `context.md` Updates:**
  - `internal/provider/context.md`
  - `internal/config/context.md`
  - `internal/review/context.md`
  - `internal/report/context.md`
  - `internal/cli/context.md`

## Adversarial Review Log
- **Findings addressed:**
  - **B1 (Explicit-zero validation bypass in `mergeTrustedConfig`):** Changed `mergeTrustedConfig` to return `error` so explicit `max_concurrency: 0`, `roles.<k>.timeout: 0s`, and `retry.*_backoff: 0s` fail immediately with `secerr.ErrValidation`.
  - **B2 (`MaxRepairRetries` & `toEstimateSummary` wiring in Stage 5):** Explicitly wired `MaxRepairRetries: &panel.loaded.cfg.MaxRepairRetries` into `review.Request` and updated `toEstimateSummary` to populate per-selection `Provider`/`Model`/`Access` and `Adjudicator` for `review --json-out`.
  - **B3 (Generalized `resolveCLIBinary`, `cliRunRequest.ProviderName`, `resolveProviderConfig`):** Generalized `shim_*.go` to `resolveCLIBinary(binary, defaultBinary)`, added `ProviderName` + shared `baseCLIEnvAllowlist` + env fields to `cliRunRequest`, added `profileToProviderConfig` and `ProviderGemini` in `bootstrap.go`, and rejected bare `--provider cli` uniformly in `providerFlags.validate`.
  - **B4 (`prepareReviewPanel` post-estimate `_ = ws.Close()` & `syncWriter` plumbing):** Put post-estimate `--access read-only` inside `prepareReviewPanel` calling `_ = ws.Close()` directly (even under `--keep-stage`), and threaded shared `syncWriter` via `reviewPanelOptions`.
  - **Concerns & Nits:** Overflow-safe `RetryProvider` backoff + `NewRetryProvider` error return + `IsRetryable` context/secerr exclusions; `proc_unix.go` `Pid <= 0` + `atomic.Bool` guard; `CustomCLIProvider` `buildStdinPrompt` + `Name()=="cli"` + empty denylist + `ModelFlag` regex + `factory.New` nil check; `Profile.Validate` unified via `ResolveRole` + `*bool` `SupportsReadOnlyTools` + effective-provider `applyEnvOverrides`; `cloneEstimateSummary` `Adjudicator` ordering fix; `EstimateJSON.Provider` aggregate + `writeEstimateText`; expanded Stage 3/4/5 test matrices and deterministic non-`-race` Stage 5 break check.
- **Findings disputed (if any):** None.
