# Plan: M11 — Truncation-Aware Absence Claims, Report/Prompt Polish & Feedback Archive

- **Spec:** [m11-truncation-polish-feedback-archive.md](../specs/m11-truncation-polish-feedback-archive.md)
- **Issue / Epic:** `#15` (Parent: `#13`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M11 (`#15`) in **2 discrete, independently testable Red/Green/Refactor code stages**, followed by the **Milestone Council CAR** and then the **Feedback Archive & Reset** executed last (per Spec §6.5) right before commit/push:
1. **Stage 1 — Review Prompts, Markdown Hint Placement & API Charter Signals (`internal/review`, `internal/report`, `internal/charter`, `internal/estimator`):**
   - Define named package constants in `internal/review/prompts.go`:
     - `truncationRuleTitle = "Truncation & absence claims"` (shared between `evidenceCalibrationPromptRules` and `BuildManifestSummary`'s neutral pointer so they can never drift).
     - `truncationAbsenceClaimRule` (canonical rule text including all 5 quoted absence phrases, `target_text_only`, confidence cap `<= 0.50`, and cite-truncation requirement).
     - `stage4TruncationTierClause` (distinctive Stage 4 Tier 2 placement clause for truncated absence claims).
     - `stage4MergeHygieneRule` (no-tools Stage 4 rule keeping proven `verified_source` in-spec defects separate from `target_text_only` external-code speculations, with zero permission to dismiss).
   - Add `truncationAbsenceClaimRule` and no-tools `"For the author:"` hint guidance to `evidenceCalibrationPromptRules(toolsEnabled)`.
   - Add a neutral truncation pointer referencing `truncationRuleTitle` in `BuildManifestSummary` when `len(m.Truncations) > 0`.
   - Add `stage4TruncationTierClause` and (when `!toolsEnabled`) `stage4MergeHygieneRule` to `BuildStage4SystemPrompt`.
   - Move `- **Verification Hint:**` directly under `- **Location:**` in `writeTierItems` (deleting the old placement after `Recommendation`).
   - Add the 5 HTTP route/handler signals (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`) to `internal/charter/builtin/api-integration-contracts.yaml`.
2. **Stage 2 — Constant-Backed MCP Guidance & `docs/mcp.md` (`internal/mcpserver`, `docs/mcp.md`):**
   - Define `recommendedClaudeMaxWaitSeconds = 90` alongside `defaultWaitSeconds = 45` and `maxWaitSeconds = 120` in `internal/mcpserver/jobs.go`, and build one shared `waitSecondsGuidance()` helper used by BOTH `runningNextAction` (`jobs.go`) and `skeptics_get_review`'s `wait_seconds` schema description (`server.go`).
   - Update `skeptics_start_review` / `skeptics_review` `rules` descriptions (pass plan/spec for CAR of planned work), `skeptics_estimate` description (zero-LLM preflight), and `docs/mcp.md`.
3. **Post-CAR Step (Executed Last, After Milestone Council CAR Passes):**
   - Archive all Dec 8–9 entries from `docs/field-feedback.md` into `docs/field-feedback-archive.md` verbatim with explicit `**Resolution:**` (`Fixed (M10 7ae3db1 / M11)`, `Addressed via guidance` for the `ED DM Helper` `wait_seconds` note, `Declined (v3 ruling)`), and reset `docs/field-feedback.md` with `## Standing themes` (3 declined v3 rulings) and empty `## Entries`.

**Shared helpers/constants unified:**
- `truncationRuleTitle`, `truncationAbsenceClaimRule`, `stage4TruncationTierClause`, `stage4MergeHygieneRule`, and `evidenceCalibrationPromptRules(toolsEnabled)` in `internal/review/prompts.go`.
- `writeTierItems` in `internal/report/markdown.go`.
- `defaultWaitSeconds`, `recommendedClaudeMaxWaitSeconds`, `maxWaitSeconds`, and `waitSecondsGuidance()` in `internal/mcpserver/jobs.go` & `server.go`.

---

## Stage 1: Prompts, Markdown Hint Placement & API Charter Signals
**Files touched:**
- `internal/review/prompts.go`, `internal/review/prompts_test.go`, `internal/review/context.md`
- `internal/report/markdown.go`, `internal/report/report_test.go`, `internal/report/context.md`
- `internal/charter/builtin/api-integration-contracts.yaml`, `internal/charter/charter_test.go`, `internal/charter/context.md`
- `internal/estimator/estimator_test.go`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `ValidateCharterPromptBudget` (all 12 built-in charters, Stage 2 & 3) and `ValidateStage4PromptBudget` enforce `<= 24 KiB` in both BAR and CAR.
  - Single-source check: `rg -n '"no callers"|"unused"|"dead code"|"never set"|"never called"' internal/review/prompts.go` matches only the single canonical `truncationAbsenceClaimRule` definition.
  - `writeTierItems` emits `- **Verification Hint:**` at most once per item, immediately after `- **Location:**`.
  - `charter.LoadBuiltins()` validates the updated `api-integration-contracts.yaml`.
- **Failing tests to write first:**
  1. `internal/review/prompts_test.go`:
     - Table-driven Stage 2/3/4 × `(BAR/tools=false, CAR/tools=false, CAR/tools=true)` matrix:
       - Full `truncationAbsenceClaimRule` (including all 5 phrases, `target_text_only`, confidence cap `<= 0.50`, and cite-truncation clause) present in ALL 9 combinations.
       - `"For the author:"` present when `!toolsEnabled` and **absent** when `toolsEnabled == true`.
       - `stage4MergeHygieneRule` present in Stage 4 when `!toolsEnabled` and **absent** when `toolsEnabled == true`; separately assert `!strings.Contains(strings.ToLower(stage4MergeHygieneRule), "dismiss")` directly on the merge-hygiene constant (avoiding false conflict with Stage 4's legitimate `"dismissed"` schema wording).
       - Distinctive `stage4TruncationTierClause` present in Stage 4 (all 3 rows) and **absent** from all Stage 2/3 prompts.
     - `BuildManifestSummary` test: neutral truncation pointer containing `truncationRuleTitle` appears when `len(Truncations) > 0` and is absent when `0`; `BuildStage4UserPrompt` given a truncated manifest summary includes both `Staging truncations:` and the pointer note.
     - 24 KiB budget check (`ValidateCharterPromptBudget` across all 12 charters + `ValidateStage4PromptBudget`).
  2. `internal/report/report_test.go`:
     - Exact line ordering: line immediately following `- **Location:**` is `- **Verification Hint:**` (before `- **Finding:**` and `- **Evidence:**`), `strings.Count(md, "- **Verification Hint:**") == 1` per hinted item.
     - Empty-hint case: when `VerificationHint == ""`, `- **Finding:**` appears directly after `- **Location:**` and `strings.Count(md, "- **Verification Hint:**") == 0`.
  3. `internal/estimator/estimator_test.go`:
     - Per-signal isolated table test covering ALL 5 new signals (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`): each fixture contains ONLY that one new signal and zero pre-existing `api-integration-contracts` signals, paired with a baseline fixture without the signal proving activation is strictly due to the new signal.
     - Representative spec negative fixture (which previously did not activate `api-integration-contracts`) confirming the 5 new signals do not trigger it.
     - Non-HTTP code-diff fixture (`roles/web/handlers/main.yml`) documenting the expected activation behavior of `handlers/` explicitly without dropping approved spec signals.

### 2. Deliberate Break / Stress Check
- Temporarily move `truncationAbsenceClaimRule` inside `if !toolsEnabled` and confirm the CAR `tools=true` rows of the Stage 2/3/4 matrix fail.
- Temporarily flip `target_text_only` to `verified_source` (or drop the confidence cap) inside `truncationAbsenceClaimRule` and confirm the matrix test fails.
- Temporarily omit `stage4TruncationTierClause` from `BuildStage4SystemPrompt` and confirm the Stage 4 rows fail (proving the distinctive clause is tested, not generic `"Tier 2"`).
- Temporarily duplicate the `Verification Hint` bullet (leaving it after `Recommendation` too) and confirm the `strings.Count == 1` report test fails.
- Temporarily misspell `ServeHTTP` in `api-integration-contracts.yaml` and confirm the `ServeHTTP` isolated estimator row fails.

### 3. Green (Minimal Implementation)
- Add the named constants and update `evidenceCalibrationPromptRules`, `BuildManifestSummary`, and `BuildStage4SystemPrompt` in `internal/review/prompts.go`.
- Move `- **Verification Hint:**` directly under `- **Location:**` in `internal/report/markdown.go` and update snapshot fixtures in `internal/report/report_test.go`.
- Add `routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode` to `internal/charter/builtin/api-integration-contracts.yaml`.
- Verify: `go vet ./internal/review/... ./internal/report/... ./internal/charter/... ./internal/estimator/... && go test -count=1 ./internal/review/... ./internal/report/... ./internal/charter/... ./internal/estimator/...`.

### 4. Refactor & Stage Exit
- Run `rg -n '"no callers"|"unused"|"dead code"|"never set"|"never called"' internal/review/prompts.go` and confirm only the single `truncationAbsenceClaimRule` definition matches.
- Update `internal/review/context.md`, `internal/report/context.md`, and `internal/charter/context.md`.

---

## Stage 2: Constant-Backed MCP Guidance & `docs/mcp.md`
**Files touched:**
- `internal/mcpserver/jobs.go`, `internal/mcpserver/server.go`
- `internal/mcpserver/jobs_test.go`, `internal/mcpserver/server_test.go`
- `internal/mcpserver/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `recommendedClaudeMaxWaitSeconds = 90` defined next to `defaultWaitSeconds = 45` and `maxWaitSeconds = 120` in `internal/mcpserver/jobs.go`; single `waitSecondsGuidance()` helper formats the guidance from all 3 constants and is reused by BOTH `runningNextAction` (`jobs.go`) and `skeptics_get_review`'s `wait_seconds` schema description (`server.go`).
  - `wait_seconds` range `[0, 120]` and default `45` remain enforced.
- **Failing tests to write first:**
  1. `internal/mcpserver/jobs_test.go`:
     - Update `next_action` assertion to match `waitSecondsGuidance()` mentioning `wait_seconds=45`, `<= 90` for Claude Code, and `120` for Antigravity.
     - Explicit `wait_seconds` boundary table test covering `-1` and `121` (rejected `[validation]`), `0`, `90`, `120` (accepted), and omitted (defaults to `45`).
  2. `internal/mcpserver/server_test.go`:
     - Assert `skeptics_get_review` `wait_seconds` description contains `waitSecondsGuidance()` (`45`, `<= 90`, `120`), `skeptics_start_review` & `skeptics_review` `rules` descriptions mention passing plan/spec for CAR of planned work, and `skeptics_estimate` description mentions zero-LLM preflight.

### 2. Deliberate Break / Stress Check
- Temporarily change each of `defaultWaitSeconds`, `recommendedClaudeMaxWaitSeconds`, and `maxWaitSeconds` (one at a time, e.g., `45→40`, `90→85`, `120→115`) without updating tests and confirm both `jobs_test.go` and `server_test.go` fail (proving all 3 constants drive both strings via `waitSecondsGuidance()`).

### 3. Green (Minimal Implementation)
- Add `recommendedClaudeMaxWaitSeconds = 90` and `waitSecondsGuidance()` in `internal/mcpserver/jobs.go`; wire into `runningNextAction` and `internal/mcpserver/server.go` tool descriptions.
- Update `docs/mcp.md` with `skeptics_estimate` preflight, passing plans/specs in `rules` for CAR of planned work, and Claude Code `<= 90` `wait_seconds` guidance.
- Verify: `go vet ./...`, Linux cross-compile (`$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./...; Remove-Item Env:GOOS, Env:GOARCH`), and `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Run `Select-String -Path docs/mcp.md -Pattern 'preflight','<= 90','rules'` to verify all 3 documentation items are present in `docs/mcp.md`.
- Update `internal/mcpserver/context.md`.

---

## Post-CAR Step: Feedback Archive & Reset (Executed Last)
**Executed ONLY after Stage 1, Stage 2, and the Milestone Council CAR + any CAR fixes are complete and green.**
**Files touched:**
- `docs/field-feedback-archive.md` (new), `docs/field-feedback.md` (reset)

1. Capture the pre-reset entry count: `$origCount = (Select-String '^### ' docs/field-feedback.md).Count` (expected: `6`).
2. Create `docs/field-feedback-archive.md` preserving every `### ` entry from `docs/field-feedback.md` verbatim, appending one `**Resolution:**` line per entry using `Fixed (M10 7ae3db1 / M11)`, `Addressed via guidance` (explicitly used for the `ED DM Helper` `wait_seconds` timeout note), or `Declined (v3 ruling)`.
3. Reset `docs/field-feedback.md` keeping the file header and template, populating `## Standing themes` with the 3 declined v3 rulings (BAR `any` provenance guard, no file-path parsing from `task` prose, no `test|design|prose` Stage 4 enum), and leaving `## Entries` empty.
4. Run executable per-block PowerShell verification:
   ```powershell
   $archive = Get-Content -Raw docs/field-feedback-archive.md
   $blocks = ($archive -split '(?m)^(?=### )') | Where-Object { $_ -match '^### ' }
   if ($blocks.Count -ne $origCount) { throw "Archive block count $($blocks.Count) != $origCount" }
   foreach ($b in $blocks) {
     $res = [regex]::Matches($b, '(?m)^\*\*Resolution:\*\* (Fixed|Addressed via guidance|Declined)')
     if ($res.Count -ne 1) { throw "Expected 1 valid Resolution in block: $($b.Substring(0, [Math]::Min(60, $b.Length)))" }
   }
   if ((Select-String '^### ' docs/field-feedback.md).Count -ne 0) { throw "Live field-feedback.md still has entries" }
   ```
   Also confirm `## Standing themes` in `docs/field-feedback.md` names all 3 declined v3 rulings.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (Prompts & 24 KiB Budget):** Single-source truncation rule across Stage 2/3/4, distinctive Stage 4 Tier 2 clause & BAR merge hygiene, neutral truncated manifest pointer, within 24 KiB | - 9-row Stage × Mode × Tools matrix passes (full `truncationAbsenceClaimRule`, `stage4TruncationTierClause`, `stage4MergeHygieneRule` without `"dismiss"`).<br>- `rg -n '"no callers"\|"unused"\|"dead code"\|"never set"\|"never called"' internal/review/prompts.go` matches 1 definition.<br>- Truncated `BuildManifestSummary` pointer (`truncationRuleTitle`) appears in Stage 4 user prompt.<br>- All 12 charters + Stage 4 `<= 24576` bytes. | `go test -count=1 -v ./internal/review/...` |
| **DoD #2 (`Verification Hint` Ordering):** Exactly 1 hint bullet directly after `Location` (before `Finding`/`Evidence`), omitted when empty | - Line after `Location` is `Verification Hint`; `strings.Count == 1` per hinted item; `0` when empty. | `go test -count=1 -v ./internal/report/...` |
| **DoD #3 (API Charter Signals):** All 5 new signals activate `api-integration-contracts` in isolation without triggering baseline spec fixture | - 5-row isolated code-diff table passes (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`); paired baseline & neutral spec fixtures stay unselected; `roles/web/handlers/main.yml` behavior documented. | `go test -count=1 -v ./internal/charter/... ./internal/estimator/...` |
| **DoD #4 (MCP Constants & Docs):** Constant-backed `45`/`90`/`120` guidance via `waitSecondsGuidance()`, `rules` plan/spec hint, `skeptics_estimate` preflight, and `docs/mcp.md` synced | - `jobs_test.go` + `server_test.go` assert `waitSecondsGuidance()` & `-1`/`0`/`90`/`120`/`121`/omitted boundaries.<br>- `Select-String -Path docs/mcp.md -Pattern 'preflight','<= 90','rules'` matches all 3. | `go test -count=1 -v ./internal/mcpserver/...` + PowerShell `Select-String` |
| **DoD #5 (Feedback Archive):** Executed last after CAR; all 6 entries archived with valid Fixed/Guidance/Declined resolutions; live log reset cleanly | - Per-block PowerShell script asserts archive block count == `$origCount` (6), 1 valid `**Resolution:**` per block, `0` `^### ` entries in live `docs/field-feedback.md`, and all 3 declined v3 rulings in `## Standing themes`. | Executable PowerShell per-block verification script |

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...`
  - Linux cross-compile check: `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./...; Remove-Item Env:GOOS, Env:GOARCH`
  - `go test -count=1 ./...`
- **Milestone Adversarial Review (SOP):**
  - Run **Council of Skeptics CAR** via live MCP (`skeptics_start_review` + `skeptics_get_review`) over the completed M11 code changes (`mode: "car"`, `diff: "working"`), fix any actionable findings, and re-verify tests.
- **Post-CAR Feedback Archive:**
  - Run the Post-CAR Step above and its executable PowerShell verification check.
- **CI & Ship:**
  - Remove untracked auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, close Issue `#15` and Epic `#13`.
- **Expected `context.md` Updates:**
  - `internal/review/context.md`, `internal/report/context.md`, `internal/charter/context.md`, `internal/mcpserver/context.md`.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR, 6 reviewers, `5m 15s`, 0 timeouts):**
  - `A-001` (Medium): Moved `docs/field-feedback.md` archive/reset out of Stage 2 Green into a dedicated **Post-CAR Step** executed last (matching Spec §6.5).
  - `A-002` (Medium): Replaced generic `"Tier 2"` assertion with a distinctive named constant `stage4TruncationTierClause` plus a deliberate break omitting it.
  - `A-003`, `A-010`, `A-013` (Medium/Low/Obs): Introduced shared package constants (`truncationRuleTitle`, `truncationAbsenceClaimRule`, `stage4MergeHygieneRule`), asserted full canonical truncation rule + confidence cap deliberate break, and scoped the no-`"dismiss"` check strictly to `stage4MergeHygieneRule`.
  - `A-004`, `A-011` (Medium/Low): Replaced pseudo-syntax PowerShell checks with an executable per-block script comparing `$origCount`, verifying 1 valid `**Resolution:**` per block, checking `0` `^### ` entries in live `docs/field-feedback.md`, and checking all 3 declined rulings in `## Standing themes`.
  - `A-005` (Low): Expanded single-source grep to all 5 quoted absence phrases.
  - `A-006`, `A-007`, `A-012` (Low): Synced Spec §10 DoD #1 pointer wording and Spec §9 `-1` boundary; unified `waitSecondsGuidance()` across `jobs.go` and `server.go` with deliberate breaks on all 3 constants (`45`, `90`, `120`).
  - `A-008` (Low): Added `docs/mcp.md` `Select-String` verification and explicit `Addressed via guidance` resolution for `ED DM Helper`.
  - `A-009` (Low): Kept all 5 approved API signals and added a `roles/web/handlers/main.yml` fixture documenting `handlers/` behavior explicitly.
