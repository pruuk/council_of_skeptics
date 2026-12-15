# Plan: M18 — v7 Field-Feedback Fixes & Archive

- **Spec:** [m18-v7-field-feedback-polish.md](../specs/m18-v7-field-feedback-polish.md)
- **Issue / Epic:** `#25` (Parent: `#23`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M18 (`#25`) in **3 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR**, feedback archival, and GitHub CI verification:
1. **Stage 1 — CAR Staging Priority & Dropped-Priority Warning (`internal/evidence`):**
   - Refine `stageSurroundingRepo` in `internal/evidence/stage.go` with role-based deduplicated tier assignment: `diffFiles` (1a) → `focusExactFiles` (1b) → `targetCitedFiles` (2) & `touchedDirCodeSiblings` (4a, code/test + nested `<dir>/testdata/...`) assigned by role BEFORE `focusDirFiles` (1c) so same-package tests & cited files inside a broad focus dir are NEVER absorbed into Tier 1c!
   - Staging order: `diffFiles` (1a) → `focusExactFiles` (1b) → `focusDirFiles` (1c, reserving `min(remaining - floor(0.6*remaining), len(targetCitedFiles)+len(touchedDirCodeSiblings))` file slots when `targetCitedFiles` or `touchedDirCodeSiblings` are non-empty, NOT triggered by `priorityContext`) → `targetCitedFiles` (2) → `priorityContext` (3) → `touchedDirCodeSiblings` (4a) → **backfill leftover `focusDirFiles`** → `touchedDirAssetSiblings` (4b) → `otherContext` (5) → `otherSourceFiles` (6) → `otherDocFiles` (7).
   - Compute ONE bounded `Manifest.Warnings` entry **after** the tier loop (covering BOTH `MaxStagedFiles` and `MaxTotalStagedBytes` drops across `diffFiles`, `focusExactFiles`, `focusDirFiles`, `targetCitedFiles`, and `touchedDirCodeSiblings` — NOT `priorityContext` or Tiers 4b–7, and excluding genuinely unstageable files), listing per-tier counts, up to 5 `strconv.Quote`-sanitized paths in exact order `diff → focus_exact → focus_dir → cited → touched_tests` + `(+M more)`, and hint `"narrow focus_paths or split the diff"`.
2. **Stage 2 — Unified Repo-Relative `targets`/`rules` Resolution & Actionable `ErrTrustBoundary` Allowed Roots (`internal/evidence`, `internal/mcpserver`, `internal/service`, `docs/mcp.md`):**
   - Implement ONE mode-free `evidence.ResolveRepoRelativePath(repoRoot, rawPath string) (resolved string, usedCWDFallback bool)` (treating `filepath.IsAbs`, non-empty `filepath.VolumeName`, or leading separator as non-relative; repo/worktree ALWAYS wins when both exist; CWD fallback only when missing in repo + warning; missing in both returns repo-joined path).
   - Apply uniformly to BOTH `targets` and `rules` in `mcpserver.resolveAndCheckStagePaths` (passing joined path through `s.allowlist.ResolveAndCheck`, forwarding ONLY canonical absolute paths + CWD-fallback warning notes to `service`) and in `service` (`prepareReviewPanel` / `bootstrap.go`).
   - Add deterministic sorted `(a *RootAllowlist) AllowedRootsHint() string` formatting up to 5 sanitized, `%q`-quoted canonical `--root` directories (+ `(+N more)`) with an audience-clear hint; in violation details, show only `raw -> repoJoined` (never leaking CWD file-existence outside `--root`!).
   - Document repo-relative `targets` & `rules` resolution in `docs/mcp.md`.
3. **Stage 3 — Markdown `Panel Snapshot`, `product-ux-design` UI Signals & Post-CAR Feedback Archive (`internal/report`, `internal/charter`, `internal/estimator`, `docs/field-feedback.md`, `docs/field-feedback-archive.md`):**
   - Render `## Panel Snapshot` in `internal/report/markdown.go` **after** `## Run Metadata` → `### Warnings` and **before** `## Unanswered Task Questions` / `## Triage Summary` whenever `len(CharterCoverage) > 0`, sanitizing `charter_id`, `status` (stripping backticks), and `notes` (after `RewriteRuleAliases`) through shared `review.SanitizeSingleLineRunes`.
   - Add `aria`, `aria-label`, `button`, `buttons`, `menu`, `menus`, `ui label`, `ui labels` to `internal/charter/builtin/product-ux-design.yaml` (verified `<= 24 KiB`).
   - After Milestone Council CAR passes: record all 4 v7 declined rulings in `docs/field-feedback.md` and archive all 11 mapped Dec 9–15 entries into `docs/field-feedback-archive.md`.

**Shared helpers unified:**
- `evidence.ResolveRepoRelativePath(repoRoot, rawPath)` in `internal/evidence/paths.go` (shared by `mcpserver` and `service`).
- `RootAllowlist.AllowedRootsHint()` in `internal/mcpserver/roots.go`.
- `review.SanitizeSingleLineRunes` + `RewriteRuleAliases` in `internal/report/markdown.go`.

---

## Stage 1: CAR Staging Priority & Dropped-Priority Warning (`internal/evidence`)
**Files touched:**
- `internal/evidence/stage.go`, `internal/evidence/stage_test.go`, `internal/evidence/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Role-based dedup: every repo file is assigned to at most ONE tier; `targetCitedFiles` (Tier 2) and `touchedDirCodeSiblings` (Tier 4a) are assigned by role BEFORE `focusDirFiles` (Tier 1c) so same-package tests & cited files inside a broad focus dir are never absorbed into Tier 1c.
  - Floor-rounded 60/40 file-slot reserve (`min(remaining - floor(0.6*remaining), len(targetCitedFiles)+len(touchedDirCodeSiblings))`) triggers ONLY when `targetCitedFiles` or `touchedDirCodeSiblings` are non-empty (NOT `priorityContext`), with leftover `focusDirFiles` backfilled after Tier 4a and BEFORE Tier 4b.
  - Post-loop dropped-priority warning covers BOTH `MaxStagedFiles` AND `MaxTotalStagedBytes` across `diff`, `focus_exact`, `focus_dir`, `cited`, `touched_tests` (NOT `priorityContext` or Tiers 4b–7), excludes unstageable files (deleted/missing, binary, `> MaxFileBytes`, containment denied), emits **exactly ONE** bounded warning with diff-first order (`diff → focus_exact → focus_dir → cited → touched_tests`), `<= 5` `strconv.Quote`-sanitized paths + `(+M more)`, per-tier counts, and hint `"narrow focus_paths or split the diff"`.
- **Failing tests to write first (`internal/evidence/stage_test.go`):**
  1. `TestCARStagingPriority_FullTierCapSweepAndDedup`:
     - Reverse-alphabetical fixture naming at every boundary (e.g., `z_diff_1.go`, `z_diff_2.go` in Tier 1a; `m_exact_1.go`, `m_exact_2.go` in Tier 1b; `a_focus/...` in Tier 1c; `k_cited.go` in Tier 2; `context.md` in Tier 3; `z_diff_test.go` & `testdata/sub/case.json` in Tier 4a; `_datafiles/help/a.txt` in Tier 4b; plus a file in BOTH diff and `focus_paths` proving zero duplicate staging).
     - Sweep `MaxStagedFiles` across tier boundaries and assert exact surviving files!
  2. `TestCARStagingPriority_BroadFocusDirReserveAndBackfill`:
     - Subtest A (tests INSIDE broad focus dir + Tier 4b–7 assets present): `focus_paths: ["internal/"]` containing 30 focus files, 2 diff files, 4 same-package `*_test.go`/nested `testdata/` files **inside `internal/`** sorting last alphabetically, plus `_datafiles` / docs in Tiers 4b–7, with `MaxStagedFiles = 14` → assert exact survivors: 2 diff files, first 7 focus files (`floor(0.6*12)=7`), all 4 same-package tests, 1 backfilled focus file (0 Tier 4b–7 files!), and 1 warning with exact `focus_dir` drop count!
     - Subtest B (no reserve-tier files, only `priorityContext` + `focusDirFiles`): assert reserve does NOT trigger (all remaining slots go to `focusDirFiles`).
  3. `TestCARStagingPriority_DroppedPriorityWarning_Matrix`:
     - Subtest A (file-count cap) AND Subtest B (byte-cap-only): BOTH drop `> 5` files across `diff`, `focus_exact`, `focus_dir`, `cited`, and `touched_tests` → assert **exactly ONE** `Manifest.Warnings` entry, exact diff-first listing order, exactly 5 `strconv.Quote` paths + `(+M more)`, exact per-tier counts (including `cited`), and `"narrow focus_paths or split the diff"`, plus newline-in-path sanitization unit test on the formatter.
     - Subtest C (unstageable exclusions): all prioritized files fit, plus a deleted diff file, a binary file, and an oversized (`> MaxFileBytes`) diff file → ZERO dropped-priority warning!
     - Subtest D (non-priority drops only): only Tier 3 `priorityContext`, Tier 4b `_datafiles`, and Tier 7 docs dropped → ZERO dropped-priority warning!

### 2. Deliberate Break / Stress Check
- Temporarily merge `diffFiles` and `focusDirFiles` into one alphabetical slice → `TestCARStagingPriority_FullTierCapSweepAndDedup` fails (because `a_focus` sorts before `z_diff`)!
- Temporarily assign Tier 1c before Tier 4a → `TestCARStagingPriority_BroadFocusDirReserveAndBackfill/SubtestA` fails (tests inside `internal/` get starved)!
- Temporarily remove the 40% Tier 1c reserve / backfill → `TestCARStagingPriority_BroadFocusDirReserveAndBackfill` fails!
- Temporarily trigger the dropped-priority warning only on `errSurroundingCapReached` → Subtest B (byte-cap-only) fails!

### 3. Green (Minimal Implementation)
- Update `stageSurroundingRepo` and add `formatDroppedPriorityWarning` in `internal/evidence/stage.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md`.

---

## Stage 2: Unified Repo-Relative `targets`/`rules` & Actionable `ErrTrustBoundary` Allowed Roots
**Files touched:**
- `internal/evidence/paths.go`, `internal/evidence/paths_test.go`, `internal/evidence/context.md`
- `internal/mcpserver/roots.go`, `internal/mcpserver/server.go`, `internal/mcpserver/roots_test.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/context.md`
- `internal/service/bootstrap.go`, `internal/service/estimate.go`, `internal/service/review.go`, `internal/service/service_test.go`, `internal/service/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `evidence.ResolveRepoRelativePath(repoRoot, rawPath)` is mode-free, treats `filepath.IsAbs`, non-empty `filepath.VolumeName`, or leading separator as non-relative, prefers `repoRoot` on collision, falls back to CWD only if missing in `repoRoot` (`usedCWDFallback = true`), and returns `repoJoined` when missing in both.
  - Under `--root`, `mcpserver.resolveAndCheckStagePaths` resolves relative `targets` & `rules` against `resolvedRepo`, runs `s.allowlist.ResolveAndCheck` (blocking lexical `..` AND symlink escapes), forwards ONLY canonical absolute paths + any CWD-fallback warning notes to `service` (so MCP fallback warnings reach `Manifest.Warnings`!), and echoes only `raw -> repoJoined` in violation details (no outside-root existence oracle!).
  - `RootAllowlist.AllowedRootsHint()` sorts canonical roots deterministically and formats at most 5 sanitized `%q`-quoted roots + `(+N more)`.
- **Failing tests to write first:**
  1. `internal/evidence/paths_test.go`:
     - Table-driven unit test for `ResolveRepoRelativePath`: absolute path, empty repo, repo hit, CWD-vs-repo collision (repo wins!), CWD fallback (missing in repo), missing-in-both (returns `repoJoined`), plus Windows rooted/drive-relative (`\a.md`, `C:a.md`) case.
  2. `internal/mcpserver/roots_test.go` & `server_test.go` (CWD-mutating tests run serially, NO `t.Parallel`!):
     - Repo-relative `targets` AND `rules` with `repo: "<worktree>"` under `--root` resolve cleanly and forward canonical absolute paths.
     - **End-to-end MCP CWD-vs-worktree collision test:** run through real `service` staging (with distinct CWD vs worktree sentinels) asserting the staged content comes from `<worktree>`!
     - **MCP CWD-fallback warning test:** relative target exists only in CWD (inside `--root`), not in `<worktree>` → asserts CWD-fallback warning appears in the returned estimate/manifest warnings!
     - **Traversal & symlink escape tests:** `targets: ["../../outside.md"]`, `rules: ["../../outside.md"]`, AND real symlink `<worktree>/docs/evil.md -> <outside>/secret.md` (NEVER skipped on Linux CI!) ALL fail closed with `secerr.ErrTrustBoundary`.
     - **`ErrTrustBoundary` hint tests:** `rules` outside `--root` includes `%q`-quoted sorted allowed roots and `raw -> repoJoined` detail; 7 configured `--root` dirs emit exactly 5 sorted quoted roots + `(+2 more)`; newline-in-root sanitized to single line.
  3. `internal/service/service_test.go` (CWD-mutating tests run serially):
     - Service `Estimate` & `Review` with `RepoRoot: "<worktree>"` and relative `Targets` + `Rules` (with CWD-vs-worktree collision fixture) → staged content comes from `<worktree>`!
     - CWD fallback test → succeeds and emits CWD-fallback warning.

### 2. Deliberate Break / Stress Check
- Temporarily check CWD before `repoRoot` in `ResolveRepoRelativePath` → BOTH MCP and service collision tests fail!
- Temporarily skip resolving relative `rules` in `resolveAndCheckStagePaths` → MCP repo-relative `rules` test fails!
- Temporarily drop propagating MCP CWD-fallback notes to `service` → MCP CWD-fallback warning test fails!
- Temporarily omit `AllowedRootsHint()` from `FormatTrustBoundaryViolations` → allowed-roots hint tests fail!

### 3. Green (Minimal Implementation)
- Implement `internal/evidence/paths.go`, wire into `mcpserver` and `service` (carrying `InitialWarnings` / fallback notes cleanly), add deterministic `RootAllowlist.AllowedRootsHint()`, and update `docs/mcp.md`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md`, `internal/mcpserver/context.md`, and `internal/service/context.md`.

---

## Stage 3: Markdown `Panel Snapshot` & `product-ux-design` UI Signals
**Files touched:**
- `internal/report/markdown.go`, `internal/report/report_test.go`, `internal/report/testdata/markdown_standard_pre_m17.golden`, `internal/report/context.md`
- `internal/charter/builtin/product-ux-design.yaml`, `internal/estimator/estimator_test.go`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `## Panel Snapshot` renders strictly AFTER `## Run Metadata` → `### Warnings` and BEFORE `## Unanswered Task Questions` / `## Triage Summary`, and is omitted when `CharterCoverage` is empty.
  - `charter_id`, `status` (backticks stripped), and `notes` (alias-rewritten) are all sanitized via `review.SanitizeSingleLineRunes`.
  - `ValidateCharterPromptBudget` passes all 19 built-ins including `product-ux-design.yaml` (`<= 24 KiB`).
- **Failing tests to write first:**
  1. `internal/report/report_test.go`:
     - `TestRenderMarkdown_PanelSnapshotOrderSanitizationAndLiteParity`:
       - Exact heading index order: `## Run Metadata` < `### Warnings` < `## Panel Snapshot` < `## Unanswered Task Questions` < `## Triage Summary`.
       - Hostile fixture: `charter_id` containing `\n## Fake` / backtick / `U+2028`, `status` containing `` `covered` ``, and `notes` containing `\r\n## Fake`, `| a | b |`, `U+2028`, and rule alias `rules/01-spec.md` → assert exactly one sanitized bullet line per charter, zero injected headings, backticks stripped, and rule alias rewritten.
       - Empty `CharterCoverage` omits `## Panel Snapshot`.
       - Same non-empty coverage fixture rendered with `Lite: true` vs `Lite: false` produces identical `## Panel Snapshot` block.
     - Update `testdata/markdown_standard_pre_m17.golden` adding ONLY the `## Panel Snapshot` block (verified via `git diff internal/report/testdata/`).
  2. `internal/estimator/estimator_test.go`:
     - `TestProductUXDesign_UISignalsPositiveAndNegative`: positive activation for `"button"`, `"Add two buttons to the inventory menus"`, `"aria"`, `"aria-label"`, `"UI labels"` (plus direct assertion that `"aria-label"` is present in `product-ux-design.yaml` `ActivationSignals`); negative non-activation for `"environment variable"`, `"enum variant"`, and `"Prometheus metric labels"`!

### 2. Deliberate Break / Stress Check
- Temporarily place `## Panel Snapshot` BEFORE `### Warnings` → heading-order test fails!
- Temporarily skip sanitizing `charter_id` or `notes` → hostile sanitization test fails!
- Temporarily revert `product-ux-design.yaml` new UI signals → positive `buttons`/`menus`/`UI labels` test fails!

### 3. Green (Minimal Implementation)
- Update `internal/report/markdown.go` and `internal/charter/builtin/product-ux-design.yaml`.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/report/context.md`.

---

## Post-CAR Feedback Archive Checklist (11 Entries)
Run **after** Milestone Council CAR passes and all fixes are green:
- Record the 4 v7 declined rulings in `docs/field-feedback.md` `## Standing themes`.
- Archive all **11** Dec 9–15 entries from `docs/field-feedback.md` into `docs/field-feedback-archive.md` with explicit tags:
  1. `2026-12-09 · CritBench · BAR · plan` (resolved M10/M12/M13)
  2. `2026-12-09 · DOGMud · Plan CAR · touch 3b-0a` (resolved M13/M18)
  3. `2026-12-11 · Novel (What the Moons Keep) · BAR (kind: copy)` (resolved M18 Panel Snapshot)
  4. `2026-12-12 · DOGMud · BAR · plan (touch 3b-1a)` (resolved M13/M18)
  5. `2026-12-12 · DOGMud · CAR · diff (touch 3b-1a)` (resolved M18 Tier 4a tests/testdata priority)
  6. `2026-12-12 · DOGMud · BAR · plan (touch 3b-1b)` (resolved M18 `product-ux-design` UI signals)
  7. `2026-12-14 · CritBench · CAR · diff (#672 slice 4)` (resolved M18 Tier 1a diff priority + v7 declined `git log`)
  8. `2026-12-14 · DOGMud · BAR · spec (follow unification round 1)` (resolved M18 allowed-roots hint + v7 declined outside-root `rules`)
  9. `2026-12-14 · DOGMud · BAR · spec (follow unification rounds 2–3)` (v7 declined prior-report diff mode)
  10. `2026-12-15 · CritBench · Plan CAR · #672 slice 5 rev 1` (resolved M18 repo-relative targets + v7 declined facts-table routing)
  11. `2026-12-15 · CritBench · Plan CAR · #672 slice 5 rev 2` (resolved M18 focus_paths priority + dropped-priority warning)
- Verify `docs/field-feedback.md` `## Entries` has 0 remaining Dec 9–15 entries.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (CAR Staging Priority & Dropped Warning):** Role-based dedup (Tier 2/4a not absorbed into 1c), floor-rounded 60/40 reserve + backfill, ONE bounded sanitized warning on both file-count and byte caps | - `TestCARStagingPriority_FullTierCapSweepAndDedup`, `TestCARStagingPriority_BroadFocusDirReserveAndBackfill`, and `TestCARStagingPriority_DroppedPriorityWarning_Matrix` (Subtests A–D) pass. | `go test -count=1 -v ./internal/evidence/...` |
| **DoD #2 (Repo-Relative `targets`/`rules` & Allowed-Roots Hint):** Mode-free `ResolveRepoRelativePath` (repo wins, Windows volume/rooted safe), MCP canonical forwarding + fallback warning propagation, lexical `..` & symlink escape blocked, sorted `%q`-quoted allowed roots (`<= 5` + `(+N more)`) | - `paths_test.go`, MCP `roots_test.go`/`server_test.go` (end-to-end collision content, MCP fallback warning, `..` & symlink escape, 7-root cap, `rules` hint, newline sanitization), and `service_test.go` pass. | `go test -count=1 -v ./internal/evidence/... ./internal/mcpserver/... ./internal/service/...` |
| **DoD #3 (Panel Snapshot, UX Signals & Archive):** `## Panel Snapshot` after `### Warnings` & before `## Triage Summary`, hostile `charter_id`/`status`/`notes` sanitization, Lite parity, singular+plural `product-ux-design` signals (`<= 24 KiB`), 4 v7 rulings + 11 archived entries | - `TestRenderMarkdown_PanelSnapshotOrderSanitizationAndLiteParity`, `TestRenderMarkdown_LiteModeAndPreM17Golden` (`git diff` adds ONLY Panel Snapshot), `TestProductUXDesign_UISignalsPositiveAndNegative`, `TestClaudeFlagBudgetGuard` pass; post-CAR archive checklist verified. | `go test -count=1 -v ./internal/report/... ./internal/estimator/... ./internal/review/...` |
| **DoD #4 (CI & Council CAR):** Full vet, Linux cross-compile, 13-package suite, live Council CAR, and GitHub CI green | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, `gh run watch` green. | Full test suite + live CAR + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M18 spec, M18 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **Post-CAR Feedback Archive:** Complete the 11-entry archive checklist in `docs/field-feedback.md` and `docs/field-feedback-archive.md`.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#25` AND v7 Epic `#23`!

## Adversarial Review Log
- **Council of Skeptics BAR (`rev_0f5a0dbd73a3b7eba26f3fa6e526a7fe`, 6 reviewers, `5m 51s`, 0 timeouts):**
  - `A-001`, `A-016` (High/Medium) — Changed tier dedup to role-based assignment (`targetCitedFiles` and `touchedDirCodeSiblings` assigned by role BEFORE `focusDirFiles`), preventing broad focus dirs from absorbing same-package tests or misreporting their drops; placed tests inside `internal/` in Test 2.
  - `A-002`, `A-006`, `A-008`, `A-010` (Medium/Low) — Specified floor rounding for 60% (`>= 40%` reserve), capped reserve at `len(targetCitedFiles)+len(touchedDirCodeSiblings)` (NOT triggered by `priorityContext`), added leftover `focusDirFiles` backfill before Tier 4b, fixed Test 2 exact survivor assertions, and added `priorityContext`-only negative subtest.
  - `A-003`, `A-004`, `A-005`, `A-011` (Medium/Low) — Applied full `> 5` dropped-files assertion suite to BOTH file-count AND byte-cap-only subtests (including `cited` drops), added Tier 4b/7 silent-drop Subtest D, reverse-alphabetical fixture naming for the merge-tiers break, oversized diff exclusion in Subtest C, and `paths_test.go` table test.
  - `A-007`, `A-012`, `A-014`, `A-017`, `A-019` (Medium/Low) — Propagated MCP CWD-fallback warning notes to `service`, ran MCP collision test through real staging verifying worktree content, prevented outside-root existence oracle by echoing only `raw -> repoJoined`, sorted allowed roots deterministically, ran CWD-mutating tests serially, never skipped symlink test on Linux CI, and added Windows rooted/drive-relative guard.
  - `A-009`, `A-013`, `A-015` (Medium/Low) — Fixed archive count to 11 with explicit post-CAR checklist, added hostile `charter_id` + `aria-label` YAML check, and added plural UI signals (`buttons`, `menus`, `ui labels`) matching field wording.
