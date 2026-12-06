# Package `internal/review`

Implements Stages 2–4 of the Skeptics' Room review protocol: portable JSON Schemas, semantic validation, per-call untrusted-data framing, prompt construction, 1-retry schema/semantic repair, fail-fast parallel orchestration, canonical result normalization, and mutex-synchronized `stderr` diagnostics.

## Files
- `types.go` — Domain types (`Request`, `Result`, `Finding`, `Stage2Output`, `IndexedFinding`, `AnonymizedFinding`, `Challenge`, `Stage3Output`, `CharterChallenges`, `AdjudicatedItem`, `DismissedItem`, `CoverageAudit`, `Stage4Output`, `FlaggedOutput`), `SeverityRank`/`ConfidenceRank`, and `ErrSemanticValidation` / `*SemanticValidationError` (intentionally distinct from `secerr.ErrValidation` so unrepairable Stage 4 / all-Stage-2 failures exit `1`, never `2`).
- `schemas.go` — Minified portable JSON Schemas (`Stage2Schema`, `Stage3Schema`, `Stage4Schema`) using only `{type, properties, required, additionalProperties: false, enum, items, minLength}`.
- `validate.go` — `ValidateStage2`, `ValidateStage3`, `ValidateStage4` enforcing schema + semantic invariants (non-placeholder text, 8 KiB field caps, array count caps, `no_findings` consistency, Stage 3 ID integrity, Stage 4 strict `F-*` partition & 0-finding lock, 1-to-1 `charter_coverage`).
- `framing.go` — `WrapUntrustedData` (128-bit randomized per-call delimiter), `TruncateUTF8`, and `ExtractRepairPayload` (Claude CLI envelope-aware extraction with 16 KiB repair / 2 KiB diagnostic caps).
- `prompts.go` — `BuildManifestSummary`, `AnonymizeFindings` (strips `charter_id`, charter name, `category`), and Stage 2/3/4/repair prompt builders guarded strictly under `provider.MaxClaudeFlagBytes` (24 KiB).
- `diag.go` — `diagLogger` mutex-synchronized structured line logger to `stderr` (defaults nil writer to `io.Discard`).
- `normalize.go` — `NormalizeResult` pure idempotent canonical sorter (`SeverityRank, ConfidenceRank, Location, Finding, joined SourceFindingIDs`), sequential `A-001..` ID assigner across tiers, and nil-to-`[]` slice normalizer.
- `orchestrator.go` — `Run(ctx, req)` executing Stage 2 parallel fan-out, deterministic finding interleaving (`F-001..`), Stage 3 anonymized challenge round (with clean short-circuit on 0 findings or `< 2` valid Stage 2 charters), Stage 4 single-pass adjudication, 1-retry `invokeWithRepair` (`ToolPolicyNone` + `ws.Dir`), and fail-fast `context.WithCancelCause` + `sync.WaitGroup` sibling cancellation/join.

## Dependencies & Invariants
- Imports only `internal/charter`, `internal/evidence`, `internal/provider`, `internal/secerr`, and stdlib (zero imports of `internal/config`, `internal/report`, or `internal/cli`).
- All runtime/transport/timeout/cancellation errors (including during repair retries) fail fast, cancel sibling goroutines, and `wg.Wait()` before returning so staged workspace handles are always released before cleanup.
