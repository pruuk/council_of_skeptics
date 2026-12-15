# Plan: M17 — Low-Token `--lite` Mode

- **Spec:** [m17-low-token-lite-mode.md](../specs/m17-low-token-lite-mode.md)
- **Issue / Epic:** `#24` (Parent: `#23`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M17 (`#24`) in **3 discrete, independently testable Red/Green/Refactor stages**, followed by the **Milestone Council CAR** and GitHub CI verification:
1. **Stage 1 — Config `lite_model`, Unified `Profile.ResolveEffectiveModel` & Estimator `SkipStage3` (`internal/config`, `internal/estimator`):**
   - Export `DefaultLiteMaxReviewers = 3` and `DefaultLiteModel(provider ProviderType) string` (`claude → "sonnet"`, `gemini → "gemini-2.5-flash"`, others `""`) in `internal/config/config.go`.
   - Add `LiteModel string `yaml:"lite_model,omitempty"`` to `Profile` and `RoleOverride` (wired in `load.go` and validated through the exact same model-value validator as `Model` in `validate.go`, rejecting whitespace-only / invalid values with `secerr.ErrValidation`).
   - Implement ONE role-aware `(p Profile) ResolveEffectiveModel(roleName string, lite bool, explicitProvider ProviderType, explicitModel string) string` in `internal/config/config.go` owning default + per-role + `--provider`-override model resolution (delegating `!lite` per-role directly to `p.ResolveRole(roleName).Model`, clearing/ignoring `p.LiteModel` on provider switch, guarding `explicitModel` with `sameProv && role.Model == ""`, and preserving deliberate `role.Model` pins).
   - Add `SkipStage3 bool` to `estimator.SectionedPlanOptions` (`internal/estimator/sections.go`), omitting `len(SelectedCharters)` Stage 3 passes from `WorstCaseAttempts` when true.
2. **Stage 2 — Orchestrator Stage 3 Skip, Stage 4 Lite Note & Report Metadata (`internal/review`, `internal/report`):**
   - **Pre-edit golden capture (FIRST step of Stage 2 Red, before touching `markdown.go`):** Capture pre-M17 `RenderMarkdown` baseline output for `Lite: false` so standard-report byte identity is proven against pre-M17 output.
   - Add `Lite bool` to `review.Request` and `review.Result` (`json:"lite,omitempty"`).
   - In `finalizeStage34Tail` (`internal/review/orchestrator.go`), check natural skip conditions (`len(indexedFindings) == 0 || len(stage3Participants) < 2`) FIRST, then compute ONE `liteSkipped` bool driving all 4 side effects: `diagEvent` (`"lite mode (stage3 skipped)"`), progress event (`"Stage 3 skipped (lite mode)"`), `CoverageAudit.BlindSpots` (`"Stage 3 anonymized cross-challenge skipped (lite mode)"`), and lite-only Stage 4 user prompt note (keeping `lite=false` prompts 100% byte-identical).
   - In `internal/report/markdown.go`, render `- **Lite Mode:** true (Stage 3 skipped)` under `## Run Metadata` when `res.Lite` is true (omitted when `false`, byte-identical to pre-M17 golden).
3. **Stage 3 — End-to-End `--lite` / `lite` Wiring (`internal/service`, `internal/mcpserver`, `internal/cli`, `docs/mcp.md`):**
   - Add `Lite bool` to `service.ReviewRequest`, `service.EstimateRequest`, and `reviewPanelOptions` (single field inside service).
   - Enforce `max_reviewers` precedence (`explicit MaxReviewers > explicit Charters len(charters) > min(cfg.MaxReviewers, 3)`) and model resolution solely via `prof.ResolveEffectiveModel` (zero caller-side `DefaultLiteModel` duplication!).
   - Surface `Lite`, `SkipStage3`, resolved `Model`, and `RoleModels` (`omitempty`, populated ONLY when `panel.lite` is true and non-empty role model differs from default `Model`) in `EstimateJSON`; wire `--lite` in CLI (`review`/`estimate`) and `"lite"` in MCP (`skeptics_start_review`, `skeptics_review`, `skeptics_estimate`, NOT `probeInputSchema`); update `docs/mcp.md`.

**Shared helpers unified:**
- `config.DefaultLiteMaxReviewers`, `config.DefaultLiteModel`, and `Profile.ResolveEffectiveModel` in `internal/config/config.go`.
- `finalizeStage34Tail` in `internal/review/orchestrator.go` (shared by single-pass and sectioned copy reviews).

---

## Stage 1: Config `lite_model`, `Profile.ResolveEffectiveModel` & Estimator `SkipStage3`
**Files touched:**
- `internal/config/config.go`, `internal/config/load.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `internal/config/context.md`
- `internal/estimator/sections.go`, `internal/estimator/sections_test.go`, `internal/estimator/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `lite_model` on `Profile` and `RoleOverride` uses the exact same validation as `model` (rejecting whitespace-only / invalid values with `secerr.ErrValidation`).
  - `Profile.ResolveEffectiveModel` never leaks a default-provider `explicitModel` or `profile.LiteModel` onto a cross-provider role or `--provider` override, preserves deliberate `role.Model` pins even when `explicitModel != ""`, and delegates `!lite` per-role resolution directly to `ResolveRole`.
- **Failing tests to write first:**
  1. `internal/config/config_test.go`:
     - `TestDefaultLiteModel_AllProviders`: `claude → "sonnet"`, `gemini → "gemini-2.5-flash"`, `ollama`/`mock`/`custom_cli` → `""`.
     - `TestProfileResolveEffectiveModel_Matrix`:
       - Default profile (`roleName == ""`): `lite=false` keeps `p.Model`; `lite=true` precedence `explicit > p.LiteModel > DefaultLiteModel > p.Model` across Claude, Gemini, Ollama; `--provider gemini` override on a Claude profile with `p.LiteModel: "haiku"` returns `"gemini-2.5-flash"` (never leaks `"haiku"`!).
       - Per-role override (`roleName != ""`):
         - Same-provider role without `role.Model`: `explicit > role.LiteModel > p.LiteModel > DefaultLiteModel`.
         - Same-provider role WITH deliberate `role.Model: "opus"` and empty `role.LiteModel`: preserves `"opus"` under `lite=true` BOTH with `explicitModel == ""` AND with `explicitModel == "sonnet"` (`A-001`!)!
         - Same-provider role WITH `role.Model: "opus"` AND `role.LiteModel: "haiku"`: returns `"haiku"` under `lite=true` BOTH with `explicitModel == ""` AND with `explicitModel == "sonnet"` (`A-001`!)!
         - Cross-provider role (`profile: claude`, `adjudicator: gemini`, no `role.Model`) with `lite=true`, `p.LiteModel: "haiku"`, and `explicitModel: "opus"`: returns `"gemini-2.5-flash"` (NEVER leaks `"opus"` or `"haiku"`!).
         - Cross-provider Gemini role pinned to `role.Model: "gemini-2.5-pro"` with `lite=true`: preserves `"gemini-2.5-pro"`!
         - `lite=false` parity with `p.ResolveRole(roleName).Model`.
     - YAML loading test for `profile.lite_model` & `role.lite_model`, plus invalid/whitespace-only `lite_model` rejection (`secerr.ErrValidation`).
  2. `internal/estimator/sections_test.go`:
     - Exact `WorstCaseAttempts` test (matching `BuildSectionedPlan`'s exact retry factor `1 + maxTimeoutRetries + maxRepairRetries`): on `K=3` with 3 charters, assert exact `(TotalStage2Invocations + 1) * retryFactor` for `SkipStage3: true` and exact `(TotalStage2Invocations + 3 + 1) * retryFactor` for `SkipStage3: false`.

### 2. Deliberate Break / Stress Check
- Temporarily remove `role.Model == ""` from the `explicitModel` branch in `Profile.ResolveEffectiveModel` → same-provider `explicitModel + role.Model: opus` row fails!
- Temporarily drop the `sameProv` guard on `explicitModel` → cross-provider matrix row fails!
- Temporarily ignore `explicitProvider` override → `--provider gemini` row fails!
- Temporarily ignore `SkipStage3` in `BuildSectionedPlan` → exact `WorstCaseAttempts` test fails!

### 3. Green (Minimal Implementation)
- Update `internal/config/config.go`, `load.go`, `validate.go`, and `internal/estimator/sections.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/config/context.md` and `internal/estimator/context.md`.

---

## Stage 2: Orchestrator Stage 3 Skip, Stage 4 Lite Note & Report Metadata
**Files touched:**
- `internal/review/types.go`, `internal/review/orchestrator.go`, `internal/review/prompts.go`, `internal/review/orchestrator_test.go`, `internal/review/sectioned_test.go`, `internal/review/context.md`
- `internal/report/markdown.go`, `internal/report/report_test.go`, `internal/report/testdata/markdown_standard_pre_m17.golden`, `internal/report/context.md`

### 1. Red (Tests & Guards First)
- **Pre-edit golden capture (FIRST step of Stage 2 Red, before modifying `markdown.go`):**
  - Capture pre-M17 `RenderMarkdown` output for a canonical `Result` into `internal/report/testdata/markdown_standard_pre_m17.golden`.
- **Guards:**
  - Natural skip conditions (`len(indexedFindings) == 0 || len(stage3Participants) < 2`) take precedence over `req.Lite`; ONE `liteSkipped` bool drives all 4 side effects (diag reason, progress event, BlindSpot, Stage 4 note).
  - `lite=false` Stage 4 prompts and Markdown reports remain 100% byte-identical (`TestCodeSpecPrompts_ByteIdenticalToPreM15Golden` + pre-M17 report golden + sectioned `Lite: false` control).
- **Failing tests to write first:**
  1. `internal/review/orchestrator_test.go`:
     - `TestRun_LiteModeSkipsStage3WithSeededFindings`: 3 charters returning **non-empty Stage 2 findings**, paired with a `Lite: false` control on the exact same fixture:
       - `Lite: true`: exactly **4** provider calls (`3` Stage 2 + `0` Stage 3 + `1` Stage 4), Stage 4 user prompt contains the deliberate-skip note, exact `diagEvent` reason (`"lite mode (stage3 skipped)"`), exact progress event (`"Stage 3 skipped (lite mode)"`), `Result.Lite == true`, and `CoverageAudit.BlindSpots` contains `"Stage 3 anonymized cross-challenge skipped (lite mode)"`.
       - `Lite: false` control: **7** provider calls (`3` Stage 2 + `3` Stage 3 + `1` Stage 4), Stage 4 user prompt omits the lite-skip note, `Result.Lite == false`.
     - `TestRun_LiteSkipAttributionPrecedence`: table-driven over **BOTH** `{1 participant with seeded findings, 3 participants with 0 findings}` with `Lite: true` → assert natural skip reason preserved, NO lite diag/progress event, NO lite BlindSpot, and NO Stage 4 lite-skip note!
  2. `internal/review/sectioned_test.go`:
     - `TestSectionedRun_LiteSkipsStage3PreservingInventoryAndProvenance`: run 3-section copy fixture (with Stage 2A em-dash inventories + Stage 2B cross-section finding) with `Lite: true` vs `Lite: false`:
       - `Lite: false` control asserts **exactly `len(charters)` Stage 3 calls** (non-vacuous!) and NO lite-skip note in Stage 4 user prompt.
       - `Lite: true` asserts **ZERO Stage 3 calls**, Stage 4 user prompt contains the lite-skip note, `CoverageAudit.BlindSpots` contains the lite-skip entry, AND em-dash inventory findings + section provenance match standard mode!
  3. `internal/report/report_test.go`:
     - `Lite: true` renders `- **Lite Mode:** true (Stage 3 skipped)` under `## Run Metadata`; `Lite: false` output is **exact byte-identical** to `testdata/markdown_standard_pre_m17.golden`.

### 2. Deliberate Break / Stress Check
- Temporarily ignore `p.req.Lite` in `finalizeStage34Tail` → `TestRun_LiteModeSkipsStage3WithSeededFindings` fails (`7` calls instead of `4`)!
- Temporarily omit the lite-skip note from Stage 4 user prompt → `TestRun_LiteModeSkipsStage3WithSeededFindings` fails!
- Temporarily check `p.req.Lite` BEFORE `len(p.stage3Participants) < 2` → `TestRun_LiteSkipAttributionPrecedence/1_participant_with_findings` fails!

### 3. Green (Minimal Implementation)
- Update `internal/review/types.go`, `orchestrator.go`, `prompts.go`, and `internal/report/markdown.go`.
- Verify: `go vet ./... && go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 3: End-to-End `--lite` / `lite` Wiring (`service`, `mcpserver`, `cli`, `docs/mcp.md`)
**Files touched:**
- `internal/service/bootstrap.go`, `internal/service/estimate.go`, `internal/service/review.go`, `internal/service/service_test.go`, `internal/service/context.md`
- `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/jobs_test.go`, `internal/mcpserver/context.md`
- `internal/cli/bootstrap.go`, `internal/cli/review.go`, `internal/cli/estimate.go`, `internal/cli/review_test.go`, `internal/cli/context.md`
- `docs/mcp.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `EstimateJSON` omits `"lite"`, `"skip_stage3"`, and `"role_models"` whenever `lite: false` (even when roles pin different models!).
  - `EstimateJSON.RoleModels` skips roles whose resolved model is `""`.
  - Repo `skeptics.yaml` cannot inject `lite_model` (profile or role) in **EITHER BAR OR CAR**.
  - `probeInputSchema` does NOT advertise `"lite"`.
  - `TestPreparedReviewToEstimateRequestParity` includes `Lite: true`.
- **Failing tests to write first:**
  1. `internal/service/service_test.go`:
     - `TestServiceLiteMode_PanelModelAndPrecedenceMatrix`:
       - Claude profile (`Lite: true`) → `MaxReviewers == 3`, `Model == "sonnet"`, `Lite == true`, `SkipStage3 == true`; `Review` executes `3` Stage 2 + `0` Stage 3 + `1` Stage 4 = `4` calls with model `"sonnet"`.
       - Gemini profile (`Lite: true`) → `Model == "gemini-2.5-flash"`; Ollama profile (`Lite: true`) → local model unchanged.
       - `Profile.LiteModel: "haiku"` → `Model == "haiku"`; explicit request `Model: "opus"` → `Model == "opus"`.
       - `--provider gemini` override on Claude profile (with and without `p.LiteModel: "haiku"`) → resolves to `"gemini-2.5-flash"` (never leaks `"haiku"`); `--provider ollama` matches non-lite `--provider ollama` parity.
       - Cross-provider Gemini adjudicator role (no `role.Model`) with `Lite: true` & explicit request `Model: "opus"` → adjudicator resolves to `"gemini-2.5-flash"` and appears in `EstimateJSON.RoleModels["adjudicator"]`; cross-provider role resolving to `""` is omitted from `RoleModels`!
       - Cross-provider Gemini role pinned to `role.Model: "gemini-2.5-pro"` with `Lite: true` → stays `"gemini-2.5-pro"`.
       - `cfg.MaxReviewers = 1` & `2` with `Lite: true` and nil `MaxReviewers` → effective `MaxReviewers` stays `1` & `2` (never raised to `3`!).
       - Explicit `MaxReviewers: 6` with `Lite: true` → effective `6` and `7` calls end-to-end (`6` Stage 2 + `0` Stage 3 + `1` Stage 4)!
       - Explicit 4 `Charters` with nil `MaxReviewers` & `Lite: true` → effective `4`, `EstimateJSON.MaxReviewers == 4`, all 4 charters selected.
       - Table-driven trust-boundary test over `{BAR, CAR} × {profile.lite_model, roles.adjudicator.lite_model}` in repo `skeptics.yaml` → ignored in all 4 cells!
       - Sectioned copy `Estimate` with `Lite: true` → exact `worst_case_attempts` excludes Stage 3.
     - `TestServiceLiteFalse_BackwardCompatUnchanged`: Claude profile WITH a role-pinned adjudicator (`model: opus`) and `Lite: false` asserts unchanged configured `Model`, `cfg.MaxReviewers == 6`, full Stage 3 call count `== len(charters)`, and absent `"lite"`, `"skip_stage3"`, AND `"role_models"` JSON keys!
  2. `internal/mcpserver/server_test.go` & `jobs_test.go`:
     - Capturing tests verifying `"lite": true` forwards identically on `skeptics_start_review`, `skeptics_review`, and `skeptics_estimate`; `probeInputSchema` excludes `"lite"`; `TestPreparedReviewToEstimateRequestParity` includes `Lite: true`.
  3. `internal/cli/review_test.go`:
     - Capturing tests for `review --lite` and `estimate --lite`; human-readable `estimate --lite` renders `Lite Mode: true (Stage 3 skipped)`; `estimate --json` without `--lite` omits `"lite"`/`"skip_stage3"`/`"role_models"`.

### 2. Deliberate Break / Stress Check
- Temporarily replace `min(cfg.MaxReviewers, 3)` with unconditional `3` → `cfg.MaxReviewers = 1` & `2` rows fail!
- Temporarily cap explicit `MaxReviewers` at `3` under lite → `MaxReviewers: 6` row fails!
- Temporarily ignore `opts.pp.provider` override in `ResolveEffectiveModel` → `--provider gemini` row fails!
- Temporarily omit copying `Lite: in.Lite` in `prepareReviewCall` (`internal/mcpserver/server.go`) → MCP capturing tests fail!
- Temporarily omit setting `Lite: panel.lite` on `review.Request` in `service/review.go` → end-to-end `service.Review` 4-call assertion fails!

### 3. Green (Minimal Implementation)
- Wire `Lite` across `internal/service/`, `internal/mcpserver/`, `internal/cli/`, and `docs/mcp.md`.
- Verify full workspace: `go vet ./...`, Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`), `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/service/context.md`, `internal/mcpserver/context.md`, and `internal/cli/context.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (Config & Model Resolution):** `DefaultLiteMaxReviewers = 3`, `DefaultLiteModel`, `lite_model` YAML/validation, unified `Profile.ResolveEffectiveModel` (same-provider & role-pin guards), BAR+CAR trust boundary | - `TestDefaultLiteModel_AllProviders`, `TestProfileResolveEffectiveModel_Matrix` (including `explicitModel + role.Model`, `--provider` override), shared model validation, and `{BAR, CAR} × {profile, role}` repo-`lite_model` ignore test pass. | `go test -count=1 -v ./internal/config/... ./internal/service/...` |
| **DoD #2 (Stage 3 Skip & Transparency):** `finalizeStage34Tail` skips Stage 3 on `Lite: true` (single-pass & sectioned copy), natural-skip precedence (both 1-participant & 0-findings), Stage 4 deliberate-skip note, `Run Metadata` `Lite Mode` line, `lite=false` byte-identical to pre-M17 goldens | - `TestRun_LiteModeSkipsStage3WithSeededFindings`, `TestRun_LiteSkipAttributionPrecedence`, `TestSectionedRun_LiteSkipsStage3PreservingInventoryAndProvenance` (with non-vacuous `Lite: false` Stage 3 control), pre-M17 Markdown golden, `TestCodeSpecPrompts_ByteIdenticalToPreM15Golden` pass. | `go test -count=1 -v ./internal/review/... ./internal/report/...` |
| **DoD #3 (End-to-End Wiring & Precedence):** `min(cfg, 3)` / explicit `max_reviewers: 6` / explicit `--charters`, `EstimateJSON` (`lite`, `skip_stage3`, `model`, lite-only non-empty `role_models`, exact sectioned `worst_case_attempts`), MCP/CLI capturing & `probeInputSchema` exclusion, `docs/mcp.md` | - `TestServiceLiteMode_PanelModelAndPrecedenceMatrix`, `TestServiceLiteFalse_BackwardCompatUnchanged` (with role-pinned profile), MCP/CLI capturing & parity tests pass. | `go test -count=1 -v ./internal/estimator/... ./internal/service/... ./internal/mcpserver/... ./internal/cli/...` |
| **DoD #4 (CI & Council CAR):** Full vet, Linux cross-compile, 13-package suite, live Council CAR, and GitHub CI green | - `go vet ./...`, Linux cross-compile, `go test -count=1 ./...`, live Council CAR, `gh run watch` green. | Full test suite + live CAR + `gh run watch` |

---

## Final Verification & Smoke Plan
- **Build & Test:** `go vet ./...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./...`, `go test -count=1 ./...`.
- **Lite Estimate Smoke Check:** Run `go run ./cmd/skeptics estimate --lite --profile ci --target docs/specs/m17-low-token-lite-mode.md` confirming 3 reviewers selected and `Lite Mode: true (Stage 3 skipped)` printed cleanly.
- **Milestone Adversarial Review (SOP):** Run **Council of Skeptics CAR** via live MCP (`mode: "car"`, `diff: "working"`, `rules: [M17 spec, M17 plan]`) over completed Stages 1–3, fix any actionable findings, re-verify tests.
- **CI & Ship:** Clean up auto-saved `skeptics-reviews/` folders, commit cleanly, push to `origin master`, verify GitHub CI passes (`gh run watch`), close Issue `#24` (leaving v7 Epic `#23` open for M18 `#25`).

## Adversarial Review Log
- **Council of Skeptics BAR (`rev_ba49a480d40bd34796f5e837cd66bcd3`, 6 reviewers, `5m 25s`, 0 timeouts):**
  - `A-001` (Medium) — Added `explicitModel` + `role.Model: opus` and `explicitModel` + `role.LiteModel: haiku` matrix rows + deliberate break removing `role.Model == ""`.
  - `A-002` (Medium) — Unified all 4 lite-skip side effects under ONE `liteSkipped` bool; expanded `TestRun_LiteSkipAttributionPrecedence` to BOTH `{1 participant with findings, 3 participants with 0 findings}` asserting natural reason, no lite diag/progress, no BlindSpot, and no Stage 4 note.
  - `A-003`, `A-011` (Medium) — Threaded `explicitProvider` into `Profile.ResolveEffectiveModel` (eliminating caller-side `DefaultLiteModel` duplication and stale `sameProv` leaks) + added `--provider gemini` (with/without `p.LiteModel: haiku`) & `--provider ollama` rows + deliberate break.
  - `A-004`, `A-010` (Medium/Low) — Gated `EstimateJSON.RoleModels` strictly on `panel.lite` (skipping empty `""` values) so `lite: false` EstimateJSON stays 100% byte-identical even for role-pinned profiles + added role-pinned `lite=false` test.
  - `A-005` (Medium) — Changed explicit `MaxReviewers` test from `2` to `6` (asserting effective `6` and `7` calls) + deliberate break capping explicit values at `3`.
  - `A-006` (Medium) — Reworded cross-provider adjudicator row as explicit request `Model: "opus"` with no `role.Model`, plus added separate pinned Gemini role row.
  - `A-007` (Medium) — Expanded trust-boundary test to `{BAR, CAR} × {profile.lite_model, roles.adjudicator.lite_model}`.
  - `A-008`, `A-009`, `A-012`–`A-016` (Low/Concerns/Obs) — Added non-vacuous `Lite: false` Stage 3 call count + lite BlindSpot to sectioned test, pre-M17 Markdown golden capture in Stage 2 Red, shared `model` validator for `lite_model`, and `!lite` delegation to `ResolveRole`.
