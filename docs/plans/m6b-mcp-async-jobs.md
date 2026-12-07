# Plan: M6.1 — Async MCP Review Jobs (`start` / `get` / `cancel`)

- **Spec:** [m6b-mcp-async-jobs.md](../specs/m6b-mcp-async-jobs.md)
- **Issue / Epic:** `#8` (Follow-up to `#7`, Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan implements M6.1 in 2 discrete Red/Green/Refactor stages:
1. **Stage 1:** Implement `jobStore`, `save_report.go` (`--save-reports` confined auto-save), `Server.Run` clean-EOF `runCtx` cancellation, shared `prepareReviewCall` + `renderReviewContent`, and all 3 async MCP tools (`skeptics_start_review`, `skeptics_get_review`, `skeptics_cancel_review`) in `internal/mcpserver`, updating existing 4-tool assertions to 7 tools and `internal/mcpserver/context.md`.
2. **Stage 2:** Wire `--save-reports` (default `true`) in `internal/cli/mcp.go`, extend `internal/cli/mcp_test.go` to exercise the async lifecycle + auto-save (`--save-reports=true` and `--save-reports=false`), update `docs/mcp.md`, rebuild/install `skeptics.exe` (`go install ./cmd/skeptics`), and verify end-to-end.

**Shared helpers reused/unified:**
- `prepareReviewCall` and `renderReviewContent` in `internal/mcpserver/server.go` unifying validation, path confinement, and Markdown/JSON rendering across `skeptics_review` and `skeptics_start_review`.
- Shared `reviewSem`, `activeHandlers`, `mergeContext`, `reviewInputSchema()`, `toolErrorResult`.

---

## Stage 1: `jobStore`, `Server.Run` EOF Shutdown & 3 Async MCP Tools (`internal/mcpserver`)
**Files touched:** `internal/mcpserver/jobs.go`, `internal/mcpserver/save_report.go`, `internal/mcpserver/server.go`, `internal/mcpserver/transport.go`, `internal/mcpserver/jobs_test.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/context.md`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `NewServer` initializes `baseCtx: context.Background()` so direct `NewServer` callers never pass `nil` to `context.WithCancel`.
     - `Server.Run` (`transport.go`): derives `runCtx, runCancel := context.WithCancel(ctx)`, `defer runCancel()`, sets `s.setBaseCtx(runCtx)`, runs `s.mcpServer.Run(runCtx, transport)`, then marks `s.jobs.beginShutdown()`, calls `runCancel()`, waits `s.activeHandlers.Wait()`, and inspects **outer** `ctx.Err()` (not `runCtx.Err()`) for clean-EOF → `nil` normalization.
     - `jobStore` (`jobs.go`):
       - Constants/fields: `maxFinishedJobs = 32`, `finishedJobTTL = time.Hour`, `maxActiveAsyncJobs = 16`, `defaultWaitSeconds = 30`, `maxWaitSeconds = 60`; `cancelWaitTimeout` as a struct field on `jobStore` (default `5 * time.Second`, overridable in tests so cancel-timeout tests run in milliseconds).
       - Explicit terminal-state predicate `isTerminalStatus(s)` (`"completed" | "failed" | "canceled"`): both `"running"` and `"canceling"` count as active/non-terminal (counted toward `maxActiveAsyncJobs` and **never** evicted by `prune`).
       - `generateJobID()` (`"rev_"` + 16 random bytes hex via `crypto/rand.Read`) called **before** acquiring `reviewSem` or `activeHandlers.Add(1)`.
       - `handleStartReview` holds its own `s.activeHandlers.Add(1)` / `defer s.activeHandlers.Done()`, derives `callCtx, cancel := mergeContext(ctx, s.getBaseCtx())`, checks `callCtx.Err() != nil`, creates `jobCtx, jobCancel := context.WithCancel(s.getBaseCtx())` (derived from server lifetime `baseCtx`, **not** `callCtx`!), checks `shuttingDown` and `activeCount < maxActiveAsyncJobs` under `jobStore.mu`, acquires `reviewSem` non-blocking, calls `s.activeHandlers.Add(1)` synchronously for the background goroutine, registers the job, and launches the goroutine.
       - Background goroutine enforces exact exit order:
         1. Run `backend.Review`, `report.RenderMarkdown`, optional `report.RenderJSON` inside a panic-recovering helper (`defer recover()` → non-nil error).
         2. Commit terminal state under `jobStore.mu` (`canceled` if `cancelRequested || jobCtx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, secerr.ErrInterrupted)` with non-nil `context.Canceled`-wrapped `err`; else `failed` if `err != nil`; else `completed`), set `finishedAt`, increment `finishSeq`, prune finished jobs (`TTL 1h`, cap `32` by oldest `(finishedAt, finishSeq)`).
         3. Release `<-s.reviewSem` (if held).
         4. `jobCancel()`.
         5. `close(job.done)`.
         6. `s.activeHandlers.Done()`.
       - `OnProgress` callback acquires `jobStore.mu`, ignores empty stages or `job.status != "running"`, updates `job.stage`/`job.message` (never attaches `newProgressEmitter`).
       - `handleGetReview` and `handleCancelReview` both register `s.activeHandlers.Add(1)` / `defer s.activeHandlers.Done()` and derive `callCtx, cancel := mergeContext(ctx, s.getBaseCtx())`.
       - `handleGetReview`: validates `job_id` (verbatim after rejecting blank/whitespace) and `wait_seconds` (`[0, 60]`) **before** lookup; captures `*reviewJob` pointer once under `jobStore.mu`; long-polls `<-job.done` / `<-timer.C` / `<-callCtx.Done()` (returning `toolErrorResult(callCtx.Err())` on `callCtx.Done()` without canceling `jobCtx`).
       - `handleCancelReview`: validates `job_id`; handles `"running"` (sets `cancelRequested = true`, `status = "canceling"`, releases `jobStore.mu` BEFORE calling `cancelFn()`), `"canceling"` (waits on `<-doneCh` without duplicate `cancelFn()`), and terminal states (idempotent JSON); waits up to `5s` or `callCtx.Done()`.
       - Explicit `"additionalProperties": false` on all 3 new schemas (`start` reuses `reviewInputSchema()`; `get` and `cancel` omit JSON Schema `minimum`/`maximum`/`minLength` so out-of-range `wait_seconds` and blank `job_id` reach Go runtime validation and return `[validation]` `CallToolResult{IsError: true}`, matching `reviewInputSchema()`).
       - Update `NewServer` doc comment and `skeptics_review` tool description to mention all 7 tools and steer agents to `skeptics_start_review` + `skeptics_get_review` for thorough multi-reviewer reviews.
   - **Failing tests to write (`internal/mcpserver/jobs_test.go` + update `server_test.go`):**
     - Update `TestToolsListSchemaAndForbiddenFields` in `server_test.go` to expect all 7 tools (`additionalProperties: false`, zero forbidden fields on `skeptics_start_review`, unknown-field runtime rejection on `skeptics_get_review` & `skeptics_cancel_review`).
     - `TestAsyncReviewLifecycleAndIncludeJSON`: `start` → `get(wait_seconds: 0)` sees `"running"` + live stage from `OnProgress` → `get(wait_seconds: 5)` returns Markdown + `schema_version: 1` JSON blocks.
     - `TestAsyncGetReviewLongPollTimeoutAndCallerCancel`: `wait_seconds: 1` returns `"running"` without canceling job; canceling `get`'s `callCtx` returns `[canceled]` while background job continues and completes.
     - `TestAsyncCancelReviewAndImmediateSemReuse`: `cancel` on running job transitions to `"canceled"`, releases `reviewSem` BEFORE `job.done` closes so immediate `start` under `MaxConcurrentReviews: 1` succeeds; also tests `cancelWaitTimeout` returning `"canceling"` when backend blocks past timeout, `callCtx` cancellation during `cancel`, second `cancel` on `"canceling"` or `"canceled"`, and backend returning `nil` or provider error during cancel still normalizing to `[canceled]`.
     - `TestAsyncCleanEOFShutdownCancelsRunningJobs`: `Serve` over `io.Pipe` with a running async job that has a deterministic cleanup barrier; closing the client pipe (clean EOF) cancels `jobCtx`, waits for cleanup barrier, and returns `nil` (not `context.Canceled`).
     - `TestAsyncSharedReviewSemAndSafetyCap`: `MaxConcurrentReviews: 1` blocks both `skeptics_start_review` and `skeptics_review` with `[busy]` while an async job runs; with `MaxConcurrentReviews: 0`, 17th concurrent async job fails fast with `[busy]`.
     - `TestAsyncRetentionEvictionByFinishSeqAndTTL`: 33 finished jobs evict strictly by oldest `(finishedAt, finishSeq)` (a long-running job started first but finishing 33rd is NOT evicted; `"running"` and `"canceling"` jobs are never evicted), plus whitebox TTL test backdating `finishedAt` past `1h`.
     - `TestAsyncPanicRecoveryAndRenderFailure`: panicking backend marks job `"failed"` without crashing server; failed backend returns categorized `[provider]`/`[validation]` from `get`; injected `renderJSON` error hook marks job `"failed"` (never `"completed"` with empty JSON).
     - `TestAsyncValidationGuards`: blank/unknown `job_id`, `wait_seconds: -1` / `61` return `[validation]` before lookup; direct `NewServer` without `Server.Run` works without nil-`baseCtx` panic.
     - `TestSaveReviewReport`: single file target → `<dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md`, single dir target → `<dir>/skeptics-reviews/<dir>-<ts>.md`, diff-only → `<repo>/skeptics-reviews/diff-<ts>.md`, same-second collision appends `-2` (`O_EXCL`), symlinked `skeptics-reviews` dir is rejected without writing outside root (and review still returns Markdown cleanly!), `SaveReports: false` writes nothing.
   - **Key pseudocode (goroutine exit order):**
     ```go
     go func() {
         defer s.activeHandlers.Done()
         defer close(job.done)
         defer jobCancel()
         if semHeld {
             defer func() { <-s.reviewSem }()
         }
         md, jsonStr, runErr := s.executeAsyncReviewSafe(jobCtx, reviewReq, job)
         s.jobs.finishJob(job, jobCtx, md, jsonStr, runErr)
     }()
     // LIFO execution order:
     // 1. finishJob commits terminal state + prunes under mu
     // 2. <-s.reviewSem releases concurrency slot
     // 3. jobCancel() releases context resources
     // 4. close(job.done) wakes any waiting get/cancel callers
     // 5. s.activeHandlers.Done() signals WaitGroup
     ```

2. **Deliberate Break / Stress Check**
   - Temporarily remove `runCancel()` before `s.activeHandlers.Wait()` in `Server.Run` → confirm `TestAsyncCleanEOFShutdownCancelsRunningJobs` times out/fails; restore.
   - Temporarily remove `isTerminalStatus` check for `"canceling"` in `prune` → confirm `TestAsyncRetentionEvictionByFinishSeqAndTTL` catches eviction of a `"canceling"` job; restore.

3. **Green (Minimal Implementation)**
   - Implement `internal/mcpserver/jobs.go`, update `server.go` and `transport.go`, update `server_test.go` and add `jobs_test.go`.
   - Run: `go vet ./... && go test -count=1 -v ./internal/mcpserver/...`.

4. **Refactor & Stage Exit**
   - Verify zero duplicated validation/staging logic between `handleReview` and `handleStartReview` (both call `prepareReviewCall`).
   - Update `internal/mcpserver/context.md`.

---

## Stage 2: `--save-reports` CLI Flag, Subprocess Smoke Test, Docs, Rebuild `skeptics.exe` & Verification
**Files touched:** `internal/cli/mcp.go`, `internal/cli/mcp_test.go`, `internal/cli/context.md`, `docs/mcp.md`

1. **Red (Tests & Guards First)**
   - Wire `--save-reports` boolean flag (default `true`) in `internal/cli/mcp.go` into `mcpserver.Config.SaveReports`.
   - Update `TestMCPSubprocessStdioSmoke` (`internal/cli/mcp_test.go`) to pass `--save-reports=false` on the repo-root smoke test (avoiding untracked files in the git repo), assert all 7 tools in `tools/list`, run an end-to-end async flow (`skeptics_start_review` → `skeptics_get_review` with `include_json: true`), AND add a temp-dir subprocess test with default `--save-reports` (omitted → `true`) verifying the timestamped Markdown file is created in `<target-dir>/skeptics-reviews/`!
2. **Deliberate Break / Stress Check**
   - Temporarily omit `include_json` JSON block in `handleGetReview` → confirm `TestMCPSubprocessStdioSmoke` fails asserting the 2nd JSON content block; restore.
3. **Green (Minimal Implementation)**
   - Update `internal/cli/mcp_test.go` and `docs/mcp.md` (documenting `skeptics_start_review`, `skeptics_get_review`, `skeptics_cancel_review` as the recommended pattern for real multi-stage reviews in Antigravity / Claude Code / Cursor).
   - Run `go install ./cmd/skeptics` to update `C:\Users\Calabe Davis\go\bin\skeptics.exe`.
4. **Refactor & Stage Exit**
   - Run `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, and `go test -count=1 ./...`.

---

## Final Verification & Ship Plan
- **Build & Test:** `go vet ./...` (Windows + Linux `amd64`), `go test -count=1 ./...`, `go install ./cmd/skeptics`.
- **Fresh Final Contextual Review** before committing.
- **Ship:** Commit M6.1 (`#8`), push to `master`, close Issue `#8`, and let user re-test DOGMud's 97 KB plan live in Antigravity!

## Adversarial Review Log
- **Findings addressed:**
  - Clarified `isTerminalStatus` (`"completed" | "failed" | "canceled"`) so `"canceling"` counts as active/non-terminal and is never evicted by `prune`.
  - Clarified `handleStartReview` derives `callCtx` via `mergeContext` (checking `callCtx.Err() != nil` before spawn) while `jobCtx` derives from `s.getBaseCtx()` (server lifetime, not `callCtx`).
  - Made `cancelWaitTimeout` a struct field on `jobStore` (default `5s`), added tests for `cancelWaitTimeout` (`"canceling"` return), `callCtx` cancel during `cancel`, 1h TTL expiry, and injected `renderJSON` failure; noted omitting schema `minimum`/`maximum`/`minLength` so Go runtime returns `[validation]`.
  - Replaced non-deterministic Stage 1/Stage 2 break checks with falsifiable ones (`"canceling"` eviction guard + `include_json` block in subprocess smoke test), unified `renderReviewContent`, and aligned `internal/mcpserver/context.md` under Stage 1.
- **Findings disputed:** None.
