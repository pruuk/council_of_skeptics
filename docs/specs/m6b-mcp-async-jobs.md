# Spec: M6.1 — Async MCP Review Jobs (`start` / `get` / `cancel`)

- **Issue / Epic:** `#8` (Follow-up to `#7`, Parent: `#1`)
- **Status:** `Approved`

## 1. Intent
Eliminate MCP host tool-call timeout failures (such as Antigravity's hard 3m0s wall-clock deadline observed during live DOGMud testing in `docs/smoke_tests/M6_MCP_tests.txt`) by adding in-memory async review job tools (`skeptics_start_review`, `skeptics_get_review`, `skeptics_cancel_review`) to `internal/mcpserver`. Coding agents can kick off thorough multi-stage BAR/CAR reviews that take 3–15+ minutes without ever tripping host tool timeouts.

## 2. Verified Facts
- `[docs/smoke_tests/M6_MCP_tests.txt]` — Live Antigravity smoke testing confirmed `skeptics_estimate`, `--root` `[trust_boundary]`, and `skeptics_probe` (2.65s) all succeed, while synchronous `skeptics_review` on a 96.7 KB real plan with 3 Claude reviewers timed out at Antigravity's 3m0s MCP client deadline.
- `[internal/mcpserver/server.go]` — `Server` owns `baseCtx` (`server.go:72`, nil until `Server.Run`), `reviewSem`, `activeHandlers sync.WaitGroup`, `validateCallerBounds` (`server.go:441`), `validateCommonInputs` (`server.go:474`), `resolveAndCheckStagePaths` (`server.go:499`), `reviewInputSchema()`, and `toolErrorResult` (`errors.go:61`).
- `[internal/mcpserver/transport.go]` — `Server.Run` (`transport.go:155–167`) currently calls `s.setBaseCtx(ctx)`, `s.mcpServer.Run(ctx, transport)`, and `s.activeHandlers.Wait()` without creating or canceling a child `runCtx` on clean EOF.
- `[internal/service/review.go]` — `Service.Review` accepts `OnProgress func(stage, message string)` and emits `"stage1"` through `"stage4"` synchronously.

## 3. Prior Art & Unification Plan
- Reuse `validateCallerBounds`, `validateCommonInputs`, `resolveAndCheckStagePaths`, `reviewSem`, `activeHandlers`, `reviewInputSchema()`, `toolErrorResult`, `report.RenderMarkdown`, and `report.RenderJSON` — zero duplicated validation, path-confinement, or rendering logic between `skeptics_review` and `skeptics_start_review`.
- Extract a shared `prepareReviewCall` helper inside `internal/mcpserver/server.go` for both synchronous `skeptics_review` and async `skeptics_start_review`.
- Share the same `reviewSem` concurrency cap across both synchronous `skeptics_review` calls and running async jobs so `--max-concurrent-reviews` enforces one unified limit.

## 4. User Rulings
- **Q1:** Keep synchronous-only reviews or add async jobs? → **Ruling:** Async review jobs are required for real-world usability; synchronous `skeptics_review` hits Antigravity's 3m0s timeout on thorough reviews.
- **Q2:** Auto-save Markdown reports to disk? → **Ruling:** Yes — bake server-side timestamped auto-save into `skeptics mcp` behind a startup flag (`--save-reports`, default `true`), saving into a `skeptics-reviews/` subfolder inside the reviewed file's directory (with `--save-reports=false` for read-only Docker or opt-out).

## 5. What the User Gets
- Three new MCP tools on `skeptics mcp` (total 7 tools):
  1. `skeptics_start_review` — Accepts the exact same input schema as `skeptics_review`, validates MCP inputs/`--root`/concurrency upfront, starts the 5-stage review in a background goroutine bound to the MCP server's lifetime context, and returns immediately (`<1s`) with `{"job_id": "rev_...", "status": "running", "message": "..."}`.
  2. `skeptics_get_review` — Takes `job_id` and optional `wait_seconds` (default `30`, range `[0, 60]`), long-polling until the job finishes, `wait_seconds` elapses, or the caller cancels. Returns progress JSON while running (`job_id`, `status: "running"|"canceling"`, `stage`, `message`, `elapsed_ms`), the full Markdown (+ optional `schema_version: 1` JSON if `include_json: true`) once completed, or `IsError: true` with `[<category>] <message>` if failed/canceled.
  3. `skeptics_cancel_review` — Cancels a running `job_id` cleanly (terminating provider subprocesses and running `defer panel.cleanup()`) and returns its status JSON.
- **Server-side timestamped report auto-save (`--save-reports`, default `true`):** Completed reviews (both async `skeptics_start_review`/`skeptics_get_review` and sync `skeptics_review`) automatically write the Markdown report to `<target-dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` (confined via `os.OpenRoot`, never overwriting existing files) and note the saved path in the returned output. Pass `--save-reports=false` for read-only Docker containers or opt-out.
- Updated tool description on `skeptics_review` steering coding agents toward `skeptics_start_review` + `skeptics_get_review` for thorough multi-reviewer reviews.
- Updated `docs/mcp.md` documenting the async workflow and `--save-reports`.

## 6. Design Outline

### 6.1 Server Lifetime & Graceful Shutdown (`transport.go` & `server.go`)
- Update `Server.Run` (`transport.go:155–167`) to derive `runCtx, runCancel := context.WithCancel(ctx)`, `defer runCancel()`, store `runCtx` as `s.baseCtx`, and immediately after `s.mcpServer.Run(runCtx, transport)` returns (whether on clean client EOF, `SIGINT`/`SIGTERM`, or error):
  1. Mark `jobStore.shuttingDown = true` under `jobStore.mu` (preventing any new async job from spawning).
  2. Call `runCancel()` (canceling every running async job's `jobCtx` and unblocking any long-polling `handleGetReview`/`handleCancelReview` handlers, even on clean client EOF!).
  3. Call `s.activeHandlers.Wait()` (waiting until every in-flight synchronous handler AND every running async job has killed its provider subprocesses and run `defer panel.cleanup()`).
  4. Keep inspecting the **outer** `ctx.Err()` (not `runCtx.Err()`, which is always canceled after `runCancel()`) when normalizing clean client EOF (`io.EOF`/`mcp.ErrConnectionClosed`) to `nil`.
- In `NewServer`, initialize `baseCtx` to a default `context.Background()` (overridden by `Server.Run`) so direct `NewServer` unit tests never pass a `nil` parent to `context.WithCancel`.
- All 3 new tool handlers (`handleStartReview`, `handleGetReview`, `handleCancelReview`) register with `s.activeHandlers.Add(1)` / `defer s.activeHandlers.Done()` and derive `callCtx, cancel := mergeContext(ctx, s.getBaseCtx())` (matching `server.go:237, 140`).

### 6.2 Job Manager (`internal/mcpserver/jobs.go`)
- In-memory `jobStore` owned by `Server`, guarded by `sync.Mutex`:
  - `jobs map[string]*reviewJob`, `shuttingDown bool`.
  - **Retention & active safety bounds:**
    - Max `32` finished jobs retained in memory, `1h` TTL for finished jobs (pruned on `Start`/`Get`/`Cancel`), evicted strictly by oldest `finishedAt` with a monotonic `finishSeq uint64` tie-breaker (for coarse Windows clock resolution). Running jobs are never evicted.
    - Hard internal safety cap of `16` simultaneous running async jobs even when `--max-concurrent-reviews 0` (failing fast with `[busy]` if exceeded, preventing a looping LLM from exhausting memory/temp dirs).
  - **Job ID:** `"rev_"` + 16 random bytes hex-encoded via `crypto/rand.Read` (failing closed with internal error if `rand.Read` fails), generated **before** acquiring `reviewSem` or calling `s.activeHandlers.Add(1)` so a rand failure cannot leak resources.
  - **Job state & `OnProgress`:**
    - `id`, `status` (`"running" | "canceling" | "completed" | "failed" | "canceled"`), `cancelRequested bool`, `stage` (`"starting" | "stage1" | "stage2" | "stage3" | "stage4"`), `message` (initialized to `"Starting review..."`), `startedAt`, `finishedAt`, `finishSeq`, `includeJSON`, `markdown`, `jsonReport`, `err`, `cancel context.CancelFunc`, `done chan struct{}`.
    - `OnProgress` callback for async jobs updates `job.stage` and `job.message` under `jobStore.mu` (ignoring empty stages and updates once `status != "running"`), and **never** attaches `newProgressEmitter` (since `skeptics_start_review` returns immediately and its RPC context ends).
  - **Shutdown-safe spawning:**
    - `handleStartReview` holds its own `s.activeHandlers.Add(1)` / `defer s.activeHandlers.Done()` (matching `handleReview`), generates `jobID` first, then under `jobStore.mu` checks `shuttingDown` (returning `[canceled]` if shutting down) and `activeCount < maxActiveAsyncJobs`, acquires `reviewSem` (non-blocking, failing fast with `[busy]`), calls `s.activeHandlers.Add(1)` **synchronously before returning**, registers the job, and spawns the background goroutine.
  - **Strict background goroutine exit order (no LIFO races):**
    1. Execute `backend.Review`, `report.RenderMarkdown`, and (if `includeJSON`) `report.RenderJSON` inside a `func()` with `defer recover()` so a panic never crashes the MCP server and instead becomes a non-nil `internal` error.
    2. Under `jobStore.mu`, commit terminal state:
       - If `job.cancelRequested || jobCtx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, secerr.ErrInterrupted)`: set `status = "canceled"` and ensure `job.err` is non-nil wrapping `context.Canceled` (even if `backend.Review` returned `nil` or a wrapped provider exit error on kill!).
       - Else if `err != nil` (including `RenderJSON` failure or recovered panic): set `status = "failed"` and `job.err = err`.
       - Else: set `status = "completed"`, `job.markdown`, `job.jsonReport`, `job.err = nil`.
       - Set `finishedAt = time.Now()`, increment `finishSeq`, and prune finished jobs (TTL `1h`, cap `32` by oldest `finishedAt`, tie-breaking by `finishSeq`).
    3. Release `<-s.reviewSem` (if acquired).
    4. Call `jobCancel()`.
    5. Call `close(job.done)` (so any caller waking from `skeptics_get_review` or `skeptics_cancel_review` sees the committed terminal state AND a freed `reviewSem` slot!).
    6. Call `s.activeHandlers.Done()`.

### 6.3 Tool Contracts
All 3 new tools use `Out = any` and explicit `"additionalProperties": false` schemas.

1. **`skeptics_start_review`**
   - **Inputs:** Identical to `skeptics_review` (reusing `reviewInputSchema()`).
   - **Validation:** Runs MCP-layer `prepareReviewCall` (`validateCallerBounds`, `validateCommonInputs`, `resolveAndCheckStagePaths`) and concurrency/safety-cap checks synchronously before spawning; deeper `service.Review` validation errors (e.g., missing targets/diff or `profile`+`provider` conflict) surface cleanly as `[validation]` via `skeptics_get_review`.
   - **Outputs:** 1 `TextContent` block with JSON `{"job_id": "rev_...", "status": "running", "message": "Review started; poll skeptics_get_review with this job_id."}`.

2. **`skeptics_get_review`**
   - **Inputs:** `job_id` (`string`, required, non-empty, matched verbatim after rejecting blank/whitespace), `wait_seconds` (`*int`, optional, default `30`, bounds `[0, 60]` enforced in Go runtime so out-of-range values return `[validation]` `CallToolResult{IsError: true}`, matching `reviewInputSchema()`'s convention).
   - **Behavior:**
     - Validate `job_id` (non-empty/non-whitespace) and `wait_seconds` (`[0, 60]`) **before** job lookup (`[validation]`).
     - Unknown or expired `job_id` → `[validation]` error with clear message (`unknown or expired job_id`).
     - Capture the `*reviewJob` pointer once under `jobStore.mu` (so even if 32+ concurrent completions evict the map entry while waiting, the handler reads from the captured `*reviewJob` under `jobStore.mu` instead of returning a spurious unknown-job error).
     - If `status` is `"running"` or `"canceling"` and `wait_seconds > 0`: block on `select { case <-job.done: case <-timer.C: case <-callCtx.Done(): }` (cleanly stopping the timer).
       - If `<-callCtx.Done()` fires, return `toolErrorResult(callCtx.Err())` (`[canceled]`) **without** canceling the background `jobCtx`!
     - After wait (or immediately if already finished):
       - `"running"` or `"canceling"`: 1 `TextContent` block with JSON `{"job_id", "status", "stage", "message", "elapsed_ms"}`.
       - `"completed"`: 1 `TextContent` block (Markdown report) when `include_json: false`, or 2 `TextContent` blocks (Markdown + `schema_version: 1` JSON report) when `include_json: true` — identical to `skeptics_review`.
       - `"failed"` / `"canceled"`: `toolErrorResult(job.err)` (`IsError: true`, `[<category>] <message>`).

3. **`skeptics_cancel_review`**
   - **Inputs:** `job_id` (`string`, required, non-empty, matched verbatim after rejecting blank/whitespace).
   - **Behavior:**
     - Validate `job_id` (`[validation]`); unknown/expired → `[validation]` (`unknown or expired job_id`).
     - Under `jobStore.mu`, capture `*reviewJob`:
       - If `status == "running"`: set `cancelRequested = true`, `status = "canceling"`, capture `cancelFn := job.cancel` and `doneCh := job.done`, release `jobStore.mu`, then invoke `cancelFn()` (never while holding `jobStore.mu`!).
       - If `status == "canceling"`: capture `doneCh := job.done` and release `jobStore.mu` (no duplicate `cancelFn()` call).
       - If already finished (`completed`/`failed`/`canceled`): release `jobStore.mu` and return current status JSON idempotently without error.
     - For `"running"` / `"canceling"`: wait up to `5s` (or `callCtx.Done()`) on `<-doneCh`; if `callCtx.Done()` fires, return `toolErrorResult(callCtx.Err())`; otherwise read `job.status` from the captured `*reviewJob` under `jobStore.mu` and return 1 `TextContent` JSON `{"job_id", "status": "canceled"|"canceling"}`.

### 6.4 Server-Side Auto-Save (`internal/mcpserver/save_report.go`)
- Controlled by startup flag `--save-reports` on `skeptics mcp` (`Config.SaveReports`, defaulting to `true` in `internal/cli/mcp.go`; `mcpserver.Config` uses `SaveReports bool` so tests can toggle it cleanly).
- **Deterministic server-derived path (never caller-supplied):**
  - Single regular-file target (`.../plans/2026-12-07-touch-3n-room-nouns.md`): `baseDir = filepath.Dir(target)`, `stem = sanitized(basename without ext)`.
  - Single directory target (`.../internal/mcpserver`): `baseDir = target`, `stem = sanitized(filepath.Base(target))`.
  - Multiple targets: `baseDir = dir of first target`, `stem = "review"`.
  - Diff-only (no targets): `baseDir = resolvedRepo` (or CWD if empty), `stem = "diff"`.
  - `stem` is sanitized to `[A-Za-z0-9._-]` (max 80 chars, trimming leading/trailing dots/hyphens, fallback `"review"`).
  - Subfolder: `skeptics-reviews` inside `baseDir`. Filename: `<stem>-<YYYYMMDD-HHMMSS>.md` (local time; on same-second collision, tries `-2`, `-3`, ... up to `-99` via `os.O_CREATE|os.O_EXCL`).
- **Confinement & fail-safe behavior:**
  - Opens `baseDir` via `os.OpenRoot(baseDir)` (refusing symlink/reparse-point `skeptics-reviews` entries via `root.Lstat`), creates `skeptics-reviews` via `root.Mkdir` if missing, and writes exclusively with `os.O_WRONLY|os.O_CREATE|os.O_EXCL` (`0o644`).
  - Best-effort preservation of completed LLM work: if saving fails (e.g., read-only filesystem or symlink collision), log the warning to `stderr` and return the completed Markdown report anyway (never discard a finished multi-minute review!).
  - When saved successfully, prepend a single metadata line (`<!-- skeptics-report-path: <abs-path> -->` or `> Saved report: \`<abs-path>\``) at the top of the returned Markdown so both the user and coding agent immediately see where it was written (and keep the on-disk `.md` file as pure rendered Markdown).
## 7. Agent Post-Brainstorm Decisions
- Default `wait_seconds` on `skeptics_get_review` to `30` (max `60`) so coding agents naturally long-poll in safe 30s chunks well below any 1–3 minute MCP host timeout without busy-spinning.
- Added an internal safety cap of `16` concurrent active async jobs even when `--max-concurrent-reviews 0` to protect host memory/temp dirs from a looping agent.
- Retained synchronous `skeptics_review` for backward compatibility while updating its description to steer agents to `skeptics_start_review` + `skeptics_get_review` for thorough reviews.

## 8. Scope / Out of Scope
- **In scope:** `skeptics_start_review`, `skeptics_get_review`, `skeptics_cancel_review`, bounded in-memory `jobStore`, `Server.Run` `runCtx` cancellation on EOF, shared `reviewSem` + `activeHandlers` graceful shutdown, unit + protocol tests, `docs/mcp.md` + `internal/mcpserver/context.md` updates, `go install ./cmd/skeptics`.
- **Out of scope:** Persistent disk-backed job storage across server restarts, HTTP webhooks, or removing `skeptics_review`.

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `additionalProperties: false` on all 3 new tool schemas (verified via `tools/list` and runtime `tools/call`); `wait_seconds` bounds `[0, 60]` enforced in Go runtime (returning `[validation]`).
  - Update existing `TestToolsListSchemaAndForbiddenFields` (`internal/mcpserver/server_test.go`) and `TestMCPSubprocessStdioSmoke` (`internal/cli/mcp_test.go`) to assert all 7 tools.
  - Exact goroutine exit order: commit terminal state → release `reviewSem` → `jobCancel()` → `close(job.done)` → `activeHandlers.Done()`.
  - Panic recovery in background goroutine converts panics to `"failed"` without crashing server.
  - Finished-job retention capped at 32 entries / 1h TTL evicted by oldest `finishedAt` + `finishSeq`; running jobs capped at 16 safety limit and never evicted.
- **Tests (`internal/mcpserver/jobs_test.go` + `server_test.go`):**
  - Full async lifecycle (`start` → `get(wait_seconds: 0)` running + live stage → `get(wait_seconds: 5)` completed Markdown + JSON when `include_json: true`).
  - Long-poll respects `wait_seconds` timeout AND `callCtx` cancellation returns `[canceled]` without canceling the background job.
  - `skeptics_cancel_review` cancels a running job, normalizes error to `[canceled]` (even if backend returns provider error or `nil` on cancel race), releases `reviewSem` before `job.done` closes (immediately allowing next start under `--max-concurrent-reviews 1`), and is idempotent on already-finished jobs.
  - Server clean-EOF shutdown cancels running async jobs and waits for deterministic cleanup barrier before `Serve` returns.
  - Shared `reviewSem` between `skeptics_start_review` and `skeptics_review` (`[busy]` when full).
  - Retention eviction strictly by `finishedAt` (long-running job finishing after 32 quick jobs is NOT evicted).
  - Background panic recovery marks job `"failed"` without crashing server; `RenderJSON` failure marks job `"failed"`.
  - Direct `NewServer` without `Server.Run` works cleanly without nil `baseCtx` panic.

## 10. Definition of Done
- [ ] A coding agent in Antigravity (or Claude Code) can start a thorough multi-stage BAR or CAR review on a real ~100 KB plan/codebase (e.g., DOGMud's `2026-12-07-touch-3n-room-nouns.md`) via `skeptics_start_review`, poll `skeptics_get_review` across >3 minutes without hitting Antigravity's 3m0s MCP tool timeout, and receive the complete 3-tier Markdown (and optional JSON) report.
- [ ] While a review is running, `skeptics_get_review` reports live stage progress (`stage1`–`stage4`) and elapsed time cleanly, and canceling a poll request does not abort the underlying review.
- [ ] An operator or agent can cleanly cancel an in-flight review via `skeptics_cancel_review` (or disconnect the MCP client), terminating child provider processes, releasing the concurrency slot immediately, and cleaning up staged temp directories with no leaks.
- [ ] Completed reviews automatically save a timestamped Markdown report under `<target-dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` (by default, controllable via `--save-reports=false`), using `os.OpenRoot` + `O_EXCL` confinement so symlink escapes and overwrites are impossible, without ever discarding a completed review if disk write fails.
- [ ] All existing M6 security boundaries (`--root` allowlist, startup-only `--config`, caller override bounds, `--max-concurrent-reviews` cap, and `additionalProperties: false`) hold identically for async jobs, and a misbehaving/panicking review or looping caller cannot crash or exhaust the long-lived MCP server.
