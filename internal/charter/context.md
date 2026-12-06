# `charter` Context

## Purpose
Owns the declarative reviewer charter schema, strict single-document YAML parser, embedded 5 Core starter charters, and mode-aware charter selection (`bar` vs. `car`). Deliberately does *not* own prompt construction (`internal/review`), repo-local `.skeptics/charters/` discovery (deferred to M3), or dynamic Estimator panel sizing (deferred to M3).

## Key Files & Entry Points
- `charter.go`: `Charter`, `Group` (`core` | `specialist`), `TargetKind` (`both` | `code` | `spec`), and `Validate()` invariants.
- `load.go`: `//go:embed builtin/*.yaml`, `ParseYAML(data []byte)`, `LoadBuiltins()`, and `Select(builtins []Charter, mode string, requested []string)`.
- `builtin/*.yaml`: The 5 Core embedded charters (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`).
- `charter_test.go`: Unit tests covering embedded roster loading/order, strict YAML rejection, and `Select` mode/subset/dedup/error matrices.

## Invariants & Guards
- `ParseYAML` uses `yaml.Decoder` with `KnownFields(true)`, maps empty/comment-only YAML (`io.EOF`) to `secerr.ErrValidation`, and rejects multi-document YAML (`---`) and unknown fields with `secerr.ErrValidation`.
- `Charter.Validate()` requires slug `id` matching `^[a-z0-9-]+$`, valid `Group`/`TargetKind` enums, non-whitespace `name`/`mission`/`key_question`, non-empty `exclusions`/`checklist` with no blank items, and no blank items in `activation_signals`.
- `LoadBuiltins()` returns the 5 Core charters in deterministic roster order (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`) with zero duplicate IDs; `hostile-generalist` declares `stage3_guidance` as data rather than hardcoding ID checks downstream.
- `Select` accepts only exact `"bar"` or `"car"` modes (`secerr.ErrValidation` otherwise), rejects empty/unknown IDs and mode-incompatible charters (e.g., `test-integrity` with `targets: code` in `bar` mode), and deduplicates explicit subsets while preserving built-in roster order.

## Dependencies & Shared Helpers
- Depends only on Go stdlib, `gopkg.in/yaml.v3`, and `internal/secerr` (preserving the strictly acyclic package graph).
- Consumed by `internal/review` (prompt building and orchestration) and `internal/cli` (`--charters` resolution).

## Testing Notes
- Run `go vet ./internal/charter` and `go test -count=1 ./internal/charter` (and `-race` in CI).
