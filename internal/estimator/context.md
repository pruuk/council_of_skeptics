# `internal/estimator`

Pure deterministic upfront Estimator for Council of Skeptics (zero LLM calls).

## Purpose & Scope
- **Phase A (`ClassifyInputsWithRepo` / `ClassifyInputs` in `classify.go`):** Pre-stage input classification derived solely from trusted target paths, `--diff` spec, and raw undefaulted `repoRoot`, running before Phase 2 repo config loading. Rejects whitespace-only `repoRoot`, empty inputs, or blank targets with `secerr.ErrValidation`. Classifies diff or code targets as `TargetCode`/`ModeCAR`; classifies doc/spec targets as `TargetSpec`/`ModeCAR` (**Plan CAR**) when an explicit non-empty `repoRoot` is supplied, or `TargetSpec`/`ModeBAR` when `repoRoot == ""`. `ClassifyInputs(targets, diffSpec)` delegates directly to `ClassifyInputsWithRepo(targets, diffSpec, "")`.
- **Phase B (`Estimate` in `estimate.go`):** Post-stage scope scoring, path/signal extraction, and 3-tier priority panel selection over a frozen `*evidence.StagedWorkspace` and combined charter catalog.
- **Signals & Diff Parsing (`signals.go`):**
  - Streams the entire staged `diff/changes.patch` (decoupled from the 64 KiB content scan cap) while tracking hunk state so hunk bodies and `/dev/null` are ignored and git-quoted paths are unquoted and deduplicated.
  - Normalizes all paths (including Windows backslashes) via `filepath.ToSlash` + backslash replacement.
  - Single `matchSignal` helper matches `/` path signals on segment boundaries (`path:<relPath>`) and non-`/` signals against path segments/basenames first (`path:<relPath>`), then per-file line-numbered already-redacted content prefixes (`64 KiB/file`, `512 KiB` total via `os.OpenRoot` + `io.LimitReader`) using smart ASCII word-boundary regexes (`<relPath>:<line>: <snippet>`).
  - Returns structured `SignalMatch{Signal, Kind, Context}` sanitized to single-line (control chars/tabs/newlines collapsed to spaces) and truncated on UTF-8 rune boundaries to `<= 120` runes; attaches deduplicated sorted `SignalContexts` to every `Selection` and derives `Result.SignalContexts` from `Selected ∪ Skipped` via `deriveResultSignalContexts`.
- **Explicit Exclusions & Priority Invariants:**
  - `RoleRules`, `RoleContext`, and `RoleRepo` are strictly excluded from specialist signal scanning and Tier 1 `.skeptics/` path extraction (only `RoleTarget`, `RoleDiff`, and `RoleTask` are scanned).
  - Tier 1 promotes `ruleset-compliance` FIRST when `metrics.HasRules == true` (`"tier 1 ruleset trigger (--rules provided)"`), ahead of `.skeptics/` / `skeptics.yaml` triggers (`security-abuse`, `ruleset-compliance`, merging both trigger notes on `ruleset-compliance` when both fire).
  - Tier 2 Core baseline delegates directly to `charter.SelectForTarget(req.Catalog, string(req.Mode), req.TargetKind, nil)` filtered to `GroupCore` (preserving canonical catalog order, with `ruleset-compliance` post-filtered by `!metrics.HasRules && TargetSpec && scopeTier >= standard`).
  - Tier 3 Specialists: `TargetCode` activates on `>= 1` signal and scores by `len(matched)` (unchanged); `TargetSpec` requires `>= 2` distinct signals or `>= 1` path match (`1` content-only match is skipped with `"below spec signal threshold (1 content match; need >= 2 or path match)"` preserving `MatchedSignals` & `SignalContexts`) and scores by `pathMatches*2 + contentMatches` (tiebreak: `SourceRepo`, then catalog order).
  - Every selection checks `charter.Charter.CompatibleWith(string(mode), targetKind)` and enforces `len(Selected) <= MaxReviewers` when `ExplicitCharters` is empty.
  - Populates `Skipped` with explicit reasons (`"no activation signals matched"`, `"below spec signal threshold (1 content match; need >= 2 or path match)"`, `"capped by --max-reviewers"`, `"not in --charters override"`, `"not required for current scope/rules"`).

## Dependencies
Imports ONLY `internal/charter`, `internal/evidence`, `internal/secerr`, and the Go standard library (zero imports of `config`, `provider`, `review`, `report`, or `cli`).
