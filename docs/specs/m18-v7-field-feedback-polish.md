# Spec: M18 — v7 Field-Feedback Fixes & Archive

- **Epic / Issue:** `#23` / `#25`
- **Status:** `Approved`
- **Scope:** Resolve the 5 high-signal Dec 9–15 field-feedback friction points (CAR staging priority & dropped-priority warnings, unified repo-relative `targets` & `rules` resolution, Markdown `Panel Snapshot`, actionable `ErrTrustBoundary` allowed roots, and `product-ux-design` UI signals) and archive all 11 mapped Dec 9–15 entries + record v7 declined rulings in `docs/field-feedback.md`.

## 1. Problem & Goal
Real-world Dec 9–15 dogfooding across CritBench, DOGMud, and novel copy reviews surfaced 5 concrete, recurring friction points:
1. **CAR staging cap dropping diff files, `focus_paths`, and same-package test helpers** (CritBench Dec 14, DOGMud Dec 12, CritBench Dec 15 rev 2): Mixing diff files with broad `focus_paths` directories in one alphabetical tier and mixing `_datafiles` templates with same-package `*_test.go` / `testdata/` caused `MaxStagedFiles` (500) and `MaxTotalStagedBytes` (16 MiB) to drop central diff files (`candidates/lower.rs`), `focus_paths` files, and test helpers silently.
2. **Relative `targets` (and `rules`) rejected even when `repo` is set** (CritBench Dec 15 rev 1): Passing `repo: "/path/to/worktree"` with relative `targets: ["docs/plans/foo.md"]` or `rules: ["docs/rulings.md"]` failed with `path does not exist` because relative paths were resolved only against server CWD instead of `repo`.
3. **No quick gestalt summary on large reports** (Novel Dec 11): A 49-item Markdown report jumped straight from `Run Metadata` into a 49-row table with no per-charter headline snapshot.
4. **`ErrTrustBoundary` omitted allowed `--root` paths** (DOGMud Dec 14): When a `rules` or `targets` path fell outside `--root`, the error didn't tell the caller which roots were allowed or what resolved path was checked.
5. **`product-ux-design` missed plans adding player-visible UI labels** (DOGMud Dec 12): Plans adding buttons, menus, or UI labels didn't match existing UX activation signals.

## 2. Non-Goals & Scope Boundaries
- **Declined v7 rulings (recorded in `docs/field-feedback.md` Standing themes):**
  1. Do NOT allow `rules` outside `--root` (preserves `--root` containment; addressed via actionable allowed-roots error hint).
  2. Do NOT give CAR read access to `git log <diff range>` (keeps untrusted git commit history out of the staging boundary; pass rulings via `rules` or `task`).
  3. Do NOT add a prior-report diff / "changes since last round" mode (heavy state/UX complexity; binding rulings in `task` already prevent re-arguing).
  4. Do NOT add task-prose-driven facts-table reviewer routing (brittle prose parsing; `Unanswered Task Questions` surfaces gaps honestly).
- **No `schema_version` bump:** Final report JSON and Markdown remain `schema_version: 1` (zero extra LLM calls for `Panel Snapshot`).
- **Security boundaries strictly preserved:** When `--root` is active, repo-relative target/rule resolution ALWAYS passes the joined path through `RootAllowlist.ResolveAndCheck` (blocking both lexical `..` traversal AND symlink escapes outside `--root`, and forwarding ONLY canonical absolute paths to `service`).

## 3. Verified Codebase Facts
- `internal/evidence/stage.go`: `stageSurroundingRepo` currently stages 7 tiers (`diffAndFocusFiles`, `targetCitedFiles`, `priorityContext`, `touchedDirSourceSiblings`, `otherContext`, `otherSourceFiles`, `otherDocFiles`). On `errSurroundingCapReached`, it returns `nil` without warning if any diff, `focus_paths`, cited, or touched-dir test file remained unstaged. `touchedDirSourceSiblings` only checks exact `effectiveTouchedDirs[dir]` (excluding `<touchedDir>/testdata/...` and mixing non-code templates with code/tests).
- `internal/mcpserver/server.go` (`resolveAndCheckStagePaths`, lines 613–676) & `internal/mcpserver/roots.go` (`RootAllowlist`): Resolves `repo`, `targets`, and `rules` via `s.allowlist.ResolveAndCheck(p)` (which calls `filepath.Abs` against server CWD) and formats trust-boundary errors via `secerr.FormatTrustBoundaryViolations` with a static hint string.
- `internal/service/bootstrap.go`: Passes `sp.targets` and `sp.rules` directly to `evidence.Stage` and `estimator.ClassifyInputsWithKind` without resolving repo-relative paths against `repoRoot`.
- `internal/report/markdown.go`: Renders `## Run Metadata` followed by its `### Warnings` subsection, then `## Unanswered Task Questions`, `## Triage Summary`, and `### Charter Coverage` at the bottom from `norm.Adjudication.CoverageAudit.CharterCoverage`.
- `internal/estimator/signals.go`: `compileSmartSignalRegex` uses `\b` word-boundary regexes (so `"aria"` does NOT match `"variable"` or `"variant"`).
- `internal/charter/builtin/product-ux-design.yaml`: Currently lists 17 activation signals.

## 4. Prior-Art Unification Audit
- **Reuse `stageSurroundingRepo` tier loop & existing source-file predicate:** Refine the existing tier list in `internal/evidence/stage.go` and reuse `!isRepoDocPath` + code-extension check for Tier 4a vs 4b; reuse `Manifest.Warnings` for bounded dropped-priority reporting.
- **One mode-free `ResolveRepoRelativePath` helper:** Used uniformly for BOTH `targets` and `rules` across `mcpserver` and `service`, with `mcpserver` forwarding ONLY canonical absolute paths returned by `ResolveAndCheck` (zero check-vs-use divergence).
- **Reuse `CoverageAudit.CharterCoverage` & `SanitizeSingleLineRunes`:** Render `## Panel Snapshot` directly from existing Stage 4 `CharterCoverage` entries with shared single-line sanitization (zero extra LLM calls, zero schema change).

## 5. Design Outline

### 5.1 CAR Staging Priority & Dropped-Priority Warnings (`internal/evidence/stage.go`)
- Refine `stageSurroundingRepo` tiers in strict, deduplicated priority order (every file placed in at most ONE tier):
  1. **Tier 1a (`diffFiles`):** Every file touched by the diff (`s.touchedFiles`), sorted lexicographically (never starved by a broad `focus_paths` directory!).
  2. **Tier 1b (`focusExactFiles`):** Exact-file `focus_paths` matches (not in `diffFiles`), sorted lexicographically.
  3. **Tier 1c (`focusDirFiles`):** Directory-prefix `focus_paths` matches (excluding files already assigned by role to `diffFiles`, `focusExactFiles`, `targetCitedFiles`, or `touchedDirCodeSiblings` — so same-package tests & cited files inside a broad focus dir are NEVER absorbed into Tier 1c!). When `targetCitedFiles` or `touchedDirCodeSiblings` are non-empty, reserve `min(remaining - floor(0.6 * remaining), len(targetCitedFiles) + len(touchedDirCodeSiblings))` file slots (floor rounding for 60% so reserve is always `>= 40%`, file-count reserve) AND run a backfill pass of any leftover `focusDirFiles` right after Tier 4a and BEFORE Tier 4b (`touchedDirAssetSiblings`) so Tiers 4b–7 never stage ahead of focused files!
  4. **Tier 2 (`targetCitedFiles`):** Existing target-cited file & directory expansions.
  5. **Tier 3 (`priorityContext`):** `context.md` in `contextPriorityDirs`.
  6. **Tier 4a (`touchedDirCodeSiblings`):** Code/test files in `effectiveTouchedDirs` AND all files inside `<dir>/testdata/...` (including nested subdirectories `testdata/sub/...`) for any `dir` in `effectiveTouchedDirs` (so `*_test.go`, helpers, and `testdata/` fixtures ALWAYS stage before non-code assets!).
  7. **Tier 4b (`touchedDirAssetSiblings`):** Non-code assets in `effectiveTouchedDirs` (e.g., `_datafiles/` templates, `.txt`, `.yaml`, `.json` data files) AFTER same-package code & tests.
  8. **Tier 5 (`otherContext`), Tier 6 (`otherSourceFiles`), Tier 7 (`otherDocFiles`):** Unchanged.
- **Explicit dropped-priority warning (computed AFTER the tier loop regardless of exit cause — file-count cap OR byte cap!):**
  - Track every file staged vs excluded as unstageable (deleted/missing, binary, exceeds `MaxFileBytes`, containment denied).
  - Any remaining unstaged (non-excluded) file across `diffFiles`, `focusExactFiles`, `focusDirFiles`, `targetCitedFiles`, and `touchedDirCodeSiblings` is counted per tier.
  - If any were dropped by staging caps, append **ONE** bounded `Manifest.Warnings` entry listing per-tier counts, up to **5** `strconv.Quote`-sanitized paths prioritized **diff first → focus_exact → focus_dir → cited → touched_tests** + `(+M more)`, plus a short actionable hint (`"narrow focus_paths or split the diff"`).

### 5.2 Unified Repo-Relative `targets` & `rules` Resolution (`internal/evidence` or `internal/service`, `internal/mcpserver`)
- Add ONE mode-free helper `ResolveRepoRelativePath(repoRoot, rawPath string) (resolved string, usedCWDFallback bool)`:
  - If `repoRoot == ""` or `rawPath == ""` or `filepath.IsAbs(rawPath)`: return `(rawPath, false)`.
  - Compute `repoJoined := filepath.Join(repoRoot, rawPath)`.
  - If `repoJoined` exists (`os.Lstat(repoJoined) == nil`): return `(repoJoined, false)` — **repo/worktree ALWAYS wins in BOTH CLI and MCP when both exist!**
  - Otherwise, if `rawPath` exists relative to CWD (`os.Lstat(rawPath) == nil`): return `(rawPath, true)` (fallback for CLI/MCP callers passing a CWD-relative path not in `repo`; when fallback triggers, emit a `Manifest.Warnings` note naming the CWD fallback!).
  - Otherwise (neither exists): return `(repoJoined, false)` so missing-path errors clearly show the repo-joined path!
- Apply `ResolveRepoRelativePath` uniformly to **BOTH `targets` AND `rules`** when `repo` is set:
  - In `mcpserver` (`resolveAndCheckStagePaths`): resolve `repo` first, apply `ResolveRepoRelativePath(resolvedRepo, p)` to each `target` and `rule`, then run `s.allowlist.ResolveAndCheck(...)` on the resolved path (blocking lexical `..` traversal AND symlink escapes outside `--root`!) and forward **ONLY** the canonical absolute paths to `service` (eliminating any check-vs-use gap!).
  - In `service` (`prepareReviewPanel` / `bootstrap.go`): apply the same `ResolveRepoRelativePath(effectiveRepoRoot, p)` to relative `targets` and `rules` before Phase A classification and staging (no-op for canonical absolute paths already resolved by `mcpserver`).
  - Document in `docs/mcp.md` that relative `targets` and `rules` resolve against `repo` when `repo` is set.

### 5.3 Markdown `Panel Snapshot` (`internal/report/markdown.go`)
- Render `## Panel Snapshot` **AFTER** `## Run Metadata` and its `### Warnings` subsection, and **BEFORE** `## Unanswered Task Questions` and `## Triage Summary`, whenever `len(norm.Adjudication.CoverageAudit.CharterCoverage) > 0`:
  ```markdown
  ## Panel Snapshot

  - **<sanitized_charter_id>** (`<sanitized_status>`): <sanitized_single_line_notes>
  ```
- Sanitize `charter_id`, `status` (also stripping backticks), and `notes` (after `RewriteRuleAliases`) through the shared `review.SanitizeSingleLineRunes(..., maxSingleLineDisplayRunes)` helper so `\r\n`, `U+2028`, or backticks in LLM output cannot corrupt Markdown structure.
- Update `internal/report/testdata/markdown_standard_pre_m17.golden` (diff adding ONLY the `## Panel Snapshot` block) and verify `Lite: true` vs `Lite: false` render identical `Panel Snapshot` output on the same coverage fixture.

### 5.4 Actionable `ErrTrustBoundary` Allowed Roots (`internal/mcpserver/roots.go`, `server.go`)
- Add deterministic sorted `(a *RootAllowlist) AllowedRootsHint() string` formatting up to **5** sanitized, `%q`-quoted canonical `--root` directories (+ `(+N more)` when > 5) with an audience-clear hint:
  - `"move or reference files inside an allowed --root directory (or ask the server operator to add the directory to --root); allowed roots: \"...\", \"...\""`
- In `resolveAndCheckStagePaths`, when a relative path fails `ResolveAndCheck`, include only `raw -> repoJoined` in the violation detail (never echoing whether a CWD-relative file outside `--root` existed) and pass `s.allowlist.AllowedRootsHint()` as the `hint` to `secerr.FormatTrustBoundaryViolations(...)`.

### 5.5 `product-ux-design` UI Signals & Mapped Feedback Archive (`internal/charter`, `docs/`)
- Add `aria`, `aria-label`, `button`, `buttons`, `menu`, `menus`, `ui label`, `ui labels` to `activation_signals` in `internal/charter/builtin/product-ux-design.yaml` (using word-boundary matching so `"variable"`/`"variant"`/`"metric labels"` do NOT match, verified `<= 24 KiB`).
- In `docs/field-feedback.md`:
  - Add `**Declined v7 rulings (intentional design boundaries):**` to `## Standing themes` documenting the 4 declined items from §2.
  - Archive all 9 mapped Dec 9–15 entries into `docs/field-feedback-archive.md` (explicitly tagging each entry with its M10–M18 fix or v7 declined ruling: Dec 9 CritBench, Dec 9 DOGMud, Dec 11 Novel, Dec 12 DOGMud BAR 3b-1a, Dec 12 DOGMud CAR 3b-1a, Dec 12 DOGMud BAR 3b-1b, Dec 14 CritBench CAR, Dec 14 DOGMud BAR round 1, Dec 14 DOGMud BAR rounds 2–3, Dec 15 CritBench Plan CAR rev 1 & rev 2 — all 11 entries present in `docs/field-feedback.md`), leaving `## Entries` clean for post-v7 feedback.

## 6. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Strict deduplicated CAR tier order: `diffFiles` > `focusExactFiles` > `focusDirFiles` (with 40% cap-share reserve for Tiers 2–4a) > `targetCitedFiles` > `priorityContext` > `touchedDirCodeSiblings` (incl. nested `testdata/...`) > `touchedDirAssetSiblings`.
  - ONE bounded `Manifest.Warnings` entry (diff paths first, `<= 5` `strconv.Quote`-sanitized paths + `(+M more)`, per-tier counts, actionable hint) whenever file-count OR byte caps drop any prioritized file.
  - Repo-relative `targets` AND `rules` resolve identically in CLI and MCP (repo wins on collision), with `--root` blocking both lexical `..` AND symlink escapes.
  - `ValidateCharterPromptBudget` passes all 19 built-ins (`<= 24 KiB`).
- **Tests:**
  - `internal/evidence/stage_test.go`:
    - Table-driven cap-sweep test placing one file per tier across all 8 tiers (including dedup of a file in both diff & focus, and nested `testdata/sub/x.json`), sweeping `MaxStagedFiles` across tier boundaries and asserting exact survivors.
    - Broad `focus_paths` dir (`> cap`) reserve test asserting both focus files AND same-package `*_test.go` survive.
    - Separate file-count cap AND byte-cap-only dropped-priority warning tests (> 5 dropped files across tiers 1a/1b/1c/4a) asserting: **exactly ONE** warning entry, diff paths listed first, `(+M more)` cap at 5, per-tier counts, quoted path sanitization (newline in filename), and zero warning when all fit or when a diff file is deleted/unstageable.
  - `internal/mcpserver/roots_test.go` & `server_test.go`:
    - Repo-relative `targets` AND `rules` under `--root` resolve cleanly inside the worktree; collision test (file exists in both CWD and worktree → worktree copy wins in both CLI and MCP, verified by staged content!); lexical `../../outside.md` AND real symlink-escape `<worktree>/docs/evil -> <outside>/secret.md` BOTH fail with `secerr.ErrTrustBoundary`; validated canonical absolute paths forwarded unchanged to service.
    - `ErrTrustBoundary` hint tests: `rules` violation includes `%q`-quoted allowed roots; 7-root test asserts exactly 5 roots + `(+2 more)`; newline-in-root sanitized to single line.
  - `internal/service/service_test.go`:
    - Service `Estimate` with `RepoRoot: "<worktree>"` and relative `Targets` + `Rules` (including CWD-vs-worktree collision asserting worktree content wins!).
  - `internal/report/report_test.go`:
    - Heading-order test: `## Run Metadata` < `### Warnings` < `## Panel Snapshot` < `## Unanswered Task Questions` < `## Triage Summary`.
    - Hostile sanitization fixture: notes containing `\r\n## Fake`, `| a | b |`, `U+2028`, and status containing backticks → exactly one sanitized bullet line per charter + rule alias rewritten.
    - Empty `CharterCoverage` omits `## Panel Snapshot`; `Lite: true` vs `Lite: false` render identical `## Panel Snapshot` on same coverage fixture.
  - `internal/estimator/estimator_test.go`:
    - Positive tests for `button`, `menu`, `aria`, `ui label` activating `product-ux-design`; negative tests confirming `"variable"`, `"variant"`, and `"Prometheus metric labels"` do NOT activate `product-ux-design`.

## 7. Definition of Done
- [ ] CAR staging enforces strict deduplicated tier ordering (`diffFiles` > `focusExactFiles` > `focusDirFiles` with 40% reserve > `targetCitedFiles` > `priorityContext` > `touchedDirCodeSiblings` incl. nested `testdata/` > `touchedDirAssetSiblings`) and emits ONE bounded, sanitized dropped-priority warning on both file-count and byte caps.
- [ ] Mode-free `ResolveRepoRelativePath` resolves relative `targets` & `rules` against `repo` identically in CLI and MCP (worktree wins on collision, canonical absolute paths forwarded under `--root`, lexical `..` and symlink escapes blocked).
- [ ] Markdown reports render sanitized `## Panel Snapshot` after `### Warnings` and before `## Unanswered Task Questions` / `## Triage Summary` (zero extra LLM calls).
- [ ] `ErrTrustBoundary` lists up to 5 `%q`-quoted allowed `--root` directories (+ `(+N more)`); `product-ux-design.yaml` includes `aria`, `aria-label`, `button`, `menu`, `ui label` (`<= 24 KiB`).
- [ ] `docs/field-feedback.md` records v7 declined rulings and all 11 mapped Dec 9–15 entries are archived in `docs/field-feedback-archive.md`.
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, and GitHub CI pass cleanly.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR `rev_aa363336a7d48ec9043b6c5d6f7d53ef`, 6 reviewers, `7m 13s`, 0 timeouts):**
  - `A-001`, `A-005`, `A-008`, `A-009`, `A-015`, `A-020` (High/Medium/Low) — Replaced CWD-first split with ONE mode-free `ResolveRepoRelativePath` (repo/worktree always wins on collision, CWD fallback only if missing in repo + warning) applied to BOTH `targets` and `rules`, forwarding canonical absolute paths from MCP to service, narrowing containment claim accurately to `--root`, and adding real symlink-escape + CWD/worktree collision tests.
  - `A-002`, `A-003`, `A-004`, `A-007`, `A-013`, `A-014`, `A-019` (Medium/Low) — Reserved 40% cap share for Tiers 2–4a against broad Tier 1c focus dirs, computed ONE bounded dropped-priority warning after the tier loop (covering file-count AND byte caps across Tiers 1a–4a, diff paths first, `<= 5` `strconv.Quote`-sanitized paths + `(+M more)` + hint, excluding unstageable files), and added full 8-tier cap-sweep + nested `testdata/` + byte-cap-only tests.
  - `A-010`, `A-006`, `A-021`, `A-023` (Medium/Low) — Moved `## Panel Snapshot` AFTER `### Warnings` (preserving `## Run Metadata → ### Warnings` hierarchy), sanitized `charter_id`/`status`/`notes` with hostile fixtures + heading-order + Lite parity assertions.
  - `A-011`, `A-012` (Low) — Quoted allowed roots with `%q`, capped at 5 + `(+N more)`, added raw→resolved path detail + audience-clear hint, and added 7-root / `rules` / newline-sanitization tests.
  - `A-017`, `A-018` (Medium/Low) — Replaced bare `label` with `ui label` + `aria-label` (keeping word-boundary `aria`, `button`, `menu`) with negative tests (`variable`, `variant`, `metric labels`), and explicitly mapped all 11 Dec 9–15 entries for archival.
