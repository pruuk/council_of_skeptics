# `charter` Context

## Purpose
Owns the declarative reviewer charter schema, strict single-document YAML parser, all 12 embedded built-in charters (5 Core + 7 Specialist), canonical `(mode, targetKind)` compatibility checking, hardened CAR-only additive repo-local charter loading (`.skeptics/charters/*.yaml`), and mode/target-aware charter selection. Deliberately does *not* own prompt construction (`internal/review`) or dynamic Estimator panel sizing (`internal/estimator`).

## Key Files & Entry Points
- `charter.go`: `Charter`, `Source` (`builtin` | `repo`, tagged `yaml:"-"`), `Group` (`core` | `specialist`), `TargetKind` (`both` | `code` | `spec`), `Validate()`, and canonical `CompatibleWith(mode string, targetKind TargetKind) bool`.
- `load.go`: `//go:embed builtin/*.yaml`, `ParseYAML(data []byte)`, `LoadBuiltins()`, `SelectForTarget(catalog, mode, targetKind, requested)`, and backward-compatible `Select(catalog, mode, requested)`.
- `repo.go`: `LoadRepoCharters(repoRoot string, builtins []Charter)` for hardened CAR-only additive custom charters under `.skeptics/charters/*.yaml`.
- `builtin/*.yaml`: All 12 embedded charters in canonical roster order — 5 Core (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`) + 7 Specialist (`security-abuse`, `state-data-integrity`, `concurrency-distributed`, `api-integration-contracts`, `rules-interactions-emergent`, `performance-resilience`, `product-ux-design`).
- `charter_test.go`: Unit tests covering all 12 built-ins, the 4×3 `CompatibleWith` truth table, `Select`/`SelectForTarget`, and the full `LoadRepoCharters` adversarial trust-boundary matrix.

## Invariants & Guards
- `Charter.Source` is tagged `yaml:"-"` so `KnownFields(true)` rejects untrusted `source:` overrides in YAML (`secerr.ErrTrustBoundary`).
- `Charter.CompatibleWith(mode, targetKind)` enforces the single canonical 4×3 truth table: `(bar, spec)` → `both|spec`; `(bar, code)` → `both`; `(car, spec)` → `both|spec`; `(car, code)` → `both|code`; invalid combinations fail closed (`false`).
- `LoadBuiltins()` returns all 12 charters in deterministic `builtinOrder` with `Source == SourceBuiltin`, `Targets == TargetBoth` (including `test-integrity`, which covers both code test suites and spec/plan verification strategies), and non-empty `ActivationSignals` on all 7 Specialists (`api-integration-contracts` includes HTTP route/handler signals `routes/`, `handlers/`, `ServeHTTP`, `http.ResponseWriter`, `StatusCode`); `hostile-generalist` declares `stage3_guidance` as data; `architecture-anti-sprawl` and `intent-requirements` include plan-size/splitting checklist guidance.
- `Select` with empty `requested` filters to `GroupCore` + `CompatibleWith` (5 BAR / 5 CAR built-in Core defaults); non-empty `requested` delegates directly to `SelectForTarget` across all charters.
- `LoadRepoCharters` uses `os.OpenRoot`, `safeyaml.VerifyConfinedDir` on `.skeptics` and `.skeptics/charters` (missing returns `(nil, nil)`), bounded `dirFile.ReadDir(33)` (max 32 dir entries, max 20 `.yaml` files), per-entry `root.Lstat` rejecting symlinks/irregular entries/subdirectories, `safeyaml.ReadConfinedRegularFile` (64 KiB cap), and `safeyaml.DecodeSingleDocNoAliases`. Rejects `group != specialist`, reserved `"adjudicator"` ID, built-in ID collisions, and duplicate repo IDs — all failing closed with `secerr.ErrTrustBoundary`, and sorts results by `ID` ascending with `Source == SourceRepo`.

## Dependencies & Shared Helpers
- Depends only on Go stdlib, `gopkg.in/yaml.v3`, `internal/safeyaml`, and `internal/secerr` (strictly acyclic leaf package).
- Consumed by `internal/estimator`, `internal/review`, and `internal/cli`.

## Testing Notes
- Run `go vet ./internal/charter` and `go test -count=1 ./internal/charter` (and `-race` in CI).
