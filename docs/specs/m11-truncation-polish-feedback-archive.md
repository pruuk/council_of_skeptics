# Spec: M11 — Truncation-Aware Absence Claims, Report/Prompt Polish & Feedback Archive

- **Issue / Epic:** `#15` (Parent: `#13`)
- **Status:** `Approved`

## 1. Intent
Close the remaining field-calibration findings from `docs/field-feedback.md` (CritBench, ED DM Helper, DOGMud) and archive the Dec 8–9 feedback entries so v3 ships clean:
- Prevent false high-confidence "dead code / no callers" findings when Stage 1 staging is truncated (`Manifest.Truncations` non-empty).
- Prevent Stage 4 in no-tools/BAR reviews from downgrading proven in-spec defects by merging them with unverified `target_text_only` external-code speculations.
- Make `Verification Hint` immediately actionable directly under `Location`, and clearly label no-tools/BAR repo-check hints as `"For the author:"` checks.
- Catch HTTP route/handler contract changes reliably in `api-integration-contracts`.
- Give Claude Code callers clear `wait_seconds` guidance (`<= 90` to avoid host auto-backgrounding, derived from the `ED DM Helper` field entry where `120s` was auto-backgrounded), document `skeptics_estimate` preflight and passing plans/specs in `rules` for CAR of planned work, and archive Dec 8–9 entries from `docs/field-feedback.md` into `docs/field-feedback-archive.md` with explicit Fixed / Guidance / Declined statuses.

## 2. Verified Facts
- `internal/review/prompts.go` (`lines 29-49, 77-89, 200-230`) & `orchestrator.go` — `BuildManifestSummary` is passed as `evidenceContext` to Stage 2, Stage 3, **and** Stage 4 (`buildEvidenceContext`), and `Manifest.Truncations` are also forwarded in `Stage4PromptInput.Warnings`. `evidenceCalibrationPromptRules(toolsEnabled)` is shared by Stage 2, Stage 3, and Stage 4 system prompts; neither currently restricts absence/dead-code claims under truncation, nor instructs no-tools Stage 4 to keep proven `verified_source` in-spec defects separate from `target_text_only` external-code speculations.
- `internal/review/prompts.go` (`ValidateCharterPromptBudget`, `ValidateStage4PromptBudget`) — enforces `len(SystemPrompt) + len(Schema) <= 24 KiB` across all 12 built-in charters (Stage 2 & 3) and Stage 4 in both BAR and CAR.
- `internal/report/markdown.go` (`lines 248-279`) — `writeTierItems` currently prints `Location` → `Finding` → `Evidence` → `Failure Scenario` → `Impact` → `Recommendation` → `Verification Hint` → `Source Findings` → `Adjudication Rationale`.
- `internal/charter/builtin/api-integration-contracts.yaml` (`lines 11-28`) — currently lists `http.Handler`, `endpoint`, `api/`, `status code`, `openapi`, `swagger`, `protobuf`, `grpc`, `graphql`, `webhook`, `json_schema`, `schema_version`, `backward compatibility`, `breaking change`, `contract`, `mcp`, `proto/`, but omits common HTTP route/handler signals (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`).
- `internal/mcpserver/jobs.go` (`lines 22-30`) & `server.go` (`lines 231, 885`) — `defaultWaitSeconds = 45`, `maxWaitSeconds = 120`, and `runningNextAction` currently hardcodes literal numbers instead of formatting from named constants.
- `docs/mcp.md` — documents MCP tools and `wait_seconds`, but does not yet note `skeptics_estimate` as a zero-LLM preflight or passing plans/specs in `rules` for CAR reviews of planned work.
- `docs/field-feedback.md` — contains 6 live field entries from Dec 8–9, 2026 (`CritBench`, `ED DM Helper`, `DOGMud`), including the observation that Claude Code auto-backgrounds a `120s` `skeptics_get_review` call.

## 3. Prior Art & Unification Plan
- **Single truncation policy in `evidenceCalibrationPromptRules(toolsEnabled)` (`internal/review/prompts.go`):** Define the absence-claim phrase list once in the shared calibration fragment (evidence_basis + confidence + cite-truncation), have `BuildManifestSummary` emit a short neutral pointer to that rule when `len(m.Truncations) > 0`, and place the Stage 4-only Tier 2 placement clause exclusively in `BuildStage4SystemPrompt`.
- **Reuse `writeTierItems` (`internal/report/markdown.go`):** Move the existing `Verification Hint` bullet directly under `Location` inside the single tier renderer.
- **Named `wait_seconds` constants (`internal/mcpserver/jobs.go`, `server.go`):** Derive `runningNextAction` and the `wait_seconds` tool schema description from `defaultWaitSeconds` (`45`), `recommendedClaudeMaxWaitSeconds` (`90`), and `maxWaitSeconds` (`120`) so prose and bounds never drift.
- **Reuse `ValidateCharterPromptBudget` & `ValidateStage4PromptBudget`:** Existing 24 KiB budget guards automatically verify the prompt additions stay within Claude's flag budget.

## 4. User Rulings
- **Q:** v3 roadmap scope & pushback decisions (`docs/field-feedback.md` review) → **Ruling:** Approved M11 (`#15`) scope including archiving Dec 8–9 entries into `docs/field-feedback-archive.md` and resetting `docs/field-feedback.md` for new feedback; declined weakening the BAR `any` provenance guard, declined parsing file paths from freeform `task` prose, and declined adding a per-finding `test|design|prose` enum.

## 5. What the User Gets
- **Honest absence claims under truncated staging:** When a large repo hits the 16 MiB staging cap, reviewers and the adjudicator are instructed (via one canonical rule) that absence/dead-code claims must use `evidence_basis: "target_text_only"` (capped at `medium` confidence, citing the truncation) and be placed in Tier 2 (`concerns`) by Stage 4.
- **Cleaner BAR confidence calibration:** Stage 4 in no-tools/BAR reviews keeps proven `verified_source` in-spec defects separate from unverified `target_text_only` external-code speculations instead of merging them and triggering an unnecessary provenance downgrade.
- **Faster finding triage:** `Verification Hint` sits directly under `Location` (before `Finding`/`Evidence`/`Failure Scenario`), and no-tools/BAR repo-check hints are labeled `"For the author: ..."`.
- **Better HTTP API contract detection:** `api-integration-contracts` activates on HTTP route/handler code diffs (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`).
- **Clearer MCP guidance & clean feedback log:** Claude Code callers see explicit `<= 90` `wait_seconds` guidance derived from named constants; `docs/mcp.md` documents `skeptics_estimate` preflight and passing plans/specs in `rules` for CAR of planned work; Dec 8–9 field feedback is archived to `docs/field-feedback-archive.md` with Fixed / Guidance / Declined statuses, and declined items are summarized under `Standing themes` in the reset `docs/field-feedback.md`.

## 6. Design Outline

### 6.1 Truncation-Aware Absence Claims & BAR Merge Hygiene (`internal/review/prompts.go`)
- **`evidenceCalibrationPromptRules(toolsEnabled bool)`:**
  - Add ONE canonical **Truncation & absence claims** rule (no Tier wording here since Stage 2/3 have no tier field): when the manifest or warnings report staging/evidence truncation, any absence or dead-code claim (`"no callers"`, `"unused"`, `"dead code"`, `"never set"`, `"never called"`) MUST use `evidence_basis: "target_text_only"` (never `verified_source` or `high` confidence) and cite the staging truncation.
  - When `!toolsEnabled` (no-tools/BAR), refine the `verification_hint` rule so repo-check hints begin with `"For the author: "` (making clear the reviewer did not execute the grep).
- **`BuildManifestSummary(m evidence.Manifest)`:**
  - When `len(m.Truncations) > 0`, append a short neutral pointer right after listing truncations (no duplicated phrase list): `"Note: workspace is truncated; apply the Truncation & absence claims rule."`
- **`BuildStage4SystemPrompt(mode, toolsEnabled)`:**
  - In Tier 2 (`concerns`) rubric, note that absence/dead-code claims made over a truncated workspace belong in Tier 2 (`concerns`).
  - When `!toolsEnabled`, expand the duplicate-handling note to state: do NOT merge a proven `verified_source` in-spec defect with an unverified `target_text_only` external-code speculation; keep the proven defect separate from the Tier 2 concern.

### 6.2 `Verification Hint` Placement (`internal/report/markdown.go`)
- In `writeTierItems`: move the `if strings.TrimSpace(item.VerificationHint) != ""` bullet directly after `- **Location:**` (and before `- **Finding:**` / `- **Evidence:**`), deleting the old placement after `- **Recommendation:**` so each item emits at most one `Verification Hint` bullet.

### 6.3 `api-integration-contracts` Signals (`internal/charter/builtin/api-integration-contracts.yaml`)
- Add 5 HTTP route/handler signals: `routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`.
- Verify `charter.LoadBuiltins()` and `ValidateCharterPromptBudget` (`<= 24 KiB`) still pass.

### 6.4 MCP Guidance & `docs/mcp.md` (`internal/mcpserver/jobs.go`, `server.go`, `docs/mcp.md`)
- **`internal/mcpserver/jobs.go` & `server.go`:**
  - Define `recommendedClaudeMaxWaitSeconds = 90` alongside `defaultWaitSeconds = 45` and `maxWaitSeconds = 120`.
  - Format `runningNextAction` and `skeptics_get_review`'s `wait_seconds` schema description from those constants:
    `"Poll skeptics_get_review again with wait_seconds=45 (Claude Code: stay <= 90 to avoid host auto-backgrounding; Antigravity: up to 120)."`
  - In `skeptics_start_review` / `skeptics_review` `rules` description, add: `"For CAR reviews of planned work, pass the plan or spec file path here so reviewers can verify intentional-by-plan behavior."`
  - In `skeptics_estimate` description, note its use as a fast zero-LLM preflight.
- **`docs/mcp.md`:** Document `skeptics_estimate` as a preflight check, passing plan/spec files in `rules` for CAR of planned work, and Claude Code's `<= 90` `wait_seconds` guidance.

### 6.5 Archive `docs/field-feedback.md` (Executed Last in M11)
- Create `docs/field-feedback-archive.md` preserving all 6 Dec 8–9 entries verbatim, each annotated with a `**Resolution:**` line distinguishing `Fixed (M10 7ae3db1 / M11)`, `Addressed via guidance`, and `Declined (v3 ruling)`.
- Reset `docs/field-feedback.md` to the clean header, `How to add an entry` template, `## Standing themes` (recording the 3 intentionally declined v3 items so they aren't re-proposed blindly), and empty `## Entries` ready for new v3 field feedback.

## 7. Agent Post-Brainstorm Decisions
- **Single-source truncation policy + Stage 4 tier separation (`A-001`, `A-011`):** Keep the absence-claim phrase list strictly in `evidenceCalibrationPromptRules`, use a short neutral pointer in `BuildManifestSummary`, and keep Stage 4-only `Tier 2 (concerns)` wording in `BuildStage4SystemPrompt`.
- **Keep blanket truncation downgrade as intentional tradeoff (`A-010`):** Under a truncated workspace, demoting absence/dead-code claims to Tier 2 (`concerns`, still surfaced!) is safer than attempting brittle partial-scope inference over unseen files.
- **No unsolicited dismissal in BAR merge hygiene (`A-005`):** Instruct Stage 4 to keep proven `verified_source` in-spec defects separate from `target_text_only` speculations rather than telling it to dismiss them.

## 8. Scope / Out of Scope
- **In scope:** Single-source truncation absence-claim rule + manifest pointer + Stage 4 Tier 2 rubric note; no-tools Stage 4 merge-hygiene rule; no-tools `"For the author:"` hint labeling; moving `Verification Hint` directly under `Location` in Markdown; 5 HTTP route/handler signals in `api-integration-contracts.yaml`; constant-backed MCP `wait_seconds`/`rules`/preflight guidance + `docs/mcp.md`; archiving `docs/field-feedback.md` → `docs/field-feedback-archive.md` with explicit statuses and `Standing themes`.
- **Out of scope:** Deterministic keyword-matching of LLM prose for absence claims; weakening `enforceEvidenceBasisProvenance`; parsing file paths out of `task` prose; adding a `test|design|prose` schema enum.

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `ValidateCharterPromptBudget` (all 12 charters, Stage 2 & 3) and `ValidateStage4PromptBudget` verify all expanded prompts + schemas stay strictly `<= 24 KiB` in both BAR and CAR.
  - `charter.LoadBuiltins()` validates the updated `api-integration-contracts.yaml`.
  - `wait_seconds` range `[0, 120]` and default `45` remain enforced and derived from named constants.
- **Tests:**
  - `internal/review/prompts_test.go`:
    - Table-driven matrix over Stage 2/3/4 × `(BAR/tools=false, CAR/tools=false, CAR/tools=true)`: assert truncation absence-claim rule appears in ALL combinations; assert `"For the author:"` and merge-hygiene appear when `!toolsEnabled` and are **absent** when `toolsEnabled == true`; assert `"Tier 2"` does NOT appear in Stage 2/3 prompts.
    - `BuildManifestSummary` test: truncation pointer appears when `len(Truncations) > 0` and is absent when `0`; Stage 4 user prompt built with truncated manifest contains both `Staging truncations:` and the pointer note.
    - `ValidateCharterPromptBudget` & `ValidateStage4PromptBudget` (`<= 24 KiB`).
  - `internal/report/report_test.go`:
    - Assert `strings.Count(md, "- **Verification Hint:**")` equals `1` per item, exact line immediately after `- **Location:**` is `- **Verification Hint:**`, and empty-hint case renders `- **Finding:**` directly after `- **Location:**`.
  - `internal/estimator/estimator_test.go`:
    - Per-signal isolated table test covering ALL 5 new signals (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`) individually with zero pre-existing signals, paired with a baseline fixture without the signal proving activation is strictly due to that signal; plus a representative spec fixture that previously did not activate `api-integration-contracts` confirming the 5 new signals do not trigger it.
  - `internal/mcpserver/jobs_test.go` & `server_test.go`:
    - Assert updated `next_action` and tool descriptions (`rules` plan/spec hint, `wait_seconds` `<= 90` note, `skeptics_estimate` preflight) plus `wait_seconds` boundary tests (`-1`, `0`, `90`, `120`, `121`, omitted).
  - Archive migration check: verify `docs/field-feedback-archive.md` contains all 6 `### 2026-12-` entry headings, each with a `**Resolution:**` line, and `docs/field-feedback.md` `## Entries` is empty with `## Standing themes` populated.

## 10. Definition of Done
- [ ] Stage 2/3/4 prompts (across BAR and CAR) include the single-source truncation absence-claim rule (with Tier 2 placement in Stage 4 only), truncated `BuildManifestSummary` outputs include the neutral truncation pointer note, and no-tools Stage 4 prompts explicitly forbid merging proven `verified_source` in-spec defects with `target_text_only` external-code speculations — all within the 24 KiB prompt+schema budget.
- [ ] Markdown reports render exactly one `- **Verification Hint:**` bullet directly under `- **Location:**` (before `Finding`/`Evidence`/`Failure Scenario`), omitting it cleanly when empty.
- [ ] All 5 new signals (`routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`) activate `api-integration-contracts` in isolated code-diff fixtures and do not trigger a representative spec fixture that previously did not activate the charter.
- [ ] Constant-backed MCP `next_action`, tool descriptions, and `docs/mcp.md` document Claude Code's `<= 90` `wait_seconds` guidance, `skeptics_estimate` preflight, and passing plans/specs in `rules` for CAR of planned work.
- [ ] All 6 Dec 8–9 entries are archived in `docs/field-feedback-archive.md` with explicit Fixed / Guidance / Declined resolutions, and `docs/field-feedback.md` is reset cleanly with `Standing themes` populated and `## Entries` empty.
