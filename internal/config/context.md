# `config` Context

## Purpose
Owns YAML configuration loading, 6-layer precedence merging, forward-compatible named provider profiles (including M4 `roles` overrides), strict validation, and the fail-closed trust boundary for untrusted repo-local `skeptics.yaml` files. Deliberately does *not* own provider execution (`internal/provider`), evidence staging (`internal/evidence`), or CLI flag parsing (`internal/cli`).

## Key Files & Entry Points
- `config.go`: Typed enums (`ProviderType`, `Effort`), `Config` (including `MaxReviewers` defaulting to `6` and `yaml:"-"` `RepoDowngradedToBAR`), `Profile`, `RoleOverride`, `StagingCaps`, `DefaultConfig()` (`DefaultMode: "auto"`), `DefaultUserConfigPath()`, and `Config.ResolveProfile(name)`.
- `load.go`: `Load(LoadOptions)` implementing the 6-layer precedence merge, `loadUntrustedRepoConfig` delegating confined reading & alias-free YAML decoding to `internal/safeyaml`, and dedicated `validateRepoMode`.
- `validate.go`: `ValidateModel`, `ValidateMode` (`""`, `"auto"`, `"bar"`, `"car"`), `Config.Validate()`, `StagingCaps.Validate()`, and `Profile.Validate(name)`.
- `config_test.go`: Unit tests covering all 6 precedence layers, `max_reviewers` default/override/zero-rejection, BAR/`probe` repo-config exclusion, CAR→BAR downgrade (`RepoDowngradedToBAR`) rule discarding, trust-boundary attacks (disallowed keys including `max_reviewers` and `default_mode: auto`, multi-doc YAML, <1 KiB alias bomb, 100 KiB size cap, symlink/NTFS-junction/drive-relative escapes), and validation failures.

## Invariants & Guards
- **6-layer precedence (later overrides earlier):** built-in defaults → user config (`os.UserConfigDir()/skeptics/config.yaml`) → repo-local `<RepoRoot>/skeptics.yaml` (ONLY when `AllowRepoConfig == true`) → explicit `--config <path>` → env (`SKEPTICS_PROFILE`, `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`) → CLI overrides.
- **Trust boundary (`secerr.ErrTrustBoundary`):** `AllowRepoConfig` must be derived strictly from trusted layers (`false` in BAR and `probe`; `true` only in CAR). Repo-local `skeptics.yaml` is read and decoded via `internal/safeyaml` (`os.OpenRoot`, non-symlink regular file, canonical `EvalSymlinks` check, 64 KiB cap, single-doc + no-alias `yaml.Node` check, `KnownFields(true)` into the 3-field `repoConfigRaw` allowlist). `validateRepoMode` accepts only `""`, `"bar"`, `"car"` (rejecting `"auto"` or invalid values with `secerr.ErrTrustBoundary`), and every `rules` path must be relative and resolve inside `repoRoot`. If repo-local `skeptics.yaml` downgrades `default_mode` to `bar`, `RepoDowngradedToBAR` is set `true` and its `rules` and `extra_exclude_globs` are discarded.
- **Strict validation (`secerr.ErrValidation`):** positive `max_reviewers` (`*int` in `trustedConfigRaw` so explicit `0` fails validation), positive timeouts and staging caps, `model` matching `^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$` (required for `ollama`, optional for `claude`/`mock`), valid `ProviderType` and `Effort` enums, valid trusted `default_mode` (`""`, `"auto"`, `"bar"`, `"car"`), validated `roles` overrides, and unknown profiles rejected by `ResolveProfile`.
- **Acyclic dependency invariant:** imports only `internal/safeyaml`, `internal/secerr`, stdlib, and `gopkg.in/yaml.v3` (zero imports of `internal/evidence` or `internal/provider`).

## Dependencies & Shared Helpers
- `internal/safeyaml`: Confined regular-file reader and single-doc/alias-free YAML decoder for untrusted repo-local `skeptics.yaml`.
- `internal/secerr`: Shared sentinel errors (`ErrValidation`, `ErrTrustBoundary`).
- `gopkg.in/yaml.v3`: Strict YAML decoding (`KnownFields(true)`) for trusted config files.

## Testing Notes
- Run `go vet ./...` and `go test -count=1 -v ./internal/config` (on systems with `CGO_ENABLED=1` and `gcc` / CI on `ubuntu-latest` and `windows-latest`, run with `-race`).
- On Windows, directory-escape tests use `cmd /c mklink /J` (NTFS junction, no elevated privileges required); file-symlink test skips gracefully if Windows file symlinks are restricted.
