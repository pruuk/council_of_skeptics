# M19 Implementation Plan: CAR Cited-File Staging Priority, `exclude_globs`, & Stage 2 Task Question Coverage

- **Spec:** `docs/specs/m19-car-staging-excludes-task-coverage.md` (approved)
- **Epic:** #26 | **Issue:** #27
- **Status:** Revised after BAR (`docs/plans/skeptics-reviews/m19-plan-bar.md`) — ready for owner approval

---

## Stage Breakdown (3 Red/Green/Refactor Stages)

Each stage is self-contained, builds and passes `go vet ./...` + `go test -race ./...` independently, and pairs tests + guards before production code.

---

### Stage 1: CAR Citation Extraction & Byte-Aware Tiered Staging (`internal/evidence`)

#### Objective
Fix all four CAR staging starvation root causes so exact cited files from `meta/task.md`, `targets`, and `rules` (including Markdown tables, `a/`/`b/` diff headers, root-level files, extensionless build files, and cited doc files like `docs/rulings.md`) always stage ahead of `focus_paths` directory walks and general repo neighbors under both `MaxStagedFiles` (500) and `MaxTotalStagedBytes` (16 MiB).

#### Red (Tests First — `internal/evidence/stage_test.go`)
1. `TestExtractCitedRepoPaths_TablesDiffHeadersAndRootFiles`:
   - Tight Markdown table cells (`|internal/hooks/loot.go|`, `|webclient-pure.html|`).
   - Unified diff headers (`--- a/internal/foo.go`, `+++ b/webclient-pure.html`, `--- a/Makefile`) verifying `a/`/`b/` stripping runs *before* root-file vs multi-segment classification.
   - Extensionless root build files (`Makefile`, `Dockerfile`, `Justfile`, `CODEOWNERS`) accepted; ordinary prose words (`the`, `v1.0`, `e.g.`) rejected.
2. `TestStageCAR_TaskTargetsRulesCitationOrderAndDocFiles`:
   - Code CAR with `--diff` + `--rules docs/plan.md` + `Task` mentioning `internal/auth/session.go` and `docs/rulings.md`: verify `collectTargetCitations` runs even when `diff != ""`, extracts from `task → targets → rules`, and stages `docs/rulings.md` (exact cited doc file) in Tier 2a.
   - Verify `manifest.Warnings` emits a **single** raw-cap warning (no duplicates across multiple targets/rules) when `maxRawCitedTokens` is exhausted.
3. `TestStageBAR_CitationIsolationPreserved`:
   - Supply repo paths in `Task`, `Targets`, and `Rules` under `ModeBAR` and assert `collectTargetCitations` remains `false` and zero cited repo files are staged.
4. `TestStageCAR_CitedExactBeatsFocusDirUnderFileAndByteCaps`:
   - Repo with a `focus_paths` directory containing files that exceed `MaxStagedFiles` (small cap in test) AND a second subtest exceeding `MaxTotalStagedBytes` (small byte cap in test).
   - Verify `citedExactFiles` (from `task`, `targets`, and `rules`) stage in full BEFORE `focusDirCodeFiles`.
   - Verify symmetric 60/40 reserve between `citedDirCodeFiles` (<= 60% remaining slots & bytes, min 1 slot when `remainingSlots > 0`) and `focusDirCodeFiles` (<= 40% remaining slots & bytes), verifying both deferred slices backfill in Tier 4d (`deferredCited` then `deferredFocus`) and that an oversized file exceeding the tier byte reserve is skipped to backfill without aborting the tier.
   - Verify `citedDirAssetFiles` and `focusDirAssetFiles` defer below code siblings (`touchedDirCodeSiblings`, `citedDirCodeFiles`, `focusDirCodeFiles`).
   - Verify `formatDroppedPriorityWarning` lists dropped `citedExactFiles` before `citedDirFiles`.

#### Green (Implementation — `internal/evidence/stage.go`)
1. **Enable citations for all CAR runs + scan `task → targets → rules`:**
   - Change line 85 from `collectTargetCitations: req.Mode == ModeCAR && diffSpec == ""` to `collectTargetCitations: req.Mode == ModeCAR`.
   - When writing `meta/task.md` (in `Stage()`), call `s.recordTargetCitations([]byte(req.Task))` *before* staging `targets` and `rules`.
   - Call `s.recordTargetCitations(data)` when staging `rules` files as well (after `targets`).
   - Keep the single post-scan check at `stage.go:617` (`if s.citedHitRawCap || hitMatchedCap`) so exhausting `maxRawCitedTokens` across `task`/`targets`/`rules` emits **one** concise warning to `s.manifest.Warnings` (never duplicated per file).
2. **Fix `extractCitedRepoPaths`:**
   - Add `'|'` to `isCitationTokenSep`.
   - Strip a single leading `a/` or `b/` prefix (recording both raw and stripped forms when `a/` or `b/` is present) *before* checking `strings.Contains(norm, "/")`.
   - Allow root-level tokens (no `/`) in `citedFileKeys` when `isValidCitedFileExt(norm)` OR `isKnownExtensionlessRootFile(norm)` (`Makefile`, `Dockerfile`, `Justfile`, `CODEOWNERS`, `Procfile`, `Jenkinsfile`, `Brewfile`, `Vagrantfile`).
3. **Separate exact cited files from dir-cited files & allow exact cited docs:**
   - Track `citedExactSet` (from `s.citedFileKeys`, allowing exact cited docs like `docs/rulings.md`!) separately from `citedDirSet` (from `s.citedDirKeys`, keeping `!isRepoDocPath(relSlash)` so broad doc directories don't flood).
   - Split `citedDirSet` and `focusDirCandidateSet` into code (`isTouchedDirCodeOrTestFile`) vs asset buckets (`citedDirCodeFiles`, `citedDirAssetFiles`, `focusDirCodeFiles`, `focusDirAssetFiles`).
4. **Tier order & symmetric byte-aware 60/40 helper:**
   - Add a single helper `stageTierWithBudget(role string, files []string, maxSlots int, maxBytes int64) (deferred []string, err error)` that enforces both slot and byte caps symmetrically for Tier 4b (`citedDirCodeFiles`) and Tier 4c (`focusDirCodeFiles`) when both are non-empty:
     - Compute `remSlots := s.caps.MaxStagedFiles - len(s.manifest.StagedFiles)` and `remBytes := s.caps.MaxTotalStagedBytes - s.manifest.TotalBytes`.
     - Tier 4b cap: `citedSlots = max(1, (remSlots*60)/100)` (when `remSlots > 0`) and `citedBytes = (remBytes*60)/100` → returns `deferredCited`.
     - Tier 4c cap: `focusSlots = remSlots - citedSlots` (or remaining slots) and `focusBytes = remBytes - citedBytes` → returns `deferredFocus`.
     - Skip any single file exceeding the remaining tier byte budget into `deferred` (for Tier 4d backfill) without aborting the tier.
   - Execute exact spec order:
     1a (`diffFiles`) → 1b (`focusExactFiles`) → 2a (`citedExactFiles`) → 3 (`priorityContext`) → 4a (`touchedDirCodeSiblings`) → 4b (`citedDirCodeFiles`) → 4c (`focusDirCodeFiles`) → 4d (backfill `deferredCited`, then `deferredFocus`, skipping individual files that exceed remaining global bytes instead of aborting) → `touchedDirAssetSiblings` → `citedDirAssetFiles` → `focusDirAssetFiles` → `otherContext` → `otherSourceFiles` → `otherDocFiles`.
   - Pass `append(citedExactFiles, append(citedDirCodeFiles, citedDirAssetFiles...)...)` into `droppedPriorityTiers.cited`.

#### Deliberate Break / Stress Check
- Temporarily reverse Tier 2a and Tier 4c in `stage.go` and confirm `TestStageCAR_CitedExactBeatsFocusDirUnderFileAndByteCaps` turns red; restore and verify green.

---

### Stage 2: Per-Call `exclude_globs`, Portable Glob Validation, & Git Diff Filtering (`internal/evidence`, `internal/config`, `internal/service`, `internal/cli`, `internal/mcpserver`)

#### Objective
Expose `--exclude-glob` (CLI: `review`, `estimate`, `stage`) and `exclude_globs` (MCP: `skeptics_review`, `skeptics_start_review`, `skeptics_estimate`), unify validation for both config and per-call globs under one portable glob subset, apply validated exclusions to `safeGitRunner.Diff` (preventing 4 MiB fixture overflows), and emit transparent warnings for active exclusions and exclusion-induced empty diffs.

#### Red (Tests First)
1. `internal/evidence/gitignore_test.go` (or `stage_test.go`):
   - `TestValidateExcludeGlobs`: valid globs (`fixtures/*.json`, `*.snap.json`, `fixtures/` normalized to `fixtures/**`, `**/generated/*.go`); rejected globs (empty/whitespace, NUL/control bytes, leading `-`, leading `:`, leading `/`, `..`, Windows `\`, `{a,b}`, > 256 bytes, > 64 merged globs, invalid doublestar `[unclosed`).
   - `TestGitDiff_ExcludeGlobsAndEmptyDiffWarning`:
     - Repo with a > 4 MiB diff in `fixtures/big.json` + small change in `app.go`: fails without `ExtraExcludeGlobs`, succeeds with `fixtures/*.json`, `*.json`, or `fixtures/` — and `manifest.Warnings` notes active diff exclusions.
     - Repo where `exclude_globs` excludes ALL modified files: succeeds with explicit `manifest.Warnings` notice that diff exclusions reduced a non-empty diff to empty.
     - Non-Goal 5 test: explicit `--target fixtures/case.json` and `--rules docs/plan.md` matching `exclude_globs` are STILL staged in full in `targets/` and `rules/`.
2. `internal/config/config_test.go`:
   - Invalid `extra_exclude_globs` in user or repo config (e.g., `--output=/tmp/x`, `:(top)foo`, `*.{a,b}`) rejected with `ErrValidation`.
3. `internal/service/service_test.go`:
   - `TestServiceExcludeGlobsForwardingAndValidation`:
     - CAR `Review`, `Estimate`, and `Stage` merge config `ExtraExcludeGlobs` + per-call `ExcludeGlobs` (deduplicated, <= 64 post-merge) and forward to `evidence.Stage`.
     - BAR `Review`, `Estimate`, and `Stage` (both repo-present explicit `ModeBAR` and repo-absent `ModeBAR`) reject non-empty per-call `ExcludeGlobs` with `ErrValidation`, while ignoring valid inherited config `ExtraExcludeGlobs`.
4. `internal/cli/review_test.go` & `internal/mcpserver/server_test.go`:
   - CLI `--exclude-glob` forwarding on `review`, `estimate`, `stage`.
   - MCP `exclude_globs` forwarding on `skeptics_start_review`, `skeptics_review`, `skeptics_estimate` (plus job store preservation in `jobs.go`).

#### Green (Implementation)
1. **Shared validator & normalizer (`internal/evidence/gitignore.go`):**
   - Add `ValidateExcludeGlobs(globs []string) ([]string, error)` (max 64 patterns, max 256 bytes each; rejects empty/whitespace, NUL/control chars, leading `-` or `:` or `/`, `\`, `..`, `{` or `}`, invalid `doublestar.ValidatePattern`; trims trailing `/` to `/**`; deduplicates preserving order).
   - Add `MergeExcludeGlobs(configGlobs, callGlobs []string) ([]string, error)` that merges, deduplicates, and validates via `ValidateExcludeGlobs` (enforcing the 64-pattern cap post-merge).
   - Add `excludeGlobsToGitPathspecs(validated []string) []string`: for each validated pattern, if it has no `/` emit `:(exclude,glob)**/<pat>`, else emit `:(exclude,glob)<pat>`.
2. **Wire into `safeGitRunner.Diff` (`internal/evidence/git.go`) and `stager` (`internal/evidence/stage.go`):**
   - Update `safeGitRunner.Diff(ctx, repoRoot, spec string, maxBytes int64, extraExcludes []string) ([]byte, error)` to append `excludeGlobsToGitPathspecs(extraExcludes)` after `-- .` and `secretGitPathspecExcludes()`.
   - Add `HasDiffChanges(ctx, repoRoot, spec string) (bool, error)` using `git diff --quiet <spec> -- . <secretExcludes>` (zero stdout bytes — exit `0` = no changes, exit `1` = has changes, exit > `1` = error, eliminating any stdout-cap overflow on huge fixture-only diffs), called ONLY when `len(extraExcludes) > 0` and filtered `git.Diff` returned empty, emitting a deterministic `manifest.Warnings` notice when exclusions hide all changed files.
   - When `len(extraExcludes) > 0` and `diffSpec != ""`, emit a bounded `manifest.Warnings` note listing the active diff exclusion patterns.
   - Validate `req.ExtraExcludeGlobs` inside `Stage()` as defense-in-depth, and reject any non-empty `req.ExtraExcludeGlobs` in `ModeBAR` (service clears valid inherited config globs in `ModeBAR` before calling `Stage()`, so any glob reaching `Stage()` in `ModeBAR` is rejected cleanly).
3. **Wire into `config`, `service`, `cli`, `mcpserver`:**
   - Verified import graph (`go list`): `internal/evidence` does NOT import `internal/config`, so `internal/config/load.go` can call `evidence.ValidateExcludeGlobs` directly with zero import cycle. Validate `cfg.ExtraExcludeGlobs` **before** BAR-downgrade clearing (at line 444) so invalid config globs fail fast with `ErrValidation` everywhere.
   - `internal/service/{bootstrap,review,estimate,stage}.go`: add `ExcludeGlobs []string` to `ReviewRequest`, `EstimateRequest`, `StageRequest` (service), and `stageParams`; in `bootstrap.go` reject non-empty per-call `ExcludeGlobs` in ALL `ModeBAR` runs (explicit repo-present or repo-absent) with `ErrValidation`, clear valid inherited config `ExtraExcludeGlobs` for `ModeBAR`, and merge config + per-call globs via `evidence.MergeExcludeGlobs` in `ModeCAR`.
   - `internal/cli/{bootstrap,review,estimate,stage}.go`: add repeatable `--exclude-glob` flag to `stageFlags` and forward to service requests.
   - `internal/mcpserver/{server,jobs}.go`: add `ExcludeGlobs []string` (`json:"exclude_globs,omitempty"`) to review/estimate input structs, JSON schemas, and job runner.

#### Deliberate Break / Stress Check
- Pass `--exclude-glob ':(top)*.go'` and `--exclude-glob '--output=/tmp/pwn'` to `ValidateExcludeGlobs` and `service.Estimate` and confirm immediate `ErrValidation` before `git` is ever invoked.

---

### Stage 3: Stage 2/4 `task_question_checks` & Uniform Prompt Directive (`internal/review`)

#### Objective
Give all non-copy Stage 2 reviewers a clean, backward-compatible `task_question_checks` field and prompt directive so mixed-outcome reviews (findings + verified-clean / blocked-unstaged task questions) are reported accurately to Stage 4.

#### Red (Tests First — `internal/review/validate_test.go`, `prompts_test.go`, `orchestrator_test.go`)
1. `validate_test.go`:
   - `Stage2Schema` keeps `task_question_checks` optional (NOT in `required`), enforces `maxItems: 20`, enum `["defect_found", "verified_clean", "blocked_unstaged"]`, and non-empty `question`/`note`.
   - `ValidateStage2`: passes when `task_question_checks` is omitted; passes when populated alongside non-empty `findings` (mixed-outcome!); sanitizes multi-line `question`/`note` to single-line; rejects > 20 items, invalid status, or placeholder values (`n/a`, `none`).
2. `prompts_test.go`:
   - `BuildStage2SystemPrompt` includes `stage2TaskQuestionsRule` for ALL non-copy charters (core, specialist, and custom) and omits it for `charter.TargetCopy`.
   - Combined `len(BuildStage2SystemPrompt) + len(Stage2Schema())` remains strictly within `provider.MaxClaudeFlagBytes` and existing prompt size budgets.
   - `BuildStage4UserPrompt` serializes anonymized Stage 2 `task_question_checks` when present (and omits the section when none were emitted), and `BuildStage4SystemPrompt` instructs Stage 4 to treat `defect_found` / `verified_clean` checks as answered.
3. `orchestrator_test.go`:
   - End-to-end mock run with `Task` containing 2 numbered questions where Stage 2 returns 1 finding (for Q1) + `task_question_checks` marking Q1 `defect_found` and Q2 `verified_clean`, verifying Stage 4 receives both checks cleanly.

#### Green (Implementation — `internal/review/{types,schemas,validate,prompts,orchestrator}.go`)
*(Note: `internal/review/sectioned.go` is strictly `charter.TargetCopy`, where `stage2TaskQuestionsRule` is intentionally omitted per Spec 4.3, so `sectioned.go` requires no changes.)*
1. `internal/review/types.go`:
   - Add `TaskQuestionCheck` struct (`Question`, `Status`, `Note`) and `TaskQuestionChecks []TaskQuestionCheck` (`json:"task_question_checks,omitempty"`) on `Stage2Output` and `Stage4PromptInput` (anonymized by slot/charter, e.g. `AnonymizedTaskCheck` or grouped per reviewer).
2. `internal/review/schemas.go`:
   - Add optional `task_question_checks` property to `rawStage2Schema` (NOT in `required`, `maxItems: 20`, `additionalProperties: false`, `status` enum `["defect_found", "verified_clean", "blocked_unstaged"]`).
3. `internal/review/validate.go`:
   - Validate and single-line sanitize `out.TaskQuestionChecks` in `validateStage2Output` (enforcing `maxTaskQuestionChecks = 20`, valid status enum, non-blank/non-placeholder `question` and `note`).
4. `internal/review/prompts.go`:
   - Add `stage2TaskQuestionsRule` constant and emit it in `BuildStage2SystemPrompt` for all non-copy charters (`targetKind != charter.TargetCopy`).
   - Update `stage4UnansweredTaskQuestionsRule` to explain that Stage 2 `task_question_checks` with `defect_found` or `verified_clean` count as answered, while unexamined or `blocked_unstaged` questions belong in `coverage_audit.unanswered_task_questions`.
   - Serialize anonymized `TaskQuestionChecks` into `BuildStage4UserPrompt` when non-empty.
5. `internal/review/orchestrator.go`:
   - Collect validated `TaskQuestionChecks` from Stage 2 outputs and pass them into `Stage4PromptInput`.

#### Deliberate Break / Stress Check
- Temporarily remove `task_question_checks` forwarding in `orchestrator.go` and verify the Stage 4 prompt test fails; restore and verify green.

---

## Documentation & `context.md` Updates
- Update `context.md` in touched packages (`internal/evidence/context.md`, `internal/config/context.md`, `internal/service/context.md`, `internal/cli/context.md`, `internal/mcpserver/context.md`, `internal/review/context.md`) if invariants or exported fields/flags change.
- Update `README.md` / `docs/mcp.md` briefly for `--exclude-glob` / `exclude_globs`.

## Verification Gate (End of M19)
1. `go vet ./...`
2. `go test -race ./...`
3. Run CAR via `skeptics` over the completed M19 diff (`master..HEAD`) before shipping.
4. Commit, push, verify GitHub CI passes on Ubuntu + Windows + Docker, and close issue `#27`.
