# `config` Context

## Purpose
Owns YAML configuration loading, 6-layer precedence merging, forward-compatible named provider profiles (including M4 `roles` overrides), strict validation, and the fail-closed trust boundary for untrusted repo-local `skeptics.yaml` files. Deliberately does *not* own provider execution (`internal/provider`), evidence staging (`internal/evidence`), or CLI flag parsing (`internal/cli`).

## Key Files & Entry Points
- `config.go`: Typed enums (`ProviderType`, `Effort`), `Config`, `Profile`, `RoleOverride`, `StagingCaps`, `DefaultConfig()`, `DefaultUserConfigPath()`, and `Config.ResolveProfile(name)`.
- `load.go`: `Load(LoadOptions)` implementing the 6-layer precedence merge and `loadUntrustedRepoConfig` enforcing the fail-closed repo-local trust boundary.
- `validate.go`: `ValidateModel`, `ValidateMode`, `Config.Validate()`, `StagingCaps.Validate()`, and `Profile.Validate(name)`.
- `config_test.go`: Unit tests covering all 6 precedence layers, BAR/`probe` repo-config exclusion, CAR→BAR downgrade rule discarding, trust-boundary attacks (disallowed keys, multi-doc YAML, <1 KiB alias bomb, 100 KiB size cap, symlink/NTFS-junction/drive-relative escapes), and validation failures.

## Invariants & Guards
- **6-layer precedence (later overrides earlier):** built-in defaults → user config (`os.UserConfigDir()/skeptics/config.yaml`) → repo-local `<RepoRoot>/skeptics.yaml` (ONLY when `AllowRepoConfig == true`) → explicit `--config <path>` → env (`SKEPTICS_PROFILE`, `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`) → CLI overrides.
- **Trust boundary (`secerr.ErrTrustBoundary`):** `AllowRepoConfig` must be derived strictly from trusted layers (`false` in BAR and `probe`; `true` only in CAR). Repo-local `skeptics.yaml` is opened via Go 1.25 `os.OpenRoot`, rejects symlinks and non-regular files, caps reads at 64 KiB (`io.LimitReader(f, 64<<10+1)`), rejects multi-document YAML and any `yaml.AliasNode` before expansion, decodes into the 3-field `repoConfigRaw` struct with `KnownFields(true)`, and verifies every `rules` path is relative and resolves inside `repoRoot` via `os.Root` + `filepath.EvalSymlinks`. If repo-local `skeptics.yaml` downgrades `default_mode` to `bar`, its `rules` and `extra_exclude_globs` are discarded.
- **Strict validation (`secerr.ErrValidation`):** positive timeouts and staging caps, `model` matching `^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$` (required for `ollama`, optional for `claude`/`mock`), valid `ProviderType` and `Effort` enums, valid `default_mode` (`""`, `"bar"`, `"car"`), validated `roles` overrides, and unknown profiles rejected by `ResolveProfile`.
- **Acyclic dependency invariant:** imports only `internal/secerr`, stdlib, and `gopkg.in/yaml.v3` (zero imports of `internal/evidence` or `internal/provider`).

## Dependencies & Shared Helpers
- `internal/secerr`: Shared sentinel errors (`ErrValidation`, `ErrTrustBoundary`).
- `gopkg.in/yaml.v3`: Strict YAML decoding (`KnownFields(true)`) and `yaml.Node` AST inspection for multi-doc / alias-bomb rejection.

## Testing Notes
- Run `go vet ./...` and `go test -count=1 -v ./internal/config` (on systems with `CGO_ENABLED=1` and `gcc` / CI on `ubuntu-latest` and `windows-latest`, run with `-race`).
- On Windows, directory-escape tests use `cmd /c mklink /J` (NTFS junction, no elevated privileges required); file-symlink test skips gracefully if Windows file symlinks are restricted.
