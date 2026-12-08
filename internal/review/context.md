# `internal/review` Context

## Purpose
Runs Stages 2–4 of the Skeptics' Room review protocol:
- **Stage 2 (Independent Investigation):** Runs selected reviewer charters in parallel with zero visibility into each other's findings.
- **Stage 3 (Challenge Round):** Shares anonymized Stage 2 findings so reviewers challenge weak claims, spot interactions, and flag shared root causes.
- **Stage 4 (Adjudication & Coverage Audit):** A separate Adjudicator evaluates every finding and challenge without defaulting to majority vote, then audits coverage and blind spots.

Also owns portable JSON Schemas, semantic validation, randomized untrusted-data framing, bounded repair retries, per-role provider routing, and deterministic result normalization.

## Key Files & Entry Points
- `orchestrator.go`: `Run(ctx, req)` — resolves per-role providers, validates tool policies and prompt budgets, runs Stages 2–4 with bounded single-reviewer timeout retry (`invokeWithTimeoutRetry`, default `1` retry, configurable `0..1` via `Request.MaxTimeoutRetries`) before quorum-guarded graceful timeout degradation (`>= ceil(N/2)` valid Stage 2 reviewers), fail-fast parallel cancellation (`context.WithCancelCause` + `sync.WaitGroup`) on fatal errors, multi-attempt schema/semantic repair (`0..3` retries, preserving `rawForRepair` on repair timeout), deterministic post-Stage-4 `enforceDegradationAudit`, rich wrapped `provider.ErrTimeout` errors, and mutex-serialized typed `ProgressEvent` callbacks via `req.OnProgress` for stage transitions and per-reviewer completions.
- `types.go`: Core domain structs (`Request`, `Result`, `ProgressEvent`, `Finding`, `Challenge`, `AdjudicatedItem`, `CoverageAudit`, `RoleProvider`, `AccessPolicy`, `EstimateSummary`) and `ErrSemanticValidation` (kept distinct from `secerr.ErrValidation` so unrepairable LLM output exits `1`, not `2`).
- `schemas.go`: Minified, cross-provider JSON Schemas (`Stage2Schema`, `Stage3Schema`, `Stage4Schema`).
- `validate.go`: `ValidateStage2`, `ValidateStage3`, `ValidateStage4` — enforces both JSON Schema and semantic rules (no placeholder text, 8 KiB field caps, `no_findings` consistency, Stage 3 finding-ID integrity, Stage 4 complete `F-*` partition and 1-to-1 charter coverage).
- `prompts.go`: Builds Stage 2/3/4 and repair prompts, anonymizes findings for Stage 3 (stripping charter IDs/names/categories), and enforces the 24 KiB `ValidateCharterPromptBudget` limit across all providers.
- `framing.go`: Wraps untrusted evidence in per-call 128-bit random delimiters (`WrapUntrustedData`), truncates safely on UTF-8 boundaries, and extracts payloads for repair retries.
- `normalize.go`: `NormalizeResult` — sorts findings deterministically by severity/confidence/location, assigns sequential `A-001..` IDs, deep-clones `EstimateSummary`, and converts nil slices to empty `[]`.
- `diag.go`: Thread-safe `diagLogger` writing structured progress lines to `stderr`.

## Invariants & Guards
- **Acyclic imports:** Imports only `internal/charter`, `internal/evidence`, `internal/provider`, `internal/secerr`, and stdlib (never `config`, `report`, `service`, `cli`, or `mcpserver`).
- **Fail-fast cleanup & quorum-guarded timeout degradation:** Fatal errors (`ErrAuth`, `ErrIsolation`, `ErrTrustBoundary`, `ErrUnavailable`, outer `ctx` cancel) immediately cancel sibling goroutines and wait (`wg.Wait()`) before returning so staged temp workspaces can always be deleted cleanly. Single-reviewer `provider.ErrTimeout` (when outer `ctx` and `stageCtx` are alive) degrades to `FlaggedOutput` + `Warnings` without canceling siblings, guarded by Stage 2 quorum (`>= ceil(N/2)` valid reviewers) and deterministic `enforceDegradationAudit` (`Status = "gap"` + `BlindSpots`).
- **Mutex-serialized progress:** `completedCount` and `timedOutCount` are incremented inside the same mutex critical section as `OnProgress(ProgressEvent)` (only when `stageCtx.Err() == nil`) so counts never invert under concurrency.
- **Inline fallback pre-check:** Whenever any active role uses `ToolPolicyNone`, `InlinePack(0)` runs upfront so truncation warnings propagate to `Result.Warnings`, `stderr`, and Stage 4.

## Testing Notes
- Run tests: `go test -count=1 -v ./internal/review/...`.
