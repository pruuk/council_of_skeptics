# Plan: M16 — Large-Manuscript Sectioned Orchestration (Whole Novels)

- **Spec:** [m16-large-manuscript-sectioned-orchestration.md](../specs/m16-large-manuscript-sectioned-orchestration.md)
- **Issue / Epic:** `#22` (Parent: `#20`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M16 (`#22`) in **4 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR** and GitHub CI verification:
1. **Stage 1 — Deterministic Copy Section Splitter & Inline Section/Synthesis Packing (`internal/evidence`):**
   - Define neutral section & plan types (`CopySection`, `SectionSlice`, `SectionedPlan`, `SectionAssignment`, `RoleSection = "section"`) and single-source constants (`MaxManuscriptBytes = 4 MiB`, `MaxSections = 24`, `DefaultSectionMaxBytes = 128 KiB`, `MinAvailableSectionBudget = 16 KiB`, `MinSectionBytes = 4 KiB`, `MaxSectionBytesOverride = 384 KiB`, `MaxLedgerBytesPerSection = 4 KiB`, `Stage34FindingsReserveBytes = 64 KiB`, `MaxFindingsBytesPerUnit = 16 KiB`, `MaxSectionedInvocations = 160`, `MaxSectionedInputBytes = 40 MiB`) in `internal/evidence/section.go`.
   - Implement `SplitCopySections` (chapter/heading outside ```` ``` ````/`~~~` fences without prose false positives → scene-break → paragraph → UTF-8 line/rune fallback; BOM-stripped lossless preservation with CR `\r` bytes intact; greedy packing counting redacted bytes + per-slice `formatInlineSection` overhead; deterministic default auto-scale retry up to `availablePerSection` when `K > MaxSections`; writing `sections/S01.txt..SNN.txt`), plus `BuildSectionInlinePack`, `BuildSynthesisInlinePack` (wrapping ledgers in `WrapUntrustedData`), and exported `WorstCaseSynthesisOverheadBytes(k, maxLedgerBytes, findingsReserve)` (reusing `inlineFramingOverhead()` so admission and packing share ONE exact measurement).
2. **Stage 2 — Zero-LLM Work-Breakdown Planner & Pre-Launch Admission (`internal/estimator`):**
   - Implement `BuildSectionedPlan` in `internal/estimator/sections.go` producing ONE neutral `*evidence.SectionedPlan` shared by `Estimate` and `Review`: full-coverage per-section copy charters, bookend-scoped `copy-commercial-viability` (`S1` & `SK` for `K > 2`), fail-closed `ErrValidation` if any section has zero assigned charters (e.g., bookend-only `--charters copy-commercial-viability` with `K > 2`), Stage 2B synthesis strictly for whichever of `copy-continuity-canon` / `copy-narrative-coherence` are in the selected panel when `K >= 2`, exact `TotalStage2Invocations`, `WorstCaseAttempts`, `TotalPlannedInputBytes`, and fail-fast pre-launch admission checks (`MaxSectionedInvocations <= 160`, `MaxSectionedInputBytes <= 40 MiB`, and Stage 2B/3/4 admission via `evidence.WorstCaseSynthesisOverheadBytes` `<= MaxInlineBytes`).
3. **Stage 3 — Bounded Cross-Section Ledgers & Sectioned Orchestration (`internal/review`):**
   - Implement `internal/review/ledger.go`: `Stage2SectionLedgerSchema()` (`<= 24 KiB` prompt+schema budget), `SectionLedger` validation (`section_id` match, `12/12/8/8/8 × 120` runes), order-independent `MergeSectionLedgers` (`4 KiB`/section cap with priority truncation `plot_threads > characters > objects > timeline_events > locations` recording exact dropped counts in BOTH run warnings and `coverage_audit`, never `ErrValidation`), authoritative `[Si]` prefix normalization (stripping spoofed model prefixes) + Stage 2B `[Sa vs Sb]` tag validation against `1..K` (falling back to `[Cross-Section]`), per-unit `MaxFindingsBytesPerUnit` (`16 KiB`) cap + global `CompactSectionedFindings(..., Stage34FindingsReserveBytes = 64 KiB)` (preserving every per-section em-dash inventory first and recording any compacted/dropped counts in warnings + `coverage_audit`), and zero-LLM quote & em-dash count grounding against `sections/SNN.txt`.
   - Implement `internal/review/sectioned.go` and hook into `orchestrator.Run`: fail-closed guard if `req.SectionedPlan != nil && req.TargetKind != charter.TargetCopy`; inline-only `toolsEnabled = false` on ALL stages (2A, 2B, 3, 4); parallel Stage 2A bounded by `MaxConcurrency` with deterministic per-section quorum (`< ceil(assigned/2)` fails run; quorum-met missing ledger records `coverage_audit` gap + `[Si: LEDGER MISSING]` marker); Stage 2B cross-section ledger synthesis (untrusted-framed ledgers; graceful failure gap); global Stage 3 (1 pass per selected charter) & Stage 4 (1 pass) preserving every per-section em-dash inventory and emitting ONE unified `schema_version: 1` result.
4. **Stage 4 — End-to-End Wiring (`internal/service`, `internal/mcpserver`, `internal/cli`, `docs/mcp.md`):**
   - Wire `resolve kind → select caps → single-pass check (BEFORE MaxManuscriptBytes so read-only multi-file copy up to 16 MiB never regresses) → stage/split → plan → admit` in `internal/service/bootstrap.go`, `estimate.go` (owning `SectionedEstimateJSON` with `omitempty` and bypassing legacy unconditional `CheckPrimaryInlineBudget` when sectioned mode activates), and `review.go`.
   - Wire `SectionMaxBytes` (`section_bytes` in MCP `reviewInput`/`estimateInput`, `--section-bytes` in CLI `review`/`estimate`, rejected negative, outside `[4 KiB, 384 KiB]`, and on non-copy targets).
   - Update `docs/mcp.md` with large-manuscript behavior, `section_bytes`, `skeptics_estimate` breakdown, effective story-bible rules ceiling, and agent work-breakdown guidance.

**Shared helpers unified:**
- `evidence.SectionedPlan`, single-source M16 constants, and `WorstCaseSynthesisOverheadBytes` in `internal/evidence/section.go` (shared by `estimator`, `service`, `review` with zero `review → estimator` import).
- `buildInlineFraming`, `inlineFramingOverhead`, `formatInlineSection`, and `WrapUntrustedData` in `internal/evidence/inline.go` (reused by `BuildSectionInlinePack` and `BuildSynthesisInlinePack`).
- `invokeWithTimeoutRetry`, `sortAndIndexFindingsWithPrefix`, and `enforceDegradationAudit` in `internal/review/orchestrator.go` (reused by `sectioned.go`).

---

## Stage 1: Deterministic Copy Section Splitter & Inline Packing (`internal/evidence`)
**Files touched:**
- `internal/evidence/types.go` (add `RoleSection = "section"`, optional `TargetMaxFileBytes int64` on `Caps` so `evidence` stays kind-agnostic)
- `internal/evidence/stage.go` (use `effectiveTargetMaxFileBytes` defaulting to `Caps.MaxFileBytes` when reading target files)
- `internal/evidence/section.go`, `internal/evidence/section_test.go`, `internal/evidence/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `evidence` remains kind-agnostic: `Caps.TargetMaxFileBytes` defaults to `Caps.MaxFileBytes` (`512 KiB`) when `0`.
  - **Exact lossless reconstruction:** Concatenating all `SectionSlice` bytes reproduces 100% of BOM-stripped redacted input bytes **with CR (`\r`) bytes preserved** (never rewriting CRLF→LF in `sections/SNN.txt`).
  - **Bounded packing:** Every section satisfies `SerializedInlineBytes <= effectiveSectionMaxBytes`, `sum(slice.ByteCount) == TotalBytes`, and exact bytes match staged `sections/SNN.txt`.
  - **Hard limits:** `MaxManuscriptBytes` (`4 MiB`), `MaxSections` (`24`), `MinAvailableSectionBudget` (`16 KiB`), and `section_bytes ∈ [4 KiB, 384 KiB]` fail closed with `secerr.ErrValidation`.
- **Failing tests to write first (`internal/evidence/section_test.go`):**
  1. Structural splitting table test:
     - Markdown ATX headings (`# Chapter 1`, `## Part II`) and standalone plain-text headers (`Chapter 1`, `Part II`, `Prologue`, `Epilogue`).
     - False-positive prose lines (`"Part of me wondered..."`, `"Act now, she said."`, `"Book the tickets."`) MUST NOT create heading splits.
     - Fenced code blocks (` ``` ` and `~~~`) containing `# Not a heading` MUST NOT split; **unclosed fence** asserts exact section count and that headings after the lone unclosed fence still split deterministically.
     - CRLF (`\r\n`) and UTF-8 BOM (`\xEF\xBB\xBF`) preserve exact CR bytes in `sections/SNN.txt` and accurate 1-based `StartLine..EndLine`.
     - Oversized chapter subdivided on scene breaks (`***`, `---`) and blank-line paragraphs; giant single-line multi-byte UTF-8 paragraph (`"é"`, `"—"`, CJK) split strictly on valid UTF-8 rune boundaries (`utf8.ValidString`).
     - Multi-file greedy packing combining small chapters up to `sectionMaxBytes`.
     - On EVERY case: assert lossless BOM-stripped byte equality (with CR preserved), `SerializedInlineBytes <= effectiveSectionMaxBytes`, `sum(slice.ByteCount) == TotalBytes`, and staged `sections/SNN.txt` byte match.
  2. Boundary & auto-scaling tests:
     - `4 MiB - 1` manuscript with default `section_bytes == 0` (including chaptered `0.55×` and `1.05×` section-size distributions, plus `2 MiB` with `30 × 70 KiB` chapters!) auto-scales `sectionMaxBytes` up to `availablePerSection`, yields `K <= 24`, and satisfies `SerializedInlineBytes <= effectiveSectionMaxBytes` for every section!
     - `4 MiB + 1` manuscript → `secerr.ErrValidation`.
     - `25` sections (`> MaxSections` when fixed `section_bytes` forces 25) → `secerr.ErrValidation`.
     - `availablePerSection == 16 KiB - 1` → `secerr.ErrValidation`; `16 KiB` → succeeds.
     - `section_bytes` at `-1` (reject), `4 KiB - 1` (reject), `4 KiB` (accept), `384 KiB` (accept), `384 KiB + 1` (reject).
  3. Inline pack & overhead tests:
     - `BuildSectionInlinePack(ws, section, maxBytes)` includes ONLY `task + rules + section Si` (never `Sj`) and passes `<= maxBytes`.
     - `BuildSynthesisInlinePack(ws, ledgerText, maxBytes)` wraps `ledgerText` inside `<<<UNTRUSTED_EVIDENCE_<nonce>>>` delimiters alongside `task + rules` and fails closed with `secerr.ErrValidation` when overflowing `maxBytes`.
     - `WorstCaseSynthesisOverheadBytes(k, maxLedgerBytes, findingsReserve)` boundary test verifying a max-size `K=24` synthesis pack fits whenever `WorstCaseSynthesisOverheadBytes + task + rules <= MaxInlineBytes`.

### 2. Deliberate Break / Stress Check
- Temporarily omit `formatInlineSection` header overhead from greedy packing in `section.go` and confirm the tight-budget packing test fails!
- Temporarily relax the plain-text heading regex to match `^(?i)part\b` and confirm the `"Part of me..."` false-positive test fails!
- Temporarily rewrite CRLF→LF in output slices and confirm the CRLF lossless byte-equality test fails!
- Temporarily skip `WrapUntrustedData` in `BuildSynthesisInlinePack` and confirm the nonce-delimiter assertion fails!

### 3. Green (Minimal Implementation)
- Update `internal/evidence/types.go` and `internal/evidence/stage.go`; implement `internal/evidence/section.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/evidence/context.md`.

---

## Stage 2: Zero-LLM Work-Breakdown Planner & Pre-Launch Admission (`internal/estimator`)
**Files touched:**
- `internal/estimator/sections.go`, `internal/estimator/sections_test.go`, `internal/estimator/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `BuildSectionedPlan` fails closed with `secerr.ErrValidation` on:
    - Any section having zero assigned charters (e.g., bookend-only `--charters copy-commercial-viability` with `K > 2`).
    - `TotalStage2Invocations > 160` (`MaxSectionedInvocations`).
    - `TotalPlannedInputBytes > 40 MiB` (`MaxSectionedInputBytes`).
    - Stage 2B/3/4 pre-launch admission overflow (`task + rules + evidence.WorstCaseSynthesisOverheadBytes(K, 4 KiB, 64 KiB) > MaxInlineBytes`).
  - `BuildSectionedPlan` returns `nil, nil` when `len(sections) <= 1`.
- **Failing tests to write first (`internal/estimator/sections_test.go`):**
  1. `K=1` → returns `nil` (single-pass).
  2. `K=2` with explicit 6-charter panel (`4 Core + copy-commercial-viability + copy-hostile-reader`) → `copy-commercial-viability` assigned `[S1, S2]`; all other 5 assigned `[S1, S2]`; Stage 2B `[copy-continuity-canon, copy-narrative-coherence]`; exact `TotalStage2Invocations == 14`.
  3. `K=5` with explicit 6-charter panel → `copy-commercial-viability` assigned ONLY `[S1, S5]` (bookends); all other 5 assigned `[S1..S5]`; exact `TotalStage2Invocations == 29`, `WorstCaseAttempts`, `TotalPlannedInputBytes`, and non-empty `Guidance`.
  4. **Stage 2B subset tests:** `K=5` with ONLY `[copy-ai-tells, copy-continuity-canon]` → Stage 2B contains ONLY `[copy-continuity-canon]`; `K=5` with ONLY `[copy-ai-tells, copy-prose-craft]` → Stage 2B is empty (`[]`).
  5. **Bookend-only unassigned-section guard:** `K=5` with ONLY `[copy-commercial-viability]` → fails closed with `secerr.ErrValidation` naming unassigned sections (`S2..S4`).
  6. **Exact invocation boundary tests (naming exact panels, all other guards passing):**
     - `K=24` with all 6 full-coverage copy charters + `copy-commercial-viability` → exact `TotalStage2Invocations == 148` (`24×6 + 2 + 2 <= 160`), passes (including with a `64 KiB` story bible + `4 MiB - 1` novel under `40 MiB`!).
     - Exact `160` boundary (e.g., `K=20` with 8 full-coverage charters `[6 builtin + 2 repo-local]` and no Stage 2B → `160`) → accepted!
     - Exact `161` boundary (`K=23` with 7 full-coverage charters `[6 builtin + 1 repo-local]`, no Stage 2B → `161`, with small `1 KiB` sections & `0` rules so `40 MiB` & `512 KiB` admission BOTH pass!) → rejected with `secerr.ErrValidation` naming invocation limit!
  7. **Isolated `MaxSectionedInputBytes` (`> 40 MiB`) test:** fixture with `K=24`, `TotalStage2Invocations <= 160`, and `task + rules + WorstCaseSynthesisOverheadBytes <= 512 KiB` (so ONLY `40 MiB` trips!) → rejected with `secerr.ErrValidation` naming input-bytes limit!
  8. **Isolated Stage 2B/3/4 admission test:** fixture with `K=24`, `TotalStage2Invocations <= 160`, `TotalPlannedInputBytes <= 40 MiB`, and `rules + task + WorstCaseSynthesisOverheadBytes > 512 KiB` (so ONLY admission trips!) → rejected with `secerr.ErrValidation` naming synthesis/Stage 3/4 budget!

### 2. Deliberate Break / Stress Check
- Temporarily assign `copy-commercial-viability` to all sections for `K=5` and confirm test #3 fails!
- Temporarily remove the `MaxSectionedInvocations` (`160`) check and confirm test #6 (`161`) fails!
- Temporarily remove the `MaxSectionedInputBytes` (`40 MiB`) check and confirm test #7 fails!
- Temporarily remove the Stage 2B/3/4 admission check and confirm test #8 fails!

### 3. Green (Minimal Implementation)
- Implement `BuildSectionedPlan` in `internal/estimator/sections.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/estimator/context.md`.

---

## Stage 3: Bounded Ledgers & Sectioned Orchestration (`internal/review`)
**Files touched:**
- `internal/review/types.go` (add `SectionedPlan *evidence.SectionedPlan` to `review.Request`)
- `internal/review/ledger.go`, `internal/review/sectioned.go`, `internal/review/prompts.go`, `internal/review/orchestrator.go`
- `internal/review/sectioned_test.go`, `internal/review/prompts_test.go`, `internal/review/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `orchestrator.Run` fails closed with `secerr.ErrValidation` if `req.SectionedPlan != nil && req.TargetKind != charter.TargetCopy`.
  - Sectioned mode enforces `toolsEnabled = false` (`ReadOnlyDisabled`) on EVERY Stage 2A, 2B, 3, and 4 invocation.
  - `Stage2SectionLedgerSchema()` + ledger/synthesis/sectioned prompts stay strictly `<= 24 KiB`; `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden` remains 100% byte-identical.
  - Authoritative provenance grammar: Stage 2A strips any model-emitted leading `[S...]` prefix and stamps `[Si] `; Stage 2B validates `[Sa vs Sb]` against `1..K` and falls back to `[Cross-Section]` on out-of-range/malformed tags; `section_id` mismatch triggers semantic validation / repair.
  - Bounded findings: enforce `MaxFindingsBytesPerUnit` (`16 KiB`) per Stage 2A unit AND global `CompactSectionedFindings(..., Stage34FindingsReserveBytes = 64 KiB)` (preserving every per-section em-dash inventory first, recording exact compacted/dropped counts in BOTH run warnings and `coverage_audit`), guaranteeing Stage 3/4 packs are always `<= MaxInlineBytes`.
  - Zero-LLM grounding verifies Stage 2A `verified_source` quoted snippets AND em-dash inventory counts against staged `sections/SNN.txt`, downgrading unmatched quotes, cross-section quotes, or wrong em-dash counts to `target_text_only` with an audit note.
  - Quorum & degradation: per-section `< ceil(assigned/2)` fails the run (non-validation error); quorum-met missing ledger records `coverage_audit` gap + `[Si: LEDGER MISSING DUE TO TIMEOUT]` marker for Stage 2B; Stage 2B total failure records `coverage_audit` gap + warning.
- **Failing tests to write first (`internal/review/sectioned_test.go` & `prompts_test.go`):**
  1. `Stage2SectionLedgerSchema()` validation & `<= 24 KiB` prompt+schema budget check across ledger, synthesis, and sectioned Stage 3/4 prompts.
  2. `MergeSectionLedgers` & provenance tag tests:
     - Canonical charter ordering (`copy-continuity-canon` then `copy-narrative-coherence`), case-insensitive dedup, priority-ordered `4 KiB` truncation (`plot_threads > characters > objects > timeline_events > locations`) asserting exact dropped counts in BOTH warnings AND `coverage_audit` with `err == nil`.
     - Negative tests: mismatched `section_id`, oversized arrays (`> 12`/`> 8`), spoofed Stage 2A `[S1 vs S9]` prefix stripped & replaced with `[Si]`, out-of-range Stage 2B `[S99 vs S1]` normalized to `[Cross-Section]`.
  3. **Global findings cap saturation test (`K=24` / saturated units):** every unit returns findings at `MaxFindingsBytesPerUnit` (`16 KiB`) plus per-section em-dash inventories → assert Stage 3/4 prompt stays `<= MaxInlineBytes`, every section's em-dash inventory survives, and compacted/dropped counts are recorded in BOTH warnings and `coverage_audit`.
  4. **Determinism under concurrency (`MaxConcurrency >= totalUnits`):** fake provider with reversed/variable completion delays across multiple runs asserts byte-identical merged ledgers, warnings, and `F-NNN` finding IDs.
  5. **Sentinel-based end-to-end recorded-prompt test (3-section manuscript):**
     - Stage 2A recorded prompts for `Si`: `ToolPolicy == ReadOnlyDisabled`, contain ONLY `SENTINEL_PROSE_Si` (never `Sj`).
     - Stage 2B recorded prompt: `ToolPolicy == ReadOnlyDisabled`, contains ALL `SENTINEL_LEDGER_S1..S3` inside `<<<UNTRUSTED_EVIDENCE_...>>>` delimiters, ZERO raw prose sentinels.
     - Stage 3 recorded prompts: call count == `len(selectedCharters)` (NOT `K × selected`), `ToolPolicy == ReadOnlyDisabled`, ledger sentinels inside `<<<UNTRUSTED_EVIDENCE_...>>>`, ZERO raw prose sentinels, contain every section's em-dash inventory (`[S1]`, `[S2]`, `[S3]`).
     - Stage 4 recorded prompt: `ToolPolicy == ReadOnlyDisabled`, ledger sentinels inside `<<<UNTRUSTED_EVIDENCE_...>>>`, ZERO raw prose sentinels, contains every section's em-dash inventory.
  6. **Zero-LLM grounding table test:**
     - Fabricated prose quote not in `sections/S02.txt` → downgraded to `target_text_only` + audit note.
     - Cross-section quote (quote from `S01.txt` cited in an `S2` finding) → downgraded to `target_text_only` + audit note.
     - Inflated em-dash inventory count (claims 40 em-dashes when `S02.txt` has 3) → downgraded to `target_text_only` + audit note.
     - Positive control: accurate quote & accurate em-dash count present in `S02.txt` → stays `verified_source`!
  7. **Quorum & failure-injection tests:**
     - Section at exact quorum (`ceil(N/2)`) succeeds with degradation audit entry.
     - Section at `quorum - 1` while ALL other sections are 100% healthy (so global quorum WOULD pass!) → fails the run with a non-validation error (`!errors.Is(err, secerr.ErrValidation)`).
     - Quorum-met section where both ledger producers time out → records `coverage_audit` gap naming `Si` AND injects `[Si: LEDGER MISSING DUE TO TIMEOUT]` into Stage 2B's recorded prompt.
     - Stage 2B total failure → records `coverage_audit` gap + run warning without failing the run.
  8. **Fail-closed guard test:** `req.SectionedPlan != nil` with `TargetCode` or `TargetSpec` → `secerr.ErrValidation` with zero provider calls.

### 2. Deliberate Break / Stress Check
- Temporarily skip stripping model-emitted `[S1 vs S9]` prefix in Stage 2A normalization → anti-spoofing test fails.
- Temporarily skip em-dash count verification in zero-LLM grounding → wrong-count grounding test fails.
- Temporarily check global quorum instead of per-section quorum → quorum-1 (healthy-others) test fails!
- Temporarily merge ledgers in completion order instead of canonical order → concurrency determinism test fails!
- Temporarily swap truncation priority (`locations` ahead of `plot_threads`) → priority truncation test fails!
- Temporarily skip `CompactSectionedFindings` → `K=24` saturation test fails!
- Temporarily pass raw section prose into Stage 2B → sentinel isolation test fails.
- Temporarily allow `req.SectionedPlan != nil` with `TargetSpec` → fail-closed guard test fails.

### 3. Green (Minimal Implementation)
- Implement `internal/review/ledger.go`, `internal/review/sectioned.go`, prompt builders in `internal/review/prompts.go`, and hook in `internal/review/orchestrator.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/review/context.md`.

---

## Stage 4: End-to-End Wiring (`service`, `mcpserver`, `cli`, `docs/mcp.md`)
**Files touched:**
- `internal/service/bootstrap.go`, `internal/service/estimate.go` (owns `SectionedEstimateJSON` + `EstimateJSON.Sectioned` with `omitempty`), `internal/service/review.go`, `internal/service/service_test.go`, `internal/service/context.md`
- `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/jobs_test.go`, `internal/mcpserver/context.md`
- `internal/cli/bootstrap.go`, `internal/cli/review.go`, `internal/cli/estimate.go`, `internal/cli/review_test.go`, `internal/cli/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Exact `service` order: `resolve kind → select caps → single-pass check (BEFORE MaxManuscriptBytes) → stage/split → plan → admit` (zero provider calls on admission rejection).
  - For `TargetCopy` in `service.Estimate`, legacy `CheckPrimaryInlineBudget` is used ONLY as single-pass eligibility (bypassed when sectioned mode activates).
  - `SectionedEstimateJSON` uses `json:"sectioned,omitempty"` so single-pass JSON omits the `"sectioned"` key completely.
  - `TargetCode` and `TargetSpec` `> 512 KiB` STILL fail closed with `secerr.ErrValidation`; non-zero `section_bytes` on non-copy target fails closed with `secerr.ErrValidation`.
  - `prep.toEstimateRequest()` copies `SectionMaxBytes` identically (verified by `TestPreparedReviewToEstimateRequestParity`).
- **Failing tests to write first:**
  1. `internal/service/service_test.go`:
     - **Estimate-vs-Review exact parity + `SectionedEstimateJSON` golden wire test:** 600 KiB multi-chapter synthetic novel (`kind: "copy"`) → assert exact `SectionedEstimateJSON` JSON fields (`section_count`, `section_max_bytes`, `total_manuscript_bytes`, `total_stage2_invocations`, `worst_case_attempts`, `total_planned_input_bytes`, `sections`, `assignments` with `includes_cross_section_synthesis`, `guidance`); assert `service.Review` (fake recording provider) dispatches the EXACT same `(charter, section)` set & count as `Estimate.Sectioned` and returns a valid `schema_version: 1` result.
     - **Single-pass & activation boundary matrix:**
       - `read-only` access with exactly `512 KiB` copy file (`section_bytes: 0`) → single-pass (`"sectioned"` JSON key absent, M15 call count).
       - `read-only` access with multi-file copy totaling `> 4 MiB` (each file `<= 512 KiB`, `section_bytes: 0`) → stays single-pass (no M15 regression!).
       - `inline` access at exact largest size where `framing + task + rules + target == MaxInlineBytes` (`section_bytes: 0`) → single-pass (`"sectioned"` key absent); `+1` byte → triggers sectioned mode!
       - Two `300 KiB` copy files (combined `> 512 KiB`): `inline` → sectioned; `read-only` (`section_bytes: 0`) → single-pass.
       - Explicit `section_bytes: 16384` on `100 KiB` copy → triggers sectioned (`K >= 2`); explicit `section_bytes: 262144` on `100 KiB` copy (`K == 1`) → stays single-pass (`Sectioned == nil`).
       - Clamped `section_bytes: 393216` (`384 KiB`) under large `rules` → `effective section_max_bytes == availablePerSection`.
       - Negative `section_bytes: -1` → `secerr.ErrValidation`; multi-file inline total `4 MiB + 1` (e.g., ten `420 KiB` files) → `secerr.ErrValidation` with ZERO provider calls.
       - `600 KiB` `spec` or `code` target → STILL fails closed with `secerr.ErrValidation`.
     - **Pre-launch admission rejection test:** large `rules` + high `K` → `service.Review` fails with `secerr.ErrValidation` naming synthesis/Stage 3/4 budget and **ZERO** provider calls!
     - **Non-copy `section_bytes` rejection:** `Kind: "spec"` + `SectionMaxBytes: 16384` → `secerr.ErrValidation` on both `Estimate` and `Review`.
  2. `internal/mcpserver/server_test.go` & `jobs_test.go`:
     - Capturing tests verifying `"section_bytes": 16384` forwards identically on `skeptics_start_review`, `skeptics_review`, and `skeptics_estimate`; single-pass `skeptics_estimate` JSON omits `"sectioned"` key; `TestPreparedReviewToEstimateRequestParity` includes `SectionMaxBytes`.
  3. `internal/cli/review_test.go`:
     - Capturing tests for `review --kind copy --section-bytes 16384` and `estimate --kind copy --section-bytes 16384`; single-pass `estimate --json` omits `"sectioned"` key; direct rejection of `--section-bytes -1`, `--section-bytes 100` (`< 4 KiB`), and `--kind spec --section-bytes 16384` with `[validation]`.

### 2. Deliberate Break / Stress Check
- Temporarily omit passing `SectionedPlan` from `service/review.go` to `review.Request` → Estimate-vs-Review parity test fails.
- Temporarily leave legacy unconditional `CheckPrimaryInlineBudget` in `service/estimate.go` → `600 KiB` inline copy estimate fails.
- Temporarily allow `TargetSpec` to use `MaxManuscriptBytes` in `service/bootstrap.go` → `600 KiB spec` fail-closed test fails.
- Temporarily omit copying `SectionMaxBytes` in `prepareReviewCall` (`internal/mcpserver/server.go`) → MCP capturing tests fail.

### 3. Green (Minimal Implementation)
- Wire `SectionMaxBytes` and sectioned staging/planning/admission in `internal/service/`, `internal/mcpserver/`, and `internal/cli/`.
- Update `docs/mcp.md` with large-manuscript sectioned copy-review documentation, `section_bytes`, `skeptics_estimate` breakdown, effective rules ceiling, and agent work-breakdown guidance.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/service/context.md`, `internal/mcpserver/context.md`, and `internal/cli/context.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (Deterministic Splitter & Packing):** Lossless BOM-stripped (CR-preserved) chapter/heading → scene → paragraph → UTF-8 rune splitting, inline-header-aware packing, auto-scale retry up to `availablePerSection`, consistent bounds (`4 MiB`, `24` sections, `16 KiB` floor, `[4 KiB, 384 KiB]` override) | - Every `section_test.go` case passes lossless CR-preserved equality, `SerializedInlineBytes <= effectiveSectionMaxBytes`, `4 MiB - 1` & `30×70 KiB` auto-scaling pass, `4 MiB + 1` & `25` sections reject, false-positive prose/fence/unclosed-fence/CRLF/BOM cases, `WorstCaseSynthesisOverheadBytes` boundary test. | `go test -count=1 -v ./internal/evidence/...` |
| **DoD #2 (Shared Work-Breakdown Plan & Admission):** Zero-LLM `BuildSectionedPlan` with bookend `copy-commercial-viability`, zero-assigned-section guard, exact Stage 2B subset, `<= 160` invocations, `<= 40 MiB` planned input bytes, Stage 2B/3/4 admission via shared helper, exact Estimate-vs-Review parity | - `sections_test.go` (`K=1,2,5,24`, exact `148`/`160`/`161`, isolated `40 MiB` & admission rejects, Stage 2B subsets, bookend-only reject) + `service_test.go` Estimate-vs-Review parity & `SectionedEstimateJSON` golden JSON tests pass. | `go test -count=1 -v ./internal/estimator/... ./internal/service/...` |
| **DoD #3 (Bounded Ledgers & Sectioned Orchestration):** `<= 4 KiB`/section canonical merged ledgers wrapped in `WrapUntrustedData`, authoritative `[Si]` & validated `[Sa vs Sb]` tags, `16 KiB`/unit + `64 KiB` global findings compaction preserving every em-dash inventory, zero-LLM quote & em-dash count grounding, per-section quorum/degradation, concurrency determinism, inline-only Stage 2A/2B/3/4 | - `sectioned_test.go` (budget, merge/truncation in warnings + `coverage_audit`, anti-spoofing, `K=24` saturation, `MaxConcurrency >= units` determinism, sentinel prompt & tool-policy isolation across 2A/2B/3/4, quote/count/cross-section grounding, quorum-1 healthy-others & Stage 2B failure injection, non-copy guard) passes. | `go test -count=1 -v ./internal/review/...` |
| **DoD #4 (Backward Compat, Wiring & Docs):** Single-pass copy (`<= 512 KiB`, `section_bytes == 0`), read-only multi-file copy (`> 4 MiB` up to `16 MiB`), and all code/spec unchanged; `section_bytes` wired across service/MCP/CLI; `docs/mcp.md` updated | - Full activation & boundary matrix (`512 KiB` read-only, exact `MaxInlineBytes` vs `+1`, `> 4 MiB` read-only, explicit `section_bytes` K>=2/K==1/clamped/negative, `4 MiB+1` multi-file, `600 KiB` spec/code reject), MCP/CLI capturing & `omitempty` tests, `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden` pass. | `go test -count=1 -v ./internal/service/... ./internal/mcpserver/... ./internal/cli/...` |
| **DoD #5 (CI & Council CAR):** Full vet, Linux cross-compile, 13-package suite, live Council CAR, and GitHub CI green | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, `gh run watch` green. | Full test suite + live CAR + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Large-Manuscript Smoke Check:** Generate a temporary `~600 KiB` multi-chapter synthetic novel, run `go run ./cmd/skeptics estimate --kind copy --profile ci --json --target <temp novel>`, verify the JSON `sectioned` breakdown (`section_count`, `assignments`, `total_stage2_invocations`, `total_planned_input_bytes`) is populated cleanly, and delete the temp file.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M16 spec, M16 plan]`) over completed Stages 1–4, fix any actionable findings, re-verify tests.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#22` AND v6 Epic `#20`!

## Adversarial Review Log
- **Council of Skeptics BAR (`rev_a2f196d34799c8ccc234693509eac0bd`, 6 reviewers, `8m 01s`, 0 timeouts):**
  - `A-001` (High) — Added `MaxFindingsBytesPerUnit = 16 KiB` + global `CompactSectionedFindings(..., Stage34FindingsReserveBytes = 64 KiB)` preserving every per-section em-dash inventory first and auditing compacted/dropped counts in warnings + `coverage_audit`, plus `K=24` saturation test & deliberate break.
  - `A-002` (High) — Added deterministic auto-scale retry up to `availablePerSection` when default packing yields `K > 24`, plus `0.55×`/`1.05×` chapter-size and `30 × 70 KiB` (`2 MiB`) + `4 MiB - 1` tests.
  - `A-003` (High) — Extended sentinel recorded-prompt test to assert `ToolPolicy == ReadOnlyDisabled`, `<<<UNTRUSTED_EVIDENCE_...>>>` ledger framing, zero raw prose sentinels across Stage 2B, 3, and 4, and exact Stage 3 call count == `len(selectedCharters)`.
  - `A-004` (Medium) — Tightened lossless invariant to BOM-stripped redacted bytes with CR (`\r`) preserved, added CRLF deliberate break, and pinned exact unclosed-fence expected section count + post-fence splitting.
  - `A-005` (Medium) — Assigned `SectionedEstimateJSON` to `internal/service/estimate.go` with `K=5` golden wire JSON test + single-pass `"sectioned"` key absence (`omitempty`) tests for MCP & CLI.
  - `A-006` (Medium) — Added fail-closed `ErrValidation` in `BuildSectionedPlan` when any section has zero assigned charters (e.g., bookend-only `--charters copy-commercial-viability` with `K > 2`) + `K=5` test.
  - `A-007`, `A-008` (Medium) — Pinned exact charter sets (`148` at `K=24`, exact `160` accept / `161` reject), isolated each fail-closed guard test so no other guard masks it, and added individual deliberate breaks for `160` and `40 MiB`.
  - `A-009`, `A-010`, `A-011`, `A-014` (Medium/Low) — Added `coverage_audit` dropped-count assertion + Stage 2B subset planner tests; added wrong-count, cross-section quote, and positive-control grounding tests + deliberate break; added quorum-1 (healthy-others), completion-order, and truncation-priority deliberate breaks + `MaxConcurrency >= totalUnits`; added Stage 2B `[Sa vs Sb]` range validation falling back to `[Cross-Section]`.
  - `A-012`, `A-013`, `A-015`–`A-018` (Medium/Low/Concerns) — Added full activation matrix (`section_bytes` K>=2, K==1, clamped, negative, multi-file `4 MiB+1`, `read-only` `512 KiB` & `> 4 MiB`, inline `MaxInlineBytes` vs `+1`); exported `evidence.WorstCaseSynthesisOverheadBytes` for admission/packing parity; raised `MaxSectionedInputBytes` to `40 MiB`; ordered single-pass check before `MaxManuscriptBytes`; bypassed legacy unconditional `CheckPrimaryInlineBudget` in `Estimate` for sectioned copy (+ deliberate break).
