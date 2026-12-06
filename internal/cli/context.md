# `internal/cli` Context

## Purpose
Implements the `skeptics` CLI subcommands (`stage`, `probe`, `version`), repeatable flag parsing, trust-boundary config loading orchestration, and deterministic stdout/stderr output formatting. Deliberately does not own low-level staging, YAML parsing, or provider transport logic.

## Key Files & Entry Points
- `root.go`: `Run(ctx, args, stdout, stderr) error`, injectable `Runner` (`ProviderFactory`, `LoadOptionsHook`, `OnWorkspace`), subcommand dispatch (`stage`, `probe`, `version`), `stringSliceFlag`, and `TranslateSignalError`.
- `stage.go`: `skeptics stage` flag parsing, two-phase trusted-then-repo config loading, `evidence.Stage` invocation, `defer ws.Close()` (unless `--keep-stage`), and deterministic manifest formatting.
- `probe.go`: `skeptics probe` flag parsing, BAR empty read-only workspace isolation, CAR synthetic nonce staging (`probe_token.txt`), capability-driven delivery (`SupportsReadOnlyTools`), JSON Schema validation, and exact nonce equality assertion.
- `cli_test.go`: Unit tests covering `stage`, `probe`, `version`, trust boundaries, mutual exclusions, wrong-nonce rejection, and signal-interruption cleanup.

## Invariants & Guards
- **Trust boundary:** `stage` derives `AllowRepoConfig` strictly from trusted config layers (`true` ONLY in `car` mode; `false` in `bar` mode). `probe` NEVER loads repo-local `skeptics.yaml` (`AllowRepoConfig: false`).
- **Mutual exclusions:** `--task`/`--task-file` (`stage`) and `--profile`/`--provider` (`probe`) fail closed with `secerr.ErrValidation` (exit `2`).
- **Capability-driven CAR probe:** Delivery selects `ToolPolicyReadOnly` vs. `ws.InlinePack` + `ToolPolicyNone` purely via `prov.Capabilities().SupportsReadOnlyTools` (never branches on `prov.Name()`).
- **Explicit nonce verification:** CAR probe validates both `probeCARSchema` (via `provider.ValidateJSON`) and exact `returnedToken == expectedNonce` equality.
- **Workspace isolation & cleanup:** BAR probe creates an empty read-only temp dir so CLI providers never inherit the host CWD; both `stage` (unless `--keep-stage`) and `probe` always `defer` workspace cleanup.

## Dependencies & Shared Helpers
- `internal/config`: 6-layer config loading, `ValidateModel`, `ResolveProfile`.
- `internal/evidence`: `Stage`, `StagedWorkspace.InlinePack`, `StagedWorkspace.Close`.
- `internal/provider`: `New`, `Provider`, `Capabilities`, `ValidateJSON`, `MockProvider`.
- `internal/secerr`: `ErrValidation`, `ErrInterrupted`, `ExitCode`.

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/cli/...`.
- Tests use `Runner.LoadOptionsHook` (disabling host user config and ambient env) and `Runner.ProviderFactory` for deterministic offline execution.
