# `internal/cli` Context

## Purpose
Implements the `skeptics` CLI subcommands (`review`, `estimate`, `stage`, `probe`, `version`), shared flag/bootstrap orchestration, 4-caller trust-boundary config & mode resolution, unified Estimator/panel setup (`prepareReviewPanel`), decoupled N-scaling CI mock review fixtures, and deterministic stdout/stderr output formatting. Deliberately does not own low-level staging, YAML parsing, Estimator heuristics, review orchestration, report rendering, or provider transport logic.

## Key Files & Entry Points
- `root.go`: `Run(ctx, args, stdout, stderr) error`, injectable `Runner` (`ProviderFactory`, `LoadOptionsHook`, `OnWorkspace`), subcommand dispatch (`review`, `estimate`, `stage`, `probe`, `version`), `stringSliceFlag`, and `TranslateSignalError`.
- `bootstrap.go`: Shared CLI bootstrap helpers reused across `stage`, `probe`, `review`, and `estimate` — `stageFlags` (`register`, `validate`, `stageWorkspace`), `providerFlags` (`register`, `validate`), `panelFlags` (`--charters`, `--max-reviewers`, `--access`), `charterListFlag`, `loadTwoPhaseConfig` (explicit `allowRepoConfigPolicy`: `policyNever` vs. `policyCAROnly`, and `modeFallbackPolicy`: `fallbackBAR` for `probe`, `fallbackCAR` for `stage`, `fallbackEstimate` for `review`/`estimate`), `resolveProviderConfig`, `prepareReviewPanel`, and `toEstimateSummary`.
- `estimate.go`: `skeptics estimate` subcommand reusing `prepareReviewPanel`, emitting structured text or `--json` (`EstimateJSON`) with resolved mode, target kind, access policy, scope tier & metrics, matched signals, loaded repo charters, and selected/skipped reviewers — with zero LLM calls and automatic workspace cleanup.
- `review.go`: `skeptics review` subcommand reusing `panelFlags` and `prepareReviewPanel`, upfront output-path validation & collision detection (`validateOutputPath`), Stage 1–5 wiring (passing `AccessPolicy` and `*review.EstimateSummary`), `--json-out` / `--out` / `stdout` write order, and `--fail-on` threshold evaluation.
- `review_mock.go`: Stateless, concurrency-safe N-scaling `defaultReviewMockConfig(selectedCharters func() []string)` reading dynamically selected charter IDs at Stage 4 runtime so the mock provider can be constructed upfront before staging/estimation.
- `stage.go`: `skeptics stage` subcommand delegating to `bootstrap.go` (`policyCAROnly`, `fallbackCAR`) and formatting the staged manifest.
- `probe.go`: `skeptics probe` subcommand delegating config/provider resolution to `bootstrap.go` (`policyNever`, `fallbackBAR`), with BAR empty read-only workspace isolation, CAR synthetic nonce staging (`probe_token.txt`), capability-driven delivery (`SupportsReadOnlyTools`), JSON Schema validation, and exact nonce equality assertion.
- `cli_test.go`, `estimate_test.go` & `review_test.go`: Unit and end-to-end tests covering `review`, `estimate`, `stage`, `probe`, `version`, 4-caller mode resolution & Layer 6 vs. Layer 3 precedence, CAR-only repo charters, `--access`/`--max-reviewers`/`--charters` upfront validation (asserting zero workspace staged), output-path collision/validation guards, `--provider` non-mutation, `--fail-on` exit-code ordering, and signal-interruption cleanup.

## Invariants & Guards
- **4-caller trust boundary & mode resolution:**
  - `probe` uses `policyNever` + `fallbackBAR` (`AllowRepoConfig: false`).
  - `stage` uses `policyCAROnly` + `fallbackCAR` (`AllowRepoConfig: true` only when trusted layers resolve to `car`).
  - `review` and `estimate` use `policyCAROnly` + `fallbackEstimate`: `estimator.ClassifyInputs` ALWAYS runs upfront (rejecting empty targets+diff with exit `2` before staging). Phase 2 never clears `CLI.Mode` when `--mode auto` is passed (so Layer 6 `--mode auto` beats Layer 2/4 `default_mode: bar`), while honoring `cfg.RepoDowngradedToBAR` when neither CLI nor Layer 4 explicitly pinned `car`.
  - Repo-local `.skeptics/charters/*.yaml` and relative `cfg.Rules` are loaded/resolved ONLY when `allowRepoConfig && effectiveMode == evidence.ModeCAR` (suppressed in BAR and after a CAR→BAR repo downgrade).
- **Upfront validation before staging (zero workspace staged on failure):** `prepareReviewPanel` validates `--max-reviewers <= 0`, empty/invalid `--access`, `review.ResolveToolPolicy` (exit `3` for `read-only` in BAR; exit `2` for `read-only` on non-tool providers), repo charter trust boundaries (exit `3`), 24 KiB `review.ValidateCharterPromptBudget` for all loaded repo charters (exit `2`), and explicit `--charters` validity & deduplicated `--max-reviewers` conflict (exit `2`) strictly before `sf.stageWorkspace`.
- **Non-mutating `--provider`:** When `--provider` is explicitly specified, `Model` and `Timeout` are omitted from `config.CLIOverrides` so `config.Load` never mutates `cfg.Profiles[cfg.DefaultProfile]`; `--provider ollama` still requires `--model`.
- **Stdout purity & write ordering:** `review` writes ONLY Markdown to `stdout`, and `estimate` writes ONLY the estimate text or JSON to `stdout` (all diagnostics and `--keep-stage` paths go strictly to `stderr`). `--json-out` is written before `--out`/`stdout` so JSON I/O failures leave zero partial `stdout` and exit `1` (never `4`). `report.CheckFailOn` runs strictly after all outputs succeed.
- **Workspace isolation & cleanup:** All subcommands `defer` workspace cleanup (unless `--keep-stage` is set on `stage`/`review`/`estimate`).

## Dependencies & Shared Helpers
- `internal/config`: 6-layer config loading, `DefaultConfig`, `ValidateModel`, `ResolveProfile`, `RepoDowngradedToBAR`.
- `internal/evidence`: `Stage`, `StagedWorkspace.InlinePack`, `StagedWorkspace.Close`.
- `internal/provider`: `New`, `Provider`, `Capabilities`, `ValidateJSON`, `MockProvider`.
- `internal/charter`: `LoadBuiltins`, `LoadRepoCharters`, `SelectForTarget`.
- `internal/estimator`: `ClassifyInputs`, `Estimate`.
- `internal/review`: `Run`, `ParseAccessPolicy`, `ResolveToolPolicy`, `ValidateCharterPromptBudget`, `Stage2Schema`, `Stage3Schema`, `Stage4Schema`.
- `internal/report`: `RenderMarkdown`, `RenderJSON`, `ParseFailOn`, `CheckFailOn`, `SchemaVersion`.
- `internal/secerr`: `ErrValidation`, `ErrIsolation`, `ErrTrustBoundary`, `ErrFindingsThreshold`, `ErrInterrupted`, `ExitCode`.

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/cli/...`.
- Tests use `Runner.LoadOptionsHook` (disabling host user config and ambient env) and `Runner.ProviderFactory` for deterministic offline execution.
