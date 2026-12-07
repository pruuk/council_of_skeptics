# `cmd/skeptics` Context

## Purpose
This is the main binary entrypoint for Council of Skeptics. It handles OS signals (`SIGINT` / `SIGTERM`), protects `stdout` during `skeptics mcp` stdio mode, prints top-level errors to `stderr`, and maps errors to exit codes. All command parsing and business logic live in `internal/cli` and `internal/service`.

## Key Files & Entry Points
- `main.go`:
  - `main()` calls `os.Exit(run())`.
  - `run()` listens for `SIGINT`/`SIGTERM`, protects `stdout` when running `skeptics mcp`, calls `cli.Run`, translates signal cancellation via `cli.TranslateSignalError`, prints errors to `stderr`, and returns `secerr.ExitCode(err)`.

## Invariants & Guards
- **Cleanup before exit:** `os.Exit(run())` stays outside `run()` so every `defer` cleanup (including removing temporary staged workspaces) always runs on normal exit, errors, or `Ctrl+C`.
- **MCP stdout safety:** When `os.Args[1] == "mcp"`, `run()` captures the real `os.Stdout` for the MCP JSON-RPC stream and redirects `os.Stdout = os.Stderr` (restored via `defer`) so stray prints can never corrupt MCP framing.
- **Exit codes:** `0` (success), `1` (runtime/provider error), `2` (invalid input), `3` (security/trust-boundary/isolation error), `4` (`--fail-on` severity threshold met), `130` (OS signal interrupt). Raw `context.Canceled` never maps to `130`.

## Dependencies
- `internal/cli`: subcommand dispatch (`Run`) and signal translation (`TranslateSignalError`).
- `internal/secerr`: exit-code mapping (`ExitCode`).

## Testing Notes
- Build check: `go build ./cmd/skeptics`.
- End-to-end CLI, MCP stdout protection, signal exit-130, and cleanup behavior are tested in `internal/cli/cli_test.go` and `internal/cli/mcp_test.go`.
