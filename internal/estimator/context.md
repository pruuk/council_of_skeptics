# `internal/estimator`

Pure deterministic upfront Estimator for Council of Skeptics (zero LLM calls).

## Purpose & Scope
- **Phase A (`ClassifyInputs` in `classify.go`):** Pre-stage input classification derived solely from trusted CLI `--target` paths and `--diff` spec, running before Phase 2 repo config loading. Classifies `TargetSpec`/`ModeBAR` vs. `TargetCode`/`ModeCAR` and fails closed with `secerr.ErrValidation` on empty inputs or blank targets.
- **Phase B (`Estimate` in `estimate.go`):** Post-stage scope scoring, path/signal extraction, and 3-tier priority panel selection over a frozen `*evidence.StagedWorkspace` and combined charter catalog.
- **Signals & Diff Parsing (`signals.go`):**
  - Streams the entire staged `diff/changes.patch` (decoupled from the 64 KiB content scan cap) while tracking hunk state so hunk bodies and `/dev/null` are ignored and git-quoted paths are unquoted and deduplicated.
  - Normalizes all paths (including Windows backslashes) via `filepath.ToSlash` + backslash replacement.
  - Matches `/` path signals on segment boundaries and non-`/` signals against both path segments/basenames and bounded content prefixes (`64 KiB/file`, `512 KiB` total via `os.OpenRoot` + `io.LimitReader`) using smart ASCII word-boundary regexes.
- **Explicit Exclusions & Priority Invariants:**
  - `RoleRules` is explicitly excluded from specialist signal scanning (only activates `ruleset-compliance` in Tier 2).
  - Tier 1 promotes `security-abuse` and `ruleset-compliance` whenever `.skeptics/` or `skeptics.yaml` is touched, ahead of Tier 2 Core baseline and Tier 3 matched Specialists/repo charters (deduplicating `ruleset-compliance` across Tier 1 & Tier 2).
  - Tier 2 Core baseline delegates directly to `charter.SelectForTarget(req.Catalog, string(req.Mode), req.TargetKind, nil)` filtered to `GroupCore` (preserving canonical catalog order, with `ruleset-compliance` post-filtered by `metrics.HasRules` or `TargetSpec && scopeTier >= standard`).
  - Every selection checks `charter.Charter.CompatibleWith(string(mode), targetKind)` and enforces `len(Selected) <= MaxReviewers` when `ExplicitCharters` is empty.
  - Populates `Skipped` with explicit reasons (`"no activation signals matched"`, `"capped by --max-reviewers"`, `"not in --charters override"`, `"not required for current scope/rules"`).

## Dependencies
Imports ONLY `internal/charter`, `internal/evidence`, `internal/secerr`, and the Go standard library (zero imports of `config`, `provider`, `review`, `report`, or `cli`).
