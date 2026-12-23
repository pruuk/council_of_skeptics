# M20 Spec: `agy` Timeout Scaling, Stage 4 Degraded Fallback, Lean MCP Inline Reports, & v8 Archive

- **Epic:** #26 (v8: Field Feedback Reliability & Staging Overhaul)
- **Issue:** #28
- **Status:** Revised after BAR (`docs/specs/skeptics-reviews/m20-spec-bar.md`) — ready for owner approval

---

## 1. Why We Are Doing This

Post-v7 field feedback (`docs/field-feedback.md`, Dec 16–21) and our own M19 dogfood runs surfaced three operational reliability failures:

1. **`agy` provider timeouts & Stage 4 adjudication loss (Floodv2 + M19 dogfood):**
   - `agy` reviewer calls routinely take 3.0–5.0 minutes even on small/standard specs, causing `3m`/`5m` defaults to drop reviewers on timeout.
   - Worse, in Floodv2 M16, after 5/6 charters completed Stage 2 + Stage 3 (~18 minutes), Stage 4 (`adjudicator`) produced a valid-JSON initial draft that dropped a single candidate ID (`S3-001`), entered Stage 4 repair, and timed out — discarding the entire **27-minute** review with exit code 1.
   - Separately, in `BuildStage4UserPrompt` (`internal/review/prompts.go:423–425`), `in.EvidenceContext` is placed *before* `framedPacket` (`selected_charters`, `stage2_findings`, `stage2_task_question_checks`, `stage3_challenges`). On our M19 dogfood CAR, a large inline diff truncated the tail of the Stage 4 prompt, stripping `stage2_findings` completely and forcing a Stage 4 repair retry.
2. **Oversized MCP tool results (CritBench):**
   - A 72 KB rendered Markdown report exceeded the MCP host's tool-result size limit (forcing spill-to-disk) even though the server had already saved the full report to disk (`saved_report_path`).
3. **Post-v7 feedback archival:**
   - 44 post-v7 entries in `docs/field-feedback.md` need archival into `docs/field-feedback-archive.md` alongside v8's declined rulings in `Standing themes`.

---

## 2. Goals & Non-Goals

### Goals
1. **Centralized `agy` Timeout Floors & Stage 4 Budget Scaling:**
   - Centralize all timeout policy in `internal/service/bootstrap.go` backed by `internal/config`: raise `DefaultProfiles()["agy"].Timeout` to `6m`, use provider-aware scope floors (`agy`: `6m` small, `8m` standard, `12m` large; others: `3m`/`5m`/`10m`, clamped to `config.MaxTimeout = 30m`) when no explicit timeout is pinned, and remove the redundant `RecommendedTimeoutForScope` helper.
   - When the adjudicator timeout is NOT explicitly pinned (and provider is non-mock), compute `Stage4Timeout = min(base + base/2, config.MaxTimeout)` (`1.5x`) in `bootstrap.go` and pass it into `review.Request`; when explicitly pinned, honor the user's pinned timeout.
   - Give Stage 4 **repair** retries a tighter, fresh per-call budget (`<= baseTimeout`, never inflated by `1.5x`, and clamped to `remaining(ctx.Deadline()) - 15s` when `ctx` has a deadline) so hung repairs time out cleanly with `ctx.Err() == nil`.
2. **Stage 4 Prompt Ordering & Bounded Evidence Context:**
   - Place `framedPacket` **before** `in.EvidenceContext` in `BuildStage4UserPrompt`, AND cap `in.EvidenceContext` in Stage 4 to an explicit byte budget (`maxStage4EvidenceBytes = 256 KiB`) with preserved closing untrusted-data framing, an inline truncation notice to Stage 4, and a corresponding entry in `result.Warnings` so evidence truncation is never silent.
3. **Safe, Bounded Stage 4 Degraded Fallback (Zero `--fail-on` Bypass):**
   - Keep `invokeWithRepair` 100% Stage-4-agnostic and do NOT embed `Stage4Output` inside errors. Inside `runStage4`'s validation callback, track the **best** schema-valid, sanitized, provenance-checked draft whose sole semantic error was dropped candidate IDs (fewest `DroppedIDs`, tie-broken by latest attempt, recording the producing attempt's `Model`).
   - Always attempt normal Stage 4 repair first. ONLY if repair fails (`err != nil` with `ctx.Err() == nil`, or `flaggedOut != nil` after repair exhaustion) AND a recoverable draft exists that satisfies the **completeness bound** (`len(droppedIDs) < len(validFindingIDs)` AND `len(droppedIDs)*2 <= len(validFindingIDs)` — never salvage an all-empty or >50%-dropped draft):
     - Preserve every dropped Stage 2/3 candidate's details (`ID`, `severity`, `location`, `finding`, `evidence`) as a synthetic **Tier 2 Concern** (`A-DEGRADED-001`, ...) and record `DegradedDroppedMaxSeverity` (or `DroppedCandidates`) on `review.Result` so CLI `--fail-on` conservatively evaluates dropped candidates' severities too (CI safety gates NEVER fail open!).
     - Append a single-line sanitized warning (`DEGRADED STAGE 4: repair failed (<reason>); preserved <N> unaddressed candidate(s) as Tier 2 concerns: <IDs>`) and return `(draft, warnings, draftModel, nil)`.
   - Never degrade when `ctx.Err() != nil`, when all or >50% of candidates were dropped, when fabricated `source_finding_ids` exist, or when JSON/schema validation failed.
4. **Strictly Bounded Lean MCP Inline Reports (`internal/report`, `internal/mcpserver`):**
   - Define `const MaxInlineMCPReportBytes = 24 << 10` (24 KiB — no test-only config knob or mutable package hook; tests use real > 24 KiB fixtures).
   - When `SaveReports == true` and `saveReviewReport` succeeds with `savedPath != ""`:
     - Always persist the **full** pure Markdown report to `savedPath`.
     - Measure the complete inline response (`banner + fullMD`). If `len(banner + fullMD) > MaxInlineMCPReportBytes`, return the saved-path banner + `report.RenderLeanSummary(result, remainingBytes)` which deterministically caps excess warnings / Triage Summary rows (with `... (N more in saved report)`) so the returned MCP inline payload is strictly `<= MaxInlineMCPReportBytes`.
   - When `SaveReports == false`, `saveReviewReport` fails, or `len(banner + fullMD) <= MaxInlineMCPReportBytes`, return the full Markdown inline unchanged.
   - Document in `docs/mcp.md` that `SaveReports: true` assumes shared local filesystem read access (stdio MCP) and that `--save-reports=false` disables both disk writes and lean truncation for sandboxed/remote clients.
5. **v8 Feedback Archive:**
   - Move the 44 post-v7 entries (Dec 16–21) from `docs/field-feedback.md` to `docs/field-feedback-archive.md`, record v8 declined rulings in `Standing themes`, and update touched `context.md` files and `docs/mcp.md`. *(Post-M20 release step after `#28` merges green: close Epic `#26` and tag `v1.1.0`.)*

### Non-Goals
- **No weakening of Stage 4 provenance/schema/CI-gate guards:** Degraded fallback never accepts fabricated IDs, invalid schema JSON, >50% dropped candidates, or un-capped `target_text_only` confidence, and `--fail-on` never fails open on dropped high/critical candidates.
- **No CLI output truncation:** CLI `--out` and stdout always emit the full Markdown report.
- **No change to `mock` provider timeouts or `include_json` contract.**

---

## 3. Prior-Art Unification Audit

- **Timeouts:** Centralize in `internal/service/bootstrap.go` + `internal/config/config.go` (`config.MaxTimeout`, `DefaultProfiles()["agy"].Timeout`); remove duplicate `RecommendedTimeoutForScope` and pass resolved `Stage4Timeout` / `Stage4RepairTimeout` into `review.Request` so `internal/review` has zero hardcoded `"mock"` or `30m` literals.
- **Stage 4 Validation & Fallback:** Reuse `ValidateStage4` / `validateStage4Output` in `internal/review/validate.go` (splitting a clean `ParseAndSanitizeStage4Draft` / `checkMissingCandidateIDs` helper used by both normal validation and `runStage4`'s callback) so sanitization runs once per attempt and `invokeWithRepair` stays completely Stage-4-agnostic.
- **Lean MCP Summary:** Extract `writeRunMetadata`, `writePanelSnapshot`, and `writeTriageSummary` in `internal/report/markdown.go` and share them between `RenderMarkdown` and `RenderLeanSummary`.

---

## 4. Detailed Design (Outline Only)

### 4.1 Centralized `agy` & Stage 4 Timeout Resolution (`internal/config`, `internal/service`, `internal/review`)
1. `internal/config/config.go`: Set `DefaultProfiles()["agy"].Timeout = 6 * time.Minute`.
2. `internal/service/bootstrap.go`:
   - Replace `RecommendedTimeoutForScope(tier)` with `RecommendedTimeoutForProviderScope(providerName string, tier estimator.ScopeTier) time.Duration` (sourcing `agy` small floor from `DefaultProfiles()["agy"].Timeout` = `6m`, standard `8m`, large `12m`; other non-mock `3m`/`5m`/`10m`) and update all internal callers.
   - Compute `Stage4Timeout` in `bootstrap.go` for the adjudicator role: if provider != `"mock"` and adjudicator timeout was NOT explicitly pinned and `base > 0`, `Stage4Timeout = min(base + base/2, config.MaxTimeout)`; otherwise `Stage4Timeout = base`. Always set `Stage4RepairTimeout = base` (tighter, un-inflated repair budget).
   - Pass `Stage4Timeout` and `Stage4RepairTimeout` on the adjudicator `resolvedRole` / `review.Request`.
3. `internal/review/orchestrator.go`:
   - In `runStage4`, use `rc.Timeout` (which is already `Stage4Timeout`) for initial adjudication, and pass `rc.RepairTimeout` (clamped to `remaining(ctx.Deadline()) - 15s` if `ctx` has a deadline and remaining > `20s`) to `invokeWithRepair` for repair attempts so repair gets its own fresh, tighter timeout budget.

### 4.2 Stage 4 Prompt Ordering, Evidence Cap, & Degraded Fallback (`internal/review`, `internal/report`)
1. **Prompt ordering & bounded evidence (`internal/review/prompts.go`):**
   - In `BuildStage4UserPrompt`, write `framedPacket` **before** `in.EvidenceContext`.
   - Cap `in.EvidenceContext` at `maxStage4EvidenceBytes = 256 << 10`: if exceeded, truncate inside the untrusted-data block while preserving the closing delimiter and appending `[TRUNCATED: Stage 4 evidence context capped at 262144 bytes; Stage 2/3 findings above are complete]`, and return a boolean `evidenceTruncated` so `runStage4` appends a warning to `result.Warnings`.
2. **Stage-4-agnostic `invokeWithRepair` + callback-captured best draft (`internal/review/validate.go`, `internal/review/orchestrator.go`):**
   - Refactor `ValidateStage4` so structural schema validation, fabricated-ID checks, provenance enforcement, confidence capping, and single-line sanitization all run *before* the missing-candidate-IDs check.
   - Add a small helper `ValidateStage4AllowMissing(...)` (or return `(Stage4Output, []string, []string /*missingIDs*/, error)`) called inside `runStage4`'s validation callback:
     - If any structural, schema, or fabricated-ID error occurs, return that error immediately (never capture as recoverable).
     - If `len(missingIDs) == 0`, return `(val, nil)` (normal happy path — zero double-sanitization).
     - If `len(missingIDs) > 0`, update `bestDegraded` (local to `runStage4`) whenever `bestDegraded == nil || len(missingIDs) <= len(bestDegraded.droppedIDs)` (storing `draft`, `warnings`, `droppedIDs`, and `attemptModel`), and return `semanticErr("stage4", "candidate finding(s) silently dropped: %s", ...)` so `invokeWithRepair` performs normal repair retries unchanged.
   - After `invokeWithRepair` returns:
     - If `err == nil && flaggedOut == nil`, normal success.
     - Otherwise, if `ctx.Err() == nil` AND `bestDegraded != nil` AND `len(bestDegraded.droppedIDs) < len(validFindingIDs)` AND `len(bestDegraded.droppedIDs)*2 <= len(validFindingIDs)`:
       - Synthesize one Tier 2 Concern (`A-DEGRADED-001`, ...) per dropped candidate preserving its Stage 2/3 `severity`, `location`, `finding`, `evidence`, and `source_finding_ids`.
       - Record `DegradedDroppedSeverities` on `review.Result` (and update `report.ExceedsFailOn` to check both Tier 1 `Findings` and `DegradedDroppedSeverities` so `--fail-on` never fails open).
       - Format `<reason>` safely as single-line text via `SanitizeSingleLineRunes` (using `err.Error()` when `err != nil`, or `flaggedOut.Error` when `flaggedOut != nil`).
       - Append the `DEGRADED STAGE 4` warning, log `status="degraded"`, and return `(draft, warnings, bestDegraded.model, nil)`.

### 4.3 Strictly Bounded Lean MCP Inline Reports (`internal/report`, `internal/mcpserver`)
1. `internal/report/markdown.go`:
   - Factor `writeRunMetadata`, `writePanelSnapshot`, and `writeTriageSummary` into shared helpers.
   - Add `RenderLeanSummary(result review.Result, maxBytes int) string`: renders header + Metadata + capped Warnings + Panel Snapshot + capped Triage Summary rows so the output is deterministically `<= maxBytes` (with `... (N more in saved report)` when rows/warnings are trimmed).
2. `internal/mcpserver/server.go`:
   - Define `const MaxInlineMCPReportBytes = 24 << 10`.
   - In `renderReviewContent`: when `s.cfg.SaveReports` succeeds with `savedPath != ""`, always write `fullMD` to disk; if `len(fullBanner + fullMD) > MaxInlineMCPReportBytes`, compute `budget := MaxInlineMCPReportBytes - len(leanBanner)` and return `leanBanner + report.RenderLeanSummary(result, budget)`.
   - When `SaveReports == false`, `saveReviewReport` fails, or `len(fullBanner + fullMD) <= MaxInlineMCPReportBytes`, return full Markdown unchanged.

### 4.4 v8 Feedback Archival & Docs
- Archive the 44 post-v7 entries in `docs/field-feedback.md` → `docs/field-feedback-archive.md`, update `Standing themes` with v8 declined rulings, and update `docs/mcp.md` + touched `context.md` files.

---

## 5. Security & Trust-Boundary Invariants
- **No provenance/schema/gate weakening on Stage 4 fallback:** Degraded recovery requires a schema-valid, sanitized, provenance-checked draft with zero fabricated IDs and `<= 50%` dropped candidates (never 100% dropped); `--fail-on` evaluates dropped candidate severities conservatively.
- **No silent data loss on MCP lean summaries:** Lean truncation activates ONLY after `saveReviewReport` durably persists `fullMD` to `savedPath`.
- **Timeout ceiling preserved:** All timeout scaling clamps strictly to `config.MaxTimeout` (`30m`).

---

## 6. Acceptance Criteria
1. **`agy` & Stage 4 timeouts:** `ResolveEffectiveTimeout` returns `6m`/`8m`/`12m` for non-explicit `agy` across `small`/`standard`/`large` (and warns when explicit `< floor`); `mock` never scales; `bootstrap.go` scales unpinned Stage 4 timeout by `1.5x` clamped to `config.MaxTimeout` while honoring explicitly pinned timeouts; Stage 4 repair receives its own fresh, un-inflated per-call timeout budget clamped to remaining `ctx.Deadline()`.
2. **Stage 4 prompt ordering & evidence cap:** `BuildStage4UserPrompt` places `framedPacket` before `in.EvidenceContext`, caps oversized evidence at `256 KiB` with preserved closing delimiter + inline truncation notice + `result.Warnings` entry.
3. **Stage 4 degraded fallback & `--fail-on`:**
   - When Stage 4 drops `F-002` (<= 50% of candidates) and repair times out or exhausts retries with `ctx.Err() == nil`, `Run()` succeeds with the best sanitized draft, preserves `F-002`'s details as `A-DEGRADED-001` Tier 2 concern, emits a single-line `DEGRADED STAGE 4` warning, preserves the draft's `Model`, and `--fail-on` fails closed if `F-002`'s severity meets/exceeds threshold.
   - When `ctx` is canceled, >50% or all candidates are dropped, or draft has fabricated IDs / invalid schema, `Run()` fails closed.
4. **Strictly bounded lean MCP inline reports:**
   - When `SaveReports: true` and `len(banner + fullMD) > 24 KiB`, `savedPath` on disk contains the full pure Markdown while `skeptics_review` and `skeptics_get_review` return `<= 24 KiB` inline (banner + `RenderLeanSummary`, even with hundreds of triage rows / verbose warnings).
   - When `len(banner + fullMD) <= 24 KiB`, `SaveReports: false`, OR `saveReviewReport` fails, the full Markdown is returned inline unchanged.
5. **Archive & CI:** `docs/field-feedback.md` archived cleanly into `docs/field-feedback-archive.md`, `docs/mcp.md` + `context.md` updated, `go vet ./...` + `go test -race ./...` + GitHub CI green. *(Post-M20 chore: close Epic `#26` and tag `v1.1.0`.)*
