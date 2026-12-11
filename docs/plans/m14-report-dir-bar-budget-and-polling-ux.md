# Plan: M14 — Optional `report_dir` Override, Large BAR Inline Budget & Polling UX

- **Spec:** [m14-report-dir-bar-budget-and-polling-ux.md](../specs/m14-report-dir-bar-budget-and-polling-ux.md)
- **Issue / Epic:** `#19` (Parent: `#17`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M14 (`#19`) in **3 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR** and then the **Post-CAR Feedback Archive** executed last right before commit/push:
1. **Stage 1 — `512 KiB` Inline Budget, Exact Breakdown & Unified `Estimate` Preflight (`internal/evidence`, `internal/service`):**
   - Raise `DefaultCaps().MaxInlineBytes` from `256 << 10` to `512 << 10` (`524,288` bytes) in `internal/evidence/types.go`.
   - In `internal/evidence/inline.go`, unify framing/section-size calculation via `inlineNonceHexLen = 32`, `inlineFramingOverhead()`, `formatPrimaryInlineBudgetError`, and `(w *StagedWorkspace) CheckPrimaryInlineBudget(maxBytes int64) error` (handling `maxBytes == 0` fallback to `w.defaultMaxInlineBytes` / `DefaultCaps().MaxInlineBytes`, summing ALL primary sections even after the first crossing); have `InlinePack(maxBytes)` call `w.CheckPrimaryInlineBudget(maxBytes)` first so both paths share ONE single implementation and emit identical errors.
   - In `internal/service/estimate.go`, call `panel.ws.CheckPrimaryInlineBudget(panel.caps.MaxInlineBytes)` when `panel.resolvedAccess == config.AccessInline` (after `defer panel.ws.Close()`, guaranteeing zero leaked tempdirs).
2. **Stage 2 — `CompletedAt` Metadata (`internal/review`, `internal/report`):**
   - Add `CompletedAt time.Time` (`json:"completed_at,omitempty"`) to `review.Result`, set to `time.Now().UTC()` in `orchestrator.go`, preserved in `normalizeResult`.
   - Render `- **Completed At:** \`<RFC3339>\`` directly after `- **Duration:**` in `internal/report/markdown.go` (omitted when zero) and `"completed_at"` (`omitempty`) in `internal/report/json.go`.
3. **Stage 3 — `report_dir` Override, `start_review` Fail-Fast Preflight & Blocking Guidance (`internal/mcpserver`, `docs/mcp.md`):**
   - Add optional `ReportDir` to `reviewInput` / `reviewInputSchema()` (shared by `skeptics_start_review` and `skeptics_review`).
   - Implement ONE resolver `resolveAndValidateReportDir` and ONE shared per-segment `os.Root` walker `validateReportDirSegments(root, relDir, allowMissingLeaf)` (checking `ModeSymlink|ModeIrregular` on every segment) called at BOTH prepare time and write time; store `reportRoot` + `reportRelDir` on `preparedReview`; keep `saveReviewReport` as a thin wrapper into `saveReviewReportAt` with concurrent `Mkdir` `os.ErrExist` tolerance + `O_EXCL` (best-effort save failure never fails the review).
   - Add `prep.toEstimateRequest()` derived from `prep.req` (sharing all staging/estimator fields) and invoke `s.backend.Estimate(callCtx, prep.toEstimateRequest())` in `handleStartReview` BEFORE allocating `jobID` or acquiring `reviewSem` (zero dead `job_id`s).
   - Build `startReviewMessage()` from `waitSecondsGuidance()` warning explicitly `"You will NOT be notified automatically when it finishes; call skeptics_get_review now to wait for results."`.
   - Update `docs/mcp.md` with `report_dir`, `512 KiB` default inline budget, fail-fast preflight, and blocking guidance.
4. **Post-CAR Step (Executed Last, After Milestone Council CAR Passes):**
   - Read `docs/field-feedback.md` fresh, archive the 14 v5-resolved entries by exact heading verbatim into `docs/field-feedback-archive.md` (preserving any newly-arrived entries logged during M14 untouched), record all v5 rulings in `## Standing themes`, and verify byte-identical preservation + exact counts via executable PowerShell script.

**Shared helpers unified:**
- `inlineNonceHexLen`, `inlineFramingOverhead()`, `formatPrimaryInlineBudgetError`, and `(w *StagedWorkspace) CheckPrimaryInlineBudget` in `internal/evidence/inline.go`.
- `resolveAndValidateReportDir`, `validateReportDirSegments`, and `saveReviewReportAt` in `internal/mcpserver/save_report.go`.
- `waitSecondsGuidance()` → `startReviewMessage()` in `internal/mcpserver/jobs.go`.

---

## Stage 1: `512 KiB` Inline Budget, Exact Breakdown & Unified `Estimate` Preflight
**Files touched:**
- `internal/evidence/types.go`, `internal/evidence/inline.go`
- `internal/evidence/stage_test.go`, `internal/evidence/inline_test.go`, `internal/evidence/context.md`
- `internal/service/estimate.go`, `internal/service/service_test.go`, `internal/service/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `DefaultCaps().MaxInlineBytes == 512 << 10` (`524,288` bytes).
  - `InlinePack` calls `w.CheckPrimaryInlineBudget(maxBytes)` first, sharing `inlineNonceHexLen = 32`, `inlineFramingOverhead()`, `formatInlineSection`, and `formatPrimaryInlineBudgetError` in ONE implementation.
  - `Stage()` invariant keeps primary roles (`task`, `rules`, `diff`, `target`) strictly before non-primary roles (`context`, `repo`).
  - `service.Estimate` passes explicit `panel.caps.MaxInlineBytes` (never magic `0`) and cleans up its staging tempdir on both success and failure.
- **Failing tests to write first:**
  1. `internal/evidence/stage_test.go` & `internal/evidence/inline_test.go`:
     - Update `DefaultCaps().MaxInlineBytes` assertion to `512 << 10`.
     - `TestInlineBudget_ExactBoundaryParityAndBreakdown`:
       - Hardcoded golden-literal fixture with multiple primary sections (`task`, `rules`, `diff`, `targets/01-first.md`, `targets/02-second.md`) where an **early** primary section (`rules` or `targets/01-first.md`) crosses `maxBytes` and further primary sections follow: assert `offendingRelPath` is the first crossing section AND `measured total` equals the hardcoded golden sum of `framing + ALL primary roles` from BOTH `InlinePack` and `CheckPrimaryInlineBudget`.
       - Exact boundary parity table at `maxBytes - 1` (accepted), `maxBytes` (accepted), and `maxBytes + 1` (rejected), plus an inline CAR fixture with non-primary sections and `CheckPrimaryInlineBudget(0)` fallback test.
     - `TestInlineBudget_Default512KiBAndCustomCap`: assert a 300 KiB BAR plan succeeds under default `512 KiB` cap, and a smaller custom `MaxInlineBytes` cap is honored identically by both methods.
  2. `internal/service/service_test.go`:
     - `TestServiceEstimate_InlineBudgetPreflight`: redirect `TMP`/`TEMP`/`TMPDIR` via `t.Setenv` to a fresh `t.TempDir()`:
       - Under-budget 300 KiB BAR plan → `Estimate` succeeds and temp dir is empty.
       - Oversized BAR plan (`> 512 KiB`) → `Estimate` fails fast with `secerr.ErrValidation` containing measured total + per-role breakdown AND temp dir is empty (zero leaked tempdirs).
       - Smaller configured `MaxInlineBytes` cap → `Estimate` honors it, fails fast with breakdown, AND temp dir is empty.
       - CAR with repo and large target (`access: auto` → `read-only`) → `Estimate` succeeds (NOT falsely rejected).

### 2. Deliberate Break / Stress Check
- Temporarily perturb `inlineFramingOverhead()` by `-1` byte and confirm the hardcoded golden-literal assertion fails!
- Temporarily return at the first crossing in `CheckPrimaryInlineBudget` (without summing remaining primary sections) and confirm the early-crossing multi-target golden total fails!
- Temporarily move `defer panel.ws.Close()` after `CheckPrimaryInlineBudget` in `service.Estimate` and confirm the zero-tempdir assertion fails!

### 3. Green (Minimal Implementation)
- Update `DefaultCaps().MaxInlineBytes` to `512 << 10` in `internal/evidence/types.go`.
- Implement `inlineNonceHexLen`, `inlineFramingOverhead()`, `formatPrimaryInlineBudgetError`, and `CheckPrimaryInlineBudget` in `internal/evidence/inline.go`, calling `w.CheckPrimaryInlineBudget(maxBytes)` at the top of `InlinePack`.
- Call `panel.ws.CheckPrimaryInlineBudget(panel.caps.MaxInlineBytes)` in `internal/service/estimate.go` when `panel.resolvedAccess == config.AccessInline`.
- Verify: `go vet ./... && go test -count=1 ./...` (full suite so any cross-package old-cap assertions surface immediately).

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md` and `internal/service/context.md`.

---

## Stage 2: `CompletedAt` Metadata (`internal/review`, `internal/report`)
**Files touched:**
- `internal/review/types.go`, `internal/review/orchestrator.go`, `internal/review/normalize.go`
- `internal/review/orchestrator_test.go`, `internal/review/context.md`
- `internal/report/markdown.go`, `internal/report/json.go`, `internal/report/report_test.go`, `internal/report/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `schema_version: 1` JSON backward compatibility: `completed_at` uses `omitempty` and is absent when `CompletedAt.IsZero()`.
  - `NormalizeResult` preserves `CompletedAt` unchanged.
- **Failing tests to write first:**
  1. `internal/review/orchestrator_test.go`:
     - Capture `before := time.Now().UTC()`, run `orchestrator.Run`, capture `after := time.Now().UTC()`, assert `res.CompletedAt` is UTC and `!res.CompletedAt.Before(before) && !res.CompletedAt.After(after)`, and `NormalizeResult(res).CompletedAt.Equal(res.CompletedAt)`.
  2. `internal/report/report_test.go`:
     - `TestRenderCompletedAtMetadata`: non-zero `CompletedAt` renders `- **Completed At:** \`2026-12-10T18:00:00Z\`` directly after `- **Duration:**` in Markdown and `"completed_at": "2026-12-10T18:00:00Z"` in `RenderJSON`; zero `CompletedAt` omits `- **Completed At:**` from Markdown and omits `"completed_at"` key from JSON.

### 2. Deliberate Break / Stress Check
- Temporarily drop copying `CompletedAt` in `normalizeResult` and confirm the `NormalizeResult` + `RenderMarkdown` test fails.

### 3. Green (Minimal Implementation)
- Add `CompletedAt time.Time` (`json:"completed_at,omitempty"`) to `review.Result`, set `time.Now().UTC()` in `orchestrator.go`, preserve in `normalize.go`.
- Render `- **Completed At:**` in `internal/report/markdown.go` and `CompletedAt string` (`omitempty`) in `internal/report/json.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 3: `report_dir` Override, `start_review` Fail-Fast Preflight & Blocking Guidance
**Files touched:**
- `internal/mcpserver/save_report.go`, `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`
- `internal/mcpserver/save_report_test.go` (or `jobs_test.go` / `server_test.go`), `internal/mcpserver/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `resolveAndValidateReportDir` + `validateReportDirSegments(root, relDir, allowMissingLeaf)` enforce `SaveReports=false` → `ErrValidation`, relative without `repo` → `ErrValidation`, `--root` containment → `ErrTrustBoundary`, and `ModeSymlink|ModeIrregular` on EVERY segment at BOTH prepare time and write time via `os.OpenRoot(matchedRoot)`.
  - `saveReviewReport` delegates to `saveReviewReportAt`; concurrent `Mkdir` tolerates `os.ErrExist` and re-`Lstat`s; file creation uses `O_EXCL`; best-effort save failure never fails a completed review.
  - `prep.toEstimateRequest()` copies every staging/estimator field identically from `prep.req`; `handleStartReview` runs `s.backend.Estimate(callCtx, prep.toEstimateRequest())` BEFORE issuing `jobID` or acquiring `reviewSem`.
  - `startReviewMessage()` derives from `waitSecondsGuidance()`.
- **Failing tests to write first:**
  1. `internal/mcpserver/save_report_test.go` / `jobs_test.go`:
     - Default (`report_dir == ""`) preserves `<target-dir>/skeptics-reviews/` unchanged.
     - Existing allowlisted absolute `report_dir` AND repo-relative `report_dir` with `repo` save `<stem>-<ts>.md` directly inside `report_dir` (no nested `skeptics-reviews/`) and include `- **Completed At:**` in the saved file — tested through BOTH `skeptics_start_review` AND synchronous `skeptics_review`.
     - Non-existent single child of existing allowlisted parent creates dir and saves cleanly; deterministic pre-created-after-validate test AND 2-goroutine start-barrier concurrent `saveReviewReportAt` test with distinct stems targeting the same new `report_dir` both succeed.
     - Write-time TOCTOU symlink/junction swap test: multi-segment `report_dir` (`docs/plans/reviews`) where after prepare time we swap (a) an **intermediate** segment (`docs`) for an in-root symlink/junction, (b) the leaf for an in-root symlink/junction, and (c) the leaf for an escaping symlink/junction (using non-privileged Windows `mklink /J` junction on Windows, `os.Symlink` on Unix — never silently skipping!) → `saveReviewReportAt` rejects all 3; in `jobs_test.go`, a write-time save failure still completes the job and returns the full Markdown report.
     - Prepare-time negative validation table: `SaveReports=false` (`ErrValidation`), relative without `repo` (`ErrValidation`), relative `../escape` with `repo` (`ErrTrustBoundary`), out-of-root (`ErrTrustBoundary`), prepare-time in-root symlink/junction (`ErrValidation`), prepare-time escaping symlink/junction (`ErrValidation`), prepare-time intermediate-segment symlink/junction (`ErrValidation`), existing regular file (`ErrValidation`), missing grandparent (`ErrValidation`).
  2. `internal/mcpserver/jobs_test.go` & `server_test.go`:
     - `TestPreparedReviewToEstimateRequestParity`: assert every field read by `prepareReviewPanel` (`Mode`, `Access`, `RepoRoot`, `Targets`, `DiffSpec`, `Rules`, `Task`, `FocusPaths`, `MaxReviewers`, `Charters`, `Timeout`, `MaxRetries`, `Profile`, `Provider`, `Model`) matches between `prep.req` and `prep.toEstimateRequest()`.
     - `skeptics_start_review` response `message` contains `"NOT be notified automatically"` AND `waitSecondsGuidance()`.
     - `skeptics_start_review` fail-fast tests (ALL using real `service.Service` — explicit BAR, auto-without-repo, and MCP `skeptics_estimate` oversized): tool result `IsError == true`, contains `[validation]` + measured byte breakdown, contains NO `job_id`, and `len(s.jobs.jobs) == 0`; fill ALL `reviewSem` slots first and send an oversized BAR request asserting immediate `[validation]` (NOT `ErrBusy`, proving preflight runs BEFORE `reviewSem`!); auto-with-repo CAR large target is NOT falsely rejected.

### 2. Deliberate Break / Stress Check
- Temporarily remove the per-segment loop in `validateReportDirSegments` (leaving only leaf `Lstat`) and confirm the intermediate-segment symlink/junction TOCTOU swap test fails!
- Temporarily remove `os.ErrExist` tolerance on `root.Mkdir` and confirm the pre-created-after-validate / concurrent-`Mkdir` test fails!
- Temporarily skip `s.backend.Estimate` preflight in `handleStartReview` and confirm the oversized BAR `start_review` test fails (issues a `job_id` instead of `[validation]`).
- Temporarily replace `waitSecondsGuidance()` in `startReviewMessage()` with a hardcoded string and confirm the `startReviewMessage()` test fails.

### 3. Green (Minimal Implementation)
- Implement `resolveAndValidateReportDir`, `validateReportDirSegments`, and unified `saveReviewReportAt` (with `saveReviewReport` delegating to it) in `internal/mcpserver/save_report.go`; carry `reportRoot` + `reportRelDir` on `preparedReview`; wire `ReportDir` in `server.go` and `jobs.go`.
- Implement `prep.toEstimateRequest()`, wire `s.backend.Estimate` preflight before `reviewSem`/`jobID`, and wire `startReviewMessage()` in `internal/mcpserver/jobs.go`.
- Update `docs/mcp.md`.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Confirm `rg -n "func saveReviewReport" internal/mcpserver` shows only the single unified writer (`saveReviewReportAt` + thin wrapper).
- Update `internal/mcpserver/context.md`.

---

## Post-CAR Step: Feedback Archive (Executed Last)
**Executed ONLY after Stages 1–3 and the Milestone Council CAR + any CAR fixes are complete and green.**
- Read `docs/field-feedback.md` fresh.
- Archive the 14 v5-resolved entries by exact heading verbatim into `docs/field-feedback-archive.md` (under `## v5 (M13 & M14)`), each with one `**Resolution:**` line (`Fixed (M13 5874810 / M14)` or `Declined (v5 ruling)`):
  - `### 2026-12-10 · ED DM Helper · BAR (failed twice in Stage 4) · spec (A9 Part 1: battlefield grid, backdrop, pan/zoom & terrain, 130 lines)`
  - `### 2026-12-10 · DOGMud · CAR · diff (touch plan 3b-0a, 55 files, ~3.1k insertions)`
  - `### 2026-12-09 · ED DM Helper · Plan CAR (second pass) · plan (A8 part 2, revised, 3,194 lines)`
  - `### 2026-12-09 · ED DM Helper · BAR refused, Plan CAR · plan (A8 part 2, Legend ledger, 2,877 lines)`
  - `### 2026-12-09 · DOGMud · CAR · code diff on a git worktree (quest early actions plan 1, PR #1028)`
  - `### 2026-12-09 · CritBench · CAR (plan) on a git worktree · plan (#672 slice 4, typed verdicts for a builder)`
  - `### 2026-12-09 · DOGMud · CAR (plan) on the main checkout · plan (quest early actions, plan 2: content opt-ins)`
  - `### 2026-12-09 · DOGMud · CAR (code) on a worktree · diff origin/master...HEAD (quest early actions, plan 2 build)`
  - `### 2026-12-09 · DOGMud · Plan CAR on a spec · touch 3b (More, Items, Companions, storage, wide decks)`
  - `### 2026-12-10 · DOGMud · Plan CAR on a plan · touch 3b-0b (Wake, The Void's start exit, coverage rows)`
  - `### 2026-12-10 · DOGMud · CAR on a branch diff · touch 3b-0b build (Wake, The Void's start exit)`
  - `### 2026-12-10 · DOGMud · Plan CAR on a spec · private stack-identity exploit fix`
  - `### 2026-12-10 · DOGMud · Plan review · private stack-identity implementation plan`
  - `### 2026-12-10 · DOGMud · CAR on a branch diff · private stack-identity build`
  *(Preserving `### 2026-12-09 · CritBench · BAR · plan (1c data slice...)`, `### 2026-12-09 · DOGMud · Plan CAR on a plan · touch 3b-0a...`, and any newly-arrived entries logged during M14 untouched in `docs/field-feedback.md`!)*
- Update `## Standing themes` in `docs/field-feedback.md` with all v5 rulings (in-repo `skeptics-reviews/` default with optional `report_dir`; no chunking BAR plans; no BAR `read-only` mode; `wait_seconds` capped at `120`; no MCP server-initiated completion notifications; no one-hop AST call-graph staging per M13 §5).
- Run executable per-block PowerShell verification asserting `24` total archived blocks (`10 + 14`), each with `1` valid `**Resolution:**`, byte-identical body preservation for archived blocks, and none of the 14 archived headings remaining in `docs/field-feedback.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (512 KiB Inline Budget & Unified Preflight):** `DefaultCaps().MaxInlineBytes == 512 KiB`; single `CheckPrimaryInlineBudget` called by `InlinePack`, `service.Estimate`, and `skeptics_start_review` with exact breakdown, zero leaked tempdirs, and pre-`reviewSem` fail-fast | - Hardcoded golden-literal early-crossing multi-section breakdown + `maxBytes-1`/`maxBytes`/`maxBytes+1` + `maxBytes==0` parity tests.<br>- Zero-tempdir `service.Estimate` tests.<br>- Real-service `skeptics_start_review` (including full `reviewSem` pre-acquire test), auto-without-repo, MCP `skeptics_estimate`, and `prep.toEstimateRequest()` parity tests. | `go test -count=1 -v ./internal/evidence/... ./internal/service/... ./internal/mcpserver/...` |
| **DoD #2 (Optional `report_dir` Override):** In-repo default preserved; absolute & repo-relative `report_dir` via both `skeptics_start_review` & `skeptics_review`, shared per-segment `os.OpenRoot(matchedRoot)` symlink/junction/TOCTOU/concurrent-`Mkdir`/`O_EXCL` guards & best-effort partial failure | - Existing dir, new single-child dir, pre-created & 2-goroutine start-barrier concurrent `Mkdir`, intermediate + leaf in-root & escaping symlink/junction TOCTOU swaps, best-effort job completion, and 9-case prepare-time negative table pass. | `go test -count=1 -v ./internal/mcpserver/...` |
| **DoD #3 (Blocking Guidance & `CompletedAt`):** `startReviewMessage()` uses `waitSecondsGuidance()` + explicit no-notification warning; `CompletedAt` survives `NormalizeResult` and renders in Markdown/JSON/saved reports | - `orchestrator_test.go` (UTC + `[before, after]` bounds), `report_test.go`, `jobs_test.go`, and saved-report integration assertions pass. | `go test -count=1 -v ./internal/review/... ./internal/report/... ./internal/mcpserver/...` |
| **DoD #4 (CI, Council CAR & Archive):** Full vet/Linux/test/CAR/CI green + 14 resolved v5 entries archived cleanly | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, PowerShell archive count == 24, `gh run watch` green. | Full test suite + live CAR + PowerShell script + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M14 spec, M14 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **Post-CAR Feedback Archive:** Run the Post-CAR Step and executable PowerShell verification.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#19` and v5 Epic `#17`, and remind user to reinstall `skeptics.exe`.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR, 6 reviewers, `8m 18s`, 0 timeouts):**
  - `A-001`, `A-002`, `A-018` (Medium/Obs): Made `InlinePack` delegate to `CheckPrimaryInlineBudget` first (one implementation summing ALL primary sections after first crossing); added hardcoded golden-literal early-crossing multi-section fixture and `maxBytes == 0` fallback test; fixed deliberate breaks to fail golden literals.
  - `A-003` (Medium): Added explicit `TMP`/`TEMP`/`TMPDIR` zero-tempdir assertion and `defer panel.ws.Close()` deliberate break in `TestServiceEstimate_InlineBudgetPreflight`.
  - `A-004`, `A-005`, `A-006`, `A-012`, `A-013`, `A-014` (Medium/Concerns): Unified `resolveAndValidateReportDir`, `validateReportDirSegments(root, relDir, allowMissingLeaf)`, and `saveReviewReportAt`; added prepare-time symlink/junction + `..` escape rows, intermediate-segment TOCTOU swap (with non-privileged Windows `mklink /J`), synchronous `skeptics_review` `report_dir` test, and start-barrier + pre-created concurrent `Mkdir` tests.
  - `A-007`, `A-011` (Medium/Concern): Added full-`reviewSem` pre-acquire fail-fast test against real `service.Service` and `TestPreparedReviewToEstimateRequestParity`.
  - `A-008`, `A-009`, `A-010`, `A-015` (Low/Concern/Obs): Synced all Spec §5 rulings (plus M13 AST citation) into `Standing themes`; fixed `startReviewMessage()` break; ran `go test -count=1 ./...` at end of Stages 1 & 2; bounded `CompletedAt` within `[before, after]`.
