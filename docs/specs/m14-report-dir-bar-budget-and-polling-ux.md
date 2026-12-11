# Spec: M14 — Optional `report_dir` Override, Large BAR Inline Budget & Polling UX

- **Issue:** `#19` (Parent Epic: `#17`)
- **Status:** `Approved`
- **Target Version:** v5 (Part 2 of 2)

## 1. Background & Motivation (Why We Are Doing This)
Live v3/v4 dogfooding across `ED DM Helper`, `DOGMud`, and `CritBench` (`docs/field-feedback.md`) surfaced three concrete workflow/UX friction points that remained after M13 (`#18`):
1. **Uncontrolled auto-saved report location (cited in 6+ `DOGMud` and `CritBench` entries):** Auto-saved reports always land in `<target-dir>/skeptics-reviews/` or `<repo-root>/skeptics-reviews/` (in-repo default kept per owner ruling), with no way for callers to direct a review's report to a specific docs folder like `docs/superpowers/plans/skeptics-reviews/` without manually moving it afterward.
2. **Large BAR plans failing late with opaque inline-budget errors (`2026-12-09 · ED DM Helper · BAR refused`):** A 2,877-line (~167 KB) plan plus spec/rulings rules exceeded the 256 KiB default inline budget. Two UX bugs compounded the failure: (a) `skeptics_start_review` issued a `job_id` and returned `running`, only to fail on the first poll; and (b) the error (`primary evidence (targets/01-...md) exceeds inline budget of 262144 bytes`) did not report the measured total or per-role byte breakdown (framing vs. task vs. rules vs. targets), leaving callers guessing what filled the budget.
3. **`skeptics_start_review` idle-turn trap & missing completion timestamp (`2026-12-10 · DOGMud · Plan review`):** An agent called `skeptics_start_review` and ended its turn assuming it would be notified when the job finished, leaving the completed report sitting unread. Additionally, reports record duration (`7m 31s`) but not the completion timestamp (`Completed At`), making it harder to see how long a result sat.

## 2. User Outcome
1. In-repo `skeptics-reviews/` stays the default auto-save location, and callers can optionally pass `report_dir` (within `--root`) to save a review's Markdown report directly into a chosen directory.
2. Default inline budget rises to `512 KiB` (accommodating ~3,000-line plans + rules in BAR mode, ~128K tokens well within Claude/Gemini 200K–1M context windows); when primary evidence still exceeds the resolved inline budget, both `skeptics_estimate` and `skeptics_start_review` fail fast (before issuing a dead `job_id`) with an exact per-role measured byte breakdown.
3. `skeptics_start_review` explicitly tells callers they will NOT be notified automatically and must call `skeptics_get_review` immediately, and Markdown/JSON reports include a UTC `Completed At` (`completed_at`) timestamp.
4. Resolved v5 entries in `docs/field-feedback.md` are archived cleanly into `docs/field-feedback-archive.md`.

## 3. Verified Codebase Facts
- `internal/mcpserver/save_report.go`:
  - `saveReviewReport(resolvedRepo, resolvedTargets, markdown)` writes `<baseDir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` using `os.OpenRoot(absBaseDir)` + `O_EXCL` atomic creation, rejecting symlinks/reparse points and non-directories.
  - Best-effort contract: a disk write error logs a warning to `stderr` and returns the full finished review to the caller without failing the review.
- `internal/evidence/types.go`, `stage.go`, `inline.go`:
  - `DefaultCaps().MaxInlineBytes` is currently `256 << 10` (`262,144` bytes).
  - `Stage()` always appends primary roles (`task`, `rules`, `diff`, `target`) strictly BEFORE non-primary roles (`context`, `repo`) in `Manifest.StagedFiles`.
  - `InlinePack` iterates `Manifest.StagedFiles` in order, checking `projected := baseOverhead + int64(body.Len()) + int64(len(section))` and failing closed on `isPrimaryRole(sf.Role)`.
- `internal/service/estimate.go` & `internal/mcpserver/jobs.go`:
  - `service.Estimate` already runs `prepareReviewPanel` (zero LLM calls, stages workspace, resolves `mode`, `access`, and `caps`, and cleans up its tempdir via `defer ws.Close()`).
  - `handleStartReview` calls `prepareReviewCall(in)`, allocates `jobID`, spawns the background goroutine, and returns `Message: "Review started; poll skeptics_get_review with this job_id."`.
  - `waitSecondsGuidance()` already exists in `jobs.go` as the single constant-backed source of polling guidance (`45` / `<= 90` / `120`).
- `internal/review/types.go`, `orchestrator.go`, `normalize.go`, `internal/report/markdown.go`, `json.go`:
  - `review.Result` has `Duration time.Duration` (`JSONReport.DurationMs int64`), and no `CompletedAt` timestamp yet.
  - `schema_version: 1` uses additive `omitempty` fields for backward compatibility.

## 4. Prior-Art Unification Audit
- **Single report writer (`saveReviewReportAt`):** Reuse one `os.OpenRoot`-anchored writer for both default (`skeptics-reviews/`) and `report_dir` override paths, enforcing root containment and symlink checks at both prepare time (fail-fast) and write time (TOCTOU-safe).
- **Single inline-budget calculator (`internal/evidence/inline.go`):** Share ONE `inlineNonceHexLen = 32` constant, ONE framing-overhead helper (`inlineFramingOverhead`), ONE `formatPrimaryInlineBudgetError` formatter, and ONE `(w *StagedWorkspace) CheckPrimaryInlineBudget(maxBytes int64) error` method — zero raw-input duplicate calculators and zero duplicated `mode`/`access` routing predicates.
- **Single preflight path:** Both `service.Estimate` and `mcpserver.handleStartReview` reuse `service.Estimate` (which runs `prepareReviewPanel` + `ws.CheckPrimaryInlineBudget(panel.caps.MaxInlineBytes)` when `panel.resolvedAccess == config.AccessInline`), guaranteeing 100% parity with `InlinePack` and automatic tempdir cleanup on every early return.
- **Single polling guidance helper:** Reuse `waitSecondsGuidance()` in `handleStartReview`'s response `Message`.

## 5. User Rulings & Out of Scope
- **Owner ruling:** Keep in-repo `skeptics-reviews/` as the default report save location; `report_dir` is an explicit opt-in override only.
- **Out of scope:** Chunking BAR plans by `### Task` headings (blinds cross-task review); BAR `read-only` mode; raising `wait_seconds` past `120`; MCP server-initiated completion notifications.

## 6. Design Outline

### 6.1 Optional `report_dir` Override (`internal/mcpserver/save_report.go`, `server.go`, `jobs.go`, `docs/mcp.md`)
- Add optional `ReportDir string` (`json:"report_dir,omitempty"`) to `reviewInput` and `"report_dir"` (`type: "string"`) to `reviewInputSchema()` (shared by `skeptics_start_review` and `skeptics_review`).
- **Resolution & Validation Rules (in `prepareReviewCall`):**
  - If `strings.TrimSpace(in.ReportDir) != ""`:
    - When `!s.cfg.SaveReports`: fail closed with `secerr.ErrValidation` (`"report_dir cannot be set when --save-reports is disabled"`), preventing callers from assuming a report was saved when saving is off.
    - **Relative path resolution:** If `in.ReportDir` is relative, resolve it against `resolvedRepo` when `repo` is provided; if `repo` is empty, reject relative `report_dir` with `secerr.ErrValidation` (`"relative report_dir requires repo; pass an absolute path inside --root"`).
    - **Allowlist & containment:** Validate the resolved `report_dir` against the server's configured `--root` allowlist, returning the matched canonical root (`matchedRoot`) and relative path (`relDir`), rejecting any path outside `--root` with `secerr.ErrTrustBoundary`.
    - **Directory/symlink check:** Anchor at `os.OpenRoot(matchedRoot)` and walk each relative segment via `root.Lstat`: reject any symlink or reparse point (`secerr.ErrValidation`), reject an existing non-directory (`secerr.ErrValidation`), and if the final segment does not exist yet, require its immediate parent to already exist as a real directory (reject missing grandparent trees like `a/b/c` where `a/b` does not exist with `secerr.ErrValidation`).
- **Write-Time Revalidation & Concurrency (`saveReviewReportAt`):**
  - When `overrideDir == ""`: preserve existing `<baseDir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` behavior.
  - When `overrideDir != ""`: derive `stem` via `deriveReportLocation(resolvedRepo, resolvedTargets)`, re-open `os.OpenRoot(matchedRoot)` at write time, re-verify every relative segment via `root.Lstat` (rejecting any in-root or escaping symlink/reparse point swapped in during the review!), attempt `root.Mkdir(relDir, 0o755)` tolerating `os.ErrExist` (concurrent-safe when two jobs finish into the same new directory), re-`Lstat` `relDir` confirming it is a real directory, and open `<relDir>/<stem>-<YYYYMMDD-HHMMSS>.md` with `O_WRONLY|O_CREATE|O_EXCL` through the root handle.
  - **Partial-failure semantics:** Consistent with existing best-effort auto-save, a write-time save failure NEVER fails a completed review — the full Markdown/JSON report is still returned to the caller, and the save error is logged to `stderr`.

### 6.2 `512 KiB` Inline Budget, Exact Byte Breakdown & Unified Fail-Fast Preflight (`internal/evidence`, `internal/service`, `internal/mcpserver`)
- Raise `DefaultCaps().MaxInlineBytes` in `internal/evidence/types.go` from `256 << 10` (`262,144`) to `512 << 10` (`524,288`).
- In `internal/evidence/inline.go`:
  - Define `inlineNonceHexLen = 32` and one shared `inlineFramingOverhead() int64` helper used by both `InlinePack` and `CheckPrimaryInlineBudget`.
  - Implement `(w *StagedWorkspace) CheckPrimaryInlineBudget(maxBytes int64) error` (reusing the exact same `formatInlineSection` and cumulative projection over primary roles as `InlinePack`; when `maxBytes == 0`, uses `w.defaultMaxInlineBytes` falling back to `DefaultCaps().MaxInlineBytes`):
    - Tracks per-role formatted byte sums (`task`, `rules`, `diff`, `targets`) plus `framing` (`inlineFramingOverhead()`).
    - When cumulative bytes exceed `maxBytes` on a primary section, records the first primary section that crosses `maxBytes` as `offendingRelPath` (with its exact `fileBytes`), continues summing remaining primary sections so `measured total` is exact across all primary inputs, and formats via one shared `formatPrimaryInlineBudgetError`:
      `primary evidence (<offendingRelPath>, <fileBytes> bytes) exceeds inline budget of <maxBytes> bytes (measured total: <totalBytes> bytes = framing <framingBytes>[ + task <N>][ + rules <N>][ + diff <N>][ + targets <N>])`
      (always showing `framing` plus every non-zero primary role in fixed order `task`, `rules`, `diff`, `targets`, where `totalBytes == framing + sum(roles)`).
  - Have `InlinePack` call the exact same breakdown formatter when `projected > maxBytes` on `isPrimaryRole(sf.Role)` so both code paths emit identical messages.
- **Unified fail-fast in `service.Estimate` (`internal/service/estimate.go`):**
  - After `prepareReviewPanel` stages `panel.ws` and resolves `panel.resolvedAccess` and `panel.caps`: whenever `panel.resolvedAccess == config.AccessInline`, call `panel.ws.CheckPrimaryInlineBudget(panel.caps.MaxInlineBytes)` (explicit resolved cap, never magic `0`) and return the `ErrValidation` breakdown immediately (`defer panel.ws.Close()` guarantees zero leaked tempdirs).
- **Unified fail-fast in `mcpserver.handleStartReview` (`internal/mcpserver/jobs.go`):**
  - Before allocating `jobID` or acquiring `reviewSem`, invoke `s.backend.Estimate(callCtx, prep.toEstimateRequest())` (zero LLM calls, runs the exact same `prepareReviewPanel` + `CheckPrimaryInlineBudget` + `focus_paths` validation and cleans up its tempdir immediately): if it returns an error, return `toolErrorResult(err)` immediately with NO `job_id` issued and zero jobs created.

### 6.3 `skeptics_start_review` Blocking Guidance & `Completed At` Metadata (`internal/mcpserver`, `internal/review`, `internal/report`)
- **`skeptics_start_review` response (`internal/mcpserver/jobs.go`):**
  - Build `startReviewMessage()` from `waitSecondsGuidance()`:
    `"Review started in background. You will NOT be notified automatically when it finishes; call skeptics_get_review now to wait for results. " + waitSecondsGuidance()`
  - Update `docs/mcp.md` to document `report_dir` (including relative-path resolution against `repo`), `512 KiB` default inline budget, fail-fast preflight, and explicit blocking guidance.
- **`Completed At` timestamp (`internal/review/types.go`, `orchestrator.go`, `normalize.go`, `internal/report/markdown.go`, `json.go`):**
  - Add `CompletedAt time.Time` (`json:"completed_at,omitempty"`) to `review.Result`, set to `time.Now().UTC()` in `orchestrator.go` when assembling `Result`, and preserved unchanged by `normalizeResult`.
  - In `internal/report/markdown.go` (`RenderMarkdown`): when `!norm.CompletedAt.IsZero()`, render `- **Completed At:** \`<RFC3339 UTC>\`` directly after `- **Duration:**` in `## Run Metadata` (omitted when zero).
  - In `internal/report/json.go` (`JSONReport`): add `CompletedAt string` (`json:"completed_at,omitempty"`), set to `norm.CompletedAt.UTC().Format(time.RFC3339)` when `!norm.CompletedAt.IsZero()` (omitted when zero, preserving `schema_version: 1` compatibility).

### 6.4 Post-CAR Step: Feedback Archive (Executed Last)
- Executed ONLY after Stages 1–3 and the Milestone Council CAR + any CAR fixes are complete and green.
- Read `docs/field-feedback.md` fresh, archive every v5-resolved entry (exact headings listed in the M14 Plan) verbatim into `docs/field-feedback-archive.md` (preserving any newly-arrived entries logged during M14 untouched), record v5 rulings in `## Standing themes`, and verify byte-identical block preservation and exact counts via executable PowerShell script.

## 7. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `report_dir` enforces `--root` containment (`ErrTrustBoundary`), rejects `SaveReports=false` (`ErrValidation`), rejects relative `report_dir` without `repo` (`ErrValidation`), rejects symlinks/reparse points at BOTH prepare time and write time via `os.OpenRoot(matchedRoot)`, tolerates concurrent `Mkdir` `os.ErrExist`, and uses `O_EXCL` atomic creation.
  - `DefaultCaps().MaxInlineBytes == 512 << 10`; `InlinePack` and `CheckPrimaryInlineBudget` share `inlineFramingOverhead()` and `formatPrimaryInlineBudgetError`, and `Stage()` invariant keeps primary roles strictly before non-primary roles.
  - `schema_version: 1` JSON backward compatibility preserved (`completed_at` `omitempty` when zero).
- **Tests:**
  - `internal/evidence/inline_test.go` & `stage_test.go`:
    - Assert `DefaultCaps().MaxInlineBytes == 512 << 10`.
    - Exact boundary parity table test at `maxBytes - 1`, `maxBytes`, and `maxBytes + 1` (with multiple roles including `task`, `rules`, `diff`, `targets` and long `RelPath`s, plus an inline CAR fixture with non-primary sections) asserting identical accept/reject decisions and exact golden error breakdown (`total == framing + sum(roles)`) from both `InlinePack` and `CheckPrimaryInlineBudget`.
    - Assert a 300 KiB BAR plan succeeds under the new `512 KiB` default cap, and a non-default configured `MaxInlineBytes` cap is honored identically.
  - `internal/service/service_test.go`:
    - `Estimate` with under-budget 300 KiB BAR plan succeeds; `Estimate` with oversized BAR target (`> 512 KiB`) and with a smaller configured `MaxInlineBytes` fails fast with `[validation]` + exact breakdown and leaves zero tempdirs; CAR with repo and large target is NOT falsely rejected.
  - `internal/mcpserver/save_report_test.go`, `server_test.go`, `jobs_test.go`:
    - `report_dir` omitted → existing `<target-dir>/skeptics-reviews/` unchanged.
    - `report_dir` existing allowlisted absolute dir AND relative dir with `repo` → saves `<stem>-<ts>.md` directly inside `report_dir` (no nested `skeptics-reviews/`).
    - `report_dir` non-existent single child of existing allowlisted parent → creates dir and saves cleanly; two concurrent `saveReviewReportAt` goroutines creating the same new `report_dir` both succeed.
    - `report_dir` write-time TOCTOU swap test: replace `report_dir` with an in-root symlink and with an escaping symlink after prepare time → `saveReviewReportAt` rejects both, AND in `jobs_test.go` a write-time save failure still returns the completed review result without failing the job.
    - `report_dir` negative validation tests: `SaveReports=false` (`ErrValidation`), relative without `repo` (`ErrValidation`), out-of-root (`ErrTrustBoundary`), existing regular file (`ErrValidation`), missing grandparent (`ErrValidation`).
    - `skeptics_start_review` response `message` asserts `"NOT be notified automatically"` AND `waitSecondsGuidance()`.
    - `skeptics_start_review` fail-fast tests (explicit BAR, auto-without-repo, and MCP `skeptics_estimate` oversized): tool result `IsError == true`, contains `[validation]` + byte breakdown, contains NO `job_id`, and `len(s.jobs.jobs) == 0`; auto-with-repo CAR large target is NOT falsely rejected.
  - `internal/review/orchestrator_test.go` & `internal/report/report_test.go`:
    - `orchestrator.Run` sets non-zero UTC `Result.CompletedAt`; `NormalizeResult` preserves `CompletedAt`; `RenderMarkdown` renders `- **Completed At:** \`<RFC3339>\`` directly after `- **Duration:**` (also verified inside saved report file); `RenderJSON` emits `"completed_at"` when non-zero and omits it when zero.

## 8. Definition of Done
- [ ] In-repo `skeptics-reviews/` remains default, and optional `report_dir` override (absolute or repo-relative) saves directly into an allowlisted directory with prepare-time AND write-time `os.OpenRoot(matchedRoot)` symlink/TOCTOU/concurrent-`Mkdir`/`O_EXCL` guards (and best-effort partial-failure semantics).
- [ ] Default `MaxInlineBytes` is `512 KiB`; `InlinePack`, `CheckPrimaryInlineBudget`, `service.Estimate`, and `skeptics_start_review` share one exact formula and fail fast on primary inline-budget overflow with exact per-role measured byte breakdown and zero dead `job_id`s.
- [ ] `skeptics_start_review` response explicitly warns callers they will not be notified automatically and must call `skeptics_get_review`; `Result.CompletedAt` survives `NormalizeResult` and renders in Markdown `## Run Metadata` and JSON `completed_at` (`omitempty`).
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, Post-CAR feedback archive, and GitHub CI pass cleanly, closing `#19` and v5 Epic `#17`.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR, 6 reviewers, `7m 37s`, 0 timeouts):**
  - `A-001`, `A-002`, `A-008`, `A-013` (High/Concern/Obs): Deleted raw-input `EstimatePrimaryInlineBytes` and duplicated access predicate; unified `service.Estimate` and `mcpserver.handleStartReview` onto one staged `CheckPrimaryInlineBudget(panel.caps.MaxInlineBytes)` sharing `inlineNonceHexLen = 32`, `inlineFramingOverhead()`, and `formatPrimaryInlineBudgetError` with `InlinePack`.
  - `A-003` (Medium): Removed all draft either/or text: `report_dir` with `SaveReports=false` fails closed with `ErrValidation`; error format always prints `framing` + non-zero roles in fixed order with `offendingRelPath` = first primary section crossing `maxBytes`.
  - `A-004`, `A-015` (Medium/Obs): Added `maxBytes-1`/`maxBytes`/`maxBytes+1` boundary parity tests, non-default cap, inline CAR, auto-mode `start_review`, MCP `skeptics_estimate` oversized, and explicit no-`job_id` error response assertions.
  - `A-005`, `A-006`, `A-007`, `A-010` (Medium/Concerns): Anchored `saveReviewReportAt` at write time via `os.OpenRoot(matchedRoot)` with per-segment `Lstat` symlink checks + concurrent `Mkdir` `os.ErrExist` tolerance; defined relative `report_dir` resolution against `repo` (error without `repo`); documented best-effort save partial-failure semantics.
  - `A-009`, `A-012`, `A-014` (Concern/Obs): Documented 512 KiB (~128K tokens) vs 200K–1M model context windows; added `NormalizeResult` + saved-report `CompletedAt` test; specified byte-identical/exact-heading archive verification.
