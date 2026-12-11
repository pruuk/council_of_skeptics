# Plan: M13 — Stage 4 Soft Title Truncation & Plan CAR Focus Staging

- **Spec:** [m13-stage4-title-and-plan-focus-staging.md](../specs/m13-stage4-title-and-plan-focus-staging.md)
- **Issue / Epic:** `#18` (Parent: `#17`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M13 (`#18`) in **3 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR** (plus a Plan CAR staging smoke check) and GitHub CI verification:
1. **Stage 1 — Stage 4 Soft Title Truncation & Warning Propagation (`internal/review`, `internal/evidence/types.go`):**
   - Add `Warnings []string` on `evidence.Manifest` in `internal/evidence/types.go` so Stage 1 compiles and tests `Manifest.Warnings` → `Result.Warnings` independently.
   - Implement `truncateTitleWordBoundary(s string, maxRunes int) (string, bool)` (leading/trailing space trim, pure `[]rune` math, word-boundary at `>= maxRunes/2` else hard cut `maxRunes-1`, trailing `Mn`/`Me`/`Cf` drop, trailing connector trim, append `…`).
   - Evolve `validateTitle` → `normalizeAndValidateTitle` (validateRequiredText → control-rune check → truncate → always write back trimmed/truncated string → re-validateRequiredText on truncated output).
   - Update `ValidateStage4` to return `(Stage4Output, []string, error)` emitting at most one O(1) warning (`"truncated %d Stage 4 title(s) exceeding %d runes"`) across all 3 verdict tiers — returning accumulated truncation warnings even if a subsequent semantic check (e.g., partition) fails so accepted-attempt isolation is genuinely exercised.
   - Update `orchestrator.go` to isolate accepted-attempt `stage4Warnings` (matching Stage 3's pattern) and forward `req.Workspace.Manifest.Warnings` into `Result.Warnings`.
2. **Stage 2 — Pure-Lexical `focus_paths`, Target-Cited Seeding & 7-Tier CAR Staging (`internal/evidence`):**
   - Add `FocusPaths []string` to `StageRequest`.
   - Implement one shared pure-lexical `normalizeOrderingKey(raw string)` (zero syscalls; `\`→`/`, reject blank/`.` with `ErrValidation`, reject abs/volume/UNC/device (`//`, `\\`, `\\?\`, `\\.\`)/`..` with `ErrTrustBoundary`) and one shared O(depth) ancestor-set matcher `matchesKeyOrAncestor(rel string, keys map[string]struct{}) bool` (exact `/` segment boundaries).
   - Implement `validateFocusPaths` (BAR rejection `ErrValidation`, `maxFocusPaths = 200`, `maxFocusPathBytes = 1024`, single `s.focusKeys` set).
   - Implement `extractCitedRepoPaths(data []byte, maxRawTokens int) (fileKeys []string, dirKeys []string, hitRawCap bool)` gated strictly on `ModeCAR && DiffSpec == ""`, scanning ONLY `RoleTarget` bytes (never `RoleTask`), recognizing file paths (`:line`/`#L...` stripped) and `>= 2`-segment dir paths (`internal/questengine/`), skipping URLs, `maxRawCitedTokens = 4096` DoS cap, post-walk `maxMatchedCitedFiles = 200` cap with at most one O(1) `Manifest.Warnings` entry when either (or both) caps fire.
   - Extend `stageCARRepoContext` to the 7 deterministic tiers derived post-walk strictly from matched files (focused/cited `context.md` routed to Tier 3 `RoleContext`; cited docs kept in Tier 7; unmatched focus keys emit one O(1) `Manifest.Warnings` entry carrying exact count).
3. **Stage 3 — End-to-End `focus_paths` Wiring (`internal/service`, `internal/mcpserver`, `internal/cli`, `docs/mcp.md`):**
   - Wire `FocusPaths []string` through `service.ReviewRequest` & `service.EstimateRequest` into `evidence.StageRequest` (and verify whether `Estimate` stages a workspace; if it does, forward `Manifest.Warnings`, otherwise document that `Estimate` is a fast non-staging preview).
   - Wire optional `"focus_paths"` in `internal/mcpserver/server.go` (`reviewInput`, `estimateInput`, `reviewInputSchema()`, `estimateInputSchema()` — covering `skeptics_start_review`, `skeptics_review`, and `skeptics_estimate`) and `docs/mcp.md`.
   - Wire repeatable `--focus` flag on `skeptics review` and `skeptics estimate` in `internal/cli/`.

**Shared helpers unified:**
- `truncateTitleWordBoundary` and `normalizeAndValidateTitle` in `internal/review/validate.go`.
- `normalizeOrderingKey`, `matchesKeyOrAncestor`, and `extractCitedRepoPaths` in `internal/evidence/stage.go`.

---

## Stage 1: Stage 4 Soft Title Truncation & Warning Propagation
**Files touched:**
- `internal/evidence/types.go` (`Warnings []string` on `Manifest`)
- `internal/review/validate.go`, `internal/review/orchestrator.go`
- `internal/review/validate_test.go`, `internal/review/orchestrator_test.go`, `internal/review/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `ValidateStage4` still hard-fails blank/placeholder titles, `> maxFieldBytes (8 KiB)` titles, control/bidi characters (`isDisallowedControlRune`), and all structural/partition/coverage invariants.
  - `normalizeAndValidateTitle` always writes back the trimmed/truncated string so even padded titles (`"   " + 119 runes`) are normalized to `<= 120` runes with no leading/trailing spaces.
  - `truncateTitleWordBoundary` guarantees valid UTF-8, `utf8.RuneCountInString(out) <= maxRunes`, non-blank output, and `strings.HasPrefix(trimmedInput, strings.TrimSuffix(out, "…"))`.
  - Existing `ValidateCharterPromptBudget` (all 12 built-in charters) and `ValidateStage4PromptBudget` strictly `<= 24 KiB`.
- **Failing tests to write first:**
  1. `internal/review/validate_test.go`:
     - `TestTruncateTitleWordBoundary`: exact `120` runes (unchanged, `false`), `128`-rune and `137`-rune ASCII inputs with **exact expected truncated strings** (word-boundary cut + `…`, `<= 120` runes, `true`), padded `"   " + 119 runes` (trimmed to `119` runes, `false`), `121+` multibyte UTF-8 (`é`, CJK with and without spaces), combining mark (`e\u0301`) / ZWJ (`\u200d`) at cut boundary dropped cleanly before `…`, trailing connector (`,`, `;`, `:`, `-`) cleaned before `…`.
     - `FuzzTruncateTitleWordBoundary`: asserts `utf8.ValidString`, `utf8.RuneCountInString(out) <= maxRunes`, non-blank when trimmed input is non-blank, identity when trimmed input `<= maxRunes`, and when truncated `strings.HasPrefix(trimmedInput, strings.TrimSuffix(out, "…"))`.
     - Update `TestValidateStage4` title tests:
       - 3 over-length titles across ALL 3 tiers (`findings`, `concerns`, `observations`) → accepted, all 3 truncated to `<= 120` runes ending in `…` with no leading/trailing spaces, strictly `1` O(1) warning carrying count `3`.
       - Over-length title PLUS a partition error → returns BOTH non-empty truncation warnings AND non-nil `ErrSemanticValidation` (proving error-path warnings exist for isolation testing).
       - Padded `"   " + 119 runes` title → accepted and written back trimmed (`<= 120` runes).
       - Blank, placeholder (`"tbd"`), control-char (`"bad\ntitle"`), bidi (`"a\u202Eb"`), and `> 8 KiB` titles STILL fail with `ErrSemanticValidation`.
  2. `internal/review/orchestrator_test.go`:
     - `TestRun_Stage4TitleTruncationAndManifestWarnings`:
       - Subtest A (accepted over-length): Stage 4 emits an over-length title → review succeeds and `Result.Warnings` contains the single O(1) truncation warning.
       - Subtest B (failed attempt 1 isolation): attempt 1 emits an over-length title AND drops a required finding ID (failing partition repair, returning non-empty warnings + error); attempt 2 returns valid short titles and complete partition → review succeeds and `Result.Warnings` contains **zero** title-truncation warnings.
       - Subtest C (`Manifest.Warnings` propagation): seed `Workspace.Manifest.Warnings` with a sentinel warning and assert it appears **exactly once** in `Result.Warnings`.

### 2. Deliberate Break / Stress Check
- Temporarily append the truncation warning inside the per-item loop in `ValidateStage4` and confirm the 3-tier O(1) warning test fails (3 warnings instead of 1).
- Temporarily drop accepted-attempt warning isolation in `orchestrator.go` (appending `ValidateStage4` warnings on every attempt) and confirm Subtest B fails.
- Temporarily remove `warnings = append(warnings, req.Workspace.Manifest.Warnings...)` in `orchestrator.go` and confirm Subtest C fails.
- Temporarily skip dropping trailing `Mn`/`Cf` runes in `truncateTitleWordBoundary` and confirm the combining-mark/ZWJ case fails.

### 3. Green (Minimal Implementation)
- Add `Warnings []string` to `Manifest` in `internal/evidence/types.go`.
- Implement `truncateTitleWordBoundary`, `normalizeAndValidateTitle`, and `(Stage4Output, []string, error)` return on `ValidateStage4` in `internal/review/validate.go`.
- Update `orchestrator.go` to isolate accepted-attempt `stage4Warnings` and append both `stage4Warnings` and `req.Workspace.Manifest.Warnings` to `warnings`.
- Verify: `go vet ./internal/evidence/... ./internal/review/... && go test -count=1 ./internal/evidence/... ./internal/review/...` (plus `go test -fuzz=FuzzTruncateTitleWordBoundary -fuzztime=5s ./internal/review`).

### 4. Refactor & Stage Exit
- Update `internal/review/context.md`.

---

## Stage 2: Pure-Lexical `focus_paths`, Target-Cited Seeding & 7-Tier CAR Staging
**Files touched:**
- `internal/evidence/types.go`, `internal/evidence/stage.go`
- `internal/evidence/stage_test.go`, `internal/evidence/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `normalizeOrderingKey` is 100% pure lexical (zero syscalls): rejects empty/blank/`.` with `ErrValidation`, rejects leading `/`, Windows drive `C:`, UNC `//`/`\\`, device `\\?\`/`\\.\`, and any `..` segment with `ErrTrustBoundary`.
  - `validateFocusPaths` rejects non-empty `FocusPaths` in BAR (`ErrValidation`), `len > 200` (`ErrValidation`), and entry `len > 1024` (`ErrValidation`), accepting exact limits (`200` entries, `1024`-byte entry).
  - Filtered-walk partition invariant: `s.focusKeys`, `s.citedFileKeys`, and `s.citedDirKeys` are ordering keys ONLY intersected with the single filtered walk (`IsSecretPath`, containment, symlink/junction, `extra_exclude_globs`).
  - Cited seeding gated strictly on `req.Mode == ModeCAR && req.DiffSpec == ""` and scans ONLY `RoleTarget` bytes (never `RoleTask`).
- **Failing tests to write first:**
  1. `internal/evidence/stage_test.go`:
     - `TestNormalizeOrderingKey`: table test covering `internal/web/hub.go`, `internal\web\hub.go`, `./src/lower.rs`, `internal/web/` (trailing slash), `""`/`"   "`/`.`, `../escape.go`, `a/../b.go`, `..\escape.go`, `/etc/passwd`, `C:\repo\a.go`, `\\server\share\a.go`, `//server/share/a.go`, `\\?\C:\a.go`, `\\.\C:\a.go`.
     - `TestExtractCitedRepoPaths` (pure extractor test): extracts `internal/web/hub.go:42`, `./src/lower.rs`, `world/dogmud/quests/28.yaml#L10`, backticked `` `internal/web/hub.go` `` and parenthesized `(internal/web/hub.go:42)`, multi-segment dir `internal/questengine/`, skips 1-segment `src/`, skips URLs (`https://example.com/a.html`, `file:///a/b.go`), skips `../escape.go`; small `maxRawTokens` test asserting `hitRawCap == true` and false below cap.
     - `TestStageCAR_PlanFocusAndCitedSeeding`:
       - Subtest A (uncapped full 7-tier exact order): Plan CAR (`DiffSpec == ""`) with ALL 7 tiers populated:
         - Tier 1 (`FocusPaths: ["internal/web"]`): `internal/web/hub.go` (plus `internal/web/context.md` proving focused `context.md` goes to Tier 3 `RoleContext`, NOT Tier 1, and `internal/webhooks/other.go` proving exact `/` segment boundary).
         - Tier 2 (target-cited file + cited multi-segment dir): `internal/questengine/engine.go` (file citation) + `internal/citeddir/` (directory citation containing `internal/citeddir/code.go` in Tier 2 and `internal/citeddir/notes.md` in Tier 7!).
         - Tier 3 (`RoleContext`): `internal/web/context.md`, `internal/questengine/context.md`.
         - Tier 4 (siblings of matched dirs): `internal/questengine/sibling.go`.
         - Tier 5 (`otherContext`): `internal/other/context.md`.
         - Tier 6 (`otherSourceFiles`): `internal/other/svc.go`, `internal/webhooks/other.go`, `internal/taskonly/only_in_task.go` (cited ONLY in `Task`, proving `RoleTask` is NOT seeded); `internal/other/missing.go` cited-but-missing proving `internal/other` stays in Tiers 5–6.
         - Tier 7 (`otherDocFiles`): `docs/cited.md` (cited in target, proving cited docs stay in Tier 7), `internal/citeddir/notes.md`.
         - Assert exact full staged `RelPath` + `Role` order across all 7 tiers.
       - Subtest B (tight `MaxStagedFiles` cap): same layout with many `_datafiles/world/default/items/*.yaml` proving Tiers 1–4 survive truncation while filler is truncated first.
       - Subtest C (explicitly focused doc dir): `FocusPaths: ["docs/arch"]` promotes `docs/arch/overview.md` into Tier 1.
       - Subtest D (unmatched focus paths O(1) warning): `FocusPaths: ["internal/web", "internal/typo1", "internal/typo2", "internal/typo3"]` does NOT fail staging and emits **exactly 1** O(1) warning in `Manifest.Warnings` carrying count `3` (and zero entries in `Manifest.Truncations`).
       - Subtest E (diff CAR isolation + diff CAR `focus_paths`): `DiffSpec: "working"` with `FocusPaths: ["internal/pinned/pin.go"]` AND a target citing `internal/questengine/engine.go` → asserts `internal/pinned/pin.go` lands in Tier 1 alongside diff-touched files while `internal/questengine/engine.go` is NOT seeded into Tier 2.
       - Subtest F (post-walk 200-cap, bogus-before-real anti-starvation, and raw-cap single warning): (1) target citing 250 nonexistent `fake/p001.go`..`fake/p250.go` BEFORE real `internal/real/a.go` → `internal/real/a.go` STILL lands in Tier 2; (2) target citing 205 existing files on disk → exactly 200 land in Tier 2 + exactly 1 O(1) `Manifest.Warnings` entry; (3) hitting raw-token cap (or both caps) emits strictly 1 O(1) `Manifest.Warnings` entry.
     - `TestStageCAR_FocusAndCitedTrustBoundaries` (split into separate requests):
       - Request 1 (lexically valid hostile sentinels via `FocusPaths` AND via target text): create real on-disk files with planted sentinel bytes at `config/.env`, `excluded/gen.go` (`extra_exclude_globs`), and escaping symlink `link/escape.go`; assert staging succeeds cleanly and NONE of those paths or sentinel bytes appear ANYWHERE in `Manifest.StagedFiles` (any role) or `InlinePack`.
       - Request 2 (rejected `FocusPaths` inputs): separate calls verifying BAR (`ErrValidation`), `.` / blank / `201` entries / `1025`-byte entry (`ErrValidation`), exact-limit `200` entries and `1024`-byte entry (accepted), and `..`, `..\`, `/abs`, `C:\abs`, `\\server\share`, `\\.\C:\a.go` (`ErrTrustBoundary`).

### 2. Deliberate Break / Stress Check
- Temporarily replace segment-boundary matching (`rel == k || strings.HasPrefix(rel, k+"/")`) with naive `strings.HasPrefix(rel, k)` and confirm `internal/webhooks/other.go` fails Subtest A.
- Temporarily remove the `req.DiffSpec == ""` gate on cited seeding (or put `focusKeys` behind `DiffSpec == ""`) and confirm Subtest E fails.
- Temporarily scan `RoleTask` bytes in `extractCitedRepoPaths` and confirm the `RoleTask`-only negative assertion in Subtest A fails.
- Temporarily move the unmatched-focus warning append inside the per-key loop and confirm Subtest D fails (3 warnings instead of 1).
- Temporarily open `s.focusKeys` OR `s.citedFileKeys` directly (bypassing filtered walk) and confirm Request 1 of `TestStageCAR_FocusAndCitedTrustBoundaries` fails on `config/.env`.

### 3. Green (Minimal Implementation)
- Add `FocusPaths []string` to `StageRequest` in `internal/evidence/types.go`.
- Implement `normalizeOrderingKey`, `matchesKeyOrAncestor`, `validateFocusPaths`, `extractCitedRepoPaths`, and the 7-tier post-walk partition in `internal/evidence/stage.go`.
- Verify: `go vet ./internal/evidence/... && go test -count=1 ./internal/evidence/...`.

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md`.

---

## Stage 3: End-to-End `focus_paths` Wiring (`service`, `mcpserver`, `cli`, `docs`)
**Files touched:**
- `internal/service/service.go`, `internal/service/service_test.go`, `internal/service/context.md`
- `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/context.md`
- `internal/cli/` (review/estimate command files & tests), `internal/cli/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Strict JSON Schemas (`additionalProperties: false`) accept optional `"focus_paths": {"type": "array", "items": {"type": "string"}}` on `skeptics_start_review`, `skeptics_review`, and `skeptics_estimate`.
  - Repeatable CLI `--focus` flag forwards exact slice to `service.ReviewRequest.FocusPaths` / `service.EstimateRequest.FocusPaths`.
  - Document clearly whether `Estimate` stages a workspace (if it does, forward `Manifest.Warnings`; if `Estimate` is non-staging, document that `focus_paths` is validated/accepted without walk-time unmatched warnings).
- **Failing tests to write first:**
  1. `internal/mcpserver/server_test.go`:
     - Capturing fake-service test invoking ALL 3 MCP tools (`skeptics_start_review`, `skeptics_review`, `skeptics_estimate`) with `"focus_paths": ["internal/web", "internal/questengine/engine.go"]` and asserting exact `FocusPaths` slice received by the service on each tool.
  2. `internal/cli/`:
     - Capturing fake-service (or command-flag parsing) test for both `review --focus internal/web --focus internal/questengine` and `estimate --focus internal/web --focus internal/questengine` asserting exact `FocusPaths` forwarded.
  3. `internal/service/`:
     - Unit test verifying `ReviewRequest.FocusPaths` and `EstimateRequest.FocusPaths` reach `evidence.StageRequest` (or estimator validation).

### 2. Deliberate Break / Stress Check
- Temporarily omit copying `FocusPaths` in `handleStartReview` (or `reviewInput` conversion) and confirm the capturing fake-service test for `skeptics_start_review` fails.

### 3. Green (Minimal Implementation)
- Add `FocusPaths []string` to `service.ReviewRequest` and `service.EstimateRequest` and forward to `evidence.StageRequest` (plus `Estimate` handling).
- Add `FocusPaths []string` to MCP `reviewInput` / `estimateInput` and `reviewInputSchema()` / `estimateInputSchema()` in `internal/mcpserver/server.go`; document `focus_paths` in `docs/mcp.md`.
- Add repeatable `--focus` flag to `review` and `estimate` in `internal/cli/`.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/service/context.md`, `internal/mcpserver/context.md`, and `internal/cli/context.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (Stage 4 Soft Title Truncation & Warning Propagation):** Word-boundary truncate `> 120` runes with `…`, grapheme-safe, always write back trimmed/truncated, O(1) warning with accepted-attempt isolation + `Manifest.Warnings` propagation | - Exact expected strings on 128/137-rune inputs + `FuzzTruncateTitleWordBoundary` (5s fuzz, prefix property).<br>- 3-tier `ValidateStage4` emits 1 O(1) warning (count `3`); error-path returns warnings; `orchestrator_test.go` Subtests A/B/C pass.<br>- `ValidateCharterPromptBudget` & `ValidateStage4PromptBudget` `<= 24 KiB`. | `go test -count=1 -v ./internal/review/...` + `go test -fuzz=FuzzTruncateTitleWordBoundary -fuzztime=5s ./internal/review` |
| **DoD #2 (Pure-Lexical `focus_paths` End-to-End):** Zero-syscall validation (`200`/`1024` exact-limit accepted, `\\.\` rejected), BAR/traversal/UNC guards, segment-boundary matching, O(1) unmatched warning (3 keys → 1 warning), wired across MCP (3 tools) & CLI (2 commands) | - `TestNormalizeOrderingKey` + split `TestStageCAR_FocusAndCitedTrustBoundaries` + Subtests D & E pass.<br>- Capturing fake-service tests assert exact `FocusPaths` on `skeptics_start_review`, `skeptics_review`, `skeptics_estimate`, `cli review --focus`, `cli estimate --focus`. | `go test -count=1 -v ./internal/evidence/... ./internal/service/... ./internal/mcpserver/... ./internal/cli/...` |
| **DoD #3 (Plan/Spec CAR Cited Seeding & 7-Tier Order):** `DiffSpec == ""` gate, `RoleTarget`-only scan (never `RoleTask`), file + `>= 2`-segment dir citations, post-walk `200` cap + `4096` raw cap (1 O(1) warning), focused/cited `context.md` in Tier 3, cited docs in Tier 7 | - `TestExtractCitedRepoPaths` + 6-subtest `TestStageCAR_PlanFocusAndCitedSeeding` (Subtests A–F) pass. | `go test -count=1 -v ./internal/evidence/...` |
| **DoD #4 (CI, Council CAR & Plan CAR Smoke):** Full vet, Linux cross-compile, 13-package test suite, live Council diff CAR, Plan CAR staging smoke check, and GitHub CI green | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, Plan CAR smoke test, `gh run watch` green. | Full test suite + live CAR + Plan CAR smoke + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`, `go test -fuzz=FuzzTruncateTitleWordBoundary -fuzztime=5s ./internal/review`.
- **Plan CAR Staging Smoke Check (`A-007`):** Run a real Plan CAR staging smoke test (`ModeCAR`, `DiffSpec: ""`, target = `docs/plans/m13-stage4-title-and-plan-focus-staging.md`) verifying real cited repo files (`internal/review/validate.go`, `internal/evidence/stage.go`, etc.) land in Tier 2 with clean `Manifest.Warnings`.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M13 spec, M13 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#18` (leaving Epic `#17` open for M14 `#19`).

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR, 5 reviewers, `5m 07s`, 0 timeouts):**
  - `A-001`, `A-002` (Medium): Moved `Manifest.Warnings` field into Stage 1 (`internal/evidence/types.go`), added Subtest C (`Manifest.Warnings` → `Result.Warnings`) + deliberate break removing the append.
  - `A-003`, `A-010` (Medium/Low): Kept `TestExtractCitedRepoPaths` pure (including `hitRawCap`), and added Stage 2 Subtest F for post-walk 200-cap, 250-fake-before-real anti-starvation, and single O(1) warning when raw/matched caps fire.
  - `A-004` (Medium): Split `TestStageCAR_FocusAndCitedTrustBoundaries` into separate requests with lexically valid nested sentinels (`config/.env`, excluded glob, `link/escape.go`) + deliberate break bypassing the walk for cited keys.
  - `A-005`, `A-006`, `A-008`, `A-011`, `A-013` (Medium/Low/Concern): Added `internal/citeddir/` (non-doc Tier 2 + doc Tier 7), diff CAR `FocusPaths` in Subtest E + deliberate break, 3-unmatched-key O(1) warning in Subtest D + deliberate break, focused `internal/web/context.md` → Tier 3 check, `\\.\C:\a.go` and exact `200`/`1024` limit acceptance.
  - `A-007`, `A-009`, `A-012`, `A-014`, `A-015` (Low/Concerns): Added real Plan CAR staging smoke check, exact expected strings + fuzz prefix property, error-path warning return for Subtest B isolation break, always write back trimmed title, and explicit `Estimate` warning documentation in Stage 3.
