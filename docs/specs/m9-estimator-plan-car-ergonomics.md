# Spec: M9 — Estimator Signal Quality, Plan CAR Mode & Report Ergonomics

- **Issue / Epic:** `#12` (Parent: `#9`)
- **Status:** `Approved`

## 1. Intent
Complete the v2 calibration roadmap (`L4`, `L18`, `L21`, `L22`) so that:
- Estimator specialist selection on specs/plans stops firing noisily on single stray prose words, explains *where* each matched signal came from (`skeptics_estimate` match context), and always selects `ruleset-compliance` when the user explicitly passed `--rules` even under tight `--max-reviewers`.
- Implementation plans referencing a live repository seamlessly enter **Plan CAR** (`TargetSpec` + `ModeCAR`) when `--repo` is explicitly passed under `--mode auto`, enabling read-only repo verification without requiring `--diff` or manual `--mode car` overrides.
- Markdown and JSON reports are immediately scannable by humans and coding agents: concise `title` headings, a top-of-report Triage Summary Table, human-readable durations, and charter attribution on `Source Findings`.

## 2. Verified Facts
- `internal/estimator/classify.go` — `ClassifyInputs(targets, diffSpec)` inspects only `targets` and `diffSpec` (not `repoRoot`), returning `TargetSpec` + `ModeBAR` whenever `diffSpec == ""` and all targets are doc/spec files (`.md`, `.txt`, etc.).
- `internal/service/service.go` & `bootstrap.go` — `ResolveEffectiveMode` and `bootstrap` call `estimator.ClassifyInputs(targets, diffSpec)`; `RepoRoot` is passed raw/undefaulted from CLI (`review`, `estimate`) and MCP (`server.go`, `jobs.go`), and `bootstrap.go:240` defaults `effectiveRepoRoot` to `"."` **only after** `effectiveMode == evidence.ModeCAR` is already resolved.
- `internal/estimator/estimate.go` (`lines 83-118`) — `Estimate` scans **only** `RoleTarget`, `RoleDiff`, and `RoleTask`; `RoleRules`, `RoleContext`, and `RoleRepo` are already explicitly excluded (`continue`) from both signal matching and Tier 1 `.skeptics/` path extraction.
- `internal/evidence/stage.go` & `secrets.go` — Stage 1 `evidence.Stage` runs `RedactSecrets` on every file **before** writing it to the staged workspace, so `Estimate`'s prefix read operates strictly on already-redacted staged content.
- `internal/estimator/signals.go` & `estimate.go` — `matchSignal` returns a bare `bool` (no sample match context), scores every specialist equally by `len(matchedByID[c.ID])` with a threshold of `>= 1` regardless of `TargetKind`, and puts `ruleset-compliance` in Tier 2 Core (where tight `--max-reviewers` caps or Tier 1 security triggers can displace it even when `metrics.HasRules == true`).
- `internal/review/types.go`, `schemas.go`, `validate.go`, `normalize.go` — `AdjudicatedItem` currently has `Finding` (often a multi-sentence paragraph) and `SourceFindingIDs []string` (bare `F-*` / `S3-*` IDs without charter attribution); `Result` does not currently carry `SourceCharterByID`; `ValidateStage4PromptBudget` enforces `len(BuildStage4SystemPrompt) + len(Stage4Schema) <= 24 KiB`.
- `internal/report/markdown.go` & `json.go` — `RenderMarkdown` prints `- **Duration:** %dms`, has no top-of-report triage table, prints `### A-001: <full Finding>`, and prints `- **Source Findings:** \`F-001, S3-001\`` without charter names; `RenderJSON` emits `schema_version: 1`.

## 3. Prior Art & Unification Plan
- **Extend `ClassifyInputs` (`internal/estimator/classify.go`):** Add `ClassifyInputsWithRepo(targets, diffSpec, repoRoot)` as the single canonical classifier (with `ClassifyInputs(targets, diffSpec)` delegating with `""`), used by `service.ResolveEffectiveMode`, `service.Estimate`, and `service.Review` so CLI and MCP share identical Plan CAR auto-selection logic.
- **Extend `matchSignal` (`internal/estimator/signals.go`):** Return structured match metadata (`matched bool`, `isPath bool`, `sample string`) from the single existing signal matcher in one pass over already-redacted staged target/diff/task chunks, deriving `Result.SignalContexts` from per-selection matches via one deduplication helper.
- **Reuse `validateRequiredText` (`internal/review/validate.go`) & one `MaxTitleRunes = 120` constant:** Validate `AdjudicatedItem.Title` using one rune-based constant across prompt, validator, and fallback truncation.
- **One `itemHeadline(item review.AdjudicatedItem) string` helper (`internal/report/markdown.go`):** Used by both `### A-001: <headline>` and the Triage Summary Table so headings and table rows never diverge.
- **Reuse `NormalizeResult` (`internal/review/normalize.go`):** Deep-clone `SourceCharterByID` in `NormalizeResult`.
- **Reuse `escapeTableCell` (`internal/report/markdown.go`):** Escape all Triage Summary Table cells through the existing table-cell replacer.

## 4. User Rulings
- **Q:** L22 — How should Plan CAR mode activate for implementation plans referencing a live repo?
  → **Ruling:** Auto-select Plan CAR (`TargetSpec` + `ModeCAR`) whenever `--repo` is explicitly passed alongside spec/plan target(s) in `--mode auto` (omitting `--repo` keeps blind `ModeBAR`); explicit `--mode bar` always stays blind even if `--repo` is provided.
- **Q:** L4 — How strictly should Estimator tighten prose activation signals on `spec` targets?
  → **Ruling:** On `spec` targets, require `>= 2` distinct signal matches (or at least 1 path match) to activate a specialist (keeping `>= 1` on `code` targets), and return short sample match context per matched signal in `skeptics_estimate`.
- **Q:** L21 — Dedicated `title` field on Stage 4 `AdjudicatedItem` vs. render-time truncation?
  → **Ruling:** Add a concise `title` field to Stage 4 `AdjudicatedItem` (used in Markdown headings `### A-001: <title>` and the top-of-report Triage Summary Table, with full `finding` rendered below and truncated-`finding` fallback when `title` is empty).

## 5. What the User Gets
- **Cleaner specialist selection & transparent `skeptics_estimate` (`L4`):** Single stray prose words in a spec/plan no longer pull in irrelevant specialists; specialists on `spec` targets activate only with `>= 2` distinct signals (or a path match), and `skeptics_estimate` shows a short redacted sample match context (`path:...` or `file:line: snippet`) explaining why each signal matched.
- **Guaranteed ruleset coverage (`L18`):** Whenever `--rules` are provided (`metrics.HasRules == true`), `ruleset-compliance` is promoted to the very first slot of Tier 1 ahead of `.skeptics/` triggers and `--max-reviewers` capping so explicit rule checks are never dropped—even at `--max-reviewers 1`.
- **Seamless Plan CAR (`L22`):** Passing `--target docs/plans/my-plan.md --repo .` with `--mode auto` automatically runs `ModeCAR` with `TargetKind = TargetSpec` — staging both the plan (`RoleTarget`) and read-only repo context (`RoleRepo`, excluded from estimator signal scanning) so reviewers verify code references directly against source files without repo paths polluting specialist selection.
- **Scannable, executive-ready reports (`L21`):**
  - Top-of-report **Triage Summary** table right after Run Metadata / Warnings (whenever at least 1 item exists) listing all Findings, Concerns, and Observations (`ID | Tier | Severity | Confidence | Basis | Title | Location`).
  - Concise `### A-001: <title>` headings with full `- **Finding:** ...` body below.
  - Human-readable duration (`5m 07s` / `48.2s` / `320ms` instead of `306755ms`).
  - Charter attribution on every `Source Findings` line and `Dismissed Candidates` row (e.g., `` `F-005 (security-abuse), S3-001 (hostile-generalist)` ``) and additive `source_charters` map in `schema_version: 1` JSON.

## 6. Design Outline

### 6.1 Estimator Signal Weighting, Thresholds & Match Context (`L4`)
- **Role-Scoping Invariant (explicitly preserved for Plan CAR):**
  - Only `RoleTarget`, `RoleDiff`, and `RoleTask` contribute activation signals and Tier 1 `.skeptics/` path triggers; `RoleRepo`, `RoleContext`, and `RoleRules` remain strictly excluded from estimator signal scanning so staging a live repo in Plan CAR never pollutes specialist selection or triggers `.skeptics/` from unrelated repo files.
- **Signal Match Metadata (`internal/estimator/types.go`, `signals.go`):**
  - Add `SignalMatch` (`Signal string`, `Kind string` `"path"|"content"`, `Context string` sanitized to single-line with control chars stripped and bounded to `<= 120` runes).
  - Track per-file scanned chunks (from the already-redacted staged files, strictly within the existing `64 KiB/file`, `512 KiB` total caps) so `matchSignalWithContext` returns `isPath` and the first matching `<relPath>:<line>: <trimmed snippet>` (or `path:<relPath>` for path/segment matches) in a single pass with zero extra disk I/O.
  - Attach `SignalContexts []SignalMatch` (`omitempty` when empty) to `estimator.Selection` (one deduplicated entry per distinct matched signal, sorted by signal name) and derive `estimator.Result.SignalContexts` deterministically from selections via one helper. Surface `signal_contexts` in `service.EstimateResult`, CLI `estimate`, and MCP `skeptics_estimate`.
- **Target-Kind-Aware Activation Threshold & Spec Weighted Scoring (`internal/estimator/estimate.go`):**
  - For Tier 3 Specialists:
    - On `TargetCode`: activate when `len(matched) >= 1` and score by `len(matched)` (preserving existing code-review sensitivity and ranking unchanged).
    - On `TargetSpec`: activate only when `hasPathMatch || len(matched) >= 2` (distinct signals, never repeated occurrences of the same keyword), and score by `pathMatches*2 + contentMatches` (falling back to repo-source priority, then canonical catalog order). If a specialist matched only 1 content-only signal on `TargetSpec`, record it in `Skipped` with reason `"below spec signal threshold (1 content match; need >= 2 or path match)"` while preserving its `MatchedSignals` and `SignalContexts`.

### 6.2 Tier 1 Promotion for Explicit `--rules` (`L18`)
- **Explicit Tier 1 Ordering (`internal/estimator/estimate.go`):**
  - Order Tier 1 deterministically ahead of Tier 2 Core and `--max-reviewers` capping:
    1. When `metrics.HasRules == true`: add `ruleset-compliance` **first** with reason `"tier 1 ruleset trigger (--rules provided)"` (guarantees selection even at `--max-reviewers 1` when `.skeptics/` is also touched).
    2. When `touchesSkepticsConfig(extractedPaths)` is true: add `security-abuse` and `ruleset-compliance` (deduplicated automatically by `addCandidate`).
  - When `metrics.HasRules == false`: `ruleset-compliance` is NOT promoted to Tier 1 and remains governed by existing Tier 2 rules.

### 6.3 Plan CAR Auto-Selection (`L22`)
- **Single Canonical Classifier (`internal/estimator/classify.go`, `internal/service/service.go`, `bootstrap.go`):**
  - Add `ClassifyInputsWithRepo(targets []string, diffSpec, repoRoot string) (InputClassification, error)` (with `ClassifyInputs(targets, diffSpec)` delegating with `""`):
    - Reject whitespace-only non-empty `repoRoot` with `secerr.ErrValidation`.
    - If `diffSpec != ""` → `TargetCode` + `ModeCAR` (unchanged).
    - If any target is a code file/dir → `TargetCode` + `ModeCAR` (unchanged).
    - Otherwise (`TargetSpec`): if `repoRoot != ""` (raw, undefaulted user input) → `TargetSpec` + `ModeCAR` (**Plan CAR**); else → `TargetSpec` + `ModeBAR` (blind BAR, unchanged).
  - **Provenance & Defaulting Invariant:** CLI (`review`, `estimate`) and MCP (`server.go`, `jobs.go`) MUST pass the raw, undefaulted `RepoRoot` (`""` when omitted) into `service`, which classifies before `bootstrap.go` ever applies the `"."` CAR fallback.
  - **Explicit Mode Precedence:**
    - `--mode bar` ALWAYS forces `ModeBAR` even if `--repo` is provided (BAR isolation preserved; `--repo` never staged).
    - `--mode car` ALWAYS forces `ModeCAR` (defaulting `--repo` to `"."` after mode resolution).
    - `--mode auto` uses `RecommendedMode` from `ClassifyInputsWithRepo`.
  - **MCP Tool Descriptions (`internal/mcpserver/server.go`):** Document that passing `repo` with spec/plan `targets` under `mode: "auto"` automatically activates Plan CAR.

### 6.4 Report Readability & Calibration Ergonomics (`L21`)
- **Stage 4 `title` Field (`internal/review/types.go`, `schemas.go`, `validate.go`, `prompts.go`):**
  - Export `MaxTitleRunes = 120` as the single rune-based constant used across prompt, validator, and fallback truncation.
  - Add `Title string` (`json:"title"`) to `AdjudicatedItem` (Stage 4 only; Stage 2 & Stage 3 `Finding` unchanged).
  - Require `"title": {"type": "string", "minLength": 1}` in `Stage4Schema` (`findings`, `concerns`, `observations`).
  - Validate `item.Title` in `validateAdjudicatedTier`: non-blank, non-placeholder, `utf8.RuneCountInString(title) <= MaxTitleRunes`, and reject `\r`, `\n`, or ASCII control chars (`< 0x20` or `0x7f`) so untrusted content cannot inject Markdown structure into headings.
  - Instruct Stage 4 in `BuildStage4SystemPrompt` to write a concise, single-line `title` (`<= 120` characters) and put the detailed explanation in `finding`.
  - Verify `ValidateStage4PromptBudget` (`<= 24 KiB`) passes in both BAR and CAR.
- **Charter Attribution on `Source Findings` (`internal/review/types.go`, `orchestrator.go`, `normalize.go`):**
  - Add `SourceCharterByID map[string]string` (`json:"source_charters,omitempty"`) to `review.Result` (populated in `Run()` from every `F-*` and `S3-*` finding; deep-cloned in `NormalizeResult`, omitted when empty).
  - Add additive `SourceCharters map[string]string` (`json:"source_charters,omitempty"`) to `report.JSONReport` (`schema_version: 1`).
  - In `RenderMarkdown`: format each ID as `F-001 (security-abuse)` when present in `SourceCharterByID` and fall back to bare `F-001` when missing (never `F-001 ()`), in both `Source Findings` and `Dismissed Candidates`.
- **Top-of-Report Triage Summary Table, Shared `itemHeadline`, & Human-Readable Duration (`internal/report/markdown.go`):**
  - Add `formatDuration(d time.Duration) string` rounding to display precision **before** selecting the bucket:
    - `< 1s` (after rounding to ms) → `%dms` (e.g., `0ms`, `320ms`, `999ms`)
    - `< 60s` (after rounding to 0.1s) → `%.1fs` (e.g., `1.0s`, `48.2s`; `59.95s` rounds to `60.0s` → promoted to `1m 00s`!)
    - `< 1h` (after rounding to 1s) → `%dm %02ds` (e.g., `5m 07s`; `3599.9s` rounds to `3600s` → promoted to `1h 00m 00s`!)
    - `>= 1h` → `%dh %02dm %02ds` (e.g., `1h 02m 05s`).
    - Keep `duration_ms` unchanged in `JSONReport`.
  - Add one `itemHeadline(item review.AdjudicatedItem) string` helper: returns single-line sanitized `item.Title` when non-empty, or single-line collapsed `TruncateRunes(item.Finding, review.MaxTitleRunes)` when empty.
  - Render `## Triage Summary` immediately after `## Run Metadata` (and `### Warnings`, if any) whenever `len(Findings)+len(Concerns)+len(Observations) > 0`:
    `| ID | Tier | Severity | Confidence | Basis | Title | Location |`
    (all cells escaped via `escapeTableCell`, using `itemHeadline(item)`).
  - In `writeTierItems`: render `### A-001: <itemHeadline(item)>`, and when `strings.TrimSpace(item.Title) != ""` render `- **Finding:** <item.Finding>` right after `- **Location:**` so full detail is preserved.

## 7. Agent Post-Brainstorm Decisions
- **Keep `Stage2Schema` and `Stage3Schema` untouched for `title`:** Adding `title` strictly to Stage 4 `AdjudicatedItem` delivers the full executive-summary UX without increasing Stage 2/3 token usage or repair risk.
- **Single rune-based `MaxTitleRunes = 120` + control-char rejection:** Per BAR findings `A-002` and `A-010`, unifying prompt, validator, and fallback on runes prevents multibyte repair loops and rejects `\n`/`\r` Markdown heading injection.
- **Restrict 2:1 path weighting strictly to `TargetSpec`:** Per BAR finding `A-001`, keeping `TargetCode` scoring at `len(matched)` preserves existing code-review ranking without unrequested drift.
- **Tier 1 `HasRules` first:** Per BAR finding `A-005`, placing `HasRules`-driven `ruleset-compliance` ahead of `.skeptics/` triggers guarantees selection even at `--max-reviewers 1`.

## 8. Scope / Out of Scope
- **In scope:**
  - `L4`: Role-scoped `TargetSpec` specialist threshold (`>= 2` distinct signals or path match; `>= 1` unchanged on `TargetCode`), `TargetSpec` weighted scoring (`path*2 + content`), and bounded redacted `SignalContexts` in `estimator`, `service`, CLI `estimate`, and MCP `skeptics_estimate`.
  - `L18`: Tier 1 first-slot promotion of `ruleset-compliance` when `metrics.HasRules == true`.
  - `L22`: `ClassifyInputsWithRepo` Plan CAR auto-selection (`TargetSpec` + `ModeCAR`) when raw `--repo` is explicitly passed with spec/plan targets under `--mode auto`, preserving blind `ModeBAR` when `--repo` is omitted or `--mode bar` is explicit.
  - `L21`: Stage 4 `AdjudicatedItem.Title` (`<= MaxTitleRunes` = 120 runes, single-line), shared `itemHeadline`, top-of-report Triage Summary Table, boundary-safe `formatDuration`, and charter attribution on `Source Findings` + `Dismissed` (with additive `source_charters` in `schema_version: 1` JSON).
- **Out of scope:**
  - Bumping JSON `SchemaVersion` from `1`.
  - Adding `title` to Stage 2/3 `Finding`.
  - Changing Stage 1 staging caps or secret redaction rules.

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `Stage4Schema` requires `title` (`minLength: 1`); `validateAdjudicatedTier` enforces non-placeholder, `<= MaxTitleRunes` (120 runes), and zero `\r`/`\n`/control chars; `ValidateStage4PromptBudget` verifies Stage 4 prompt + schema stays `<= 24 KiB` in BAR and CAR.
  - `SignalMatch.Context` sanitized to single-line and bounded `<= 120` runes; reads strictly from already-redacted staged `RoleTarget`/`RoleDiff`/`RoleTask` within `64 KiB/file` and `512 KiB` total caps.
  - `ClassifyInputsWithRepo` rejects whitespace-only `repoRoot` (`secerr.ErrValidation`); BAR isolation invariant ensures `--mode bar --target plan.md --repo .` and `--mode auto --target plan.md` (no `--repo`) both stay `ModeBAR` with zero `RoleRepo` files.
  - `NormalizeResult` deep-clones `SourceCharterByID`.
- **Tests:**
  - `internal/estimator`:
    - `TargetSpec` distinct-signal threshold: 1 content signal repeated across multiple lines & files → skipped (`"below spec signal threshold..."`) with 1 `SignalContexts` entry; 2 distinct signals OR 1 path signal → selected; `TargetCode` with 1 signal → selected.
    - `TargetSpec` 2:1 weighted scoring boundaries: 1 path vs 1 content (path wins even when catalog favors content), 1 path vs 2 content (tie → fallback), 1 path vs 3 content (content wins); `TargetCode` ranking preserved unchanged.
    - `matchSignalWithContext` table tests: line > 120 runes, CRLF/multiline, multibyte rune at cut boundary, signal beyond 64 KiB prefix (no match), and secret line redacted via Stage 1.
    - Plan CAR role-scoping test: `ModeCAR` + `TargetSpec` where `RoleRepo` contains specialist paths (`internal/auth/`) and `skeptics.yaml` → neither activates specialists nor fires Tier 1.
    - `L18` Tier 1 `--rules` promotion: `--max-reviewers 1` with BOTH `--rules` and `.skeptics/` selects `ruleset-compliance`; negative case with `HasRules == false` does not promote `ruleset-compliance`.
    - `L22` `ClassifyInputsWithRepo` matrix: `(spec, "", "") -> BAR`, `(spec, "", repo) -> TargetSpec + CAR`, `(spec, "", "   ") -> ErrValidation`, `(code, "", "") -> TargetCode + CAR`, `(spec, diff, "") -> TargetCode + CAR`.
  - `internal/service`, `internal/cli`, `internal/mcpserver`:
    - End-to-end Plan CAR vs. blind BAR matrix across CLI `review`, CLI `estimate`, and MCP (`mode: auto` + spec + explicit `repo` → `ModeCAR` with `RoleRepo`; `mode: auto` + spec + omitted `repo` → `ModeBAR` with zero `RoleRepo`; `mode: bar` + spec + explicit `repo` → `ModeBAR` with zero `RoleRepo`).
    - `skeptics_estimate` output includes `signal_contexts`.
  - `internal/review`:
    - `ValidateStage4` accepts `title` at exact `120` runes (including multibyte UTF-8), rejects `121` runes, rejects blank/placeholder, and rejects `\n`/`\r`/control chars.
    - `Run()` populates `SourceCharterByID` for both `F-*` and `S3-*`; `NormalizeResult` deep-clones `SourceCharterByID` (mutating clone leaves original unchanged).
    - `ValidateStage4PromptBudget` passes `<= 24 KiB` in BAR and CAR.
  - `internal/report`:
    - Triage Summary Table rendering (present when `>= 1` item, omitted when `0` items) & pipe/newline escaping; `itemHeadline` shared across heading & table (with empty-`title` fallback); `- **Finding:**` body present when `Title != ""`.
    - `formatDuration` rounding boundaries: `0ms`, `320ms`, `999ms`, `1s`, `48.2s`, `59.95s` (`1m 00s`), `60s`, `299.6s` (`5m 00s`), `3599.9s` (`1h 00m 00s`), `3600s` (`1h 00m 00s`), `1h 02m 05s`.
    - Charter attribution on `Source Findings` & `Dismissed`, missing-charter bare-ID fallback (no `()`), and `schema_version: 1` JSON `title` + `source_charters` (omitted when empty).
  - Advisory live Plan CAR smoke test running `go run ./cmd/skeptics` (or built binary) on a real plan with `--repo .` under `--mode auto`.

## 10. Definition of Done
- [ ] Running `skeptics estimate --target <spec.md>` does not activate specialists on a single stray (or repeated) prose keyword, reports redacted sample match context (`file:line` or `path:...`) for every matched signal, ignores `RoleRepo` paths/content in Plan CAR, and always selects `ruleset-compliance` when `--rules` is provided even at `--max-reviewers 1`.
- [ ] Running `skeptics review --target <plan.md> --repo .` under default `--mode auto` seamlessly executes **Plan CAR** (`TargetSpec` + `ModeCAR`) with read-only repo access, while omitting `--repo` (across CLI `review`, CLI `estimate`, and MCP) or passing `--mode bar` remains strictly blind `ModeBAR`.
- [ ] Whenever at least 1 finding/concern/observation exists, Markdown reports render a scannable `## Triage Summary` table immediately after `## Run Metadata` / Warnings, alongside human-readable duration, concise `### A-001: <title>` headings, and charter-attributed `Source Findings`, while `schema_version: 1` JSON remains strictly backward-compatible.
- [ ] Deterministic unit/integration tests verify Stage 4 `title` validation (including exact 120-rune and multibyte boundaries) within the 24 KiB budget, complemented by a clean live Plan CAR smoke test.
