# `safeyaml` Context

## Purpose
Shared leaf helper providing fail-closed trust-boundary primitives for verifying confined directories, reading bounded regular files under a Go 1.25 `os.Root`, and decoding single-document alias-free YAML with `KnownFields(true)`. Reused by `internal/config` (repo-local `skeptics.yaml`) and `internal/charter` (repo-local `.skeptics/charters/*.yaml`).

## Key Files & Entry Points
- `safeyaml.go`: `DefaultMaxUntrustedBytes` (64 KiB), `VerifyConfinedDir(root, repoRoot, relDir)`, `ReadConfinedRegularFile(root, repoRoot, relPath, maxBytes)`, and `DecodeSingleDocNoAliases(data, out, sentinel)`.
- `open_unix.go` (`//go:build unix`): `openRootReadOnly` using `root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)` to prevent FIFO TOCTOU hangs.
- `open_windows.go` (`//go:build windows`): `openRootReadOnly` using `root.Open(relPath)`.
- `safeyaml_test.go`: Unit tests covering valid reads, `os.ErrNotExist` propagation, empty/comment-only YAML, escaping and in-repo symlink/NTFS-junction redirects, live and dangling leaf symlinks, non-regular files, 64 KiB size cap, multi-document YAML, alias bombs, and unknown fields.

## Invariants & Guards
- **Missing vs. trust-boundary errors:** Missing directories (`VerifyConfinedDir`) and missing files (`ReadConfinedRegularFile`) return `os.ErrNotExist` unwrapped so callers can distinguish absent optional files from security violations; all other confinement, symlink/junction, non-regular, size-cap, and canonical-path failures return `secerr.ErrTrustBoundary`.
- **Confinement:** Rejects absolute, drive-prefixed, and `..`-escaping relative paths; rejects `os.ModeSymlink`, `os.ModeIrregular` (Windows NTFS junctions), and non-regular files (both pre-open `Lstat` and post-open `f.Stat()`); verifies `filepath.EvalSymlinks(filepath.Join(repoRoot, cleanRel)) == filepath.Join(canonRoot, cleanRel)` to block both escaping and in-repo symlink/junction redirects.
- **YAML safety:** `DecodeSingleDocNoAliases` returns `nil` leaving `out` zeroed on empty/comment-only input, parses into `yaml.Node` first to reject multi-document YAML (`---`) and any `yaml.AliasNode` before alias expansion can occur, then decodes strictly with `KnownFields(true)`, wrapping failures with `sentinel` (defaulting to `secerr.ErrTrustBoundary`).
- **Acyclic leaf dependency invariant:** Imports only `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.

## Testing Notes
- Run `go test -count=1 -v ./internal/safeyaml`.
- Verify Linux build-tagged `open_unix.go` from Windows with `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./internal/safeyaml; Remove-Item Env:GOOS, Env:GOARCH`.
