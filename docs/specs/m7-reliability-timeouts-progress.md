# Spec: M7 — Reliability, Timeouts, Graceful Degradation & Progress UX

- **Issue / Epic:** `#10` (Parent: `#9`)
- **Status:** `Approved`

## 1. Intent
Make long, thorough multi-reviewer runs resilient, transparent, and low-friction for coding agents (addressing `L1`, `L2`, `L3`, `L5`, `L6`, `L8`, `L9` from live DOGMud calibration plus observed agent polling overhead):
- Prevent large BAR/CAR reviews (~100–250+ KB) from dying on a flat 3-minute per-call timeout (`L1`).
- Never discard 5 completed reviewers' work when 1 reviewer times out (`L2`).
- Cut agent polling handholding in half with longer default/max long-poll windows, structured per-reviewer completion counts (`completed_reviewers`/`total_reviewers`), and explicit `next_action` hints (`L6`, `L9`).
- Surface actionable timeout errors (`L1`), unambiguous schema descriptions (`L3`, `L9`), clear BAR probe semantics (`L5`), and recognizable multi-target saved report filenames (`L8`).

## 2. Verified Facts
- `[internal/config/config.go:114–138, 175–216]` — Built-in timeouts are `daytime=3m`, `gemini=3m`, `overnight=5m`, `ci=30s`. `Profile` and `RoleOverride` do not yet track whether `Timeout` was explicitly configured (unlike `RoleOverride.cliSupportsReadOnlyToolsSet` at `config.go:125`).
- `[internal/service/bootstrap.go:340–382, 528–660]` — `prepareReviewPanel` constructs providers before `stageWorkspace` (`line 653`) and `estimator.Estimate` (`line 658`); direct `--provider` bypasses `cfg.Profiles`. `orchestrator.go:484, 599, 707` reads `rc.Timeout` from `req.RoleProviders` (falling back to `req.Timeout`) into `InvokeRequest.Timeout`.
- `[internal/review/types.go:236–241, 345–348]` — `FlaggedOutput` has fields `{Stage, CharterID, Error, RawExcerpt}` (no `Reason` field). `Request.OnProgress` currently documents stage-transition-only emissions.
- `[internal/review/orchestrator.go:231–310, 432–651, 950–952]` — `runStage2` and `runStage3` currently cancel `stageCtx` on any `invokeWithRepair` error (including single-reviewer `provider.ErrTimeout` on initial or repair attempts). `ValidateStage4` (`validate.go:294–345`) requires `charter_coverage` for every `selectedCharterIDs` with status in `{covered, partial, gap, unrepairable}`.
- `[internal/review/orchestrator_test.go:999–1029, 1059–1118, 2505–2690]` — Existing tests assert fail-fast on Stage 2 repair timeout (`lines 999–1029`), use `provider.ErrTimeout` for fail-fast sibling join (`lines 1059–1118`), and assert exact 1-per-stage `OnProgress` slices (`lines 2505–2690`).
- `[internal/report/markdown.go:150–160]` — Currently emits a fenced ```` ```text ```` block for every `FlaggedOutput` even when `RawExcerpt == ""`.
- `[internal/mcpserver/jobs.go]` — Currently sets `defaultWaitSeconds = 30`, `maxWaitSeconds = 60`, and returns `{job_id, status, stage, message, elapsed_ms}` while running (no structured reviewer counts or `next_action` hint).
- `[internal/mcpserver/progress.go:58–87]` — Synchronous `progressEmitter` locks `p.mu` and ignores `prog <= p.lastProgress`.
- `[internal/mcpserver/save_report.go:99–136]` — `deriveReportLocation` hardcodes `stem = "review"` whenever `len(resolvedTargets) > 1`.
- `[internal/service/probe.go:51–62]` — `ProbeResult` returns `status`, `mode`, `provider`, `model`, `delivery`, `nonce_verified`, `duration_ms` with no `isolation_note`.

## 3. Prior Art & Unification Plan
- **Single timeout-resolution helper in `internal/service` (`L1`, fixes BAR `A-001`):** Define ONE pure function `ResolveEffectiveTimeout(base time.Duration, providerName string, explicit bool, tier estimator.ScopeTier) (effective time.Duration, warning string)` called by **both** `prepareReviewPanel` and `buildEstimateJSON`. Both paths share the exact same skip (`mock`), scale (`small: 3m`, `standard: 5m`, `large: 10m`), and explicit-below-floor warning logic.
- **Timeout provenance in `internal/config` (`L1`):** Follow the existing `cliSupportsReadOnlyToolsSet` pattern by adding unexported `timeoutSet bool` (with `TimeoutExplicitlySet() bool`) on `Profile` and `RoleOverride`, populated in `mergeTrustedConfig` and `applyCLIOverrides` and propagated through `Profile.ResolveRole`.
- **Reuse `FlaggedOutput` + deterministic Coverage Audit enforcement (`L2`, fixes BAR `A-002`):** Record timed-out Stage 2/3 reviewers as `FlaggedOutput{Stage, CharterID, Error, RawExcerpt}` and `Result.Warnings`, pass timed-out charter IDs (grouped by stage) explicitly into `BuildStage4UserPrompt`, and deterministically enforce `charter_coverage[id].status = "gap"` + a `blind_spots` entry for every Stage 2 timed-out charter in `orchestrator.go` after Stage 4 parsing.
- **Mutex-serialized progress & structured counts (`L6`, fixes BAR `A-004`):** Increment a plain `int` `doneCount` **inside** the same mutex critical section as `OnProgress` emission in `orchestrator.go` so counts can never be emitted out of order.

## 4. User Rulings
- **Q1:** Open a v2 Roadmap Epic organizing `L1`–`L22` into M7–M9 and start `/spec` on M7? → **Ruling:** Approved (`#9` Epic, `#10` M7, `#11` M8, `#12` M9).
- **Q2:** Reduce agent polling handholding and timeout friction in M7? → **Ruling:** Yes — raise default `large` timeout, lengthen default/max long-poll windows, and make `skeptics_get_review` self-guiding for coding agents.

## 5. What the User Gets
- **Scope-scaled default timeouts (`L1`):** When the user has not explicitly pinned a timeout (neither CLI/MCP `timeout` nor explicit `timeout:` in `config.yaml`), non-`mock` providers automatically scale their built-in default up to `3m` (`small`), `5m` (`standard`), or `10m` (`large`) — including `overnight` (`5m` → `10m` on `large`) and direct `--provider` invocations — while `mock`/`ci` (`30s`) is excluded. `skeptics_estimate` / `skeptics estimate` reports the post-scaling `effective_timeout` and warns **only** when an explicitly configured timeout is below the recommended floor for the detected scope tier.
- **Actionable timeout errors (`L1`):** Fatal timeouts (all Stage 2 reviewers failing with at least one timeout, or Stage 4 Adjudicator timing out) wrap `provider.ErrTimeout` and name the stage, charter(s), elapsed time, configured timeout, and the `timeout` knob to raise.
- **Graceful partial-panel degradation (`L2`):** If one or more Stage 2 or Stage 3 reviewers time out (on initial OR repair attempts) while the outer review `ctx` is still alive, surviving reviewers finish cleanly. Stage 2 timed-out charters are deterministically enforced as `"gap"` in Stage 4's `Coverage & Blind-Spot Audit` (plus `Warnings` and `Flagged / Unrepairable Outputs`); Stage 3-only timeouts are recorded in `Warnings` and `Flagged / Unrepairable Outputs` (leaving Stage 2 findings intact, even if all Stage 3 reviewers time out).
- **Cleaner, lower-chatter agent polling (`L6`, `L9`):** `skeptics_get_review` raises default `wait_seconds` to `45` (max `120`, cutting polling calls by 2–3x while staying safely under 3m host timeouts), returns structured `completed_reviewers` / `total_reviewers` alongside live `"K/N reviewers done"` messages, and includes a concise `next_action` hint.
- **Multi-target report filenames (`L8`):** Auto-saved multi-target reports keep the first target's sanitized stem (`<first-stem>-plus-N-<ts>.md`) instead of generic `review-<ts>.md`.
- **Clearer schemas & BAR probe output (`L3`, `L5`, `L9`):** Unambiguous per-call `timeout` wording + `isolation_note` on `ProbeResult`.

## 6. Design Outline

### 6.1 Timeout Provenance, Scope-Scaled Defaults & Estimate Warnings (`L1`)
- **Provenance (`internal/config`):**
  - Add `timeoutSet bool` + `TimeoutExplicitlySet() bool` on `Profile` and `RoleOverride`.
  - Set `timeoutSet = true` in `mergeTrustedConfig` when `pr.Timeout != nil` / `rr.Timeout != nil`, and in `applyCLIOverrides` when `cli.Timeout != 0`.
  - **Cross-provider inheritance rule (fixes BAR `A-006`):** In `Profile.ResolveRole`, same-provider roles inherit the parent's `Timeout` and `timeoutSet` when the role did not specify its own `timeout:`; cross-provider roles do **not** inherit parent `Timeout` or `timeoutSet` (they start with `timeoutSet = false` unless the role itself specifies `timeout:`).
  - Built-in profiles in `DefaultConfig()` (`daytime`, `gemini`, `overnight`, `ci`) have `timeoutSet = false`.
- **Single unified resolution helper (`internal/service`):**
  - `RecommendedTimeoutForScope(tier estimator.ScopeTier) time.Duration`: `ScopeSmall` → `3m`, `ScopeStandard` → `5m`, `ScopeLarge` → `10m`.
  - `ResolveEffectiveTimeout(base time.Duration, providerName string, explicit bool, tier estimator.ScopeTier) (effective time.Duration, warning string)`:
    - If `providerName == "mock"`: return `(base, "")` (never scales or warns).
    - Compute `recommended := RecommendedTimeoutForScope(tier)`.
    - If `!explicit`: if `base < recommended`, return `(recommended, "")`; else return `(base, "")`.
    - If `explicit`: never bump `base`; if `base > 0 && base < recommended`, return `(base, fmt.Sprintf("explicit timeout %s is below recommended %s for %s scope; consider raising --timeout / timeout", base, recommended, tier))`; else return `(base, "")`.
  - Immediately **after** `estimator.Estimate` in `prepareReviewPanel`, apply `ResolveEffectiveTimeout` to `panel.provCfg` and every active role (`panel.roleConfigs[rn]` + `panel.roleProviders[rn]`), collecting any warnings into `panel.timeoutWarnings` (deduplicated) so both `Review` and `buildEstimateJSON` use the exact same post-scaling timeout and warning list.
- **`EstimateJSON` & CLI `estimate` (`internal/service/estimate.go`, `internal/cli/estimate.go`):**
  - Add additive fields: `EffectiveTimeout string` (`json:"effective_timeout,omitempty"`) and `Warnings []string` (`json:"warnings,omitempty"`).
  - Print `Timeout: <effective_timeout>` and `Warnings:` in text `skeptics estimate`.

### 6.2 Graceful Degradation on Single-Reviewer Timeout & Rich Timeout Errors (`L1`, `L2`)
- **Per-reviewer timeout handling in `runStage2` and `runStage3` (`internal/review/orchestrator.go`):**
  - Measure `callStart := time.Now()` around each worker's `invokeWithRepair` call (and Stage 4's `invokeWithRepair` call). Format `cfgTimeout` as `rc.Timeout.String()` when `> 0`, else `"default"`.
  - When `invokeWithRepair` returns `err != nil` (from either initial OR repair attempt):
    - If `errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil && stageCtx.Err() == nil`:
      - Do **not** cancel `stageCtx`!
      - Record `slot{flagged: &FlaggedOutput{Stage: stage, CharterID: c.ID, Error: fmt.Sprintf("provider timeout after %s (configured timeout %s); raise timeout to allow more time", elapsed.Round(time.Millisecond), cfgTimeout), RawExcerpt: rawExcerpt}, timedOut: true}` (preserving `rawForRepair` on repair timeout; empty on initial timeout).
      - Log structured `diagLogger` timeout event and append a warning to `Result.Warnings`.
    - For all other errors (`ErrAuth`, `ErrIsolation`, `ErrTrustBoundary`, `ErrUnavailable`, outer `ctx` cancel), preserve fail-fast `handleWorkerError`.
- **Stage 2 all-failed error (`L1`):**
  - Track `timedOut bool` on each Stage 2 `slot` (no string matching).
  - When `len(validStage2Charters) == 0`: if one or more charters timed out, return an error wrapping `provider.ErrTimeout` naming `"stage2"`, the exact breakdown (`timed_out=[...]`, plus `unrepairable=[...]` if mixed), configured timeout, and `"raise timeout to allow more time"`. Otherwise preserve the existing unrepairable-output error.
- **Stage 3 all-timed-out behavior:**
  - If all Stage 3 reviewers time out (while `ctx.Err() == nil`), Stage 4 still runs with empty `stage3Challenges`, preserving all Stage 2 findings plus Stage 3 `FlaggedOutputs` and `Warnings`.
- **Stage 4 Coverage Audit enforcement & timeout error (`L1`, `L2`, fixes BAR `A-002`):**
  - Pass explicit `stage2TimedOut []string` and `stage3TimedOut []string` into `BuildStage4UserPrompt`, plus a prompt instruction in `BuildStage4SystemPrompt`.
  - **Deterministic post-Stage-4 guard in `orchestrator.go`:** For every charter ID in `stage2TimedOut`, overwrite `stage4Out.CoverageAudit.CharterCoverage[i].Status = "gap"` (and append a concise note if missing) and ensure a `"Charter <id> timed out in Stage 2"` entry exists in `BlindSpots` — guaranteeing accurate coverage even if the Adjudicator LLM marks it `"covered"`.
  - If `runStage4` fails with `provider.ErrTimeout` while `ctx.Err() == nil`, return a wrapped `provider.ErrTimeout` naming `stage=stage4`, `charter=adjudicator`, elapsed duration, configured timeout, and `"raise timeout to allow more time"`. *(Keeping partial/unadjudicated output on Stage 4 timeout is explicitly deferred to a future follow-up.)*
- **Markdown rendering polish (`internal/report/markdown.go`):**
  - When `strings.TrimSpace(f.RawExcerpt) == ""`, omit the empty fenced ```` ```text ```` block in `Flagged / Unrepairable Outputs`.

### 6.3 Live Per-Reviewer Progress & Low-Friction Agent Polling (`L6`, `L9`, fixes BAR `A-004`)
- Update `review.Request.OnProgress` doc comment (`internal/review/types.go`) to note mutex-serialized stage transitions and per-reviewer completion updates during Stage 2 and Stage 3.
- In `runStage2` and `runStage3`, guard a plain `int` `doneCount` **inside the same mutex** as `safeEmitProgress` so `"K/N reviewers done"` emissions are strictly monotonic and can never invert. Emit only on valid, flagged, or degraded-timeout completion when `stageCtx.Err() == nil`.
- **MCP `jobStore` & `skeptics_get_review` (`internal/mcpserver/jobs.go`):**
  - Raise `defaultWaitSeconds` from `30` → `45` and `maxWaitSeconds` from `60` → `120`.
  - Parse/track `completed_reviewers` and `total_reviewers` (int, `omitempty` when 0) alongside `stage` and `message` on `reviewJob`, and include a concise `next_action` field in the `"running"` JSON payload (e.g., `"Poll skeptics_get_review again with wait_seconds=45 (or up to 120 if your host timeout allows)."`).

### 6.4 Multi-Target Report Filename Stem (`L8`)
- In `internal/mcpserver/save_report.go` (`deriveReportLocation`):
  - For `len(resolvedTargets) > 1`: extract `firstStem` from `resolvedTargets[0]` via the same file/dir stem helper as `case 1` (sanitized to ASCII `[A-Za-z0-9._-]`, so byte length == rune length), build `suffix := fmt.Sprintf("-plus-%d", len(resolvedTargets)-1)`, truncate `firstStem` to `maxReportStemLen - len(suffix)` followed by `strings.TrimRight(firstStem, ".-")` (fallback `"review"` if empty), and return `firstStem + suffix`.

### 6.5 Schema Wording & BAR Probe Clarity (`L3`, `L5`, `L9`)
- `internal/mcpserver/server.go`:
  - `timeout`: `"Optional per-provider-call timeout (applies per reviewer per stage, Go duration e.g. '5m', '10m'; max 30m; default scales by scope tier: 3m small, 5m standard, 10m large)"`.
  - `wait_seconds`: `"Seconds to long-poll before returning running status (default 45, max 120, 0 for immediate status; use 30-45 for Claude Code or up to 90-120 for hosts with 3m+ tool timeouts)"`.
- `internal/cli/bootstrap.go`: clarify `--timeout` CLI flag help text to state per-provider-call semantics and scope-scaled default.
- `internal/service/probe.go`: add `IsolationNote string` (`json:"isolation_note,omitempty"`) to `ProbeResult` (BAR: explains empty workspace + CAR-only nonce; CAR: notes verified staged nonce readback).
- `docs/mcp.md`: document scope-scaled default timeouts (`3m`/`5m`/`10m`) and `45s`–`120s` long-poll guidance.

## 7. Agent Post-Brainstorm Decisions
- Raised `large` default timeout to `10m` (up from `8m`), raised `defaultWaitSeconds` to `45` and `maxWaitSeconds` to `120`, and added `completed_reviewers`/`total_reviewers`/`next_action` to `skeptics_get_review` to cut coding-agent polling chatter by 2–3x.
- Degrade gracefully on Stage 2/3 per-reviewer `provider.ErrTimeout` on both initial and repair attempts while keeping `ErrAuth`, `ErrIsolation`, `ErrTrustBoundary`, `ErrUnavailable`, and outer `ctx` cancellation fail-fast.

## 8. Scope / Out of Scope
- **In scope:** `L1`, `L2`, `L3`, `L5`, `L6`, `L8`, `L9` + agent polling ergonomics across `internal/config`, `internal/service`, `internal/review`, `internal/report`, `internal/mcpserver`, `internal/cli`, and `docs/mcp.md`.
- **Out of scope:** Partial/unadjudicated report emission on Stage 4 Adjudicator timeout (deferred), Stage 3 new-finding promotion & prompt/charter calibration (`M8 #11`), Estimator signal weighting & report title/table redesign (`M9 #12`).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Single `ResolveEffectiveTimeout` function shared by `prepareReviewPanel` and `buildEstimateJSON` (zero drift between estimate and run).
  - `Profile.TimeoutExplicitlySet()` / `RoleOverride.TimeoutExplicitlySet()` with explicit cross-provider inheritance rule.
  - Deterministic post-Stage-4 `charter_coverage[id].status = "gap"` + `BlindSpots` enforcement for Stage 2 timed-out charters.
  - Plain `int` `doneCount` incremented inside the `safeEmitProgress` mutex critical section (no out-of-order counts).
  - Multi-target stem truncation trims trailing `.-` after reserving `len(suffix)` bytes.
- **Tests:**
  - `internal/config/config_test.go`: `TimeoutExplicitlySet()` provenance for defaults (`false`), explicit YAML `timeout:` (`true`), CLI override (`true`), same-provider inheritance (`true`), and cross-provider non-inheritance (`false`).
  - `internal/service/service_test.go`:
    - `ResolveEffectiveTimeout` matrix (`small` 3m, `standard` 5m, `large` 10m, `overnight` 5m→10m on `large`, `ci`/`mock` unscaled at 30s, explicit `req.Timeout` and explicit YAML `timeout:` unscaled + warning).
    - Default `daytime` on `large` scope yields `effective_timeout = "10m0s"` and zero warnings.
    - **End-to-end non-mock recording fake provider test (fixes BAR `A-003`):** asserts the actual `InvokeRequest.Timeout` received on Stage 2, 3, and 4 calls for default provider, per-role provider, and direct `--provider` on `large` scope!
    - `ProbeResult.IsolationNote` in BAR & CAR.
  - `internal/review/orchestrator_test.go`:
    - Update `TestRun_FailFastConcurrencyAndSiblingJoin` to use fatal `provider.ErrAuth`.
    - Update Stage 2 repair-timeout test to verify graceful degradation to `FlaggedOutput` with `RawExcerpt` preserved (plus fatal `ErrAuth` during repair still fails fast).
    - Update `TestRun_OnProgressOrderAndSkipAndNilSafe` to verify deduplicated stage transitions + strictly monotonic `"K/N reviewers done"` counts under concurrency.
    - Add tests for: single Stage 2 timeout degrading cleanly **including mock Adjudicator returning `"covered"` being deterministically overwritten to `"gap"`**; mixed Stage 2 all-failed wrapping `provider.ErrTimeout`; single and all Stage 3 timeouts still completing Stage 4; Stage 4 timeout wrapping `provider.ErrTimeout` with stage/charter/elapsed/`timeout` hint; outer `ctx` cancel still failing fast.
  - `internal/report/report_test.go`: empty `RawExcerpt` omits empty fenced code block.
  - `internal/mcpserver/jobs_test.go`: multi-target `saveReviewReport` (files, dirs, long stems, empty-sanitizing stems), `wait_seconds` `[0, 120]` bounds + default `45`, and `skeptics_get_review` returning `completed_reviewers`, `total_reviewers`, and `next_action`.

## 10. Definition of Done
- [ ] A large (~200+ KB) BAR review run with default settings automatically sends a 10-minute per-call timeout to Stage 2, 3, and 4 provider invocations (no longer dying at 3m0s), and `skeptics_estimate` reports the post-scaling `effective_timeout` and warns only when an explicitly configured timeout is too tight for the scope tier.
- [ ] When a single reviewer times out in Stage 2 (initial or repair), the review completes with surviving reviewers and deterministically marks that charter `"gap"` in the Coverage Audit (plus `Warnings` and `Flagged / Unrepairable Outputs`); Stage 3 timeouts complete Stage 4 cleanly with `Warnings` and `Flagged / Unrepairable Outputs`.
- [ ] Fatal timeouts (all Stage 2 reviewers or Stage 4) wrap `provider.ErrTimeout` and clearly name the stage, charter(s), elapsed time, configured timeout, and `timeout` knob.
- [ ] Coding agents polling `skeptics_get_review` require 2–3x fewer polls (`default 45s`, `max 120s`) and receive structured `completed_reviewers`/`total_reviewers` counts plus a `next_action` hint.
- [ ] Multi-target saved reports preserve the first target's stem (`<first-stem>-plus-N-<ts>.md`), and `skeptics_probe` BAR output clearly explains why `delivery: "none"` and `nonce_verified: false` are expected.
