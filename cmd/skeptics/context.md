# `cmd/skeptics` Context

## Purpose
CLI binary entrypoint for Council of Skeptics. Owns OS signal handling (`SIGINT`/`SIGTERM`), top-level error reporting, and deterministic exit-code mapping; deliberately delegates all flag parsing, config loading, staging, and provider execution to `internal/cli`.

## Key Files & Entry Points
- `main.go`: `main()` calls `os.Exit(run())`; `run()` wires `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`, invokes `cli.Run`, translates signal cancellation to `secerr.ErrInterrupted`, prints errors to `stderr`, and returns `secerr.ExitCode(err)`.

## Invariants & Guards
- `os.Exit(run())` MUST remain outside `run()` so all `defer` cleanups (including `ws.Close()` on staged read-only workspaces) execute cleanly on normal exit, errors, and `SIGINT`/`SIGTERM`.
- Signal cancellation is translated exclusively via `cli.TranslateSignalError(sigCtx, err)` → `secerr.ErrInterrupted` → exit code `130` (raw `context.Canceled` never maps to `130`).

## Dependencies & Shared Helpers
- `internal/cli`: subcommand dispatch (`Run`) and signal-error translation (`TranslateSignalError`).
- `internal/secerr`: deterministic `ExitCode(err)` mapping (`0`, `1`, `2`, `3`, `130`).

## Testing Notes
- Build verification: `go build ./cmd/skeptics`.
- End-to-end CLI behavior, signal-to-130 translation, and workspace cleanup are tested in `internal/cli/cli_test.go`.
