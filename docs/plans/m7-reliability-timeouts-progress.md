# Plan: M7 — Reliability, Timeouts, Graceful Degradation & Progress UX

- **Spec:** [m7-reliability-timeouts-progress.md](../specs/m7-reliability-timeouts-progress.md)
- **Issue / Epic:** `#10` (Parent: `#9`)
- **Status:** `Approved`
- **Base SHA:** `9e0e5ae` (recorded before Stage 1 so Stage 4 CAR reviews `9e0e5ae..HEAD`)

## Overview & Unification Targets
This plan implements M7 (`#10`) in 4 discrete Red/Green/Refactor stages, with **real, non-tautological A/B measurements** across 3 dimensions:
1. **Stage 1:** Timeout provenance (`TimeoutExplicitlySet()`) in `internal/config` (including CLI `--timeout` propagation to all roles) + unified `ResolveEffectiveTimeout` in `internal/service` (surfacing warnings on **both** `Estimate` and `Review`) + per-role `Timeout` in `EstimateJSON` + `ProbeResult.IsolationNote` + CLI `estimate`/`--timeout` updates.
2. **Stage 2:** Quorum-guarded graceful timeout degradation (`>= ceil(N/2)` valid Stage 2 reviewers) + unified `enforceDegradationAudit(audit, s2TimedOut, s3TimedOut)` + rich `provider.ErrTimeout` messages + typed `review.ProgressEvent{Stage, Message, Completed, Total, TimedOut}` (zero string parsing!) in `internal/review` + empty `RawExcerpt` fence omission in `internal/report`.
3. **Stage 3:** Low-chatter MCP long-polling (`defaultWaitSeconds = 45`, `maxWaitSeconds = 120`, typed `completed_reviewers`/`total_reviewers`/`timed_out_reviewers`/`next_action`) + multi-target filename stem (`<first-stem>-plus-N-<ts>.md`) + schema wording updates in `internal/mcpserver` + `docs/mcp.md`.
4. **Stage 4:** Real A/B quantitative verification (real `handleGetReview` long-poll handler with fake clock + real 6-reviewer `review.Run` degraded retention + live zero-override DOGMud 227 KB 2-target run), interim local commit + full-milestone **Council of Skeptics CAR** review over `9e0e5ae..HEAD` (verifying all M7 files are in the diff), rebuild `skeptics.exe`, push, and close `#10`.

**Shared helpers reused/unified:**
- `service.ResolveEffectiveTimeout(base, providerName, explicit, tier) (time.Duration, string)` — single source of truth called by BOTH `prepareReviewPanel` (for `Review` + `Result.Warnings`) and `buildEstimateJSON` (for `EstimateJSON`).
- `config.Profile.TimeoutExplicitlySet()` / `RoleOverride.TimeoutExplicitlySet()` — mirrors `cliSupportsReadOnlyToolsSet`.
- `review.ProgressEvent` — single typed progress struct shared across `internal/review`, `internal/service`, and `internal/mcpserver` (eliminating string parsing).
- `enforceDegradationAudit(audit, s2TimedOut, s3TimedOut)` — single deterministic post-Stage-4 Coverage Audit helper.

---

## Stage 1: Timeout Provenance (`internal/config`), Unified Scaling & Probe Clarity (`internal/service`, `internal/cli`)
**Files touched:** `internal/config/{config.go,load.go,config_test.go,context.md}`, `internal/service/{bootstrap.go,estimate.go,review.go,probe.go,service_test.go,context.md}`, `internal/cli/{bootstrap.go,estimate.go,context.md}`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `Profile.timeoutSet bool` + `Profile.TimeoutExplicitlySet() bool` and `RoleOverride.timeoutSet bool` + `RoleOverride.TimeoutExplicitlySet() bool`.
     - `mergeTrustedConfig` sets `timeoutSet = true` when `pr.Timeout != nil` / `rr.Timeout != nil`.
     - `applyCLIOverrides` sets `timeoutSet = true` on the profile AND on **every** role in `p.Roles` (including cross-provider roles!) whenever `cli.Timeout != 0` (fixes BAR `A-005`).
     - `Profile.ResolveRole`: same-provider role inherits parent's `Timeout` and `timeoutSet` when role didn't set its own `timeout:`; cross-provider role does **not** inherit parent `Timeout` or `timeoutSet` unless `applyCLIOverrides` or the role itself set `timeout:`.
     - `service.RecommendedTimeoutForScope(tier estimator.ScopeTier) time.Duration`: `ScopeSmall` → `3m`, `ScopeStandard` → `5m`, `ScopeLarge` → `10m` *(grounded in DOGMud `L6` data: 227 KB Stage 2 took `220s`, Stage 3 `140s`, Stage 4 `41s` — `10m` provides ~2.7x headroom)*.
     - `service.ResolveEffectiveTimeout(base time.Duration, providerName string, explicit bool, tier estimator.ScopeTier) (time.Duration, string)`:
       - `providerName == "mock"` → `(base, "")`
       - `!explicit` → `max(base, recommended)` with `""` warning
       - `explicit` → `(base, warning)` if `base > 0 && base < recommended`, else `(base, "")`
     - Post-estimate in `prepareReviewPanel`: apply `ResolveEffectiveTimeout` to `panel.provCfg`, `panel.roleConfigs[rn]`, and `panel.roleProviders[rn]`, storing deduplicated `panel.timeoutWarnings`.
     - **Review-path warning consumption (fixes BAR `A-007`):** Pass `panel.timeoutWarnings` into `review.Request.InitialWarnings` (prepended to `Result.Warnings` and logged to `stderr`) so `skeptics review` and `skeptics_start_review` surface explicit-timeout-too-low warnings even when `estimate` wasn't run first.
     - `EstimateJSON`: additive `EffectiveTimeout string` (`json:"effective_timeout,omitempty"`), `Warnings []string` (`json:"warnings,omitempty"`), and per-role `Timeout string` (`json:"timeout,omitempty"`) on `EstimateSelectionJSON` (selected reviewers + adjudicator, fixes BAR `A-005`). CLI `estimate.go` prints `Timeout: <effective_timeout>` and `Warnings:`.
     - `ProbeResult`: additive `IsolationNote string` (`json:"isolation_note,omitempty"`).
   - **Failing tests to write:**
     - `internal/config/config_test.go`: `TestTimeoutExplicitlySetProvenance` (built-in defaults `false`, explicit YAML `true`, CLI `--timeout` override sets `true` on profile AND cross-provider roles, same-provider role inheritance `true`, cross-provider role non-inheritance `false` without CLI override).
     - `internal/service/service_test.go`:
       - `TestResolveEffectiveTimeoutMatrix` (`small` 3m, `standard` 5m, `large` 10m, `overnight` 5m→10m on `large`, `mock`/`ci` unscaled 30s, explicit `< recommended` warns without bumping, explicit `0` handled cleanly, default `daytime` on `large` gives `10m0s` + 0 warnings).
       - `TestReviewAppliesScaledTimeoutToNonMockProvider`: recording fake provider (`Name() == "claude"`) injected via `Service.ProviderFactory` on a `large` target (>128 KiB), asserting `InvokeRequest.Timeout == 10 * time.Minute` on Stage 2, 3, and 4 calls for default profile, per-role provider, and direct `--provider claude` — AND asserting explicit `timeout: 3m` surfaces the warning in `Result.Warnings` on `Service.Review`!
       - `TestProbeIsolationNote`: BAR and CAR `IsolationNote` assertions.

2. **Deliberate Break / Stress Check**
   - Temporarily skip updating `panel.roleProviders[rn].Timeout` (updating only `panel.provCfg.Timeout`) → confirm `TestReviewAppliesScaledTimeoutToNonMockProvider` catches stale `3m` on Stage 2/3/4 `InvokeRequest.Timeout`; restore.

3. **Green (Minimal Implementation)**
   - Implement provenance in `internal/config`, unified scaling + estimate/review warnings + probe note in `internal/service`, and CLI text/help updates in `internal/cli`.
   - Run: `go vet ./... && go test -count=1 ./internal/config/... ./internal/service/... ./internal/cli/...`.

4. **Refactor & Stage Exit**
   - Update `internal/config/context.md`, `internal/service/context.md`, and `internal/cli/context.md`.

---

## Stage 2: Quorum-Guarded Timeout Degradation, Typed `ProgressEvent` & Coverage Enforcement (`internal/review`, `internal/report`)
**Files touched:** `internal/review/{types.go,orchestrator.go,prompts.go,orchestrator_test.go,context.md}`, `internal/report/{markdown.go,report_test.go,context.md}`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - **Typed `ProgressEvent` (fixes BAR `A-003`):**
       ```go
       type ProgressEvent struct {
           Stage     string
           Message   string
           Completed int // reviewers completed cleanly (valid or flagged, excluding timed-out)
           Total     int // total reviewers in current stage (0 for stage transitions)
           TimedOut  int // reviewers timed out in current stage
       }
       ```
       Update `review.Request.OnProgress` (and `service.ReviewRequest.OnProgress`) to `func(ProgressEvent)` so `internal/mcpserver` reads `Completed`, `Total`, and `TimedOut` directly with zero string parsing!
     - `review.Request.InitialWarnings []string`: seeded into `Result.Warnings` alongside manifest/inline warnings.
     - `runStage2` and `runStage3` measure `callStart := time.Now()` per worker and track `timedOut bool` on `slot`.
     - `invokeWithRepair` preserves `rawForRepair` on repair-attempt timeout so `FlaggedOutput.RawExcerpt` retains the invalid payload while initial-call timeout sets `RawExcerpt: ""`.
     - Single-reviewer degradation triggers **only** when `errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil && stageCtx.Err() == nil`; `ErrAuth`, `ErrIsolation`, `ErrTrustBoundary`, `ErrUnavailable`, and outer `ctx` cancel remain strictly fail-fast.
     - **Stage 2 quorum guard (fixes BAR `A-001`):** Define `minQuorum := (len(req.Charters) + 1) / 2` (`ceil(N/2)`: 1→1, 2→1, 3→2, 4→2, 6→3). If `len(validStage2Charters) < minQuorum` (including `0`):
       - If any Stage 2 charter timed out, fail with wrapped `provider.ErrTimeout` naming `"stage2"`, quorum (`valid/total < minQuorum`), exact `timed_out=[...]` (+ `unrepairable=[...]` if mixed), configured timeout, and `"raise timeout to allow more time"`.
       - Otherwise preserve the existing unrepairable-output error.
     - **Stage 3 all-timed-out:** If all Stage 3 reviewers time out (`ctx.Err() == nil`), Stage 4 still runs with empty `stage3Challenges`, preserving Stage 2 findings + prominent `Result.Warnings` ("all Stage 3 challengers timed out; challenge round skipped") + `FlaggedOutputs`.
     - **Unified `enforceDegradationAudit(audit *CoverageAudit, s2TimedOut, s3TimedOut []string)` (fixes BAR `A-008`):**
       - Deterministically ensures every `id` in `s2TimedOut` has `Status = "gap"` in `audit.CharterCoverage` (inserting an entry if missing, never panicking on nil/empty slices) and a `"Charter <id> timed out in Stage 2"` entry in `audit.BlindSpots`.
       - For `s3TimedOut`, deterministically adds a `"Charter <id> timed out in Stage 3"` (or `"All Stage 3 challengers timed out"`) entry in `audit.BlindSpots`.
     - Stage 4 timeout (`ctx.Err() == nil`): wraps `provider.ErrTimeout` naming `stage=stage4`, `charter=adjudicator`, elapsed duration, configured timeout, and `"raise timeout to allow more time"`.
     - Mutex-serialized progress counter: plain `int` `completedCount` and `timedOutCount` incremented **inside** the `safeEmitProgress` mutex critical section (only when `stageCtx.Err() == nil`), emitting `ProgressEvent{Stage, Message, Completed, Total, TimedOut}`.
     - `report.RenderMarkdown`: omit empty fenced ```` ```text ```` block when `strings.TrimSpace(f.RawExcerpt) == ""`.
   - **Failing tests to write (`internal/review/orchestrator_test.go`, `internal/report/report_test.go`):**
     - Update `TestRun_FailFastConcurrencyAndSiblingJoin` to use fatal `provider.ErrAuth`.
     - Update Stage 2 repair-timeout test to assert graceful degradation to `FlaggedOutput` with `RawExcerpt` preserved; add sibling test proving `provider.ErrAuth` during repair still fails fast.
     - Update `TestRun_OnProgressOrderAndSkipAndNilSafe` to assert deduplicated stage transitions + strictly monotonic `ProgressEvent.Completed`/`Total`/`TimedOut` under concurrency.
     - `TestRun_SingleStage2TimeoutDegradesAndEnforcesCoverageGap`: 1 of 3 reviewers times out, mock Adjudicator returns `"covered"` → review succeeds, `CharterCoverage` deterministically overwritten to `"gap"`, `BlindSpots` populated, `ProgressEvent.TimedOut == 1`. Also test `enforceDegradationAudit` when Adjudicator omits the charter entry completely.
     - `TestRun_Stage2QuorumFailure`: 5 of 6 (and 2 of 3) Stage 2 reviewers time out → fails with wrapped `provider.ErrTimeout` naming quorum and timed-out IDs (fixes BAR `A-001`!).
     - `TestRun_Stage2AllFailedMixed`: 1 timeout + 1 unrepairable wraps `provider.ErrTimeout` with exact breakdown.
     - `TestRun_Stage3SingleAndAllTimeoutsCompleteStage4`: Stage 4 runs, `BlindSpots` deterministically records Stage 3 timeout(s), and `Warnings` notes skipped challenge round when all time out.
     - `TestRun_Stage4TimeoutRichError` and `TestRun_OuterCancelDoesNotDegrade`.
     - **A/B #2 Real Work-Retention Test (`TestABDegradedPanelWorkRetention` in `internal/review`):** Runs real 6-reviewer `review.Run` where 1 reviewer times out (`5/6` = `83.3%` findings preserved, deterministic `"gap"` recorded) vs. 1 reviewer hitting fatal `ErrAuth` (`0/6` preserved), proving real degradation retention in `orchestrator.go` (fixes BAR `A-004`).
     - `internal/report/report_test.go`: `TestRenderMarkdown_FlaggedEmptyExcerptOmitsFence`.

2. **Deliberate Break / Stress Check**
   - Temporarily disable `enforceDegradationAudit` → confirm `TestRun_SingleStage2TimeoutDegradesAndEnforcesCoverageGap` fails; restore.
   - Temporarily remove Stage 2 quorum check (`len(validStage2Charters) < minQuorum` → `== 0`) → confirm `TestRun_Stage2QuorumFailure` fails on 5-of-6 timeout; restore.

3. **Green (Minimal Implementation)**
   - Implement Stage 2 changes in `internal/review` and `internal/report`, and update `internal/service/review.go` & `internal/mcpserver` callers of `OnProgress` to `review.ProgressEvent`.
   - Run: `go vet ./... && go test -count=1 ./internal/review/... ./internal/report/... ./internal/service/...`.

4. **Refactor & Stage Exit**
   - Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 3: Low-Chatter MCP Long-Polling, Real Poll A/B Benchmark & Multi-Target Filenames (`internal/mcpserver`, `docs/mcp.md`)
**Files touched:** `internal/mcpserver/{jobs.go,save_report.go,server.go,progress.go,jobs_test.go,context.md}`, `docs/mcp.md`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `jobs.go`: `defaultWaitSeconds = 45`, `maxWaitSeconds = 120`, plus injectable `waitStep` / `waitScale` test hook (default `time.Second`, e.g., `time.Millisecond` in A/B benchmark tests so a simulated 400s run executes through the **real** `handleGetReview` long-poll loop in ~400ms!).
     - Store `completedReviewers`, `totalReviewers`, `timedOutReviewers` directly from `review.ProgressEvent` (resetting counts when `ev.Stage != job.stage`), and emit them + `next_action` in `skeptics_get_review`'s `"running"` JSON payload.
     - `save_report.go`: for `len(resolvedTargets) > 1`, extract `firstStem` from `resolvedTargets[0]` (file or dir), build `suffix := fmt.Sprintf("-plus-%d", len(resolvedTargets)-1)`, truncate `firstStem` to `maxReportStemLen - len(suffix)` + `strings.TrimRight(firstStem, ".-")` (fallback `"review"`), return `firstStem + suffix`.
     - `server.go`: update `timeout` and `wait_seconds` schema descriptions (`L3`, `L9`, noting clients with shorter host timeouts should pass smaller `wait_seconds`, addressing BAR `A-011`).
   - **Failing tests to write (`internal/mcpserver/jobs_test.go`):**
     - `TestAsyncValidationGuards`: update upper bound from `61` → `121` (`120` accepted, `121` & `-1` rejected with `[validation]`).
     - `TestAsyncGetReviewStructuredProgressAndNextAction`: verifies `completed_reviewers`, `total_reviewers`, `timed_out_reviewers`, and `next_action` populated directly from `review.ProgressEvent`.
     - `TestSaveReviewReport`: multi-target files, directory first target, 90-char stem truncation preserving `-plus-1` without trailing `--`, empty-sanitizing stem `"!!!"` → `review-plus-1-<ts>.md`.
     - **A/B #1 Real Long-Poll Handler Benchmark (`TestABRealLongPollReduction` — fixes BAR `A-004`):** Drives the **real** `handleStartReview` + `handleGetReview` MCP RPCs with `waitScale = time.Millisecond` against a fake backend taking `400` simulated seconds while emitting 6 `ProgressEvent`s during Stage 2 and 6 during Stage 3! Counts actual `skeptics_get_review` RPC round-trips for:
       - Baseline M6.1 (`wait_seconds: 30`)
       - M7 default (`wait_seconds` omitted → `45`)
       - M7 long (`wait_seconds: 90` and `wait_seconds: 120`)
       Asserts that progress updates do **not** cause premature poll wakeups and that M7 cuts real RPC round-trips by `>= 50%` (`wait_seconds: 90`/`120` vs. baseline `30s`) and `>= 30%` even at the `45s` default!

2. **Deliberate Break / Stress Check**
   - Temporarily set `maxWaitSeconds = 60` → confirm `wait_seconds: 120` test fails; restore `120`.
   - Temporarily remove `strings.TrimRight(firstStem, ".-")` after truncation → confirm long-stem boundary test catches `foo--plus-1`; restore.

3. **Green (Minimal Implementation)**
   - Implement Stage 3 changes in `internal/mcpserver` and update `docs/mcp.md`.
   - Run: `go vet ./... && go test -count=1 ./internal/mcpserver/... ./internal/cli/...`.

4. **Refactor & Stage Exit**
   - Update `internal/mcpserver/context.md`.

---

## Stage 4: Live DOGMud A/B Verification, Interim Commit + Full-Milestone Council CAR Review & Ship
1. **Build, Install & Full Test Suite:**
   - `go vet ./...` (Windows + `GOOS=linux GOARCH=amd64 go vet ./...`)
   - `go test -count=1 ./...`
   - `go install ./cmd/skeptics`
2. **Real A/B Quantitative Verification (3 Ways):**
   - **Way 1 (Real long-poll handler A/B):** Run `go test -count=1 -v -run TestABRealLongPollReduction ./internal/mcpserver/...` and record exact measured RPC poll counts (`30s` vs. `45s` vs. `90s` vs. `120s`).
   - **Way 2 (Real 6-reviewer degraded work-retention A/B):** Run `go test -count=1 -v -run TestABDegradedPanelWorkRetention ./internal/review/...` and record retained coverage (`5/6` vs. `0/6`).
   - **Way 3 (Live zero-override DOGMud 227 KB 2-target A/B — fixes BAR `A-006`):**
     - Run `skeptics estimate --target <DOGMud-plan> --target <DOGMud-spec>` → verify `scope_tier: large`, `effective_timeout: 10m0s`, `0` warnings.
     - Run a live MCP client (`CommandTransport` against `skeptics mcp --save-reports=false`) calling `skeptics_start_review` with **zero manual `timeout` override** on DOGMud's actual 227 KB 2-target plan+spec (`max_reviewers: 3`, `mode: "bar"`) and polling `skeptics_get_review(wait_seconds: 90)` until complete — recording:
       - Manual timeout overrides needed (`0` vs. `1` in baseline)
       - Actual `skeptics_get_review` poll count vs. baseline (`5–14` polls)
       - Live structured `completed_reviewers`/`total_reviewers` transitions observed
       - Per-stage durations vs. the `10m` default timeout.
3. **Interim Commit + Full-Milestone Council CAR Review (New SOP — fixes BAR `A-002`):**
   - Commit M7 changes locally on `master` (unpushed).
   - Verify `git diff --name-only 9e0e5ae..HEAD` matches all M7 touched files.
   - Run **Council of Skeptics CAR** (`skeptics review --mode car --repo . --diff 9e0e5ae..HEAD`) against the complete M7 diff.
   - Address any actionable Findings or substantive Concerns (amending or adding a follow-up commit and re-running `go vet`/`go test`/`go install`).
4. **Ship:**
   - Push `master` to `origin` and close GitHub Issue `#10` with the A/B numbers and CAR summary.

## Adversarial Review Log
- **Council of Skeptics BAR on Plan (`2m56s`, 8 Findings, 3 Concerns, 0 Dismissed) — All addressed:**
  - `A-001` (High): Added Stage 2 quorum guard (`ceil(N/2)` valid reviewers) + separate `completed`/`timed_out` counts.
  - `A-002` (High): Pinned Base SHA `9e0e5ae` and moved local commit before Stage 4 CAR (`--diff 9e0e5ae..HEAD`) with diff-file verification.
  - `A-003` (Med): Replaced formatted progress strings with typed `review.ProgressEvent{Stage, Message, Completed, Total, TimedOut}` (zero string parsing).
  - `A-004` (Med): Replaced arithmetic A/B with real `handleGetReview` long-poll RPC test (`waitScale = time.Millisecond`) and moved degraded work-retention A/B into `internal/review`.
  - `A-005` (Med): Extended `applyCLIOverrides` to mark `timeoutSet = true` on all roles (incl. cross-provider) and added per-role `Timeout` to `EstimateSelectionJSON`.
  - `A-006` (Med): Made a live zero-override DOGMud 227 KB 2-target run a Stage 4 verification gate, grounded `10m` in `L6` data (`220s` Stage 2).
  - `A-007` (Low): Wired `panel.timeoutWarnings` into `review.Request.InitialWarnings` → `Result.Warnings` so warnings surface on `review` / `skeptics_start_review` too.
  - `A-008` (Low): Unified `enforceDegradationAudit(audit, s2TimedOut, s3TimedOut)` handling both Stage 2 (`"gap"`, inserting missing entries) and Stage 3 (`BlindSpots`).
  - `A-009`–`A-011` (Concerns): Noted Stage 4 partial recovery as out of scope, documented host timeout guidance in `wait_seconds` schema description.
- **Findings disputed:** None.
