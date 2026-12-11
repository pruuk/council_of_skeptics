# `charter` Context

## Purpose
Owns the declarative reviewer charter schema, strict single-document YAML parser, all 19 embedded built-in charters (5 Code/Spec Core + 7 Code/Spec Specialist + 4 Copy Core + 3 Copy Specialist), canonical `(mode, targetKind)` compatibility checking with strict `TargetCopy` domain isolation, hardened CAR-only additive repo-local charter loading (`.skeptics/charters/*.yaml`), and mode/target-aware charter selection. Deliberately does *not* own prompt construction (`internal/review`) or dynamic Estimator panel sizing (`internal/estimator`).

## Key Files & Entry Points
- `charter.go`: `Charter`, `Source` (`builtin` | `repo`, tagged `yaml:"-"`), `Group` (`core` | `specialist`), `TargetKind` (`both` | `code` | `spec` | `copy`), `CopyDomainMismatch(charterTargets, targetKind)`, `Validate()`, and canonical `CompatibleWith(mode string, targetKind TargetKind) bool`.
- `load.go`: `//go:embed builtin/*.yaml`, `ParseYAML(data []byte)`, `LoadBuiltins()`, `SelectForTarget(catalog, mode, targetKind, requested)`, and backward-compatible `Select(catalog, mode, requested)`.
- `repo.go`: `LoadRepoCharters(repoRoot string, builtins []Charter)` for hardened CAR-only additive custom charters under `.skeptics/charters/*.yaml` (including `targets: copy`).
- `builtin/*.yaml`: All 19 embedded charters in canonical roster order — 5 Code/Spec Core (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`) + 7 Code/Spec Specialist (`security-abuse`, `state-data-integrity`, `concurrency-distributed`, `api-integration-contracts`, `rules-interactions-emergent`, `performance-resilience`, `product-ux-design`) + 4 Copy Core (`copy-ai-tells`, `copy-continuity-canon`, `copy-narrative-coherence`, `copy-prose-craft`) + 3 Copy Specialist (`copy-commercial-viability`, `copy-interactive-game`, `copy-hostile-reader`).
- `charter_test.go`: Unit tests covering all 19 built-ins, `copy-ai-tells`/`copy-prose-craft` invariants, pairwise token-level signal disjointness across copy specialists, `CopyDomainMismatch`, the full `CompatibleWith` truth table, `Select`/`SelectForTarget` cross-domain isolation, and the full `LoadRepoCharters` adversarial trust-boundary matrix (including repo-local `targets: copy`).

## Invariants & Guards
- `Charter.Source` is tagged `yaml:"-"` so `KnownFields(true)` rejects untrusted `source:` overrides in YAML (`secerr.ErrTrustBoundary`).
- `CopyDomainMismatch(charterTargets, targetKind)` returns `true` iff `(charterTargets == TargetCopy) != (targetKind == TargetCopy)` (without normalizing `""`).
- `Charter.CompatibleWith(mode, targetKind)` strictly isolates `TargetCopy` from `TargetBoth`/`TargetCode`/`TargetSpec`: `(bar|car, copy)` → `copy` only; `(bar, spec)` → `both|spec`; `(bar, code)` → `both`; `(car, spec)` → `both|spec`; `(car, code)` → `both|code`; invalid combinations fail closed (`false`).
- `LoadBuiltins()` returns all 19 charters in deterministic `builtinOrder` with `Source == SourceBuiltin`: 12 `TargetBoth` code/spec charters and 7 `TargetCopy` editorial charters (4 Core starting with `copy-ai-tells`, 3 Specialists with pairwise token-disjoint `ActivationSignals`).
- `Select` with empty `requested` filters to `GroupCore` + `CompatibleWith` (5 BAR / 5 CAR built-in Core defaults); non-empty `requested` delegates directly to `SelectForTarget` across all charters.
- `LoadRepoCharters` uses `os.OpenRoot`, `safeyaml.VerifyConfinedDir` on `.skeptics` and `.skeptics/charters` (missing returns `(nil, nil)`), bounded `dirFile.ReadDir(33)` (max 32 dir entries, max 20 `.yaml` files), per-entry `root.Lstat` rejecting symlinks/irregular entries/subdirectories, `safeyaml.ReadConfinedRegularFile` (64 KiB cap), and `safeyaml.DecodeSingleDocNoAliases`. Rejects `group != specialist`, reserved `"adjudicator"` ID, built-in ID collisions, and duplicate repo IDs — all failing closed with `secerr.ErrTrustBoundary`, and sorts results by `ID` ascending with `Source == SourceRepo`.

## Dependencies & Shared Helpers
- Depends only on Go stdlib, `gopkg.in/yaml.v3`, `internal/safeyaml`, and `internal/secerr` (strictly acyclic leaf package).
- Consumed by `internal/estimator`, `internal/review`, and `internal/cli`.

## Testing Notes
- Run `go vet ./internal/charter` and `go test -count=1 ./internal/charter` (and `-race` in CI).
