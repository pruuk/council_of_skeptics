# `internal/config` Context

## Purpose
Loads and validates YAML configuration for Council of Skeptics. It merges settings across 6 precedence layers, resolves named provider profiles (including per-role overrides), validates reliability settings (`max_concurrency`, `max_repair_retries`, `retry`), and enforces a strict trust boundary on untrusted repo-local `skeptics.yaml` files.

Deliberately does **not** own provider execution (`internal/provider`), evidence staging (`internal/evidence`), or CLI flag parsing (`internal/cli`).

## Key Files & Entry Points
- `config.go`: Core types (`ProviderType`, `Effort`, `Config`, `Profile`, `RoleOverride`, `RetryConfig`, `GeminiOptions`, `AgyOptions`, `CustomCLIOptions`, `StagingCaps`), `DefaultLiteMaxReviewers` (`3`), `DefaultLiteModel(provider)`, built-in `DefaultConfig()` (`daytime`, `gemini`, `agy`, `overnight`, `ci`), `DefaultUserConfigPath()`, `ResolveProfile(name)`, `Profile.ResolveRole(role)`, and unified role-aware `Profile.ResolveEffectiveModel(roleName, lite, explicitProvider, explicitModel)`.
- `load.go`: `Load(LoadOptions)` implementing the 6-layer precedence merge, strict trusted-config merging (including optional `lite_model` on profiles and role overrides), environment variable overrides (`OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`, `SKEPTICS_GEMINI_BINARY`, `SKEPTICS_AGY_BINARY`, `SKEPTICS_PROFILE`), CLI overrides, and untrusted repo-local `skeptics.yaml` loading via `internal/safeyaml`.
- `validate.go`: Input validators (`ValidateModel`, `ValidateMode`, `Config.Validate`, `RetryConfig.Validate`, `CustomCLIOptions.Validate`, `StagingCaps.Validate`, `Profile.Validate`) sharing `validateModelName` across `model` and `lite_model` fields on both profiles and roles.
- `config_test.go`: Unit tests covering all 6 precedence layers, role inheritance, `DefaultLiteModel`, `Profile.ResolveEffectiveModel` matrix, `lite_model` YAML loading/validation, reliability validation, CAR→BAR downgrade behavior, and repo-config trust-boundary attacks (disallowed keys, alias bombs, symlink/NTFS-junction escapes).

## Invariants & Guards
- **6-layer precedence (later overrides earlier):** built-in defaults → user config (`os.UserConfigDir()/skeptics/config.yaml`) → repo-local `<RepoRoot>/skeptics.yaml` (CAR only) → explicit `--config` → env vars → CLI/MCP overrides.
- **Untrusted repo config boundary (`secerr.ErrTrustBoundary`):** Repo-local `skeptics.yaml` is only loaded when trusted layers resolve to CAR (`AllowRepoConfig == true`). It is read via `internal/safeyaml` (64 KiB cap, non-symlink, single-doc, no YAML aliases) and restricted to 3 fields (`default_mode`, `rules`, `extra_exclude_globs`). If it downgrades `default_mode` to `bar`, `RepoDowngradedToBAR` is set and its `rules` / `extra_exclude_globs` are discarded.
- **Role inheritance (`Profile.ResolveRole`) & lite model resolution (`Profile.ResolveEffectiveModel`):** Same-provider roles inherit unset `Model`, `LiteModel`, `Timeout`, `timeoutSet` (`TimeoutExplicitlySet()`), and provider options; cross-provider roles drop parent `Model`, `LiteModel`, `Timeout`, `timeoutSet`, and parent provider options (falling back to `defaultProfileTimeout` with `timeoutSet=false` unless the role itself or CLI `--timeout` set `Timeout`). Built-in profiles in `DefaultConfig()` have `TimeoutExplicitlySet() == false`; `applyCLIOverrides` marks both the profile and every role (including cross-provider roles) as `timeoutSet=true` when `CLI.Timeout != 0`. `ResolveEffectiveModel` owns default + per-role + explicit `--provider` model resolution, delegating `!lite` roles directly to `ResolveRole`, guarding against cross-provider `explicitModel`/`profile.LiteModel` leaks, and preserving deliberate `role.Model` pins when `role.LiteModel` is unset.
- **Acyclic imports:** Imports only `internal/safeyaml`, `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.

## Testing Notes
- Run tests: `go test -count=1 -v ./internal/config/...` (CI runs with `-race` on Linux and Windows).
