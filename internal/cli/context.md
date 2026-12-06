# `internal/cli` Context

## Purpose
Implements the `skeptics` CLI subcommands (`review`, `stage`, `probe`, `version`), shared flag/bootstrap orchestration, trust-boundary config loading, N-scaling CI mock review fixtures, and deterministic stdout/stderr output formatting. Deliberately does not own low-level staging, YAML parsing, review orchestration, report rendering, or provider transport logic.

## Key Files & Entry Points
- `root.go`: `Run(ctx, args, stdout, stderr) error`, injectable `Runner` (`ProviderFactory`, `LoadOptionsHook`, `OnWorkspace`), subcommand dispatch (`review`, `stage`, `probe`, `version`), `stringSliceFlag`, and `TranslateSignalError`.
- `bootstrap.go`: Shared CLI bootstrap helpers reused across `stage`, `probe`, and `review` — `stageFlags` (`register`, `validate`, `stageWorkspace`), `providerFlags` (`register`, `validate`), `loadTwoPhaseConfig` (explicit `allowRepoConfigPolicy`: `policyNever` vs. `policyCAROnly`), and `resolveProviderConfig` (reading defaults from `config.DefaultConfig().Profiles[...]`).
- `review.go`: `skeptics review` subcommand, `charterListFlag` (comma-splitting/repeatable with empty-token rejection), upfront output-path validation & collision detection (`validateOutputPath`), Stage 1–5 wiring, `--json-out` / `--out` / `stdout` write order, and `--fail-on` threshold evaluation.
- `review_mock.go`: Stateless, concurrency-safe N-scaling `defaultReviewMockConfig(selectedCharters)` matching `Stage2Schema`/`Stage3Schema`/`Stage4Schema` bytes for `--profile ci` / `--provider mock`.
- `stage.go`: `skeptics stage` subcommand delegating to `bootstrap.go` and formatting the staged manifest.
- `probe.go`: `skeptics probe` subcommand delegating config/provider resolution to `bootstrap.go`, with BAR empty read-only workspace isolation, CAR synthetic nonce staging (`probe_token.txt`), capability-driven delivery (`SupportsReadOnlyTools`), JSON Schema validation, and exact nonce equality assertion.
- `cli_test.go` & `review_test.go`: Unit and end-to-end tests covering `review`, `stage`, `probe`, `version`, trust boundaries, output-path collision/validation guards, `--provider` non-mutation, `--fail-on` exit-code ordering, and signal-interruption cleanup.

## Invariants & Guards
- **Trust boundary:** `stage` and `review` use `policyCAROnly` (`AllowRepoConfig` derived strictly from trusted layers: `true` ONLY in `car` mode; `false` in `bar` mode). `probe` uses `policyNever` (`AllowRepoConfig: false`). Relative `cfg.Rules` are resolved against `effectiveRepoRoot` ONLY when `allowRepoConfig && effectiveMode == evidence.ModeCAR` (never after a CAR→BAR repo downgrade).
- **Non-mutating `--provider`:** When `--provider` is explicitly specified, `Model` and `Timeout` are omitted from `config.CLIOverrides` so `config.Load` never mutates `cfg.Profiles[cfg.DefaultProfile]`; `--provider ollama` still requires `--model`.
- **Upfront validation (exit `2`):** Rejects mutual exclusions (`--task`/`--task-file`, `--profile`/`--provider`), `--timeout <= 0`, `--max-inline-bytes <= 0`, explicit empty/whitespace `--out`/`--json-out`/`--fail-on`, unknown/empty/incompatible `--charters`, existing directory output targets, missing/non-directory parent paths, and `--out == --json-out` collisions (direct, Windows case-insensitive, and symlinked file/parent via `filepath.EvalSymlinks`).
- **Stdout purity & write ordering:** `review` writes ONLY the Markdown report to `stdout` (all diagnostics and `--keep-stage` paths go strictly to `stderr`). `--json-out` is written before `--out`/`stdout` so JSON I/O failures leave zero partial `stdout` and exit `1` (never `4`). `report.CheckFailOn` runs strictly after all outputs succeed.
- **Workspace isolation & cleanup:** All subcommands `defer` workspace cleanup (unless `--keep-stage` is set on `stage`/`review`).

## Dependencies & Shared Helpers
- `internal/config`: 6-layer config loading, `DefaultConfig`, `ValidateModel`, `ResolveProfile`.
- `internal/evidence`: `Stage`, `StagedWorkspace.InlinePack`, `StagedWorkspace.Close`.
- `internal/provider`: `New`, `Provider`, `Capabilities`, `ValidateJSON`, `MockProvider`.
- `internal/charter`: `LoadBuiltins`, `Select`.
- `internal/review`: `Run`, `Stage2Schema`, `Stage3Schema`, `Stage4Schema`.
- `internal/report`: `RenderMarkdown`, `RenderJSON`, `ParseFailOn`, `CheckFailOn`, `SchemaVersion`.
- `internal/secerr`: `ErrValidation`, `ErrFindingsThreshold`, `ErrInterrupted`, `ExitCode`.

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/cli/...`.
- Tests use `Runner.LoadOptionsHook` (disabling host user config and ambient env) and `Runner.ProviderFactory` for deterministic offline execution.
