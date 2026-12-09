# Plan: M12 — Diff-Priority Staging, Stage 3 Self-Ref Repair & Report/Task Polish

- **Spec:** [m12-staging-repair-report-polish.md](../specs/m12-staging-repair-report-polish.md)
- **Issue:** `#16`
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M12 (`#16`) in **3 discrete, independently testable Red/Green/Refactor code stages**, followed by the **Milestone Council CAR** and then the **Post-CAR Feedback Archive** executed last right before commit/push:
1. **Stage 1 — Diff-Priority Staging & Rule `DisplayPath` (`internal/evidence`):**
   - Evolve `parseDiffTouchedDirs` into one shared `parseDiffTouchedPaths(diffBytes) (files []string, dirs []string)` helper handling `+++ b/`, `--- a/`, `rename from`/`rename to`, `diff --git`, trailing `\t` suffixes, unquoted spaces, and git C-quoted paths.
   - Add `isRepoDocPath(relSlash string) bool` (case-insensitive exact segment `docs`/`doc` or `.md`/`.markdown`/`.rst`/`.adoc`, excluding `.txt`).
   - Partition the single already-filtered CAR walk into 6 deterministic tiers (`diffTouchedFiles`, `priorityContext`, `touchedDirSourceSiblings`, `otherContext`, `otherSourceFiles`, `otherDocFiles`), keeping untouched doc siblings in tier 6 and populating `s.touchedFiles` strictly from `stageDiff`.
   - Add `DisplayPath`, `ExposeInPrompt`, and one shared `(sf StagedFile) PromptSource() (string, bool)` method on `StagedFile` (used by BOTH `InlinePack` and `BuildManifestSummary`): sanitized single-line repo-relative path (`ExposeInPrompt=true`) for in-repo rules; cwd-relative or `<external>/NN-<base>` (`ExposeInPrompt=false`) for external rules.
2. **Stage 2 — Stage 3 Self-Ref/Duplicate Repair & Stage 4 `UnansweredTaskQuestions` (`internal/review`):**
   - Strip self-references and duplicates from `related_finding_ids` into a non-nil `[]string` with O(1) aggregated warnings in `ValidateStage3Output`, while still rejecting unknown IDs and self-only `shared_root_cause`.
   - Add optional `UnansweredTaskQuestions []string` (`json:"unanswered_task_questions,omitempty"`) to `CoverageAudit` and `stage4JSONSchema` (`maxItems: 20`, NOT in `required`), **sanitizing via `SanitizeSingleLineRunes` BEFORE `validateRequiredText`** so control-only strings (`"\n\t"`) are rejected as blank.
   - Update `BuildManifestSummary` (using `sf.PromptSource()`), `BuildStage4SystemPrompt` (unanswered task questions rule, strictly `<= 24 KiB`), and `Orchestrator` (populate `Result.RuleAliases` from `ws.Manifest.StagedFiles`).
3. **Stage 3 — Two-Sided Rule Alias Rewriter & Up-Front Unanswered Questions (`internal/report`):**
   - Export `report.RewriteRuleAliases(text string, aliases map[string]string) string` (longest-key-first, single-pass non-chaining replacement, two-sided boundary check, trailing-period safe before whitespace/closing delimiter/end, `.bak` & prefixed-path safe, alias values defensively sanitized via `review.SanitizeSingleLineRunes`).
   - Update `RenderMarkdown`: render `- **Rules:**` in `## Run Metadata` in deterministic key order (sanitized single-line), render `## Unanswered Task Questions` immediately after `## Run Metadata` and before `## Triage Summary` (defensively sanitized single-line, omitted when empty), and apply `RewriteRuleAliases` across ALL 8 rendered item fields (Triage Summary location, item `Location`, `VerificationHint`, `Finding`, `Evidence`, `FailureScenario`, `Recommendation`, `AdjudicationRationale`, dismissed `Reason`) without mutating `Result` (keeping `RenderJSON` `Location` raw for `schema_version: 1`).
4. **Post-CAR Step (Executed Last, After Milestone Council CAR Passes):**
   - Archive ONLY the 4 known resolved post-v3 entries by heading from `docs/field-feedback.md` into `docs/field-feedback-archive.md` (preserving any newly-arrived entries logged by other sessions during M12, growing archive 6 → 10 entries), record all 3 declined v4 rulings from Spec §5 in `## Standing themes`, and verify per-block archive integrity.

**Shared helpers unified:**
- `parseDiffTouchedPaths`, `isRepoDocPath`, `sanitizeDisplayPath`, and `(sf StagedFile) PromptSource() (string, bool)` in `internal/evidence/`.
- `ValidateStage3Output` O(1) warning channel and `SanitizeSingleLineRunes` in `internal/review/`.
- `report.RewriteRuleAliases` in `internal/report/markdown.go`.

---

## Stage 1: Diff-Priority Staging & Rule `DisplayPath`
**Files touched:**
- `internal/evidence/types.go`, `internal/evidence/stage.go`, `internal/evidence/inline.go`
- `internal/evidence/stage_test.go`, `internal/evidence/inline_test.go`, `internal/evidence/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Tiers 1–6 strictly partition the single filtered walk (`s.touchedFiles` is an ordering key only; containment, secret-denylist, symlink/junction, and `extra_exclude_globs` checks run before tiering).
  - `(sf StagedFile) PromptSource() (string, bool)` enforces `sf.ExposeInPrompt && sf.DisplayPath != ""` in one place; external rules NEVER set `ExposeInPrompt = true` and NEVER emit absolute host paths in `InlinePack` or `BuildManifestSummary`.
  - Both in-repo and external `DisplayPath` values are stripped of `\r`, `\n`, and control characters.
- **Failing tests to write first:**
  1. `internal/evidence/stage_test.go`:
     - `TestStageCAR_DiffPrioritySixTierOrdering`: tight `MaxStagedFiles` across 4 subtests:
       - (a) Diff touching `web/app.go` with `web/context.md` (tier 2), `web/sibling.go` (tier 3), `internal/sub/context.md` (tier 4), `internal/svc.go` (tier 5), and many `docs/specs/completed/*.md` (tier 6): assert exact full staged `RelPath` order across ALL 6 tiers (`web/app.go` → `web/context.md` → `web/sibling.go` → `internal/sub/context.md` → `internal/svc.go` → `docs/specs/completed/...`, with docs truncated first).
       - (b) Diff touching `docs/specs/completed/m11.md`: exact file `m11.md` in tier 1, while untouched sibling `docs/specs/completed/m10.md` falls to tier 6 BEHIND `internal/svc.go`.
       - (c) Diff touching root-level `go.mod`: `.` in `touchedDirs` does NOT pull `docs/specs/completed/*.md` into tier 3 ahead of `internal/svc.go`.
       - (d) Explicit target inside repo (`web/app.go`) where the diff ALSO touches `web/app.go`: assert `web/app.go` is staged under `targets/01-app.go` and NOT double-staged via `touchedFiles` (or repo deduped cleanly as documented).
     - `TestIsRepoDocPath`: table test covering `docs/a.go` (true), `Docs/x.go` (true), `sub/doc/guide.go` (true), `src/DOC/y.go` (true), `internal/docker/x.go` (false), `mydocs/x.go` (false), `requirements.txt` (false), `CMakeLists.txt` (false), `README.MD` (true), `notes.rst` (true), `manual.adoc` (true).
     - `TestParseDiffTouchedPaths`: table test covering `+++ b/`, `--- a/x/old.go` + `+++ /dev/null` (asserting `x` in dirs), unquoted space path `+++ b/web/My Page.tsx`, C-quoted space path `+++ "b/web/My Page.tsx"`, trailing `\t2026-12-09` timestamp, `rename from`/`rename to`, `diff --git a/... b/...`, and `/dev/null` skipped.
     - `TestStageCAR_DiffTouchedNegativeTrustBoundaries`: create real on-disk files with unique sentinel strings for `../outside.txt`, `.env`, an `extra_exclude_globs` file, an escaping symlink (best-effort skip only on symlink-restricted Windows; junction/symlink checked where supported), and a deleted file; assert NONE of those paths or sentinel strings appear ANYWHERE in `Manifest.StagedFiles` (any role) or `InlinePack` output.
     - `TestStageRules_DisplayPathAndPromptPrivacy`: table test covering: (1) in-repo rule (`ExposeInPrompt=true`, sanitized repo-relative `DisplayPath`), (2) BAR without repo (`canonRepoRoot == ""`, `ExposeInPrompt=false`), (3) external rule under cwd (cwd-relative `DisplayPath`, `ExposeInPrompt=false`), (4) external absolute rule outside cwd (`<external>/01-...`, no absolute host path in `DisplayPath` or `InlinePack`), (5) two external rules with identical basename `plan.md` (distinct `<external>/01-plan.md` and `<external>/02-plan.md`), and (6) newline/control-char sanitization on both in-repo and external branches.
  2. `internal/evidence/inline_test.go`:
     - Assert `InlinePack` prints `source: <DisplayPath>` in file header when `sf.PromptSource()` is true and omits `source:` when false.

### 2. Deliberate Break / Stress Check
- Temporarily allow untouched doc siblings into tier 3 and confirm subtest (b) (`docs/specs/completed/m11.md`) fails.
- Temporarily add `.txt` to `isRepoDocPath` and confirm `requirements.txt` fails.
- Temporarily open `s.touchedFiles` directly in tier 1 (bypassing filtered walk) and confirm `TestStageCAR_DiffTouchedNegativeTrustBoundaries` fails on `.env` / `../outside.txt`!
- Temporarily make `PromptSource()` ignore `ExposeInPrompt` and confirm both `inline_test.go` and `stage_test.go` (plus Stage 2 `prompts_test.go`) fail.

### 3. Green (Minimal Implementation)
- Add `DisplayPath string`, `ExposeInPrompt bool`, and `(sf StagedFile) PromptSource() (string, bool)` to `internal/evidence/types.go`.
- Implement `parseDiffTouchedPaths`, `isRepoDocPath`, `sanitizeDisplayPath`, 6-tier partitioning in `stageCARRepoContext`, and `DisplayPath`/`ExposeInPrompt` population in `stageRules` in `internal/evidence/stage.go`.
- Update `InlinePack` header in `internal/evidence/inline.go` to use `sf.PromptSource()`.
- Verify: `go vet ./internal/evidence/... && go test -count=1 ./internal/evidence/...`.

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md`.

---

## Stage 2: Stage 3 Self-Ref/Duplicate Repair & Stage 4 `UnansweredTaskQuestions`
**Files touched:**
- `internal/review/types.go`, `internal/review/schemas.go`, `internal/review/validate.go`, `internal/review/prompts.go`, `internal/review/orchestrator.go`
- `internal/review/validate_test.go`, `internal/review/prompts_test.go`, `internal/review/orchestrator_test.go`, `internal/review/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Existing `ValidateCharterPromptBudget` (all 12 built-in charters) and `ValidateStage4PromptBudget` strictly `<= 24 KiB` in both BAR and CAR.
  - `stage4JSONSchema` keeps `unanswered_task_questions` optional (NOT in `required`) with `maxItems: 20`.
  - `ValidateStage3Output` still rejects unknown `related_finding_id` and self-only `shared_root_cause`.
  - `ValidateStage4Output` runs `SanitizeSingleLineRunes` BEFORE `validateRequiredText` on `UnansweredTaskQuestions` so control-only items (`"\n\t"`) are rejected as blank.
  - `Result.RuleAliases` marshals with `omitempty` (absent when empty).
- **Failing tests to write first:**
  1. `internal/review/validate_test.go`:
     - Update existing `self-reference in related_finding_ids` and `duplicate related_finding_ids` cases to assert auto-repair + O(1) warnings:
       - Non-`shared_root_cause` challenge with `[self]` and `[self, self]` → accepted, `json.Marshal` contains `"related_finding_ids":[]` (never `null`), 1 self-ref warning (count `1` / `2`).
       - Standalone duplicate case `[F-002, F-002]` → accepted leaving `[F-002]`, 1 duplicate warning (count `1`).
       - Multi-challenge (`3` challenges each with `[self, F-002, F-002]`) → strictly 1 self-ref warning carrying count `3` and 1 duplicate warning carrying count `3`.
       - `shared_root_cause` with `[self, F-002]` → accepted leaving `[F-002]`; `shared_root_cause` with ONLY `[self]` → rejected.
       - Unknown `related_finding_id` alongside self-ref → rejected.
     - `unanswered_task_questions` table test: omitted (valid), populated (valid), placeholder/blank/control-only `"\n\t"` (rejected), count > 20 (rejected), multi-line heading item sanitized to single line; plus schema decode test checking `stage4JSONSchema` keeps `unanswered_task_questions` out of `required` with `maxItems == 20`.
  2. `internal/review/prompts_test.go`:
     - `BuildManifestSummary` emits `source: <DisplayPath>` when `sf.PromptSource()` is true and omits it when false.
     - `BuildStage4SystemPrompt` mentions `unanswered_task_questions` and passes `ValidateStage4PromptBudget` (and existing `ValidateCharterPromptBudget` stays `<= 24 KiB`).
  3. `internal/review/orchestrator_test.go`:
     - End-to-end orchestrator test with a staged rule file confirming `Result.RuleAliases` maps the exact staged `rules/01-...` key to its `DisplayPath` (and is omitted in JSON when no rules staged).

### 2. Deliberate Break / Stress Check
- Temporarily emit warnings inside the per-challenge loop in `ValidateStage3Output` and confirm the 3-challenge O(1) warning test fails.
- Temporarily leave `cleaned` as `var cleaned []string` (nil) and confirm the `[self]` JSON `[]` check fails.
- Temporarily add `"unanswered_task_questions"` to `stage4JSONSchema` `required` and confirm the schema backward-compat test fails.

### 3. Green (Minimal Implementation)
- Update `ValidateStage3Output` and `ValidateStage4Output` in `internal/review/validate.go`.
- Add `UnansweredTaskQuestions []string` to `CoverageAudit` and `RuleAliases map[string]string` to `Result` in `internal/review/types.go`; add optional `unanswered_task_questions` property to `stage4JSONSchema` in `internal/review/schemas.go`.
- Update `BuildManifestSummary` (using `sf.PromptSource()`) and `BuildStage4SystemPrompt` in `internal/review/prompts.go`.
- Populate `RuleAliases` on `Result` in `internal/review/orchestrator.go`.
- Verify: `go vet ./internal/review/... && go test -count=1 ./internal/review/...`.

### 4. Refactor & Stage Exit
- Update `internal/review/context.md`.

---

## Stage 3: Two-Sided Rule Alias Rewriter & Up-Front Unanswered Questions
**Files touched:**
- `internal/report/markdown.go`, `internal/report/report_test.go`, `internal/report/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `report.RewriteRuleAliases` uses a single-pass non-chaining scanner with longest-key-first matching, enforcing left (`[^A-Za-z0-9._/-]` or start) and right (`[^A-Za-z0-9._-]` or end, plus trailing `.` before whitespace/closing delimiter/end) boundaries, and defensively sanitizing alias display values via `review.SanitizeSingleLineRunes`.
  - `RenderMarkdown` never mutates `Result` slices; `RenderJSON` called AFTER `RenderMarkdown` on the same `Result` still emits raw `rules/NN-...` in `Location` and omits `rule_aliases` when empty.
  - `## Unanswered Task Questions` items and `- **Rules:**` values are defensively sanitized single-line via `review.SanitizeSingleLineRunes`.
- **Failing tests to write first:**
  1. `internal/report/report_test.go`:
     - `TestRewriteRuleAliases_TwoSidedBoundaries`: table test covering `rules/01-a.md:42` → `docs/plans/a.md:42`, trailing period at end `see rules/01-a.md.`, mid-sentence `rules/01-a.md. Next`, parenthesized `(rules/01-a.md.)`, comma `rules/01-a.md.,`, backticks `` `rules/01-a.md` ``, `.bak` suffix `rules/01-a.md.bak` untouched, prefixed path `lint/rules/01-a.md:12` untouched, overlapping key pair (`rules/01-a.md` + `rules/01-a.md.txt`), non-chaining check (`rules/01-a.md` → `rules/02-b.md` does NOT double-rewrite), and 50-iteration determinism.
     - `TestRenderMarkdown_RuleAliasesAndJSONRawContract`: single fixture putting `rules/01-a.md` in ALL 8 spec fields (`Triage Summary` location, item `Location`, `VerificationHint`, `Finding`, `Evidence`, `FailureScenario`, `Recommendation`, `AdjudicationRationale`, and dismissed `Reason`) + 2 aliases asserting exact deterministic `- **Rules:**` order + newline-in-alias-value defense-in-depth asserting strictly 1 line-anchored `(?m)^## Triage Summary$`; assert zero raw `rules/01-` remains in Markdown; then call `RenderJSON` on the SAME `Result` and assert `Location` stays raw `rules/01-a.md` and `rule_aliases` is omitted when empty.
     - `TestRenderMarkdown_UnansweredTaskQuestionsUpFront`: rendered immediately after `## Run Metadata` and before line-anchored `(?m)^## Triage Summary$` when non-empty; completely omitted when empty; embedded `\n\n## Triage Summary` injection produces strictly `1` line-anchored `(?m)^## Triage Summary$` heading.

### 2. Deliberate Break / Stress Check
- Temporarily remove the left-boundary check in `RewriteRuleAliases` and confirm `lint/rules/01-a.md:12` fails.
- Temporarily omit `RewriteRuleAliases` on dismissed `Reason` and confirm `TestRenderMarkdown_RuleAliasesAndJSONRawContract` fails.
- Temporarily remove single-line sanitization on `UnansweredTaskQuestions` in `RenderMarkdown` and confirm the line-anchored `(?m)^## Triage Summary$` heading-injection test fails.

### 3. Green (Minimal Implementation)
- Implement single-pass `RewriteRuleAliases` and wire `- **Rules:**` metadata, `## Unanswered Task Questions` section, and item-field alias rewriting (without mutating `Result`) in `internal/report/markdown.go`.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), and `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/report/context.md`.

---

## Post-CAR Step: Feedback Archive & Reset (Executed Last)
**Executed ONLY after Stages 1–3 and the Milestone Council CAR + any CAR fixes are complete and green.**
- Read `docs/field-feedback.md` fresh and archive **ONLY** the 4 known resolved post-v3 entries by exact heading (`CritBench 3-D`, `ED DM Helper A8 part 1`, `DOGMud BAR plan`, `DOGMud BAR code diff`) verbatim into `docs/field-feedback-archive.md` (under a `## v4 (M12)` heading), each with one `**Resolution:**` line (`Fixed (M10/M11/M12)` or `Declined (v4 ruling)`). Preserve any brand-new entries logged by other sessions during M12 untouched in `docs/field-feedback.md`.
- Update `## Standing themes` in `docs/field-feedback.md` with all 3 declined v4 rulings from Spec §5 (no repo test/mutation execution inside Skeptics; no reading diff files outside `--root`; no language-specific import-graph staging parser).
- Run executable per-block PowerShell verification asserting `10` total archived blocks in `docs/field-feedback-archive.md` (each with `1` valid `**Resolution:**`), and confirming none of the 4 archived headings remain in `docs/field-feedback.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (6-Tier Diff-Priority Staging):** Exact diff files first, non-doc touched-dir siblings ahead of other source, untouched docs strictly tier 6 | - 4-subtest tight-cap ordering suite covering all 6 tiers (including `web/context.md` tier 2 & `internal/sub/context.md` tier 4, doc-dir diff, root-file diff, explicit-target non-dup).<br>- `isRepoDocPath` (mixed case), `parseDiffTouchedPaths` (`--- a/`, unquoted & C-quoted spaces), and 5-case sentinel negative trust-boundary tests pass. | `go test -count=1 -v ./internal/evidence/...` |
| **DoD #2 (Stage 3 Self-Ref Repair):** Strip self-refs & dupes with O(1) warnings and non-nil `[]` JSON, fail closed on unknown IDs & self-only `shared_root_cause` | - Multi-challenge (3× `[self, F-002, F-002]`) O(1) warning count == 1 each; standalone `[F-002, F-002]`; `[self]` JSON contains `"related_finding_ids":[]`; unknown & self-only `shared_root_cause` rejected. | `go test -count=1 -v ./internal/review/...` |
| **DoD #3 (Rule `DisplayPath` & Alias Rewriter):** Sanitized `DisplayPath`, zero host-path leaks in prompts (`PromptSource()`), two-sided single-pass `RewriteRuleAliases` across all 8 Markdown fields, raw JSON `Location` | - 6-case `DisplayPath`/prompt-privacy + newline sanitization tests pass.<br>- Two-sided boundary (end/mid/paren/comma/backtick/overlap/non-chaining), all 8 Markdown fields, `Rules` order, and post-Markdown `RenderJSON` raw/`omitempty` tests pass. | `go test -count=1 -v ./internal/evidence/... ./internal/review/... ./internal/report/...` |
| **DoD #4 (Unanswered Task Questions):** Optional `schema_version: 1` field (`maxItems: 20`), sanitize-before-validate, rendered before line-anchored `## Triage Summary`, within 24 KiB budget | - Schema optionality + control-only rejection + line-anchored heading-injection + `ValidateCharterPromptBudget` & `ValidateStage4PromptBudget` (`<= 24 KiB`) tests pass. | `go test -count=1 -v ./internal/review/... ./internal/report/...` |
| **DoD #5 (CI & Feedback Archive):** Full vet/test/Linux/GitHub CI green + 4 resolved post-v3 entries archived cleanly without losing newly-arrived feedback | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, GitHub CI green, PowerShell archive count == 10 and 0 archived headings remaining in live log. | Full test suite + `gh run watch` + PowerShell script |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M12 spec, M12 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **Post-CAR Feedback Archive:** Run the Post-CAR Step and PowerShell verification.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#16`, and remind user to run `go install ./cmd/skeptics`.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR on v3 `d5b8be3`, 6 reviewers, `7m 22s`, 0 timeouts):**
  - `A-001` (Medium): Added `web/context.md` (tier 2) and `internal/sub/context.md` (tier 4) to fixture (a) and asserted exact full 6-tier `RelPath` ordering.
  - `A-002` (Medium): Upgraded trust-boundary negative test to real on-disk sentinel files checked across ALL roles/`InlinePack` + added deliberate break opening `s.touchedFiles` directly.
  - `A-003` (Medium): Added BAR-without-repo, cwd-relative external rule, and duplicate-basename `<external>/01-`/`02-` rows to `TestStageRules_DisplayPathAndPromptPrivacy`.
  - `A-004` (Medium): Specified `[self, F-002, F-002]` per challenge for the 3-challenge O(1) warning test + standalone `[F-002, F-002]` case.
  - `A-005`, `A-012` (Medium/Low): Expanded Markdown alias test to all 8 spec fields (including dismissed `Reason` deliberate break), asserted `RenderJSON` after `RenderMarkdown` stays raw, and added defensive single-line sanitization on `RuleAliases` values.
  - `A-006` (Medium): Switched heading-injection and section-ordering assertions to line-anchored `(?m)^## Triage Summary$`.
  - `A-007`, `A-008`, `A-019` (Low/Concern): Added `Docs/x.go`/`src/DOC/y.go` to `TestIsRepoDocPath`, and `--- a/x/old.go` + unquoted-space path to `TestParseDiffTouchedPaths`.
  - `A-009` (Low): Unified prompt-exposure predicate into `(sf StagedFile) PromptSource() (string, bool)` shared by `InlinePack` and `BuildManifestSummary`.
  - `A-010`, `A-020` (Low/Concern): Added mid-sentence/paren/comma/backtick/overlapping-key/non-chaining tests to `TestRewriteRuleAliases_TwoSidedBoundaries` and deterministic `- **Rules:**` order check.
  - `A-011`, `A-013`, `A-014`, `A-018`, `A-022` (Low/Concerns/Obs): Cited existing `ValidateCharterPromptBudget`, made Post-CAR archive target only the 4 known headings (preserving any newly-arrived feedback), made subtest (d) diff touch the explicit target, ordered sanitize-before-validate for `UnansweredTaskQuestions`, and listed all 3 declined v4 rulings in `Standing themes`.
