# Spec: M8 — Protocol, Adjudication, Challenge & Charter Quality

- **Issue / Epic:** `#11` (Parent: `#9`)
- **Status:** `Approved`

## 1. Intent
Close the review-quality and calibration gaps exposed by live DOGMud reviews (`L7`, `L10`, `L11`, `L12`, `L14`–`L17`, `L19`, `L20`) so that:
- New defects discovered during Stage 3 cross-checking are adjudicated first-class (`S3-*`) instead of trapped in Blind Spots.
- Flawed or over-engineered recommendations get challenged during Stage 3 before reaching the user.
- Findings cannot claim `high` confidence when relying on unverified assumptions about unshown source code (`evidence_basis: "target_text_only"`), cannot assert uncounted prevalence, and clearly separate shipped/reachable impact from theoretical impact.
- Every adjudicated item carries a concrete `verification_hint` so an implementing agent or human can settle claims rapidly without pressuring no-tools reviewers to fabricate repo lines.
- Built-in charters catch oversized plans that should be split (`architecture-anti-sprawl` / `intent-requirements`), verify test plans on specs/plans (`test-integrity`), prefer simplification over adding layers, and classify duplicated core invariants consistently.

## 2. Verified Facts
- `internal/review/schemas.go` — `Stage2Schema`, `Stage3Schema`, and `Stage4Schema` are minified JSON Schemas using strict `additionalProperties: false` and explicit `required` arrays; `ValidateCharterPromptBudget` in `internal/review/prompts.go` enforces `len(SystemPrompt) + len(JSONSchema) <= provider.MaxClaudeFlagBytes` (24 KiB) for Stage 2 and Stage 3 charter prompts, but does not yet check `BuildStage4SystemPrompt` + `Stage4Schema`.
- `internal/review/types.go` & `internal/review/validate.go` — `Stage3Output` currently holds only `Challenges []Challenge` referencing existing Stage 2 `F-*` IDs; `ValidateStage4` enforces a strict 1-to-1 partition over `validFindingIDs` (`F-*`) across `findings`, `concerns`, `observations`, and `dismissed`, with a zero-finding invariant when `len(validFindingIDs) == 0`.
- `internal/review/orchestrator.go` — `Run()` runs Stage 2 → `sortAndIndexFindings` (`F-001..`) → Stage 3 (skipped when 0 Stage 2 findings or `< 2` valid Stage 2 reviewers) → Stage 4 (`runStage4`) → `enforceDegradationAudit` → `NormalizeResult`.
- `internal/review/prompts.go` — `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, and `BuildStage4SystemPrompt` own all protocol-level rules; `Stage4PromptInput` serializes `selected_charters`, `stage2_findings`, `stage3_challenges`, `flagged_outputs`, `warnings`, `stage2_timed_out`, and `stage3_timed_out`.
- `internal/report/markdown.go` & `internal/report/json.go` — `RenderMarkdown` renders 3 tiers via `writeTierItems` (`Severity`, `Confidence`, `Category`, `Location`, `Evidence`, `Failure Scenario`, `Impact`, `Recommendation`, `Source Findings`, `Adjudication Rationale`); `RenderJSON` emits `schema_version: 1` with `AdjudicatedItem` directly serialized (no `omitempty` on core fields) and both renderers call `review.NormalizeResult` defensively.
- `internal/charter/builtin/test-integrity.yaml` — currently declares `group: core` and `targets: code`, so `CompatibleWith("bar", TargetSpec)` returns `false`.
- `internal/estimator/estimate.go` — Tier 2 Core baseline currently hardcodes charter IDs per `(mode, targetKind)` separately from `charter.SelectForTarget`, omitting `test-integrity` for `TargetSpec` and `ModeBAR && TargetCode`.
- `internal/charter/builtin/architecture-anti-sprawl.yaml` & `intent-requirements.yaml` — neither currently has a checklist item to flag oversized/monolithic plans that should be split into smaller milestones.

## 3. Prior Art & Unification Plan
- **Reuse `Finding` struct & `validateFindingFields` (`internal/review/types.go`, `validate.go`):** Stage 3 `new_findings` reuse the exact same `Finding` shape and `validateFindingFields` validator as Stage 2 findings rather than introducing a parallel finding struct.
- **Reuse `sortAndIndexFindings` (`internal/review/orchestrator.go`):** Parameterize the existing deterministic finding indexer with an ID prefix (`"F"` for Stage 2, `"S3"` for Stage 3) instead of duplicating sort/indexing logic.
- **Reuse `ValidateStage4` strict partition (`internal/review/validate.go`):** Feed the union of Stage 2 `F-*` IDs and Stage 3 `S3-*` IDs into `validFindingIDs` so Stage 4's existing partition invariant covers promoted Stage 3 findings automatically with zero parallel adjudication path.
- **Single-owner confidence calibration in `NormalizeResult` (`internal/review/normalize.go`):** `NormalizeResult` is the sole, idempotent, side-effect-free owner of the `target_text_only` + `high` → `medium` cap. `Run()` calls provenance enforcement (`enforceEvidenceBasisProvenance`) once before `NormalizeResult` and logs a single run warning for capped items; `RenderMarkdown`, `RenderJSON`, `CheckFailOn`, and MCP all observe the exact same normalized `Result` without duplicating policy in `internal/report`.
- **Unify Core baseline selection (`internal/charter`, `internal/estimator/estimate.go`):** Derive Estimator Tier 2 Core candidates from `charter.SelectForTarget` (compatible `GroupCore` charters in canonical catalog order, applying only the existing `ruleset-compliance` conditional rule) instead of maintaining a second hardcoded core charter list in `estimate.go`, backed by a mode × target parity test.
- **Reuse `writeTierItems` (`internal/report/markdown.go`):** Render `Evidence Basis` and `Verification Hint` in the single shared tier renderer.

## 4. User Rulings
- **Q:** L17 — Should enabling `test-integrity` on specs/plans (`targets: both`) put it in the default BAR core panel (5 core charters, matching CAR) or keep BAR core at 4?
  → **Ruling:** Default BAR core panel (5 core charters, matching CAR) so weak test plans are caught on every spec/plan review.
- **Q:** L12 — Should Stage 3 challenge flawed recommendations using the existing 4 stances (`support`, `challenge`, `extend`, `shared_root_cause`) or add a 5th stance `challenge_recommendation`?
  → **Ruling:** Keep the existing 4 stances and add explicit prompt rules instructing Stage 3 reviewers to challenge flawed, breaking, or over-engineered recommendations via `challenge`/`extend`.
- **Q:** L10 & L14 — Should we add structured `verification_hint` + `evidence_basis` (`verified_source | target_text_only`) with a deterministic guard capping `target_text_only` at `medium` confidence, or keep L10 prompt-only?
  → **Ruling:** Add both `verification_hint` and `evidence_basis` (`verified_source | target_text_only`) with a deterministic guard capping `target_text_only` claims at `medium` confidence.

## 5. What the User Gets
- **Promoted Stage 3 discoveries (`S3-*`):** When a Stage 3 reviewer uncovers a new cross-finding defect or emergent interaction, it is indexed as `S3-001..` (bounded per-reviewer and globally) and adjudicated in Stage 4 into Findings / Concerns / Observations / Dismissed instead of being stranded in Blind Spots.
- **Safer recommendations (L12, L19):** Stage 3 explicitly challenges recommendations that would break invariants or add unnecessary complexity, and Stage 2/4 prompts prioritize simplification/deletion over adding new abstractions.
- **Provenance-enforced confidence & calibrated impact (L10, L11, L15):**
  - `verified_source` vs. `target_text_only` is clearly defined for both code and prose targets.
  - Stage 4 cannot silently upgrade a `target_text_only` source finding to `verified_source`, and any `target_text_only` item is deterministically capped at `medium` confidence in `Result`, Markdown, and JSON.
  - Uncounted prevalence must be marked `"frequency unknown"`; shipped/reachable impact is distinguished from theoretical/future impact.
- **Mode-appropriate verification hints (L14):** Every adjudicated finding, concern, and observation includes a `Verification Hint` (exact staged file/symbol/line in CAR, or framed section heading / concrete repo verification command in BAR without fabricating unshown lines).
- **Sharper built-in charters & unified core selection (L16, L17, L20):** `test-integrity` runs by default on BAR specs/plans (5 core charters) with zero drift between `charter.Select` and `estimator`; `architecture-anti-sprawl` and `intent-requirements` check whether a plan is oversized and should be split; Stage 4 applies an explicit severity/tier rubric with clear precedence.

## 6. Design Outline

### 6.1 Stage 3 New-Finding Promotion (`S3-*`) & Recommendation Challenges (L7, L12)
- **Schema & Types (`internal/review/schemas.go`, `types.go`):**
  - Extend `Stage3Output` with `new_findings` (array of `Finding`, optional and structurally permissive in `Stage3Schema` as `{"type": "array", "items": {"type": "object"}}` so `ValidateStage3` is the single owner of partial-failure-safe per-item validation and bounded caps without rejecting valid `challenges`).
  - Keep the 4 existing `ChallengeStance` enum values (`support`, `challenge`, `extend`, `shared_root_cause`).
- **Partial-Failure-Safe Validation (`internal/review/validate.go`):**
  - `ValidateStage3` validates `challenges` strictly (preserving existing failure/repair behavior for malformed challenges).
  - `ValidateStage3` validates `new_findings` independently per entry using the shared `validateFindingFields` helper: individually invalid entries or entries beyond `maxStage3NewFindings = 10` per reviewer are **dropped deterministically with warnings** rather than rejecting the reviewer's valid `challenges`!
- **Orchestrator Flow (`internal/review/orchestrator.go`):**
  - Collect valid Stage 3 `new_findings` across reviewers (tagging each with `CharterID`), deterministically sort via shared `sortAndIndexFindingsWithPrefix(..., "S3")`, and enforce a **global cap `maxTotalStage3NewFindings = 15`** (logging a warning if truncated) so large panels cannot blow up Stage 4 adjudication budgets.
  - Add all retained `S3-*` IDs to `validFindingIDs` before Stage 4 so `ValidateStage4` enforces the exact same strict 1-to-1 partition across both `F-*` and `S3-*` IDs.
  - Pass `Stage3NewFindings []IndexedFinding` in `Stage4PromptInput` (serialized as `stage3_new_findings` in the Stage 4 packet) and note in the Stage 4 prompt that `S3-*` items did not undergo Stage 3 peer challenge and should be scrutinized accordingly.
  - Preserve Stage 3 short-circuit behavior when Stage 2 produced `0` findings or `< 2` valid Stage 2 reviewers.
- **Stage 3 Prompt (`internal/review/prompts.go`):**
  - Instruct reviewers to challenge not only claims but also flawed, over-engineered, or regression-inducing **recommendations** ("what does this fix break?") using `challenge` or `extend`.
  - Instruct reviewers to emit `new_findings` **only** for genuinely new defects or cross-finding interactions revealed by combining anonymized Stage 2 findings (not duplicates of existing `F-*` items).

### 6.2 Evidence Basis, Provenance Enforcement, Deterministic Confidence Cap & Verification Hints (L10, L11, L14, L15)
- **Types & Schemas (`internal/review/types.go`, `schemas.go`):**
  - Add `EvidenceBasis` string type with 2-value wire enum:
    - `"verified_source"`: claim is directly proven by the framed target artifact itself (e.g., an internal contradiction, missing guard, or ambiguous contract in a staged spec/plan) **or** directly verified against staged repo source files via read-only workspace tools.
    - `"target_text_only"`: claim relies on the target's unverified assertions about external/unshown repo code, runtime behavior, or uncounted data not directly observed in the staged evidence.
  - Add `evidence_basis` (required enum) and `verification_hint` (required non-empty string) to `Finding` (Stage 2 & Stage 3 `new_findings`) and `AdjudicatedItem` (Stage 4 `findings`, `concerns`, `observations`).
  - **Mode-appropriate `verification_hint` guidance (`internal/review/prompts.go`):**
    - When `toolsEnabled == true` (CAR): cite the exact staged file/symbol/line or command to verify or refute the claim.
    - When `toolsEnabled == false` (BAR): cite the framed artifact section/heading OR describe the concrete repo/code check the author should run—explicitly forbid fabricating unshown repo file paths, line numbers, or counts.
- **Provenance & Deterministic Confidence Cap (`internal/review/orchestrator.go`, `normalize.go`):**
  - **Stage 4 Provenance Guard (`enforceEvidenceBasisProvenance`):** Immediately after `runStage4` (before `NormalizeResult`), map every Stage 2 `F-*` and Stage 3 `S3-*` ID to its effective `EvidenceBasis` (with no-tools Stage 3 `S3-*` findings conservatively bounded to `target_text_only` so Stage 3 cannot launder unverified BAR claims).
    - When `adjudicatorToolsEnabled == true` (CAR): the adjudicator has read-only workspace tools and can directly inspect repo files, so Stage 4's emitted `evidence_basis` is authoritative.
    - When `adjudicatorToolsEnabled == false` (BAR): for every `AdjudicatedItem` across `Findings`, `Concerns`, and `Observations`, if **any** referenced `SourceFindingID` has `sourceBasis == target_text_only`, monotonically enforce `item.EvidenceBasis = EvidenceBasisTargetTextOnly`. (This conservatively prevents merge-laundering unverified claims via a loosely attached `verified_source` source.)
  - **Single-Predicate Cap (`calibratedConfidence` + `normalizeResult`):** One pure helper `calibratedConfidence(basis, conf)` caps `target_text_only` + `high` → `medium`, used by both `normalizeResult` (before sorting) and Stage 3 truncation ordering. Internal `normalizeResult(res) (Result, []string)` returns the normalized `Result` plus the canonical post-sort `A-*` IDs that were capped; public `NormalizeResult` wraps it cleanly and remains pure, idempotent, and leaves `AdjudicationRationale` untouched.
  - **Single Run Warning:** `Run()` uses the canonical `A-*` ID slice returned by `normalizeResult` to append **one** warning to `Result.Warnings`, so `Result`, `RenderMarkdown`, `RenderJSON`, `CheckFailOn`, and MCP all observe identical calibrated output.
- **L11 & L15 Prompt Calibration (`internal/review/prompts.go`):**
  - Require reviewers and the adjudicator to explicitly write `"frequency unknown"` (or omit prevalence claims) whenever occurrences were not actually counted.
  - Require `impact` to distinguish shipped/reachable behavior from theoretical or future-code impact and avoid inflating severity for unreachable scenarios.
- **24 KiB Flag Budget Guard (`internal/review/prompts.go`):**
  - Extend prompt budget validation to explicitly check **every** `(systemPrompt, schema)` pair against `provider.MaxClaudeFlagBytes` (24 KiB) in both BAR and CAR modes:
    1. Every charter's `BuildStage2SystemPrompt + Stage2Schema`.
    2. Every charter's `BuildStage3SystemPrompt + Stage3Schema`.
    3. `BuildStage4SystemPrompt + Stage4Schema` (`ValidateStage4PromptBudget`).

### 6.3 Simplification-First Recommendations & Explicit Severity/Tier Rubric (L19, L20)
- **Stage 2 & Stage 4 Prompts (`internal/review/prompts.go`):**
  - **Simplification-first (L19):** Instruct reviewers and the adjudicator to prefer deletion, consolidation, or simpler invariants over introducing new abstraction layers, wrappers, or config knobs.
  - **Explicit Tier & Severity Rubric with Clear Precedence (L20):**
    - **Tier 1 (`findings`):** Actionable defects with concrete evidence and failure scenario—including silent data/state corruption, broken invariants, security boundary flaws, or **3+ duplicated core invariants** that can drift out of sync. **Precedence rule:** Defects proven directly in the staged target/source belong in Tier 1 regardless of mode; `target_text_only` demotes to Tier 2 **only** when the defect's existence itself depends on unverified external code/runtime assumptions.
    - **Tier 2 (`concerns`):** Credible risks where the defect depends on unverified external code (`target_text_only`), uncounted prevalence (`frequency unknown`), or runtime-conditional triggers; also the default tier for unchallenged `S3-*` items unless evidence is independently conclusive.
    - **Tier 3 (`observations`):** Informational improvements, optional simplifications, or ergonomic alternatives without a concrete failure path.

### 6.4 Charter & Estimator Unification (L16, L17)
- **`internal/charter/builtin/test-integrity.yaml` (L17):**
  - Change `targets: code` → `targets: both`.
  - Update `mission` and `checklist` concisely so it evaluates both code test suites **and** spec/plan verification sections (checking whether planned tests actually exercise stated failure modes, negative cases, and invariants rather than only happy paths).
- **`internal/charter/builtin/architecture-anti-sprawl.yaml` & `intent-requirements.yaml` (L16):**
  - Add a concise checklist item to `architecture-anti-sprawl` flagging oversized/monolithic plans or designs that bundle unrelated concerns and should be split into smaller milestones.
  - Add a concise checklist item to `intent-requirements` checking whether the stated scope is right-sized for a single slice or silently packs multiple independent deliverables.
- **Unify Estimator Tier 2 Core Baseline (`internal/estimator/estimate.go`):**
  - Replace the duplicated per-branch hardcoded core charter ID lists with derivation from `catalog` (`GroupCore` + `CompatibleWith(mode, targetKind)` in canonical catalog order, preserving the existing `ruleset-compliance` conditional rule when `metrics.HasRules` or `scopeTier >= standard`).
  - This automatically includes `test-integrity` for BAR specs/plans (5 core charters) and keeps `charter.SelectForTarget` and `estimator.Estimate` in lockstep across all `(mode, targetKind)` pairs, eliminating future drift.
  - Test `--max-reviewers` behavior at `5` and `6` so core-vs-specialist trimming order is explicitly verified.

### 6.5 Report Rendering (`internal/report`)
- **`internal/report/markdown.go`:**
  - In `writeTierItems`: include `Evidence Basis` on the metadata bullet (`Severity | Confidence | Evidence Basis | Category` when non-empty) and render `- **Verification Hint:** <hint>` when non-empty.
- **`internal/report/json.go`:**
  - Keep `SchemaVersion = 1`.
  - Serialize `evidence_basis` and `verification_hint` on `AdjudicatedItem` **without `omitempty`** (matching all other core `AdjudicatedItem` fields) so every `schema_version: 1` JSON report produced by `Run()` unambiguously includes both keys on every tier item.

## 7. Agent Post-Brainstorm Decisions
- **Deterministic cap vs. validation rejection for `target_text_only` + `high` confidence:** Capping `high` → `medium` deterministically in `NormalizeResult` (paired with `enforceEvidenceBasisProvenance` and a single run warning) guarantees the invariant holds 100% without wasting LLM repair retries on soft calibration slips.
- **Unifying Estimator Tier 2 Core baseline with `charter` compatibility:** Per BAR finding `A-003` and `A-010`, replacing the hardcoded Tier 2 core list in `estimate.go` with catalog-driven `GroupCore` + `CompatibleWith` derivation eliminates the duplicate invariant that caused `L17` and guarantees mode × target parity.
- **Partial-failure-safe Stage 3 `new_findings` + global cap (`15`):** Per BAR findings `A-005` and `A-008`, validating `new_findings` independently of `challenges` prevents a bad optional new finding from discarding valid recommendation challenges, and a global cap of `15` protects Stage 4 adjudication budgets on large panels.

## 8. Scope / Out of Scope
- **In scope:**
  - Stage 3 `new_findings` (`S3-*`) schema, partial-failure-safe validation, per-reviewer (`10`) & global (`15`) caps, deterministic indexing, and Stage 4 strict-partition adjudication (`L7`).
  - Stage 3 recommendation-challenging prompt rules (`L12`).
  - Defined 2-value `evidence_basis` (`verified_source | target_text_only`), Stage 4 provenance guard, single-owner deterministic `high` → `medium` confidence cap in `NormalizeResult`, `"frequency unknown"` & shipped-vs-theoretical impact prompt rules (`L10`, `L11`, `L15`).
  - Mode-appropriate `verification_hint` in Stage 2/3/4 schemas, validators, Markdown report, and non-`omitempty` JSON `schema_version: 1` report (`L14`).
  - Simplification-first recommendation guidance and explicit Stage 4 severity/tier rubric with precedence (`L19`, `L20`).
  - Built-in charter updates (`test-integrity` → `targets: both`, plan-size/split check in `architecture-anti-sprawl` & `intent-requirements`) and catalog-driven Estimator Tier 2 Core unification (`L16`, `L17`).
  - Full 24 KiB prompt+schema budget guards covering Stage 2, Stage 3, and Stage 4.
- **Out of scope:**
  - Estimator signal matching noise fixes, Plan CAR mode (`--car-plan` / mixed target kinds), or Markdown summary tables / report ergonomics — those belong to **M9 (`#12`)**.
  - Changing `SchemaVersion` from `1` (all JSON report additions are strictly additive).
  - Adding a 5th Stage 3 challenge stance (per User Ruling #2).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - JSON Schema strict validation (`additionalProperties: false`) for `evidence_basis` enum and `verification_hint` across Stage 2 and Stage 4, and permissive optional `new_findings` array in Stage 3 (`challenges` remains strict) paired with bounded Go-side per-item validation in `ValidateStage3`.
  - `ValidateStage3` validates `challenges` strictly while dropping individually invalid or over-cap (`> 10`) `new_findings` with warnings; orchestrator enforces global cap (`15`) on `S3-*` findings with a warning.
  - `ValidateStage4` enforces strict 1-to-1 partition across the union of `F-*` and `S3-*` IDs (no silent drops, duplicates, or unknown IDs) and non-placeholder `evidence_basis` + `verification_hint`.
  - `enforceEvidenceBasisProvenance` prevents Stage 4 from upgrading a `target_text_only` source finding to `verified_source` when `adjudicatorToolsEnabled == false`.
  - `NormalizeResult` deterministically caps `target_text_only` + `high` → `medium` (idempotent, side-effect-free).
  - Budget guards verify `len(SystemPrompt) + len(Schema) <= provider.MaxClaudeFlagBytes` (24 KiB) for all 12 built-in charters (Stage 2 & Stage 3) **and** `BuildStage4SystemPrompt + Stage4Schema` in both BAR and CAR modes.
- **Tests:**
  - `internal/review`:
    - Stage 3 `new_findings` (`S3-*`) promotion & Stage 4 partition (happy path, missing `S3-*` rejected, duplicate/unknown `S3-*` rejected, malformed/over-cap `new_findings` dropped with warning while valid `challenges` survive, global cap `15` truncation with warning).
    - Provenance upgrade-attempt test (Stage 2 `target_text_only` → Stage 4 attempts `verified_source/high` in BAR → forced back to `target_text_only/medium` + single run warning; CAR tools-enabled adjudicator allowed to promote when verified).
    - `NormalizeResult` idempotency test (calling twice produces identical output and no duplicate warnings) + in-spec BAR defect reaching Tier 1 / `verified_source` / `high`.
    - `verification_hint` placeholder rejection, prompt content assertions for L10/L11/L12/L14/L15/L19/L20, and 24 KiB budget checks for Stage 2, Stage 3, and Stage 4.
  - `internal/charter` & `internal/estimator`:
    - `test-integrity` `CompatibleWith("bar", TargetSpec) == true`, 5-charter BAR core selection, mode × target parity test between `charter.SelectForTarget` and `estimator.Estimate`, `--max-reviewers` boundary tests (`5` and `6`), and plan-split checklist assertions.
  - `internal/report`:
    - Markdown rendering of `Evidence Basis` and `Verification Hint`, JSON `schema_version: 1` always emitting `evidence_basis` and `verification_hint` keys, and end-to-end consistency test proving `Result`, `RenderMarkdown`, `RenderJSON`, and `CheckFailOn` agree on calibrated confidence.
  - Phased live BAR smoke test on a realistic spec/plan verifying 5-charter BAR selection (including `test-integrity`), `verification_hint` + `evidence_basis` output, and clean end-to-end report generation without repair-loop regressions.

## 10. Definition of Done
- [ ] A Stage 3 reviewer emitting a `new_findings` item (`S3-001`) has it strictly partitioned and adjudicated in Stage 4 into Findings/Concerns/Observations/Dismissed (never stranded in Blind Spots), invalid `new_findings` cannot discard valid Stage 3 challenges, and dropping an `S3-*` ID fails Stage 4 validation.
- [ ] Stage 4 cannot upgrade a `target_text_only` source finding to `verified_source` in BAR, and any `target_text_only` item is deterministically capped at `medium` confidence identically across `Result`, Markdown, JSON, and `--fail-on`.
- [ ] Every adjudicated item in Markdown and JSON reports produced by `Run()` displays its `evidence_basis` and a concrete, non-placeholder `verification_hint`.
- [ ] Default BAR runs on specs/plans automatically include `test-integrity` (5 core charters) with zero drift between `charter.SelectForTarget` and `estimator.Estimate`, and all Stage 2, Stage 3, and Stage 4 `(SystemPrompt + Schema)` pairs remain strictly within the 24 KiB `MaxClaudeFlagBytes` budget.
- [ ] Live end-to-end BAR smoke test confirms real providers satisfy the updated Stage 2/3/4 schemas cleanly without excessive repair loops and produce calibrated, verification-hinted reports.
