# Spec: M13 — Stage 4 Soft Title Truncation & Plan CAR Focus Staging

- **Issue:** `#18` (Parent Epic: `#17`)
- **Status:** `Approved`
- **Target Version:** v5 (Part 1 of 2)

## 1. Background & Motivation (Why We Are Doing This)
Live v3/v4 dogfooding across `ED DM Helper`, `DOGMud`, and `CritBench` (`docs/field-feedback.md`) surfaced one P0 reliability bug and the #1 remaining staging gap across 8+ runs:
1. **Stage 4 hard-failing entire reviews on `title > 120 runes` (`2026-12-10 · ED DM Helper · BAR`, `23262da-dirty`):** Two back-to-back 8-minute BAR runs completed Stages 1–3 with 6/6 reviewers, then crashed at the finish line with `findings[4].title exceeds 120 rune limit (128 runes)` and `(137 runes)` — throwing away ~16 minutes of work and all findings over an 8–17 rune cosmetic overrun that even the repair retry failed to shorten.
2. **Plan CAR staging starvation (cited in 8+ entries across `ED DM Helper`, `DOGMud`, and `CritBench`):** M12 solved *diff* CAR starvation by staging diff-touched files first, but **Plan CAR has no git diff**. When reviewing a plan or spec against a repo, the 500-file / 16 MiB staging cap fills alphabetically with unrelated files (`_datafiles/world/default/items/`, `spells/`, `internal/view/`) before staging the exact packages and source files the plan cites (`internal/web/`, `internal/questengine/`, `src/lower.rs`).

## 2. User Outcome
1. Over-length Stage 4 finding/concern/observation titles (`> 120` runes) are deterministically word-boundary truncated with `…` and an O(1) warning instead of aborting the review.
2. Plan CAR and Spec CAR runs (`DiffSpec == ""`) automatically stage repo-relative source files and multi-segment packages cited in the reviewed target(s) ahead of unrelated repo files, and callers in any CAR mode can additionally pass explicit repo-relative `focus_paths` (MCP `focus_paths` / CLI `--focus`) to pin specific files or directories into Tier 1.

## 3. Verified Codebase Facts
- `internal/review/schemas.go`: Stage 4 JSON Schema defines `"title": {"type": "string", "minLength": 1}` with **no** `maxLength` constraint across all 3 verdict tiers (`findings`, `concerns`, `observations`).
- `internal/review/validate.go`:
  - `MaxTitleRunes = 120`.
  - `validateTitle` calls `validateRequiredText` (rejects blank, placeholder, and `> maxFieldBytes = 8 KiB`), then hard-fails with `ErrSemanticValidation` if `utf8.RuneCountInString(val) > MaxTitleRunes`, and hard-fails if any rune matches `isDisallowedControlRune`.
  - `ValidateStage4` currently returns `(Stage4Output, error)` and has one production caller in `internal/review/orchestrator.go:1181` (inside `invokeWithRepair`), whereas `ValidateStage3` already returns `(Stage3Output, []string, error)` with accepted-attempt warning isolation (`A-014`).
- `internal/evidence/stage.go`:
  - `stageCARRepoContext` partitions the single already-filtered walk (after symlink/junction containment, non-regular check, `IsSecretPath`, and `extra_exclude_globs`) into 6 deterministic tiers: `diffTouchedFiles`, `priorityContext`, `touchedDirSourceSiblings`, `otherContext`, `otherSourceFiles`, `otherDocFiles`.
  - `stageTargets` runs at step 4, strictly BEFORE `stageCARRepoContext` at step 5.
- `internal/service`, `internal/mcpserver`, `internal/cli`:
  - `ReviewRequest` / `EstimateRequest` pass staging inputs into `evidence.StageRequest`.
  - `skeptics_start_review` and `skeptics_review` share `reviewInputSchema()` (`additionalProperties: false`); `skeptics_estimate` uses `estimateInputSchema()` (`additionalProperties: false`).

## 4. Prior-Art Unification Audit
- Reuse `ValidateStage3`'s `(Output, []string, error)` + accepted-attempt warning isolation pattern in `orchestrator.go` for `ValidateStage4`.
- Introduce one shared pure-lexical ordering-key normalizer `normalizeOrderingKey(raw string)` in `internal/evidence/stage.go` (zero filesystem syscalls!) used for both `focus_paths` and target-cited paths, plus one shared ancestor-set matcher (`rel == k || strings.HasPrefix(rel, k+"/")` via O(depth) ancestor lookup).
- Keep `BuildStage4SystemPrompt`'s `<= 120` character guidance intact as defense-in-depth so Stage 4 still aims for concise titles.

## 5. Out of Scope / Declined
- Language-specific call-graph / AST import staging (explicitly declined in v4; `focus_paths` + target-cited path seeding covers Plan CAR and diff CAR cleanly without language parsers).
- Saving partial raw Stage 2/3 dumps on Stage 4 failure (fixing the soft-limit crash prevents the failure class directly).
- `report_dir`, `512 KiB` inline budget, and `Completed At` metadata (scoped to M14 `#19`).

## 6. Design Outline

### 6.1 Stage 4 Soft Title Truncation (`internal/review/validate.go`, `orchestrator.go`)
- Add one small deterministic helper `truncateTitleWordBoundary(s string, maxRunes int) (string, bool)`:
  - Trim leading and trailing ASCII spaces first; if `utf8.RuneCountInString(trimmed) <= maxRunes`: return `(trimmed, false)`.
  - Convert to `[]rune` (ensuring pure rune-offset math, never byte-offset math) and slice to at most `maxRunes - 1` runes (reserving 1 rune for `…` U+2026):
    - Prefer cutting at the last `' '` at or after `maxRunes / 2`; otherwise hard-cut at `maxRunes - 1` runes.
    - Drop any trailing combining/format runes (`unicode.Mn`, `unicode.Me`, `unicode.Cf`) so grapheme clusters/ZWJ sequences are not left dangling before `…`.
    - Trim trailing spaces and trailing connectors (`,`, `;`, `:`, `-`) only if non-space content remains, then append `…` (`U+2026`).
  - Guarantee: output is valid UTF-8, `utf8.RuneCountInString(out) <= maxRunes`, and non-blank.
- Update `validateTitle` → `normalizeAndValidateTitle(stage, field, val string) (string, bool, error)`:
  - Run `validateRequiredText` first (still hard-fails blank, placeholder, and `> maxFieldBytes = 8 KiB` pathological payloads).
  - Still hard-fail if any rune matches `isDisallowedControlRune` (newlines, C1, bidi controls remain rejected).
  - Call `truncateTitleWordBoundary(val, MaxTitleRunes)`; if truncated, re-run `validateRequiredText` on the truncated result (failing closed if pathological whitespace somehow yielded blank/placeholder) and return `(truncated, true, nil)`.
- Update `ValidateStage4` to return `(Stage4Output, []string, error)` (matching `ValidateStage3`):
  - Apply `normalizeAndValidateTitle` across all 3 verdict tiers (`Findings`, `Concerns`, `Observations`), writing any truncated title back into `out`.
  - Count total truncated titles (`truncatedCount`); if `truncatedCount > 0`, emit **at most one O(1) warning**: `"truncated %d Stage 4 title(s) exceeding %d runes"`.
- In `internal/review/orchestrator.go`:
  - Capture `stage4Warnings` from the accepted `ValidateStage4` attempt only (so a failed attempt 1 that had truncated titles + a structural error does NOT leak stale warnings when attempt 2 succeeds cleanly) and append them to `warnings`.

### 6.2 Explicit `focus_paths` Parameter (`internal/evidence`, `internal/service`, `internal/mcpserver`, `internal/cli`)
- Add `FocusPaths []string` to `evidence.StageRequest`, `service.ReviewRequest`, `service.EstimateRequest`, MCP `reviewInput`/`estimateInput` (`"focus_paths"` optional array of strings in both `reviewInputSchema()` — shared by `skeptics_start_review` and `skeptics_review` — and `estimateInputSchema()`), and CLI `--focus` (repeatable string flag on `review` and `estimate`).
- **Validation & Trust-Boundary Rules (Pure Lexical — Zero Syscalls):**
  - In **BAR mode** (`Mode == ModeBAR`): any non-empty `req.FocusPaths` fails closed with `secerr.ErrValidation` (`focus_paths is only valid in CAR mode with a repo`).
  - **Bounds:** Reject `len(req.FocusPaths) > maxFocusPaths (200)` or any single entry `len(raw) > maxFocusPathBytes (1024)` with `secerr.ErrValidation`.
  - For each `raw` in `req.FocusPaths`:
    - Trim whitespace; reject empty/blank entries with `secerr.ErrValidation`.
    - Normalize `\` to `/` first, then reject ANY absolute path (leading `/`), Windows drive/volume prefix (`[A-Za-z]:`), UNC/device prefix (`//`, `\\`, `\\?\`, `\\.\`), or `..` path segment (before or after `path.Clean`) with **`secerr.ErrTrustBoundary`** — purely lexically, with **zero filesystem calls** (preventing Windows UNC NTLM leaks and 8.3 short-name mismatches).
    - Strip trailing `/` and run `path.Clean`; reject `"."` or `""` with `secerr.ErrValidation` (preventing `--focus .` from flattening all 7 tiers).
    - Deduplicate into a single `s.focusKeys map[string]struct{}` (no `focusFiles`/`focusDirs` split).
  - **Unmatched focus keys:** A lexically valid key that matches zero walked files never fails the review; inside `stageCARRepoContext` after the walk, if `unmatchedCount > 0`, append **at most one O(1) warning** to `Manifest.Warnings` (or `Manifest.Truncations`/warning list — specifically add `Warnings []string` on `Manifest` propagated into `orchestrator` run warnings so unmatched focus typos are visible to the caller without marking the workspace truncated!).
  - **Partition invariant:** `s.focusKeys` is strictly an ordering key over the single filtered walk (`IsSecretPath`, containment, symlink/junction, `extra_exclude_globs`). Matching uses O(depth) ancestor-set lookup (`rel == k` or any ancestor directory of `rel` is in `s.focusKeys`), enforcing exact `/` segment boundaries (`internal/web` never matches `internal/webhooks`). Explicit `focus_paths` promote matched files to **Tier 1** (including docs if the caller explicitly focused a doc file or doc directory).

### 6.3 Automatic Target-Cited Path Seeding — Plan/Spec CAR Only (`internal/evidence/stage.go`)
- Gated strictly on **`req.Mode == ModeCAR && req.DiffSpec == ""`** (Plan CAR / Spec CAR only, preserving M12 diff CAR tier ordering 100%).
- Scan ONLY staged `RoleTarget` file bytes (never `RoleTask` — preserving the v3 ruling against parsing `task` prose) with a single-pass O(n) helper `extractCitedRepoPaths(data []byte, maxRawTokens int) (fileKeys []string, dirKeys []string, hitRawCap bool)`:
  - Recognizes:
    1. Repo-relative file path tokens containing at least one `/` and a file extension (e.g., `internal/web/hub.go:42`, `./src/lower.rs`, `world/dogmud/quests/28.yaml#L10` with `:line`/`#L...` stripped).
    2. Repo-relative multi-segment directory tokens ending with `/` and having at least 2 path segments (e.g., `internal/web/`, `internal/questengine/` — requiring `>= 2` segments so broad `src/` or `docs/` tokens never flood Tier 2).
  - Skips URLs (`http://`, `https://`, `file://`), skips any token rejected by the shared lexical `normalizeOrderingKey` (absolute, UNC, volume, `..`).
  - Uses a generous raw-token DoS cap (`maxRawCitedTokens = 4096`) during extraction, then applies **`maxMatchedCitedFiles = 200`** AFTER walk intersection inside `stageCARRepoContext` (emitting one O(1) warning to `Manifest.Warnings` if either cap is hit) so bogus early prose tokens never starve real later citations.
- **Doc rule for cited paths:** Target-cited **doc** files (`isRepoDocPath(rel)`) stay in **Tier 7** (only explicit `focus_paths` promotes docs into Tier 1); Tier 2 contains only non-doc, non-`context.md` matched cited files.

### 6.4 7-Tier Deterministic CAR Staging Order (`internal/evidence/stage.go`)
Inside `stageCARRepoContext`, **after** the single filtered walk completes:
- Match walked candidates against `s.touchedFiles` (diff), `s.focusKeys` (exact or ancestor dir), and `s.citedFileKeys`/`s.citedDirKeys` (Plan/Spec CAR only, bounded to `maxMatchedCitedFiles = 200`).
- Derive `matchedDirs` (merged into `s.touchedDirs`) and `contextPriorityDirs` **strictly from the matched walked files** of all three sources (direct parent `path.Dir(rel)` + ancestors + `.` for `contextPriorityDirs`), so non-existent or unwalked keys NEVER pollute `touchedDirs` or `contextPriorityDirs`.
- Partition the filtered walk into **7 deterministic tiers** (each sorted lexicographically):
  1. `diffAndFocusFiles` (`RoleRepo`): walked files matching `s.touchedFiles` OR `s.focusKeys` (excluding `context.md`, which goes in tier 3).
  2. `targetCitedFiles` (`RoleRepo`): non-doc walked files matching `s.citedFileKeys`/`s.citedDirKeys` (Plan/Spec CAR only, up to 200 matched files, not already in tier 1, excluding `context.md`).
  3. `priorityContext` (`RoleContext`): `context.md` in `contextPriorityDirs`.
  4. `touchedDirSourceSiblings` (`RoleRepo`): non-doc walked files whose direct parent `path.Dir(relSlash)` is in `s.touchedDirs` (not already in tiers 1–2).
  5. `otherContext` (`RoleContext`): remaining `context.md` files outside `contextPriorityDirs`.
  6. `otherSourceFiles` (`RoleRepo`): remaining non-doc walked files outside `s.touchedDirs`.
  7. `otherDocFiles` (`RoleRepo`): all remaining non-`context.md` doc walked files (same `isRepoDocPath` rules from M12).

## 7. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Existing `ValidateCharterPromptBudget` (all 12 built-in charters) and `ValidateStage4PromptBudget` strictly `<= 24 KiB`.
  - Stage 4 still hard-fails blank/placeholder titles, `> 8 KiB` titles, control/bidi characters in titles, and all structural/partition/coverage invariants.
  - Pure-lexical `normalizeOrderingKey` enforces BAR rejection (`ErrValidation`), count/length bounds (`200` / `1024`, `ErrValidation`), `.` rejection (`ErrValidation`), and absolute/volume/UNC/device/`..` rejection (`ErrTrustBoundary`) with zero syscalls.
  - Filtered-walk partition invariant: neither `focus_paths` nor `extractCitedRepoPaths` can ever stage `.env`, `../outside.txt`, `extra_exclude_globs`, or escaping symlinks.
- **Tests:**
  - `internal/review/validate_test.go`:
    - `truncateTitleWordBoundary` unit tests + `FuzzTruncateTitleWordBoundary`: exact `120` runes (identity), `128`/`137` ASCII with spaces, `121+` multibyte UTF-8 (`é`, CJK, combining mark/ZWJ), leading whitespace + long text (re-validated non-blank), trailing connector cleanup; fuzz asserts `utf8.ValidString`, `RuneCount <= maxRunes`, non-blank, and identity for short strings.
    - `ValidateStage4` tests across all 3 tiers (`findings`, `concerns`, `observations`): 3 over-length titles across tiers → accepted & truncated with strictly 1 O(1) warning carrying count `3`; blank/placeholder/control-char/`> 8 KiB` titles STILL rejected with `ErrSemanticValidation`.
  - `internal/review/orchestrator_test.go`:
    - Accepted-attempt warning isolation test: attempt 1 has an over-length title AND a structural partition error (fails repair), attempt 2 has short valid titles (succeeds) → assert ZERO truncation warnings leaked into `Result.Warnings`; separate accepted over-length attempt propagates the O(1) warning cleanly.
  - `internal/evidence/stage_test.go`:
    - `TestExtractCitedRepoPaths`: extracts `internal/web/hub.go:42`, `./src/lower.rs`, `world/dogmud/quests/28.yaml#L10`, multi-segment dir `internal/questengine/`, skips 1-segment `src/`, skips URLs, skips `../escape.go`; verifies bogus early tokens before real citations do not starve real citations under the post-walk `200` cap.
    - `TestStageCAR_PlanFocusAndCitedSeeding`: uncapped AND tight-cap Plan CAR (`DiffSpec == ""`) with ALL 7 tiers populated (`internal/web/hub.go` via `FocusPaths` + `internal/webhooks/other.go` proving segment boundary, `internal/questengine/engine.go` + `internal/questengine/context.md` + `internal/questengine/sibling.go`, `internal/other/context.md` + `internal/other/svc.go`, `internal/other/missing.go` cited-but-missing proving `internal/other` stays in tiers 5–6, `docs/cited.md` cited proving cited docs stay in tier 7, `RoleTask`-only existing file proving task prose is NOT seeded, and `_datafiles/world/default/items/*.yaml`); plus focused-doc-dir test, unmatched-focus-path non-fatal + O(1) warning test, and diff CAR test confirming `DiffSpec != ""` does NOT trigger cited seeding.
    - `TestStageCAR_FocusAndCitedTrustBoundaries`: real on-disk sentinels for `.env`, `../outside.txt`, `extra_exclude_globs`, and escaping symlink referenced via BOTH `FocusPaths` and target text — assert NONE appear anywhere in `Manifest.StagedFiles` or `InlinePack`; assert `FocusPaths` rejects BAR (`ErrValidation`), `.` / blank / `> 200` (`ErrValidation`), and `..`, `..\`, `/abs`, `C:\abs`, `\\server\share` (`ErrTrustBoundary`).
  - `internal/mcpserver/server_test.go` & `internal/cli/`:
    - Capturing fake service tests asserting `focus_paths` is accepted AND forwarded identically to `service.ReviewRequest` / `service.EstimateRequest` on ALL 3 MCP tools (`skeptics_start_review`, `skeptics_review`, `skeptics_estimate`) and both CLI commands (`review --focus a --focus b`, `estimate --focus a --focus b`).

## 8. Definition of Done
- [ ] `ValidateStage4` deterministically word-boundary truncates `title > MaxTitleRunes (120)` with `…` (grapheme-safe, re-validated non-blank, fuzz-tested) and emits at most one O(1) warning across all 3 tiers (propagated via accepted-attempt isolation in `orchestrator.go`), while still failing closed on blank/placeholder/control-char/`> 8 KiB` titles.
- [ ] Pure-lexical `focus_paths` (MCP `focus_paths` on all 3 tools, CLI `--focus` on `review`/`estimate`, `StageRequest.FocusPaths`) is wired end-to-end with BAR/bounds/traversal/UNC guards, segment-boundary matching, and non-fatal O(1) unmatched warning.
- [ ] Plan/Spec CAR (`DiffSpec == ""`) automatically seeds Tier 2 from repo-relative files & multi-segment directories cited in staged `RoleTarget` files (not `RoleTask`, post-walk 200 cap, cited docs kept in Tier 7, zero trust-boundary bypass), extending CAR staging to 7 deterministic tiers verified in uncapped and tight-cap runs.
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, and GitHub CI pass cleanly.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR, 6 reviewers, `7m 05s`, 0 timeouts):**
  - `A-001`, `A-005`, `A-015`, `A-017`, `A-018`, `A-023` (High/Medium/Low/Concerns): Replaced draft deliberation and filesystem checks with one pure-lexical `normalizeOrderingKey` (zero syscalls; rejects BAR/blank/`.`/`>200` with `ErrValidation`, rejects `..`/`..\`/abs/volume/UNC/device with `ErrTrustBoundary`; unmatched keys emit one O(1) `Manifest.Warnings` entry).
  - `A-002`, `A-003`, `A-004`, `A-006`, `A-007`, `A-008`, `A-009`, `A-011`, `A-016` (Medium/Low): Gated cited seeding on `DiffSpec == ""` (Plan/Spec CAR only), added `>= 2`-segment directory citations, derived `touchedDirs`/`contextPriorityDirs` post-walk from matched files only with one `s.focusKeys` set, enforced `/` segment boundary via ancestor lookup, moved the `200` cap post-walk (4096 raw DoS cap), kept cited docs in Tier 7, and added negative tests for `RoleTask`, cited-but-missing, and full 7-tier uncapped + tight-cap fixtures.
  - `A-010`, `A-024` (Medium/Concern): Replaced schema-only wiring test with capturing fake service tests on all 3 MCP tools + both CLI commands.
  - `A-012`, `A-013`, `A-014`, `A-021` (Low/Concern): Added `FuzzTruncateTitleWordBoundary`, dropped trailing `Mn`/`Me`/`Cf` runes before `…`, trimmed leading spaces + re-validated truncated titles, and designed orchestrator stale-warning isolation test using a failing attempt 1 (over-length title + structural error) followed by clean attempt 2.
