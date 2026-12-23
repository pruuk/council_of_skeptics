# M20 Implementation Plan: `agy` Timeout Scaling, Stage 4 Degraded Fallback, Lean MCP Inline Reports, & v8 Archive

- **Spec:** `docs/specs/m20-agy-timeouts-stage4-fallback-lean-mcp.md` (approved)
- **Epic:** #26 | **Issue:** #28
- **Status:** Revised after BAR (`docs/plans/skeptics-reviews/m20-plan-bar.md`) — ready for owner approval

---

## Stage Breakdown (3 Red/Green/Refactor Stages + Archive Chore)

Stages 1, 2, and 3 are cleanly separated by package boundary so each stage compiles, vets, and passes `go test` independently.

---

### Stage 1: Centralized `agy` Timeout Floors & Stage 4 Timeout Budget (`internal/config`, `internal/service`, `internal/review`)

#### Objective
Raise built-in `agy` defaults (`6m`/`8m`/`12m` across `small`/`standard`/`large`), centralize all timeout resolution in `internal/service/bootstrap.go` backed by `internal/config` (removing duplicate `RecommendedTimeoutForScope`), compute unpinned `1.5x` Stage 4 adjudication timeout (clamped to `config.MaxTimeout = 30m`) and un-inflated `Stage4RepairTimeout` in `bootstrap.go`, and clamp Stage 4 repair timeouts to remaining `ctx.Deadline() - 15s` so hung repairs time out cleanly with `ctx.Err() == nil`.

#### Red (Tests First)
1. `internal/config/config_test.go`:
   - Verify `DefaultProfiles()["agy"].Timeout == 6 * time.Minute`.
2. `internal/service/service_test.go`:
   - Extend `TestResolveEffectiveTimeoutMatrix` to cover `agy` across `small` (`6m`), `standard` (`8m`), and `large` (`12m`) for both non-explicit (auto-scaled, no warning) and explicit low timeout (unbumped + warning citing `agy` floor), plus `mock` (never scales, never warns).
   - Add `TestStage4TimeoutScalingAndPinnedHonoring`:
     - Non-explicit `agy` standard (`8m`) → adjudicator `Timeout = 12m` (`1.5x`), `RepairTimeout = 8m`.
     - Non-explicit large (`25m` base) → adjudicator `Timeout = 30m` (clamped to `config.MaxTimeout`), `RepairTimeout = 25m`.
     - Explicitly pinned adjudicator timeout (`2m`) → adjudicator `Timeout = 2m` (honored, NOT expanded to `3m`), `RepairTimeout = 2m`.
     - `mock` provider → adjudicator `Timeout` unchanged.
3. `internal/review/orchestrator_test.go`:
   - Add `TestRunStage4_RepairUsesFreshTighterTimeoutClampedToCtxDeadline`:
     - Initial Stage 4 call gets `Stage4Timeout` (`rc.Timeout`), returns repairable semantic error.
     - Repair call receives `rc.RepairTimeout` (un-inflated, fresh per-call `Timeout` field on `provider.InvokeRequest`).
     - When `ctx` has a deadline with `< RepairTimeout` remaining (e.g., 45s left), repair call's `Timeout` is clamped to `remaining - 15s` (~30s).
     - Boundary cases (15s and 20s remaining on `ctx.Deadline()`): `clampRepairTimeout` returns `ok=false` and `invokeWithRepair` skips dispatching the doomed repair attempt, returning a local budget-exhausted timeout error while `ctx.Err() == nil` so degraded fallback can run deterministically.

#### Green (Implementation)
1. `internal/config/config.go`:
   - Set `DefaultProfiles()["agy"].Timeout = 6 * time.Minute`.
2. `internal/service/bootstrap.go`:
   - Replace `RecommendedTimeoutForScope(tier)` with `RecommendedTimeoutForProviderScope(providerName string, tier estimator.ScopeTier) time.Duration`:
     - If `providerName == string(config.ProviderAgy)`: `ScopeSmall -> DefaultProfiles()["agy"].Timeout` (`6m`), `ScopeStandard -> 8m`, `ScopeLarge -> 12m`.
     - Else: `ScopeSmall -> 3m`, `ScopeStandard -> 5m`, `ScopeLarge -> 10m`.
   - Update `ResolveEffectiveTimeout` and all internal callers to use `RecommendedTimeoutForProviderScope`.
   - Add `ResolveStage4Timeouts(base time.Duration, providerName string, explicit bool) (initial time.Duration, repair time.Duration)`:
     - If `providerName == string(config.ProviderMock)` or `base <= 0`: return `(base, base)`.
     - `repair = base` (never inflated).
     - If `explicit`: return `(base, base)`.
     - `initial = min(base + base/2, config.MaxTimeout)`.
   - Wire `Stage4Timeout` / `Stage4RepairTimeout` onto `review.Request` (or adjudicator `review.RoleConfig`: add `RepairTimeout time.Duration` to `review.RoleConfig` and `resolvedRole`).
3. `internal/review/{types,orchestrator,sectioned}.go`:
   - Add `RepairTimeout time.Duration` to `RoleConfig` and `resolvedRole` (if zero, defaults to `Timeout`).
   - Add small helper `clampRepairTimeout(ctx context.Context, repairTimeout time.Duration) (time.Duration, bool)`: if `deadline, ok := ctx.Deadline(); ok`, compute `rem := time.Until(deadline) - 15*time.Second`; if `rem <= 5*time.Second`, return `(0, false)` so `invokeWithRepair` skips dispatching the doomed repair attempt and returns a local `provider.ErrTimeout` while `ctx.Err() == nil`; else if `repairTimeout <= 0 || rem < repairTimeout`, return `(rem, true)`.
   - Pass `repairTimeout` as an explicit parameter to `invokeWithRepair` and update all call sites in both `orchestrator.go` and `sectioned.go` so Stage 1 compiles and passes tests independently.

#### Deliberate Break Check
- Temporarily multiply explicitly pinned timeouts by `1.5x` in `ResolveStage4Timeouts` and verify `TestStage4TimeoutScalingAndPinnedHonoring` fails; restore and verify green.

---

### Stage 2: Stage 4 Prompt Ordering, Evidence Cap, & Safe Degraded Fallback (`internal/review`, `internal/report`)

#### Objective
Place `framedPacket` before `in.EvidenceContext` in `BuildStage4UserPrompt` with an explicit `256 KiB` evidence cap (preserving closing framing + inline notice + warning), and implement bounded Stage 4 degraded fallback inside `runStage4`'s validation callback (preserving dropped Stage 2/3 candidates as `A-DEGRADED-*` Tier 2 concerns and wiring their severities into `report.CheckFailOn` so `--fail-on` never fails open).

#### Red (Tests First)
1. `internal/review/prompts_test.go`:
   - Verify `BuildStage4UserPrompt` places `framedPacket` (`stage2_findings`, `selected_charters`, `stage2_task_question_checks`) BEFORE `in.EvidenceContext`.
   - Verify Stage 4 evidence construction (`buildEvidenceContextWithBudget(..., maxStage4EvidenceBytes)`) caps inline evidence cleanly at `256 KiB` *before* final framing (preserving valid UTF-8 and closing untrusted-data delimiters even with multi-byte UTF-8 and decoy fence lines), emits an inline truncation notice, and returns `evidenceTruncated == true`.
2. `internal/review/validate_test.go`:
   - `TestValidateStage4AllowMissing`:
     - Schema-valid draft missing `F-002` returns sanitized `Stage4Output`, warnings, `missingIDs = ["F-002"]`, and `nil` fatal error.
     - Draft with fabricated `source_finding_ids` (`F-999`) or malformed JSON returns an immediate error (NOT a recoverable missing-IDs draft).
     - `ValidateStage4` continues to reject any `len(missingIDs) > 0` with `ErrSemanticValidation`.
3. `internal/review/orchestrator_test.go`, `internal/review/sectioned_test.go`, & `internal/report/report_test.go`:
   - `TestRunStage4_DegradedFallbackOnRepairTimeoutAndUnrepairable`:
     - Attempt 0 drops `F-002` (1 of 3 candidates, `<= 50%`), repair times out (`provider.ErrTimeout`) with `ctx.Err() == nil` → `Run()` succeeds with sanitized draft, preserves `F-002` as synthetic `A-DEGRADED-001` Tier 2 concern (with original `severity`, `location`, `finding`, `evidence`, `source_finding_ids: ["F-002"]`), emits single-line `DEGRADED STAGE 4` warning, preserves producing attempt's `Model`, and populates `Result.DegradedDroppedSeverities`.
     - Repair exhaustion (`err == nil && flaggedOut != nil`) → nil-safe reason extraction uses `flaggedOut.Error` (no panic) and recovers best draft cleanly.
     - Dropped Stage 3 candidate (`S3-001`) → maps all fields + severity cleanly into `A-DEGRADED-001` and `Result.DegradedDroppedSeverities`.
     - `evidenceTruncated == true` → truncation warning propagates into `result.Warnings` on both normal and degraded Stage 4 paths.
     - Multi-attempt best-draft selection: attempt 0 drops 2 of 4, repair attempt 1 drops 1 of 4 (better draft, model `"m2"`), repair attempt 2 times out → recovers attempt 1's draft with model `"m2"`.
     - Completeness bound fail-closed: all candidates dropped (2 of 2) OR >50% dropped (2 of 3) → fails closed with error (NO degraded fallback).
     - Outer `ctx` cancellation (`ctx.Err() != nil`) → fails closed (NO degraded fallback).
     - Fabricated ID or malformed JSON initial draft → fails closed (NO degraded fallback).
   - `internal/review/sectioned_test.go`: verify sectioned Stage 4 routes through the same shared Stage 4 execution helper and supports degraded fallback cleanly.
   - `internal/report/report_test.go` (`TestCheckFailOn_DegradedDroppedSeverities`):
     - `Result` with only low Tier 1 findings + `DegradedDroppedSeverities: [SeverityHigh]` fails `CheckFailOn(res, SeverityHigh)` with `secerr.ErrFindingsThreshold` (CI gate never fails open!).

#### Green (Implementation)
1. `internal/review/prompts.go` & `internal/review/orchestrator.go`:
   - Define `const maxStage4EvidenceBytes = 256 << 10`.
   - In `BuildStage4UserPrompt`, write `framedPacket` BEFORE `in.EvidenceContext`.
   - Avoid fragile post-framing delimiter surgery: add `buildEvidenceContextWithBudget(ws *evidence.Workspace, toolsEnabled bool, maxBytes int64) (string, bool, error)` in `internal/review/orchestrator.go` that passes `maxBytes` directly to `evidence.BuildInlinePack` (which already truncates on UTF-8 boundaries inside the pack and preserves all framing delimiters), returning `evidenceTruncated` so Stage 4 appends a deterministic warning to `warnings` (preserved across both normal and degraded returns).
2. `internal/review/validate.go`:
   - Extract `validateStage4Draft(raw []byte, validFindingIDs map[string]struct{}, selectedCharterIDs []string) (out Stage4Output, warnings []string, missingIDs []string, err error)` that runs schema validation, structural/fabricated-ID checks, monotonic provenance, confidence capping, and single-line sanitization *before* computing `missingIDs`.
   - Keep `ValidateStage4` calling `validateStage4Draft` and returning `semanticErr("stage4", "candidate finding(s) silently dropped: %s", strings.Join(missingIDs, ", "))` when `len(missingIDs) > 0`.
3. `internal/review/{types,orchestrator,sectioned}.go`:
   - Add `DegradedDroppedSeverities []Severity` (`json:"degraded_dropped_severities,omitempty"`) on `review.Result` (carried through `NormalizeResult`) and return `droppedSeverities []Severity` from `runStage4` (single source derived alongside synthetic `A-DEGRADED-*` concerns) into `Result.DegradedDroppedSeverities`.
   - Unify `sectioned.go`'s Stage 4 execution with `runStage4` (or one shared Stage 4 execution helper) so sectioned reviews get identical `evidenceTruncated` warnings, `RepairTimeout` clamping, `bestDegraded` recovery, `A-DEGRADED-*` synthesis, and `DegradedDroppedSeverities` propagation.
   - Inside the Stage 4 validation callback (keeping `invokeWithRepair` 100% Stage-4-agnostic!):
     - Update `invokeWithRepair` callback signature to `validate(raw []byte, model string) (T, error)` so `runStage4` captures the exact producing attempt's `Model`.
     - Track local `bestDegraded *stage4DegradedDraft` (`draft`, `warnings`, `droppedIDs`, `model`); update whenever `bestDegraded == nil || len(missingIDs) <= len(bestDegraded.droppedIDs)`.
   - After `invokeWithRepair`: if `(err != nil || flaggedOut != nil) && ctx.Err() == nil && bestDegraded != nil` AND `len(bestDegraded.droppedIDs) < len(validFindingIDs)` AND `len(bestDegraded.droppedIDs)*2 <= len(validFindingIDs)`:
     - Look up each dropped ID in `indexedFindings` + `indexedS3`, append synthetic Tier 2 Concern (`A-DEGRADED-001`, ...) mapping `Severity`, `Location`, `Finding`, `Evidence`, `Recommendation`, `Confidence`, `EvidenceBasis`, `VerificationHint`, and `SourceFindingIDs: []string{id}`, and collect each dropped item's `Severity` into `droppedSeverities`.
     - Extract nil-safe reason: `if err != nil { rawReason = err.Error() } else if flaggedOut != nil { rawReason = flaggedOut.Error }`; sanitize via `SanitizeSingleLineRunes`.
     - Merge `evidenceTruncated` warning + `bestDegraded.warnings` + `DEGRADED STAGE 4` warning, log `status="degraded"`, and return `(draft, warnings, bestDegraded.model, droppedSeverities, nil)`.
4. `internal/report/failon.go`:
   - Update `CheckFailOn(res review.Result, threshold review.Severity)` to check both Tier 1 `res.Findings` AND `res.DegradedDroppedSeverities` against `threshold` (returning `secerr.ErrFindingsThreshold` if any dropped candidate severity meets/exceeds `threshold`).

#### Deliberate Break Check
- Temporarily disable the `DegradedDroppedSeverities` check in `report.CheckFailOn` and verify `TestCheckFailOn_DegradedDroppedSeverities` turns red; restore and verify green.

---

### Stage 3: Strictly Bounded Lean MCP Inline Reports & v8 Feedback Archive (`internal/report`, `internal/mcpserver`, `docs/`)

#### Objective
Factor shared Markdown section writers in `internal/report/markdown.go`, add `RenderLeanSummary(res review.Result, maxBytes int) string` guaranteed `<= maxBytes`, wire `const MaxInlineMCPReportBytes = 24 << 10` in `internal/mcpserver/server.go` (preserving full Markdown on disk and never truncating on save failure or `SaveReports: false`), and archive the 44 post-v7 entries in `docs/field-feedback.md`.

#### Red (Tests First)
1. `internal/report/report_test.go`:
   - `TestRenderLeanSummary_BoundedWarningsAndTriageRows`:
     - Verify `RenderLeanSummary` includes Metadata, Warnings, Panel Snapshot, and Triage Summary (and omits verbose Findings/Concerns/Observations bodies).
     - Verify with multi-KB warnings, oversized metadata/panel snapshots, and 100 triage rows under a tight `maxBytes` budget (e.g., `4096`) AND tiny/zero `maxBytes` (`0`, `100`) that `len(out) <= maxBytes` ALWAYS holds with valid UTF-8 and clean truncation notices (`... (N more in saved report)`).
2. `internal/mcpserver/server_test.go` & `internal/mcpserver/jobs_test.go`:
   - `TestMCPLeanInlineReport`:
     - `SaveReports: true` + > 24 KiB full report (both `skeptics_review` and `skeptics_get_review`): on-disk file at `savedPath` equals full pure Markdown (> 24 KiB), while MCP returned text is strictly `<= MaxInlineMCPReportBytes` (24 KiB) and contains the saved-path banner, `## Run Metadata`, `## Panel Snapshot`, and `## Triage Summary`.
     - `SaveReports: true` + `<= 24 KiB` full report (including banner): full Markdown returned inline unchanged.
     - `SaveReports: false` + > 24 KiB full report: full Markdown returned inline unchanged.
     - `SaveReports: true` + `saveReviewReport` failure (e.g., read-only/unwritable report dir): full Markdown returned inline unchanged (no silent data loss).

#### Green (Implementation)
1. `internal/report/markdown.go`:
   - Factor `writeRunMetadata(b, res, maxWarningBytes)`, `writePanelSnapshot(b, res)`, and `writeTriageSummary(b, res, aliases, maxBytes)` into shared helpers called by both `RenderMarkdown` (unbounded) and `RenderLeanSummary(res, maxBytes)`.
   - `RenderLeanSummary` budgets warnings by **bytes** (reserving space for Metadata, Panel Snapshot, and Triage Summary), caps excess warnings and Triage Summary rows with `... (N more in saved report)`, returns `""` when `maxBytes <= 0`, and applies a strict UTF-8-safe final byte ceiling guaranteeing `len(out) <= maxBytes` (no minimum floor that can exceed `maxBytes`).
2. `internal/mcpserver/server.go`:
   - Define `const MaxInlineMCPReportBytes = 24 << 10`.
   - In `renderReviewContent`:
     - Always write `fullMD` to disk via `saveReviewReport` when `s.cfg.SaveReports` is true.
     - If `savedPath != ""`:
       - `fullBanner := fmt.Sprintf("> Saved report: `%s`\n\n", savedPath)`
       - If `len(fullBanner)+len(fullMD) <= MaxInlineMCPReportBytes`: return `fullBanner + fullMD`.
       - Else: build `leanBanner` citing `savedPath`, `len(fullMD)`, and `MaxInlineMCPReportBytes`, compute `budget := MaxInlineMCPReportBytes - len(leanBanner)` (if `budget < 0`, cap `leanBanner` cleanly to `MaxInlineMCPReportBytes` and `budget = 0`), and return `leanBanner + report.RenderLeanSummary(result, budget)`.
     - If `saveReviewReport` failed or `s.cfg.SaveReports == false`: return `fullMD` unchanged.
3. **v8 Feedback Archival & Docs:**
   - Append the 44 post-v7 entries (Dec 16–21) from `docs/field-feedback.md` into `docs/field-feedback-archive.md` under a `## v8 Archived Entries (Dec 16–21)` section, reset `docs/field-feedback.md` Entries section, and update `Standing themes` with v8 resolution (`M19 #27`, `M20 #28`) and v8 declined rulings (no Stage 4.5 dynamic re-staging / extra reviewer round; no pre-Stage-3 LLM dedup pass).
   - Update `docs/mcp.md` (documenting 24 KiB lean inline summary behavior, shared-filesystem assumption for `SaveReports: true`, and `--save-reports=false` opt-out) and touched `context.md` files (`internal/config/context.md`, `internal/service/context.md`, `internal/review/context.md`, `internal/report/context.md`, `internal/mcpserver/context.md`).

#### Deliberate Break Check
- Temporarily return `RenderLeanSummary` when `saveReviewReport` fails and verify the `SaveReports`-failure test turns red; restore and verify green.

---

## Verification Gate (End of M20)
1. `go vet ./...` and `go test -race -count=1 ./...` pass across all packages (falling back to `go test -count=1 ./...` locally only if MinGW `gcc` is absent on Windows PATH, with full Ubuntu + Windows `-race` enforced in GitHub CI).
2. Run CAR over the M20 code diff *before* archiving the 44 feedback entries (using `--exclude-glob docs/field-feedback.md`) so prose churn never dilutes the code CAR.
3. Land the 44-entry feedback archive (`docs/field-feedback.md` → `docs/field-feedback-archive.md`) and `context.md` updates, commit (`Closes #28`), push `master`, and verify GitHub CI passes (Ubuntu `-race`, Windows `-race`, Docker Isolation).
4. **Post-M20 Release Chore:** Close Epic `#26`, tag `v1.1.0`, push tag, and verify the GitHub Release workflow publishes all 6 platform binaries + `checksums.txt`.
