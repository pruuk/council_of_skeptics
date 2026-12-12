# Spec: M16 — Large-Manuscript Sectioned Orchestration (Whole Novels)

- **Epic / Issue:** `#20` / `#22`
- **Status:** `Approved`
- **Scope:** Support reviewing very large single files and multi-chapter manuscripts (`> 512 KiB`, up to `4 MiB`) in explicit `kind: "copy"` mode via deterministic chapter/section splitting, bounded parallel per-section charter deployment, compact untrusted-framed cross-section continuity/entity ledgers, and unified `schema_version: 1` reporting.

## 1. Problem & Goal
In M15 (`#21`), copy reviews fit within the `512 KiB` single-file and inline budget (`MaxFileBytes` / `MaxInlineBytes`), and larger manuscripts fail closed with `secerr.ErrValidation`. A full novel (80,000–250,000 words ≈ `500 KiB`–`1.6 MiB`) or a large multi-chapter game-copy dump cannot fit in a single prompt without either overflowing context or losing detail.

M16 solves this in `TargetCopy` mode ONLY by:
1. **Deterministic Section Splitting:** Splitting large copy targets along natural chapter/heading → scene-break → paragraph → UTF-8 line boundaries and greedily packing consecutive small chapters into balanced sections (counting redacted bytes plus exact per-slice inline framing overhead).
2. **Guided, Bounded Work Breakdown:** Computing ONE deterministic `SectionedPlan` (shared by `Estimate` and `Review`, previewed zero-LLM in `skeptics_estimate` / `cli estimate`, plus orchestrator guidance in `docs/mcp.md`) so multiple instances of the same charter run in parallel on different sections (`copy-ai-tells@S1`, `copy-ai-tells@S2`, ...), strictly isolated via inline per-section packs and bounded by `MaxConcurrency`.
3. **Cross-Section Continuity & Plot Ledgers:** Having per-section `copy-continuity-canon` and `copy-narrative-coherence` runs emit a compact, bounded structured ledger (`characters`, `objects`, `locations`, `timeline_events`, `plot_threads`), then running a dedicated cross-section synthesis pass over all section ledgers (wrapped in untrusted-data framing) + staged story bible (`rules`) to catch contradictions across distant chapters (e.g., Ch. 1 vs Ch. 18) without overflowing context windows.
4. **Unified `schema_version: 1` Report:** Flowing all per-section and cross-section findings (after zero-LLM quote/em-dash grounding against `sections/SNN.txt`) through global Stage 3 and Stage 4 into ONE unified Markdown/JSON report preserving every per-section em-dash inventory.

## 2. Non-Goals & Scope Boundaries
- **Strictly `TargetCopy`-only:** `TargetCode` and `TargetSpec` NEVER enter sectioned mode and retain exact existing `MaxFileBytes` / `MaxInlineBytes` (`512 KiB`) fail-closed behavior.
- **Single-pass copy unchanged (when `section_bytes` is unset):** Copy reviews with `section_bytes == 0` whose target files fit within `MaxFileBytes` AND (for inline access modes) whose total primary inline payload fits within `MaxInlineBytes` (`512 KiB`) stay on the existing M15 single-pass pipeline with zero extra LLM calls. (Read-only multi-file copy reviews where every file is `<= MaxFileBytes` and `section_bytes == 0` also stay single-pass.)
- **Hard upper safety bounds (all derived from consistent invariants):** Manuscripts exceeding `MaxManuscriptBytes` (`4 MiB` total copy target bytes), splitting into more than `MaxSections` (`24` sections), exceeding `MaxSectionedInvocations` (`160` logical Stage 2A+2B calls), or exceeding `MaxSectionedInputBytes` (`40 MiB` total planned input bytes across Stage 2A+2B) fail closed with `secerr.ErrValidation` BEFORE any LLM call is made.
- **No `schema_version` bump:** Final report JSON and Markdown remain `schema_version: 1`.
- **No external vector DB / RAG / embeddings:** Cross-section continuity uses deterministic, bounded, structured JSON ledgers extracted during Stage 2A.

## 3. Verified Codebase Facts
- `internal/evidence/types.go`: `DefaultCaps()` sets `MaxFileBytes = 512 KiB`, `MaxInlineBytes = 512 KiB`, `MaxTotalStagedBytes = 16 MiB`. `StageRequest` carries `Targets`, `Rules`, `Task`, `Caps`, `RootPolicy`.
- `internal/evidence/stage.go`: `ReadStandaloneFile` and `ReadContainedFile` enforce `maxBytes`, NUL/binary rejection, and symlink/root-containment checks; redaction runs on staged content before writing to the workspace.
- `internal/evidence/inline.go`: `CheckPrimaryInlineBudget(maxBytes)` measures framing overhead + `task` + `rules` + `diff` + `targets` and fails closed with exact per-role breakdown when exceeded; `WrapUntrustedData` / `buildInlineFraming` wraps untrusted content in 128-bit `crypto/rand` hex nonce delimiters.
- `internal/review/orchestrator.go`: `Run(ctx, req)` validates `req`, runs Stage 2 in parallel bounded by `MaxConcurrency` with `invokeWithTimeoutRetry` and `>= ceil(N/2)` quorum degradation, indexes findings via `sortAndIndexFindingsWithPrefix`, enforces provenance via `enforceEvidenceBasisProvenance`, records degradation via `enforceDegradationAudit`, runs Stage 3 anonymized cross-challenge, and runs Stage 4 adjudication.
- `internal/service/bootstrap.go`, `estimate.go`, `review.go`: `prepareReviewPanel` stages the workspace and runs `estimator.Estimate`; `service.Estimate` runs `CheckPrimaryInlineBudget` when access is not `read-only`; `service.Review` calls `review.Run`.
- `internal/mcpserver/server.go` & `internal/cli/`: Expose `skeptics_estimate`, `skeptics_start_review`, `skeptics_review`, `cli estimate`, and `cli review`.

## 4. Prior-Art Unification Audit
- **Keep `internal/evidence` kind-agnostic:** `service` resolves `TargetKind` first, selects `Caps` (raising `TargetMaxFileBytes` to `MaxManuscriptBytes` ONLY for `TargetCopy`), stages/splits, builds ONE `SectionedPlan`, and runs pre-launch budget admission BEFORE any LLM call.
- **Reuse `internal/evidence` security, redaction & inline framing primitives:** Section splitting reads target files through existing `ReadStandaloneFile` / `ReadContainedFile` + redaction, and per-section / ledger packs reuse `buildInlineFraming` / `formatInlineSection` / `WrapUntrustedData` (so LLM-derived ledgers are ALWAYS wrapped as untrusted data, preventing prompt-injection laundering).
- **Single shared `SectionedPlan` (no `review → estimator` import):** Define neutral plan types in `internal/evidence` (or `internal/review`), computed once by `service` via `estimator.BuildSectionedPlan`, surfaced in `EstimateJSON.Sectioned`, and passed directly into `review.Request.SectionedPlan` so previewed and executed dispatch sets are guaranteed identical.
- **Reuse `internal/review` Stage 2/3/4 machinery:** Stage 2A and 2B reuse `invokeWithTimeoutRetry`, `MaxConcurrency` semaphore, multi-attempt schema/semantic repair, `sortAndIndexFindingsWithPrefix`, `enforceDegradationAudit`, and existing `TargetCopy` Stage 3/4 rubrics and `schema_version: 1` schemas.

## 5. Design Outline

### 5.1 Activation Rule, Ordering & Hard Safety Bounds
Exact execution order in `service`: **`resolve kind → select caps → stage/split → plan → pre-launch budget admission`**.

Named constants (single source of truth):
- `MaxManuscriptBytes = 4 << 20` (`4 MiB` total copy target bytes)
- `MaxSections = 24`
- `DefaultSectionMaxBytes = 128 << 10` (`128 KiB`)
- `MinAvailableSectionBudget = 16 << 10` (`16 KiB` minimum remaining inline budget after `framing + task + rules`)
- `MinSectionBytes = 4 << 10` (`4 KiB` lower bound for caller's explicit `section_bytes` override)
- `MaxSectionBytesOverride = 384 << 10` (`384 KiB` upper bound for caller's explicit `section_bytes` override)
- `MaxLedgerBytesPerSection = 4 << 10` (`4 KiB` per section; `24 × 4 KiB = 96 KiB`)
- `Stage34FindingsReserveBytes = 64 << 10` (`64 KiB` reserved in pre-launch admission for indexed findings)
- `MaxSectionedInvocations = 160` (accommodates `24 × 6 + 2 bookend + 2 synthesis = 148 <= 160` at full default panel!)
- `MaxSectionedInputBytes = 40 << 20` (`40 MiB` total planned input bytes across all Stage 2A + 2B calls — accommodates a near-`4 MiB` novel + `~100 KiB` story bible at full default panel)
- `MaxFindingsBytesPerUnit = 16 << 10` (`16 KiB` per Stage 2A unit)

Activation decision (when `TargetKind == TargetCopy`):
1. Enforce `MaxFileBytes` (`512 KiB`) strictly on `task` and `rules` as always.
2. **Single-pass check (runs BEFORE `MaxManuscriptBytes` so read-only M15 multi-file copy reviews up to `MaxTotalStagedBytes` never regress):** If `section_bytes == 0` AND every target file is `<= Caps.MaxFileBytes` AND (either access mode is `"read-only"` OR total primary inline payload fits within `Caps.MaxInlineBytes`): run the **unchanged M15 single-pass pipeline** (zero extra calls).
3. **Sectioned Copy Mode** (when any target file `> Caps.MaxFileBytes`, OR inline access mode overflows `Caps.MaxInlineBytes`, OR caller passed explicit `section_bytes > 0` yielding `K >= 2` sections):
   - Reject total copy targets `> MaxManuscriptBytes` (`4 MiB`) with `secerr.ErrValidation`.
   - Compute `availablePerSection = MaxInlineBytes - (framingOverhead + taskBytes + rulesBytes + sectionHeaderReserve)`. If `availablePerSection < MinAvailableSectionBudget` (`16 KiB`), fail closed with `secerr.ErrValidation`.
   - Compute effective `sectionMaxBytes`:
     - If caller set `section_bytes > 0`: `min(section_bytes, availablePerSection)` (after validating `section_bytes ∈ [MinSectionBytes, MaxSectionBytesOverride]`).
     - If `section_bytes == 0` (default): start at `max(DefaultSectionMaxBytes, ceil(totalRedactedBytes / MaxSections) + sliceHeaderSlack)` clamped to `<= availablePerSection`; if greedy chapter packing still yields `K > MaxSections`, deterministically step `sectionMaxBytes` upward (up to `availablePerSection`) until `K <= MaxSections` (failing closed with `secerr.ErrValidation` only if even `availablePerSection` yields `K > MaxSections`).
   - Split redacted targets into `K` sections; if `K > MaxSections` (`24`), fail closed with `secerr.ErrValidation`. (If explicit `section_bytes` yields `K == 1` and fits single-pass, stay single-pass.)
   - **Pre-launch Stage 2B/3/4 & Cost Admission Check (BEFORE any LLM call):**
     - Verify `framingOverhead + taskBytes + rulesBytes + (K × MaxLedgerBytesPerSection) + Stage34FindingsReserveBytes <= MaxInlineBytes`; else fail closed with `secerr.ErrValidation` (preventing late failure after Stage 2A spend!).
     - Verify `TotalStage2Invocations <= MaxSectionedInvocations` (`160`) AND `TotalPlannedInputBytes <= MaxSectionedInputBytes` (`40 MiB`); else fail closed with `secerr.ErrValidation`.
   - **Section Isolation Guarantee:** Sectioned mode ALWAYS delivers evidence via **inline per-unit packs (`toolsEnabled = false`)** for Stage 2A, 2B, 3, and 4 so no Stage 2A unit can read another section from the shared workspace!

### 5.2 Deterministic Section Splitter (`internal/evidence/section.go`)
- **Input:** Ordered list of redacted copy target files (`RelPath`, redacted UTF-8 bytes after stripping UTF-8 BOM and normalizing CRLF→LF for boundary scanning while preserving exact 1-based line numbers), `sectionMaxBytes`, `maxSections`.
- **Step 1 — Natural Unit Splitting (per file, preserving exact 1-based `StartLine`..`EndLine`):**
  1. **Chapter / Heading boundaries:** Markdown ATX headings (`^#{1,3}\s+`) outside fenced code blocks (tracking BOTH ```` ``` ```` and `~~~` fences, treating unclosed fences safely by not hiding headings after a malformed lone fence or documenting exact state machine) OR standalone structural headers matching `^(?i)(chapter|part|book|act)\s+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten)\b.*$` or `^(?i)(prologue|epilogue)\b\s*[:\-—]?.*$` (so ordinary prose like `"Part of me..."` or `"Act now, she said."` NEVER triggers a false heading!).
  2. **Scene-break / Paragraph boundaries:** If a single chapter exceeds `sectionMaxBytes`, subdivide at scene breaks (`^\s*(\*\s*\*\s*\*|-{3,}|_{3,})\s*$`) or blank-line paragraph boundaries (`\n\n`).
  3. **UTF-8 Line / Rune fallback:** If a single paragraph exceeds `sectionMaxBytes`, split on newline boundaries (or UTF-8 rune boundaries for giant single lines), never splitting mid-rune.
- **Step 2 — Greedy Section Packing (including per-slice inline header overhead):**
  - Pack consecutive units into `CopySection`s (`S1`..`SK`) such that `sum(formatInlineSection(slice)) <= sectionMaxBytes` for every section (guaranteeing every section passes Stage 2A's inline budget check!).
  - Each `CopySection` records `Index` (`1..K`), `ID` (`"S1"`..`"SK"`), `Label`, `Slices []SectionSlice` (`RelPath`, `StartLine`, `EndLine`, `ByteCount`), and `TotalBytes`.
  - Write each section under `sections/S01.txt`..`sections/SNN.txt` in the staged workspace (`RoleSection = "section"`).
  - **Lossless & bounded invariants:** Concatenating all `SectionSlice` bytes reproduces 100% of the redacted input bytes; every section satisfies `SerializedInlineBytes <= sectionMaxBytes` and `sum(slice.ByteCount) == TotalBytes`.

### 5.3 Guided Work-Breakdown Planner (`internal/estimator/sections.go`)
- **Deterministic Assignment Policy (computed once via `BuildSectionedPlan`):**
  - Given `K` sections (`S1..SK`) and the selected `TargetCopy` charters:
    - **Full-coverage per-section charters (all `S1..SK`):** `copy-ai-tells`, `copy-prose-craft`, `copy-continuity-canon`, `copy-narrative-coherence`, `copy-hostile-reader`, `copy-interactive-game`, and any repo-local `targets: copy` charter.
    - **Bookend-scoped specialist (`copy-commercial-viability`, when selected):** all sections when `K <= 2`; `S1` and `SK` only when `K > 2`.
    - **Cross-section synthesis pass (Stage 2B, when `K >= 2`):** `copy-continuity-canon` and/or `copy-narrative-coherence` (whichever are in the selected panel), once each over `(task + rules + S1..SK MergedSectionLedgers)`.
- **Estimate Output (`EstimateJSON`):** Add optional `Sectioned *SectionedEstimateJSON` (omitted when single-pass) containing:
  - `section_count`, `section_max_bytes`, `total_manuscript_bytes`, `total_stage2_invocations`, `worst_case_attempts` (accounting for retry/repair ceilings), `total_planned_input_bytes`
  - `sections`: `{id, label, byte_count, slices: [{rel_path, start_line, end_line}]}`
  - `assignments`: `{charter_id, section_ids, includes_cross_section_synthesis}`
  - `guidance`: concise human/agent-readable work-breakdown rationale explaining why sectioned mode activated and how to override (`--charters`, `--section-bytes`, or manual per-section dispatch).

### 5.4 Compact Cross-Section Continuity & Entity Ledger (`internal/review/ledger.go`)
- **Schema (`Stage2SectionLedgerSchema()`, used ONLY for Stage 2A `copy-continuity-canon` and `copy-narrative-coherence`):**
  - Identical to `Stage2Schema()` (`schema_version: 1`, `findings`) PLUS required `section_ledger`:
    - `section_id`: string (validated against assigned section `"S1"`..`"SK"`; mismatch fails semantic validation and triggers repair; orchestrator authoritatively stamps `Si` on acceptance).
    - `characters`: array of concise strings (max `12` items, max `120` runes each)
    - `objects`: array of concise strings (max `12` items, max `120` runes each)
    - `locations`: array of concise strings (max `8` items, max `120` runes each)
    - `timeline_events`: array of concise strings (max `8` items, max `120` runes each)
    - `plot_threads`: array of concise strings (max `8` items, max `120` runes each)
- **Deterministic Bounding & Merge (`MergeSectionLedgers`):**
  - Merge in canonical charter order (`copy-continuity-canon` then `copy-narrative-coherence`, independent of goroutine completion order!), deduplicate case-insensitively, and enforce `MaxLedgerBytesPerSection = 4 KiB` via deterministic priority-ordered truncation (preserving `plot_threads > characters > objects > timeline_events > locations`, recording exact dropped counts in run warnings & `coverage_audit` — NEVER `ErrValidation`).
- **Authoritative Provenance Tag Grammar (anti-spoofing):**
  - Canonical grammar: `[Si]` for Stage 2A findings; `[Sa vs Sb]` (or `[Cross-Section]`) for Stage 2B findings.
  - Orchestrator ALWAYS strips any model-emitted leading `[S...]` prefix from Stage 2A finding `location`s and authoritatively prepends `[Si] ` from its own `(charter, section)` assignment record (so a model in `S3` can never spoof `[S1 vs S9]`).
  - Enforce BOTH a deterministic per-unit Stage 2A findings byte cap (`MaxFindingsBytesPerUnit = 16 KiB`) AND a deterministic global Stage 3/4 findings compaction (`CompactSectionedFindings(..., Stage34FindingsReserveBytes = 64 KiB)`): preserve every per-section mandated em-dash inventory first (compacting prose excerpts to `file:line` pointers if needed so every section's inventory survives), then include non-inventory findings in deterministic severity/confidence/section order up to `Stage34FindingsReserveBytes` (`64 KiB`), recording exact compacted/dropped counts in BOTH run warnings and `coverage_audit` — guaranteeing Stage 3/4 prompts ALWAYS fit within `MaxInlineBytes`.

### 5.5 Sectioned Orchestration Pipeline (`internal/review/sectioned.go`)
- **Single-pass untouched:** When `req.SectionedPlan == nil`, `orchestrator.Run` executes the exact existing M15 path untouched.
- **Fail-closed guard:** If `req.SectionedPlan != nil && req.TargetKind != charter.TargetCopy`, return `secerr.ErrValidation`.
- **Stage 2A (Parallel Per-Section Execution, `toolsEnabled = false`):**
  - Dispatch every `(charter, section)` work unit in `req.SectionedPlan` in parallel bounded by `MaxConcurrency`, reusing `invokeWithTimeoutRetry` and multi-attempt schema/semantic repair.
  - Each unit receives ONLY `(task + rules + its single section Si)` wrapped via `buildInlineFraming`.
  - **Deterministic Quorum & Degradation Rule:**
    - For each section `Si`, require `>= ceil(assigned(Si)/2)` valid responses; if ANY section falls below quorum, **fail the run** with the underlying provider error (never `secerr.ErrValidation`, never silently dropping a section).
    - If `Si` meets quorum but NO ledger producer succeeded for `Si` (when ledger producers were assigned), record an explicit `coverage_audit` degradation entry naming `Si` AND inject a `[Si: LEDGER MISSING DUE TO TIMEOUT]` marker into Stage 2B's ledger pack so Stage 2B never mistakes a missing section for an absence.
  - **Zero-LLM Grounding Check (before Stage 3):** Verify Stage 2A `verified_source` findings' quoted snippets (and em-dash inventory counts/quotes) against staged `sections/SNN.txt`; downgrade unmatched claims to `target_text_only` with an audit note so Stage 3/4 never rubber-stamp fabricated prose quotes!
- **Stage 2B (Cross-Section Continuity & Narrative Synthesis, when `K >= 2`, `toolsEnabled = false`):**
  - Wrap `S1..SK MergedSectionLedgers` inside `WrapUntrustedData` (`<<<UNTRUSTED_EVIDENCE_<nonce>>>`) alongside `(task + rules)` so novel text can never launder prompt injections through a ledger.
  - Run assigned Stage 2B synthesis charter(s) (`copy-continuity-canon`, `copy-narrative-coherence`) in parallel hunting specifically for cross-section contradictions (`[Sa vs Sb]`).
  - If all Stage 2B synthesis calls fail, record an explicit `coverage_audit` degradation gap (`cross-section synthesis failed`) + run warning (graceful degradation, never silent).
- **Global Stage 3 & Stage 4 (`toolsEnabled = false`):**
  - Index all Stage 2A + 2B findings deterministically (`F-001..F-NNN`, sorted independent of goroutine completion order!).
  - Run Stage 3 (**1 pass per selected charter**, NOT `K × selected`) and Stage 4 (1 pass) over `(task + rules + untrusted-framed S1..SK MergedSectionLedgers)` with a short sectioned-mode prompt addendum noting that Stage 2A findings were grounded against per-section prose (focusing challenges on logical soundness, cross-section ledger/bible consistency, and merge hygiene while preserving every per-section em-dash inventory!).
  - Output ONE standard `review.Result` (`schema_version: 1`).

### 5.6 Optional `section_bytes` Parameter & Agent Guidance (`service`, `mcpserver`, `cli`, `docs/mcp.md`)
- Add optional `SectionMaxBytes int64` (`section_bytes` in MCP `reviewInput`/`estimateInput`, `--section-bytes` in CLI `review`/`estimate`, default `0`).
  - Reject negative values or non-zero values outside `[MinSectionBytes (4 KiB), MaxSectionBytesOverride (384 KiB)]` with `secerr.ErrValidation`.
  - Reject non-zero `section_bytes` when resolved `TargetKind != charter.TargetCopy` with `secerr.ErrValidation`.
- Update `docs/mcp.md` with large-manuscript (`> 512 KiB`) copy-review behavior, `section_bytes`, `skeptics_estimate` sectioned breakdown, and standard orchestrating-agent guidance (call `skeptics_estimate` first to inspect sections/invocations/bytes, then either run full automatic sectioned `skeptics_start_review` or dispatch targeted per-section/per-charter calls).

## 6. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `TargetCode` and `TargetSpec` NEVER trigger sectioned mode (`512 KiB` fail-closed preserved); non-zero `section_bytes` on non-copy target fails closed (`secerr.ErrValidation`).
  - Hard safety bounds (`MaxManuscriptBytes = 4 MiB`, `MaxSections = 24`, `MinAvailableSectionBudget = 16 KiB`, `section_bytes ∈ [4 KiB, 384 KiB]`, `MaxSectionedInvocations = 160`, `MaxSectionedInputBytes = 40 MiB`, Stage 2B/3/4 pre-launch admission check) all fail closed BEFORE any LLM call.
  - `orchestrator.Run` fails closed with `secerr.ErrValidation` if `req.SectionedPlan != nil && req.TargetKind != charter.TargetCopy`.
  - Sectioned mode enforces `toolsEnabled = false` inline per-unit packs and wraps `MergedSectionLedgers` in `WrapUntrustedData`.
  - All `Stage2SectionLedgerSchema()` + cross-section prompt budgets remain strictly `<= 24 KiB`.
- **Tests:**
  - `internal/evidence/section_test.go`:
    - Chapter/heading split (`# Chapter 1`, `Chapter 2`), false-positive prose (`"Part of me..."`, `"Act now, she said."`), fenced code blocks (` ``` `, `~~~`, unclosed fence), CRLF & UTF-8 BOM, scene-break/paragraph fallback, UTF-8 multi-byte rune fallback, multi-file greedy packing.
    - Assert on EVERY case: lossless byte reconstruction, `SerializedInlineBytes <= effectiveSectionMaxBytes`, `sum(slice.ByteCount) == TotalBytes`, and exact staged `sections/SNN.txt` bytes.
    - Boundary & rejection tests: `4 MiB - 1` accepted at defaults (auto-scaling section size!), `4 MiB + 1` rejected, `MaxSections` (`25`) rejected, `MinAvailableSectionBudget` (`16 KiB - 1` rejected / `16 KiB` accepted), `section_bytes` (`4 KiB - 1` rejected / `4 KiB` accepted / `384 KiB + 1` rejected).
  - `internal/estimator/sections_test.go`:
    - Work-breakdown planner: `K=1`, `K=2`, `K=5` (`copy-commercial-viability` bookends S1 & S5 only), `K=24` with full default 6-charter panel (`148 <= 160` passes!), `MaxSectionedInvocations` (`> 160`) and `MaxSectionedInputBytes` (`> 40 MiB`) fail-closed rejections.
  - `internal/review/sectioned_test.go`:
    - `Stage2SectionLedgerSchema()` validation & `<= 24 KiB` prompt budget check; `MergeSectionLedgers` canonical ordering, priority-ordered `4 KiB` truncation with dropped-count warning, and negative tests (spoofed `[S1 vs S9]` Stage 2A prefix stripped & replaced with `[Si]`, mismatched `section_id`, oversized arrays).
    - Randomized/reversed completion-delay fake provider test asserting byte-identical merged ledgers, warnings, and `F-NNN` IDs across runs.
    - Sentinel-based end-to-end recorded-prompt assertions (3-section manuscript): Stage 2A prompts contain ONLY their assigned section sentinel; Stage 2B prompt contains ALL `S1..S3` ledger sentinels wrapped in `<<<UNTRUSTED_EVIDENCE_...>>>` and ZERO raw prose sentinels; Stage 3/4 prompts contain every section's em-dash inventory; zero-LLM grounding downgrades a fabricated Stage 2A quote to `target_text_only`.
    - Quorum & failure injection tests: section at quorum passes; section at `quorum - 1` fails run (non-validation error); quorum-met section with both ledger producers timing out records `coverage_audit` gap + injects `[Si: LEDGER MISSING]` into Stage 2B; Stage 2B total failure records `coverage_audit` gap + warning.
    - Pre-launch Stage 2B/3/4 admission rejection test (large rules + high K → `ErrValidation` with ZERO provider calls!).
  - `internal/service/service_test.go`, `internal/mcpserver/server_test.go`, `internal/cli/review_test.go`:
    - Estimate-vs-Review parity test: assert `Estimate.Sectioned` plan matches the exact recorded `Review` `(charter, section)` dispatch set and count.
    - Single-pass boundary tests (zero extra calls vs M15): `MaxFileBytes` exact, `MaxFileBytes + 1` (triggers sectioned), multi-file `> 512 KiB` inline (triggers sectioned) vs read-only (stays single-pass), and `> 512 KiB` `spec`/`code` still fails closed with `ErrValidation`.
    - `section_bytes` forwarding across MCP (`skeptics_start_review`, `skeptics_review`, `skeptics_estimate`) and CLI (`--section-bytes`), plus invalid and non-copy `section_bytes` rejection.

## 7. Definition of Done
- [ ] Deterministic `SplitCopySections` (`internal/evidence/section.go`) splits large copy manuscripts along chapter/heading → scene-break → paragraph → UTF-8 line boundaries with lossless byte preservation, inline-header-aware packing (`<= sectionMaxBytes`), and consistent hard safety bounds (`4 MiB`, `24` sections, `16 KiB` available-budget floor, `[4 KiB, 384 KiB]` override bounds).
- [ ] Zero-LLM `BuildSectionedPlan` (`internal/estimator/sections.go`) computes ONE shared plan (bookend-scoped `copy-commercial-viability` for `K > 2`, `<= 160` invocations, `<= 40 MiB` planned input bytes) surfaced in `EstimateJSON.Sectioned` and executed identically by `review.Run`.
- [ ] Compact bounded `SectionLedger` (`<= 4 KiB`/section, untrusted-data framed) + sectioned `orchestrator.Run` (inline-only Stage 2A with zero-LLM quote grounding + authoritative `[Si]` tagging + deterministic quorum/degradation → Stage 2B cross-section ledger synthesis → global Stage 3 & Stage 4) catches cross-chapter contradictions and outputs a unified `schema_version: 1` report preserving every per-section em-dash inventory.
- [ ] Single-pass copy (`<= 512 KiB`, `section_bytes == 0`) and ALL `code`/`spec` flows remain 100% unchanged; `section_bytes` / `--section-bytes` wired across `service`, `mcpserver`, `cli`, and documented with agent work-breakdown guidance in `docs/mcp.md`.
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, and GitHub CI pass cleanly.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR `rev_b6d614f217ee66cf9f472a44dc19d850`, 6 reviewers, `7m 59s`, 0 timeouts):**
  - `A-001` (High) — Reconciled caps: auto-scaled default section size (`max(128 KiB, ceil(total/24))` clamped to `availablePerSection`) so `4 MiB` is reachable at defaults, raised `MaxSectionedInvocations` to `160` (`24 × 6 + 2 + 2 = 148 <= 160`), and corrected Stage 3 bound wording to `1 pass per selected charter`.
  - `A-002` (High) — Added deterministic zero-LLM quote/em-dash grounding check against `sections/SNN.txt` before Stage 3 plus explicit sectioned Stage 3/4 rubric note.
  - `A-003`, `A-007`, `A-018` (High/Medium) — Added pre-launch Stage 2B/3/4 inline admission check (`framing + task + rules + K × 4 KiB + 64 KiB reserve <= MaxInlineBytes`), `MaxSectionedInputBytes = 40 MiB` total byte cap, `worst_case_attempts` in estimate, and per-unit findings byte cap.
  - `A-004` (High) — Decided deterministic quorum/degradation rules: per-section `< ceil(assigned/2)` fails run (provider error, not `ErrValidation`), quorum-met missing ledger records `coverage_audit` gap + `[Si: LEDGER MISSING]` marker for Stage 2B, Stage 2B total failure records `coverage_audit` gap + warning.
  - `A-005`, `A-013` (Medium/Low) — Removed drafting text; separated `MinAvailableSectionBudget` (`16 KiB`) from `MinSectionBytes` (`4 KiB`); clarified single-pass unchanged when `section_bytes == 0`.
  - `A-006`, `A-008`, `A-009`, `A-011`, `A-012`, `A-014` (Medium/Low) — Added per-section size assertions, Estimate-vs-Review dispatch parity & boundary tests, randomized-delay determinism test, sentinel-based recorded-prompt assertions, authoritative anti-spoofing `[Si]`/`[Sa vs Sb]` tag normalization, and tighter heading regex + `~~~`/unclosed-fence/CRLF/BOM tests.
  - `A-010` (Medium) — Tightened ledger schema maxima (`12/12/8/8/8 × 120` runes) + `4 KiB` per-section cap with deterministic priority-ordered truncation (`plot_threads > characters > objects > timeline_events > locations`) and dropped-count audit warning (never `ErrValidation`).
  - `A-015`–`A-017`, `A-019`–`A-022` (Concerns) — Enforced inline-only (`toolsEnabled = false`) sectioned isolation, kept `evidence` kind-agnostic with explicit `resolve kind → select caps → stage/split → plan → admit` order, preserved read-only multi-file single-pass parity, unified ONE `SectionedPlan` shared by Estimate and Review, wrapped ledgers in `WrapUntrustedData`, and accounted for per-slice inline headers during greedy packing.
