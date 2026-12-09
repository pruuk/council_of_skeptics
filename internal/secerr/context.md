# `secerr` Context

## Purpose
Owns the shared sentinel error taxonomy (`ErrValidation`, `ErrTrustBoundary`, `ErrIsolation`, `ErrInterrupted`, `ErrFindingsThreshold`), deterministic CLI exit-code mapping (`ExitCode`), and bounded/sanitized trust-boundary violation formatting (`FormatTrustBoundaryViolations`) across all internal packages. Deliberately does *not* own provider-specific operational errors (`ErrRateLimited`, `ErrAuth`, etc., which belong in `internal/provider`) or OS signal handling (which belongs in `cmd/skeptics`).

## Key Files & Entry Points
- `errors.go`: Sentinel error definitions, `ExitCode(err error) int`, and `FormatTrustBoundaryViolations(prefix string, violations []string, hint string) error`.
- `errors_test.go`: Unit tests covering bare/wrapped sentinels, raw `context.Canceled` non-130 mapping, strict multi-error precedence, sentinel distinctness, and `FormatTrustBoundaryViolations` (count caps, rune truncation, Unicode `Cc`/`Cf`/separator stripping, whitespace collapsing, and hint formatting).

## Invariants & Guards
- Strict exit-code precedence in `ExitCode`: `nil -> 0`, `ErrInterrupted -> 130`, `ErrTrustBoundary | ErrIsolation -> 3`, `ErrValidation -> 2`, `ErrFindingsThreshold -> 4`, any other non-nil error -> `1`.
- Raw `context.Canceled` must **never** map to `130`; only explicit `ErrInterrupted` (translated by the CLI signal handler) maps to `130`.
- `FormatTrustBoundaryViolations` always wraps `ErrTrustBoundary`, strips `unicode.IsControl`, `unicode.Is(unicode.Cf, r)`, and `U+2028`/`U+2029` while collapsing whitespace runs, truncates entries > 160 runes to `157` runes + `"..."`, and caps displayed entries at `10` (`; ... (+N more)`).
- Leaf package invariant: depends only on Go stdlib (`errors`, `fmt`, `strings`, `unicode`, `unicode/utf8`) with zero imports of other `internal/*` packages so the module dependency graph stays strictly acyclic.

## Dependencies & Shared Helpers
- Stdlib only (`errors`, `fmt`, `strings`, `unicode`, `unicode/utf8`; zero third-party dependencies).
- Reused by `internal/config`, `internal/evidence`, `internal/provider`, `internal/charter`, `internal/review`, `internal/report`, `internal/mcpserver`, `internal/cli`, and `cmd/skeptics`.

## Testing Notes
- Run `go vet ./internal/secerr` and `go test -race ./internal/secerr` (requires `CGO_ENABLED=1` and a 64-bit C compiler such as MinGW `gcc` on Windows; CI verifies `-race` on both `ubuntu-latest` and `windows-latest`).
