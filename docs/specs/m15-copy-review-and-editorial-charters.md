# Spec: M15 — Copy Review Foundation & 7 Built-In Editorial Charters

- **Issue:** `#21` (Parent Epic: `#20`)
- **Status:** `Approved`
- **Target Version:** v6 (Part 1 of 2)

## 1. Background & Motivation (Why We Are Doing This)
Council of Skeptics has proven high-signal for adversarial review of engineering specs, plans, and code diffs across multiple repos. We now want to apply the same multi-perspective adversarial review protocol (independent Stage 2 critiques → Stage 3 anonymized cross-challenge → Stage 4 deduplicated 3-tier adjudication) to **written prose and game copy** — including novels, chapters, DOGMud quest/room/item text, and other game copy — with optional **story bibles** and **style guides** supplied via `rules`.

Today, every built-in charter (`targets: both`) and every Stage 2/3/4 prompt rubric is software-engineering-specific ("silent data corruption", "broken invariants", `security-abuse`, `test-integrity`). Running those charters on prose produces irrelevant software critiques and misses editorial defects (AI writing tells, continuity breaks across chapters, flat voices, broken game-text agency, or weak hooks).

## 2. User Outcome
1. Callers can pass an explicit **`kind: "copy"`** (CLI `--kind copy`, MCP `kind: "copy"` on `skeptics_start_review`, `skeptics_review`, `skeptics_estimate`) to review prose/copy files alongside optional story bibles or style guides in `rules`.
2. `TargetCopy` completely isolates editorial charters from code/spec charters: no engineering charter fires on copy, and no copy charter fires on code/spec.
3. Seven built-in `targets: copy` charters (4 Core + 3 Specialists) adversarially review copy for prose craft & style-guide adherence, **every** prose em-dash and AI writing tell, object/character/story continuity, plot/pacing coherence, commercial viability (specialist), interactive game copy quality (specialist), and cold first-time reader comprehension (specialist).
4. Stage 2/3/4 prompts use editorial rubric wording for `TargetCopy` while keeping `schema_version: 1` JSON and Markdown report formatting 100% compatible.

## 3. Verified Codebase Facts
- `internal/charter/charter.go` & `load.go`:
  - `TargetKind` currently defines `TargetBoth ("both")`, `TargetCode ("code")`, `TargetSpec ("spec")`.
  - `Charter.CompatibleWith(mode, targetKind)` switches on `mode` (`"bar"`, `"car"`) and `targetKind` (`TargetSpec`, `TargetCode`), failing closed (`false`) on unknown values.
  - All 12 existing built-in charters (`internal/charter/builtin/*.yaml`) set `targets: both`. Repo-local charters validate `targets` through `TargetKind.Validate()`.
  - `SelectForTarget(catalog, mode, targetKind, requested)` validates `targetKind` and returns compatible charters (rejecting any incompatible `requested` charter with `ErrValidation`).
- `internal/estimator/classify.go`, `signals.go`, & `estimate.go`:
  - `ClassifyInputsWithRepo(targets, diffSpec, repoRoot)` classifies inputs into `TargetCode` or `TargetSpec` and recommends `ModeCAR` or `ModeBAR`.
  - `Estimate` selects Tier 2 Core via `charter.SelectForTarget(..., GroupCore)` and Tier 3 Specialists via activation signal matching (`matchSignal` performs case-insensitive word-boundary token matching on content and path-segment matching on signals ending in `/`).
- `internal/review/prompts.go` & `orchestrator.go`:
  - `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, and `BuildStage4SystemPrompt` currently take `mode evidence.Mode` and `toolsEnabled bool`, and hardcode software-engineering tier rubric examples ("silent data/state corruption", "broken invariants", "security boundary flaws", "shipped/reachable", "repo check command").
  - `ValidateCharterPromptBudget` and `ValidateStage4PromptBudget` enforce `<= 24 KiB` (`24,576` bytes).
- `internal/evidence/types.go` & `inline.go`:
  - Default `MaxFileBytes` and `MaxInlineBytes` are both `512 KiB`; oversized single files or primary inline payloads fail closed with `secerr.ErrValidation` (never silently truncated).

## 4. Prior-Art Unification Audit
- Reuse `charter.TargetKind` enum (`TargetCopy = "copy"`) and `Charter.CompatibleWith` rather than inventing a separate review pipeline or parallel charter loader.
- Reuse `rules` for story bibles and style guides (zero new staging roles or flags).
- Extract ONE shared `recommendMode(targetKind charter.TargetKind, repoRoot, diffSpec string) evidence.Mode` helper in `internal/estimator/classify.go` for explicit non-auto `kind` paths (while `""`/`"auto"` preserves exact legacy `ClassifyInputsWithRepo` parity).
- Reuse `schema_version: 1` JSON/Markdown report pipeline untouched (same 3 tiers: Findings / Concerns / Observations + Dismissed + Coverage Audit).
- Reuse `ValidateCharterPromptBudget` across all 19 built-in charters (12 code/spec + 7 copy) and `ValidateStage4PromptBudget` across both code/spec and copy rubrics (`<= 24 KiB`).

## 5. User Rulings & Out of Scope
- **Explicit opt-in only:** Copy review is triggered explicitly via `kind: "copy"` / `--kind copy` (no heuristic auto-detection on `.md`/`.txt`, so engineering specs are never misclassified).
- **Flag every prose em-dash (`copy-ai-tells`):** Per user ruling, `copy-ai-tells` flags **every** prose em-dash (`—`, `word--word`, or spaced `word -- word`) alongside other AI tells so the author/editor can review the Markdown report and decide which to keep or rewrite.
  - **Aggregation & tier contract:** To prevent 500-item output-token blowups and prevent Stage 4 from either flooding Tier 1 or dismissing/collapsing locations, `copy-ai-tells` emits **one aggregated finding per file/section** listing **every** prose em-dash location/quote; Stage 3/4 MUST preserve every listed location (never dismiss as a nit or collapse to "used throughout"); default tier is **Tier 3 (`observations`)** unless a staged style guide explicitly forbids em-dashes, in which case it escalates to **Tier 1 (`findings`)** as a direct style-guide violation.
  - **Non-prose `--` carve-outs:** Exclude Markdown `---` scene breaks / horizontal rules, YAML front-matter fences, Markdown table separators, inline/fenced code spans, and CLI/game command flags (whitespace + `--` + letter, e.g., `look --brief`).
- **Oversized manuscripts (`> 512 KiB`, deferred to M16 `#22`):** In M15, copy targets exceeding `MaxFileBytes` / `MaxInlineBytes` (`512 KiB`) fail closed via existing `secerr.ErrValidation` (never silently truncated); whole-novel sectioned orchestration is scoped to M16 (`#22`).

## 6. Design Outline

### 6.1 `TargetCopy` Domain Isolation & Explicit `kind` Parameter (`internal/charter`, `internal/estimator`, `internal/service`, `internal/mcpserver`, `internal/cli`)
- **`internal/charter`:**
  - Add `TargetCopy TargetKind = "copy"` to `TargetKind` enum and `TargetKind.Validate()` (automatically enabling repo-local `targets: copy` charters via the existing repo loader!).
  - Update `Charter.CompatibleWith(mode, targetKind)`:
    - For `TargetCopy` in both `"bar"` and `"car"` modes: return `c.Targets == TargetCopy`.
    - Existing `TargetBoth`, `TargetCode`, `TargetSpec` rules remain unchanged — so `targets: both` continues to mean code + spec ONLY and never matches `TargetCopy`.
  - Update `SelectForTarget` to accept `TargetCopy` as a valid `targetKind` (rejecting any incompatible `requested` charter — single or mixed list — with `secerr.ErrValidation`).
  - `skeptics_list_charters` / `cli charters` list all 19 built-in charters (including `targets: copy`).
- **Explicit `kind` Override (`auto | code | spec | copy`):**
  - Add `Kind string` (default `""` / `"auto"`) to `service.ReviewRequest`, `service.EstimateRequest`, MCP `reviewInput`/`estimateInput` (`"kind": {"type": "string", "enum": ["auto", "code", "spec", "copy"]}` in `reviewInputSchema()` and `estimateInputSchema()`), and CLI `--kind` flag on `review` and `estimate`.
  - Add `ClassifyInputsWithKind(targets []string, diffSpec, repoRoot, kindOverride string) (InputClassification, error)` in `internal/estimator/classify.go` (with existing `ClassifyInputsWithRepo` delegating with `""`), using ONE shared `recommendMode(targetKind, repoRoot, diffSpec)` helper:
    - Reject any `kindOverride` outside `{"", "auto", "code", "spec", "copy"}` with `secerr.ErrValidation` (enforced in `estimator`/`service`/`cli` directly, not just MCP JSON Schema).
    - Reject `kindOverride == "copy"` or `kindOverride == "spec"` when `diffSpec != ""` with `secerr.ErrValidation`.
    - `recommendMode`: returns `ModeCAR` when `repoRoot != ""` or `diffSpec != ""`, else `ModeBAR` (so standalone `--kind code snippet.go` without repo cleanly recommends `ModeBAR`, consistent with `spec` and `copy`).
    - When `kindOverride == ""` or `"auto"`: preserve exact existing `ClassifyInputsWithRepo` behavior (including `TargetCode` recommending `ModeCAR` when a directory/code target is auto-classified).
- **Estimator Selection for `TargetCopy` (`internal/estimator/estimate.go`):**
  - Tier 2 Core: all compatible `GroupCore` charters for `TargetCopy` in canonical catalog order (`copy-ai-tells`, `copy-continuity-canon`, `copy-narrative-coherence`, `copy-prose-craft` — all 4 selected whenever `max_reviewers >= 4`; for `max_reviewers < 4`, existing deterministic catalog-order capping applies, preserving `copy-ai-tells` first).
  - Tier 3 Specialists: for `TargetCopy`, activate specialists using `>= 1` distinct whole-token / path-segment signal match via existing `matchSignal` (disjoint, non-generic signals below) and score by `len(matched)` (tiebreak: `SourceRepo`, then catalog order), filling remaining slots up to `max_reviewers` (default 6).

### 6.2 Seven Built-In `targets: copy` Charters (`internal/charter/builtin/copy-*.yaml`)
All 7 charters set `targets: copy`, follow the exact existing YAML schema, and stay strictly `<= 24 KiB` under `ValidateCharterPromptBudget`:

**Core (`group: core` — 4 charters):**
1. `copy-ai-tells.yaml` (`AI Writing Tells Detector`):
   - Mission: Hunt for LLM-generated writing tics and synthetic prose patterns: **every** prose em-dash (`—`, `word--word`, or `word -- word`); "not X, but Y" / "it's not just X — it's Y" contrast crutches; rule-of-three cadence inflation; overused buzzwords and fancy/inflated verbs swapped for simple ones ("utilize", "traverse", "manifest", "illuminate", "delve", "tapestry", "testament", "quiet hum", "something shifted", "echoed", "unspoken", "beacon", "intricate", "meticulous"); cliché section/paragraph openers; filler exposition and throat-clearing; inflating routine topics with artificial hype or melodrama; performative pivots ("Here's the truth:", "The uncomfortable truth is:", "Here's the catch:"); faux-analysis and over-explained emotional/thematic wrap-ups; metronomic/too-regular sentence and paragraph pacing; list-heavy/bullet-brain sections where prose belongs; and overly polite, hedged, or sycophantic tone.
   - Checklist: Emit **one aggregated finding per file/section** listing **every** prose em-dash with exact location/quote (default Tier 3 `observations`, escalating to Tier 1 `findings` if a staged style guide forbids em-dashes); emit distinct findings for non-em-dash AI tells.
   - Exclusions: Never flag Markdown `---` scene breaks/horizontal rules, YAML front-matter fences, table separators, inline/fenced code spans, or CLI/game command flags (`whitespace + -- + letter`, e.g., `look --brief`).
2. `copy-continuity-canon.yaml` (`Continuity & World-Bible Auditor`):
   - Mission: Track objects, characters, names, physical descriptions, locations, timelines, spatial logic, inventory/item states, and world rules across scenes/chapters and against any staged story bible (`rules`) — catching contradictions (e.g., an object's material/color/state changing between Ch. 1 and Ch. 3, absent characters speaking, broken canon rules).
3. `copy-narrative-coherence.yaml` (`Plot, Pacing & Stakes Skeptic`):
   - Mission: Challenge plot holes, broken cause-and-effect, unearned character turns, motivation gaps, dangling setups/payoffs, info-dumps, and pacing drags ("why didn't the character just...?").
4. `copy-prose-craft.yaml` (`Copy Prose & Style Craft`):
   - Mission: Audit sentence clarity, rhythm, voice distinctiveness, filter words ("he felt/saw/noticed"), purple prose, unintended repetition, dialogue naturalness, and strict adherence to any staged style guide or story bible rules.
   - Exclusions: Do not rewrite whole passages when a targeted edit suffices; do not override explicit style-guide conventions; do not dismiss mandated `copy-ai-tells` em-dash inventory findings in Stage 3.

**Specialists (`group: specialist` — 3 charters; disjoint, non-generic activation signals):**
5. `copy-commercial-viability.yaml` (`Commercial Viability & Hook Editor`):
   - Mission: Evaluate opening hook strength, reader momentum ("would a reader/agent quit by page 5?"), genre/market expectation fit, stakes clarity, and word-count discipline/bloat.
   - Activation signals: `chapter`, `prologue`, `epilogue`, `novel`, `manuscript`, `blurb`, `query letter`, `synopsis`, `act i`, `act ii`, `word count`, `target audience`.
6. `copy-interactive-game.yaml` (`Game & Interactive Copy Skeptic`):
   - Mission: Audit game/MUD/RPG copy for terminal/screen scannability and brevity, preserving player agency (never dictating what the player feels or chooses in interactive game text), diegetic consistency with game commands/mechanics, tone fit, and replayability (repeated descriptions shouldn't grate).
   - Activation signals (strictly game/MUD/RPG-specific — zero generic fiction words like `look`/`room`/`item`): `quest`, `npc`, `inventory`, `hud`, `tooltip`, `mob`, `loot`, `mud`, `room description`, `dialogue tree`, `spawn`, `quests/`, `world/`.
7. `copy-hostile-reader.yaml` (`Cold First-Time Reader`):
   - Mission: Read cold with zero author charity — flag ambiguous pronouns/antecedents, unintroduced names/jargon, accidental double-meanings, tonal whiplash, and comprehension friction where a first-time reader gets lost.
   - Activation signals: `lore`, `faction`, `magic system`, `protagonist`, `antagonist`, `worldbuilding`, `backstory`, `narration`, `pov`, `exposition`.

### 6.3 `TargetCopy`-Aware Stage 2/3/4 Prompt Rubrics & Fail-Closed Propagation (`internal/review/prompts.go`, `orchestrator.go`)
- Add `TargetKind charter.TargetKind` to `review.Request` (populated from classification in `service`).
- **Fail-closed mismatch guard (`orchestrator.go`):** Before building prompts, verify `req.TargetKind` is compatible with every selected charter's `Targets` (specifically: if any selected charter has `Targets == TargetCopy`, `req.TargetKind` MUST be `TargetCopy`, and vice versa — failing closed with `secerr.ErrValidation` instead of silently falling back to the engineering rubric!).
- Update `BuildStage2SystemPrompt`, `BuildStage3SystemPrompt`, and `BuildStage4SystemPrompt` to take `targetKind charter.TargetKind` explicitly (single clean signature across all 3 builders):
  - When `targetKind != charter.TargetCopy` (`""`, `TargetCode`, `TargetSpec`): emit **byte-identical** existing code/spec prompts.
  - When `targetKind == charter.TargetCopy`:
    - **Stage 2/3 calibration:** Replace software-specific framing (`"shipped/reachable"`, `"repo check command"`, `"simplification-first ... wrappers, or config knobs"`) with editorial framing: cite exact chapter/section/paragraph/quote in `location` and `evidence`; use `failure_scenario` for concrete reader/continuity/immersion impact; use `verification_hint` for the exact quote, passage, or story-bible/style-guide section to inspect.
    - **Unstaged-chapter absence rule (Stage 2/3/4):** Explicitly state that any *"never introduced / contradicts earlier / absent"* claim about content NOT present in the staged `targets` or `rules` MUST use `evidence_basis: "target_text_only"` and be capped at **Tier 2 (`concerns`)**; claims directly contradicted by staged `targets` or `rules` remain eligible for Tier 1.
    - **Stage 4 tier rubric (`L20` copy variant — generic, no duplicated em-dash hardcoding):**
      - Tier 1 (`findings`): concrete continuity/canon contradictions proven in staged targets/rules, plot-breaking logic holes, direct style-guide/story-bible violations, blatant prose/AI-tell pattern breaks, or comprehension/agency blockers proven in staged text.
      - Tier 2 (`concerns`): credible pacing, voice, commercial-hook, or unverified cross-chapter continuity risks (including absence claims depending on unshown chapters/bible sections).
      - Tier 3 (`observations`): optional line-level polish, cadence alternatives, and mandated editorial inventory findings (such as per-file em-dash inventories when not forbidden by a staged style guide — preserve every listed location; do not dismiss as nits or collapse to "used throughout").
    - Keep `schema_version: 1` JSON Schema **100% identical**.
- Update `ValidateCharterPromptBudget` (all 19 built-in charters, BAR & CAR) and `ValidateStage4PromptBudget` (code/spec AND `TargetCopy`, BAR & CAR) to enforce `<= 24 KiB`.

## 7. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `charter.LoadBuiltins()` loads and validates all **19** built-in charters (12 code/spec + 7 copy); repo loader accepts `targets: copy`.
  - `Charter.CompatibleWith` and `SelectForTarget` strictly isolate `TargetCopy` from `TargetCode`/`TargetSpec` (zero cross-domain leakage for single or mixed `requested` lists).
  - `orchestrator.Run` fails closed with `ErrValidation` if `req.TargetKind` disagrees with selected charters' `Targets`.
  - `ValidateCharterPromptBudget` (all 19 charters) and `ValidateStage4PromptBudget` (code/spec + `TargetCopy`, BAR & CAR) strictly `<= 24 KiB`.
  - `ClassifyInputsWithKind` fails closed on invalid `kind` and on `kind == "copy"` or `"spec"` with non-empty `diffSpec` (`ErrValidation`).
  - Copy targets `> 512 KiB` fail closed via existing `MaxFileBytes` / `MaxInlineBytes` `ErrValidation` (zero silent truncation).
- **Tests:**
  - `internal/charter/charter_test.go`:
    - `TargetCopy` validation, `CompatibleWith` matrix proving all 12 `targets: both` charters return `false` for `TargetCopy` and all 7 `targets: copy` charters return `false` for `TargetCode`/`TargetSpec`; `SelectForTarget` rejects reverse (`copy-ai-tells` with `TargetCode`/`TargetSpec`) and mixed (`[copy-ai-tells, security-abuse]`) requests with `ErrValidation`; repo-local `targets: copy` charter loads cleanly.
    - `LoadBuiltins()` asserts count == `19`, all 7 `copy-*` IDs present (`4` core, `3` specialist), and `copy-ai-tells` exclusions list Markdown `---`, code spans, and command flags.
  - `internal/estimator/estimator_test.go`:
    - Full `ClassifyInputsWithKind` matrix (`kind ∈ {"", "auto", "code", "spec", "copy", "blog"} × {repo, no repo} × {diff, no diff}`) covering `spec + diff → ErrValidation`, `copy + diff → ErrValidation`, `code` without repo → `(TargetCode, ModeBAR)`, and invalid `"blog" → ErrValidation`.
    - `Estimate` with `TargetCopy`: (a) novel chapter containing `"she looked around the room and picked up the item"` selects 4 Core + `copy-commercial-viability` + `copy-hostile-reader` and does NOT select `copy-interactive-game` or any code/spec charter; (b) DOGMud quest/NPC/inventory copy selects 4 Core + `copy-interactive-game` and NOT `copy-commercial-viability`; (c) zero-signal copy selects 4 Core only; (d) `max_reviewers: 2` deterministically keeps `copy-ai-tells` first; (e) incompatible single/mixed `--charters` fail with `ErrValidation`.
  - `internal/review/prompts_test.go` & `orchestrator_test.go`:
    - `TargetCopy` Stage 2/3/4 prompts contain editorial rubric wording + unstaged-chapter absence sentence + mandated inventory preservation, and contain ZERO engineering phrases (`"silent data/state corruption"`, `"security boundary flaws"`, `"broken invariants"`, `"shipped/reachable"`, `"repo check command"`).
    - Byte-equality test proving code/spec prompts (`""`, `TargetCode`, `TargetSpec`) are unchanged.
    - `ValidateCharterPromptBudget` (all 19 built-in charters) and `ValidateStage4PromptBudget` (code/spec + `TargetCopy`, BAR & CAR) `<= 24 KiB`.
    - Orchestrator capturing test proving Stage 2/3/4 system prompts receive the copy rubric when `req.TargetKind == TargetCopy` (and failing closed with `ErrValidation` when `req.TargetKind` mismatches copy charters!).
  - `internal/service/service_test.go`, `internal/mcpserver/server_test.go`, `internal/cli/review_test.go`:
    - End-to-end capturing tests verifying `kind: "copy"` / `--kind copy` forwards through `skeptics_start_review` (async), `skeptics_review`, `skeptics_estimate`, `cli review --kind copy`, and `cli estimate --kind copy` (including explicit `--charters copy-ai-tells`!).
    - Separate invalid-kind (`"blog"`) tests directly on `service.Review`, `service.Estimate`, and CLI `--kind blog` (verifying non-MCP layers fail closed with `ErrValidation`), plus `> 512 KiB` copy target fail-closed test.
    - `docs/mcp.md` updated with `kind` parameter and copy-review usage example (passing story bible / style guide in `rules`).

## 8. Definition of Done
- [ ] `charter.TargetCopy` (`"copy"`) is strictly isolated from `TargetCode`/`TargetSpec` across `CompatibleWith`, `SelectForTarget`, repo loader, and `Estimator` (zero cross-domain leakage for single or mixed charter lists).
- [ ] All 7 built-in `targets: copy` charters (4 Core + 3 Specialists with disjoint non-generic signals; `copy-ai-tells` aggregating every prose em-dash per file/section with non-prose `--` carve-outs) load, validate, and stay within the 24 KiB prompt+schema budget.
- [ ] Explicit `kind` (`auto | code | spec | copy`) is wired end-to-end across `estimator` (shared `recommendMode`), `service`, MCP (`skeptics_start_review`, `skeptics_review`, `skeptics_estimate`), CLI (`review`, `estimate`), and `docs/mcp.md`, failing closed on invalid `kind` at every layer.
- [ ] Stage 2/3/4 prompts render editorial rubrics for `TargetCopy` (with fail-closed `TargetKind`-charter mismatch guard in `orchestrator.Run`, unstaged-chapter Tier 2 absence cap, zero engineering-phrase leakage, byte-identical code/spec prompts, and `schema_version: 1` unchanged).
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, and GitHub CI pass cleanly.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR on v5 `af4d06c`, 6 reviewers, `6m 36s`, 0 timeouts — M13 soft title truncation saved 1 title automatically!):**
  - `A-001`, `A-011`, `A-013` (High/Concerns): Defined single aggregated per-file/section em-dash inventory finding in `copy-ai-tells` (default Tier 3 `observations`, escalating to Tier 1 if a staged style guide forbids em-dashes; never dismissed as nit or collapsed in Stage 3/4), kept Stage 4 copy rubric generic.
  - `A-002` (High): Chose single explicit `targetKind` signature on all 3 prompt builders + fail-closed `orchestrator.Run` `TargetKind`/charter mismatch guard + orchestrator capturing test (including async `start_review` and explicit `--charters`).
  - `A-003` (Medium): Added explicit prose-only `--` carve-outs (excluding Markdown `---`, front matter, table separators, code spans, and CLI/game command flags).
  - `A-004` (Medium): Added explicit unstaged-chapter absence-claim rule (Tier 2 `target_text_only` cap unless contradicted by staged `targets`/`rules`).
  - `A-005`, `A-007` (Medium): Extracted shared `recommendMode(targetKind, repoRoot, diffSpec)` helper and expanded `ClassifyInputsWithKind` test to full `kind × repo × diff` matrix.
  - `A-006`, `A-008`, `A-009`, `A-010`, `A-012`, `A-014`, `A-015`, `A-016` (Medium/Low/Concerns): Pruned generic/overlapping specialist signals + added `"looked around the room"` negative novel fixture; banned all 5 engineering phrases + added byte-equality test for code/spec prompts; added reverse/mixed/repo-local isolation tests, `max_reviewers: 2` test, `> 512 KiB` copy fail-closed test, and direct service/CLI invalid-kind tests.
