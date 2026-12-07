# `internal/procutil` Context

## Purpose
Tiny leaf package providing fail-closed parsing and validation of optional Unix container UID/GID drop credentials (`SKEPTICS_REVIEWER_UID`, `SKEPTICS_REVIEWER_GID`, `SKEPTICS_REVIEWER_HOME`) shared by `internal/evidence` and `internal/provider` without creating circular dependencies or polluting `internal/secerr`.

## Key Files & Entry Points
- `credential.go`: `DefaultReviewerHome` (`"/home/skeptics-reviewer"`), `ReviewerCredential`, `ReviewerCredentialFromEnv()`, and injectable `LookupReviewerCredential(lookupEnv, geteuid)` so every platform branch is 100% unit-testable on Windows and Unix.
- `credential_unix.go` (`//go:build unix`): `platformGeteuid()` delegating to `os.Geteuid()`.
- `credential_other.go` (`//go:build !unix`): `platformGeteuid()` returning `-1`.
- `credential_test.go`: Unit tests covering disabled mode, valid default/custom HOME, `math.MaxInt32`, partial/empty UID/GID, `<= 0`, `> math.MaxInt32` (including `0xFFFFFFFF` / `4294967295`), non-numeric IDs, empty/whitespace/control-char/relative/`/root` HOME paths, non-root Unix `geteuid`, and non-Unix (`-1`) fail-closed behavior.

## Invariants & Guards
- **Strictly acyclic leaf:** Imports only `internal/secerr` and stdlib.
- **Fail-closed with `secerr.ErrIsolation` (exit `3`):**
  - Neither `SKEPTICS_REVIEWER_UID` nor `SKEPTICS_REVIEWER_GID` set → `{Enabled: false}, nil`.
  - Partial or empty UID/GID → `ErrIsolation`.
  - UID/GID must be base-10 integers in `[1, math.MaxInt32]` (blocking `0` and `0xFFFFFFFF` silent `lchown` no-op).
  - Explicit `SKEPTICS_REVIEWER_HOME` must be a non-empty, control-char-free absolute Unix path whose `path.Clean` is neither `/root` nor under `/root/`.
  - Requesting UID drop with `geteuid() < 0` (non-Unix) or `geteuid() != 0` (non-root Unix) fails closed with `ErrIsolation`.

## Testing Notes
- Run unit tests: `go test -count=1 -v ./internal/procutil`
- Verify Linux build-tagged file from Windows: `GOOS=linux GOARCH=amd64 go vet ./internal/procutil && GOOS=linux GOARCH=amd64 go test -c -o NUL ./internal/procutil`
