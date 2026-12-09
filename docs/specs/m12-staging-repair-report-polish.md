# Spec: M12 — Diff-Priority Staging, Stage 3 Self-Ref Repair & Report/Task Polish

- **Issue:** `#16`
- **Status:** `Approved`
- **Target Version:** v4 (focused field-feedback slice)

## 1. Background & Motivation (Why We Are Doing This)
We run the Skeptics MCP server in real local development across multiple repositories (`ED DM Helper`, `DOGMud`, `CritBench`), with Claude Code sessions logging concrete failures, false positives, and workflow friction into `docs/field-feedback.md` after each review.

While v3 (M10 + M11) was being built, four new field-feedback entries arrived from live sessions. Most hard blockers in those entries (linked git worktrees, `core.hooksPath`, `Verification Hint` ordering) were already solved by v3, leaving **three high-value, low-risk pain points** that directly hurt review quality and author triage time:
1. **Staging budget starvation (`ED DM Helper CAR`, ~60-file diff):** `stageCARRepoContext` hit the 500-file `max_staged_files` cap by staging unrelated archived specs under `docs/specs/completed/` before finishing repo source files, and did not prioritize the exact files modified in the diff above untouched siblings or `otherContext`. Reviewers missed real source context while the budget went to old docs.
2. **Stage 3 self-reference drop (`DOGMud BAR plan`):** A single reviewer (`hostile-generalist`) accidentally put its own `target_finding_id` (`F-007`) in `related_finding_ids`. Because `ValidateStage3Output` treated that as a hard semantic error, it rejected and threw away *all* of that reviewer's Stage 3 peer challenges — wasting an entire reviewer's critique over a trivially repairable mistake.
3. **Rule-file alias friction & buried unanswered questions (`ED DM Helper CAR`, `CritBench 3-D`):**
   - Passing a plan/spec in `rules` caused reports to cite staged aliases like `rules/02-plan.md:115` instead of the path the caller passed, forcing manual reverse-mapping on every finding.
   - When the caller's `task` prompt asked a specific verification question (e.g., checking a census re-pin) that no reviewer examined, the adjudicator only noted it in `### Blind Spots` at the bottom of the report instead of flagging it up front.

Two larger suggestions from the same entries (running repo tests/mutation-verify inside Skeptics, and reading diff files outside `--root`) were intentionally declined to preserve Skeptics' read-only, no-code-execution trust boundary.

## 2. User Outcome & Problem Statement
Fixing these three items ensures that:
1. CAR staging spends its 500-file / 16 MiB budget on the exact diff-touched files and repo source code before unrelated documentation archives.
2. A single accidental self-reference or duplicate in Stage 3 `related_finding_ids` is repaired with an O(1) warning instead of discarding a reviewer's entire challenge round.
3. Authors immediately see real rule-file paths in Markdown reports and any unanswered `task` questions right at the top of the report.

## 3. Verified Codebase Facts
- `internal/evidence/stage.go`:
  - `stageDiff` calls `parseDiffTouchedDirs(diffBytes)` and populates `s.touchedDirs` (direct parent directory via `path.Dir`, non-recursive), but does not track exact diff-touched file paths.
  - `stageCARRepoContext` walks candidates through containment, symlink/junction, secret-denylist, and `extra_exclude_globs` filters once, then partitions them into 4 tiers: `priorityContext`, `otherContext`, `touchedFiles` (all files in `s.touchedDirs`), `otherFiles` (all other repo files lexicographically — so `docs/` precedes `internal/`, `pkg/`, `src/`, `web/`).
  - `stageRules` writes `rules/%02d-%s` into `Manifest.StagedFiles` (`StagedFile{RelPath, Role, Bytes, Redactions}`), discarding the original caller/repo-relative path.
- `internal/review/validate.go`:
  - `ValidateStage3Output` already returns `(Stage3Output, []string, error)` with O(1) aggregated warnings (from M8).
  - Lines 223–238 currently return a hard semantic error on `relID == ch.TargetFindingID` (self-reference) or duplicate `relID`, dropping the entire Stage 3 response.
- `internal/review/orchestrator.go`, `schemas.go`, `types.go`, `prompts.go`, `internal/report/markdown.go`:
  - Stage 4 calls `buildEvidenceContext(req.Workspace, stage4ToolsEnabled)` (`orchestrator.go:1112`): when `toolsEnabled == false`, `InlinePack` packs `meta/task.md` first; when `toolsEnabled == true`, Stage 4 sees `meta/task.md` in `BuildManifestSummary` and can read it directly via read-only tools.
  - `CoverageAudit` has `OverallAssessment`, `CharterCoverage`, `BlindSpots`, `RecommendedFollowups` (`schema_version: 1`).
  - `BuildStage4SystemPrompt` + schema must remain strictly `<= 24 KiB`.
  - `RenderMarkdown` renders `## Run Metadata` → `## Triage Summary` → Tiers 1–3 → `## Coverage & Blind-Spot Audit` (`### Blind Spots` at the bottom).

## 4. Prior-Art Unification Audit
- Evolve `parseDiffTouchedDirs` into one shared `parseDiffTouchedPaths(diffBytes) (files []string, dirs []string)` helper in `internal/evidence/stage.go` rather than parsing the diff twice.
- Reuse `ValidateStage3Output`'s existing `warnings []string` return channel and O(1) warning pattern (introduced in M8 for `new_findings`).
- Reuse `review.SanitizeSingleLineRunes` (or a small shared single-line sanitizer in `evidence` where `evidence` cannot import `review` without a cycle) for ALL `DisplayPath` values and ALL `UnansweredTaskQuestions` items.
- Keep `schema_version: 1` backward-compatible: `unanswered_task_questions` is an optional JSON property (NOT in `required`), `rule_aliases` on `review.Result` uses `omitempty`, and JSON `Location` fields stay raw (undiverged from existing `schema_version: 1` semantics) with `rule_aliases` documenting the alias-to-display mapping.

## 5. User Rulings (Out-of-Scope / Declined from Field Feedback)
- **Declined:** Running repo tests / mutation-verify inside Skeptics (`CritBench 3-D`) — violates the tool's read-only / no-code-execution security boundary.
- **Declined:** Reading diff files outside `--root` (`DOGMud BAR code diff`) — violates `--root` containment; linked worktrees are now supported natively in CAR (M10).
- **Declined:** Language-specific import graph parsing for staging — out of scope; deterministic 6-tier diff/source/doc prioritization solves the starvation bug cleanly without language-specific parsers.

## 6. Design Outline

### 6.1 Diff-Priority Staging (`internal/evidence/stage.go`)
- Track `s.touchedFiles map[string]struct{}` (normalized repo-relative slash paths) alongside `s.touchedDirs` (direct parent directory, non-recursive):
  - Populate `s.touchedFiles` ONLY from `parseDiffTouchedPaths(diffBytes)` in `stageDiff` (explicit targets are already staged under `targets/NN-...`, so not adding them to `s.touchedFiles` avoids double-staging).
  - `parseDiffTouchedPaths` handles `+++ b/`, `--- a/`, `rename from `, `rename to `, and `diff --git a/... b/...` headers, strips trailing `\t...` timestamp suffixes, unquotes git C-quoted paths (spaces/non-ASCII), and skips `/dev/null`.
- Classify documentation paths using one small helper `isRepoDocPath(relSlash string) bool`:
  - True when ANY whole path segment (splitting on `/`, case-insensitive) is `docs` or `doc` (never a substring match like `internal/docker/` or `mydocs/`), OR when the file extension (case-insensitive) is `.md`, `.markdown`, `.rst`, or `.adoc`.
  - `.txt` is **excluded** from doc classification so build/dependency manifests (`requirements.txt`, `CMakeLists.txt`) stay in source tiers.
- **Partition invariant (trust boundary):** Tiers 1–6 strictly partition the **single already-filtered walk** of `canonRepoRoot` (after symlink/junction containment, non-regular check, `IsSecretPath`, and `extra_exclude_globs`). `s.touchedFiles` and `s.touchedDirs` are used ONLY as ordering keys — raw diff paths are never opened directly.
- Stage CAR repo context in **6 deterministic tiers** (each sorted lexicographically):
  1. `diffTouchedFiles` (`RoleRepo`): exact walked files in `s.touchedFiles` (excluding `context.md`, which goes in tier 2) — including exact diff-touched doc files.
  2. `priorityContext` (`RoleContext`): `context.md` in `contextPriorityDirs` (direct touched dirs + ancestors + repo root `.`).
  3. `touchedDirSourceSiblings` (`RoleRepo`): non-doc walked files whose direct parent `path.Dir(relSlash)` is in `s.touchedDirs` (not already in tier 1). Untouched doc siblings inside a touched doc directory (e.g., `docs/specs/completed/*.md` when one spec was moved there) go to tier 6, NOT tier 3.
  4. `otherContext` (`RoleContext`): remaining `context.md` files outside `contextPriorityDirs`.
  5. `otherSourceFiles` (`RoleRepo`): non-doc walked files outside `s.touchedDirs`.
  6. `otherDocFiles` (`RoleRepo`): all remaining non-`context.md` doc walked files (whether inside or outside `s.touchedDirs`, excluding tier-1 exact diff-touched files).
- Existing `DefaultCaps()` (`MaxStagedFiles = 500`, `MaxTotalStagedBytes = 16 MiB`), secret filtering, `extra_exclude_globs`, symlink containment, and truncation recording remain unchanged.

### 6.2 Stage 3 Self-Reference & Duplicate Auto-Repair (`internal/review/validate.go`)
- In `ValidateStage3Output`, for each challenge `ch`:
  - Iterate `ch.RelatedFindingIDs` to build `cleaned := make([]string, 0, len(ch.RelatedFindingIDs))`:
    - If `relID == ch.TargetFindingID`: drop it and increment `selfRefStripped` (do NOT fail validation).
    - If `relID` is not in `validFindingIDs`: return semantic error (unknown/hallucinated IDs MUST still fail closed).
    - If `relID` was already seen in `cleaned`: drop the duplicate and increment `dupStripped` (do NOT fail validation).
    - Otherwise append `relID` to `cleaned`.
  - Write `cleaned` back to `wire.Challenges[i].RelatedFindingIDs` (always a non-nil slice `[]string{}` when empty so JSON marshaling emits `[]`, never `null`).
  - AFTER stripping, check `ch.Stance == StanceSharedRootCause && len(cleaned) == 0`: if true, return semantic error (a `shared_root_cause` challenge with zero other findings has no shared root cause to link).
- Emit at most one aggregated O(1) warning per Stage 3 output when `selfRefStripped > 0` (e.g., `"stripped N self-reference(s) from Stage 3 related_finding_ids"`) and at most one when `dupStripped > 0` (`"deduplicated N duplicate related_finding_ids entry/entries in Stage 3"`).
- Keep existing `BuildStage3SystemPrompt` instruction telling reviewers never to self-reference or duplicate (defense-in-depth).

### 6.3 Rule-File Display Paths (`internal/evidence`, `internal/review`, `internal/report`)
- Add `DisplayPath string` and `ExposeInPrompt bool` (or derive safely) on `evidence.StagedFile` (populated for `RoleRules` in `stageRules`):
  - **In-repo rules** (`s.canonRepoRoot != ""` and canonical rule path is contained inside `s.canonRepoRoot`): set `DisplayPath` to its clean repo-relative slash path (e.g., `docs/plans/m11-plan.md`), sanitized to a single line (stripping `\r`, `\n`, control chars). Safe to show in both LLM prompts (`BuildManifestSummary`, `InlinePack`) and reports.
  - **External rules** (outside `canonRepoRoot` or BAR mode without repo):
    - **Never leak absolute host paths into LLM prompts:** `BuildManifestSummary` and `InlinePack` omit `source:` for external rules (showing only `rules/NN-<base>`).
    - For `DisplayPath` (report metadata & `RuleAliases`): if a clean path relative to cwd has no `..` and is not absolute, use it; otherwise use `<external>/<NN>-<sanitized-base>` (preserving the `NN` index so duplicate basenames never collide). Always sanitize to a single line.
- Surface `DisplayPath` in final reports:
  - Add `RuleAliases map[string]string` (`json:"rule_aliases,omitempty"`) on `review.Result`, populated by the orchestrator from `ws.Manifest.StagedFiles` for every `RoleRules` entry with non-empty `DisplayPath`.
  - **JSON contract:** JSON `Location` and prose fields remain raw (`rules/NN-...`) to preserve `schema_version: 1` semantics; `rule_aliases` provides the canonical `RelPath -> DisplayPath` mapping.
  - Export one deterministic helper `report.RewriteRuleAliases(text string, aliases map[string]string) string`:
    - Sorts keys longest-first (with lexicographical tie-break) for determinism.
    - Enforces **two-sided boundaries**:
      - Left boundary: start of string OR preceding byte NOT in `[A-Za-z0-9._/-]` (so `lint/rules/01-a.md` is NEVER rewritten).
      - Right boundary: end of string OR next byte NOT in `[A-Za-z0-9._-]` — EXCEPT `.` IS accepted as a right boundary when followed by whitespace, closing delimiter (`)`, `]`, `}`, `,`, `;`, `'`, `"`, `` ` ``), or end of string (so `see rules/01-a.md.` rewrites cleanly while `rules/01-a.md.bak` stays untouched).
  - In `RenderMarkdown`: apply `RewriteRuleAliases` consistently to rendered `Location` (Triage Summary + item detail), `VerificationHint`, `Finding`, `Evidence`, `FailureScenario`, `Recommendation`, `AdjudicationRationale`, and dismissed `Reason`; when `len(norm.RuleAliases) > 0`, list `- **Rules:**` in `## Run Metadata` in deterministic key order (sanitized single-line).

### 6.4 Unanswered Task Questions Up Front (`internal/review`, `internal/report`)
- Add `UnansweredTaskQuestions []string` (`json:"unanswered_task_questions,omitempty"`) to `review.CoverageAudit` (`internal/review/types.go`) and as an **optional** property (NOT in `required`, `maxItems: 20`) in `stage4JSONSchema` (`internal/review/schemas.go`).
- In `ValidateStage4Output`: enforce `len <= maxBlindSpots` (20), validate each item with `validateRequiredText`, and sanitize each item to a single line (`SanitizeSingleLineRunes`, no newlines/control chars) so prompt-injected multi-line headings cannot spoof report sections.
- In `BuildStage4SystemPrompt` (`internal/review/prompts.go`): add a concise rule instructing Stage 4 that when `meta/task.md` asks explicit verification questions that no reviewer examined or answered, list each unanswered question concisely in `coverage_audit.unanswered_task_questions` (omit or `[]` when all task questions were answered or no explicit questions were asked).
- In `RenderMarkdown` (`internal/report/markdown.go`): when `len(norm.CoverageAudit.UnansweredTaskQuestions) > 0`, sanitize each item single-line defensively and render a `## Unanswered Task Questions` bulleted section **immediately after `## Run Metadata` and before `## Triage Summary`** (and omit the section completely when empty).

## 7. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `ValidateCharterPromptBudget` (all 12 built-in charters) and `ValidateStage4PromptBudget` strictly `<= 24 KiB`.
  - `ValidateStage3Output` fails closed on unknown `related_finding_id` and on `shared_root_cause` left empty after self-ref stripping.
  - `stageCARRepoContext` partitions only the filtered walk (`s.touchedFiles` is strictly an ordering key).
  - `schema_version: 1` JSON backward compatibility verified: `unanswered_task_questions` NOT in `stage4JSONSchema` `required` (with `maxItems: 20`), `rule_aliases` omitted when empty, JSON `Location` stays raw.
- **Tests:**
  - `internal/evidence/stage_test.go`:
    - Tight-cap 6-tier ordering test including: (a) diff touching `web/` + many `docs/specs/completed/*.md` + `internal/` source; (b) diff touching `docs/specs/completed/m11.md` proving untouched sibling specs stay in tier 6 behind `internal/` source (`A-001`); (c) diff touching root-level `go.mod` proving `.` does not pull `docs/` into tier 3 (`A-012`); (d) explicit target inside repo not double-staged as `RoleRepo` (`A-014`).
    - Table test for `isRepoDocPath` (`docs/a.go`, `internal/docker/x.go`, `mydocs/x.go`, `requirements.txt`, `CMakeLists.txt`, `README.MD`, `guide.rst`, `notes.adoc`).
    - Table test for `parseDiffTouchedPaths` (standard `+++ b/`, C-quoted space path `"web/My Page.tsx"`, trailing `\t` timestamp, `rename from`/`rename to`, `diff --git`).
    - Negative trust-boundary table test proving diff headers referencing `../outside.txt`, `.env`, an excluded glob, an escaping symlink, and a deleted file are NEVER staged in tier 1 (`A-011`).
    - `DisplayPath` tests for in-repo rules (sanitized repo-relative path, exposed in prompt), external absolute rules (NEVER leaking absolute host path into `BuildManifestSummary` or `InlinePack`, using `<external>/NN-base` fallback), and newline/control-char filename sanitization on both branches (`A-005`, `A-006`).
  - `internal/review/validate_test.go`:
    - Non-`shared_root_cause` challenge with `[self]` and `[self, self]` → accepted, marshaled JSON has `"related_finding_ids":[]` (not `null`), O(1) warnings emitted (`A-009`).
    - Multi-challenge (`>= 3` challenges each with self-ref + duplicate) → strictly 1 self-ref warning with count `3` and 1 duplicate warning (`A-003`).
    - `shared_root_cause` with `[self, F-002]` → accepted leaving `[F-002]`; `shared_root_cause` with ONLY `[self]` → rejected.
    - Unknown `related_finding_id` alongside self-ref → rejected.
    - `unanswered_task_questions`: omitted (valid), populated (valid), placeholder/blank (rejected), count > 20 (rejected), newline sanitized to single line; plus `stage4JSONSchema` check confirming `unanswered_task_questions` is optional with `maxItems: 20` (`A-018`).
  - `internal/review/prompts_test.go`:
    - `BuildManifestSummary` includes `source: <DisplayPath>` for in-repo rules and omits it for external rules; `BuildStage4SystemPrompt` mentions `unanswered_task_questions` and passes `ValidateStage4PromptBudget` (`<= 24 KiB`).
  - `internal/report/report_test.go`:
    - `RewriteRuleAliases` + `RenderMarkdown`: two-sided boundary tests (`rules/01-a.md:42`, trailing period `see rules/01-a.md.`, `.bak` untouched, prefixed `lint/rules/01-a.md:12` untouched, rewrite in `Location`, `VerificationHint`, and `Evidence`, determinism across repeated calls); `Rules` line in `Run Metadata`; JSON `Location` stays raw and `rule_aliases` omitted when empty (`A-004`, `A-007`, `A-008`, `A-017`, `A-018`).
    - `## Unanswered Task Questions` rendered between `## Run Metadata` and `## Triage Summary` when non-empty, omitted when empty, and embedded `\n\n## Triage Summary` injection produces strictly 1 `## Triage Summary` (`A-013`).

## 8. Definition of Done
- [ ] CAR staging partitions the filtered walk into 6 deterministic tiers with exact diff-touched files first, non-doc touched-dir siblings ahead of other source, and all untouched repo docs (`docs/`/`doc/` segments and `.md`/`.markdown`/`.rst`/`.adoc`, excluding `.txt`) strictly last in tier 6 — verified under tight caps including doc-dir and root-file diffs.
- [ ] `ValidateStage3Output` strips self-references and duplicates from `related_finding_ids` with O(1) aggregated warnings and non-nil `[]` JSON marshaling while still rejecting unknown IDs and self-only `shared_root_cause`.
- [ ] `RoleRules` files record sanitized `DisplayPath` (never leaking absolute external host paths into LLM prompts), `review.Result` exposes `rule_aliases` (`omitempty`) while keeping JSON `Location` raw, and `RenderMarkdown` rewrites `rules/NN-*` aliases across all rendered item fields using two-sided boundaries.
- [ ] Optional `coverage_audit.unanswered_task_questions` is supported in Stage 4 prompt/schema/validation (within 24 KiB budget, backward-compatible `schema_version: 1`, single-line sanitized) and rendered up front between `## Run Metadata` and `## Triage Summary` when non-empty.
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, and GitHub CI pass cleanly, and resolved post-v3 entries in `docs/field-feedback.md` are archived.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR on v3 `d5b8be3`, 6 reviewers, `7m 11s`, 0 timeouts):**
  - `A-001` (High): Moved untouched doc siblings of `touchedDirs` out of Tier 3 into Tier 6 (only exact diff-touched doc files stay in Tier 1); added tight-cap doc-dir diff test.
  - `A-002` (Medium): Dropped `.txt` from `isRepoDocPath` (preserving `requirements.txt`/`CMakeLists.txt`) and required exact path-segment matching for `docs`/`doc` + table test.
  - `A-003`, `A-009` (Medium/Low): Added multi-challenge (`>= 3`) O(1) warning test and non-nil `[]` JSON-marshaling test for `[self]` / `[self, self]`.
  - `A-004`, `A-007`, `A-008`, `A-017` (Medium/Obs): Specified exported two-sided boundary rewriter `report.RewriteRuleAliases` (protecting prefixed paths and `.bak` while rewriting trailing `.`), applied across all rendered Markdown item fields, kept JSON `Location` raw with `rule_aliases` contract documented.
  - `A-005`, `A-006` (Medium): Prevented absolute external host paths from entering LLM prompts (`BuildManifestSummary`/`InlinePack`), used cwd-relative or `<external>/NN-base` fallback for reports, and mandated single-line sanitization on BOTH in-repo and external `DisplayPath` branches.
  - `A-010`, `A-011`, `A-012`, `A-013`, `A-014`, `A-015`, `A-018` (Concerns/Obs): Specified C-unquoting/tab/rename parsing in `parseDiffTouchedPaths`, explicit filtered-walk partition invariant + negative trust-boundary test, non-recursive `touchedDirs` + root-file test, mandatory single-line sanitization for `UnansweredTaskQuestions`, `touchedFiles` populated only from `stageDiff` (no target double-staging), verified `meta/task.md` visibility in Stage 4, and added schema + `omitempty` tests.
