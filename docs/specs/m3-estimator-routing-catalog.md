# Spec: M3 — Estimator, Dynamic Routing & Full 12-Charter Catalog

- **Issue / Epic:** `#4` (Parent: `#1`)
- **Status:** `Approved`
- **Go Module:** `github.com/pruuk/council_of_skeptics`

## 1. Intent
Upgrade Council of Skeptics from a fixed 5-charter pipeline to an adaptive, right-sized adversarial panel across all 12 PRD charters plus project-specific custom charters:
- An instant, deterministic **Estimator** (zero extra LLM calls) that inspects target inputs and staged evidence to choose mode (`bar` vs. `car`), target kind (`spec` vs. `code`), scope tier, risk signals, and an optimal panel capped at `6` reviewers by default.
- The **full 12 built-in charters** (5 Core + 7 Specialist) shipped declaratively in the binary.
- **CAR-only, additive-only repo-local custom charters** (`.skeptics/charters/*.yaml`) hardened with the same fail-closed trust boundary as repo-local `skeptics.yaml`.
- Explicit CLI controls for **mode** (`--mode auto|bar|car`), **reviewers** (`--charters`, `--max-reviewers`), **access** (`--access auto|inline|read-only`), and a dedicated **`skeptics estimate`** subcommand to preview routing decisions without spending LLM calls.

## 2. Verified Facts
- `internal/charter/charter.go` & `load.go` — Defines `Charter` (including `Group`, `Targets TargetKind`, `ActivationSignals`, `Stage3Guidance`), `ParseYAML` (`KnownFields(true)`, single-doc, `io.EOF` → `secerr.ErrValidation`), `LoadBuiltins()` (currently 5 Core charters in `builtinOrder`), and `Select(builtins, mode, requested)`. Depends only on `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.
- `internal/config/config.go`, `load.go`, `validate.go` — 6-layer YAML config loader; `DefaultConfig().DefaultMode` is currently `"car"`; `ValidateMode` currently accepts `""`, `"bar"`, `"car"` and is called by both `Config.Validate()` and `loadUntrustedRepoConfig` (line 401); `loadUntrustedRepoConfig` enforces `os.OpenRoot`, 64 KiB cap, non-symlink regular file, `filepath.EvalSymlinks` + `filepath.Rel` containment, no multi-doc YAML, no `yaml.AliasNode`, and 3-field allowlist (`default_mode`, `rules`, `extra_exclude_globs`).
- `internal/evidence/stage.go`, `types.go`, `inline.go` — `StagedWorkspace` exposes `Dir` and `Manifest` (`Mode`, `StagedFiles`, `Excluded`, `Truncations`, `TotalBytes`). `--diff` stages a single file `diff/changes.patch` (`RoleDiff`); single-file `--target` stages as `targets/NN-<basename>` (`RoleTarget`); `isPrimaryRole` includes `RoleTask`, `RoleRules`, `RoleDiff`, `RoleTarget`.
- `internal/review/orchestrator.go`, `types.go`, `normalize.go`, `prompts_test.go` — `Request` derives `ToolPolicy` from `Mode` and `Provider.Capabilities().SupportsReadOnlyTools`; `NormalizeResult` normalizes all slices to non-nil `[]`; `prompts_test.go:219` currently asserts `len(builtins) == 5` and checks `MaxClaudeFlagBytes` (`24 << 10`) at test time (not yet enforced at runtime in `validateRequest`).
- `internal/cli/bootstrap.go`, `probe.go`, `review.go`, `review_mock.go`, `review_test.go` — `probe.go` calls `loadTwoPhaseConfig` with `policyNever` and `modeFlag: ""`; `review.go` currently constructs `defaultReviewMockConfig(selectedIDs)` before `stageWorkspace`; `review_test.go` tests CAR→BAR downgrade and `N=4/5` CI scaling.
- `docs/prd.md` §6 & §8 — Defines all 12 built-in charters (5 Core + 7 Specialist), Estimator panel sizing, repo-local `.skeptics/charters/` extensibility, and M3 vs. M4–M6 boundaries.

## 3. Prior Art & Unification Plan
- **Extract tiny shared `internal/safeyaml` helper (eliminating ~70 lines of duplicated trust-boundary code):** Consolidate confined regular-file reading (`os.OpenRoot`, `Lstat`, `O_NONBLOCK` / `f.Stat().Mode().IsRegular()`, `filepath.EvalSymlinks` + `filepath.Rel` containment, 64 KiB `io.LimitReader`) and `yaml.Node` single-doc + `hasAliasNode` alias-bomb rejection into `internal/safeyaml` (imports only `internal/secerr`, stdlib, `yaml.v3`), reused by BOTH `internal/config/load.go` (repo-local `skeptics.yaml`) and `internal/charter` (repo-local `.skeptics/charters/*.yaml`).
- **Single canonical `(mode, targetKind)` compatibility helper in `internal/charter`:** Export `Charter.CompatibleWith(mode string, targetKind TargetKind) bool` and use it in BOTH `charter.Select` and `estimator.Estimate` so explicit `--charters` and dynamic Estimator routing share one exact truth table.
- **Extend `internal/config`:** Add `MaxReviewers int` (`*int` in `trustedConfigRaw`, default `6`, trusted layers only, strictly positive), accept `"auto"` in `ValidateMode` for trusted config, and use a dedicated `validateRepoMode` in `loadUntrustedRepoConfig` accepting ONLY `""`, `"bar"`, `"car"` and failing with **`secerr.ErrTrustBoundary`** (exit `3`).
- **Runtime 24 KiB prompt-budget guard in `internal/review`:** Export `review.ValidateCharterPromptBudget(c charter.Charter, mode evidence.Mode) error` (checking Stage 2 & Stage 3 `(SystemPrompt + JSONSchema) <= provider.MaxClaudeFlagBytes`) and call it in `review.Run` (`validateRequest`) AND in `skeptics estimate` (from `internal/cli`), preserving `internal/charter` as a leaf package with zero dependency cycles.
- **Extend `internal/cli/bootstrap.go`:** Unify `stageFlags`, `providerFlags`, and `loadTwoPhaseConfig` across `stage`, `probe`, `review`, and `estimate` with explicit mode-fallback policies (`probe` → `bar`, `stage` → `car`, `review`/`estimate` → Estimator `ClassifyInputs`).
- **Update M2 hardcoded 5-charter tests intentionally (no weakening):** Update `internal/charter/charter_test.go`, `internal/review/prompts_test.go`, and `internal/cli/review_test.go` to reflect the 12-charter catalog and Estimator routing while preserving every M2 scaling, trust-boundary, and 24 KiB budget assertion.

## 4. User Rulings
- **Q:** How should M3's upfront Estimator select mode, panel size, and specialist charters? → **Ruling:** Pure deterministic Estimator inspecting target/diff paths, extensions, scope metrics, and charter `activation_signals` (zero extra LLM call, instant, immune to LLM prompt hijacking).
- **Q:** What trust boundary should govern repo-local custom charters in `.skeptics/charters/`? → **Ruling:** CAR-only and **additive-only**: reject any repo-local charter colliding with a built-in ID (`secerr.ErrTrustBoundary`), guarded by `os.OpenRoot` + 64 KiB cap + no-symlink + no-alias-bomb checks; NEVER loaded in BAR mode.
- **Q:** Which CLI overrides and preview controls should M3 expose? → **Ruling:** `--mode auto|bar|car`, `--charters` (exact panel override), `--max-reviewers <n>`, `--access auto|inline|read-only` (`read-only` rejected in BAR), plus a dedicated **`skeptics estimate`** subcommand (instead of `--dry-run`).
- **Q:** What default panel-size cap should the Estimator use? → **Ruling:** Default panel cap **`6`** (faster/lighter runs; user can raise via `--max-reviewers` or trusted `config.yaml`).

## 5. What the User Gets
1. **All 12 Built-In Orthogonal Charters:**
   - **5 Core (from M2):** `intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity` (`code`-only).
   - **7 Specialist (new in M3):** `security-abuse`, `state-data-integrity`, `concurrency-distributed`, `api-integration-contracts`, `rules-interactions-emergent`, `performance-resilience`, `product-ux-design`.
2. **Deterministic Upfront Estimator & Dynamic Routing (`skeptics review`):**
   - When `--mode` is omitted or `auto` (and trusted config does not pin `bar`/`car`), the Estimator classifies target kind (`spec` vs. `code`) and selects `bar` or `car` **before** Phase 2 repo config/charter loading.
   - Scores scope (`small`, `standard`, `large`) and matches high-precision `activation_signals` against staged target/diff paths and content (excluding `RoleRules`) to pick a right-sized panel up to `--max-reviewers` (default `6`).
   - Explicit `--charters` bypasses dynamic selection and runs that exact subset (checked via the same canonical compatibility helper; deduplicated count > explicit `--max-reviewers` fails with `secerr.ErrValidation`).
   - Surfaces the Estimator's decision in `stderr` diagnostics, Stage 5 Markdown Run Metadata, and `--json-out` artifact (`schema_version: 1`, additive optional `estimate` object).
3. **`skeptics estimate` subcommand:**
   - Accepts Stage 1 flags (`--config`, `--target`, `--diff`, `--task`, `--task-file`, `--rules`, `--repo`, `--max-inline-bytes`), provider flags (`--profile`, `--provider`, `--model`, `--timeout` — used solely to resolve provider `Capabilities().SupportsReadOnlyTools` with **zero LLM calls**), `--mode auto|bar|car`, `--charters`, `--max-reviewers`, `--access auto|inline|read-only`, and `--json`.
   - Stages evidence into a temp workspace (cleaned up on exit), validates loaded charters against `review.ValidateCharterPromptBudget`, runs the Estimator (or explicit `--charters`), and prints resolved mode, target kind, resolved access policy (`inline` vs. `read-only`), scope tier & metrics, matched signals, loaded repo charters, and selected/skipped reviewers with per-charter reasons.
4. **Access & Panel Overrides (`skeptics review` & `skeptics estimate`):**
   - `--mode auto|bar|car`
   - `--max-reviewers <n>` (positive integer; overrides trusted `config.max_reviewers`, default `6`)
   - `--access auto|inline|read-only` (validated **upfront before staging**):
     - `auto` (default): `ToolPolicyReadOnly` in CAR for tool-capable providers; `ToolPolicyNone` + `InlinePack` in BAR or non-tool providers.
     - `inline`: forces `ToolPolicyNone` + fresh `ws.InlinePack(0)` even in CAR on tool-capable providers (`claude`).
     - `read-only`: requires CAR mode AND `SupportsReadOnlyTools == true` — fails closed with `secerr.ErrIsolation` (exit `3`) in BAR mode, and `secerr.ErrValidation` (exit `2`) when the selected provider has `SupportsReadOnlyTools == false`.
5. **CAR-Only Additive Repo-Local Charters (`.skeptics/charters/*.yaml`):**
   - Automatically discovered in CAR mode from `<repoRoot>/.skeptics/charters/*.yaml` (missing directory is not an error); never touched in BAR mode or `probe`.
   - Hardened against symlinks/NTFS junctions, >64 KiB files, directory-entry DoS, alias bombs, unknown fields, `group: core` escalation, reserved `"adjudicator"` ID, and built-in/duplicate ID collisions — all failing closed with `secerr.ErrTrustBoundary` (exit `3`).

## 6. Design Outline

### Package Architecture (Strictly Acyclic)
- `internal/secerr` — Unchanged leaf package.
- `internal/safeyaml` *(new leaf helper)* — Confined regular-file reader (`os.OpenRoot`, `Lstat`, regular-file check, `EvalSymlinks` + `filepath.Rel` containment, 64 KiB cap) + `yaml.Node` single-doc / `hasAliasNode` guard. Imports only `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.
- `internal/config` — Uses `internal/safeyaml` for `loadUntrustedRepoConfig`; adds `MaxReviewers int` (`*int` in `trustedConfigRaw`, default `6`, `CLIOverrides.MaxReviewers`); sets `DefaultConfig().DefaultMode = "auto"`; `ValidateMode` accepts `""`, `"auto"`, `"bar"`, `"car"` for trusted layers; `validateRepoMode` accepts ONLY `""`, `"bar"`, `"car"` and returns `secerr.ErrTrustBoundary` otherwise.
- `internal/charter` — Uses `internal/safeyaml` for `LoadRepoCharters(repoRoot string, builtins []Charter)`. Adds 7 Specialist YAML files under `internal/charter/builtin/` (12 total in canonical `builtinOrder`), adds `Source` (`builtin` | `repo`), exports canonical `Charter.CompatibleWith(mode string, targetKind TargetKind) bool`, and updates `Select(catalog, mode, targetKind, requested)` to use it. Imports only `internal/secerr`, `internal/safeyaml`, stdlib, and `gopkg.in/yaml.v3`.
- `internal/estimator` *(new)* — Pure deterministic Estimator importing ONLY `internal/charter`, `internal/evidence`, `internal/secerr`, and stdlib (zero imports of `config`, `provider`, `review`, `report`, or `cli`).
- `internal/review` — Adds `AccessPolicy` (`AccessAuto`, `AccessInline`, `AccessReadOnly`; empty `""` defaults to `AccessAuto`), exports `ValidateCharterPromptBudget(c, mode)` called at runtime in `validateRequest`, adds optional `*EstimateSummary` on `review.Result` (deep-cloned and slice-normalized inside `NormalizeResult`).
- `internal/report` — Renders optional `EstimateSummary` in Stage 5 Markdown Run Metadata and additive optional `estimate` object in `RenderJSON` (`schema_version: 1`).
- `internal/cli` — Extends `bootstrap.go` for 4-caller mode resolution (`probe`, `stage`, `review`, `estimate`), adds `estimate.go`, updates `review.go` & `review_mock.go` (decoupling mock charter list so dynamic routing works seamlessly with `--profile ci`), and wires `estimate` in `root.go`.

### Canonical `(Mode, TargetKind)` Charter Compatibility Truth Table (`internal/charter`)
Used identically by BOTH `charter.Select` and `estimator.Estimate`:
- `(bar, spec)` → allows `TargetBoth`, `TargetSpec` (forbids `TargetCode` / `test-integrity`).
- `(bar, code)` → allows `TargetBoth` (forbids `TargetCode` because `test-integrity` requires CAR repo/test context, and forbids `TargetSpec`).
- `(car, spec)` → allows `TargetBoth`, `TargetSpec` (forbids `TargetCode` on pure spec targets).
- `(car, code)` → allows `TargetBoth`, `TargetCode` (forbids `TargetSpec`).

### Deterministic Estimator (`internal/estimator`)
- **Phase A — Pre-Stage Classification (`ClassifyInputs(targets []string, diffSpec string)`):**
  - Runs **before** Phase 2 repo config loading using ONLY trusted CLI args.
  - Trims `diffSpec`; if `len(targets) == 0 && diffSpec == ""` → fails closed with `secerr.ErrValidation` (never falls open into CAR).
  - If `diffSpec != ""` → `TargetKind: code`, `RecommendedMode: car`.
  - Otherwise inspects each `--target` (best-effort `os.Stat` + `filepath.EvalSymlinks` to detect directories and resolve symlinked extensions; nonexistent paths fall back to raw extension so they fail cleanly in `evidence.Stage` without touching untrusted repo config):
    - Any directory (note: directories classify as `code`/`car` to avoid unguarded pre-staging directory walks) OR known code/config extension (`.go`, `.rs`, `.py`, `.js`, `.ts`, `.tsx`, `.jsx`, `.java`, `.c`, `.cpp`, `.h`, `.cs`, `.rb`, `.php`, `.swift`, `.kt`, `.sql`, `.sh`, `.ps1`, `.tf`, `.proto`, `.graphql`, `.yaml`, `.yml`, `.json`, `.toml`, `.xml`, `.html`, `.css`, `.scss`) OR known build/code basename (`Makefile`, `Dockerfile`, `Containerfile`, `Justfile`, `go.mod`, `go.sum`, `Cargo.toml`, `package.json`, `pyproject.toml`, case-insensitive) → `TargetKind: code`, `RecommendedMode: car`.
    - Known doc/spec extension (`.md`, `.txt`, `.rst`, `.adoc`, `.org`) or doc basename (`README`, `DESIGN`, `SPEC`, `PLAN`, `PRD`, `ADR`, `CHANGELOG`, case-insensitive) or unknown extensionless fallback (fail-safe to BAR) → `TargetKind: spec`, `RecommendedMode: bar`.
- **Phase B — Post-Stage Scope, Signal Scoring & Panel Selection (`Estimate`):**
  - **Inputs:** frozen `*evidence.StagedWorkspace`, original CLI target paths, `effectiveMode`, `targetKind`, combined `catalog` (built-ins + CAR repo charters), `maxReviewers`.
  - **Path extraction (handles `--diff` and single-file `--target`):** Collects modified/target paths from original CLI `--target` paths, `Manifest.StagedFiles` (`RoleTarget` / `RoleDiff`), AND `diff --git a/... b/...` / `+++ b/...` / `--- a/...` headers parsed from staged `diff/changes.patch`.
  - **Scope metrics & deterministic thresholds:** Counts staged `RoleTarget` + `RoleDiff` files (plus diff-modified file count from patch headers) and total `RoleTarget` + `RoleDiff` bytes:
    - `small`: ≤ 3 files AND ≤ 16 KiB
    - `large`: ≥ 12 files OR ≥ 128 KiB
    - `standard`: otherwise
  - **Signal scanning (bounded & noise-filtered):** Scans ONLY `RoleTarget`, `RoleDiff`, and `RoleTask` (explicitly **excluding `RoleRules`** so project rule docs never trigger Specialist storms), capped at **64 KiB per file** and **512 KiB total scan bytes**. Matches `activation_signals` deterministically:
    - Signals containing `/` or `.` (path/file patterns, e.g., `.skeptics/`, `migrations/`, `Dockerfile`, `auth/`) match case-insensitively against extracted paths.
    - Word/phrase signals match case-insensitively with word boundaries (`\b...\b`, preventing `"auth"` matching `"author"` or `"api"` matching `"rapid"`).
  - **3-Tier Priority Selection (hard-capped at `maxReviewers`, default `6`):**
    1. **Tier 1 — High-priority security triggers:** If any extracted path touches `.skeptics/` or `skeptics.yaml`, promote `security-abuse` and `ruleset-compliance` into Tier 1 (cannot be crowded out by repo-local signal stuffing).
    2. **Tier 2 — Core baseline (sized to leave room for Specialists under cap `6`):**
       - `spec` target: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist` (3 Core), adding `ruleset-compliance` if `RoleRules` was staged or scope ≥ `standard` (up to 4 Core, leaving 2–3 Specialist slots).
       - `code` target in `car`: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity` (4 Core, leaving 2 Specialist slots under cap `6`), adding `ruleset-compliance` if `RoleRules` was staged (or via Tier 1 on `.skeptics/` changes).
       - `code` target in `bar`: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist` (3 Core; `test-integrity` excluded in BAR).
    3. **Tier 3 — Matched Specialists & Repo-Local Charters (`score > 0`):** Ranked by `(matchedSignalCount desc, isRepoCustom desc [tie-breaker only], canonicalCatalogOrder asc)`.
    - Always enforces `len(Selected) <= maxReviewers` as a hard invariant (truncating cleanly in tier + priority order if `maxReviewers` is very small, e.g., `1` or `2`).
    - When explicit `--charters` is passed to `skeptics estimate`, reports `Reason: "explicit --charters override"` for selected charters and lists remaining compatible charters under `Skipped`.

### Two-Phase Config & Mode Resolution Across All 4 Callers (`internal/cli/bootstrap.go`)
- **`probe` (`policyNever`):** Resolves `"auto"` → `"bar"`; NEVER loads repo-local `skeptics.yaml` or `.skeptics/charters/`.
- **`stage` (`policyCAROnly`, no Estimator):** Resolves `"auto"` → `"car"` (preserving 100% of M1 `stage` behavior & tests).
- **`review` & `estimate` (`policyCAROnly`, with Estimator):**
  1. Phase 1 loads trusted layers only. If `trustedCfg.DefaultMode == "auto"`, runs `estimator.ClassifyInputs(targets, diffSpec)` to compute `autoMode` (`bar` or `car`).
  2. `allowRepoConfig = (resolvedTrustedMode == "car")`. If `"bar"`, Phase 2 is skipped completely.
  3. If `allowRepoConfig == true`, Phase 2 runs `config.Load` with `CLI.Mode` **empty whenever CLI passed `""` or `"auto"`** (so Layer 3 repo-local `default_mode: bar` can downgrade an auto-estimated CAR run to BAR, whereas an explicit `--mode car` overrides Layer 3). After Phase 2, if `cfg.DefaultMode == "auto"`, substitute `autoMode` (`"car"`).
  4. Repo-local `.skeptics/charters/` is loaded ONLY when `allowRepoConfig && effectiveMode == evidence.ModeCAR` (suppressed on CAR→BAR repo downgrade, just like repo `rules`).

### Repo-Local Charter Trust Boundary (`internal/charter`)
- Only invoked when `allowRepoConfig && effectiveMode == evidence.ModeCAR` (never in BAR or `probe`).
- Note on CAR trust model: CAR intentionally trusts the repo enough for allowlisted `skeptics.yaml` and additive custom charters (which contribute to their own Stage 2/3 prompts); built-in Core/Specialist charters and high-priority `.skeptics/` security triggers remain protected from override or crowding out.
- Hardening via `internal/safeyaml`:
  - Opens `<repoRoot>/.skeptics/charters` via `os.OpenRoot(repoRoot)`, verifying `.skeptics` and `.skeptics/charters` are real directories contained inside `repoRoot` (`EvalSymlinks` + `filepath.Rel`, catching Windows NTFS junctions). Missing `.skeptics` or `.skeptics/charters` returns `(nil, nil)`.
  - Uses bounded `dirFile.ReadDir(maxEntries + 1)` (`maxEntries = 32`, max `20` `.yaml` files) to prevent directory-listing DoS; rejects any subdirectory, symlink, or non-regular entry with `secerr.ErrTrustBoundary`; skips non-`.yaml` regular files (e.g., `README.md`).
  - Per `.yaml` file: 64 KiB cap, regular-file & `EvalSymlinks` containment check, single-doc + `yaml.Node` `hasAliasNode` alias-bomb rejection, strict `KnownFields(true)` decode, and `Charter.Validate()` — mapping **every** failure in `.skeptics/charters/` to **`secerr.ErrTrustBoundary` (exit `3`)**.
  - **Additive-only & anti-escalation invariants (all `secerr.ErrTrustBoundary`):**
    - Rejects any `id` matching a built-in charter ID, duplicating another repo charter ID, or using reserved `"adjudicator"`.
    - Rejects `group: core` in repo-local charters (must be `group: specialist`).
  - Sorts loaded repo charters deterministically by `ID` ascending.
- Runtime 24 KiB prompt-budget guard (`review.ValidateCharterPromptBudget`) validates selected charters (including repo-local charters) against `provider.MaxClaudeFlagBytes` before Stage 2 runs (and during `skeptics estimate`), failing with `secerr.ErrValidation`.

## 7. Agent Post-Brainstorm Decisions
- **Shared `internal/safeyaml` leaf package:** Extracts the confined-file + alias-bomb YAML reader shared by `internal/config` and `internal/charter` instead of duplicating ~70 lines of security-critical code.
- **Wire `providerFlags` into `skeptics estimate` (zero LLM calls):** Enables `skeptics estimate` to resolve `--access auto` accurately (`read-only` vs. `inline`) and enforce `--access read-only` provider-capability validation identically to `skeptics review`.
- **`--charters` vs. `--max-reviewers`:** Explicit `--charters` runs the exact deduplicated list (bypassing default cap `6`), while explicitly passing *both* `--charters` and `--max-reviewers` with `len(dedupedCharters) > maxReviewers` fails closed (`secerr.ErrValidation`).
- **`DefaultConfig().DefaultMode` = `"auto"` with per-caller fallback (`probe`→`bar`, `stage`→`car`, `review`/`estimate`→Estimator):** Enables auto-routing out of the box while preserving 100% M1/M2 compatibility for `probe` and `stage`.
- **`.skeptics/` Tier 1 security priority & Core baseline sizing:** Promotes `security-abuse` and `ruleset-compliance` into Tier 1 when `.skeptics/` or `skeptics.yaml` is touched (preventing signal-stuffing DoS), and keeps default CAR Core baseline at 4 (adding `ruleset-compliance` when rules are staged or `.skeptics/` is touched) so Specialists have room under default cap `6`.
- **Additive `estimate` field in `schema_version: 1` JSON artifact:** Preserves backward compatibility with M2 JSON consumers.

## 8. Scope / Out of Scope
- **In scope (M3):**
  - `internal/safeyaml` shared trust-boundary YAML reader.
  - Full 12 built-in YAML charters (5 Core + 7 Specialist) embedded in `internal/charter/builtin/` + canonical `CompatibleWith`.
  - Hardened CAR-only, additive-only repo-local charter loader (`.skeptics/charters/*.yaml`).
  - Pure deterministic `internal/estimator` (pre-stage `ClassifyInputs` + post-stage `Estimate` with diff-header path extraction, word-boundary/path signal matching, scope tiers, and 3-tier capped panel selection).
  - `config.MaxReviewers` (default `6`, `*int` in trusted YAML) & `ValidateMode` `"auto"` + `validateRepoMode` (`ErrTrustBoundary`).
  - `review.AccessPolicy` (`auto|inline|read-only`), runtime `ValidateCharterPromptBudget`, and normalized `*EstimateSummary`.
  - CLI overrides (`--mode auto|bar|car`, `--max-reviewers`, `--access`, `--charters`) and `skeptics estimate` (text + `--json`), plus decoupled `defaultReviewMockConfig` for `--profile ci`.
- **Out of scope (deferred to M4–M6):**
  - `gemini` / generic CLI adapters, per-role `Profile.Roles` routing, user-facing concurrency caps, subscription rate-limit retry/backoff (M4).
  - Docker packaging & container isolation tests (M5).
  - MCP server mode (M6).
  - LLM-based Estimator or external `--charters-dir` overrides.

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Strictly acyclic package graph verified by Go compiler + `go vet ./...`.
  - All 12 embedded charters parse under `KnownFields(true)`, all 7 Specialists have non-empty high-precision `activation_signals`, and every charter passes `review.ValidateCharterPromptBudget` (< `provider.MaxClaudeFlagBytes`).
  - Runtime `ValidateCharterPromptBudget` rejects oversized repo-local charters (> 24 KiB prompt+schema) before Stage 2 and in `skeptics estimate`.
  - Trust-boundary guards (`secerr.ErrTrustBoundary`, exit `3`): `.skeptics` or `.skeptics/charters` symlink/junction escape, leaf `.yaml` symlink escape, >64 KiB file, alias bomb, multi-doc YAML, unknown field, >32 dir entries / >20 `.yaml` files, subdirectory inside `.skeptics/charters`, `group: core` in repo charter, reserved `"adjudicator"` ID, built-in/duplicate ID collision, and repo-local `skeptics.yaml` setting `default_mode: auto` or `max_reviewers`.
  - Pre-Phase-2 isolation guard: empty targets+diff fails upfront (`ErrValidation`) before Phase 2; BAR-classified `--mode auto` never reads `skeptics.yaml` or `.skeptics/charters/`; CAR→BAR repo downgrade suppresses `.skeptics/charters/`.
  - Access-policy guards (validated upfront before staging AND inside `review.Run`): `--access read-only` + BAR → `ErrIsolation` (`3`); `--access read-only` + `!SupportsReadOnlyTools` → `ErrValidation` (`2`); `--access inline` in CAR forces `ToolPolicyNone` + fresh `InlinePack(0)`; `AccessPolicy == ""` defaults to `AccessAuto`.
- **Tests:**
  - `internal/safeyaml`: confined read, symlink/junction escape, >64 KiB cap, multi-doc & `yaml.AliasNode` rejection.
  - `internal/config`: `default_mode: auto`, `max_reviewers` default `6` + explicit `max_reviewers: 0` rejection (`*int`) + CLI override, repo-local `skeptics.yaml` rejecting `max_reviewers` and `default_mode: auto` with `ErrTrustBoundary`.
  - `internal/charter`: all 12 built-ins load in canonical order; canonical `CompatibleWith` 4×3 truth table; `LoadRepoCharters` positive + missing dir + full adversarial attack matrix (including symlinked `.skeptics/` dir, NTFS junction on Windows, `group: core`, `"adjudicator"`, built-in collision, >32 entries, alias bomb, deterministic ID sorting).
  - `internal/estimator`: `ClassifyInputs` matrix (spec `.md`, code `.go`, `--diff`, whitespace `--diff`, empty inputs → `ErrValidation`, symlinked `.md`→`.go`, nonexistent target, extensionless `README` vs `Makefile`, uppercase `.MD`/`.GO`); `Estimate` matrix (small/standard/large thresholds, `RoleRules` excluded from specialist signal scanning, `--diff` patch-header path extraction, word-boundary non-false-positive check, `.skeptics/` Tier 1 security priority beating repo-local signal stuffing, hard cap `maxReviewers`, determinism).
  - `internal/review`: `AccessPolicy` matrix (`""`, `auto`, `inline`, `read-only`, invalid), runtime `ValidateCharterPromptBudget` rejecting oversized repo charter, 24 KiB test across all 12 built-ins, `NormalizeResult` normalizing `*EstimateSummary` slices.
  - `internal/report`: Markdown & JSON rendering with and without `EstimateSummary` (non-nil `[]` slices).
  - `internal/cli`: `skeptics estimate` (text + `--json`, `--profile`/`--provider` access resolution, BAR auto-detection ignoring malicious repo config & `.skeptics/charters/`, CAR loading valid `.skeptics/charters/`, `--charters` override output), `skeptics review` with `--mode auto` + `--profile ci` dynamic mock, `--max-reviewers`, `--access inline`/`read-only` upfront rejection before staging, deduplicated `--charters` vs `--max-reviewers` conflict, `probe` and `stage` non-regression.
  - **Smoke tests:**
    - Offline: `skeptics estimate` on a small focused spec fixture (auto → BAR/`spec`, 3–4 reviewers), on `docs/prd.md` (auto → BAR/`spec`, up to cap `6`), and on `--diff HEAD~1..HEAD` (auto → CAR/`code`, up to cap `6`), plus `skeptics review --profile ci --mode auto`.
    - Live-provider smoke (local DoD): `skeptics review --profile daytime --mode auto` on a real spec or diff confirming Estimator-selected Specialist charters run end-to-end cleanly.

## 10. Definition of Done

M3 is done when a user can point `skeptics estimate` or `skeptics review` at any spec or code change without manually picking mode or charters, get a fast, explainable, right-sized panel from the full 12-charter catalog (plus safe repo-local custom charters in CAR), and override mode, panel size, or tool access cleanly:

### User-Facing Outcomes (Must Be Observable & Verified)
- [ ] **Instant Estimator preview (`skeptics estimate`):** Running `skeptics estimate` on a small focused spec selects `bar` / `spec` and a 3–4 reviewer panel; running it on `docs/prd.md` selects `bar` / `spec` with matched Specialists capped at `6`; running it on `--diff HEAD~1..HEAD` selects `car` / `code` with patch-extracted risk signals and a panel capped at `6` — all with zero LLM calls, accurate resolved access policy, and valid `--json` output.
- [ ] **All 12 built-in charters work end-to-end:** All 5 Core + 7 Specialist charters load cleanly, pass the 24 KiB `MaxClaudeFlagBytes` prompt+schema budget guard, and can be dynamically routed by the Estimator or explicitly selected via `--charters`.
- [ ] **Safe repo-local custom charters (`.skeptics/charters/`):** In CAR mode, a valid project-specific charter (e.g., `determinism.yaml`) is discovered, scored by the Estimator, and runnable in `skeptics review`; in BAR mode (and CAR→BAR repo downgrade), `.skeptics/charters/` is completely ignored; any attempt to override a built-in ID, escalate to `group: core`, escape via symlink/junction, or use alias bombs/oversized files/directory DoS fails closed with exit code `3`.
- [ ] **Mode, panel-size & access overrides work reliably:** `--mode auto|bar|car`, `--max-reviewers <n>`, `--charters`, and `--access auto|inline|read-only` all behave deterministically and validate upfront before staging (`--access read-only` in BAR exits `3`; on non-tool provider exits `2`; `--access inline` in CAR forces `ToolPolicyNone`).
- [ ] **Estimator transparency in reports:** `skeptics review` surfaces the Estimator's mode, target kind, scope tier, and triggered risk signals in `stderr`, Stage 5 Markdown Run Metadata, and `--json-out` (`schema_version: 1`).
- [ ] **Live-provider smoke check passed:** `skeptics review --mode auto` is smoke-tested locally against a real configured provider (`claude` and/or `ollama`) with dynamically routed Specialist charters, verifying prompts/schemas compile and produce a coherent 3-tier Markdown report.

### Engineering & Release Gates
- [ ] All planned stages implemented and reviewed with zero weakened tests or guards.
- [ ] `go vet ./...`, `go test -count=1 ./...` (and `-race` in CI), and cross-platform Linux build check pass cleanly.
- [ ] `context.md` created/updated in every touched package (`internal/safeyaml`, `internal/config`, `internal/charter`, `internal/estimator`, `internal/review`, `internal/report`, `internal/cli`).
- [ ] GitHub CI green on `ubuntu-latest` and `windows-latest`, and Issue `#4` updated/closed.
