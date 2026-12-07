# Spec: M6 — MCP Server Mode

- **Issue / Epic:** `#7` (Parent: `#1`)
- **Status:** `Approved`

## 1. Intent
Expose Council of Skeptics as a local **Model Context Protocol (MCP)** server (`skeptics mcp`) over `stdio` so coding agents (Antigravity, Claude Code, Cursor, Codex, etc.) can directly invoke BAR and CAR reviews, preview panels without LLM calls, inspect available charters, and verify provider health during `/adversarial-review` and `/implement` workflows—without shelling out to ad-hoc CLI commands or duplicating review logic.

## 2. Verified Facts
- `[cmd/skeptics/main.go]` — `main()` wraps `cli.Run(sigCtx, os.Args[1:], os.Stdout, os.Stderr)` with `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` and translates errors via `cli.TranslateSignalError` + `secerr.ExitCode`.
- `[internal/cli/root.go]` — `Runner` has injectable `ProviderFactory`, `LoadOptionsHook`, and `OnWorkspace`, and dispatches `review`, `estimate`, `stage`, `probe`, `version`. `Runner` does not yet carry an injectable `Stdin io.Reader`.
- `[internal/cli/bootstrap.go]` — `prepareReviewPanel`, `loadTwoPhaseConfig` (`policyNever` vs. `policyCAROnly`; `fallbackBAR`, `fallbackCAR`, `fallbackEstimate`), `resolveProviderConfig`, `wrapWithRetry`, `syncWriter`, and `toEstimateSummary` encapsulate all 4-caller trust-boundary config resolution, repo charter loading, two-point `--access read-only` validation, and Stage 2/3 provider-aware default concurrency. When `repo` is omitted in CAR mode or with `diff`, `bootstrap.go:413-416` and `evidence/stage.go:68-71` default `repoRoot` to `"."` (process CWD).
- `[internal/evidence/stage.go]` — `stageRules` and `stageTargets` resolve relative paths against **process CWD** (not `repoRoot`), and `checkSymlinkOrJunctionContained` (`stage.go:739-753`) handles Windows NTFS junction dereferencing via `os.Readlink` in addition to `filepath.EvalSymlinks`.
- `[internal/cli/review.go]`, `[internal/cli/estimate.go]`, `[internal/cli/probe.go]` — Currently parse `flag.FlagSet` and invoke `prepareReviewPanel` / `review.Run` / `report.RenderMarkdown` / `report.RenderJSON` / `runProbeBAR` / `runProbeCAR` directly in flag-coupled handlers.
- `[internal/charter/load.go]`, `[internal/charter/repo.go]`, `[internal/charter/charter.go]` — `LoadBuiltins()` returns all 12 embedded charters in canonical order; `LoadRepoCharters(repoRoot, builtins)` loads hardened CAR-only additive `.skeptics/charters/*.yaml` charters with `os.OpenRoot` confinement and `secerr.ErrTrustBoundary`; `Charter.CompatibleWith(mode, targetKind)` requires both arguments and fails closed (`false`) if either is empty.
- `[internal/review/orchestrator.go]` — `review.Run(ctx, req)` executes Stages 2–4 with `context.WithCancelCause`, `sync.WaitGroup` sibling join, and `diagLogger` writes to `req.Stderr`. It does not yet expose an optional stage-progress callback.
- `[internal/report/markdown.go]`, `[internal/report/json.go]` — `RenderMarkdown(res)` and `RenderJSON(res)` (`schema_version: 1`) defensively normalize via `review.NormalizeResult`.
- `[go.mod]` — Module `github.com/pruuk/council_of_skeptics`, `go 1.25`, currently depends on `gopkg.in/yaml.v3`, `github.com/bmatcuk/doublestar/v4`, `github.com/santhosh-tekuri/jsonschema/v6`, and `golang.org/x/sys`.
- `[External: github.com/modelcontextprotocol/go-sdk]` — Official Go MCP SDK (`mcp` package) provides `mcp.NewServer`, typed `mcp.AddTool` with JSON Schema generation from Go struct tags, `mcp.IOTransport` (for injectable `io.ReadCloser`/`io.WriteCloser` streams rather than hardcoded process globals), `req.Session.NotifyProgress` for `notifications/progress`, and request-scoped `ctx` cancellation.

## 3. Prior Art & Unification Plan
- **Shared application core in `internal/service` (Option C):** Extract the flag-free, stdout-free execution core from `internal/cli/bootstrap.go` (and the orchestration bodies of `review.go`, `estimate.go`, `probe.go`, `stage.go`) into a new `internal/service` package:
  - `service.Service` (carrying injectable `ProviderFactory`, `LoadOptionsHook`, and `OnWorkspace`) exposes typed, stdout-free methods: `Review`, `Estimate`, `Probe`, `ListCharters`, `Stage`, and `ValidateTrustedConfig` (Phase-1 startup config check), plus idempotent `NewSyncWriter` so a single server-wide synchronized `stderr` writer prevents `-race` hazards under concurrent MCP reviews.
  - None of `service.Service`'s methods accept a `stdout io.Writer` (they accept only `stderr io.Writer` and return typed result structs), making accidental stdout corruption structurally impossible.
  - `internal/cli` becomes a thin CLI transport layer: `cli.Runner` delegates its injectable hooks (`ProviderFactory`, `LoadOptionsHook`, `OnWorkspace`) to `service.Service`, parses `flag.FlagSet`, handles CLI-only concerns (`--out`, `--json-out`, `--fail-on`, text rendering, `stdout` writing), and calls `service.Service` directly. `EstimateJSON`/`EstimateMetricsJSON`/`EstimateSelectionJSON` move to `internal/service` with type aliases in `internal/cli` (preserving `cli.EstimateJSON` compatibility), and white-box tests of `loadTwoPhaseConfig`/`defaultReviewMockConfig`/`extractProbeToken` move cleanly to `internal/service`.
  - `internal/mcpserver` imports `internal/service` directly (strictly acyclic: `internal/cli` → `internal/mcpserver` → `internal/service`; neither `internal/cli` nor `internal/mcpserver` imports the other's internals). `internal/mcpserver` accepts a narrow `Backend` interface (including `ValidateTrustedConfig`) satisfied **directly** by `*service.Service` (`var _ Backend = (*service.Service)(nil)`) with zero adapter boilerplate, while keeping MCP unit tests easy to run with a fake `Backend`.
- **Shared iterative path containment helper in `internal/evidence`:** Extract/export an iterative canonicalizer (looping `filepath.EvalSymlinks` + `os.Readlink` up to 40 hops, failing closed on symlink/junction loops) and containment check in `internal/evidence` so both `evidence.Stage` and `internal/mcpserver`'s `--root` allowlist defeat multi-hop Windows NTFS junction escapes and reuse the exact same hardened OS containment logic.
- **Stage progress hook in `internal/review`:** Add a single optional `OnProgress func(stage, message string)` callback on `review.Request` invoked synchronously from `review.Run`'s orchestrator goroutine at stage boundaries (`"stage2"`, `"stage3"`, `"stage4"` — never from concurrent worker goroutines), keeping `internal/review` completely unaware of MCP numbering.

## 4. User Rulings
- **Q1:** Which MCP tools should `skeptics mcp` expose? → **Ruling:** Full parity: `skeptics_review`, `skeptics_estimate`, `skeptics_list_charters`, and `skeptics_probe`.
- **Q2:** How should `skeptics mcp` constrain host paths (`repo`, `targets`, `rules`) passed in tool calls? → **Ruling:** Optional `--root <dir>` allowlist on server startup (repeatable); if omitted, allow any readable host path (matching CLI behavior, relying on existing `evidence.Stage` confinement and Docker mounts).
- **Q3:** How should `skeptics mcp` handle concurrent `skeptics_review` tool calls? → **Ruling:** Allow concurrent reviews across projects/agents by default (no hard single-review bottleneck), while keeping per-review `max_concurrency` limits and supporting an optional server-startup `--max-concurrent-reviews N` cap for resource-constrained hosts.
- **Q4:** Shared backend architecture (`internal/cli` adapter vs. inline vs. `internal/service`)? → **Ruling:** Extract a shared `internal/service` package imported by both `internal/cli` and `internal/mcpserver` (Option C) for clean layering and zero adapter glue.

## 5. What the User Gets
- A new `skeptics mcp` subcommand running a standards-compliant MCP server over `stdio` (`stdin`/`stdout` JSON-RPC, all diagnostics strictly on `stderr`), runnable both natively on host and inside the M5 Docker container (`docker run -i --rm --init ... skeptics mcp --root /workspace`).
- Four MCP tools callable directly by coding agents during `/adversarial-review` and `/implement`:
  1. `skeptics_review` — Runs the full 5-stage BAR/CAR review pipeline and returns the deduplicated 3-tier Markdown report (plus optional `schema_version: 1` JSON report when `include_json: true`), emitting monotonic MCP progress notifications per stage when the client supplies a `progressToken`.
  2. `skeptics_estimate` — Previews resolved mode (`bar`/`car`), access policy, target kind, scope tier, matched signals, loaded repo charters, per-role selected reviewers, adjudicator, and skipped reviewers with zero LLM calls.
  3. `skeptics_list_charters` — Lists the 12 built-in charters and, when `repo` is provided (and permitted by `--root` and trusted mode), any valid CAR repo-local charters from `.skeptics/charters/*.yaml`, with optional `mode`/`target_kind` filtering.
  4. `skeptics_probe` — Verifies provider connectivity, isolation flags, and structured JSON output in `bar` or `car` mode (`policyNever`, never loads repo config).
- Strict MCP trust boundaries: read-only on the host filesystem (no `out`/`json_out`/`keep_stage`/`task_file` args), `--config` locked to server startup only, optional `--root <dir>` canonical path confinement (with NTFS junction and implicit-CWD checks), and bounded MCP caller overrides (`timeout`, `max_concurrency`, `max_reviewers`, `max_retries`).
- Copy-paste MCP client configuration docs (`docs/mcp.md`) for Antigravity, Claude Code, and Dockerized stdio invocation.

## 6. Design Outline

### 6.1 Subcommand & Startup Flags (`skeptics mcp`)
- Add `mcp` to `internal/cli/root.go` subcommand dispatch, usage text, and missing/unknown subcommand error messages.
- Add injectable `Stdin io.Reader` to `cli.Runner` (defaulting to `os.Stdin` when nil).
- Supported startup flags on `skeptics mcp`:
  - `--config <path>`: Optional trusted YAML config file (server-level only; never exposed in MCP tool inputs). Validated upfront at startup via Phase-1 `config.Load(AllowRepoConfig: false, ExplicitConfigPath: configPath)` so missing/malformed/untrusted configs fail fast before accepting MCP requests; each tool call still runs `loadTwoPhaseConfig` with this pinned `configPath` so CAR repo-local `skeptics.yaml` resolves per `repo`.
  - `--root <dir>` (repeatable): Optional allowlist of host root directories. At startup, each `--root` is resolved via `filepath.Abs` + canonical symlink/junction resolution and verified to be an existing directory (fail closed with `secerr.ErrValidation` on startup if invalid or empty).
  - `--max-concurrent-reviews <N>`: Optional cap on simultaneous `skeptics_review` tool calls (`0` = unlimited, the default; `< 0` rejected at startup with `secerr.ErrValidation`). When `N > 0` and `N` reviews are already active, additional `skeptics_review` calls fail fast with a `busy` tool error instead of silently queueing until client timeout.
- **Transport, Stdout purity & Graceful shutdown:**
  - `mcpserver.Serve` uses `&mcp.IOTransport{Reader: ..., Writer: ...}` over `r.Stdin` and `stdout` (never touching process globals in `internal/cli.Runner` or tests).
  - Process-global `os.Stdout` protection happens exclusively in `cmd/skeptics/main.go` (single-threaded entrypoint before `cli.Run`): when `len(os.Args) > 1 && os.Args[1] == "mcp"`, `main.go` captures the real `os.Stdout` for `cli.Run`'s `stdout` parameter and redirects `os.Stdout = os.Stderr` so no stray Go print can corrupt JSON-RPC framing (zero `-race` hazard in `Runner`).
  - All `[skeptics]` diagnostics and retry logs share a single server-wide `*syncWriter` over `stderr` (and `service.Estimate` normalizes `stderr` via idempotent `service.NewSyncWriter`).
  - `mcpserver` tracks active tool handler goroutines with a `sync.WaitGroup` and waits for canceled handlers to complete `defer panel.cleanup()` before `Serve` returns. Clean client disconnect (`io.EOF`/`mcp.ErrConnectionClosed` with `ctx.Err() == nil`) returns `nil` (exit `0`), while `ctx` cancellation propagates so `TranslateSignalError` maps `SIGINT`/`SIGTERM` to exit `130`.

### 6.2 Path Allowlist Enforcement (`--root`) & Path Normalization
- Upfront input hygiene (always enforced in `internal/service` and MCP handlers, regardless of `--root`):
  - Reject empty or whitespace-only elements in `targets`, `rules`, and `charters`, and reject whitespace-only `repo` (`secerr.ErrValidation`).
- When one or more `--root` flags are configured on `skeptics mcp`:
  - **Dual-root retention:** At startup, each `--root` retains both its cleaned `absRoot` (`filepath.Abs`) and its iteratively canonicalized `canonRoot` (dereferencing symlinks and chained Windows NTFS junctions).
  - **Canonical resolution & rewriting:** Every tool-supplied host path (`repo`, `targets`, `rules`) is resolved against process CWD (matching `evidence.Stage` and `estimator.ClassifyInputs` semantics) and **rewritten to its canonical absolute path** before passing downstream to `Backend`, guaranteeing the `--root` check and `evidence.Stage` operate on the exact same resolved path.
  - **Containment check & existence-oracle prevention:** First check lexical containment of `filepath.Abs(candidate)` against either `absRoot` or `canonRoot` of any configured `--root` (working cleanly on macOS `/tmp` → `/private/tmp` and symlinked workspaces while immediately returning `secerr.ErrTrustBoundary` without probing the filesystem for unrelated out-of-root paths). Then run the shared iterative canonicalizer in `internal/evidence` and verify canonical containment inside at least one `canonRoot`; any symlink/junction inside `--root` whose target is dangling or cannot be verified inside a `canonRoot` fails closed with `secerr.ErrTrustBoundary`.
  - **Implicit CWD `repo` guard:** Because `loadTwoPhaseConfig` and `evidence.Stage` default an omitted `repo` (`""`) to `"."` (server CWD) whenever `diff != ""` or mode resolves to CAR, when `--root` is active and `repo == ""`, evaluate whether `diff != ""` or whether Phase-1 trusted config + `estimator.ClassifyInputs` resolves to CAR (so pure BAR spec reviews under Docker `WORKDIR /tmp` + `--root /workspace` with default `mode: "auto"` succeed cleanly). Whenever `diff != ""` or resolved mode is CAR with `repo == ""`, validate canonicalized CWD `"."` against `--root` upfront; if outside all `--root`s, fail closed with `secerr.ErrTrustBoundary` instructing the caller to pass an explicit `repo` inside `--root` (or `mode: "bar"` for BAR spec reviews).
- When `--root` is omitted, no extra root filter is applied (existing `evidence.Stage`, `safeyaml`, and Docker bind-mount boundaries still apply). Note: Layer 2 user config (`~/.config/skeptics/config.yaml`) and Layer 5 env vars still participate in config resolution per the 6-layer precedence model unless disabled via test hooks.

### 6.3 MCP Tools Contract (`internal/mcpserver`)
All 4 tools are registered via `mcp.AddTool` with `Out = any` (no `OutputSchema`, returning `TextContent` blocks for maximum client compatibility) and strict input JSON Schemas with explicit `additionalProperties: false` (configured explicitly if the SDK does not emit it by default, so unknown/forbidden fields are rejected at call time). Tool-level errors return `(&mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "[<category>] <message>"}}}, nil, nil)` without terminating the JSON-RPC session, using deterministic category precedence:
1. `canceled` (`context.Canceled` / `secerr.ErrInterrupted`)
2. `timeout` (`context.DeadlineExceeded` / `provider.ErrTimeout`)
3. `busy` (`mcpserver`-local concurrency cap)
4. `trust_boundary` (`secerr.ErrTrustBoundary`)
5. `isolation` (`secerr.ErrIsolation`)
6. `validation` (`secerr.ErrValidation`)
7. `provider` (`provider.ErrRateLimited`, `provider.ErrAuth`, `provider.ErrUnavailable`, `provider.ErrSchemaValidation`, `review.ErrSemanticValidation`)
8. `internal` (fallback)

**MCP caller override bounds (belt-and-suspenders against prompt-injected callers):**
- `max_concurrency` (`*int`): when non-nil, must be in `[1, 16]`.
- `max_reviewers` (`*int`): when non-nil, must be in `[1, 20]`.
- `max_retries` (`*int`): when non-nil, must be in `[0, 5]`.
- `timeout` (`string`): when non-empty, must parse as a valid Go duration in `(0, 30m]`; whitespace-only fails with `secerr.ErrValidation`.
- `provider` (`string`): bare `"cli"` is rejected (`secerr.ErrValidation`), matching CLI; named profiles/providers from trusted config remain selectable for single-user local stdio.

1. **`skeptics_review`**
   - **Inputs:** `targets` (`[]string`), `repo` (`string`), `diff` (`string`), `rules` (`[]string`), `task` (`string`, inline acceptance criteria), `mode` (`"auto"|"bar"|"car"`, default `"auto"`), `access` (`"auto"|"inline"|"read-only"`, default `"auto"`), `profile` (`string`), `provider` (`string`), `model` (`string`), `charters` (`[]string`), `max_reviewers` (`*int`), `max_concurrency` (`*int`), `timeout` (`string`), `max_retries` (`*int`), `include_json` (`bool`, default `false`).
   - **Explicitly omitted from MCP inputs (security):** `config`, `task_file`, `max_inline_bytes`, `out`, `json_out`, `keep_stage`, `fail_on` (all CLI-only fields on `service.ReviewRequest` remain zeroed by `mcpserver`).
   - **Outputs:** 1 `TextContent` block (Markdown report) when `include_json: false`; 2 `TextContent` blocks (block 0: Markdown report, block 1: `schema_version: 1` `report.JSONReport` JSON) when `include_json: true`.
   - **Progress notifications:** When the client provides a `progressToken`, `service.Review` emits `"stage1"` and forwards `review.Run`'s synchronous `"stage2"`/`"stage3"`/`"stage4"` events, and `mcpserver` maps them (+ `"stage5"` after rendering) to strictly monotonic (`progress > lastProgress` guard under mutex) best-effort `notifications/progress` (`total: 5`), skipping notifications when `ctx.Err() != nil` and logging delivery errors to `stderr` without aborting the review.
   - **Cancellation & Concurrency:** Acquires optional `--max-concurrent-reviews` slot (fail-fast `busy` error if exhausted; released in `defer`). Propagates request `ctx` into `review.Run` so client cancellation kills subprocesses and runs `defer panel.cleanup()`.

2. **`skeptics_estimate`**
   - **Inputs:** Same targeting/mode/access/panel/provider subset (`targets`, `repo`, `diff`, `rules`, `task`, `mode`, `access`, `profile`, `provider`, `model`, `charters`, `max_reviewers`, `timeout`, `max_retries`). Not subject to `--max-concurrent-reviews`.
   - **Outputs:** 1 `TextContent` block containing formatted `EstimateJSON` (zero LLM calls, automatic staged workspace cleanup).

3. **`skeptics_list_charters`**
   - **Inputs:** Optional `repo` (`string`), optional `mode` (`"bar"|"car"`), optional `target_kind` (`"code"|"spec"`). Invalid non-empty `mode` or `target_kind` fails with `secerr.ErrValidation`.
   - **Trust boundary:** Runs Phase-1 trusted config lookup (`policyNever`, server-pinned `configPath`) to read trusted `DefaultMode` (note: `default_mode: bar` is a default, not a hard ceiling—explicit `mode: "car"` overrides it, matching CLI Layer 6 precedence). Loads built-ins via `charter.LoadBuiltins()`. If `repo` is provided, enforces `--root` allowlist first; loads CAR repo charters via `charter.LoadRepoCharters(repo, builtins)` ONLY when `mode != "bar"` AND (`mode == "car"` || trusted `DefaultMode != "bar"`). When suppressed, returns built-ins only without reading `.skeptics/charters/`. Schema description explicitly states `mode` accepts only `"bar"` or `"car"` (not `"auto"`).
   - **Filtering:**
     - Neither `mode` nor `target_kind`: return all loaded charters.
     - Both `mode` and `target_kind`: keep charters where `c.CompatibleWith(mode, targetKind)`.
     - `mode` only: keep charters where `c.CompatibleWith(mode, TargetCode) || c.CompatibleWith(mode, TargetSpec)`.
     - `target_kind` only: keep charters where `c.CompatibleWith("car", targetKind) || c.CompatibleWith("bar", targetKind)`.
   - **Outputs:** 1 `TextContent` block containing deterministic JSON (`charters` array with `id`, `name`, `group`, `source`, `targets`, `key_question`, `activation_signals` always serialized as `[]`, never `null`).

4. **`skeptics_probe`**
   - **Inputs:** `mode` (`""|"bar"|"car"`, default `"bar"`; `"auto"` rejected with `secerr.ErrValidation`), `profile` (`string`), `provider` (`string`), `model` (`string`), `timeout` (`string`), `max_retries` (`*int`).
   - **Behavior:** Calls `Backend.Probe` (`policyNever`, never loads repo config, uses `evidence.StageEmptyReadOnly()` for BAR and synthetic nonce staging for CAR).
   - **Outputs:** 1 `TextContent` block containing deterministic JSON: `status` (`"ok"`), `mode` (`"bar"|"car"`), `provider`, `model` (response model falling back to configured model), `delivery` (`"none"` in BAR; `"read-only-tools"` or `"inline"` in CAR), `nonce_verified` (`bool`, `false` in BAR, `true` in CAR), `duration_ms` (`int64`). (`service.ProbeResult` also retains `Duration` and raw `Output` with `json:"-"` so CLI `skeptics probe` preserves its exact text output.)

### 6.4 Package Boundaries & Documentation
- Add `github.com/modelcontextprotocol/go-sdk` to `go.mod`.
- Create `internal/service` package (imports `internal/charter`, `internal/config`, `internal/estimator`, `internal/evidence`, `internal/provider`, `internal/report`, `internal/review`, `internal/secerr`; zero imports of `internal/cli` or `internal/mcpserver`).
- Create `internal/mcpserver` package (imports `internal/service`, `internal/evidence`, `internal/review`, `internal/report`, `internal/secerr`, and `github.com/modelcontextprotocol/go-sdk/mcp`; zero imports of `internal/cli`), wired from `internal/cli/mcp.go` passing `r.service()`.
- Document concurrency-safety expectations on `Service.OnWorkspace` / `Runner.OnWorkspace` when used in tests with concurrent MCP calls.
- Create `docs/mcp.md` covering Antigravity, Claude Code, and Dockerized stdio setup:
  - Dockerized MCP **must** use `docker run -i --rm --init` (never `-t`, which corrupts JSON-RPC framing) with the hardened container flags from `docs/docker.md` (`--read-only`, `--tmpfs`, `--cap-drop=ALL`, `--security-opt=no-new-privileges`), **must** pass `--root /workspace` (prevents `WORKDIR /tmp` self-staging / cross-review leakage and credential-mount access), and should recommend `--max-concurrent-reviews 1` in single-container Docker deployments (where concurrent reviews share `/tmp` tmpfs and reviewer UID/GID). Note that `scripts/skeptics-docker.sh` / `.ps1` are for one-shot CLI runs, not persistent `mcp` stdio servers, and note host-vs-`/workspace` path translation and provider credential scoping.

## 7. Agent Post-Brainstorm Decisions
- Default `--max-concurrent-reviews` to `0` (unlimited, honoring User Ruling Q3 so multiple agents/projects can run reviews concurrently without blocking) while offering an optional positive integer cap `--max-concurrent-reviews N` with fail-fast `busy` errors for resource-constrained hosts.
- Added optional `include_json` boolean on `skeptics_review` (returns a second `TextContent` block with `schema_version: 1` `report.JSONReport`) and inline `task` string on `skeptics_review`/`skeptics_estimate`.
- Added MCP caller upper bounds (`max_concurrency <= 16`, `max_reviewers <= 20`, `max_retries <= 5`, `timeout <= 30m`) to prevent prompt-injected callers from exhausting host resources.
- Kept `skeptics_review` free of `fail_on` (CLI exit-code semantics don't map cleanly to MCP tool errors; agents inspect the returned report directly).

## 8. Scope / Out of Scope
- **In scope:**
  - `skeptics mcp` subcommand over `stdio` transport (`mcp.IOTransport`) using `github.com/modelcontextprotocol/go-sdk/mcp`.
  - Extracting the shared, stdout-free `internal/service` package consumed by both `internal/cli` and `internal/mcpserver`.
  - Exporting shared canonical path + Windows NTFS junction containment helper in `internal/evidence`.
  - Optional synchronous `OnProgress` stage callback in `internal/review.Request`.
  - All 4 MCP tools (`skeptics_review`, `skeptics_estimate`, `skeptics_list_charters`, `skeptics_probe`).
  - Optional `--root` path allowlist (with implicit-CWD and existence-oracle guards) and optional `--max-concurrent-reviews` semaphore.
  - Unit, protocol-level in-memory client/server integration tests, concurrency/cancellation tests, and live stdio subprocess smoke test.
  - Documentation in `docs/mcp.md`, brief Docker MCP note in `docs/docker.md`, and `context.md` updates.
- **Out of scope:**
  - Streamable HTTP / SSE network transports (local `stdio` only in v1).
  - MCP Resources or Prompts primitives (Tools only in v1).
  - Persistent review history / async job polling APIs.
  - Automatically editing host coding-agent configuration files.

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Compile-time interface check `var _ Backend = (*service.Service)(nil)` in `internal/mcpserver`.
  - Server-startup validation of `--config` (Phase-1 `service.ValidateTrustedConfig`), `--root` (canonical existing directories), and `--max-concurrent-reviews` (`>= 0`).
  - Runtime `--root` containment guard reusing `internal/evidence` canonical + NTFS junction logic, rejecting lexical out-of-root paths without existence oracle, rewriting validated paths to canonical absolute form, and guarding implicit CWD `repo` when `repo` is omitted.
  - Runtime MCP input validation rejecting empty/whitespace slice elements, out-of-bounds `timeout`/`max_concurrency`/`max_reviewers`/`max_retries`, bare `provider: "cli"`, and unknown/forbidden JSON fields (`config`, `task_file`, `out`, `json_out`, `keep_stage`).
  - Strict stdout purity: `internal/service` methods take no `stdout` writer; `mcpserver` uses `mcp.IOTransport`; `cmd/skeptics/main.go` redirects `os.Stdout = os.Stderr` before `cli.Run` for `mcp`; single server-wide `*syncWriter` on `stderr`.
  - Graceful shutdown `sync.WaitGroup` waiting for canceled handlers to complete `defer panel.cleanup()`, plus clean-EOF (`nil`) vs `ctx`-cancel return semantics.
- **Tests:**
  - Unit tests for `--root` dual-root (`absRoot`/`canonRoot`) lexical pre-check (including symlinked `--root`), dangling-symlink & 2-hop Windows NTFS junction escapes, prefix collision (`/tmp/proj-evil` vs `/tmp/proj`), Windows drive/case handling, implicit CWD `repo` rejection for CAR/diff (and BAR `mode: "auto"` pass-through when CWD is outside `--root`), and blank slice element rejection.
  - Unit test canceling `ctx` while `IOTransport.Reader` is blocked on an open `io.Pipe` to verify prompt shutdown without hanging.
  - Unit tests for `--max-concurrent-reviews` fail-fast `busy` guard and slot release on error/cancel.
  - Unit tests for MCP override bounds (`timeout > 30m`, `max_concurrency > 16`, `max_reviewers > 20`, `max_retries > 5`, `0` vs omitted `*int`).
  - Protocol-level MCP client↔server integration tests (official SDK client over `mcp.NewInMemoryTransports()` + `ci` mock provider):
    - `tools/list` advertises all 4 tools with valid JSON Schemas and zero forbidden fields.
    - Runtime `tools/call` passing forbidden unknown fields (`config`, `out`, `task_file`) is rejected.
    - `skeptics_review` (BAR & CAR, `include_json: false/true`, monotonic `notifications/progress` delivery including Stage 3 skip, client cancellation & workspace cleanup).
    - `skeptics_estimate` (returns valid `EstimateJSON`, zero LLM calls).
    - `skeptics_list_charters` (built-ins, CAR repo charters, BAR suppression & server-level `default_mode: bar` suppression, `mode`/`target_kind` filtering, `--root` rejection).
    - `skeptics_probe` (BAR & CAR JSON shape, `"auto"` rejection).
    - Concurrent `skeptics_review` calls under `-race` succeed under default unlimited mode and fail fast with `[busy]` under `--max-concurrent-reviews 1`.
    - Error mapping (`validation`, `trust_boundary`, `isolation`, `canceled`, `timeout`, `provider`) returns `IsError: true` without terminating the session.
  - Real `skeptics mcp` subprocess stdio smoke test (initialize → `tools/list` → `skeptics_estimate` → `skeptics_review` with `ci` profile → clean EOF shutdown).
  - Full existing `internal/cli` test suite passes with zero regressions after extracting `internal/service`.

## 10. Definition of Done
- [ ] All planned stages implemented and reviewed.
- [ ] `go vet ./...` and `go test -race ./...` pass without weakening any tests or guards.
- [ ] Real `skeptics mcp` subprocess stdio smoke test passes locally.
- [ ] `docs/mcp.md`, `docs/docker.md`, and relevant `context.md` files (`internal/service/context.md`, `internal/cli/context.md`, `internal/mcpserver/context.md`, `internal/evidence/context.md`, `internal/review/context.md`) updated.
- [ ] Committed, pushed, and GitHub Issue `#7` closed.
