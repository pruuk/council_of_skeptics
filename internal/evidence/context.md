# `internal/evidence` Context

## Purpose
Owns Stage 1 Evidence Staging and security isolation primitives: BAR/CAR workspace staging (`Stage`), collision-free namespacing, `.gitignore` matching for non-git CAR directories, case-insensitive secret path denylisting, line-preserving on-disk secret redaction, hardened git execution (`diff` and `ls-files`), TOCTOU/FIFO-safe path containment, cross-platform read-only workspace lockdown/cleanup, and lazy bounded `InlinePack` assembly with randomized untrusted-data framing.

Deliberately does **not** own YAML config loading (`internal/config`), provider execution (`internal/provider`), or CLI parsing (`internal/cli`).

## Key Files & Entry Points
- `types.go`: Public types (`Mode`, `Caps`, `DefaultCaps`, `RootPolicy`, `StageRequest`, `Manifest`, `StagedFile`, `ExcludedItem`, `InlinePackResult`, `StagedWorkspace`) and idempotent `StagedWorkspace.Close()`.
- `stage.go`: `Stage(ctx, req)` orchestrator enforcing BAR vs. CAR isolation, upfront `procutil.ReviewerCredentialFromEnv()` validation, priority ordering (`Task → Rules → Diff → Targets → context.md → Surrounding Repo Files`), primary fail-closed vs. surrounding deterministic truncation, and cleanup on mid-stage error; plus `StageEmptyReadOnly()` for empty read-only BAR probe workspaces obeying identical UID-drop ownership and cleanup.
- `inline.go`: `StagedWorkspace.InlinePack(maxBytes)` lazy inline bundler with per-call 128-bit `crypto/rand` hex nonce delimiters (`<<<UNTRUSTED_EVIDENCE_<nonce>>>`) and untrusted-data framing instructions.
- `gitignore.go`: `doublestar/v4`-backed `.gitignore` matcher (supporting `#`, `**`, `!` negation, trailing `/`, leading `/`, and built-in non-git ignores `.git`/`node_modules`/`vendor`/`dist`/`build`) plus `ExtraExcludeGlobs` matching.
- `perms_unix.go` / `perms_windows.go`: Bottom-up read-only lockdown (Unix standard `0400`/`0500`; Unix UID-drop parent traversability check + `0:cred.GID` `os.Lchown` + `0440`/`0550`; Windows read-only file attribute with fail-closed `ErrIsolation` if UID drop is requested) and top-down writable restore for `Close()`.
- `secrets.go`: `IsSecretPath` (case-insensitive denylist), `IsBinary` (8 KiB NUL-byte check), and `RedactSecrets` (line-preserving regex redactor).
- `git.go`: Unified resolve-once `safeGitRunner` (fresh per `Stage` call, never cached across requests) with `resolveAndScanGitLayout` supporting plain `.git/` dirs (probing `commondir`), contained `.git` symlinks, Case A contained gitfiles, and Case B linked git worktrees (strict allowlist-first `RootPolicy` enforcement with uniform out-of-root errors, exact `<commonDir>/worktrees` parent invariant, `<gitDir>/gitdir` back-link invariant, and `HEAD`/`objects` structure checks); 4-file config scanning (`config` + `config.worktree` in both `gitDir` and `commonDir`) aggregated via `secerr.FormatTrustBoundaryViolations` (key class + sanitized basename only; `core.hooksPath` allowed because neutralized per-command while `core.worktree` and all read-time RCE/network directives remain blocked); pinned `--git-dir`, `--work-tree`, `-c core.hooksPath=<os.DevNull>`, `-c core.fsmonitor=false`, `-c diff.external=`, and validated `safe.directory` entries (never `*`), stripped `GIT_*` env, `GIT_ALLOW_PROTOCOL=""`, `GIT_CEILING_DIRECTORIES`, bounded non-deadlocking `Diff`, and NUL-delimited `ListFiles`.
- `containment.go` / `canonical_windows.go` / `canonical_unix.go` / `open_unix.go` / `open_windows.go`: `CanonicalizePath` (kernel `GetFinalPathNameByHandle` with `FILE_FLAG_BACKUP_SEMANTICS` on Windows resolving intermediate and multi-hop NTFS junctions/symlinks; `filepath.Abs` + `filepath.EvalSymlinks` on Unix; preserves underlying OS errors via `%w` alongside `secerr.ErrIsolation`), `IsLexicallyContained` (pure lexical `filepath.Rel` with Windows case-folding), `CheckContainedPath`, `ReadContainedFile` (`os.Root` + pre-`Stat` + `O_NONBLOCK` on Unix + post-open `f.Stat`), and `ReadStandaloneFile`.

## Invariants & Guards
- **Acyclic dependency graph:** `internal/evidence` must NEVER import `internal/config` or `internal/provider` (depends only on `internal/procutil`, `internal/secerr`, stdlib, and `github.com/bmatcuk/doublestar/v4`).
- **BAR isolation:** In `ModeBAR`, never touch `--repo`, never auto-discover `context.md` or sibling files, and never mirror host path prefixes outside explicit targets.
- **Symlinks & Windows NTFS junctions:** In `--target <dir>` walks, inspect every entry where `ModeSymlink|ModeIrregular` is set and verify containment via `CheckContainedPath` (backed by `CanonicalizePath` + `IsLexicallyContained`); any escape fails closed with `secerr.ErrIsolation`. In CAR `--repo` walks, escaping symlinks/junctions are skipped and recorded in `Manifest.Excluded`.
- **Secret hygiene:** Explicit `--target`/`--rules`/`--task-file` matching `IsSecretPath` fail closed (`secerr.ErrIsolation`). `RedactSecrets` always runs **before** writing staged files to disk so CAR read-only tools never see unredacted secrets.
- **Decoupled caps:** Primary inputs exceeding on-disk caps or `InlinePack` budget fail closed (`secerr.ErrValidation`); surrounding repo files stop/truncate deterministically with manifest/pack warnings. `ExtraExcludeGlobs` applies ONLY to CAR surrounding repo files.
- **Immutability & cleanup:** `StagedWorkspace` is immutable after `Stage()` returns (safe for concurrent reads and concurrent `InlinePack` calls). Partial temp dirs are always cleaned up on mid-stage error; `Close()` is idempotent.

## Dependencies & Shared Helpers
- `internal/procutil`: Shared fail-closed `ReviewerCredentialFromEnv()` UID-drop credential parser.
- `internal/secerr`: Shared sentinel errors (`ErrValidation`, `ErrTrustBoundary`, `ErrIsolation`).
- `github.com/bmatcuk/doublestar/v4`: Deterministic `**` glob matching for `.gitignore` and `ExtraExcludeGlobs`.

## Testing Notes
- Run all evidence tests: `go test -count=1 -v ./internal/evidence` (and with `-race` when CGO/MinGW is enabled).
- Verify Unix build-tagged files from Windows:
  `GOOS=linux GOARCH=amd64 go vet ./internal/evidence && GOOS=linux GOARCH=amd64 go test -c -o NUL ./internal/evidence`
- Windows tests exercise real `mklink /J` NTFS junctions (no admin privileges required) and read-only file enforcement; Unix tests exercise `0400`/`0500` perms and `syscall.Mkfifo` FIFO rejection.
