# `internal/cli` Context

## Purpose
Implements the thin `skeptics` CLI transport layer (`review`, `estimate`, `stage`, `probe`, `mcp`, `version`): flag parsing, CLI-only guards (`--out`, `--json-out`, `--fail-on`, explicit empty `--mode` on `probe`), delegation to `internal/service.Service` and `internal/mcpserver.Serve`, and deterministic `stdout`/`stderr` formatting. All shared config loading, staging, Estimator panel setup, review orchestration, probing, and CI mock fixtures live in `internal/service`.

## Key Files & Entry Points
- `root.go`: `Run(ctx, args, stdout, stderr) error`, injectable `Runner` (`Stdin`, `ProviderFactory`, `LoadOptionsHook`, concurrency-safe `OnWorkspace`, unexported `svcOverride` test hook), `r.service() cliService`, subcommand dispatch (`review`, `estimate`, `stage`, `probe`, `mcp`, `version`), `formatVersion` / `readBuildInfo` (embedding `vcs.revision` 7-char SHA + `-dirty` when modified), `stringSliceFlag`, and `TranslateSignalError`.
- `bootstrap.go`: CLI flag structs and flag-level validation (`charterListFlag`, `panelFlags` including `--kind auto|code|spec|copy` validated via `estimator.ParseKindOverride`, `--lite` low-token mode flag, and `--section-bytes` validated via `evidence.ValidateSectionMaxBytes`, `stageFlags` including repeatable `--focus` for CAR Tier 1 prioritization and repeatable `--exclude-glob` validated via `evidence.ValidateExcludeGlobs`, `providerFlags`, including per-provider-call `--timeout` help documenting scope-scaled defaults).
- `review.go`: `skeptics review` subcommand — parses CLI flags (including `--kind`, `--lite`, `--section-bytes`, repeatable `--focus`, and repeatable `--exclude-glob`), validates `--out`/`--json-out`/`--fail-on` upfront (`validateOutputPath`), delegates to `r.service().Review`, writes `--json-out` before `--out`/`stdout`, and evaluates `report.CheckFailOn` last.
- `estimate.go`: `skeptics estimate` subcommand — re-exports `EstimateJSON`, `EstimateMetricsJSON`, `EstimateSelectionJSON`, and `SectionedEstimateJSON` as type aliases of `internal/service`, forwards `--kind`, `--lite`, `--section-bytes`, repeatable `--focus`, and repeatable `--exclude-glob`, delegates to `r.service().Estimate`, and formats `--json` or text output (including `Lite Mode: true (Stage 3 skipped)`, `Role Models:` when present, `Timeout:`, `Warnings:`, `Signal Contexts:`, and compact `Sectioned Copy Plan:` breakdown when present) to `stdout`.
- `probe.go`: `skeptics probe` subcommand — parses flags, rejects explicit `--mode ""` / invalid modes, delegates to `r.service().Probe`, and writes human-readable probe output to `stdout`.
- `stage.go`: `skeptics stage` subcommand — parses flags (including repeatable `--focus` and repeatable `--exclude-glob`), delegates to `r.service().Stage`, and writes the staged manifest summary (including `Warnings` when present) to `stdout`.
- `mcp.go`: `skeptics mcp` subcommand — parses `--config`, repeatable `--root` (`stringSliceFlag`), `--max-concurrent-reviews` (rejecting negative values and positional args with `secerr.ErrValidation`), and `--save-reports` (default `true`, wired to `mcpserver.Config.SaveReports`), falls back `Runner.Stdin` to `os.Stdin`, wraps `stderr` in `service.NewSyncWriter`, and delegates to `mcpserver.Serve`.
- `cli_test.go`, `estimate_test.go`, `review_test.go` & `mcp_test.go`: End-to-end CLI tests covering `review`, `estimate`, `stage`, `probe`, `mcp` (flag validation + portable real-subprocess stdio smoke test for all 7 tools including async `start`/`get` and default `--save-reports` auto-save), `version`, output-path collision/ordering, `--fail-on` exit codes, mixed profiles, two-point `--access read-only`, and signal interruption cleanup.

## Invariants & Guards
- **Thin transport layer:** Business logic, 2-phase config resolution, provider construction, and shared validation live in `internal/service`; `internal/cli` only handles CLI flag parsing, CLI-specific output/exit-code guards, and `stdout` rendering.
- **Stdout purity & write ordering:** `review` writes ONLY Markdown to `stdout`, and `estimate` writes ONLY the estimate text or JSON to `stdout` (all diagnostics and `--keep-stage` paths go strictly to `stderr`). `--json-out` is written before `--out`/`stdout` so JSON I/O failures leave zero partial `stdout` and exit `1` (never `4`). `report.CheckFailOn` runs strictly after all outputs succeed.
- **Type compatibility:** `cli.EstimateJSON`, `cli.EstimateMetricsJSON`, and `cli.EstimateSelectionJSON` remain exported aliases of `internal/service` types.

## Dependencies & Shared Helpers
- `internal/service`: Shared stdout-free execution core (`Service`, `ReviewRequest`, `EstimateRequest`, `ProbeRequest`, `StageRequest`, `EstimateJSON`, `DefaultReviewMockConfig`, `ExtractProbeToken`, `NewSyncWriter`).
- `internal/mcpserver`: MCP stdio server (`Serve`, `Config`) consumed by `mcp.go`.
- `internal/config`, `internal/evidence`, `internal/provider`, `internal/report`, `internal/review`, `internal/secerr`.

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/cli/...`.
- Tests use `Runner.LoadOptionsHook` (disabling host user config and ambient env) and `Runner.ProviderFactory` for deterministic offline execution.
