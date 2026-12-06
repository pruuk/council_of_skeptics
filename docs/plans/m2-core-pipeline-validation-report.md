# Plan: M2 — Core 5-Stage Pipeline, Schema Validation & Markdown Report

- **Spec:** [docs/specs/m2-core-pipeline-validation-report.md](../specs/m2-core-pipeline-validation-report.md)
- **Issue / Epic:** `#3` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan builds M2 in 6 discrete, independently reviewable Red/Green/Refactor stages with **zero new external `go.mod` dependencies**:
1. **Stage 1:** Exit-code extension (`secerr.ErrFindingsThreshold` → `4`) & exported `provider.MaxClaudeFlagBytes` (`internal/secerr`, `internal/provider`).
2. **Stage 2:** Declarative YAML charter loader & 5 Core embedded charters (`internal/charter`).
3. **Stage 3:** Portable minified JSON Schemas, semantic validators, per-call untrusted-data framing & prompt builders (`internal/review`).
4. **Stage 4:** Parallel Stages 2–4 orchestrator, 1-retry schema repair, `NormalizeResult` & fail-fast diagnostics (`internal/review`).
5. **Stage 5:** Safe deterministic 3-tier Markdown renderer, `schema_version: 1` JSON artifact & `--fail-on` evaluator (`internal/report`).
6. **Stage 6:** CLI bootstrap/flag/provider unification, N-scaling stage-aware `--profile ci` mock & `skeptics review` subcommand (`internal/cli`).

**Package dependency graph (strictly acyclic):**
`cmd/skeptics` → `internal/cli` → `{internal/config, internal/evidence, internal/provider, internal/charter, internal/review, internal/report, internal/secerr}`;
`internal/report` → `{internal/review, internal/evidence, internal/secerr}`;
`internal/review` → `{internal/charter, internal/evidence, internal/provider, internal/secerr}`;
`internal/charter`, `internal/config`, `internal/evidence`, `internal/provider` depend only on `internal/secerr` and stdlib/`yaml.v3`/`doublestar`/`jsonschema`.

**Shared helpers & unification targets:**
- `internal/secerr.ExitCode` — Single exit-code mapper extended with `ErrFindingsThreshold` (`4`).
- `internal/provider.MaxClaudeFlagBytes` & `ValidateJSON` — Single 24 KiB budget constant and `jsonschema/v6` validator reused across all Stage 2/3/4 prompts and schemas.
- `internal/review.NormalizeResult` — Single idempotent canonical sorter and `A-001..` ID assigner called in `orchestrator.Run` and defensively in `report.RenderMarkdown`/`report.RenderJSON`.
- `internal/review/framing.go` — Single 128-bit randomized untrusted-data delimiter helper + UTF-8-safe truncation + Claude envelope extraction helper shared across CAR manifests, Stage 2/3/4 packets, repair prompts, and `FlaggedOutput` excerpts.
- `internal/cli/bootstrap.go` — Unified `stageFlags` (register/validate/stageWorkspace), `providerFlags` (register/validate/resolveProviderConfig reading `config.DefaultConfig().Profiles[...]`), and `loadTwoPhaseConfig` (with explicit `allowRepoConfig` policy) shared by `stage`, `probe`, and `review`.

---

## Stage 1: Exit-Code Extension & Exported Provider Budget Constant
**Files touched:** `internal/secerr/errors.go`, `internal/secerr/errors_test.go`, `internal/secerr/context.md`, `internal/provider/claude.go`, `internal/provider/claude_test.go`, `internal/provider/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - `secerr.ErrFindingsThreshold` sentinel mapped to exit code `4` with strict precedence: `nil (0)` → `ErrInterrupted (130)` → `ErrTrustBoundary|ErrIsolation (3)` → `ErrValidation (2)` → `ErrFindingsThreshold (4)` → fallback `1`.
     - Export `provider.MaxClaudeFlagBytes = 24 << 10` and verify `validateClaudeArgs` uses it directly (no duplicated constant).
   - Failing tests:
     - `internal/secerr/errors_test.go`: bare/wrapped `ErrFindingsThreshold` → `4`; `errors.Join(ErrValidation, ErrFindingsThreshold)` → `2`; `errors.Join(ErrTrustBoundary, ErrFindingsThreshold)` → `3`; `errors.Join(ErrInterrupted, ErrFindingsThreshold)` → `130`; `errors.Join(errors.New("io"), ErrFindingsThreshold)` → `4`; distinctness from all other sentinels.
     - `internal/provider/claude_test.go`: assert `provider.MaxClaudeFlagBytes == 24<<10` and that payloads of size `MaxClaudeFlagBytes + 1` fail `validateClaudeArgs`.
   - Interface / pseudocode:
     ```go
     // internal/secerr/errors.go
     var ErrFindingsThreshold = errors.New("findings threshold exceeded")

     func ExitCode(err error) int {
         // nil -> 0, ErrInterrupted -> 130, ErrTrustBoundary|ErrIsolation -> 3,
         // ErrValidation -> 2, ErrFindingsThreshold -> 4, else -> 1
     }

     // internal/provider/claude.go
     const MaxClaudeFlagBytes = 24 << 10
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily check `ErrFindingsThreshold` *before* `ErrValidation` in `ExitCode`, run `go test ./internal/secerr`, and confirm the precedence test fails. Restore.
3. **Green (Minimal Implementation)**
   - Add `ErrFindingsThreshold` and `ExitCode` branch in `internal/secerr/errors.go`.
   - Rename `maxClaudeFlagBytes` → `MaxClaudeFlagBytes` in `internal/provider/claude.go`.
   - Pass command: `go vet ./internal/secerr ./internal/provider && go test -count=1 ./internal/secerr ./internal/provider`
4. **Refactor & Stage Exit**
   - Update `internal/secerr/context.md` and `internal/provider/context.md`.

---

## Stage 2: Declarative Charter Loader & 5 Core Embedded Charters
**Files touched:** `internal/charter/charter.go`, `internal/charter/load.go`, `internal/charter/charter_test.go`, `internal/charter/context.md`, `internal/charter/builtin/{intent-requirements,ruleset-compliance,architecture-anti-sprawl,hostile-generalist,test-integrity}.yaml`

1. **Red (Tests & Guards First)**
   - Guards:
     - Typed enums `Group` (`core`, `specialist`) and `TargetKind` (`both`, `code`, `spec`) with `Validate()`.
     - Strict YAML decoding via `yaml.Decoder` with `KnownFields(true)`: map empty/comment-only YAML (`io.EOF` on first `Decode`) to `secerr.ErrValidation`, and reject unknown fields or multi-document YAML (`---`) with `secerr.ErrValidation`.
     - `Charter.Validate()`: `id` matches `^[a-z0-9-]+$`, non-whitespace `name`, `mission`, `key_question`, valid `group`/`targets`, non-empty `exclusions` and `checklist` (rejecting any blank/whitespace-only item).
     - `LoadBuiltins()` loads all 5 Core embedded charters in deterministic roster order (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`) with zero duplicate IDs.
     - `Select(builtins, mode, requestedIDs)`:
       - Explicit `switch mode`: accepts ONLY `"bar"` or `"car"`, returning `secerr.ErrValidation` on `""` or any unknown mode.
       - Empty `requestedIDs`: returns all built-in charters compatible with `mode` (`bar` → `targets ∈ {both, spec}` = 4 charters; `car` → `targets ∈ {both, code}` = 5 charters).
       - Non-empty `requestedIDs`: rejects empty/unknown IDs (`secerr.ErrValidation`), rejects `test-integrity` (`targets: code`) in `bar` mode (`secerr.ErrValidation`), deduplicates preserving built-in roster order.
   - Failing tests in `internal/charter/charter_test.go`:
     - Embedded 5 Core charters load cleanly; `hostile-generalist` carries non-empty `Stage3Guidance`; `test-integrity` has `Targets == TargetCode`.
     - Strict YAML rejection: empty/comment-only YAML, multi-doc YAML, unknown field, invalid `id` slug (`Upper_Case`), invalid `group`/`targets`, empty `checklist`/`exclusions`, blank item inside `checklist`/`exclusions`, missing `mission`.
     - `Select` matrix: default BAR (4), default CAR (5), invalid/empty `mode` → `ErrValidation`, explicit subset deduplicated in roster order, unknown ID → `ErrValidation`, `test-integrity` in BAR → `ErrValidation`.
   - Interface / pseudocode:
     ```go
     package charter

     type Charter struct {
         ID                string     `yaml:"id"`
         Name              string     `yaml:"name"`
         Group             Group      `yaml:"group"`
         Targets           TargetKind `yaml:"targets"`
         Mission           string     `yaml:"mission"`
         KeyQuestion       string     `yaml:"key_question"`
         Exclusions        []string   `yaml:"exclusions"`
         ActivationSignals []string   `yaml:"activation_signals,omitempty"`
         Checklist         []string   `yaml:"checklist"`
         Stage3Guidance    string     `yaml:"stage3_guidance,omitempty"`
     }

     func ParseYAML(data []byte) (Charter, error)
     func LoadBuiltins() ([]Charter, error)
     func Select(builtins []Charter, mode string, requested []string) ([]Charter, error)
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily remove `dec.KnownFields(true)` in `ParseYAML` and remove the `Targets == TargetCode` BAR guard in `Select`; verify `charter_test.go` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Author the 5 concise, high-signal YAML charters under `internal/charter/builtin/` aligned with `docs/prd.md` §6.
   - Implement `ParseYAML`, `LoadBuiltins` (`//go:embed builtin/*.yaml`), and `Select`.
   - Pass command: `go vet ./internal/charter && go test -count=1 ./internal/charter`
4. **Refactor & Stage Exit**
   - Verify `internal/charter` imports only `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.
   - Write `internal/charter/context.md`.

---

## Stage 3: Portable Schemas, Semantic Validators, Framing & Prompt Builders
**Files touched:** `internal/review/types.go`, `internal/review/schemas.go`, `internal/review/validate.go`, `internal/review/framing.go`, `internal/review/prompts.go`, `internal/review/validate_test.go`, `internal/review/prompts_test.go`

1. **Red (Tests & Guards First)**
   - Guards:
     - **Dedicated semantic error type (distinct from `secerr.ErrValidation`):** Define `ErrSemanticValidation` / `*SemanticValidationError{Stage, Cause}` in `internal/review` that does **NOT** wrap `secerr.ErrValidation`, so unrepairable Stage 4 / all-Stage-2 failures exit `1` (never `2`) and `invokeWithRepair` triggers strictly on `errors.Is(err, provider.ErrSchemaValidation) || errors.Is(err, ErrSemanticValidation)`.
     - **Portable minified schemas** (`Stage2Schema()`, `Stage3Schema()`, `Stage4Schema()`): use ONLY `{type, properties, required, additionalProperties: false, enum, items, minLength}`, minified via `json.Compact` (asserted in test: no `$ref`, `oneOf`, `anyOf`, `if`/`then`, and already compact).
       - `Stage2Schema()` omits `minLength: 1` on `no_findings_rationale` (so `no_findings: false` with `""` passes `provider.ValidateJSON`; `ValidateStage2` enforces non-empty/non-placeholder when `no_findings == true`).
       - `Stage4Schema()` uses a distinct item schema for `observations` omitting `minLength: 1` on `failure_scenario` (so `""` passes `provider.ValidateJSON`; `ValidateStage4` still rejects non-empty placeholders like `"n/a"`).
     - **Deterministic placeholder & length guards:** `isBlankOrPlaceholder(s)` rejects whitespace-only and exact case-insensitive trimmed `{"n/a","na","none","tbd","todo","-","...","unknown"}`; `maxFieldBytes = 8 << 10`; array caps (`maxStage2Findings = 50`, `maxStage3Challenges = 100`, `maxStage4Verdicts = 250`, `maxBlindSpots = 50`, `maxFollowups = 20`).
     - **Semantic validators:**
       - `ValidateStage2(raw []byte) (Stage2Output, error)`: `provider.ValidateJSON` + `no_findings` mutual consistency (`no_findings==true` → `len(findings)==0` + non-placeholder `no_findings_rationale` ≤ 8 KiB; `no_findings==false` → `len(findings)>0`) + all 9 finding fields non-placeholder & ≤ 8 KiB.
       - `ValidateStage3(raw []byte, validFindingIDs map[string]struct{}) (Stage3Output, error)`: `provider.ValidateJSON` + valid `target_finding_id`/`related_finding_ids` + non-placeholder `argument`/`evidence` ≤ 8 KiB + `shared_root_cause` requires non-empty `related_finding_ids` + no self-reference or duplicate `related_finding_ids`.
       - `ValidateStage4(raw []byte, validFindingIDs map[string]struct{}, selectedCharterIDs []string) (Stage4Output, error)`: `provider.ValidateJSON` +
         - When `len(validFindingIDs) == 0`: `findings`, `concerns`, `observations`, `dismissed` MUST all be empty.
         - When `len(validFindingIDs) > 0`: **strict partition** — every `F-*` ID appears in **exactly one** verdict entry across `findings ∪ concerns ∪ observations ∪ dismissed` (no silent drops, no cross-tier or within-tier or dismissed overlap, no duplicate `source_finding_ids` per item); `observations` allows `failure_scenario == ""` while rejecting non-empty placeholders (`"n/a"`).
         - Non-placeholder & ≤ 8 KiB guards on ALL required Stage 4 text fields: `adjudication_rationale`, `dismissed[*].reason`, `coverage_audit.overall_assessment`, `coverage_audit.charter_coverage[*].notes`, `blind_spots[*]`, and `recommended_followups[*]`.
         - `coverage_audit.charter_coverage`: `status ∈ {covered, partial, gap, unrepairable}` and exact 1-to-1 set equality with `selectedCharterIDs` (no missing, duplicate, or unknown IDs).
     - **Untrusted-data framing & truncation (`framing.go`):**
       - `WrapUntrustedData(label, content string) (string, error)` generates a fresh 128-bit `crypto/rand` hex nonce (`<<<UNTRUSTED_REVIEW_DATA_<nonce>>>`).
       - `TruncateUTF8(s string, maxBytes int) string` never splits multi-byte runes.
       - `ExtractRepairPayload(raw string, maxBytes int) string`: only treats `raw` as a Claude envelope when `env.Type == "result" || env.Subtype != ""`; extracts `env.StructuredOutput` only if non-empty and not literal `"null"`, else `env.Result` if non-empty, else falls back to raw `raw`; then UTF-8-truncates to `maxBytes` (`16 KiB` for repair prompt, `2 KiB` for logs/report excerpts).
     - **24 KiB budget guard (`prompts_test.go`):** Assert `len(SystemPrompt) + len(JSONSchema) < provider.MaxClaudeFlagBytes` for EVERY embedded charter's Stage 2 & Stage 3 prompts, the Stage 4 Adjudicator prompt, and all Stage 2/3/4 repair prompts!
   - Failing tests in `validate_test.go` & `prompts_test.go`:
     - Full positive & negative matrices for `ValidateStage2`, `ValidateStage3`, `ValidateStage4` (verifying semantic failures match `errors.Is(err, ErrSemanticValidation)` and `!errors.Is(err, secerr.ErrValidation)`, `no_findings: false` with empty `no_findings_rationale` succeeds, and all Stage 4 non-finding text fields reject placeholders / >8 KiB).
     - Prompt framing tests: CAR manifest summary wrapped in randomized delimiter; Stage 3 anonymized findings JSON strips `charter_id`, charter name, and `category`; distinct per-call nonces; `TruncateUTF8` multi-byte safety; `ExtractRepairPayload` handles Claude `structured_output`, `structured_output: null` → `result`, `error_max_structured_output_retries`, and does NOT mangle non-Claude JSON containing a `"result"` key.
     - 24 KiB budget test covering all Stage 2, Stage 3, Stage 4, and repair `(SystemPrompt + JSONSchema)` pairs.
   - Interface / pseudocode:
     ```go
     package review

     var ErrSemanticValidation = errors.New("semantic validation failed")

     func Stage2Schema() []byte // minified portable JSON Schema
     func Stage3Schema() []byte
     func Stage4Schema() []byte

     func ValidateStage2(raw []byte) (Stage2Output, error)
     func ValidateStage3(raw []byte, validFindingIDs map[string]struct{}) (Stage3Output, error)
     func ValidateStage4(raw []byte, validFindingIDs map[string]struct{}, selectedCharters []string) (Stage4Output, error)

     func WrapUntrustedData(label, content string) (string, error)
     func TruncateUTF8(s string, maxBytes int) string
     func ExtractRepairPayload(raw string, maxBytes int) string
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily remove the cross-tier overlap check and `dismissed[].reason` placeholder check in `ValidateStage4`; confirm `validate_test.go` fails immediately.
   - Temporarily pad a charter `SystemPrompt` past `provider.MaxClaudeFlagBytes` and confirm `prompts_test.go` fails. Restore.
3. **Green (Minimal Implementation)**
   - Implement `types.go`, `schemas.go`, `validate.go`, `framing.go`, and `prompts.go`.
   - Pass command: `go vet ./internal/review && go test -count=1 ./internal/review`
4. **Refactor & Stage Exit**
   - Deduplicate common field-validation helpers (`validateFindingFields`, `validateSourceIDs`) across Stage 2 and Stage 4.

---

## Stage 4: Parallel Stages 2–4 Orchestrator, Repair Retry, `NormalizeResult` & Fail-Fast Diagnostics
**Files touched:** `internal/review/diag.go`, `internal/review/normalize.go`, `internal/review/orchestrator.go`, `internal/review/orchestrator_test.go`, `internal/review/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - **Input validation in `Run(ctx, req)`:** Reject `req.Workspace == nil`, `req.Provider == nil`, `len(req.Charters) == 0`, duplicate charter IDs in `req.Charters`, invalid `req.Mode`, or `req.MaxConcurrency < 0` with `secerr.ErrValidation`; default `req.Stderr == nil` to `io.Discard`.
     - `diagLogger`: mutex-synchronized structured line logger to `stderr` (`stage`, `charter`, `provider`, `model`, `duration_ms`, `status`, `error`, bounded 2 KiB excerpt) — strictly `-race`-safe.
     - **Truncation & upfront inline pre-check:** Always seed `Warnings` with `ws.Manifest.Truncations` (so CAR tool-capable staging truncations are never silent). When `mode == bar || !prov.Capabilities().SupportsReadOnlyTools`, call `ws.InlinePack(0)` once before Stage 2 fan-out to fail fast on primary-evidence budget errors and append `InlinePackResult.Warnings` to `Warnings` (logged to `stderr`, passed to Stage 4, stored in `Result.Warnings`). Each actual invocation still calls `ws.InlinePack(0)` for a fresh nonce.
     - **Fail-fast stdlib fan-out (`context.WithCancelCause` + `sync.WaitGroup`):**
       - Optional `Request.MaxConcurrency` semaphore (default `0` = all selected charters): acquire via `select { case sem <- struct{}{}: ... case <-stageCtx.Done(): ... }` **followed by** `if stageCtx.Err() != nil { <-sem; return }` so canceled siblings never launch after a failure.
       - On any runtime/transport/cancellation error (initial call OR repair retry), call `cancel(err)` immediately; always `wg.Wait()` for all sibling goroutines before returning (guarantees Windows `ClaudeProvider` handle release before `defer ws.Close()`).
       - Return root cause `context.Cause(stageCtx)` when parent `ctx.Err() == nil` (preserving parent `sigCtx` cancellation for exit `130`); log sibling aborts distinctly as `canceled_by_sibling`.
     - **Single-retry schema/semantic repair (`invokeWithRepair`):**
       - Triggered strictly on `errors.Is(err, provider.ErrSchemaValidation) || errors.Is(err, ErrSemanticValidation)`.
       - Logs warning and runs at most 1 repair call with `ToolPolicy: provider.ToolPolicyNone`, `WorkspaceDir: ws.Dir`, fresh `req.Timeout`, framed `ExtractRepairPayload(..., 16<<10)`, plus framed Stage 2/3 context for Stage 3/4 repairs, explicitly instructing "never fabricate evidence".
       - If repair returns a runtime/transport/cancellation error → **fail fast** (never swallow into `FlaggedOutput`).
       - If Stage 2 or Stage 3 repair still fails schema/semantic validation → record `FlaggedOutput` (2 KiB UTF-8-safe excerpt).
       - Escalate to run failure (non-`secerr.ErrValidation`, exit `1`) if **all** Stage 2 reviewers are unrepairable OR Stage 4 Adjudicator remains unrepairable after 1 retry.
     - **Deterministic Stage 2 interleaving & Stage 3 rules:**
       - Sort Stage 2 findings by `(severityRank, location, finding, evidence, charterID)` and assign `F-001..F-NNN`.
       - Stage 3 runs ONLY charters with valid Stage 2 output; short-circuits (with `stderr` log) when `len(stage2Findings) == 0 || len(validStage2Charters) < 2`; all-Stage-3-unrepairable proceeds cleanly to Stage 4 with 0 challenges + flagged records.
     - **Canonical `NormalizeResult(res Result) Result` (`normalize.go`):**
       - Idempotent pure function returning a normalized copy: sorts each tier (`Findings`, `Concerns`, `Observations`) by `(severityRank, confidenceRank, location, finding, joinedSourceIDs)` and assigns sequential `A-001..` IDs across tiers; sorts `Dismissed` by first `source_finding_id`; orders `CoverageAudit.CharterCoverage` by `res.Charters` order; normalizes all nil slices (including nested `CoverageAudit` slices) to non-nil `[]`. Called at the end of `Run` and defensively by `internal/report`.
   - Failing tests in `orchestrator_test.go`:
     - Input guard tests (`Workspace==nil`, `Provider==nil`, empty/duplicate `Charters`, invalid `Mode`, `MaxConcurrency < 0`, `Stderr==nil` non-panic).
     - Full 5-stage deterministic pipeline via `MockProvider` (both BAR inline and CAR `SupportsReadOnlyTools: true`), verifying deterministic sorting & `A-*` ID assignment and `ws.Manifest.Truncations` propagation in CAR mode.
     - Isolation & framing verification: Stage 2 prompts have zero cross-reviewer data; Stage 3 packet strips `charter_id`/name/`category` and interleaves findings across charters; CAR manifest summary and all Stage 2/3/4/repair payloads carry distinct per-call nonces; `InlinePack` truncation warnings propagate to `stderr`, Stage 4 prompt, and `Result.Warnings`.
     - `"No findings"` short-circuit: Stage 3 skipped (0 calls), Stage 4 still runs, invented Stage 4 finding rejected.
     - Repair matrix: malformed JSON repaired on retry #1 (Claude envelope + semantic error); **assert repair ALWAYS passes `ToolPolicyNone` + `WorkspaceDir == ws.Dir` even in CAR tool-capable mode**; **assert Stage 3 & Stage 4 repair `UserPrompt`s include framed Stage 2/3 context**; Stage 2 unrepairable flagged & excluded from Stage 3; all-Stage-3-unrepairable proceeds to Stage 4 with flagged records; runtime/timeout error during repair fails fast (not flagged); all-Stage-2-unrepairable and Stage-4-unrepairable fail the run (exit `1`, not `secerr.ErrValidation`).
     - Fail-fast concurrency test (including `MaxConcurrency: 2`): 1 reviewer returns `ErrTimeout` while siblings block on `<-ctx.Done()` — verifies siblings cancel and join *before* `Run()` returns, returned error is `ErrTimeout` (not `context.Canceled`), and `stderr` logs `canceled_by_sibling` cleanly under `-race`.
   - Interface / pseudocode:
     ```go
     package review

     type Request struct {
         Mode           evidence.Mode
         Workspace      *evidence.StagedWorkspace
         Provider       provider.Provider
         Model          string
         Timeout        time.Duration
         Charters       []charter.Charter
         MaxConcurrency int // 0 = all selected charters (reserved for M4)
         Stderr         io.Writer
     }

     type Result struct {
         Mode          evidence.Mode
         TargetSummary string
         Provider      string
         Model         string
         Charters      []string
         Duration      time.Duration
         Warnings      []string
         Findings      []AdjudicatedItem
         Concerns      []AdjudicatedItem
         Observations  []AdjudicatedItem
         Dismissed     []DismissedItem
         CoverageAudit CoverageAudit
         Flagged       []FlaggedOutput
     }

     func Run(ctx context.Context, req Request) (Result, error)
     func NormalizeResult(res Result) Result
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily treat a repair-retry `ErrTimeout` as a `FlaggedOutput` instead of failing fast; confirm the repair-runtime-error test fails.
   - Temporarily remove `wg.Wait()` on early error return; confirm the sibling-join test catches the leaked goroutine. Restore.
3. **Green (Minimal Implementation)**
   - Implement `internal/review/diag.go`, `internal/review/normalize.go`, and `internal/review/orchestrator.go`.
   - Pass command: `go vet ./internal/review && go test -count=1 ./internal/review`
4. **Refactor & Stage Exit**
   - Confirm zero imports of `internal/config`, `internal/report`, or `internal/cli`.
   - Write `internal/review/context.md`.

---

## Stage 5: Stage 5 Safe Markdown Renderer, JSON Artifact & `--fail-on` Evaluator
**Files touched:** `internal/report/markdown.go`, `internal/report/json.go`, `internal/report/failon.go`, `internal/report/report_test.go`, `internal/report/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - Both `RenderMarkdown` and `RenderJSON` call `review.NormalizeResult(res)` defensively so unsorted or nil-slice inputs still render deterministically with sequential `A-001..` IDs and non-nil `[]` arrays (including nested `coverage_audit` slices).
     - `escapeTableCell(s)` escapes `|` → `\|` and collapses `\r\n`/`\n`/`\r` to spaces.
     - `dynamicCodeFence(s)` computes a backtick fence strictly longer than any contiguous backtick run in `s` (minimum 3).
     - `RenderMarkdown(res review.Result) string`: deterministic 7-section layout (`Header & Metadata` including `TargetSummary` and `Warnings`, `Findings (Actionable)`, `Concerns (Investigate)`, `Observations (Informational)` omitting empty `Failure Scenario`, `Coverage & Blind-Spot Audit`, `Flagged / Unrepairable Outputs` when non-empty, `Dismissed Candidates`).
     - `RenderJSON(res review.Result) ([]byte, error)`: emits `schema_version: 1` with explicit top-level contract (`schema_version`, `mode`, `target_summary`, `provider`, `model`, `charters`, `duration_ms`, `warnings`, `findings`, `concerns`, `observations`, `dismissed`, `coverage_audit`, `flagged_outputs`).
     - `ParseFailOn(raw string) (review.Severity, error)`: exact lowercase `critical|high|medium|low` (matching `evidence.Mode.Validate` / `config.ProviderType.Validate`); rejects empty or invalid values with `secerr.ErrValidation`.
     - `CheckFailOn(res review.Result, threshold review.Severity) error`: inspects **strictly Tier 1 `res.Findings`**; returns wrapped `secerr.ErrFindingsThreshold` if any Finding has `severityRank <= thresholdRank`, else `nil`.
   - Failing tests in `internal/report/report_test.go`:
     - Deterministic severity/confidence sorting & sequential `A-001..` ID assignment when given intentionally unsorted `review.Result` inputs.
     - Full 3-tier Markdown output snapshot (findings, concerns, observations with empty vs. non-empty `failure_scenario`, coverage audit, warnings, flagged outputs, dismissed candidates).
     - Adversarial Markdown escaping: `|` and newlines in table cells, triple/quadruple backticks (` ```` `) inside flagged raw excerpts.
     - JSON artifact round-trip asserting `schema_version == 1` and all top-level + nested `coverage_audit` arrays serialize as `[]` (never `null`).
     - `--fail-on` matrix across all 4 exact-lowercase severities (rejecting `"HIGH"`/`""`), explicitly proving `critical` Concerns and Observations NEVER trigger `ErrFindingsThreshold`.
   - Interface / pseudocode:
     ```go
     package report

     const SchemaVersion = 1

     func RenderMarkdown(res review.Result) string
     func RenderJSON(res review.Result) ([]byte, error)
     func ParseFailOn(raw string) (review.Severity, error)
     func CheckFailOn(res review.Result, threshold review.Severity) error
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily include `res.Concerns` in `CheckFailOn` and use a fixed ```` ``` ```` fence in `RenderMarkdown`; verify `report_test.go` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement `markdown.go`, `json.go`, and `failon.go`.
   - Pass command: `go vet ./internal/report && go test -count=1 ./internal/report`
4. **Refactor & Stage Exit**
   - Write `internal/report/context.md`.

---

## Stage 6: CLI Unification, N-Scaling Mock & `skeptics review` Subcommand
**Files touched:** `internal/cli/bootstrap.go`, `internal/cli/review.go`, `internal/cli/review_mock.go`, `internal/cli/root.go`, `internal/cli/stage.go`, `internal/cli/probe.go`, `internal/cli/cli_test.go`, `internal/cli/review_test.go`, `internal/cli/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - **Full shared bootstrap (`bootstrap.go`):**
       - `stageFlags` (`register`, `validate` incl. `fs.Visit` guard on `--max-inline-bytes <= 0` and `--task`/`--task-file` mutual exclusion, `stageWorkspace` handling `stageRepoRoot`, `evidence.Stage`, `r.OnWorkspace`, and `defer ws.Close()`). Shared by `stage.go` and `review.go`.
       - `providerFlags` (`register`, `validate` incl. `fs.Visit` guard on `--timeout <= 0`, `--profile`/`--provider` mutual exclusion, and `config.ValidateModel(model)`). Shared by `probe.go` and `review.go`.
       - `loadTwoPhaseConfig(r, opts)` with explicit `allowRepoConfigPolicy` (`policyNever` for `probe`; `policyCAROnly` for `stage` and `review`), fixing `stage.go:127` so relative `cfg.Rules` are resolved against `effectiveRepoRoot` ONLY when `allowRepoConfig && effectiveMode == evidence.ModeCAR`, and omitting `Model`/`Timeout` from `config.CLIOverrides` when `--provider` is explicitly passed (never mutating `cfg.Profiles[cfg.DefaultProfile]`).
       - `resolveProviderConfig(...)` reading defaults from exported `config.DefaultConfig().Profiles[...]` (preserving `cli_test.go`'s rule that `--provider ollama` requires `--model`).
     - **Dedicated `charterListFlag`:** repeatable and comma-splitting, trims whitespace around commas, rejects empty tokens (`""`, `"a,,b"`, `"a, ,b"`) with `secerr.ErrValidation` — `stringSliceFlag` stays untouched for file paths.
     - **Upfront output-path & flag validation (`review.go`):**
       - `fs.Visit` rejects explicitly passed empty/whitespace-only `--out`, `--json-out`, or `--fail-on` (`secerr.ErrValidation`).
       - Canonicalize `--out` and `--json-out`: `filepath.Abs` → if target exists, `filepath.EvalSymlinks(abs)` (catching existing-symlink collisions) and reject `info.IsDir()`; else `filepath.EvalSymlinks(filepath.Dir(abs))` (verifying `parentInfo.IsDir() == true`) + `filepath.Base`; case-fold via `strings.ToLower` on `runtime.GOOS == "windows"`; reject identical canonical paths (`secerr.ErrValidation`).
     - **Write order, `--keep-stage` & exit-code integrity:**
       - `--keep-stage` in `review` logs the kept workspace path to `stderr` (never `stdout`, preserving `stdout` Markdown purity).
       - Write `--json-out` first, then `--out` (or `stdout`), so a `--json-out` I/O failure leaves zero partial output on `stdout` and exits `1` (never `4`). Evaluate `report.CheckFailOn` ONLY after all outputs succeed.
     - **N-scaling, stateless stage-aware `defaultReviewMockConfig(selectedCharters []string)` (`review_mock.go`):**
       - Used when `provCfg.Provider == "mock" && provCfg.Mock == nil`; matches `req.JSONSchema` bytes (`Stage2Schema`, `Stage3Schema`, `Stage4Schema`) with zero shared mutable state:
         - Stage 2: emits 1 valid finding per call (yielding `F-001..F-00N` for `N = len(selectedCharters)`).
         - Stage 3: emits 1 valid challenge referencing `F-001`.
         - Stage 4: places `F-001` in `findings` with `severity: "high"` (so `--fail-on low`/`high` exit `4` and `--fail-on critical` exits `0` for any `N >= 1`), deterministically partitions `F-002..F-00N` across `concerns`, `observations`, and `dismissed`, and populates `charter_coverage` for every charter in `selectedCharters`.
   - Failing tests in `internal/cli/review_test.go` (plus existing `cli_test.go` non-regression):
     - `skeptics review --profile ci` end-to-end across `N=1` (`--charters intent-requirements`), `N=2`, BAR (`N=4`), and CAR (`N=5`) under `-race`.
     - `stdout` purity: `stdout` contains ONLY the Markdown report (even with `--keep-stage`); all diagnostics/warnings go to `stderr`.
     - `--out` and `--json-out` write valid Markdown and `schema_version: 1` JSON.
     - Upfront validation failures (exit `2`): `--out == --json-out` (direct, Windows case-insensitive, and symlinked path/parent dir — skipping gracefully on Windows if `os.Symlink` lacks privileges), existing directory target (`--out <dir>` / `--json-out <dir>`), explicit empty/whitespace `--out " "`/`--json-out ""`/`--fail-on ""`, missing parent dir or regular-file parent, `--timeout 0s`, `--max-inline-bytes 0`, unknown `--charters`, `--charters "a,,b"`, `--charters test-integrity --mode bar`, `--profile` + `--provider` mutual exclusion, `--task` + `--task-file` mutual exclusion.
     - `--provider` non-mutation test: `--provider mock --model custom --timeout 5s` does not mutate `DefaultProfile`.
     - Cross-platform `--json-out` post-validation write failure (creating a directory at `jsonOut` inside `MockConfig.ResponseFunc` mid-run): returns exit `1` (not `4`) with zero bytes written to `stdout` even when `--fail-on low` would have triggered.
     - `--fail-on high` writes full report + JSON artifact and returns `secerr.ErrFindingsThreshold` (exit `4`); `--fail-on critical` exits `0`.
     - Trust boundary: `review --mode bar` never loads repo-local `skeptics.yaml`; `probe --mode car` retains `AllowRepoConfig: false`; CAR→BAR repo downgrade does not resolve relative `cfg.Rules` against repo root.
     - Signal interruption (`SIGINT`) cleans up `StagedWorkspace` and returns `secerr.ErrInterrupted` (exit `130`).
   - Interface / pseudocode:
     ```go
     // internal/cli/root.go
     // Add "review" subcommand dispatch alongside stage, probe, version.

     // internal/cli/review_mock.go
     func defaultReviewMockConfig(selectedCharters []string) *provider.MockConfig
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily return `ErrFindingsThreshold` *before* writing `--out`/`stdout`, and remove the `EvalSymlinks` collision check; confirm `review_test.go` fails immediately.
   - Temporarily set `AllowRepoConfig: true` in `probe`; confirm `cli_test.go` catches the trust-boundary regression. Restore.
3. **Green (Minimal Implementation)**
   - Refactor `stage.go` and `probe.go` to use `bootstrap.go`.
   - Implement `review_mock.go`, `review.go`, and wire `review` in `root.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Run `go mod tidy` and verify zero diff to `go.mod`/`go.sum`.
   - Update `internal/cli/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test (local, Windows `pwsh`):**
  - `go vet ./...`
  - `go test -count=1 ./...`
  - Cross-platform Linux compile check from Windows PowerShell:
    ```pwsh
    $env:GOOS="linux"; $env:GOARCH="amd64"
    go vet ./...
    foreach ($pkg in (go list ./...)) { go test -c -o NUL $pkg; if ($LASTEXITCODE -ne 0) { break } }
    Remove-Item Env:GOOS, Env:GOARCH
    ```
  - Build binary: `go build -o skeptics.exe ./cmd/skeptics` (remove binary before commit/EOD).
- **Smoke-Test Punchlist (user-facing):**
  1. **Offline CI mock BAR:** `./skeptics.exe review --profile ci --mode bar --target docs/prd.md --json-out tmp_review.json` → exits `0`, prints clean 3-tier Markdown to `stdout`, `tmp_review.json` has `schema_version: 1`, `stderr` has structured stage diagnostics.
  2. **CI gating `--fail-on`:** `./skeptics.exe review --profile ci --mode bar --target docs/prd.md --fail-on low` → writes full Markdown report, exits `4`.
  3. **Live-provider BAR smoke:** `./skeptics.exe review --profile daytime --mode bar --target docs/specs/m2-core-pipeline-validation-report.md` (and/or `--profile overnight` with appropriate `--timeout`/`--charters`) → confirms real prompts/schemas pass `MaxClaudeFlagBytes` + structured-output grammar compilation and produce a coherent, human-usable 3-tier Markdown report.
  4. **Live-provider CAR smoke:** `./skeptics.exe review --profile daytime --mode car --diff HEAD~1..HEAD --charters intent-requirements,hostile-generalist` → confirms `ToolPolicyReadOnly` reads staged diff/files and cites real `file:line` evidence.
  5. **Cleanup:** Remove temporary smoke binary and `tmp_review.json`.
- **CI & Ship:**
  - Commit cleanly referencing `#3`, push to `origin/master`, watch GitHub Actions (`gh run watch`) on both `ubuntu-latest` and `windows-latest` (verifying `-race`), and update/close Issue `#3`.
- **Expected `context.md` Updates:**
  - `internal/secerr/context.md`
  - `internal/provider/context.md`
  - `internal/charter/context.md` (new)
  - `internal/review/context.md` (new)
  - `internal/report/context.md` (new)
  - `internal/cli/context.md`

## Adversarial Review Log
- **Findings addressed:**
  - **B1 (N-scaling `defaultReviewMockConfig`):** Specified stateless N-scaling Stage 2 (`F-001..F-00N`) ↔ Stage 4 partition (`F-001` as `high` Finding, `F-002..F-00N` partitioned across concerns/observations/dismissed) + tests for `N=1,2,4,5`.
  - **B2 (`ErrSemanticValidation` error taxonomy):** Defined `review.ErrSemanticValidation` distinct from `secerr.ErrValidation` so unrepairable Stage 4/all-Stage-2 failures exit `1` (never `2`) and `invokeWithRepair` never catches fail-fast `secerr.ErrValidation`.
  - **B3 (`Stage2Schema` `no_findings_rationale`):** Explicitly omitted `minLength: 1` from `Stage2Schema()` so normal findings-present responses pass `ValidateJSON`.
  - **B4 (`NormalizeResult` & sorting tests):** Added canonical idempotent `review.NormalizeResult` called in both `orchestrator.Run` and `report.RenderMarkdown`/`RenderJSON`, with explicit sorting & `A-*` ID tests.
  - **B5 (PowerShell Linux check):** Replaced POSIX syntax and multi-pkg `go test -c -o NUL` with valid PowerShell per-package loop.
  - **Concerns & Nits:** Full `stageFlags`/`providerFlags` unification in `bootstrap.go`; `fs.Visit` guards on `--timeout <= 0`, `--max-inline-bytes <= 0`, trimmed empty `--out`/`--json-out`/`--fail-on`; `--keep-stage` routed to `stderr`; existing-symlink & `parentInfo.IsDir()` checks; Windows-safe `--json-out` write-failure test trigger; `ClaudeProvider` envelope type + non-`"null"` check in `ExtractRepairPayload`; `review.Run` input guards + semaphore post-acquire cancellation check + `ws.Manifest.Truncations` propagation; Stage 4 placeholder/8 KiB checks on all non-finding text fields; repair assertions for `ToolPolicyNone`/`WorkspaceDir` and Stage 3/4 context; `charter.Select` invalid-mode + `io.EOF` guards; exact lowercase `ParseFailOn`; `review.Result` struct sketch.
- **Findings disputed (if any):** None.
