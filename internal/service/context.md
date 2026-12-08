# `internal/service` Context

## Purpose
Provides the shared, flag-free, stdout-free application core for Council of Skeptics (`Review`, `Estimate`, `Probe`, `Stage`, `ListCharters`, `ValidateTrustedConfig`, `ResolveEffectiveMode`, and idempotent `NewSyncWriter`). Consumed directly by both `internal/cli` and `internal/mcpserver` with zero adapter glue and strictly acyclic imports (never imports `internal/cli` or `internal/mcpserver`).

## Key Files & Entry Points
- `service.go`: `Service` struct (injectable `ProviderFactory`, `LoadOptionsHook`, concurrency-safe `OnWorkspace`), `Default()`, idempotent `NewSyncWriter(w io.Writer) io.Writer`, `ValidateTrustedConfig(configPath)`, `ResolveEffectiveMode(ModeCheckRequest)`, and shared upfront validation guards (`validateStageInputs`, `validateNonBlankSlice`, `validateRepoRoot`, `validateProviderParams`, `validatePanelBounds`).
- `bootstrap.go`: Shared 2-phase trusted-first config & mode loader (`loadTwoPhaseConfig` with `policyNever`/`policyCAROnly` and `fallbackBAR`/`fallbackCAR`/`fallbackEstimate`), `stageWorkspace`, `profileToProviderConfig`, `resolveProviderConfig`, `RecommendedTimeoutForScope` / `ResolveEffectiveTimeout`, `wrapWithRetry` / `newRetryObserver`, unified `prepareReviewPanel` (per-role `Profile.Roles`, two-point `--access read-only` validation, post-estimate scope-scaled timeout resolution + deduplicated `timeoutWarnings`, Stage 2/3 provider-aware default `MaxConcurrency`), `toEstimateSummary`, and `buildTargetSummary`.
- `review.go`: `Service.Review(ctx, ReviewRequest, stderr) (ReviewOutput, error)` — enforces shared validations upfront, preserves `KeepStage` `stderr` logging strictly after `prepareReviewPanel` and before `review.Run`, forwards `panel.timeoutWarnings` as `review.Request.InitialWarnings`, emits `"stage1"` via `OnProgress` and forwards `"stage2"`–`"stage4"` from `review.Run`.
- `estimate.go`: `Service.Estimate(ctx, EstimateRequest, stderr) (EstimateJSON, error)` — zero-LLM panel preview returning `EstimateJSON` (`EstimateMetricsJSON`, `EstimateSelectionJSON` with per-role `Timeout`, `EffectiveTimeout`, `Warnings`) with `NewSyncWriter(stderr)` and automatic workspace cleanup.
- `probe.go`: `Service.Probe(ctx, ProbeRequest, stderr) (ProbeResult, error)` — BAR/CAR connectivity & isolation probe (`policyNever`, defaults `Mode == ""` to `"bar"`, rejects `"auto"`), returning JSON-tagged fields (including `IsolationNote`) plus `json:"-"` CLI fields (`Duration`, `Output`); also exports `ExtractProbeToken`.
- `stage.go`: `Service.Stage(ctx, StageRequest, stderr) (StageOutput, error)` — isolated workspace staging capturing `{Manifest, WorkspaceDir}` before `ws.Close()`.
- `charters.go`: `Service.ListCharters(ListChartersRequest) (ListChartersResult, error)` — lists built-in charters plus CAR repo-local charters (suppressed when `mode == "bar"` or `mode == ""` with trusted `default_mode: bar`), applies `mode`/`target_kind` compatibility filtering, and guarantees non-nil `[]` slices.
- `mock.go`: Exported stateless N-scaling `DefaultReviewMockConfig(selectedCharters func() []string)` for `--profile ci` / `--provider mock`.
- `service_test.go`: Unit and integration tests covering `NewSyncWriter` idempotency/concurrency, all shared validation guards, `ValidateTrustedConfig`, `ResolveEffectiveMode`, `Review` `OnProgress` sequencing, `ListCharters` trust-boundary & filter matrix, `Probe` BAR/CAR/`""`/`"auto"`, `Stage`, and white-box `loadTwoPhaseConfig` invariants.

## Invariants & Guards
- **Stdout purity by construction:** No method on `Service` accepts a `stdout io.Writer` (only `stderr io.Writer`); accidental stdout corruption is structurally impossible.
- **Idempotent `stderr` synchronization:** `NewSyncWriter` wraps `stderr` once (returning `*syncWriter` directly if already wrapped, or `io.Discard` if `nil`) for race-free concurrent `RetryProvider.OnRetry`, `review.Request.Stderr`, and concurrent MCP tool calls.
- **Unified upfront validation (CLI & MCP):** Rejects blank/whitespace elements in `Targets`, `Rules`, `Charters`, whitespace-only `RepoRoot`, `Profile`+`Provider` mutual exclusion, invalid `Model` via `config.ValidateModel` (even when `Provider != ""`), bare `Provider == "cli"`, `*MaxReviewers <= 0`, `*MaxConcurrency <= 0`, `*MaxRetries < 0`, and `Timeout < 0` with `secerr.ErrValidation` before staging any workspace.
- **Scope-scaled timeout resolution:** `ResolveEffectiveTimeout` is the single source of truth shared by `prepareReviewPanel` (`Review` + `Result.Warnings`) and `buildEstimateJSON` (`EstimateJSON.EffectiveTimeout` / `Warnings` / per-role `Timeout`). Non-`mock` implicit defaults scale up to `3m` (`small`), `5m` (`standard`), or `10m` (`large`); explicitly pinned timeouts below the floor emit a warning without bumping.
- **Trust boundaries:** `ValidateTrustedConfig`, `ResolveEffectiveMode`, `Probe`, and `ListCharters` run Phase-1 trusted-only `config.Load(AllowRepoConfig: false)`. Repo charters in `ListCharters` and `prepareReviewPanel` are suppressed in BAR mode or when trusted `DefaultMode == "bar"` (unless explicitly overridden with `mode: "car"`).

## Dependencies & Shared Helpers
- `internal/charter`, `internal/config`, `internal/estimator`, `internal/evidence`, `internal/provider`, `internal/review`, `internal/secerr`.

## Testing Notes
- Run package tests: `go test -count=1 -v ./internal/service/...`.
