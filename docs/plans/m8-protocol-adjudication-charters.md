# Plan: M8 — Protocol, Adjudication, Challenge & Charter Quality

- **Spec:** [m8-protocol-adjudication-charters.md](../specs/m8-protocol-adjudication-charters.md)
- **Issue / Epic:** `#11` (Parent: `#9`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M8 (`#11`) in **3 discrete, independently testable Red/Green/Refactor stages** ordered from lowest to highest protocol coupling:
1. **Stage 1 — Built-in Charters & Unified Estimator Core Baseline (`L16`, `L17`):** Enable `test-integrity` on specs/plans (`targets: both`), add plan-size/split checklist items to `architecture-anti-sprawl` and `intent-requirements`, and delete the duplicated hardcoded Tier 2 Core charter lists in `internal/estimator/estimate.go` by calling `charter.SelectForTarget` directly.
2. **Stage 2 — Evidence Basis, Provenance Guard, Deterministic Confidence Cap, Verification Hints, 24 KiB Stage 4 Budget Guard & Report Rendering (`L10`, `L11`, `L14`, `L15`, `L19`):** Add `evidence_basis` (`verified_source | target_text_only`) and `verification_hint` to Stage 2/4 types/schemas/validators, extract a single shared calibration prompt fragment (`evidenceCalibrationPromptRules`), enforce monotonic BAR provenance in `Run()`, cap `target_text_only` + `high` → `medium` via one pure `calibratedConfidence` helper inside `normalizeResult` (returning capped canonical `A-*` IDs), add `ValidateStage4PromptBudget`, and emit both fields in Markdown and non-`omitempty` `schema_version: 1` JSON reports.
3. **Stage 3 — Stage 3 New-Finding Promotion (`S3-*`), Recommendation Challenges & Explicit Tier Rubric (`L7`, `L12`, `L20`):** Add partial-failure-safe Stage 3 `new_findings` (`S3-*`, permissive schema array + strict Go per-item filter, per-reviewer cap `10`, global cap `15` sorted on calibrated confidence, no-tools `S3-*` provenance bounding), wire them into Stage 4's existing strict partition, reuse `evidenceCalibrationPromptRules` in Stage 3, and add L12/L20 prompt rules + full `(stage × mode × requirement)` prompt-content matrix test.

**Shared helpers reused/unified:**
- `charter.SelectForTarget` called directly in `internal/estimator/estimate.go` (eliminating duplicated Tier 2 core lists).
- `evidenceCalibrationPromptRules(toolsEnabled bool)` in `internal/review/prompts.go` (shared across Stage 2, Stage 3, and Stage 4 builders).
- `calibratedConfidence(basis EvidenceBasis, conf Confidence) Confidence` in `internal/review/normalize.go` (shared by `normalizeResult` and `sortAndIndexFindingsWithPrefix`).
- `normalizeResult(res Result) (Result, []string)` in `internal/review/normalize.go` (wrapped by public `NormalizeResult(res)`).
- `Finding` and `validateFindingFields` in `internal/review` (reused for Stage 3 `new_findings`).
- `sortAndIndexFindingsWithPrefix` in `internal/review/orchestrator.go` (parameterized for `"F"` and `"S3"`).
- `ValidateStage4` strict partition over `validFindingIDs` (`F-*` ∪ `S3-*`).
- `writeTierItems` in `internal/report/markdown.go`.

---

## Stage 1: Built-in Charters & Unified Estimator Core Baseline (`L16`, `L17`)
**Files touched:**
- `internal/charter/builtin/test-integrity.yaml`
- `internal/charter/builtin/architecture-anti-sprawl.yaml`
- `internal/charter/builtin/intent-requirements.yaml`
- `internal/charter/charter_test.go`
- `internal/estimator/estimate.go`
- `internal/estimator/estimator_test.go`
- `internal/charter/context.md`, `internal/estimator/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `internal/charter/charter_test.go`: assert `test-integrity` has `Targets == TargetBoth`, `CompatibleWith("bar", TargetSpec) == true`, and `Select(builtins, "bar", nil)` returns 5 core charters including `test-integrity`.
  - `internal/charter/charter_test.go`: assert `architecture-anti-sprawl` and `intent-requirements` checklists include plan-size/splitting guidance.
  - `internal/estimator/estimator_test.go`: add **mode × target core parity test** comparing `estimator.Estimate` (with high `MaxReviewers`) against `charter.SelectForTarget(catalog, mode, targetKind, nil)` across all 4 combinations `(bar, spec)`, `(bar, code)`, `(car, spec)`, `(car, code)` — both **with rules staged** (exact match) and **without rules staged** (exact match minus `ruleset-compliance` unless `TargetSpec && scopeTier >= standard`).
  - `internal/estimator/estimator_test.go`: add explicit `--max-reviewers` boundary tests on a standard spec with specialist signals:
    - `(max=5, rules=true)` → all 5 core charters selected, signalled specialist trimmed with `Reason: "capped by --max-reviewers"`.
    - `(max=5, rules=false, small scope)` → 4 core charters (`intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`) + 1 highest-priority signalled specialist.
    - `(max=6, rules=true)` → all 5 core charters + 1 signalled specialist.
- **Pseudocode (Unified Tier 2 Core via `charter.SelectForTarget`):**
  ```go
  // internal/estimator/estimate.go — replace hardcoded Tier 2 switch:
  coreCharters, err := charter.SelectForTarget(req.Catalog, string(req.Mode), req.TargetKind, nil)
  if err != nil {
      return Result{}, err
  }
  for _, c := range coreCharters {
      if c.ID == "ruleset-compliance" {
          if metrics.HasRules {
              addCandidate(c.ID, "core baseline (rules staged)")
          } else if req.TargetKind == charter.TargetSpec && (scopeTier == ScopeStandard || scopeTier == ScopeLarge) {
              addCandidate(c.ID, "core baseline (scope >= standard)")
          }
          continue
      }
      addCandidate(c.ID, "core baseline")
  }
  ```

### 2. Deliberate Break / Stress Check
- Temporarily revert `test-integrity.yaml` to `targets: code` (or hardcode a missing charter in `estimate.go`) and confirm both `charter_test.go` and the mode × target parity test fail immediately.

### 3. Green (Minimal Implementation)
- Update `test-integrity.yaml` (`targets: both`, concise spec/plan verification wording in `mission`/`checklist`).
- Add one concise plan-size/split checklist item to `architecture-anti-sprawl.yaml` and `intent-requirements.yaml`.
- Replace the duplicated `switch` in `internal/estimator/estimate.go` with the `charter.SelectForTarget` call above.
- Update any pre-existing tests in `internal/charter`, `internal/estimator`, and `internal/cli` that asserted the old 4-charter BAR default.
- Verify: `go vet ./internal/charter/... ./internal/estimator/... ./internal/cli/... && go test -count=1 ./internal/charter/... ./internal/estimator/... ./internal/cli/...`.

### 4. Refactor & Stage Exit
- Verify all 12 built-in charters still pass `Validate()` and stay well under `MaxClaudeFlagBytes`.
- Update `internal/charter/context.md` and `internal/estimator/context.md`.

---

## Stage 2: Evidence Basis, Provenance Guard, Confidence Cap, Verification Hints, Stage 4 Budget Guard & Reports (`L10`, `L11`, `L14`, `L15`, `L19`)
**Files touched:**
- `internal/review/types.go`
- `internal/review/schemas.go`
- `internal/review/validate.go`
- `internal/review/normalize.go`
- `internal/review/orchestrator.go`
- `internal/review/prompts.go`
- `internal/review/orchestrator_test.go` (and existing review/prompt tests)
- `internal/report/markdown.go`, `internal/report/json.go`, `internal/report/report_test.go`
- `internal/review/context.md`, `internal/report/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `EvidenceBasis` typed string enum (`EvidenceBasisVerifiedSource = "verified_source"`, `EvidenceBasisTargetTextOnly = "target_text_only"`) with `Validate()`.
  - Required `evidence_basis` (enum) and `verification_hint` (`minLength: 1`, `validateRequiredText` rejecting blanks/placeholders and `> maxFieldBytes`) in `Stage2Schema` and `Stage4Schema` (all 3 verdict tiers: `findings`, `concerns`, `observations`).
  - `enforceEvidenceBasisProvenance(out *Stage4Output, sourceBasis map[string]EvidenceBasis, adjudicatorToolsEnabled bool)`:
    - When `adjudicatorToolsEnabled == true` (CAR): Stage 4's label is authoritative (early return).
    - When `adjudicatorToolsEnabled == false` (BAR): if **any** referenced `SourceFindingID` has `sourceBasis == target_text_only`, monotonically downgrade `item.EvidenceBasis = EvidenceBasisTargetTextOnly`.
  - Pure `calibratedConfidence(basis EvidenceBasis, conf Confidence) Confidence` helper used inside internal `normalizeResult(res Result) (Result, []string)` **before** `sort.SliceStable`, returning both the normalized `Result` and the exact canonical post-sort `A-*` IDs that were capped. Public `NormalizeResult(res)` is a thin wrapper discarding the ID slice.
  - Single run warning in `Run()`: uses the exact canonical `A-*` IDs returned by `normalizeResult` to append **one** warning to `Result.Warnings` (leaving `AdjudicationRationale` untouched).
  - `ValidateStage4PromptBudget(mode)` checking `len(BuildStage4SystemPrompt(mode, usesTools)) + len(Stage4Schema()) <= provider.MaxClaudeFlagBytes` (24 KiB) in both BAR and CAR, wired into `validateRequest` and unit tests right in Stage 2.
- **Failing tests to write first:**
  1. `ValidateStage2` & `ValidateStage4` reject invalid `evidence_basis` and blank/placeholder `verification_hint` (`"n/a"`, `"tbd"`, `""`).
  2. BAR provenance upgrade-attempt & mixed-basis merge tests:
     - Single `target_text_only` source → Stage 4 attempts `verified_source/high` in BAR → forced to `target_text_only/medium` + 1 warning listing exact `A-001`.
     - Mixed-basis merge (`F-001` `verified_source/high` + `F-002` `target_text_only/medium`) in BAR → downgraded to `target_text_only/medium` (preventing merge-laundering).
  3. CAR tools-enabled promotion test: Stage 2 emits `F-001` as `target_text_only/medium` (all-`target_text_only` source); CAR tools-enabled adjudicator verifies source and emits `verified_source/high` → preserved as `verified_source/high` with 0 cap warnings.
  4. In-spec BAR defect test: Stage 2 emits `verified_source/high` for an internal spec contradiction; Stage 4 keeps Tier 1 / `verified_source` / `high` → NOT capped.
  5. Reordering & idempotency test: `A` (`target_text_only/high`) initially outranks `B` (`verified_source/high`) by location; `normalizeResult` caps `A` to `medium`, sorts `B` (`A-001`) ahead of `A` (`A-002`), returns capped ID `["A-002"]` (post-sort!), and `NormalizeResult(NormalizeResult(res))` is byte-identical.
  6. `ValidateStage4PromptBudget` test for BAR and CAR (`<= 24 KiB`) + `ValidateCharterPromptBudget` for all 12 built-in charters.
  7. `internal/report`: `RenderMarkdown` renders `Evidence Basis` and `- **Verification Hint:** ...`; `RenderJSON` (`schema_version: 1`) always emits `"evidence_basis"` and `"verification_hint"` keys (no `omitempty`); end-to-end consistency test proving `Result`, `RenderMarkdown`, `RenderJSON`, and `CheckFailOn` agree on calibrated confidence (including degraded/timeout runs).
- **Pseudocode:**
  ```go
  // internal/review/normalize.go
  func calibratedConfidence(basis EvidenceBasis, conf Confidence) Confidence {
      if basis == EvidenceBasisTargetTextOnly && conf == ConfidenceHigh {
          return ConfidenceMedium
      }
      return conf
  }

  func normalizeResult(res Result) (Result, []string) {
      // cloneAndSortAdjudicated marks a temporary capped flag per item before sort.SliceStable,
      // assigns sequential A-001.. IDs across Findings -> Concerns -> Observations,
      // and collects exact post-sort A-* IDs where capped == true.
  }

  func NormalizeResult(res Result) Result {
      out, _ := normalizeResult(res)
      return out
  }
  ```

### 2. Deliberate Break / Stress Check
- Temporarily disable `enforceEvidenceBasisProvenance` and confirm the BAR Stage 4 upgrade-attempt test fails.
- Temporarily move confidence capping *after* `sort.SliceStable` and confirm the reordering test (expecting capped `A` to become `A-002` and warning to name `A-002`) fails.
- Temporarily pad `BuildStage4SystemPrompt` beyond 24 KiB and confirm `ValidateStage4PromptBudget` fails with `secerr.ErrValidation`.

### 3. Green (Minimal Implementation)
- Add `EvidenceBasis` + `VerificationHint` to `Finding` and `AdjudicatedItem` in `types.go` (no `omitempty` on `AdjudicatedItem`).
- Update `rawStage2Schema` and `rawStage4Schema` in `schemas.go` and `validateFindingFields` / `validateAdjudicatedTier` in `validate.go`.
- Add `enforceEvidenceBasisProvenance`, `calibratedConfidence`, `normalizeResult`, single-warning wiring in `Run()`, and `ValidateStage4PromptBudget`.
- Extract shared `evidenceCalibrationPromptRules(toolsEnabled bool)` in `prompts.go` (covering L10 `verified_source`/`target_text_only` definitions, L11 `"frequency unknown"`, L14 mode-appropriate `verification_hint` with explicit BAR anti-fabrication rule, L15 shipped-vs-theoretical impact) and wire it into `BuildStage2SystemPrompt` and `BuildStage4SystemPrompt` (plus L19 simplification-first in both Stage 2 and Stage 4!).
- Update `writeTierItems` in `internal/report/markdown.go` and existing mock fixtures across `internal/review`, `internal/report`, `internal/service`, `internal/cli`, `internal/mcpserver`.
- Verify: `go vet ./... && go test -count=1 ./internal/review/... ./internal/report/... ./internal/service/... ./internal/cli/... ./internal/mcpserver/...`.

### 4. Refactor & Stage Exit
- Confirm `internal/report` contains zero confidence-capping policy (only defensive `review.NormalizeResult` call).
- Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 3: Stage 3 New-Finding Promotion (`S3-*`), Recommendation Challenges & Tier Rubric (`L7`, `L12`, `L20`)
**Files touched:**
- `internal/review/types.go`
- `internal/review/schemas.go`
- `internal/review/validate.go`
- `internal/review/orchestrator.go`
- `internal/review/prompts.go`
- `internal/review/orchestrator_test.go`
- `internal/review/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - **Single owner for partial-failure-safe `new_findings` (`A-002`):** In `rawStage3Schema`, keep `challenges` strict and declare `new_findings` permissively (`"new_findings": {"type": "array", "items": {"type": "object"}}`, NOT in `required` so omitted defaults to `[]`). `ValidateStage3` validates `challenges` strictly (preserving repair retries for bad challenges), then unmarshals and filters `new_findings` per item via shared `validateFindingFields` + `EvidenceBasis.Validate()`, sorting valid items deterministically on `(SeverityRank, ConfidenceRank(calibratedConfidence), Location, Finding)` before applying `maxStage3NewFindings = 10` per reviewer and returning drop warnings!
  - **Retry warning lifetime (`A-014`):** `runStage3` commits `ValidateStage3` drop warnings **only** from the accepted attempt (never from a failed attempt that triggered repair).
  - **No-tools `S3-*` provenance bound (`A-001`):** For any Stage 3 reviewer that ran with `toolsEnabled == false` (BAR), set `sourceBasis[f.ID] = EvidenceBasisTargetTextOnly` (and `f.EvidenceBasis = EvidenceBasisTargetTextOnly`) so unchallenged no-tools `S3-*` findings cannot launder `target_text_only` claims into `verified_source/high`.
  - **Global cap on calibrated order (`A-008`):** `sortAndIndexFindingsWithPrefix(rawS3Findings, "S3")` sorts using `calibratedConfidence(f.EvidenceBasis, f.Confidence)` before truncating to `maxTotalStage3NewFindings = 15`, logging a warning that lists dropped charter IDs and titles.
  - All retained `S3-*` IDs are added to `validFindingIDs` AND `sourceBasis` before Stage 4 so `ValidateStage4` enforces strict 1-to-1 partition across `F-*` ∪ `S3-*`.
- **Failing tests to write first:**
  1. `S3-*` happy path + provenance laundering guard:
     - CAR tools-enabled Stage 3 emits a verified `new_findings` → indexed as `S3-001`, included in `Stage4PromptInput.Stage3NewFindings`, strictly partitioned in Stage 4.
     - BAR no-tools Stage 3 attempts `new_findings` with `verified_source/high` → deterministically bounded to `target_text_only/medium` in `Result` (cannot bypass `enforceEvidenceBasisProvenance`).
  2. `S3-*` strict partition failure: Stage 4 drops `S3-001` (or duplicates/invents `S3-999`) → `ValidateStage4` fails with `ErrSemanticValidation`.
  3. Partial-failure resilience through full schema validation (`A-002`, `A-005`): Stage 3 raw JSON with 2 valid `challenges` + (a) 12 `new_findings`, (b) 1 `new_findings` with blank `verification_hint: ""`, or (c) omitted `new_findings` key → passes `provider.ValidateJSON(Stage3Schema(), raw)` and `ValidateStage3`, valid `challenges` survive intact, bad/excess `new_findings` are dropped with warnings, 0 repair retries.
  4. Repaired-attempt warning isolation (`A-014`): Attempt 1 has malformed challenge + 12 `new_findings` (rejected → repair); Attempt 2 has valid challenge + 1 valid `new_findings` → `Result.Warnings` contains ZERO stale drop warnings from Attempt 1.
  5. Global cap on calibrated order (`A-008`): 3 reviewers emit 24 `new_findings` (mix of `target_text_only/high` and `verified_source/medium`) → `verified_source/medium` is NOT pushed out by uncalibrated `target_text_only/high`, truncated cleanly to `15` (`S3-001..S3-015`) with warning naming dropped items.
  6. Stage 3 short-circuit regression (`A-011`): 0 Stage 2 findings or `< 2` valid Stage 2 reviewers → Stage 3 is skipped, 0 `S3-*` IDs, Stage 4 zero-finding invariant holds.
  7. Table-driven `(stage × mode × requirement)` prompt-content matrix test (`A-004`): asserts `L10`, `L11`, `L12`, `L14`, `L15`, `L19`, `L20` markers across Stage 2, 3, and 4 prompts in both BAR and CAR, alongside the 24 KiB budget check for all 12 charters + Stage 4.
- **Pseudocode:**
  ```go
  // internal/review/orchestrator.go
  // After runStage3 (collecting only accepted attempts' warnings & new_findings):
  indexedS3 := sortAndIndexFindingsWithPrefix(rawS3Findings, "S3")
  if len(indexedS3) > maxTotalStage3NewFindings {
      dropped := indexedS3[maxTotalStage3NewFindings:]
      indexedS3 = indexedS3[:maxTotalStage3NewFindings]
      warnings = append(warnings, formatS3TruncationWarning(dropped, maxTotalStage3NewFindings))
  }
  for _, f := range indexedS3 {
      validFindingIDs[f.ID] = struct{}{}
      sourceBasis[f.ID] = f.EvidenceBasis // already bounded to target_text_only when Stage 3 had toolsEnabled == false
  }
  ```

### 2. Deliberate Break / Stress Check
- Temporarily omit adding `S3-*` IDs to `validFindingIDs` and confirm the `S3-*` dropped-ID Stage 4 test fails.
- Temporarily restore `maxItems: 10` on `rawStage3Schema` and confirm Test 3 (12 `new_findings` surviving with valid `challenges`) fails at schema validation.

### 3. Green (Minimal Implementation)
- Add `NewFindings []Finding` to `Stage3Output` and `Stage3NewFindings []IndexedFinding` to `Stage4PromptInput`.
- Update `rawStage3Schema` (permissive `new_findings` array), `ValidateStage3` (returns `(Stage3Output, []string, error)` with per-item filtering & deterministic per-reviewer truncation), `sortAndIndexFindingsWithPrefix` (using `calibratedConfidence`), `runStage3`/`runStage4`, `BuildStage3SystemPrompt` (shared `evidenceCalibrationPromptRules` + L7 + L12), and `BuildStage4SystemPrompt` (L7 + L20 explicit Tier 1/2/3 rubric with Tier 1 precedence & unchallenged `S3-*` scrutiny).
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Confirm zero duplicated finding-indexing, finding-validation, or prompt-calibration fragments across Stage 2, 3, and 4.
- Update `internal/review/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...`
  - Linux cross-compile check: `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./...; Remove-Item Env:GOOS, Env:GOARCH`
  - `go test -count=1 ./...`
- **Live End-to-End BAR Smoke Test:**
  - Build scratch binary `skeptics-m8.exe` and run a live BAR review on a realistic spec/plan with `--json-out` and `--out`:
    1. Verify Estimator selects 5 core charters including `test-integrity`.
    2. Verify every adjudicated item in Markdown & JSON has non-empty `evidence_basis` and concrete `verification_hint`, zero `target_text_only` items have `confidence: "high"`, and spot-check `verified_source/high` items to confirm they cite framed evidence (not unshown repo code).
    3. Verify clean completion without excessive repair loops (`status=ok`).
- **Milestone Adversarial Review (SOP):**
  - Run **Council of Skeptics CAR** on the completed M8 diff (`fe2c672..HEAD`) after all 3 stages are green, fix any actionable findings, and re-verify.
- **CI & Ship:**
  - Commit cleanly, push to `origin master`, close Issue `#11` with verified summary.
- **Expected `context.md` Updates:**
  - `internal/charter/context.md`
  - `internal/estimator/context.md`
  - `internal/review/context.md`
  - `internal/report/context.md`

## Adversarial Review Log
- **Findings addressed (Council of Skeptics BAR on plan + spec, 6 reviewers, `5m11s`, 0 timeouts):**
  - `A-001` (High): Shared `evidenceCalibrationPromptRules` across Stage 2/3/4 + deterministic no-tools `S3-*` provenance bound (`target_text_only`) closing the Stage 3 laundering path.
  - `A-002` (High): Made `rawStage3Schema` `new_findings` permissive (`type: array`, `items: {type: object}`, optional) so Go-side `ValidateStage3` is the single owner of partial-failure-safe per-item filtering and `challenges` survive malformed/over-cap `new_findings`.
  - `A-003` & `A-004` (Medium): Added L19 simplification-first to Stage 2 + Stage 4 prompts and a table-driven `(stage × mode × requirement)` prompt assertion matrix covering all 7 rules (`L10/L11/L12/L14/L15/L19/L20`).
  - `A-005` & `A-006` (Medium): Rewrote spec §6.2 provenance rule as one unambiguous predicate (CAR tools-enabled adjudicator authoritative; BAR conservative `any` rule preventing merge-laundering) with explicit CAR and BAR mixed-basis merge tests.
  - `A-007` (Medium): Added internal `normalizeResult(res) (Result, []string)` returning exact post-sort capped canonical `A-*` IDs for `Run()`'s single warning, plus a reordering test.
  - `A-008` (Medium): Extracted pure `calibratedConfidence(basis, conf)` used by both `sortAndIndexFindingsWithPrefix` (before per-reviewer `10` and global `15` truncation) and `normalizeResult`, with dropped charter/title details in truncation warnings.
  - `A-009` (Low): Moved `ValidateStage4PromptBudget` and its 24 KiB test into Stage 2.
  - `A-010` & `A-013` (Low): Switched `estimate.go` to call `charter.SelectForTarget` directly, extended parity tests to both with-rules and no-rules, and specified exact expected sets for `--max-reviewers` `5` and `6`.
  - `A-011` & `A-014` (Low): Added Stage 3 short-circuit regression test and repaired-attempt warning isolation test.
- **Findings disputed:** None.
