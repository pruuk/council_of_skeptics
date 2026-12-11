# Plan: M15 — Copy Review Foundation & 7 Built-In Editorial Charters

- **Spec:** [m15-copy-review-and-editorial-charters.md](../specs/m15-copy-review-and-editorial-charters.md)
- **Issue / Epic:** `#21` (Parent: `#20`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M15 (`#21`) in **3 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR** and GitHub CI verification:
1. **Stage 1 — `TargetCopy` Isolation, 7 Built-In Editorial Charters & Estimator (`internal/charter`, `internal/estimator`, plus cross-package `12→19` built-in count test updates):**
   - Add `TargetCopy TargetKind = "copy"` and shared `CopyDomainMismatch(charterTargets, targetKind)` helper to `internal/charter/charter.go` (`Validate`, `CompatibleWith`, `SelectForTarget`), strictly isolated from `TargetBoth`/`TargetCode`/`TargetSpec` (zero cross-domain leakage for single, reverse, mixed, or repo-local charters).
   - Author all 7 built-in `internal/charter/builtin/copy-*.yaml` charters (4 Core: `copy-ai-tells` with the complete AI-tells checklist + per-file em-dash aggregation + Tier 3 default / Tier 1 style-guide escalation + non-prose `--` carve-outs, `copy-continuity-canon`, `copy-narrative-coherence`, `copy-prose-craft` with Stage 3 preservation exclusion; 3 Specialists with strictly disjoint non-generic signals: `copy-commercial-viability`, `copy-interactive-game`, `copy-hostile-reader` using `worldbuilding` instead of `dialogue` so there is zero overlap with `dialogue tree`).
   - Implement shared `ValidKindOverrides()` / `ParseKindOverride(raw)`, `recommendMode(targetKind, repoRoot, diffSpec)` (for explicit non-auto kinds), and `ClassifyInputsWithKind(targets, diffSpec, repoRoot, kindOverride)` (preserving exact legacy `ClassifyInputsWithRepo` behavior for `""`/`"auto"`, including auto-classified code without repo/diff recommending `ModeCAR`) in `internal/estimator/classify.go`, plus `TargetCopy` specialist selection (`>= 1` whole-token/path match) in `internal/estimator/estimate.go`.
   - Update cross-package built-in count assertions (`12 → 19`) in `internal/review/prompts_test.go`, `internal/service/service_test.go`, `internal/mcpserver/server_test.go`, and `internal/cli/mcp_test.go` so Stage 1's `go test -count=1 ./...` gate passes cleanly.
2. **Stage 2 — `TargetCopy` Stage 2/3/4 Editorial Rubrics & Fail-Closed Orchestrator Guard (`internal/review`, `internal/service/bootstrap.go` budget call sites):**
   - **Pre-edit golden capture:** Before touching `prompts.go`, capture exact pre-M15 Stage 2/3/4 code/spec prompts (BAR & CAR × tools on/off) as `internal/review/testdata/prompts_code_spec_*.golden`.
   - Add `TargetKind charter.TargetKind` to `review.Request` and fail-closed `TargetKind`-vs-charter mismatch guard in `orchestrator.Run` (`secerr.ErrValidation`) using shared `charter.CopyDomainMismatch` (without normalizing `""` into `CompatibleWith`).
   - Add explicit `targetKind charter.TargetKind` parameter to `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, `BuildStage4SystemPrompt`, `ValidateCharterPromptBudget`, and `ValidateStage4PromptBudget`: exact byte-identical code/spec output against pre-M15 goldens when `!= TargetCopy`; full editorial rubric + unstaged-chapter Tier 2 absence cap + Stage 3 & Stage 4 mandated editorial inventory preservation when `== TargetCopy`, zero engineering phrases, identical shared `schema_version: 1` JSON Schema block.
   - Update `ValidateCharterPromptBudget` call sites in `internal/review/orchestrator.go` and `internal/service/bootstrap.go` so copy charters are always validated against the `TargetCopy` rubric (`<= 24 KiB`).
3. **Stage 3 — End-to-End `kind` Wiring (`internal/service`, `internal/mcpserver`, `internal/cli`, `docs/mcp.md`):**
   - Add `Kind string` to `service.ReviewRequest`, `service.EstimateRequest`, MCP `reviewInput`/`estimateInput` (enums built from `estimator.ValidKindOverrides()`), and CLI `--kind` flag on `review` and `estimate`.
   - Add `TargetCopy` (`"copy"`) filter support to `service.ListCharters` (`internal/service/charters.go`) and `listChartersInputSchema` (`internal/mcpserver/server.go`), and verify all 19 built-ins (including all 7 `copy-*` IDs) are listed.
   - Wire `Kind` into `ClassifyInputsWithKind` and propagate resolved `TargetKind` into `review.Request.TargetKind` across ALL entry points (including async `skeptics_start_review` and explicit `--charters`).
   - Update `docs/mcp.md` with `kind` parameter and copy-review usage example (passing story bible / style guide in `rules`).

**Shared helpers unified:**
- `charter.CopyDomainMismatch(charterTargets, targetKind)` in `internal/charter/charter.go` (shared by `CompatibleWith` and `orchestrator.Run`'s fail-closed guard).
- `estimator.ValidKindOverrides()` + `estimator.ParseKindOverride(raw)` in `internal/estimator/classify.go` (shared by `ClassifyInputsWithKind`, `service`, `cli`, and both MCP schemas).
- `recommendMode(targetKind, repoRoot, diffSpec)` in `internal/estimator/classify.go` (for explicit non-auto kinds; `""`/`"auto"` preserves exact legacy `ClassifyInputsWithRepo` parity).
- `evidenceCalibrationPromptRules(toolsEnabled, targetKind)` + shared `schema_version: 1` JSON Schema constants in `internal/review/prompts.go`.

---

## Stage 1: `TargetCopy` Isolation, 7 Editorial Charters & Estimator
**Files touched:**
- `internal/charter/charter.go`, `internal/charter/load.go`, `internal/charter/charter_test.go`, `internal/charter/context.md`
- `internal/charter/builtin/copy-ai-tells.yaml`, `copy-continuity-canon.yaml`, `copy-narrative-coherence.yaml`, `copy-prose-craft.yaml`, `copy-commercial-viability.yaml`, `copy-interactive-game.yaml`, `copy-hostile-reader.yaml`
- `internal/estimator/classify.go`, `internal/estimator/estimate.go`, `internal/estimator/estimator_test.go`, `internal/estimator/context.md`
- Cross-package `12 → 19` built-in count test updates: `internal/review/prompts_test.go`, `internal/service/service_test.go`, `internal/mcpserver/server_test.go`, `internal/cli/mcp_test.go`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `charter.LoadBuiltins()` validates all 19 built-in charters (12 code/spec + 7 copy); repo loader accepts `targets: copy`.
  - `CompatibleWith` and `SelectForTarget` strictly isolate `TargetCopy` from `TargetCode`/`TargetSpec` (rejecting single, reverse, and mixed cross-domain `requested` lists with `secerr.ErrValidation`).
  - Built-in copy specialist signals are pairwise disjoint (including token-level check that no specialist's single-word signal appears as a word inside another specialist's multi-word signal).
  - `ParseKindOverride` / `ClassifyInputsWithKind` fails closed on invalid `kind` (`ErrValidation`) and on `kind == "copy"` or `"spec"` with non-empty `diffSpec` (`ErrValidation`), while `""` and `"auto"` preserve exact legacy `ClassifyInputsWithRepo` behavior.
- **Failing tests to write first:**
  1. `internal/charter/charter_test.go`:
     - Update `LoadBuiltins()` count assertion to `19` (`4` copy core, `3` copy specialists, `5` code/spec core, `7` code/spec specialists).
     - Assert `copy-ai-tells` content invariants (stable substrings): Tier 3 default + Tier 1 escalation when style guide forbids em-dashes (`"Tier 1"`, `"style guide"`), per-file em-dash aggregation, carve-outs (`"---"`, `"front-matter"`, `"table separator"`, code spans, command flags), and expanded AI-tell coverage (buzzwords/fancy verbs, cliché openers, filler exposition, hype inflation, performative pivots, faux-analysis, metronomic pacing, list-heavy sections, overly polite tone).
     - Assert `copy-prose-craft` exclusions include Stage 3 preservation of mandated `copy-ai-tells` em-dash inventory findings (`"copy-ai-tells"`, `"Stage 3"`).
     - Assert pairwise token-level disjointness across the 3 copy specialists' `ActivationSignals`.
     - Full `CompatibleWith` matrix proving all 12 `targets: both` charters return `false` for `TargetCopy` (BAR & CAR) and all 7 `targets: copy` charters return `false` for `TargetCode`/`TargetSpec` (BAR & CAR).
     - `SelectForTarget` tests: reverse (`copy-ai-tells` with `TargetCode`/`TargetSpec` → `ErrValidation`), mixed (`[copy-ai-tells, security-abuse]` with `TargetCopy` or `TargetSpec` → `ErrValidation`), and repo-local `targets: copy` charter loaded cleanly via repo loader.
  2. `internal/estimator/estimator_test.go`:
     - Full `ClassifyInputsWithKind` matrix: `kind ∈ {"", "auto", "code", "spec", "copy", "blog"} × {repo, no repo} × {diff, no diff}`:
       - Pin `""` and `"auto"` rows to exact parity with `ClassifyInputsWithRepo` (explicitly asserting auto-classified `.go` target with no repo/diff → `(TargetCode, ModeCAR)`).
       - Assert explicit rows: `spec + diff → ErrValidation`, `copy + diff → ErrValidation`, `code` without repo/diff → `(TargetCode, ModeBAR)`, `copy` without repo → `(TargetCopy, ModeBAR)`, `copy` with repo → `(TargetCopy, ModeCAR)`, and `"blog" → ErrValidation`.
     - `TestEstimate_TargetCopySelectionAndIsolation`:
       - (a) Novel chapter containing `"Chapter 1: she looked around the room and picked up the item. The protagonist faced the faction."` with `max_reviewers: 10` (no slot-cap masking!) → selects 4 Core + `copy-commercial-viability` + `copy-hostile-reader`, asserts `copy-interactive-game` is NOT selected AND has zero matched signals, and asserts zero code/spec charters are selected.
       - (b) DOGMud quest/NPC/inventory copy → selects 4 Core + `copy-interactive-game` (and asserts NEITHER `copy-commercial-viability` NOR `copy-hostile-reader` is selected).
       - (c) Zero-signal prose → selects 4 Core only.
       - (d) `max_reviewers: 2` → asserts exact list `["copy-ai-tells", "copy-continuity-canon"]`.
       - (e) Score & tiebreak ordering: `max_reviewers: 5` where a later-in-catalog copy specialist has strictly more signal matches than an earlier one → higher-scoring specialist wins slot 5; plus repo-local `targets: copy` specialist tying a built-in specialist → `SourceRepo` wins the tie.
       - (f) Multi-word & path signal coverage: table-driven subtests proving `"room description"`, `"magic system"`, `"query letter"`, `"quests/"`, and `"world/"` each activate their intended specialist.
       - (g) Incompatible single (`security-abuse` with `kind: copy`, `copy-ai-tells` with `kind: spec`) and mixed (`[copy-ai-tells, security-abuse]`) `--charters` fail closed with `ErrValidation`.

### 2. Deliberate Break / Stress Check
- Temporarily allow `TargetBoth` to match `TargetCopy` in `CompatibleWith` and confirm the `CompatibleWith` matrix and `Estimate` isolation tests fail.
- Temporarily add generic `"room"` to `copy-interactive-game.yaml` activation signals and confirm subtest (a) (`max_reviewers: 10` + zero matched signals check) fails!
- Temporarily route `""`/`"auto"` through `recommendMode` in `ClassifyInputsWithKind` and confirm the auto `.go` no-repo parity row fails!
- Temporarily allow `kind: "spec"` with non-empty `diffSpec` in `ClassifyInputsWithKind` and confirm the `spec + diff` matrix row fails.

### 3. Green (Minimal Implementation)
- Update `internal/charter/charter.go` & `load.go`; author all 7 `internal/charter/builtin/copy-*.yaml` files.
- Implement `ValidKindOverrides`, `ParseKindOverride`, `recommendMode` (explicit non-auto kinds), and `ClassifyInputsWithKind` in `internal/estimator/classify.go`, plus `TargetCopy` selection in `internal/estimator/estimate.go`.
- Update existing `12 → 19` built-in count assertions in `internal/review/prompts_test.go`, `internal/service/service_test.go`, `internal/mcpserver/server_test.go`, and `internal/cli/mcp_test.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/charter/context.md` and `internal/estimator/context.md`.

---

## Stage 2: `TargetCopy` Editorial Prompt Rubrics & Fail-Closed Orchestrator Guard
**Files touched:**
- `internal/review/types.go`, `internal/review/prompts.go`, `internal/review/orchestrator.go`
- `internal/review/prompts_test.go`, `internal/review/orchestrator_test.go`, `internal/review/testdata/prompts_code_spec_*.golden`, `internal/review/context.md`
- `internal/service/bootstrap.go` (pass charter/resolved `TargetKind` to `ValidateCharterPromptBudget`)

### 1. Red (Tests & Guards First)
- **Pre-edit golden capture (FIRST step of Stage 2 Red, before modifying `prompts.go`):**
  - Run a one-shot test/helper against the UNMODIFIED `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, and `BuildStage4SystemPrompt` to write `internal/review/testdata/prompts_code_spec_*.golden` covering Stage 2, 3, and 4 × `(BAR, CAR)` × `(toolsEnabled: false, true)`.
- **Guards:**
  - `orchestrator.Run` fails closed with `secerr.ErrValidation` if `req.TargetKind` disagrees with ANY selected charter's `Targets` via shared `charter.CopyDomainMismatch` (e.g., copy charter with `""`/`TargetCode`/`TargetSpec`, code/spec charter with `TargetCopy`, or mixed `[both, copy]` / `[copy, both]` lists in any order).
  - `ValidateCharterPromptBudget(c, mode, targetKind)` validates each charter against its own target kind (all 19 built-in charters, BAR & CAR) and `ValidateStage4PromptBudget(mode, targetKind)` validates both code/spec and `TargetCopy` (BAR & CAR) strictly `<= 24 KiB`.
  - Code/spec prompts (`""`, `TargetCode`, `TargetSpec`) remain **exact byte-identical** to the captured pre-M15 goldens.
  - `TargetCopy` prompts embed the **exact byte-identical** `schema_version: 1` JSON Schema block as `TargetCode` prompts across Stage 2, 3, and 4.
- **Failing tests to write first:**
  1. `internal/review/prompts_test.go`:
     - `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden`: assert `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, and `BuildStage4SystemPrompt` for `""`, `TargetCode`, and `TargetSpec` are **exact byte-identical** to the pre-M15 `testdata/prompts_code_spec_*.golden` files (BAR & CAR × tools on/off).
     - `TestTargetCopyPrompts_EditorialRubricAndNoEngineeringLeakage`: across Stage 2, 3, and 4 × `(BAR, CAR)`:
       - Assert `TargetCopy` prompts contain editorial rubric wording (continuity/story-bible/reader impact), the explicit unstaged-chapter absence-claim Tier 2 rule, and mandated editorial inventory preservation (do not dismiss as nits or collapse locations) in **BOTH Stage 3 AND Stage 4**.
       - Assert ZERO engineering phrases appear: `"silent data/state corruption"`, `"security boundary flaws"`, `"broken invariants"`, `"shipped/reachable"`, `"repo check command"`, `"Simplification-first"`, `"config knobs"`.
       - Assert exact byte equality of the embedded `schema_version: 1` JSON Schema block extracted from `TargetCopy` vs `TargetCode` prompts for Stage 2, 3, and 4.
     - Extend `ValidateCharterPromptBudget` (all 19 built-in charters, each validated against its own target kind: `TargetCopy` for `copy-*`, `TargetCode` for `targets: both`) and `ValidateStage4PromptBudget` (both code/spec and `TargetCopy`, BAR & CAR) to assert `<= 24 KiB`.
  2. `internal/review/orchestrator_test.go`:
     - `TestRun_TargetCopyPromptPropagationAndMismatchGuard`:
       - Subtest A (copy happy path): recording fake provider runs `orchestrator.Run` with `TargetKind: charter.TargetCopy` + copy charter(s) → assert captured Stage 2, Stage 3, and Stage 4 system prompts contain the editorial copy rubric and zero engineering phrases.
       - Subtest B (mismatch guard): `orchestrator.Run` with single copy charter + `TargetKind: ""` / `TargetCode`, single code/spec charter + `TargetKind: TargetCopy`, AND mixed lists in BOTH orders (`[security-abuse, copy-ai-tells]` and `[copy-ai-tells, security-abuse]`) under `TargetCopy`, `TargetCode`, and `""` → all fail closed with `secerr.ErrValidation`.

### 2. Deliberate Break / Stress Check
- Temporarily mutate 1 character in the code/spec branch of `prompts.go` and confirm `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden` fails!
- Temporarily pass `""` instead of `req.TargetKind` into `BuildStage4SystemPrompt` in `orchestrator.go` and confirm Subtest A fails!
- Temporarily remove the Stage 3 mandated editorial inventory preservation sentence from `BuildStage3SystemPrompt` (`TargetCopy`) and confirm `TestTargetCopyPrompts_EditorialRubricAndNoEngineeringLeakage` fails!
- Temporarily remove the `TargetKind`-vs-charter mismatch guard in `orchestrator.Run` (or check only `req.Charters[0]`) and confirm Subtest B fails!
- Temporarily leave `"config knobs"` or `"repo check command"` in `evidenceCalibrationPromptRules` for `TargetCopy` and confirm `TestTargetCopyPrompts_EditorialRubricAndNoEngineeringLeakage` fails.

### 3. Green (Minimal Implementation)
- Add `TargetKind charter.TargetKind` to `review.Request` in `internal/review/types.go`.
- Update `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, `BuildStage4SystemPrompt`, `ValidateCharterPromptBudget`, and `ValidateStage4PromptBudget` in `internal/review/prompts.go` (using shared `schema_version: 1` JSON Schema constants).
- Add fail-closed `TargetKind`-vs-charter mismatch check in `orchestrator.Run` via `charter.CopyDomainMismatch`, and thread `targetKind` into `ValidateCharterPromptBudget` call sites in `internal/review/orchestrator.go` and `internal/service/bootstrap.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/review/context.md`.

---

## Stage 3: End-to-End `kind` Wiring (`service`, `mcpserver`, `cli`, `docs/mcp.md`)
**Files touched:**
- `internal/service/bootstrap.go`, `internal/service/review.go`, `internal/service/estimate.go`, `internal/service/charters.go`, `internal/service/service_test.go`, `internal/service/context.md`
- `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/jobs_test.go`, `internal/mcpserver/context.md`
- `internal/cli/bootstrap.go`, `internal/cli/review.go`, `internal/cli/estimate.go`, `internal/cli/review_test.go`, `internal/cli/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Strict MCP JSON Schemas (`additionalProperties: false`) accept `"kind"` (enum built from `estimator.ValidKindOverrides()`) on `skeptics_start_review`, `skeptics_review`, and `skeptics_estimate`, and `"target_kind": {"enum": ["code", "spec", "copy"]}` on `skeptics_list_charters`.
  - Direct non-MCP layers (`service.Review`, `service.Estimate`, `cli review --kind`, `cli estimate --kind`) independently reject invalid `kind` (`"blog"`) via shared `estimator.ParseKindOverride` with `secerr.ErrValidation`.
  - `prep.toEstimateRequest()` copies `Kind` identically (verified by `TestPreparedReviewToEstimateRequestParity`).
  - Copy targets `> 512 KiB` fail closed with `secerr.ErrValidation` across both `service.Estimate` and `service.Review` (zero silent truncation).
- **Failing tests to write first:**
  1. `internal/service/service_test.go`:
     - End-to-end `service.Review` + `service.Estimate` with `Kind: "copy"` (both auto-selected copy charters AND explicit `Charters: ["copy-ai-tells"]`) using recording fake provider: assert `TargetKind == TargetCopy` AND captured Stage 2/3/4 prompts contain the editorial rubric.
     - Direct invalid `Kind: "blog"` on BOTH `service.Review` and `service.Estimate` → `secerr.ErrValidation`.
     - `service.ListCharters` unfiltered returns all 19 built-ins (including all 7 `copy-*` IDs); `TargetKind: "copy"` returns exactly the 7 `copy-*` built-ins; `TargetKind: "spec"` excludes all 7 `copy-*` built-ins.
     - Table-driven oversized copy fail-closed test: `{service.Estimate, service.Review} × {exactly 512 KiB accepted, 512 KiB + 1 rejected with secerr.ErrValidation}` (zero silent truncation).
  2. `internal/mcpserver/server_test.go` & `jobs_test.go`:
     - Capturing fake-backend test invoking `skeptics_start_review` (async), `skeptics_review`, and `skeptics_estimate` with `"kind": "copy"` asserting exact `Kind == "copy"` received by service on all 3 tools.
     - `skeptics_list_charters` unfiltered returns 19 entries (including all 7 `copy-*` IDs) and `target_kind: "copy"` returns 7 copy entries.
     - Update `TestPreparedReviewToEstimateRequestParity` to include `Kind: "copy"`.
  3. `internal/cli/review_test.go`:
     - Capturing test for `review --kind copy`, `estimate --kind copy`, `review --kind copy --charters copy-ai-tells`, and `estimate --kind copy --charters copy-ai-tells` asserting both `Kind == "copy"` and `Charters` forwarded; direct `review --kind blog` and `estimate --kind blog` returning non-zero exit with `[validation]`.

### 2. Deliberate Break / Stress Check
- Temporarily omit copying `Kind` in `prepareReviewCall` (`internal/mcpserver/server.go`) and confirm `skeptics_start_review` / `skeptics_review` capturing tests fail.
- Temporarily omit setting `TargetKind: panel.classification.TargetKind` on `review.Request` in `internal/service/review.go` and confirm the end-to-end `service.Review` copy test fails (caught by Stage 2's fail-closed mismatch guard!).

### 3. Green (Minimal Implementation)
- Wire `Kind string` through `service` (`bootstrap.go`, `review.go`, `estimate.go`), `mcpserver` (`server.go`, `jobs.go`), and `cli` (`bootstrap.go`, `review.go`, `estimate.go`); add `TargetCopy` support to `service.ListCharters` (`charters.go`) and `listChartersInputSchema` (`server.go`).
- Update `docs/mcp.md` with `kind` parameter and copy-review example (passing story bible / style guide in `rules`).
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/service/context.md`, `internal/mcpserver/context.md`, and `internal/cli/context.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (`TargetCopy` Isolation & 7 Built-In Charters):** 19 built-ins load/validate (`4` copy core, `3` copy specialists with pairwise-disjoint signals), zero cross-domain leakage (single/reverse/mixed/repo-local), all `<= 24 KiB` against their own target rubric | - `LoadBuiltins() == 19`; `copy-ai-tells` escalation/carve-outs, `copy-prose-craft` Stage 3 exclusion, pairwise signal disjointness, `CompatibleWith`/`SelectForTarget` matrices + repo-local `targets: copy` test pass.<br>- Novel `"looked around the room"` (`max_reviewers: 10` + zero matched signals) selects commercial+hostile-reader and NOT interactive-game; DOGMud selects interactive-game only; score/tiebreak + multi-word/path signal tests pass.<br>- `ValidateCharterPromptBudget` passes all 19 charters against their own target kind. | `go test -count=1 -v ./internal/charter/... ./internal/estimator/... ./internal/review/...` |
| **DoD #2 (`TargetCopy` Editorial Rubrics & Fail-Closed Guard):** Stage 2/3/4 editorial prompts have zero engineering phrases (including `Simplification-first` / `config knobs`), unstaged-chapter Tier 2 cap, Stage 3 & Stage 4 mandated inventory preservation, byte-identical code/spec prompts vs pre-M15 goldens, identical `schema_version: 1` JSON Schema, `<= 24 KiB`, and fail-closed `orchestrator.Run` mismatch guard (single & mixed lists) | - `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden`, `TestTargetCopyPrompts_EditorialRubricAndNoEngineeringLeakage`, `ValidateStage4PromptBudget` (code/spec + copy), and `TestRun_TargetCopyPromptPropagationAndMismatchGuard` pass. | `go test -count=1 -v ./internal/review/...` |
| **DoD #3 (End-to-End `kind` Wiring & Guards):** `kind: auto\|code\|spec\|copy` wired across `estimator` (full matrix + exact auto parity), `service` (review/estimate/list_charters), MCP (4 tools), CLI (`review`/`estimate`), and `docs/mcp.md`; invalid `kind` fails closed at every layer; `> 512 KiB` copy fails closed on Estimate & Review | - Full `ClassifyInputsWithKind` matrix (auto parity pinned), capturing MCP/CLI/service tests (including async `start_review` and `--kind copy --charters copy-ai-tells`), `ListCharters` 19-charter & `target_kind: "copy"` tests, direct service/CLI `"blog"` rejection, and `512 KiB` boundary table pass. | `go test -count=1 -v ./internal/estimator/... ./internal/service/... ./internal/mcpserver/... ./internal/cli/...` |
| **DoD #4 (CI & Council CAR):** Full vet, Linux cross-compile, 13-package test suite, live Council CAR, and GitHub CI green | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, `gh run watch` green. | Full test suite + live CAR + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Copy Estimate Smoke Check:** Run `go run ./cmd/skeptics estimate --kind copy --target <sample chapter>` confirming 4 Core + `copy-commercial-viability` + `copy-hostile-reader` (and zero code/spec charters) are selected.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M15 spec, M15 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#21` (leaving v6 Epic `#20` open for M16 `#22`).

## Adversarial Review Log
- **Council of Skeptics BAR (`rev_64acc13508ad4e812a11d0e0f12320cc`, 6 reviewers, `6m 15s`, 0 timeouts):**
  - `A-001` (High) — Added pre-edit golden capture (`testdata/prompts_code_spec_*.golden`) + exact byte-equality test + 1-character code/spec deliberate break in Stage 2.
  - `A-002` (Medium) — Tightened `max_reviewers: 2` to exact list `["copy-ai-tells", "copy-continuity-canon"]` and added `max_reviewers: 5` score-ordering + repo-local tiebreak subtests in Stage 1.
  - `A-003` (Medium) — Added stable substring assertions for `copy-ai-tells` Tier 1 style-guide escalation, YAML front-matter, and table-separator carve-outs in Stage 1.
  - `A-004` (Medium) — Resolved `recommendMode` contradiction in spec & plan (`recommendMode` for explicit non-auto kinds; `""`/`"auto"` preserves exact legacy `ClassifyInputsWithRepo` parity), pinned auto matrix rows (including `.go` no-repo → `ModeCAR`), and added deliberate break.
  - `A-005` (Medium) — Extended inventory-preservation assertions to BOTH Stage 3 and Stage 4, added `copy-prose-craft` Stage 3 exclusion check, and added Stage 3 deliberate break.
  - `A-006` (Medium) — Added `"Simplification-first"` and `"config knobs"` to the `TargetCopy` banned-phrase list.
  - `A-007` (Medium) — Shared `schema_version: 1` JSON Schema constants and added exact byte-equality assertion of the embedded schema block between `TargetCopy` and `TargetCode` prompts.
  - `A-008` (Medium) — Added mixed-list cases in both orders (`[both, copy]` and `[copy, both]`) under `TargetCopy`, `TargetCode`, and `""` to `orchestrator.Run` Subtest B.
  - `A-009` (Medium) — Added cross-package `12 → 19` built-in count test updates in Stage 1 (`prompts_test.go`, `service_test.go`, `server_test.go`, `mcp_test.go`), plus `TargetCopy` (`"copy"`) filter & 19-charter listing coverage in `service.ListCharters` and `skeptics_list_charters` in Stage 3.
  - `A-010` (Low) — Added `--kind copy --charters copy-ai-tells` to CLI capturing tests for both `review` and `estimate`.
  - `A-011` (Medium) — Replaced `"dialogue"` with `"worldbuilding"` in `copy-hostile-reader` (eliminating overlap with `"dialogue tree"`), added pairwise token-level disjointness invariant test, multi-word & path signal tests, and `NOT copy-hostile-reader` on DOGMud fixture (b).
  - `A-012` (Medium) — Updated fixture (a) to `max_reviewers: 10` + zero matched signals assertion so the `"room"` deliberate break is guaranteed to fail regardless of slot capping.
  - `A-013` (Medium) — Threaded `targetKind` into `ValidateCharterPromptBudget` and updated `orchestrator.go` + `internal/service/bootstrap.go` call sites so copy charters are always budget-validated against the `TargetCopy` rubric.
  - `A-014` (Low) — Expanded oversized `> 512 KiB` copy fail-closed test to cover both `service.Estimate` and `service.Review` at the exact `512 KiB` / `512 KiB + 1` boundary.
  - `A-015` & `A-016` (Low, optional) — Unified `charter.CopyDomainMismatch` (without normalizing `""`) and `estimator.ValidKindOverrides()` / `ParseKindOverride(raw)` across layers.
