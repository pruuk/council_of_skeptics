# Spec: M2 — Core 5-Stage Pipeline, Schema Validation & Markdown Report

- **Issue / Epic:** `#3` (Parent: `#1`)
- **Status:** `Approved`
- **Go Module:** `github.com/pruuk/council_of_skeptics`

## 1. Intent
Deliver the end-to-end `skeptics review` experience by building Stages 2–5 of the Skeptics' Room protocol on top of M1's Stage 1 evidence isolation and provider abstraction:
- Declarative charter loading with the 5 Core embedded charters.
- Parallel Stage 2 Independent Investigation (zero cross-reviewer visibility) with strict 9-field finding schema validation, anti-noise rules, and 1 automated repair retry on schema/semantic failure.
- Anonymized Stage 3 Challenge Round.
- Single-pass Stage 4 Adjudication & Coverage/Blind-Spot Audit.
- Stage 5 deduplicated 3-tier Markdown report (`Findings`, `Concerns`, `Observations`) + versioned JSON artifact + CI gating via `--fail-on <severity>`.

## 2. Verified Facts
- `internal/secerr/errors.go` — Leaf sentinel package (`ErrValidation`, `ErrTrustBoundary`, `ErrIsolation`, `ErrInterrupted`) with strict `ExitCode` precedence (`0`, `130`, `3`, `2`, `1`). Zero internal imports.
- `internal/config/config.go` & `load.go` — 6-layer YAML config loader with fail-closed repo-local trust boundary (`AllowRepoConfig` true ONLY in `car` mode; never in `bar` or `probe`). `Profile` already carries forward-compatible `Roles` map (reserved for M4).
- `internal/evidence/stage.go`, `types.go`, `inline.go` — `Stage(ctx, req)` returns an immutable, concurrency-safe `StagedWorkspace` (read-only on disk; safe for concurrent reads and concurrent `InlinePack(maxBytes)` calls where `0` uses `defaultMaxInlineBytes` from `StageRequest.Caps.MaxInlineBytes` and each call generates a fresh 128-bit randomized untrusted-evidence delimiter).
- `internal/provider/provider.go`, `schema.go`, `mock.go`, `claude.go`, `ollama.go`:
  - `Provider` interface (`Name`, `Capabilities`, `Invoke`), where `Capabilities` exposes `SupportsReadOnlyTools bool`.
  - All three adapters validate `req.JSONSchema` inside `Invoke()` via `ValidateJSON` (`github.com/santhosh-tekuri/jsonschema/v6`), returning `*SchemaValidationError{RawOutput, Cause}` on mismatch (note: `ClaudeProvider` sets `RawOutput` to the full Claude JSON envelope while `OllamaProvider` sets it to `chatResp.Message.Content` on schema failure or `string(rawBody)` on outer HTTP JSON decode failure; `defaultMaxResponseBytes` is 8 MiB).
  - `ClaudeProvider` enforces a hard **24 KiB** (`maxClaudeFlagBytes = 24 << 10`, currently unexported) combined size limit on `--system-prompt` + `--json-schema` CLI arguments, delivers `UserPrompt` via stdin, requires non-empty `WorkspaceDir` on every invocation, and reaps child process trees / Windows Job Objects before returning.
  - `MockProvider` defaults `cfg.Response` to `{"status":"ok"}` whenever `cfg.Response == ""` (with `ResponseFunc` taking precedence when non-nil), as handled in `internal/cli/probe.go` via `defaultProbeMockConfig`.
- `internal/cli/stage.go`, `probe.go`, `root.go`:
  - `stage` implements two-phase trusted-then-repo config loading (`AllowRepoConfig: true` in CAR, default mode `car`); note `stage.go:127` currently resolves relative `cfg.Rules` against `effectiveRepoRoot` even if repo-local `skeptics.yaml` downgraded `default_mode` to `bar`.
  - `probe` hardcodes `AllowRepoConfig: false` (even in `--mode car`), defaults `--mode` to `bar`, and duplicates provider defaults from `internal/config`.
  - `stringSliceFlag` is repeatable-only and must not comma-split paths (paths can contain commas).
- `go.mod` — Does not include `golang.org/x/sync`; stdlib `context.WithCancelCause` + `sync.WaitGroup` keeps dependencies minimal.
- `docs/prd.md` — Defines the 5-stage protocol, 9-field finding schema, anti-noise rules, 3-tier verdict structure (`Findings`, `Concerns`, `Observations`), 5 Core charters, and milestone boundaries (M3: Estimator, 12 charters, repo-local charters; M4: `gemini`, per-role routing, concurrency caps, rate-limit retry, and malformed-output repair — 1-retry schema repair is intentionally pulled forward into M2 per User Ruling #2).

## 3. Prior Art & Unification Plan
- **`internal/cli` shared flag & bootstrap helpers:**
  - Extract two-phase config/staging bootstrap from `stage.go` with an explicit `allowRepoConfigPolicy` parameter so `probe` strictly keeps `AllowRepoConfig: false` and default mode `bar`, while `stage` and `review` derive `AllowRepoConfig` from trusted mode `car`—fixing `stage.go:127` so relative `cfg.Rules` are only resolved against `effectiveRepoRoot` when `allowRepoConfig && effectiveMode == evidence.ModeCAR`.
  - Extract provider resolution from `probe.go` reading defaults from exported `config.DefaultConfig().Profiles[...]` (removing duplicated literals without modifying `internal/config`, preserving `cli_test.go`'s requirement that `--provider ollama` requires `--model`, and avoiding mutating `DefaultProfile` when `--provider` is explicitly specified).
  - Add a stage-aware `defaultReviewMockConfig(selectedCharters []string)` in `internal/cli` (mirroring `defaultProbeMockConfig()` in `probe.go`) when `provCfg.Provider == "mock" && provCfg.Mock == nil`. It identifies the stage deterministically by matching `req.JSONSchema` bytes (no brittle prompt-string sniffing) and returns valid Stage 2 findings, Stage 3 challenges, and Stage 4 adjudication + complete `charter_coverage` for every charter in `selectedCharters`, so `skeptics review --profile ci` exercises all 5 stages out of the box.
- **`internal/provider` exported budget constant & validation reuse:**
  - Export `MaxClaudeFlagBytes` (`24 << 10`) from `internal/provider` so `internal/review` shares the exact same prompt+schema budget limit without duplicating magic numbers.
  - Reuse `provider.ValidateJSON` and `*provider.SchemaValidationError` directly for all Stage 2/3/4 schema validation and repair retries.
- **`internal/evidence.StagedWorkspace`:** Stage once in Stage 1 and share the single immutable read-only `StagedWorkspace` across Stages 2, 3, and 4 (calling `ws.InlinePack(0)` per invocation when inlining so each call gets fresh randomized delimiters).
- **`internal/secerr.ExitCode`:** Extend with `ErrFindingsThreshold` → exit code `4` at an explicit precedence position.

## 4. User Rulings
- **Q:** Which starter charters ship embedded in M2 (before M3's Estimator)? → **Ruling:** All 5 Core charters from the PRD (`intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, plus `test-integrity` for CAR only), embedded declaratively, with `--charters` CLI override.
- **Q:** How should M2 handle malformed reviewer JSON outputs? → **Ruling:** Attempt 1 automated repair retry on schema/semantic validation error (feeding the validation cause and bounded raw output back to the provider once), then flag unrepairable output explicitly in the report (never silently dropped). *(Intentionally pulled forward from M4.)*
- **Q:** How should M2 handle a single reviewer failing during parallel Stage 2 or Stage 3? → **Ruling:** **Fail fast** — abort the review immediately (canceling sibling calls) plus emit structured diagnostic logs, guards, and tests so failures are immediately visible and analyzable for root-cause fixes rather than masked.
- **Q:** What should `skeptics review` output and exit-code behavior be? → **Ruling:** Markdown report to `stdout` (or `--out <path>`), optional `--json-out <path>` for structured run metadata/artifact, and `--fail-on <severity>` (`critical|high|medium|low`) for CI gating.

## 5. What the User Gets
1. **`skeptics review` subcommand:**
   - Accepts all Stage 1 staging flags (`--config`, `--mode`, `--target`, `--diff`, `--task`, `--task-file`, `--rules`, `--repo`, `--max-inline-bytes`, `--keep-stage`), provider flags (`--profile` / `--provider`, `--model`, `--timeout`), and review flags:
     - `--charters <id1,id2,...>` (repeatable and/or comma-separated via a dedicated charter-list flag, never altering `stringSliceFlag`; rejects empty tokens like `"a,,b"` or `""` with `secerr.ErrValidation`; defaults to all mode-applicable starter charters: 4 in BAR, 5 in CAR).
     - `--out <path>` (write Markdown report to file instead of `stdout`; `stdout` remains strictly pure Markdown when `--out` is omitted, with zero diagnostic leakage).
     - `--json-out <path>` (write versioned structured JSON run artifact).
     - `--fail-on <critical|high|medium|low>` (optional CI gate: after successfully writing Markdown and optional JSON outputs, exit with code `4` if any Tier 1 **Actionable Finding** meets or exceeds the threshold severity).
   - Upfront flag & path validation before running LLM stages: uses `fs.Visit` to reject explicitly passed empty `--out ""`/`--json-out ""`/`--fail-on ""`; canonicalizes `--out` and `--json-out` via `filepath.EvalSymlinks(filepath.Dir(abs))` + `filepath.Base` (case-folded on Windows) to reject path collisions; and rejects directory targets or missing parent directories with `secerr.ErrValidation` (exit `2`). Writes `--json-out` before writing `stdout` so an I/O failure never leaves partial output on `stdout`, and maps file write I/O errors to exit `1` (never `4`).
2. **Full 5-Stage Skeptics' Room Execution:**
   - **Stage 1:** Frozen, read-only BAR/CAR evidence workspace (reusing M1).
   - **Stage 2:** Parallel Independent Investigation across selected charters with zero cross-reviewer visibility, enforcing the 9-field finding schema, anti-noise rules, and 1-retry schema repair.
   - **Stage 3:** Anonymized Challenge Round across valid Stage 2 reviewers (short-circuited cleanly when 0 candidate findings exist or `< 2` valid Stage 2 reviewers remain).
   - **Stage 4:** Single-pass Adjudication (evidence-based verdict without blind majority vote, deduplication, 3-tier classification) + Coverage & Blind-Spot Audit.
   - **Stage 5:** Deterministic, severity-prioritized 3-tier Markdown report (`Findings`, `Concerns`, `Observations`) + `Coverage & Blind-Spot Audit` + `Flagged / Unrepairable Outputs` (when non-empty) + `Dismissed Candidates`.
3. **Actionable Diagnostics & Deterministic Exit Codes:**
   - Mutex-synchronized structured diagnostic logs on `stderr` (stage, charter/role, provider, model, latency, retry/repair status, and error cause + bounded 2 KiB UTF-8-safe raw-output excerpt on failure).
   - Strict `secerr.ExitCode` precedence:
     - `0` — success (clean / below `--fail-on` threshold)
     - `130` — `ErrInterrupted` (`SIGINT`/`SIGTERM`)
     - `3` — `ErrTrustBoundary` | `ErrIsolation`
     - `2` — `ErrValidation` (CLI/config/charter/path validation)
     - `4` — `ErrFindingsThreshold` (`--fail-on` met by Tier 1 Findings)
     - `1` — any other runtime / provider / I/O / adjudicator error

## 6. Design Outline

### Package Architecture (Strictly Acyclic)
- `internal/secerr` — Leaf sentinel errors + `ExitCode` (add `ErrFindingsThreshold` → `4` between `ErrValidation` and default `1`).
- `internal/provider` — Export `MaxClaudeFlagBytes` (`24 << 10`); no new internal imports.
- `internal/charter` — Declarative YAML charter schema, strict loader/validator, and `//go:embed` built-in 5 Core starter charters. Imports only `internal/secerr`, stdlib, and `gopkg.in/yaml.v3`.
- `internal/review` — Core Stages 2–4 domain types, portable JSON Schemas, semantic validators, untrusted-data delimiter framing, prompt builders, single-retry schema repair helper, fail-fast stdlib parallel orchestrator (`context.WithCancelCause` + `sync.WaitGroup`), optional internal `MaxConcurrency` knob (default `0` = all selected charters, reserved for M4 wiring), and mutex-synchronized `stderr` diagnostic logger. Imports `internal/secerr`, `internal/charter`, `internal/evidence`, `internal/provider`.
- `internal/report` — Stage 5 deterministic 3-tier Markdown renderer (with table-cell escaping and dynamic code fences), versioned JSON artifact serializer (`schema_version: 1`), and `--fail-on` severity threshold evaluator. Imports `internal/review`, `internal/evidence`, `internal/secerr`.
- `internal/cli` — Refactored shared staging/provider helpers, stage-aware `defaultReviewMockConfig()`, and `review` subcommand wiring `config`, `evidence`, `provider`, `charter`, `review`, `report`.

### Declarative Charter Format (`internal/charter`)
- Embedded YAML files under `internal/charter/builtin/*.yaml`:
  - `intent-requirements.yaml` (`group: core`, `targets: both`)
  - `ruleset-compliance.yaml` (`group: core`, `targets: both`)
  - `architecture-anti-sprawl.yaml` (`group: core`, `targets: both`)
  - `hostile-generalist.yaml` (`group: core`, `targets: both`, includes `stage3_guidance` anti-duplication instruction)
  - `test-integrity.yaml` (`group: core`, `targets: code`)
- Strict fields per charter (decoded with `KnownFields(true)`): `id` (slug `^[a-z0-9-]+$`), `name`, `group` (`core` | `specialist`), `targets` (`both` | `code` | `spec`), `mission`, `key_question`, `exclusions` (non-empty list), `activation_signals` (list, used by M3 Estimator), `checklist` (non-empty list), optional `stage3_guidance` (string, so `hostile-generalist` Stage 3 behavior is declarative data rather than hardcoded by ID).
- Selection in M2:
  - Default panel when `--charters` is omitted: all built-in charters compatible with the mode (`bar` selects `targets` in `{both, spec}` → 4 charters; `car` selects `targets` in `{both, code}` → 5 charters).
  - Explicit `--charters`: trims whitespace around commas (e.g., `"a, b"`), rejects empty tokens (`"a,,b"`, `"a, ,b"`, `""`) and unknown IDs, deduplicates preserving built-in roster order, and rejects code-only charters (`test-integrity`) in `bar` mode with `secerr.ErrValidation`.

### Portable JSON Schemas & Semantic Validation (`internal/review`)
- **Portable, minified JSON Schema subset:** All Stage 2, Stage 3, and Stage 4 schemas use ONLY the portable subset (`type`, `properties`, `required`, `additionalProperties: false`, `enum`, `items`, `minLength`) compatible with both Anthropic `--json-schema` and Ollama GBNF grammar compilation, and are minified/compacted before passing to providers to preserve `MaxClaudeFlagBytes` and Windows `CreateProcessW` command-line headroom. Cross-field and referential invariants are enforced in Go semantic validators.
- **Deterministic placeholder rejection:** Required text fields reject whitespace-only strings and exact case-insensitive trimmed placeholders (`"n/a"`, `"na"`, `"none"`, `"tbd"`, `"todo"`, `"-"`, `"..."`, `"unknown"`).
- **Sanity upper bounds:** Cap Stage 2 findings at 50 per reviewer, Stage 3 challenges at 100 per reviewer, Stage 4 verdict items at 250 total (`findings + concerns + observations + dismissed`), `blind_spots` at 50, `recommended_followups` at 20, and individual text fields at 8 KiB to prevent looping-model context blowup.
- **Stage 2 Output Schema (per reviewer):**
  - `no_findings` (boolean), `no_findings_rationale` (string), `findings` (array of 9-field finding objects).
  - Each finding requires all 9 PRD fields: `finding`, `location`, `severity` (`critical|high|medium|low`), `category`, `evidence`, `failure_scenario`, `impact`, `recommendation`, `confidence` (`high|medium|low`).
  - **Semantic guards:** `no_findings == true` requires `len(findings) == 0` AND non-empty, non-placeholder `no_findings_rationale`; `no_findings == false` requires `len(findings) > 0`; all 9 finding fields non-whitespace and non-placeholder (`evidence` and `failure_scenario` strictly required).
- **Stage 3 Output Schema (per reviewer):**
  - `challenges` array (may be empty `[]` if reviewer concurs with all Stage 2 findings and has nothing to add): `target_finding_id`, `stance` (`support` | `challenge` | `extend` | `shared_root_cause`), `argument`, `evidence`, `related_finding_ids` (array of strings).
  - **Semantic guards:** Every `target_finding_id` and `related_finding_ids` entry must reference a real Stage 2 anonymized ID (`F-001`, ...); `argument` and `evidence` non-whitespace/non-placeholder; `stance == "shared_root_cause"` requires non-empty `related_finding_ids`; `related_finding_ids` must not contain `target_finding_id` or duplicates.
- **Stage 4 Output Schema (Adjudicator):**
  - Three distinct arrays (`findings`, `concerns`, `observations`), each item carrying the 9 canonical fields + `source_finding_ids` (array of `F-*` IDs) + `adjudication_rationale` (explaining why upheld/downgraded/merged, especially when overriding majority opinion). Deterministic adjudicated IDs (`A-001`, `A-002`, ...) are assigned by the orchestrator after sorting (eliminating LLM ID collisions).
  - **Tier 3 `Observations` schema:** Uses a distinct observation item schema (omitting `minLength: 1` on `failure_scenario`) so `failure_scenario` may be empty (`""`) strictly for Tier 3 `Observations` (non-blocking improvements and design alternatives per PRD §5); non-empty placeholders (like `"n/a"`) on Observations are still rejected, and `failure_scenario` remains strictly required and non-placeholder for Tier 1 `Findings` and Tier 2 `Concerns`.
  - `dismissed` array: `source_finding_ids` (non-empty, unique valid `F-*` IDs) + `reason` (non-whitespace, non-placeholder evidence-backed explanation).
  - `coverage_audit` object: `overall_assessment`, `charter_coverage` (array of `{charter_id, status, notes}` where `status` is a portable enum: `covered` | `partial` | `gap` | `unrepairable`), `blind_spots` (array of strings), `recommended_followups` (array of strings).
  - **Semantic guards:**
    - **0-finding Stage 2 invariant:** When Stage 2 yields 0 candidate findings, `findings`, `concerns`, `observations`, and `dismissed` MUST all be empty; any suspicious gaps go strictly in `coverage_audit.blind_spots` / `recommended_followups` (Adjudicator cannot invent unverified Tier 1 findings on a 0-finding run).
    - **Strict partition accounting (non-zero Stage 2):** Every item in `findings`/`concerns`/`observations`/`dismissed` has non-empty, duplicate-free `source_finding_ids` referencing valid Stage 2 `F-*` IDs; every Stage 2 `F-*` ID must appear in **exactly one** verdict entry across `findings ∪ concerns ∪ observations ∪ dismissed` (zero silent drops, zero cross-tier overlap, zero within-tier or dismissed double-counting).
    - **`charter_coverage` 1-to-1 completeness:** `charter_coverage` must match the exact set of selected charters 1-to-1 (no missing, duplicate, or unknown `charter_id`s, including charters whose Stage 2 output was flagged/unrepairable).

### Orchestration, Evidence Delivery & Prompt Security (`internal/review`)
- **Per-stage evidence delivery & `ToolPolicy`:**
  - **Upfront inline budget pre-check & truncation surfacing:** When inlining (`mode == bar` OR `!provider.Capabilities().SupportsReadOnlyTools`), perform one upfront `ws.InlinePack(0)` check before Stage 2 fan-out so primary-evidence budget violations (`secerr.ErrValidation`) fail cleanly once rather than racing across goroutines. Whenever `InlinePackResult.Truncated` is true or `Warnings` is non-empty, log the warnings to `stderr`, pass them to Stage 4's Coverage & Blind-Spot Audit input, and include them in the Stage 5 report metadata and JSON artifact (never silent).
  - **Stages 2, 3, and 4:**
    - When `mode == bar` OR `!provider.Capabilities().SupportsReadOnlyTools`: `ToolPolicyNone`, `WorkspaceDir: ws.Dir`, and a fresh `ws.InlinePack(0)` per invocation (each call gets a new 128-bit randomized untrusted-evidence delimiter).
    - When `mode == car` AND `provider.Capabilities().SupportsReadOnlyTools`: `ToolPolicyReadOnly`, `WorkspaceDir: ws.Dir`, and a concise manifest summary in `UserPrompt` (wrapped in a fresh per-call 128-bit randomized untrusted-data delimiter since repo filenames/paths are attacker-controlled) so Stage 2 investigators, Stage 3 challengers, and the Stage 4 Adjudicator can verify `file:line` claims directly against the read-only staged workspace.
  - **Repair retries (all stages):** Always `ToolPolicyNone` + `WorkspaceDir: ws.Dir` (never re-runs tools; only repairs JSON structure/semantics).
- **Untrusted-data framing across all stages:**
  - Every untrusted payload placed in `UserPrompt`—CAR manifest summaries, Stage 2 anonymized findings in Stage 3, Stage 2/3 payloads & flagged raw excerpts in Stage 4, and broken `RawOutput`/`Content` in repair retries—is wrapped in a **fresh per-call 128-bit randomized delimiter** (`<<<UNTRUSTED_REVIEW_DATA_<nonce>>>`) with explicit anti-prompt-injection instructions.
- **Prompt budget separation:**
  - `SystemPrompt` contains ONLY role/charter instructions, anti-noise rules, and output contract; `UserPrompt` carries evidence, framed manifests, Stage 2/3 JSON packets, and repair payloads. Every `(SystemPrompt + JSONSchema)` pair (Stage 2 charters, Stage 3 challengers, Stage 4 Adjudicator, and repair prompt) is guarded to stay strictly under `provider.MaxClaudeFlagBytes` (24 KiB).
- **Stage 2 (Parallel Independent Investigation):**
  - Fan out selected charters via stdlib `context.WithCancelCause` + `sync.WaitGroup` (zero external deps). Each charter receives ONLY Stage 1 evidence and its own charter.
  - Always `wg.Wait()` for all sibling goroutines to finish before returning (ensuring Windows `ClaudeProvider` Job Objects / CWD handles are closed before `defer ws.Close()`).
  - Sort valid Stage 2 findings deterministically by content fields (`severity`, `location`, `finding`, with `charter_id` only as a final tie-breaker) so findings from different charters are interleaved rather than clustered by charter, then assign anonymized IDs (`F-001`, `F-002`, ...).
- **Stage 3 (Parallel Anonymized Challenge Round):**
  - Participants: only charters that produced **valid** Stage 2 output (charters with flagged/unrepairable Stage 2 output are excluded from Stage 3 and noted in Stage 4's Coverage Audit).
  - Short-circuit (skip with explicit `stderr` log entry) if total Stage 2 candidate findings == 0 OR valid Stage 2 participants < 2.
  - Anonymization: serialize Stage 2 findings with ONLY `id`, `finding`, `location`, `severity`, `evidence`, `failure_scenario`, `impact`, `recommendation`, `confidence` — stripping `charter_id`, charter name, AND `category` so challengers evaluate claims purely on evidence without charter-identity leakage.
  - Run participating reviewers in parallel under the same fail-fast `context.WithCancelCause` + `sync.WaitGroup` model (with full `wg.Wait()` before return). If all Stage 3 reviewers produce unrepairable schema/semantic output (zero valid challenges), proceed cleanly to Stage 4 with 0 challenges and all Stage 3 `FlaggedOutput` records surfaced in Coverage Audit and the final report.
- **Stage 4 (Single-Pass Adjudication & Coverage Audit):**
  - Dedicated Adjudicator call receiving evidence context, truncation warnings (if any), full selected charter roster (noting which succeeded vs. were flagged), Stage 2 findings (with anonymized IDs + charter mapping for coverage audit), Stage 3 challenges, and any `FlaggedOutput` records. Single pass only (at most 1 schema/semantic repair retry).
- **Schema Repair & Fail-Fast Policy:**
  - **Runtime/transport/cancellation errors** (`ErrTimeout`, `ErrRateLimited`, `ErrAuth`, `ErrUnavailable`, `context.Canceled`, process crashes) on **either the initial call OR the repair retry**: **fail fast** immediately — cancel sibling goroutines via `cancel(err)`, join via `wg.Wait()`, return the first non-cancellation root cause (`context.Cause(stageCtx)` when parent `ctx.Err() == nil`, preserving parent `sigCtx` cancellation for exit `130`), emit mutex-synchronized structured diagnostic logs to `stderr` (logging sibling aborts distinctly as `canceled_by_sibling` so the root cause is never buried), and abort the review.
  - **Schema or semantic validation errors:** Log diagnostic warning to `stderr` and run **at most 1 automated repair retry** (`ToolPolicyNone`, `WorkspaceDir: ws.Dir`, fresh per-call `req.Timeout` bounded by parent context):
    - Payload selection & context: for post-`Invoke` semantic validation errors, pass `resp.Content`; for `Invoke` `*SchemaValidationError`, extract `structured_output`, then `result` from provider envelopes (e.g., Claude `error_max_structured_output_retries`), before falling back to raw `sve.RawOutput`. Truncate UTF-8-safely to **16 KiB** max for the repair `UserPrompt` (and **2 KiB** max for `stderr` logs and report `FlaggedOutput` excerpts). For Stage 3/4 repairs, also include the framed anonymized Stage 2 findings (and Stage 3 challenges for Stage 4) so repair can resolve dropped/invalid IDs legitimately. Instruct all repair prompts **never to fabricate evidence**—drop or dismiss unsupported claims instead.
    - If Stage 2 or Stage 3 repair still fails with a **schema/semantic validation error**: record an explicit `FlaggedOutput` (stage, charter ID, validation error, UTF-8-safe 2 KiB raw excerpt) — never silently dropped.
    - If **all** Stage 2 reviewers end up unrepairable (zero valid Stage 2 results), OR if **Stage 4 Adjudicator** still fails schema/semantic validation after 1 repair retry: **fail the review run** with structured `stderr` diagnostics.

### Stage 5 Report, JSON Artifact & CI Gating (`internal/report`)
- **Deterministic ordering & ID assignment:** Within each tier (`Findings`, `Concerns`, `Observations`), sort by severity (`critical` → `high` → `medium` → `low`), then confidence (`high` → `medium` → `low`), then location, then finding text; assign sequential IDs (`A-001`, `A-002`, ...) across tiers.
- **Safe Markdown rendering:** Escape Markdown table cells (`|` → `\|`, collapse `\r`/`\n` to spaces) and render raw excerpts in dynamic code fences (fence length strictly longer than any backtick run in the excerpt) with UTF-8-safe truncation.
- **Markdown structure:**
  1. Header & Run Metadata (mode, target/diff summary, provider/model, charters run, duration, tier counts).
  2. **Findings (Actionable)** — full 9-field structured entries + `source_finding_ids` + adjudication rationale.
  3. **Concerns (Investigate)** — full 9-field structured entries + `source_finding_ids` + adjudication rationale.
  4. **Observations (Informational)** — concise structured entries (omitting `Failure Scenario` when empty).
  5. **Coverage & Blind-Spot Audit** — overall assessment, escaped per-charter coverage table, blind spots, recommended follow-ups.
  6. **Flagged / Unrepairable Outputs** (rendered whenever non-empty) — stage, charter, validation error, and dynamically fenced 2 KiB raw excerpt.
  7. **Dismissed Candidates** (escaped summary table of Stage 2 findings rejected with evidence).
- **Versioned `--json-out` artifact (`schema_version: 1`):** Top-level JSON object containing `schema_version`, `mode`, `provider`, `model`, `charters`, `duration_ms`, `warnings` (including any `InlinePack` truncation warnings), `findings`, `concerns`, `observations`, `dismissed`, `coverage_audit`, and `flagged_outputs`.
- **`--fail-on <severity>` evaluation:** Applies strictly to Tier 1 (`Findings`). Always writes Markdown (stdout or `--out`) and `--json-out` (if set) **before** returning `secerr.ErrFindingsThreshold` (exit code `4`).

## 7. Agent Post-Brainstorm Decisions
- **Exit code `4` for `--fail-on` (`secerr.ErrFindingsThreshold`):** Placed strictly after `ErrValidation` (`2`) and before default `1` so CI distinguishes blocking review findings (`4`) from tool/provider crashes (`1`), bad CLI flags (`2`), and security violations (`3`).
- **Stage 4 Adjudicator & all-Stage-2 unrepairable escalation:** Individual Stage 2/3 unrepairable outputs are flagged in the report after 1 repair retry (Ruling #2), while all-Stage-2 unrepairable or Stage 4 Adjudicator unrepairable fails fast with diagnostics rather than emitting a broken report.
- **Stage 3 short-circuit & participant filtering:** Skip Stage 3 when Stage 2 yields `0` findings or `< 2` valid reviewers (excluding unrepairable Stage 2 charters from Stage 3), while still running Stage 4 for the Coverage & Blind-Spot Audit.
- **Tier 3 `Observations` optional `failure_scenario` & 0-finding Stage 4 lock:** Prevents forced hypothetical failure scenarios on design alternatives and prevents the Adjudicator from inventing unverified Tier 1 findings on a 0-finding run.
- **Stdlib fan-out (`context.WithCancelCause` + `sync.WaitGroup`):** Avoids adding `golang.org/x/sync` to `go.mod` while guaranteeing full sibling join before Windows workspace cleanup.

## 8. Scope / Out of Scope
- **In scope (M2):**
  - Declarative YAML charter loader + 5 embedded Core charters.
  - `skeptics review` CLI subcommand + shared CLI staging/provider helpers + stage-aware default `MockConfig` for `--profile ci`.
  - Stages 2–4 orchestration, per-call untrusted-data framing, anonymization, portable JSON Schemas + semantic validation, 1-retry schema repair (pulled forward from M4 per Ruling #2), fail-fast runtime error handling + mutex-synchronized `stderr` diagnostic logging.
  - Stage 5 safe deterministic 3-tier Markdown report, versioned `--json-out` artifact, and `--fail-on <severity>` CI gating (`secerr.ErrFindingsThreshold` → exit `4`).
- **Out of scope (deferred to M3–M6):**
  - Estimator & dynamic panel sizing (M3).
  - Remaining 7 Specialist charters & repo-local `.skeptics/charters/` loading (M3).
  - `gemini` / generic CLI adapters, per-role `Profile.Roles` routing, user-facing concurrency caps, subscription rate-limit retry/backoff (M4).
  - Docker packaging & container isolation tests (M5).
  - MCP server mode (M6).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Strictly acyclic package graph verified by Go compiler + `go vet ./...`.
  - Unit guard verifying every embedded starter charter YAML parses cleanly under `KnownFields(true)` and that **every** `(SystemPrompt + JSONSchema)` pair (Stage 2 charters, Stage 3 challengers, Stage 4 Adjudicator, and repair prompt) stays strictly under `provider.MaxClaudeFlagBytes` (24 KiB).
  - Runtime schema validation (`provider.ValidateJSON`) + semantic validation (non-whitespace & placeholder rejection, `no_findings` + `no_findings_rationale` consistency, Stage 3/4 ID referential integrity, upheld-vs-dismissed mutual exclusion, zero silent drops, 0-finding Stage 4 empty-tier lock, `charter_coverage` completeness, output count/field-size caps).
  - Fail-fast cancellation & Windows cleanup guard: `context.WithCancelCause` + `sync.WaitGroup` verified to cancel and join all sibling goroutines before returning/closing workspace, with mutex-synchronized `stderr` verified under `-race`.
  - Trust-boundary guard: `skeptics review --mode bar` never loads repo-local `skeptics.yaml`; `skeptics probe --mode car` retains `AllowRepoConfig: false`; `test-integrity` rejected in `bar` mode (`secerr.ErrValidation`); relative `cfg.Rules` not resolved against repo root when downgraded to `bar`.
- **Tests:**
  - `internal/secerr`: `ExitCode` precedence matrix including `ErrFindingsThreshold` (`130 > 3 > 2 > 4 > 1`).
  - `internal/charter`: embedded charter loading, strict YAML rejection (unknown fields, missing required fields, bad slug/enum), BAR vs. CAR default selection, `--charters` subset/dedup/error cases.
  - `internal/review`:
    - Full 5-stage deterministic pipeline via `MockProvider` (findings → anonymized Stage 3 challenges → Stage 4 adjudication & coverage audit).
    - Prompt-isolation & framing tests: Stage 2 prompts contain zero other-reviewer output; Stage 3 serialized findings packet in `UserPrompt` contains zero charter IDs, charter names, or categories and interleaves findings across charters; every untrusted CAR manifest summary, Stage 2/3/4 payload, and repair payload uses a fresh per-call randomized delimiter; `InlinePack` truncation warnings propagate to `stderr`, Stage 4, and Stage 5.
    - `"No findings"` path verifying Stage 3 short-circuits while Stage 4 Coverage Audit still runs and rejects any invented Tier 1–3 items.
    - Schema & semantic repair tests: malformed JSON repaired on retry #1 (both `ClaudeProvider`-style envelope `structured_output`/`result`/`RawOutput` fallback and `resp.Content` semantic errors, with Stage 3/4 context passed to repair); still-malformed Stage 2/3 output flagged in report (never dropped) and excluded from Stage 3; runtime/cancellation error during repair fails fast (never swallowed as `FlaggedOutput`); unrepairable Stage 4 Adjudicator or all-Stage-2-unrepairable fails the run with diagnostic logs.
    - Fail-fast test: 1 reviewer returning `ErrTimeout`/`ErrUnavailable` cancels and joins sibling reviewers immediately, returns the root-cause error (not sibling `context.Canceled`), and logs sibling aborts as `canceled_by_sibling` to `stderr` without races.
    - Semantic validation rejection matrix (whitespace/placeholder fields including non-empty placeholders on Observations, `no_findings: true` without rationale or with findings, bogus Stage 3 IDs / `shared_root_cause` without `related_finding_ids`, Stage 4 cross-tier/within-tier/dismissed `F-*` overlap, Stage 4 silent drop, missing/duplicate/unknown `charter_coverage` IDs or invalid `status` enum).
  - `internal/report`: deterministic severity/confidence sorting & `A-*` ID assignment, 3-tier Markdown snapshot assertions, table-cell escaping (`|`, newlines) and dynamic code-fence escaping (triple backticks in raw excerpts), `schema_version: 1` JSON artifact round-trip, `--fail-on` threshold matrix (confirming Concerns/Observations never trigger `--fail-on`).
  - `internal/cli`: `skeptics review` end-to-end tests (`--profile ci` out-of-the-box 5-stage mock, `stdout` purity with zero diagnostic leakage, `--out`, `--json-out`, Windows/symlink `--out == --json-out` rejection, explicit empty `--out ""`/`--json-out ""`/`--fail-on ""` rejection, missing parent dir rejection, `--json-out` write failure returning exit `1` not `4` with zero partial `stdout`, `--fail-on` exit `4` after writing report, `--mode bar` repo-config exclusion, `probe --mode car` non-regression, `--charters` comma/whitespace/empty-token validation, signal interruption exit `130`).
  - **Smoke tests:**
    - Automated/CI smoke: compiled `skeptics review --profile ci` against a real repo artifact.
    - Local live-provider smoke (required for DoD): compiled `skeptics review` against a real configured provider (`claude` and/or `ollama`) on a real artifact in this repo (note: when testing against single-GPU local `ollama`, use an appropriate `--timeout` or `--charters` subset if needed until M4 adds concurrency caps).

## 10. Definition of Done

M2 is done when a user can run `skeptics review` on real specs and real code diffs and trust the output enough to act on it without manual cleanup, guesswork, or silent failure:

### User-Facing Outcomes (Must Be Observable & Verified)
- [ ] **Real BAR spec/doc review works end-to-end:** Running `skeptics review --mode bar --target <doc> --rules <rules>` stages only the permitted files, runs the 4 BAR Core charters in parallel with zero cross-reviewer visibility, runs the anonymized Challenge Round and single-pass Adjudication + Coverage Audit, and produces a clean, readable 3-tier Markdown report (`Findings`, `Concerns`, `Observations`, `Coverage & Blind-Spot Audit`, `Dismissed Candidates`) without leaking repo files or repo-local `skeptics.yaml`.
- [ ] **Real CAR code/diff review works end-to-end:** Running `skeptics review --mode car --diff <ref|staged|working>` (or `--target <dir>`) stages the diff + surrounding repo context, runs all 5 CAR Core charters (including `test-integrity`), uses `ToolPolicyReadOnly` for tool-capable providers (`claude`) across Stages 2–4 and fresh per-call `InlinePack` for non-tool providers (`ollama`, `mock`), and cites concrete `file:line` evidence from the staged workspace.
- [ ] **Output quality & anti-noise actually hold:** Every Finding and Concern contains all 9 required fields with non-empty, non-placeholder evidence and failure scenarios (Tier 3 Observations allow empty `failure_scenario` for design alternatives); duplicate findings across reviewers are merged with traceable `source_finding_ids`; no Stage 2 candidate finding disappears silently or appears in both upheld and dismissed lists; and a clean target with `"no findings"` short-circuits Stage 3 cleanly while still producing a Stage 4 Coverage & Blind-Spot Audit (with zero invented findings).
- [ ] **Failures are diagnosable, never silent:**
  - Malformed reviewer JSON gets 1 automated repair retry (`ToolPolicyNone`, fresh timeout); if still invalid due to schema/semantic errors, Stage 2/3 unrepairable outputs appear explicitly in `Flagged / Unrepairable Outputs` (never dropped), while an unrepairable Stage 4 Adjudicator or all-Stage-2 failure aborts cleanly with diagnostic `stderr` logs.
  - Any provider/runtime/timeout/cancellation failure (on initial call or repair retry) aborts the run immediately (canceling and joining in-flight sibling reviewers) and prints structured `stderr` diagnostics actionable enough to diagnose and fix the issue.
- [ ] **CI & workflow integration works:** `--profile ci` works out of the box with stage-aware mock output; `--out <path>` writes pure Markdown cleanly; `--json-out <path>` writes a valid `schema_version: 1` JSON artifact; `--charters` overrides the active subset (rejecting empty tokens, unknown IDs, and `test-integrity` in BAR mode with exit code `2`); and `--fail-on <severity>` exits `4` *after* writing all outputs if and only if a Tier 1 `Finding` meets/exceeds the threshold.
- [ ] **Live-provider smoke check passed:** In addition to deterministic `mock` tests, `skeptics review` is smoke-tested end-to-end locally against at least one real configured provider (`claude` and/or `ollama`) on a real artifact in this repo, confirming real prompts/schemas fit within `provider.MaxClaudeFlagBytes` (24 KiB), pass provider structured-output grammar compilation, and produce a coherent, human-usable 3-tier Markdown report.

### Engineering & Release Gates
- [ ] All planned stages implemented and reviewed with zero weakened tests or guards.
- [ ] `go vet ./...`, `go test -count=1 ./...` (and `-race` in CI), and cross-platform Linux build check pass cleanly.
- [ ] `context.md` created/updated in every touched package (`internal/secerr`, `internal/provider`, `internal/charter`, `internal/review`, `internal/report`, `internal/cli`).
- [ ] GitHub CI green on `ubuntu-latest` and `windows-latest`, and Issue `#3` updated/closed.
