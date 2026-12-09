# `internal/mcpserver` Context

## Purpose
Implements the local Model Context Protocol (MCP) server (`skeptics mcp`) on top of `github.com/modelcontextprotocol/go-sdk/mcp`. It lets coding agents (Antigravity, Claude Code, Cursor, etc.) run reviews, preview panels, list charters, and probe providers over stdio. It talks directly to `internal/service` via a narrow `Backend` interface and never imports `internal/cli`.

## Key Files & Entry Points
- `server.go`: `Config`, `Backend` interface (`var _ Backend = (*service.Service)(nil)`), `NewServer`, shared `prepareReviewCall` and `renderReviewContent` helpers, `RootPolicy` forwarding from `s.allowlist.RootPolicy()` into `service.ReviewRequest` and `service.EstimateRequest`, aggregated `--root` path validation in `resolveAndCheckStagePaths` via `secerr.FormatTrustBoundaryViolations`, caller override bounds (`max_concurrency` `[1,16]`, `max_reviewers` `[1,20]`, `max_retries` `[0,5]`, `timeout` `(0,30m]`), optional `--max-concurrent-reviews` semaphore, strict JSON schemas (`additionalProperties: false`), Plan CAR auto-selection docs on `skeptics_review`/`skeptics_start_review`/`skeptics_estimate`, and tool handlers for all 7 MCP tools.
- `jobs.go`: Bounded in-memory async `jobStore` powering `skeptics_start_review`, `skeptics_get_review` (long-poll `wait_seconds`, default 45, max 120, with injectable `waitUnit` for fast tests), and `skeptics_cancel_review`. Tracks structured `completed_reviewers`, `total_reviewers`, `timed_out_reviewers` (reset on stage transitions) from `review.ProgressEvent` and emits `next_action` while running. Keeps up to 32 finished jobs (1h TTL, evicted by oldest completion) and caps active async jobs at 16.
- `save_report.go`: Optional server-side auto-save (`--save-reports`, default `true`) writing pure Markdown into `<target-dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` (or `<first-stem>-plus-<N>-<YYYYMMDD-HHMMSS>.md` for multi-target reviews, truncating `firstStem` cleanly without trailing `.-` before `-plus-N`) using `os.OpenRoot` + `O_EXCL` (rejecting symlinks and collisions). Best-effort: a disk write error logs a warning to `stderr` without discarding a finished review.
- `roots.go`: Optional `--root` directory allowlist (`ParseRoots`, `Active`, `RootPolicy`, `ResolveAndCheck`). Retains both cleaned and canonical roots, checks lexical containment before touching disk (preventing existence oracles), canonicalizes paths via `evidence.CanonicalizePath`, walks ancestors to block symlink/NTFS-junction escapes, and exposes cloned canonical roots via `RootPolicy() evidence.RootPolicy` for downstream linked-worktree containment.
- `errors.go`: `ErrBusy` sentinel and deterministic 8-category tool error mapping (`canceled` > `timeout` > `busy` > `trust_boundary` > `isolation` > `validation` > `provider` > `internal`) returned as `CallToolResult{IsError: true}` without killing the MCP session.
- `progress.go`: Monotonic `progressEmitter` (`stage1..stage5` → `1..5`) for synchronous `skeptics_review` `notifications/progress`.
- `transport.go`: Cancel-aware `io.ReadCloser` + non-closing `io.WriteCloser` for `mcp.IOTransport`, plus `Serve` / `Server.Run` graceful shutdown (canceling running async jobs on clean client EOF and waiting for `activeHandlers.Wait()`).
- `roots_test.go`, `server_test.go`, `jobs_test.go`: Unit and SDK client/server protocol tests.

## Invariants & Guards
- **Acyclic imports:** Never imports `internal/cli`.
- **Read-only tool surface:** All 7 tool schemas set `additionalProperties: false` and forbid CLI-only/host-write args (`config`, `task_file`, `max_inline_bytes`, `out`, `json_out`, `keep_stage`, `fail_on`).
- **Path validation order & aggregation:** Explicit host paths (`repo`, `targets`, `rules`) are always validated and canonicalized before checking whether an omitted `repo` needs CWD. Multiple out-of-root / escape violations across `repo`, `targets`, and `rules` are aggregated into one bounded, sanitized `[trust_boundary]` error via `secerr.FormatTrustBoundaryViolations` (capped at 10 + `(+N more)` with `--root` remediation hint), skipping the implicit-CWD check when explicit paths fail. `[trust_boundary]` errors never leak resolved host paths or symlink targets.
- **Async job lifecycle:** `"running"` and `"canceling"` jobs are never evicted by pruning. Background goroutines always commit terminal state and release `reviewSem` before closing `job.done`.

## Testing Notes
- Run tests: `go test -count=1 -v ./internal/mcpserver/...`.
