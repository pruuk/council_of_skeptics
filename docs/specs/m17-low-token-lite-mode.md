# Spec: M17 — Low-Token `--lite` Mode

- **Epic / Issue:** `#23` / `#24`
- **Status:** `Approved`
- **Scope:** Add a single `--lite` (CLI) / `lite: true` (MCP) boolean flag for low-token reviews that caps default `max_reviewers` to `min(cfg.MaxReviewers, 3)`, skips Stage 3 cross-challenge (`N+1` vs `2N+1` single-pass calls; default `13 → 4`, ~70% fewer calls), and auto-selects cheaper provider models (`sonnet` for Claude, `gemini-2.5-flash` for Gemini, configurable via `lite_model` in `config.yaml`).

## 1. Problem & Goal
A standard 6-reviewer Council review makes **13 full-context LLM calls** (`6` Stage 2 + `6` Stage 3 cross-challenge + `1` Stage 4 adjudication), typically on flagship models (e.g., Claude Opus). Users on tighter token budgets hit rate/quota limits quickly, especially on iterative drafts or long copy reviews.

M17 gives users a single, ergonomic opt-in flag (`--lite` / `lite: true`) that cuts token usage drastically with zero manual juggling of `--max-reviewers`, `--charters`, and `--model`:
1. **3-Reviewer Default Panel Cap:** When `max_reviewers` is omitted (and `--charters` is not explicit), caps the panel to `min(cfg.MaxReviewers, 3)` so `--lite` never increases a user's already-smaller config cap (`1` or `2`). Explicit `--max-reviewers` or explicit `--charters` remain respected.
2. **Stage 3 Skip:** Skips Stage 3 anonymized cross-challenge (`N + 1` vs `2N + 1` single-pass calls — `4` vs `13` at defaults, ~70% fewer calls; `7` vs `13` with `--lite --max-reviewers 6`, ~46% fewer; and omits Stage 3 in sectioned copy mode too), sharing the single `finalizeStage34Tail` path.
3. **Cheaper Model Defaults:** Auto-selects a cheaper model per provider via ONE role-aware resolver on `config.Profile` (`Profile.LiteModel` if configured in `config.yaml`, else `claude → "sonnet"`, `gemini → "gemini-2.5-flash"`, leaving `ollama`/`mock`/`custom_cli` untouched), while respecting explicit `--model` (same-provider guarded) and deliberate per-role `role.model` pins.
4. **Full Transparency:** Surfaces `lite`, `skip_stage3`, effective `model`, `role_models` (when any role differs), and exact `worst_case_attempts` in `skeptics_estimate` / `cli estimate`, tells Stage 4 that Stage 3 was intentionally skipped, and notes the skip in `Run Metadata` and `CoverageAudit.BlindSpots`.

## 2. Non-Goals & Scope Boundaries
- **Standard mode 100% unchanged:** When `lite` is `false` (default), behavior, prompts, panel sizing, model resolution, `EstimateJSON` wire output (new fields `omitempty`), and Markdown/JSON report output remain byte-identical.
- **No `schema_version` bump:** Final report JSON and Markdown remain `schema_version: 1`.
- **No separate `--skip-stage3` or multi-tier `--depth` flags:** Per owner ruling, expose ONE clean `--lite` / `lite` boolean flag.
- **BAR trust boundary preserved:** `Profile.LiteModel` and `RoleOverride.LiteModel` follow the exact existing two-phase trusted config rules (repo `skeptics.yaml` is ignored in BAR mode and never allowed to inject `lite_model` or provider/model overrides in BAR; in CAR mode, repo config only merges permitted non-provider settings per existing policy).

## 3. Verified Codebase Facts
- `internal/config/config.go`: `Profile` holds `Provider`, `Model`, `Timeout`, provider options, and `Roles map[string]RoleOverride`. Supported `ProviderType` values are `claude`, `gemini`, `ollama`, `mock`, `custom_cli`. `defaultMaxReviewers = 6`.
- `internal/service/bootstrap.go`: `loadTwoPhaseConfig` resolves `cfg.MaxReviewers`; `resolveProviderConfig` applies `opts.pp.model` to the default provider; `prof.ResolveRole(rn)` resolves per-role overrides without applying `opts.pp.model` across different providers.
- `internal/review/orchestrator.go`: `finalizeStage34Tail` is the single shared Stage 3/4 tail for BOTH single-pass `Run` and sectioned `runSectioned`. Line 388 already short-circuits Stage 3 cleanly when `len(p.indexedFindings) == 0 || len(p.stage3Participants) < 2`.
- `internal/estimator/sections.go`: `BuildSectionedPlan` is the only path computing `WorstCaseAttempts` (single-pass estimates do not have a `worst_case_attempts` field).
- `internal/report/markdown.go`: Renders `## Run Metadata` from `review.Result` fields.
- `internal/mcpserver/server.go` & `jobs.go`: Strict JSON Schemas (`additionalProperties: false`) on `skeptics_start_review`, `skeptics_review`, `skeptics_estimate`; `preparedReview.toEstimateRequest()` mirrors review request fields for zero-LLM preflight.

## 4. Prior-Art Unification Audit
- **Reuse `finalizeStage34Tail`:** Carry ONE `Lite bool` on `review.Request` and derive Stage 3 skip directly from `req.Lite` in `finalizeStage34Tail` — zero separate lite pipeline, zero dual `Lite`/`SkipStage3` request drift, works automatically for code, spec, single-pass copy, AND sectioned copy.
- **One role-aware resolver on `config.Profile` (`ResolveModel(roleName string, lite bool, explicitModel string) string`):** Owns default AND per-role model resolution, same-provider guarding for both `profile.LiteModel` and `explicitModel`, and role-pin protection in ONE tested function (zero caller-side drift).
- **One shared constant (`config.DefaultLiteMaxReviewers = 3`):** Reused across config/service/docs/tests.

## 5. Design Outline

### 5.1 Config & Unified Role-Aware Model Resolution (`internal/config`)
- Export `DefaultLiteMaxReviewers = 3`.
- Add optional `LiteModel string `yaml:"lite_model,omitempty"`` to `Profile` and `RoleOverride` (wired through `load.go` raw YAML structs + `validate.go` rejecting whitespace-only `lite_model` with `secerr.ErrValidation`).
- Export `DefaultLiteModel(provider ProviderType) string`:
  - `ProviderClaude` → `"sonnet"`
  - `ProviderGemini` → `"gemini-2.5-flash"`
  - `ProviderOllama`, `ProviderMock`, `ProviderCustomCLI`, unknown → `""` (leave configured model unchanged).
- Export `(p Profile) ResolveEffectiveModel(roleName string, lite bool, explicitModel string) string`:
  - **Default profile (`roleName == ""`):**
    1. If `explicitModel != ""` → return `explicitModel`.
    2. If `!lite` → return `p.Model`.
    3. If `p.LiteModel != ""` → return `p.LiteModel`.
    4. If `d := DefaultLiteModel(p.Provider); d != ""` → return `d`.
    5. Return `p.Model`.
  - **Per-role override (`roleName != ""`):**
    - Let `role` be `p.Roles[roleName]`, `effProv` be `role.Provider` (or `p.Provider` if unset), and `sameProv = (effProv == p.Provider)`.
    1. If `!lite`: preserve exact existing `ResolveRole` behavior (`role.Model` if set; else `p.Model` if `sameProv`; else `""`).
    2. If `lite`:
       - If `explicitModel != "" && sameProv && role.Model == ""` → return `explicitModel` (never leaks a Claude model to a Gemini role!).
       - If `role.LiteModel != ""` → return `role.LiteModel`.
       - If `role.Model != ""` → return `role.Model` (preserves deliberate per-role model pin, e.g., `adjudicator: opus`, when `role.LiteModel` is unset!).
       - If `sameProv && p.LiteModel != ""` → return `p.LiteModel`.
       - If `d := DefaultLiteModel(effProv); d != ""` → return `d`.
       - If `sameProv` → return `p.Model`.
       - Return `""`.
  - Note: Users who configure a cheaper profile model (e.g., `haiku`) and want `--lite` to keep it set `lite_model: haiku` on the profile.

### 5.2 Panel Cap & Precedence (`internal/service/bootstrap.go`)
- Add `Lite bool` to `service.ReviewRequest`, `service.EstimateRequest`, and `reviewPanelOptions` (single source inside service — not duplicated on `providerParams`).
- **MaxReviewers precedence when `Lite == true`:**
  1. Caller passed explicit `MaxReviewers != nil` → use caller's explicit value (validated `[1, 20]`).
  2. Caller omitted `MaxReviewers` (`nil`) AND passed explicit `Charters` (`len(opts.charters) > 0`) → do NOT apply the lite cap; effective panel size is `len(opts.charters)` (and `EstimateJSON.MaxReviewers` reports `len(opts.charters)`).
  3. Caller omitted `MaxReviewers` (`nil`) AND no explicit `Charters` → use `min(cfg.MaxReviewers, config.DefaultLiteMaxReviewers)` (`3`, never increasing a trusted config that already set `1` or `2`).
- **Model resolution when `Lite == true`:**
  - Call `prof.ResolveEffectiveModel("", opts.lite, opts.pp.model)` for the default provider (and `DefaultLiteModel` when `--provider` overrides the profile with no `--model`), and `prof.ResolveEffectiveModel(rn, opts.lite, opts.pp.model)` for each role override.
  - Pass `SkipStage3: opts.lite` into `estimator.SectionedPlanOptions` and `Lite: opts.lite` into `review.Request`.

### 5.3 Orchestrator Stage 3 Skip & Transparency (`internal/review`, `internal/report`)
- Add `Lite bool` to `review.Request` and `Result` (`json:"lite,omitempty"`).
- In `finalizeStage34Tail`:
  - Check natural skip conditions FIRST (`len(p.indexedFindings) == 0 || len(p.stage3Participants) < 2`), then `p.req.Lite`:
    - If natural skip fired: preserve exact existing skip reason/diagnostics (do NOT blame lite mode when Stage 3 would have skipped anyway, e.g., `--lite --max-reviewers 1` or zero findings!).
    - Else if `p.req.Lite`:
      - Log `diagEvent{Stage: "stage3", Status: "skipped", Reason: "lite mode (stage3 skipped)"}`.
      - Emit progress event (`stage3`, `"Stage 3 skipped (lite mode)"`) if `req.OnProgress != nil`.
      - Append `"Stage 3 anonymized cross-challenge skipped (lite mode)"` to `CoverageAudit.BlindSpots`.
      - Pass `liteStage3Skipped = true` into Stage 4 user prompt construction so Stage 4 sees an explicit 1-line note (`"Note: Stage 3 cross-challenge was intentionally skipped (lite mode); evaluate Stage 2 findings directly without assuming peer validation."`) — lite-only, keeping standard Stage 4 prompts 100% byte-identical!
- In `internal/report/markdown.go`:
  - When `res.Lite` is true, render `- **Lite Mode:** true (Stage 3 skipped)` in `## Run Metadata` (single canonical label, single trigger). When `false`, omit completely so standard reports stay byte-identical.

### 5.4 Estimate, MCP, CLI & Docs (`service`, `mcpserver`, `cli`, `docs/mcp.md`)
- `internal/service/estimate.go`:
  - Add `Lite bool `json:"lite,omitempty"``, `SkipStage3 bool `json:"skip_stage3,omitempty"`` (derived from `panel.lite`), and `RoleModels map[string]string `json:"role_models,omitempty"`` (populated ONLY when `panel.lite` is true, for selected roles/adjudicator whose non-empty resolved model differs from default `EstimateJSON.Model` — skipping `""` and keeping `lite: false` EstimateJSON 100% byte-identical even for role-pinned profiles).
  - Ensure `EstimateJSON.Model` reflects the resolved default model (e.g., `"sonnet"`), `MaxReviewers` reflects the effective panel cap (`min(cfg, 3)` or `len(charters)`), and `Sectioned.WorstCaseAttempts` (sectioned copy mode) excludes skipped Stage 3 passes.
- `internal/estimator/sections.go`:
  - Add `SkipStage3 bool` to `SectionedPlanOptions`; when `SkipStage3` is true, compute `WorstCaseAttempts = (TotalStage2Invocations + 1) * retryFactor` (omitting `len(SelectedCharters)` Stage 3 passes).
- `internal/mcpserver/server.go` & `jobs.go`:
  - Add `Lite bool `json:"lite,omitempty"`` to `reviewInput` and `estimateInput`, and `"lite": {"type": "boolean", "description": "..."}` to `reviewInputSchema()` and `estimateInputSchema()` (NOT `probeInputSchema`).
  - Copy `Lite: in.Lite` in `prepareReviewCall`, `handleEstimate`, and `preparedReview.toEstimateRequest()`.
- `internal/cli/`:
  - Add `--lite` boolean flag to `panelFlags` (`bootstrap.go`), forwarding `Lite: plf.lite` to `service.ReviewRequest` and `service.EstimateRequest`, and printing `Lite Mode: true (Stage 3 skipped)` in human-readable `cli estimate` output when `e.Lite` is true.
- `docs/mcp.md`:
  - Document `lite: true` / `--lite` on `skeptics_start_review`, `skeptics_review`, `skeptics_estimate`, CLI `review`/`estimate`, and `lite_model` in `config.yaml`, stating the exact savings formula (`N+1` vs `2N+1` single-pass calls; `13 → 4` at defaults, ~70% fewer calls; plus cheaper model defaults `sonnet` / `gemini-2.5-flash`).

## 6. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Whitespace-only `lite_model` in `config.yaml` fails closed with `secerr.ErrValidation`.
  - `lite: false` preserves 100% existing behavior (unchanged model, panel size, Stage 3 call count, omitted JSON keys, byte-identical Markdown report).
  - BAR trust boundary ignores repo-supplied `lite_model` (both profile and role).
  - `probeInputSchema` does NOT advertise `"lite"`.
  - `TestPreparedReviewToEstimateRequestParity` asserts `Lite` parity.
- **Tests:**
  - `internal/config/config_test.go`: `DefaultLiteModel` for all 5 providers; `Profile.ResolveEffectiveModel` matrix covering default profile, `lite_model`, explicit `--model`, cross-provider role override (no model leak!), role `model` pin preservation, role `lite_model` override, and YAML loading / whitespace-only rejection.
  - `internal/estimator/sections_test.go`: Exact `WorstCaseAttempts` values for `SkipStage3: true` (`(TotalStage2Invocations + 1) * retryFactor`) vs `false` (`(TotalStage2Invocations + len(SelectedCharters) + 1) * retryFactor`).
  - `internal/review/orchestrator_test.go` & `sectioned_test.go`:
    - Single-pass `Lite: true` with 3 charters AND **seeded non-empty Stage 2 findings** (paired with a `Lite: false` control asserting 3 Stage 3 calls!) → confirms **exactly 4 calls** (`3` Stage 2 + `0` Stage 3 + `1` Stage 4), ZERO Stage 3 invocations, Stage 4 user prompt includes the intentional-skip note, and `CoverageAudit.BlindSpots` records Stage 3 skip.
    - Precedence test: `Lite: true` with `max_reviewers: 1` (or 0 findings) → natural skip reason wins (does NOT emit misleading lite-skip BlindSpot).
    - Sectioned copy `Lite: true` vs `Lite: false` on same fixture with known Stage 2A/2B findings + em-dash inventories → confirms ZERO Stage 3 calls in lite mode AND preserved em-dash inventory & section provenance matching standard mode.
  - `internal/report/report_test.go`: Markdown renders `- **Lite Mode:** true (Stage 3 skipped)` when `Lite == true` and stays byte-identical to pre-M17 output when `Lite == false`.
  - `internal/service/service_test.go`:
    - `Lite: true` matrix: Claude (`sonnet`), Gemini (`gemini-2.5-flash`), Ollama (local model unchanged), `Profile.LiteModel: "haiku"`, explicit request `Model: "opus"`, cross-provider Gemini adjudicator role (no `role.Model`) with explicit request `Model: "opus"` (adjudicator resolves to `"gemini-2.5-flash"`, surfaced in `EstimateJSON.RoleModels["adjudicator"]`!), Gemini role pinned to `"gemini-2.5-pro"` (stays pinned under lite), `cfg.MaxReviewers = 1` & `2` (stays `1` & `2`, never raised to `3`!), explicit `MaxReviewers: 6` (effective `6`, `7` calls), explicit 4 `--charters` with nil `MaxReviewers` (effective = `4`, `EstimateJSON.MaxReviewers == 4`), `{BAR, CAR} × {profile.lite_model, roles.adjudicator.lite_model}` repo `skeptics.yaml` ignored, and sectioned `Estimate` exact `worst_case_attempts`.
    - `Lite: false` backward-compat test asserting unchanged configured `Model`, `cfg.MaxReviewers`, Stage 3 call count `== len(charters)`, and absent `"lite"`/`"skip_stage3"` JSON keys.
  - `internal/mcpserver/server_test.go`, `jobs_test.go`, `internal/cli/review_test.go`:
    - Capturing tests for `lite: true` / `--lite` across `skeptics_start_review`, `skeptics_review`, `skeptics_estimate`, `cli review --lite`, `cli estimate --lite`; `probeInputSchema` excludes `"lite"`; `TestPreparedReviewToEstimateRequestParity` includes `Lite: true`.

## 7. Definition of Done
- [ ] Single `--lite` / `lite: true` flag wired across `config`, `estimator`, `review`, `report`, `service`, `mcpserver`, `cli`, and `docs/mcp.md`.
- [ ] `lite: true` caps default panel to `min(cfg.MaxReviewers, 3)` (respecting explicit `max_reviewers` and explicit `--charters`), skips Stage 3 in both single-pass and sectioned copy reviews (`N+1` vs `2N+1` single-pass; `13 → 4` at defaults), notifies Stage 4 of the deliberate skip, and resolves cheaper models via unified `Profile.ResolveEffectiveModel` (same-provider guarded, preserving role pins and BAR trust boundary).
- [ ] `EstimateJSON` (`lite`, `skip_stage3`, `model`, `role_models`, exact `worst_case_attempts`), CLI estimate text, `Run Metadata` (`Lite Mode: true (Stage 3 skipped)`), and `CoverageAudit.BlindSpots` transparently surface lite mode while keeping `lite: false` output byte-identical.
- [ ] `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, and GitHub CI pass cleanly.

## Adversarial Review Log
- **Round 1 (Council of Skeptics BAR `rev_4308a47e0f6e389605f8e150ad1f192a`, 6 reviewers, `6m 34s`, 0 timeouts):**
  - `A-001`, `A-004`, `A-005` (Medium) — Replaced 4-arg `ResolveLiteModel` with unified role-aware `Profile.ResolveEffectiveModel(roleName, lite, explicitModel)` enforcing same-provider guards on both `profile.LiteModel` and `explicitModel` and preserving deliberate `role.model` pins when `role.lite_model` is unset.
  - `A-002`, `A-006` (Medium) — Changed nil-`MaxReviewers` cap to `min(cfg.MaxReviewers, 3)` (never raising `1` or `2` to `3`), and specified explicit `--charters` with nil `MaxReviewers` keeps `len(charters)` with matching `EstimateJSON.MaxReviewers`.
  - `A-003`, `A-007`, `A-011`, `A-012`, `A-013` (Medium/Low/Concerns) — Strengthened `lite=false` tests (unchanged model/panel/Stage 3 + golden Markdown), sectioned-copy lite vs standard inventory/provenance parity test, exact `WorstCaseAttempts` assertions, BAR repo-`lite_model` trust-boundary test, and seeded non-empty Stage 2 findings + `Lite=false` control.
  - `A-008`, `A-009`, `A-010`, `A-014`, `A-015`, `A-016` (Low/Concerns/Obs) — Locked single Markdown label (`Lite Mode: true (Stage 3 skipped)`), scoped `13 → 4` savings formula accurately, added `EstimateJSON.RoleModels` (`omitempty`), checked natural Stage 3 skip before lite attribution, added Stage 4 lite-only deliberate-skip note, and unified on single `Lite bool` on `review.Request`.
