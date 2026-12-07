# Package `internal/report`

Implements Stage 5 of the Skeptics' Room protocol: deterministic, safely escaped 3-tier Markdown report rendering, versioned (`schema_version: 1`) JSON artifact serialization, and `--fail-on` severity threshold evaluation.

## Files
- `markdown.go` — `RenderMarkdown(res review.Result) string`: defensively normalizes via `review.NormalizeResult`, renders the 7-section report (`Header & Metadata` including `TargetSummary`, optional Estimator metadata lines when `res.Estimate != nil`, and `Warnings`, `Findings (Actionable)`, `Concerns (Investigate)`, `Observations (Informational)` omitting empty `Failure Scenario`, `Coverage & Blind-Spot Audit`, `Flagged / Unrepairable Outputs` when non-empty, `Dismissed Candidates`), escapes Markdown table cells (`|` → `\|`, `\r`/`\n` → space), and wraps UTF-8-truncated (`review.ExcerptMaxBytes`) flagged excerpts in a strictly longer dynamic backtick fence.
- `json.go` — `SchemaVersion = 1`, `JSONReport` (including additive optional `estimate` field via `omitempty`), and `RenderJSON(res review.Result) ([]byte, error)`: defensively normalizes via `review.NormalizeResult` so every top-level, nested `coverage_audit`, and nested `estimate` slice serializes as `[]` (never `null`) with canonical ordering and sequential `A-001..` IDs.
- `failon.go` — `ParseFailOn(raw string)` (exact lowercase `critical|high|medium|low`, else `secerr.ErrValidation`) and `CheckFailOn(res review.Result, threshold review.Severity)` evaluating strictly Tier 1 `res.Findings` (never Concerns or Observations) and returning wrapped `secerr.ErrFindingsThreshold` when met.
- `report_test.go` — Unit tests covering defensive normalization, sequential `A-001..` ID assignment, full 3-tier Markdown snapshots (including optional Flagged section, optional Estimator metadata, mixed `Result.Provider` with empty `Result.Model` omitting parens, and Observation `Failure Scenario`), adversarial table-cell & dynamic code-fence escaping, `schema_version: 1` JSON contract & non-null empty arrays (including additive `estimate`, per-selection `provider`/`model`/`access`, `adjudicator`, and nested `matched_signals`), `ParseFailOn`, and `CheckFailOn` severity matrix + tier isolation.

## Dependencies & Invariants
- Imports only `internal/review`, `internal/secerr`, and stdlib (plus `internal/evidence` in tests). Zero imports of `internal/config`, `internal/provider`, `internal/charter`, or `internal/cli`.
- Both `RenderMarkdown` and `RenderJSON` call `review.NormalizeResult` defensively so unsorted or nil-slice inputs are always canonicalized.
- `CheckFailOn` inspects strictly Tier 1 `res.Findings`; `critical` Concerns and Observations never trigger `secerr.ErrFindingsThreshold`.
