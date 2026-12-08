# Plan: M9 — Estimator Signal Quality, Plan CAR Mode & Report Ergonomics

- **Spec:** [m9-estimator-plan-car-ergonomics.md](../specs/m9-estimator-plan-car-ergonomics.md)
- **Issue / Epic:** `#12` (Parent: `#9`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M9 (`#12`) in **3 discrete, independently testable Red/Green/Refactor stages**:
1. **Stage 1 — Estimator Signal Quality, Redacted Match Context & Tier 1 `--rules` Promotion (`L4`, `L18`):** Extend the single existing `matchSignal` in place (deleting the bool-only signature) to return structured, single-line `SignalMatch` contexts (`path:<relPath>` or `<relPath>:<line>: <snippet>`, `<= 120` runes) in one pass over already-redacted scanned `RoleTarget`/`RoleDiff`/`RoleTask` chunks; derive `Result.SignalContexts` from `Selected ∪ Skipped` (deduplicated & sorted by signal name); tighten `TargetSpec` specialist activation (`>= 2` distinct signals or `>= 1` path match) with 2:1 `TargetSpec` weighted scoring (preserving `TargetCode` sensitivity/ranking unchanged); promote `HasRules`-driven `ruleset-compliance` to Tier 1 slot #1; surface `signal_contexts` in `service.EstimateJSON`, CLI `estimate`, and MCP `skeptics_estimate`.
2. **Stage 2 — Plan CAR Auto-Selection & End-to-End Isolation Matrix (`L22`):** Add `ClassifyInputsWithRepo(targets, diffSpec, repoRoot)` (with `ClassifyInputs` delegating `""`), wire raw undefaulted `RepoRoot` through `service.ResolveEffectiveMode` and `bootstrap` so `--mode auto --target plan.md --repo <path>` activates Plan CAR (`TargetSpec` + `ModeCAR`), while omitted `--repo` (CLI `review`, CLI `estimate`, MCP `skeptics_estimate`/`skeptics_review`/`skeptics_start_review`) and explicit `--mode bar` remain strictly blind `ModeBAR`, and explicit `--mode car` preserves its `"."` repo fallback.
3. **Stage 3 — Report Readability & Calibration Ergonomics (`L21`):** Add exported `MaxTitleRunes = 120`, `SanitizeSingleLineRunes`, and required single-line `Title` to Stage 4 `AdjudicatedItem` (`validateTitle` delegating to `validateRequiredText`), populate & deep-clone `SourceCharterByID` on `review.Result`, and update `internal/report` with `formatDuration` (round-before-bucket), shared `itemHeadline`, top-of-report `## Triage Summary` 7-column table (when `>= 1` item), charter-attributed `Source Findings` & `Dismissed Candidates`, and additive `title` + `source_charters` in `schema_version: 1` JSON.

**Shared helpers reused/unified:**
- `matchSignal` extended in place in `internal/estimator/signals.go` (single definition; zero bool-only duplicate).
- `deriveResultSignalContexts(selected, skipped []Selection) []SignalMatch` in `internal/estimator/estimate.go`.
- `ClassifyInputsWithRepo` in `internal/estimator/classify.go` (sole production classifier across `service.ResolveEffectiveMode`, `service.Estimate`, `service.Review`, CLI, and MCP).
- `service.EstimateJSON` / `EstimateSelectionJSON` (aliased by `internal/cli/estimate.go` and returned by MCP `skeptics_estimate`).
- `review.MaxTitleRunes` + `validateRequiredText` + `review.SanitizeSingleLineRunes` reused by `internal/review` and `internal/report`.
- `itemHeadline` and `escapeTableCell` in `internal/report/markdown.go`.
- `NormalizeResult` in `internal/review/normalize.go` (deep-clones `SourceCharterByID`).

---

## Stage 1: Estimator Signal Quality, Match Context & Tier 1 `--rules` Promotion (`L4`, `L18`)
**Files touched:**
- `internal/estimator/types.go`
- `internal/estimator/signals.go`
- `internal/estimator/estimate.go`
- `internal/estimator/estimator_test.go`
- `internal/service/estimate.go`, `internal/service/service_test.go`
- `internal/cli/estimate.go`, `internal/cli/review_test.go` (or existing CLI estimate tests)
- `internal/mcpserver/server_test.go`
- `internal/estimator/context.md`, `internal/service/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `SignalMatch{Signal, Kind, Context}` (`Kind`: `"path"` | `"content"`):
    - Path matches format `Context` as `"path:" + relPath`; content matches format `Context` as `fmt.Sprintf("%s:%d: %s", relPath, lineNum, trimmedLine)`.
    - `Context` sanitized to single-line (newlines/tabs/control chars `< 0x20` / `0x7f` collapsed to spaces, trimmed) and truncated on UTF-8 rune boundaries to `<= 120` runes.
    - Attached to `estimator.Selection` (both `Selected` and `Skipped`) with one deduplicated entry per distinct matched signal, sorted by `Signal` ascending; `Result.SignalContexts` derived deterministically from `Selected ∪ Skipped` (deduplicated by `Signal`, sorted by `Signal` ascending).
  - Role-scoping invariant: ONLY `RoleTarget`, `RoleDiff`, and `RoleTask` feed `scannedFile` chunks and `extractedPaths` (staged relPaths only — never prose-parsed paths); `RoleRepo`, `RoleContext`, and `RoleRules` remain skipped (`continue`).
  - `TargetSpec` specialist threshold: `hasPathMatch || len(distinctMatched) >= 2`; 1 content-only match (even repeated across many lines/files) is placed in `Skipped` with reason `"below spec signal threshold (1 content match; need >= 2 or path match)"` and preserves its `MatchedSignals` and `SignalContexts`.
  - `TargetSpec` weighted scoring: `pathMatches*2 + contentMatches` (tiebreak: `SourceRepo`, then canonical catalog order). `TargetCode` keeps `len(matched)` unchanged.
  - Tier 1 ordering: when `metrics.HasRules == true`, `ruleset-compliance` is added **first** in Tier 1 (`"tier 1 ruleset trigger (--rules provided)"`), ahead of `.skeptics/` triggers (`security-abuse`, `ruleset-compliance`). When both trigger on `ruleset-compliance`, merge/preserve both trigger notes in `Reason`; any displaced Tier 1 charter (e.g. `security-abuse` at `--max-reviewers 1`) is recorded in `Skipped` with `"capped by --max-reviewers"`.
- **Failing tests to write first:**
  1. `TargetSpec` distinct-signal threshold test (`A-002`): 1 content signal (`"token"`) repeated on 4 lines across 2 target files → specialist skipped with `"below spec signal threshold..."`, BOTH `Skipped[i].SignalContexts` and top-level `Result.SignalContexts` contain exactly 1 entry for `"token"` with `Kind == "content"` and `<relPath>:<line>: ...` format; 2 distinct signals OR 1 path signal → selected; `TargetCode` with 1 signal → still selected.
  2. `TargetSpec` 2:1 weighted scoring boundary tests (`A-004`):
     - (a) 1 path vs 1 content (catalog order favors content) → path specialist wins.
     - (b) 1 path vs 2 content (catalog order favors content, both built-in) → score tie (`2 == 2`) resolved by catalog order (content wins — catches `*3` over-weighting!).
     - (c) 1 path vs 3 content (catalog order favors path) → content specialist wins (`3 > 2`).
     - (d) `TargetCode` ranking regression test confirming unchanged `len(matched)` order.
  3. `matchSignal` context format & sanitization table tests (`A-005`): path match (`Kind == "path"`, `Context == "path:<relPath>"`), content match (`Kind == "content"`, `Context == "<relPath>:<line>: <snippet>"`), line > 120 runes, CRLF/multiline input, multibyte UTF-8 rune at the 120-rune cut boundary, and signal appearing only beyond the 64 KiB file prefix (no match).
  4. Service-level secret redaction test (`A-009`): write a raw `API_TOKEN=sk-live-secret1234567890` to a temp target file, run `service.Estimate`, and assert the raw token appears **nowhere** in serialized `EstimateJSON` while `[REDACTED` appears in `signal_contexts`.
  5. Plan CAR role-scoping test (`A-015`): `ModeCAR` + `TargetSpec` where `RoleRepo` contains `internal/auth/oauth.go` and `skeptics.yaml`, and target prose mentions `skeptics.yaml` once → neither activates specialists nor fires Tier 1 `.skeptics/` triggers.
  6. `L18` Tier 1 `--rules` promotion tests (`A-001`, `A-003`):
     - (a) BOTH `--rules` and `.skeptics/` target path at `--max-reviewers 1` → `Selected == ["ruleset-compliance"]` with reason containing `"tier 1 ruleset trigger (--rules provided)"` AND `.skeptics/` note; `security-abuse` present in `Skipped` with `"capped by --max-reviewers"`.
     - (b) Negative case: `HasRules == false` with `.skeptics/` at `--max-reviewers 1` → `security-abuse` wins (not `ruleset-compliance`).
     - (c) Isolated `--rules` ONLY (no `.skeptics/` paths) at `--max-reviewers 1` → `Selected == ["ruleset-compliance"]` with exact reason `"tier 1 ruleset trigger (--rules provided)"` (defeating any `.skeptics/`-only reorder!).
  7. Service/CLI/MCP `signal_contexts` golden determinism test (`A-005`): 2 specialists share a signal and a 3rd sorts earlier → assert exact sorted, deduplicated `signal_contexts` slice and byte-identical `EstimateJSON` across two runs, plus CLI text output and MCP `skeptics_estimate` output.
- **Pseudocode:**
  ```go
  // internal/estimator/types.go
  type SignalMatch struct {
      Signal  string `json:"signal"`
      Kind    string `json:"kind"`    // "path" or "content"
      Context string `json:"context"` // single-line, <= 120 runes
  }

  // internal/estimator/signals.go (extends matchSignal IN PLACE — deletes bool-only version)
  type scannedFile struct {
      relPath string
      content string
  }
  func matchSignal(signal string, lowerPaths, origPaths []string, pathSegments map[string]string, files []scannedFile) (SignalMatch, bool)
  ```

### 2. Deliberate Break / Stress Check
- Temporarily change `TargetSpec` threshold from `>= 2` to `>= 1` and confirm Test #1 fails.
- Temporarily change `TargetSpec` path weight from `*2` to `*3` and confirm Test #2(b) fails.
- Temporarily delete the `metrics.HasRules` Tier 1 block (or swap `.skeptics/` ahead of it) and confirm Tests #6(a) and #6(c) fail.

### 3. Green (Minimal Implementation)
- Extend `matchSignal` in place (deleting the bool-only signature), add `SignalMatch`, `sanitizeContextSnippet`, `deriveResultSignalContexts`, `TargetSpec` threshold + 2:1 scoring, and Tier 1 `HasRules`-first ordering.
- Expose `SignalContexts []estimator.SignalMatch` (`json:"signal_contexts,omitempty"`) on `service.EstimateSelectionJSON` and `service.EstimateJSON`, and print concise match contexts in `cli.writeEstimateText`.
- Update any existing estimator tests affected by the new `TargetSpec` `>= 2` threshold or Tier 1 `HasRules` ordering.
- Verify: `go vet ./internal/estimator/... ./internal/service/... ./internal/cli/... ./internal/mcpserver/... && go test -count=1 ./internal/estimator/... ./internal/service/... ./internal/cli/... ./internal/mcpserver/...`.

### 4. Refactor & Stage Exit
- Run `rg -n "func matchSignal" internal/estimator` and confirm exactly **1** definition exists (`A-008`).
- Update `internal/estimator/context.md` and `internal/service/context.md`.

---

## Stage 2: Plan CAR Auto-Selection & End-to-End Isolation Matrix (`L22`)
**Files touched:**
- `internal/estimator/classify.go`
- `internal/estimator/estimator_test.go`
- `internal/service/bootstrap.go`, `internal/service/service.go`, `internal/service/service_test.go`
- `internal/cli/review_test.go`
- `internal/mcpserver/server.go`, `internal/mcpserver/server_test.go`, `internal/mcpserver/jobs_test.go` (or existing job tests)
- `internal/estimator/context.md`, `internal/service/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `ClassifyInputsWithRepo(targets []string, diffSpec, repoRoot string) (InputClassification, error)`:
    - Rejects whitespace-only non-empty `repoRoot` (`repoRoot != "" && strings.TrimSpace(repoRoot) == ""`) with `secerr.ErrValidation` (in addition to `service.validateRepoRoot` guarding all modes upfront).
    - When `diffSpec == ""` and no target is code (`TargetSpec`): returns `ModeCAR` if `repoRoot != ""` (raw, undefaulted user input), else `ModeBAR`.
  - `ClassifyInputs(targets, diffSpec)` delegates directly to `ClassifyInputsWithRepo(targets, diffSpec, "")`.
  - `service.ResolveEffectiveMode` and `bootstrap` pass raw `opts.repoRoot` into `ClassifyInputsWithRepo` *before* `bootstrap.go` applies the `"."` CAR fallback.
  - Explicit `--mode bar` ALWAYS wins over `RecommendedMode` (zero `RoleRepo` files staged); explicit `--mode car` ALWAYS forces `ModeCAR` and defaults omitted `repoRoot` to `"."`.
- **Failing tests to write first:**
  1. `ClassifyInputsWithRepo` matrix:
     - `(spec, "", "")` → `TargetSpec` + `ModeBAR`
     - `(spec, "", "/repo")` → `TargetSpec` + `ModeCAR` (Plan CAR)
     - `(spec, "", "   ")` → `secerr.ErrValidation`
     - `(code, "", "")` → `TargetCode` + `ModeCAR`
     - `(spec, "working", "")` → `TargetCode` + `ModeCAR`
  2. Full entry-point matrix across **CLI `review`**, **CLI `estimate`**, **Service**, **MCP sync (`skeptics_estimate`, `skeptics_review`)**, and **MCP async (`skeptics_start_review` / `jobs.go`)** (`A-006`, `A-010`, `A-017`):
     - `mode: auto`, spec target, explicit `repo` → `ModeCAR`, `TargetKind == "spec"`, staged workspace contains both `RoleTarget` and `RoleRepo`.
     - `mode: auto`, spec target, **omitted `repo` (`""`)** → `ModeBAR`, `TargetKind == "spec"`, **zero** `RoleRepo` files staged.
     - `mode: bar`, spec target, explicit `repo` → `ModeBAR`, **zero** `RoleRepo` files staged.
     - `mode: car`, spec target, **omitted `repo` (`""`)** → `ModeCAR`, `repo` defaults to `"."`, `RoleRepo > 0` (`A-006`).
     - `mode: car` and `mode: bar` with whitespace-only `repo: "   "` → `secerr.ErrValidation` (`A-017`).

### 2. Deliberate Break / Stress Check
- Temporarily default `repoRoot = "."` before calling `ClassifyInputsWithRepo` in `bootstrap.go` (and in `mcpserver/jobs.go`) and confirm the no-repo CLI `review`, CLI `estimate`, MCP sync, and MCP async (`skeptics_start_review`) BAR-isolation tests fail immediately.

### 3. Green (Minimal Implementation)
- Implement `ClassifyInputsWithRepo` in `internal/estimator/classify.go`.
- Wire `ClassifyInputsWithRepo` in `internal/service/service.go` (`ResolveEffectiveMode`) and `internal/service/bootstrap.go`.
- Update MCP tool descriptions in `internal/mcpserver/server.go` (`skeptics_review`, `skeptics_start_review`, `skeptics_estimate`) to document Plan CAR auto-selection when `repo` is provided with spec/plan `targets` under `mode: "auto"`.
- Verify: `go vet ./... && go test -count=1 ./internal/estimator/... ./internal/service/... ./internal/cli/... ./internal/mcpserver/...`.

### 4. Refactor & Stage Exit
- Run `rg -n "ClassifyInputs\(" --type go` and confirm zero non-test production callers outside `ClassifyInputs` itself (`A-020`).
- Update `internal/estimator/context.md` and `internal/service/context.md`.

---

## Stage 3: Report Readability & Calibration Ergonomics (`L21`)
**Files touched:**
- `internal/review/types.go`
- `internal/review/schemas.go`
- `internal/review/validate.go`
- `internal/review/framing.go`
- `internal/review/normalize.go`
- `internal/review/orchestrator.go`
- `internal/review/prompts.go`
- `internal/review/validate_test.go`, `internal/review/prompts_test.go`, `internal/review/orchestrator_test.go`
- `internal/report/markdown.go`, `internal/report/json.go`, `internal/report/report_test.go`
- `internal/service/mock.go` (and any Stage 4 mock JSON fixtures in `cli`/`mcpserver`/`service`)
- `internal/review/context.md`, `internal/report/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - Export `MaxTitleRunes = 120` in `internal/review/validate.go` and `SanitizeSingleLineRunes(s string, maxRunes int) string` in `internal/review/framing.go` (reused by `internal/report/markdown.go` — zero duplicated truncation/single-line helpers, `A-011`).
  - Add `Title string` (`json:"title"`) to `AdjudicatedItem` (Stage 4 only; `Finding` untouched) and require `"title": {"type": "string", "minLength": 1}` in `rawStage4Schema` (`findings`, `concerns`, `observations`).
  - `validateTitle(stage, field, val string) error`: delegates to `validateRequiredText(stage, field, val)` first (`A-011`), then checks `utf8.RuneCountInString(val) <= MaxTitleRunes` and rejects any rune `< 0x20` or `== 0x7f` (`\r`, `\n`, control chars).
  - `ValidateStage4PromptBudget` verifies Stage 4 prompt + expanded schema stays `<= 24 KiB` in BAR and CAR (covering both `toolsEnabled=false` and `toolsEnabled=true`).
  - `Result.SourceCharterByID map[string]string` populated in `Run()` for all `F-*` and `S3-*` findings and deep-cloned in `NormalizeResult` (omitted when empty in JSON `source_charters,omitempty`).
  - `formatDuration(d time.Duration) string` clamps negatives (`< 0` → `0ms`) and rounds to display precision **before** selecting bucket (`999600µs` → `1.0s`, `59.95s` → `1m 00s`, `299.6s` → `5m 00s`, `3599.9s` → `1h 00m 00s`).
  - Shared `itemHeadline(item review.AdjudicatedItem) string` (using `review.SanitizeSingleLineRunes`) used by BOTH `### A-001: <headline>` and `## Triage Summary` table.
- **Failing tests to write first:**
  1. `ValidateStage4` `title` boundary tests: accepts exact `120` ASCII runes and exact `120` multibyte UTF-8 runes, rejects `121` runes, rejects blank/placeholder (`""`, `"n/a"`, `"tbd"`), rejects `"\n## Injected"`, `"\r"`, and `"\x00"` across all 3 tiers (`findings`, `concerns`, `observations`).
  2. `ValidateStage4PromptBudget` passes `<= 24 KiB` in BAR (`tools=false`) and CAR (`tools=false`, `tools=true`) with the new `title` schema & prompt instructions.
  3. `Run()` populates `SourceCharterByID` for both `F-*` and `S3-*` findings; `NormalizeResult` deep-clones `SourceCharterByID` (mutating returned map leaves input unchanged).
  4. `internal/report`:
     - `## Triage Summary` table rendered immediately after `## Run Metadata` / `### Warnings` when `>= 1` item exists, exact 7-column header `| ID | Tier | Severity | Confidence | Basis | Title | Location |` (`A-012`), escaped via `escapeTableCell`, and omitted when `0` items exist.
     - `itemHeadline` + renderer injection tests (`A-007`): uses `Title` when present (+ renders `- **Finding:** <item.Finding>` below `- **Location:**`), falls back to `SanitizeSingleLineRunes(Finding, review.MaxTitleRunes)` when `Title == ""`; both empty-`Title` `Finding` containing `"\r\n## Injected | col"` AND direct `Title` containing `"\r\n## Injected | col"` render as a single line with zero injected `##` headings and intact table rows.
     - `formatDuration` rounding boundaries (`A-013`): `-5ms` (`0ms`), `0ms`, `320ms`, `999ms`, `999600µs` (`1.0s`), `1s` (`1.0s`), `48.2s`, `59.95s` (`1m 00s`), `60s` (`1m 00s`), `299.6s` (`5m 00s`), `3599.9s` (`1h 00m 00s`), `3600s` (`1h 00m 00s`), `1h 02m 05s`.
     - Charter attribution on `Source Findings` and `Dismissed Candidates`: `F-001 (security-abuse), S3-001 (hostile-generalist)`, bare `F-002` fallback when charter missing (never `F-002 ()`).
     - `schema_version: 1` JSON includes `"title"` on every `AdjudicatedItem`, includes `"source_charters"` when non-empty, and omits `"source_charters"` key when empty.

### 2. Deliberate Break / Stress Check
- Temporarily allow `\n` in `validateTitle` and confirm the validator injection test fails.
- Temporarily remove single-line collapsing from `itemHeadline` and confirm the renderer injection test (`\r\n## Injected` in `Finding`/`Title`) fails (`A-007`).
- Temporarily select `formatDuration` bucket before rounding and confirm `999600µs` (`1000ms` instead of `1.0s`) and `59.95s` (`60.0s` instead of `1m 00s`) fail.
- Temporarily shallow-copy `SourceCharterByID` in `NormalizeResult` and confirm the deep-clone mutation test fails.

### 3. Green (Minimal Implementation)
- Add `MaxTitleRunes`, `SanitizeSingleLineRunes`, `Title`, and `SourceCharterByID` in `internal/review`, update `rawStage4Schema`, `validateAdjudicatedTier`, `BuildStage4SystemPrompt`, `NormalizeResult`, and `Run()`.
- Update `internal/report/markdown.go` and `internal/report/json.go`.
- Update Stage 4 mock JSON fixtures across `internal/review`, `internal/report`, `internal/service`, `internal/cli`, `internal/mcpserver`.
- Verify: `go vet ./...`, Linux cross-compile `go vet ./...`, and `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Confirm `itemHeadline` is the sole headline formatter across both Triage Summary Table and `writeTierItems`.
- Update `internal/review/context.md` and `internal/report/context.md`.

---

## DoD Measurement & Verification Matrix
How each Definition of Done item from the spec is objectively measured and verified:

| DoD Item | Objective Measurement / Metric | Automated Verification | Live / Smoke Verification |
| --- | --- | --- | --- |
| **DoD #1 (`L4`, `L18`):** Spec signal precision, redacted match context, Plan CAR role isolation, Tier 1 `--rules` | - Stray/repeated single prose keyword on `TargetSpec` → `0` false specialist activations (`Skipped` with threshold reason + `1` `SignalContexts` entry in both `Skipped` and `Result`).<br>- `SignalContexts`: `100%` single-line, `<= 120` runes, sorted & deduplicated, `0` raw secret leaks (`service.Estimate` end-to-end).<br>- Plan CAR `RoleRepo` paths/`skeptics.yaml` → `0` specialist/Tier-1 triggers.<br>- `--rules` alone AND `--rules` + `.skeptics/` at `--max-reviewers 1` → `ruleset-compliance` selected (`100%`). | `go test -count=1 -v ./internal/estimator/... ./internal/service/... ./internal/mcpserver/...` (threshold, 2:1 boundary, context format/sanitization, service-level secret redaction, Plan CAR role-scoping, and isolated + combined `--max-reviewers 1` tests). | Run `skeptics estimate --target docs/specs/m9-estimator-plan-car-ergonomics.md --json` and verify `signal_contexts` populated and single-keyword specialists skipped. |
| **DoD #2 (`L22`):** Seamless Plan CAR vs. strict blind BAR | - `mode: auto` + `.md` + explicit `--repo` → `effective_mode == "car"`, `target_kind == "spec"`, `RoleRepo > 0`.<br>- `mode: auto` + `.md` + omitted `--repo` (CLI `review`, CLI `estimate`, MCP sync & async `skeptics_start_review`) → `effective_mode == "bar"`, `RoleRepo == 0`.<br>- `mode: bar` + `.md` + explicit `--repo` → `effective_mode == "bar"`, `RoleRepo == 0`.<br>- `mode: car` + `.md` + omitted `--repo` → `effective_mode == "car"`, `repo == "."`, `RoleRepo > 0`. | `ClassifyInputsWithRepo` matrix + end-to-end CLI/service/MCP sync+async tests (`go test -count=1 ./internal/estimator/... ./internal/service/... ./internal/cli/... ./internal/mcpserver/...`). | Run `skeptics estimate --target docs/plans/m9-estimator-plan-car-ergonomics.md --repo . --json` (`mode: "car"`, `target_kind: "spec"`) vs. without `--repo` (`mode: "bar"`). |
| **DoD #3 (`L21`):** Scannable Markdown + backward-compatible JSON | - `>= 1` items → `## Triage Summary` 7-column table present right after Run Metadata/Warnings; `0` items → omitted.<br>- Every `### A-001:` heading `<= 120` runes, single-line, immune to `\r\n##` injection.<br>- `formatDuration` passes all 13 boundary cases (`-5ms`, `999600µs` → `1.0s`, `59.95s` → `1m 00s`, etc.).<br>- Every `Source Findings` & `Dismissed` ID shows `(charter-id)` when known, bare ID when unknown.<br>- `schema_version == 1`, additive `title` + `source_charters`. | `go test -count=1 -v ./internal/report/... ./internal/review/...` (7-column header snapshot, injection escaping, duration boundaries, attribution, and JSON contract tests). | Inspect live Plan CAR smoke report Markdown & JSON to confirm executive summary table, human-readable duration, concise titles, and charter attribution render cleanly. |
| **DoD #4 (`L21` + `L22`):** Title validation, 24 KiB budget & live Plan CAR | - `ValidateStage4` accepts exact `120` ASCII & multibyte runes, rejects `121` runes and control chars.<br>- `len(BuildStage4SystemPrompt) + len(Stage4Schema) <= 24576` bytes in BAR & CAR.<br>- Advisory live Plan CAR run completes `status=ok` within retry budget, every item has valid `title` (`<= 120` runes) and `evidence_basis`. | `ValidateStage4` title boundary tests + `ValidateStage4PromptBudget` (`go test -count=1 ./internal/review/...`). | Build `skeptics-m9` binary and run live Plan CAR (`--target docs/plans/m9-estimator-plan-car-ergonomics.md --repo .` under default `--mode auto`, `--out` + `--json-out`). |

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...`
  - Linux cross-compile check: `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./...; Remove-Item Env:GOOS, Env:GOARCH`
  - `go test -count=1 ./...`
- **Live Plan CAR Smoke Test:**
  - Build scratch binary and run `review --target docs/plans/m9-estimator-plan-car-ergonomics.md --repo . --out <md> --json-out <json>` (using default `--mode auto` to prove Plan CAR activates automatically!).
  - Verify `mode=car`, `target_kind=spec`, `schema_version=1`, `0` empty/overlong titles, `## Triage Summary` present, human-readable duration, and charter attribution on `Source Findings`.
- **Milestone Adversarial Review (SOP):**
  - Run **Council of Skeptics CAR** over the completed M9 diff (`addf2c4..HEAD`) after all 3 stages are green, fix any actionable findings, and re-verify.
- **CI & Ship:**
  - Commit cleanly, push to `origin master`, close Issue `#12` and Epic `#9`.
- **User-Facing Docs & `context.md` Updates (covering M7–M9):**
  - `README.md`: update `test-integrity` (specs/plans + code, no longer "code only"), add Plan CAR (`--target plan.md --repo .` under `--mode auto`), update Stage 3 (`S3-*` promotion & recommendation challenges) and Stage 5 (Triage Summary Table, concise `title`, `evidence_basis`, `verification_hint`, charter-attributed `Source Findings`), update `skeptics_get_review` `wait_seconds` (`45` default / `120` max) and multi-target `-plus-N` report filenames, and note `signal_contexts` in `estimate`.
  - `docs/mcp.md`: sync `wait_seconds` (`45` default / `120` max), `next_action`, Plan CAR (`repo` + spec `targets` under `mode: "auto"`), and `signal_contexts` in `skeptics_estimate`.
  - `internal/estimator/context.md`
  - `internal/service/context.md`
  - `internal/review/context.md`
  - `internal/report/context.md`
  - `internal/cli/context.md`
  - `internal/mcpserver/context.md`

## Adversarial Review Log
- **Findings addressed (Council of Skeptics BAR on plan + spec, 6 reviewers including `test-integrity`, `6m51s`, 0 timeouts):**
  - `A-001` (High): Added isolated `--rules`-only L18 test at `--max-reviewers 1` asserting exact reason `"tier 1 ruleset trigger (--rules provided)"`.
  - `A-002` (Medium): Derived `Result.SignalContexts` from `Selected ∪ Skipped` (deduplicated & sorted) and asserted both `Skipped` and top-level `Result` in Test #1.
  - `A-003` (Medium): Preserved both trigger reasons when deduplicating `ruleset-compliance` and asserted displaced `security-abuse` appears in `Skipped` at `--max-reviewers 1`.
  - `A-004` (Medium): Pinned scoring boundary case (b) so catalog order favors content on tie (catching `*3` over-weighting) and added `*3` deliberate break.
  - `A-005` (Medium): Added explicit `<relPath>:<line>: <snippet>` / `path:<relPath>` format tests and byte-identical `EstimateJSON` determinism test.
  - `A-006` & `A-010` & `A-017` (Medium/Low): Added explicit `mode: car` (omitted `repo` → `.`), async MCP `skeptics_start_review` (`jobs.go`), and whitespace `repo: "   "` rows to the Stage 2 matrix + deliberate break.
  - `A-007` (Medium): Added renderer-level `\r\n## Injected` + `|` tests on both empty-`Title` `Finding` and direct `Title`, plus deliberate break removing single-line collapse.
  - `A-008` & `A-011` (Medium): Extended `matchSignal` in place (deleting bool-only duplicate), delegated `validateTitle` to `validateRequiredText`, and unified on one exported `review.SanitizeSingleLineRunes`.
  - `A-009` (Medium): Promoted secret redaction test to `service.Estimate` over a real temp file containing `API_TOKEN=sk-...` so Stage 1 redaction is genuinely exercised.
  - `A-012`, `A-013`, `A-016`, `A-020` (Low): Added exact 7-column Triage Summary header assertion, `-5ms` & `999600µs` `formatDuration` tests, advisory retry-budget phrasing on DoD #4 live smoke, and `rg` production-caller check for `ClassifyInputs`.
- **Findings disputed:** None.
