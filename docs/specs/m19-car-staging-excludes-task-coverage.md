# M19 Spec: CAR Cited-File Staging Priority, `exclude_globs`, & Stage 2 Task Question Coverage

- **Epic:** #26 (v8: Field Feedback Reliability & Staging Overhaul)
- **Issue:** #27
- **Status:** Revised after BAR (`docs/specs/skeptics-reviews/m19-spec-bar.md`) — ready for owner approval

---

## 1. Why We Are Doing This

Between Dec 16–21, 44 real-world review runs across DOGMud, CritBench, and Floodv2 were logged in `docs/field-feedback.md`. Three failure modes accounted for the vast majority of CAR review friction:

1. **CAR staging starvation (~30+ of 44 entries):** Both the `500`-file cap (DOGMud) and `16 MiB` byte cap (CritBench) repeatedly dropped files explicitly named in plans, `rules`, `task`, diff headers (`--- a/<path>`), and facts tables — forcing reviewers to downgrade concrete defects to "unverified because not staged". Code inspection revealed four root causes:
   - `collectTargetCitations` (`internal/evidence/stage.go:85`) is disabled whenever `diff != ""` and never scans `rules` or `meta/task.md`, so code CAR runs passing a plan/spec via `--rules` or file paths in `task` extract zero citations.
   - `initialFocusDir` runs *before* `targetCitedFiles` (`internal/evidence/stage.go:799–803`) and reserves only file-count slots (never bytes), allowing large `focus_paths` directories to exhaust the `16 MiB` byte cap before cited files are staged.
   - `extractCitedRepoPaths` omits `|` from token separators (breaking tight Markdown table cells like `|internal/hooks/loot.go|`), does not strip `a/` / `b/` unified diff header prefixes, and skips root-level filenames without `/` (e.g., `webclient-pure.html`, `Makefile`).
2. **Fixture-bloated diffs exceeding the 4 MiB diff cap (CritBench):** `safeGitRunner.Diff` (`internal/evidence/git.go:775`) only excludes secret globs, not `ExtraExcludeGlobs`, and callers have no CLI/MCP flag to exclude generated or recaptured fixture paths from a single review call without a throwaway commit.
3. **Unanswered `task` questions (~8+ entries across CritBench and DOGMud):** Reviewers routinely skip numbered verification questions in `meta/task.md`, leaving Stage 4 to report them after the fact in `Unanswered Task Questions` without any Stage 2 accountability directive or mixed-outcome reporting channel.

---

## 2. Goals & Non-Goals

### Goals
1. **Strict Tiered CAR Staging Priority (Files + Bytes):** Ensure explicitly cited exact files from `meta/task.md`, `targets`, and `rules` (in all CAR modes, with or without `--diff`) stage ahead of `focus_paths` directory walks and general repo neighbors, with code-vs-asset separation and explicit file-count + byte-budget reserves.
2. **Complete Citation Extraction:** Extract repo-relative paths from Markdown tables (`|`), unified diff headers (`a/` / `b/` stripped before classification), backticks/prose, and root-level repo filenames (including extensionless build/config files like `Makefile`, `Dockerfile`, `Justfile`, `CODEOWNERS`), matched strictly against discovered repo files.
3. **Transparent Dropped-Citation & Truncation Reporting:** Ensure `formatDroppedPriorityWarning` (rendered under `### Warnings` in reports) clearly identifies any dropped cited files, and emit a manifest warning if raw citation extraction hits `maxRawCitedTokens`.
4. **Per-Call `exclude_globs` (CLI + MCP + Git Diff + Staging):** Expose repeatable `--exclude-glob` (CLI: `review`, `estimate`, `stage`) and `exclude_globs` (MCP: `skeptics_review`, `skeptics_start_review`, `skeptics_estimate`), unified with existing `ExtraExcludeGlobs` config plumbing under one portable glob contract applied consistently to CAR repo staging and `safeGitRunner.Diff`, with transparent warnings when diff exclusions are active or reduce a non-empty diff to empty.
5. **Mandatory Stage 2 `task` Question Coverage (Including Mixed-Outcome Runs):** Add a concise Stage 2 prompt directive for all non-copy charters whenever `meta/task.md` is present, paired with an optional, backward-compatible `task_question_checks` array on Stage 2 output consumed by Stage 4 so reviewers can report verified-clean or blocked-unstaged task questions even when `findings` is non-empty.

### Non-Goals (Explicit Owner Rulings)
- **No dynamic "Stage 4.5" re-staging or extra follow-up reviewer round:** Frozen Stage 1 read-only boundaries remain intact.
- **No pre-Stage-3 LLM deduplication pass.**
- **No `agy` timeout scaling, Stage 4 degraded fallback, or lean MCP inline responses:** Tracked separately in M20 (#28).
- **No AST/import-graph parser:** Deterministic citation extraction + tiered staging remains language-agnostic.
- **Primary `targets` and explicit `--rules` files are NEVER excluded from `targets/` or `rules/` staging by `exclude_globs`** (preserving existing `ExtraExcludeGlobs` staging invariant).

---

## 3. Prior-Art Unification Audit

- **Staging & Citations:** Reuse existing `stager`, `recordTargetCitations`, `extractCitedRepoPaths`, `normalizeOrderingKey`, `isValidCitedFileExt`, code-vs-asset classification, and `formatDroppedPriorityWarning` in `internal/evidence/stage.go` — no parallel path scanner or second staging loop.
- **Exclude Globs:** Reuse existing `StageRequest.ExtraExcludeGlobs`, `matchExtraExcludeGlobs` (`internal/evidence/gitignore.go`), and `secretGitPathspecExcludes` (`internal/evidence/secrets.go`) — unify config/repo `extra_exclude_globs` and per-call `exclude_globs` through a single shared validator before passing to `Stage()` and `git.Diff()`.
- **Task Question Prompts & Schema:** Extend `BuildStage2SystemPrompt`, `Stage2Output` / `Stage2Schema`, Stage 2→4 prompt serialization, and `stage4UnansweredTaskQuestionsRule` in `internal/review/` with one optional (`omitempty`) field — zero breaking changes for existing callers or mock fixtures.

---

## 4. Detailed Design (Outline Only)

### 4.1 CAR Citation Extraction & Tiered Staging (`internal/evidence`)
1. **Broaden citation collection to all CAR runs + `task` + `targets` + `rules`:**
   - Enable `collectTargetCitations` for **all** `ModeCAR` runs (`req.Mode == ModeCAR`), regardless of whether `diffSpec` is empty or non-empty.
   - Scan in deterministic priority order: **`meta/task.md` → `targets` → `rules`** so explicit task questions and primary targets are never starved by large rulebooks under `maxRawCitedTokens`.
   - If `s.citedHitRawCap` triggers during extraction, append a concise warning to `s.manifest.Warnings` so cap exhaustion is never silent.
   - Keep BAR mode (`ModeBAR`) unchanged (`collectTargetCitations = false`).
2. **Fix `extractCitedRepoPaths` parsing gaps & unify exact-key lookup:**
   - Add `|` to `isCitationTokenSep` so tight Markdown table cells (`|path/to/file.go|`) tokenize cleanly.
   - **Order of operations:** Strip a single leading `a/` or `b/` unified-diff prefix *before* root-file vs. multi-segment classification (recording both the raw normalized path and the `a/`/`b/`-stripped path as candidates, bounded by `maxRawCitedTokens`). That ensures both `--- a/internal/foo.go` and `--- a/webclient-pure.html` resolve cleanly.
   - **Unified exact-key lookup (`citedFileKeys`):** Allow root-level filenames (no `/` in normalized token) when they either pass `isValidCitedFileExt` OR match a small allowlist of standard extensionless build/config basenames (`Makefile`, `Dockerfile`, `Justfile`, `CODEOWNERS`, `Procfile`, `Jenkinsfile`, `Brewfile`, `Vagrantfile`). Because `citedFileKeys` is intersected by exact `relSlash` against discovered repo files, a root-level token only matches a root-level repo file (never nested paths or prose words).
   - Keep exact cited files (`citedExactFiles`, matched via `citedFileKeys`) distinct from directory citations (`citedDirFiles`, matched via `citedDirKeys`).
3. **Deterministic CAR staging tier order with file-count + byte-budget reserves:**
   - Reuse existing code-vs-asset classification (`isAssetOrFixture` / `touchedDirCodeSiblings` vs `touchedDirAssetSiblings`) for `focusDirFiles` and `citedDirFiles` so non-code assets never starve source/test files.
   - Strict staging order:
     1. **Tier 1a:** `diffFiles` (files changed in git diff)
     2. **Tier 1b:** `focusExactFiles` (exact files named in `focus_paths`)
     3. **Tier 2a:** `citedExactFiles` (exact repo files cited in `task`, `targets`, or `rules`)
     4. **Tier 3:** `priorityContext` (`context.md` in touched/focus/cited directories)
     5. **Tier 4a:** `touchedDirCodeSiblings` (code/test siblings in diff-touched directories)
     6. **Tier 4b:** `citedDirCodeFiles` (code/test files under multi-segment directories cited in `task`/`targets`/`rules`) — gated by an explicit **60/40 split** ONLY when `focusDirCodeFiles` is also non-empty (`citedDirCodeFiles` may consume up to **60%** of remaining file slots AND up to **60%** of remaining byte budget, reserving at least **40%** of remaining slots and bytes for `focusDirCodeFiles`). If a single file exceeds the remaining tier byte reserve (while still under `MaxTotalStagedBytes`), skip that file and defer it to backfill rather than aborting the entire staging pass.
     7. **Tier 4c:** `focusDirCodeFiles` (code/test files under directory entries in `focus_paths`)
     8. **Tier 4d (Backfill):** leftover `citedDirCodeFiles`, then leftover `focusDirCodeFiles`
     9. **Remaining tiers (assets & general repo):** `touchedDirAssetSiblings` → `citedDirAssetFiles` → `focusDirAssetFiles` → `otherContext` → `otherSourceFiles` → `otherDocFiles`.
4. **Dropped-priority warnings:**
   - Feed `citedExactFiles` followed by `citedDirCodeFiles` + `citedDirAssetFiles` into the `cited` bucket of `formatDroppedPriorityWarning` (exact cited files listed first so they are never truncated behind directory citations). `manifest.Warnings` is already surfaced in report `### Warnings` and MCP summaries.

### 4.2 Per-Call `exclude_globs` & Git Diff Filtering (`internal/evidence`, `internal/config`, `internal/service`, `internal/cli`, `internal/mcpserver`)
1. **Single canonical portable glob contract & validation:**
   - Validate **every** glob from BOTH config/repo `extra_exclude_globs` AND per-call `exclude_globs` through one shared validator (`ValidateExcludeGlobs`), enforcing a post-merge cap of **64** patterns.
   - Reject: empty/whitespace-only patterns, NUL/control bytes, leading `-` or `:` (git pathspec magic injection), leading `/` (git outside-repo error), `..` path traversal, Windows `\` backslashes, `{...}` brace alternation (unsupported by Git wildmatch), patterns > 256 bytes, and invalid `doublestar` syntax.
   - Normalize trailing `dir/` to `dir/**` so `doublestar` and Git `:(exclude,glob)` match identically.
   - Normalize bare filename globs (no `/` in pattern, e.g. `*.snap.json`) to match at any depth (`**/<pat>` for Git pathspecs, matching `matchExtraExcludeGlobs` semantics).
   - **BAR-mode rule (finalized):** Validate syntax on per-call `exclude_globs` everywhere; reject non-empty **per-call** `exclude_globs` in ALL `ModeBAR` runs (regardless of repo presence) with `ErrValidation`. Inherited config/repo `extra_exclude_globs` are ignored in `ModeBAR` so existing user/repo configs never break BAR runs.
2. **Apply to `safeGitRunner.Diff` (`internal/evidence/git.go`) with transparency:**
   - Pass validated merged `ExtraExcludeGlobs` into `git.Diff(...)` and append `:(exclude,glob)<normalized-pattern>` pathspec arguments strictly after `-- .` alongside `secretGitPathspecExcludes()`.
   - **Target/rule non-exclusion invariant:** Explicit `targets` and `--rules` files are ALWAYS staged in full into `targets/` and `rules/` regardless of `exclude_globs`. In `git.Diff`, `exclude_globs` filters diff hunks (so excluded fixture diffs do not blow the `4 MiB` diff cap); if any per-call `exclude_globs` is active on a diff run, record the active exclusion patterns in `manifest.Warnings`, and if `exclude_globs` reduces a non-empty raw diff (checked via `git diff --name-only` without user excludes when filtered diff is empty) to an empty diff, emit an explicit warning in `manifest.Warnings` so silent empty diffs never go unnoticed.
3. **CLI & MCP surface:**
   - CLI (`review`, `estimate`, `stage`): repeatable `--exclude-glob <pattern>` flag.
   - MCP (`skeptics_review`, `skeptics_start_review`, `skeptics_estimate`): optional `exclude_globs: []string` input field.
   - `service.ReviewRequest` / `service.EstimateRequest`: `ExcludeGlobs []string` validated and merged with config/repo `ExtraExcludeGlobs` into `StageRequest.ExtraExcludeGlobs`.

### 4.3 Mandatory Stage 2 `task` Question Coverage (`internal/review`)
1. **Optional backward-compatible Stage 2 field (`task_question_checks`):**
   - Add optional `TaskQuestionChecks []TaskQuestionCheck` (`json:"task_question_checks,omitempty"`) to `Stage2Output` and `Stage2Schema` (NOT in `required`; max 20 items, each `{question, status, note}` where `status` ∈ `{"defect_found", "verified_clean", "blocked_unstaged"}`, single-line sanitized).
   - This cleanly supports mixed-outcome reviews (a reviewer reports 1+ defects in `findings` while also recording verified-clean or blocked-unstaged checks for other `meta/task.md` questions without abusing `no_findings_rationale` or polluting finding evidence).
2. **Uniform Stage 2 prompt directive (no hardcoded charter allowlist):**
   - Define `stage2TaskQuestionsRule` in `internal/review/prompts.go` and include it in `BuildStage2SystemPrompt` for **all non-copy charters** (`targetKind != TargetCopy`) so specialist, custom, and targeted panels all participate.
   - Directive instructs reviewers: when `meta/task.md` contains explicit or numbered verification questions relevant to your charter, examine each one and record its outcome in `task_question_checks` (`defect_found`, `verified_clean`, or `blocked_unstaged` with concrete file/line or unstaged-path note; omit `task_question_checks` when `meta/task.md` has no explicit questions or none apply to your charter).
3. **Stage 4 consumption:**
   - Forward Stage 2 `task_question_checks` (anonymized by charter/slot) into Stage 4's input payload and update `stage4UnansweredTaskQuestionsRule` so Stage 4 treats questions marked `defect_found` or `verified_clean` as answered, and lists only truly unexamined or `blocked_unstaged` questions in `coverage_audit.unanswered_task_questions`.

---

## 5. Security & Trust-Boundary Invariants
- **Git pathspec injection guard:** Every `exclude_glob` (both config/repo and per-call) passes `ValidateExcludeGlobs` before reaching `git diff`, rejecting leading `-`, `:`, `/`, `\`, `..`, `{...}`, NUL/control bytes, and placing pathspecs strictly after `-- .` alongside `secretGitPathspecExcludes()`.
- **Citation containment:** Extracted citation paths from `task`, `targets`, and `rules` are NEVER opened directly from the filesystem; they are ONLY used as exact/dir lookup keys intersected with the already-discovered, containment-checked, gitignored, secret-filtered repo file list.
- **BAR isolation preserved:** `collectTargetCitations` remains `false` in `ModeBAR`; non-empty per-call `exclude_globs` is rejected in `ModeBAR` with `ErrValidation`, while inherited config `extra_exclude_globs` is safely ignored in `ModeBAR`.

---

## 6. Acceptance Criteria
1. **Cited files beat `focus_paths` dirs & byte caps:** In a CAR repo where `focus_paths` points to a directory exceeding `500` files OR `16 MiB`, exact files cited in `meta/task.md`, `targets`, OR `rules` (including tight Markdown `|path|` tables, `--- a/path` and `--- a/<root-file>` diff headers, root-level files like `webclient-pure.html`, and extensionless root files like `Makefile`) are staged in full ahead of `focusDir` and general repo walk.
2. **Code CAR with `--diff` + `--rules plan.md` + `task`:** Files cited in `task` and `plan.md` (passed via `--rules`) are extracted in `task → targets → rules` order and staged in Tier 2a; hitting `maxRawCitedTokens` emits a manifest warning.
3. **Dropped citations warned:** When caps still drop a cited file, `manifest.Warnings` reports it under the `cited` tier with exact cited files listed first.
4. **`exclude_globs` end-to-end (CLI, MCP, Diff, Staging, Non-Goal 5, BAR):**
   - A repo with a > 4 MiB diff in `fixtures/*.json` succeeds when `--exclude-glob 'fixtures/*.json'` (or bare `'*.snap.json'` or trailing `'fixtures/'`) is passed via CLI (`review`, `estimate`, `stage`) or MCP (`skeptics_review`, `skeptics_start_review`, `skeptics_estimate`), and fails without it.
   - Matching paths are excluded from both `git.Diff` and CAR repo staging, while explicit primary `targets` and `--rules` files matching `exclude_globs` are STILL staged in full (Non-Goal 5).
   - Active diff exclusions and exclusion-induced empty diffs emit clear `manifest.Warnings`.
   - Invalid/malicious globs (from either per-call OR config `extra_exclude_globs`: `--output=/tmp/x`, `:(top)foo`, `/abs`, `a\b`, `*.{a,b}`, `../secret`) fail fast with `ErrValidation`.
   - Non-empty per-call `exclude_globs` in `ModeBAR` fails with `ErrValidation`, while inherited config `extra_exclude_globs` in `ModeBAR` is ignored.
5. **Stage 2/4 mixed-outcome `task` question coverage:** `BuildStage2SystemPrompt` includes `stage2TaskQuestionsRule` for all non-copy charters (within prompt size guards), `Stage2Schema` accepts both omitted and populated `task_question_checks` alongside non-empty `findings`, Stage 4 receives those checks, and `go vet ./...` + `go test -race ./...` pass.
