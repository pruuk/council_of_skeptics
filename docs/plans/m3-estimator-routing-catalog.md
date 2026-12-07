# Plan: M3 — Estimator, Dynamic Routing & Full 12-Charter Catalog

- **Spec:** [docs/specs/m3-estimator-routing-catalog.md](../specs/m3-estimator-routing-catalog.md)
- **Issue / Epic:** `#4` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan builds M3 in 5 discrete, independently reviewable Red/Green/Refactor stages with **zero new external `go.mod` dependencies**, keeping `go vet ./... && go test -count=1 ./...` **100% green at the end of every single stage**:
1. **Stage 1:** Shared `internal/safeyaml` trust-boundary YAML reader (with build-tagged Unix `O_NONBLOCK` / Windows open) + `internal/config` extensions (`max_reviewers`, `default_mode: auto`, `validateRepoMode`, `RepoDowngradedMode`) + minimal `bootstrap.go` `"auto"` fallback.
2. **Stage 2:** Full 12 built-in YAML charters (7 new Specialists), canonical `charter.CompatibleWith`, `SelectForTarget`, and hardened CAR-only additive `LoadRepoCharters` (`internal/charter`).
3. **Stage 3:** Pure deterministic `internal/estimator` (Phase A `ClassifyInputs` + Phase B `Estimate` with full-patch header extraction, Windows slash normalization, smart signal matching, scope tiers, `Skipped` reasons, and 3-tier capped panel selection).
4. **Stage 4:** `AccessPolicy`, runtime `ValidateCharterPromptBudget`, `Request.Estimate` + `stderr` Estimator diagnostics + normalized `*EstimateSummary`, and Stage 5 Markdown/JSON rendering (`internal/review`, `internal/report`).
5. **Stage 5:** 4-caller `bootstrap.go` mode resolution + shared `prepareReviewPanel` helper, `--max-reviewers` / `--access` overrides, decoupled dynamic `--profile ci` mock, `skeptics estimate` subcommand, and `skeptics review` wiring (`internal/cli`).

**Package dependency graph (strictly acyclic):**
`cmd/skeptics` → `internal/cli` → `{internal/config, internal/evidence, internal/provider, internal/charter, internal/estimator, internal/review, internal/report, internal/secerr}`;
`internal/report` → `{internal/review, internal/evidence, internal/secerr}`;
`internal/review` → `{internal/charter, internal/evidence, internal/provider, internal/secerr}`;
`internal/estimator` → `{internal/charter, internal/evidence, internal/secerr}`;
`internal/config` & `internal/charter` → `{internal/safeyaml, internal/secerr, yaml.v3}`;
`internal/safeyaml` → `{internal/secerr, yaml.v3}`.

**Shared helpers & unification targets:**
- `internal/safeyaml` — Single confined-dir/regular-file reader (`os.OpenRoot`, `Lstat`, Unix `O_NONBLOCK`, `EvalSymlinks`+canonical path check, 64 KiB cap) and `yaml.Node` single-doc/alias-bomb decoder shared by `internal/config` and `internal/charter`.
- `internal/charter.Charter.CompatibleWith(mode, targetKind)` — Single canonical 4×3 compatibility truth table shared by `charter.SelectForTarget` and `estimator.Estimate`.
- `internal/review.ValidateCharterPromptBudget` — Single runtime 24 KiB guard (`provider.MaxClaudeFlagBytes`) shared by `review.Run`, `skeptics estimate`, and `prompts_test.go`.
- `internal/cli/bootstrap.go` — Unified `stageFlags`, `providerFlags`, `loadTwoPhaseConfig`, and `prepareReviewPanel` shared across `probe`, `stage`, `review`, and `estimate`.

---

## Stage 1: Shared `internal/safeyaml` & `internal/config` Extensions
**Files touched:** `internal/safeyaml/safeyaml.go`, `internal/safeyaml/open_unix.go`, `internal/safeyaml/open_windows.go`, `internal/safeyaml/safeyaml_test.go`, `internal/safeyaml/context.md`, `internal/config/config.go`, `internal/config/load.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `internal/config/context.md`, `internal/cli/bootstrap.go` (minimal Phase 1 & Phase 2 `"auto"` fallback so `go test ./...` stays green)

1. **Red (Tests & Guards First)**
   - Guards in `internal/safeyaml`:
     - Build-tagged `openRootReadOnly(root *os.Root, relPath string) (*os.File, error)`: `open_unix.go` uses `root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)` (preventing FIFO TOCTOU hangs); `open_windows.go` uses `root.Open(relPath)`.
     - `VerifyConfinedDir(root *os.Root, repoRoot, relDir string) error`: takes `*os.Root` (zero TOCTOU gap); `root.Lstat(relDir)` returns `os.ErrNotExist` if missing; rejects `ModeSymlink`, `ModeIrregular` (Windows NTFS junctions), or `!IsDir()` with `secerr.ErrTrustBoundary`; verifies `filepath.EvalSymlinks(filepath.Join(repoRoot, relDir)) == filepath.Join(canonRoot, filepath.Clean(relDir))` (blocking both escaping AND in-repo symlink/junction redirects).
     - `ReadConfinedRegularFile(root *os.Root, repoRoot, relPath string, maxBytes int64) ([]byte, error)`: `root.Lstat` returns `os.ErrNotExist` for missing files while rejecting dangling/live symlinks and non-regular files (`ErrTrustBoundary`); opens via `openRootReadOnly` + post-open `f.Stat().Mode().IsRegular()`; verifies canonical `EvalSymlinks` equality inside `canonRoot`; caps via `io.LimitReader(f, maxBytes+1)` (`> maxBytes` → `ErrTrustBoundary`).
     - `DecodeSingleDocNoAliases(data []byte, out any, sentinel error) error`: decodes into `yaml.Node`; on empty/comment-only input (`io.EOF` / empty node) returns `nil` leaving `out` zeroed (so `loadUntrustedRepoConfig` allows empty `skeptics.yaml` while `LoadRepoCharters` fails in `Charter.Validate()`); rejects multi-doc YAML (`---`), any `yaml.AliasNode`, and unknown fields (`KnownFields(true)`), wrapping failures with `sentinel` (`secerr.ErrTrustBoundary`).
   - Guards in `internal/config`:
     - `Config.MaxReviewers int` (`yaml:"max_reviewers,omitempty"`, default `6`, `*int` in `trustedConfigRaw` so explicit `max_reviewers: 0` fails `secerr.ErrValidation`, `CLIOverrides.MaxReviewers`, NOT in `repoConfigRaw`).
     - `Config.RepoDowngradedToBAR bool` (`yaml:"-"`, set `true` when Layer 3 `skeptics.yaml` explicitly specifies `default_mode: bar` so Stage 5 Phase 2 can honor CAR→BAR repo downgrade without clearing Layer 6 `--mode auto` over Layer 2/4 `default_mode: bar`).
     - `DefaultConfig().DefaultMode = "auto"`; `ValidateMode` accepts `""`, `"auto"`, `"bar"`, `"car"`.
     - Dedicated `validateRepoMode(mode string) error` in `loadUntrustedRepoConfig` accepting ONLY `""`, `"bar"`, `"car"`, returning `secerr.ErrTrustBoundary` (exit `3`) on `"auto"` or any invalid value.
   - Transitional fallback in `internal/cli/bootstrap.go`: resolve `"auto"` in Phase 1 (`policyNever`→`"bar"`, `policyCAROnly`→`"car"`) and Phase 2 (`"auto"`→`"car"`) so `go test ./...` passes 100% after Stage 1 (replaced by full Estimator routing in Stage 5).
   - Failing tests:
     - `internal/safeyaml/safeyaml_test.go`: valid file, missing file (`os.ErrNotExist`), empty/comment-only YAML returns `nil`, symlink/NTFS-junction dir escape AND in-repo dir redirect (`ErrTrustBoundary`), leaf symlink & dangling symlink (`ErrTrustBoundary`), >64 KiB cap, multi-doc YAML, <1 KiB alias bomb, unknown field.
     - `internal/config/config_test.go`: `DefaultConfig().MaxReviewers == 6` & `DefaultMode == "auto"`; explicit `max_reviewers: 0` in trusted YAML → `ErrValidation`; `CLIOverrides.MaxReviewers` precedence; `RepoDowngradedToBAR == true` when repo sets `default_mode: bar`; repo-local `skeptics.yaml` setting `max_reviewers: 3` or `default_mode: auto` → `ErrTrustBoundary`.
   - Interface / pseudocode:
     ```go
     // internal/safeyaml/safeyaml.go
     const DefaultMaxUntrustedBytes int64 = 64 << 10

     func VerifyConfinedDir(root *os.Root, repoRoot, relDir string) error
     func ReadConfinedRegularFile(root *os.Root, repoRoot, relPath string, maxBytes int64) ([]byte, error)
     func DecodeSingleDocNoAliases(data []byte, out any, sentinel error) error
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily let `validateRepoMode` accept `"auto"` and skip `hasAliasNode` in `DecodeSingleDocNoAliases`; verify `internal/safeyaml` and `internal/config` tests fail immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement `internal/safeyaml/{safeyaml.go,open_unix.go,open_windows.go}` and refactor `internal/config/load.go` (`loadUntrustedRepoConfig`) to delegate to `internal/safeyaml`.
   - Add `MaxReviewers`, `RepoDowngradedToBAR`, `"auto"` mode support, and `validateRepoMode` to `internal/config`, plus the Phase 1/2 `"auto"` fallback in `internal/cli/bootstrap.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Write `internal/safeyaml/context.md` and update `internal/config/context.md`.

---

## Stage 2: Full 12 Built-In Charters, Canonical `CompatibleWith` & Hardened `LoadRepoCharters`
**Files touched:** `internal/charter/charter.go`, `internal/charter/load.go`, `internal/charter/repo.go`, `internal/charter/charter_test.go`, `internal/charter/context.md`, `internal/charter/builtin/{security-abuse,state-data-integrity,concurrency-distributed,api-integration-contracts,rules-interactions-emergent,performance-resilience,product-ux-design}.yaml`, `internal/review/prompts_test.go` (update `len(builtins) != 12`)

1. **Red (Tests & Guards First)**
   - Guards:
     - `Source` enum (`SourceBuiltin = "builtin"`, `SourceRepo = "repo"`) tagged **`yaml:"-"`** on `Charter` (so `KnownFields(true)` rejects untrusted `source: builtin` in YAML with `secerr.ErrTrustBoundary`).
     - Canonical `Charter.CompatibleWith(mode string, targetKind TargetKind) bool`:
       - `(bar, spec)` → `TargetBoth || TargetSpec`
       - `(bar, code)` → `TargetBoth`
       - `(car, spec)` → `TargetBoth || TargetSpec`
       - `(car, code)` → `TargetBoth || TargetCode`
     - `SelectForTarget(catalog []Charter, mode string, targetKind TargetKind, requested []string) ([]Charter, error)` using `CompatibleWith`.
     - Backward-compatible `Select(catalog, mode, requested)`: when `requested` is empty, filters to `GroupCore` + `CompatibleWith` (preserving M2's 4 BAR / 5 CAR default so `go test ./...` stays 100% green across Stages 2–4 until Stage 5 wires `estimator.Estimate`); when `requested` is non-empty, delegates directly to `SelectForTarget`.
     - `LoadRepoCharters(repoRoot string, builtins []Charter) ([]Charter, error)` in `repo.go`:
       - Opens `root, err := os.OpenRoot(repoRoot)` once; runs `safeyaml.VerifyConfinedDir(root, repoRoot, ".skeptics")` then `safeyaml.VerifyConfinedDir(root, repoRoot, ".skeptics/charters")` (missing → `(nil, nil)`; symlink/NTFS-junction/regular-file/redirect → `secerr.ErrTrustBoundary`).
       - Opens `.skeptics/charters` via `root.Open` and reads at most `33` entries via `dirFile.ReadDir(33)` (`> 32` → `ErrTrustBoundary`).
       - Verifies EVERY entry with `root.Lstat(relPath)` (never trusting `DirEntry.Type()` alone on Windows): rejects subdirectories, symlinks, irregular entries (`ErrTrustBoundary`); skips non-`.yaml` regular files (e.g., `README.md`); caps `.yaml` count at `20` (`ErrTrustBoundary`).
       - Reads each `.yaml` via `safeyaml.ReadConfinedRegularFile(root, repoRoot, relPath, safeyaml.DefaultMaxUntrustedBytes)`, decodes via `safeyaml.DecodeSingleDocNoAliases(data, &c, secerr.ErrTrustBoundary)`, runs `c.Validate()` (mapping empty/invalid YAML to `secerr.ErrTrustBoundary`).
       - Rejects `c.Group != GroupSpecialist` (`group: core` → `ErrTrustBoundary`), rejects `c.ID == "adjudicator"` (`ErrTrustBoundary`), rejects any `c.ID` colliding with `builtins` or another repo charter (`ErrTrustBoundary`).
       - Sets `c.Source = SourceRepo` and sorts deterministically by `c.ID` ascending.
     - All 12 built-ins in canonical `builtinOrder` (5 Core + 7 Specialist); every Specialist has non-empty high-precision `activation_signals`.
   - Failing tests in `internal/charter/charter_test.go`:
     - `TestLoadBuiltins`: all 12 charters load in canonical order, 5 Core + 7 Specialist, all Specialists have non-empty `ActivationSignals`, all have `Source == SourceBuiltin`.
     - `TestCompatibleWithTruthTable`: exhaustive 4×3 `(mode, targetKind) × TargetKind` matrix.
     - `TestLoadRepoCharters`: valid custom charter(s) sorted by ID ascending, missing `.skeptics/` returns `(nil, nil)`, non-`.yaml` `README.md` skipped, plus full adversarial matrix (all returning `secerr.ErrTrustBoundary`): built-in ID collision, duplicate repo ID, reserved `"adjudicator"`, `group: core`, untrusted `source: builtin` YAML field, empty/comment-only `.yaml` file, regular-file `.skeptics` or `.skeptics/charters`, symlinked `.skeptics/` dir, NTFS junction `.skeptics/charters/` (Windows `mklink /J`), leaf symlink `.yaml`, subdirectory inside `.skeptics/charters/`, >64 KiB file, alias bomb, multi-doc YAML, unknown YAML field, >32 dir entries, >20 `.yaml` files.
   - Interface / pseudocode:
     ```go
     // internal/charter/charter.go
     type Source string
     const (
         SourceBuiltin Source = "builtin"
         SourceRepo    Source = "repo"
     )
     // Charter adds: Source Source `yaml:"-"`
     func (c Charter) CompatibleWith(mode string, targetKind TargetKind) bool

     // internal/charter/load.go
     func SelectForTarget(catalog []Charter, mode string, targetKind TargetKind, requested []string) ([]Charter, error)

     // internal/charter/repo.go
     func LoadRepoCharters(repoRoot string, builtins []Charter) ([]Charter, error)
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily allow `group: core` and built-in ID override in `LoadRepoCharters`; confirm `TestLoadRepoCharters` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Author the 7 Specialist YAML charters under `internal/charter/builtin/`.
   - Implement `Source`, `CompatibleWith`, `SelectForTarget`, `Select` (Core-default for empty `requested`), and `LoadRepoCharters`.
   - Update `internal/review/prompts_test.go` (`len(builtins) != 12`) to verify all 12 built-ins pass `MaxClaudeFlagBytes`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Verify `internal/charter` imports only `internal/secerr`, `internal/safeyaml`, stdlib, and `gopkg.in/yaml.v3`.
   - Update `internal/charter/context.md`.

---

## Stage 3: Pure Deterministic `internal/estimator`
**Files touched:** `internal/estimator/types.go`, `internal/estimator/classify.go`, `internal/estimator/signals.go`, `internal/estimator/estimate.go`, `internal/estimator/estimator_test.go`, `internal/estimator/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - `ClassifyInputs(targets []string, diffSpec string) (InputClassification, error)`:
       - Trims `diffSpec`; rejects blank/whitespace-only entries in `targets` (`secerr.ErrValidation`); if `len(targets) == 0 && diffSpec == ""` → `secerr.ErrValidation`.
       - `diffSpec != ""` → `TargetCode`, `evidence.ModeCAR`.
       - Best-effort `os.Stat` + `filepath.EvalSymlinks` on each target: any directory, code/config extension (case-insensitive), or build/code basename (`Makefile`, `Dockerfile`, `Containerfile`, `Justfile`, `go.mod`, `Cargo.toml`, etc.) → `TargetCode`, `evidence.ModeCAR`; known doc extensions (`.md`, `.txt`, `.rst`, `.adoc`, `.org`), doc basenames (`README`, `DESIGN`, `SPEC`, `PLAN`, `PRD`, `ADR`, `CHANGELOG`), or unknown extensionless fallback → `TargetSpec`, `evidence.ModeBAR`.
     - `Estimate(req Request) (Result, error)`:
       - Validates `req.Workspace != nil`, `req.Mode.Validate()`, `req.TargetKind.Validate()`, `req.MaxReviewers > 0`, `len(req.Catalog) > 0` (`secerr.ErrValidation`).
       - **Full-patch header extraction (decoupled from 64 KiB content scan):** Streams the ENTIRE staged `diff/changes.patch` (already bounded by `MaxDiffBytes` = 4 MiB) line-by-line tracking patch-header state (ignoring hunk bodies starting with `@@` until next `diff --git`), parsing `diff --git a/... b/...`, `--- a/...`, `+++ b/...` (ignoring `/dev/null`, unquoting git-quoted paths, deduplicating), and normalizes ALL paths (original `req.OriginalTargets`, `Manifest.StagedFiles`, and diff-extracted paths) with `filepath.ToSlash`.
       - **Scope metrics & thresholds:** Counts `RoleTarget` files + deduplicated diff-modified files from patch headers (falling back to `1` if `RoleDiff` has no headers — never double-counting `diff/changes.patch` + its extracted files!) and total `RoleTarget` + `RoleDiff` bytes:
         - `small`: `files <= 3 && bytes <= 16<<10`
         - `large`: `files >= 12 || bytes >= 128<<10`
         - `standard`: otherwise
       - **Bounded noise-filtered content scan:** Opens staged `RoleTarget`, `RoleDiff`, and `RoleTask` files via `os.OpenRoot(req.Workspace.Dir)` + `io.LimitReader(f, min(64<<10, remainingBudget))` (explicitly **excluding `RoleRules`**, and NOT calling `evidence.ReadContainedFile` so >64 KiB targets/diffs scan their prefix cleanly without erroring), capped at `64 KiB` per file and `512 KiB` total scan bytes.
       - **Smart signal matcher (`signals.go`):**
         - Signals containing `/` match case-insensitively against slash-normalized extracted paths.
         - Signals without `/` match case-insensitively against BOTH normalized path basenames/segments (so `Dockerfile`, `go.mod` match paths!) AND scanned content using smart boundary regex (adding `\b` only on leading/trailing ASCII word characters so `"auth"` does NOT match `"author"` and `"tls.Config"` / `"sync.Mutex"` match Go code cleanly!).
       - **3-tier priority selection (checking `c.CompatibleWith`, deduplicating `ruleset-compliance`, hard-capped at `req.MaxReviewers`):**
         - Tier 1: any slash-normalized extracted path touching `.skeptics/` or `skeptics.yaml` → promotes `security-abuse` and `ruleset-compliance` (when present in catalog & compatible) ahead of normal specialists & repo charters.
         - Tier 2: Core baseline (`spec`: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist`, + `ruleset-compliance` if `RoleRules` staged or scope ≥ `standard`; `car`+`code`: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity`, + `ruleset-compliance` if `RoleRules` staged; `bar`+`code`: `intent-requirements`, `architecture-anti-sprawl`, `hostile-generalist`).
         - Tier 3: Compatible Specialists & repo custom charters with `score > 0`, sorted by `(score desc, isRepoCustom desc, canonicalCatalogOrder asc)`.
         - **Explicit `--charters` override mode (`req.ExplicitCharters`):** Still computes scope metrics and matched signals, then sets `Selected` from `charter.SelectForTarget` with `Reason: "explicit --charters override"` and populates `Skipped` for remaining compatible charters with `Reason: "not in --charters override"`.
         - **`Skipped []Selection`:** Populates every eligible compatible charter not chosen with explicit reasons (`"capped by --max-reviewers"`, `"no activation signals matched"`, `"not in --charters override"`).
         - Hard invariant: when `ExplicitCharters` is empty, `len(Selected) <= req.MaxReviewers` always holds.
   - Failing tests in `internal/estimator/estimator_test.go`:
     - `ClassifyInputs` matrix: `.md`, `.go`, `--diff`, whitespace `--diff` + `.md`, empty inputs → `ErrValidation`, blank target `"   "` → `ErrValidation`, symlink `.md`→`.go`, nonexistent `missing.md`, `README` vs `Makefile`, uppercase `.MD`/`.GO`, mixed `.md`+`.go`.
     - `Estimate` matrix: small/standard/large thresholds (including 3-file diff staying `small`, no double-counting `diff/changes.patch`), `RoleRules` excluded from specialist scanning, Windows backslash `OriginalTargets` (`.skeptics\charters\foo.yaml`, `internal\auth\login.go`), >64 KiB diff with `skeptics.yaml` at 100 KiB still triggering Tier 1 security promotion, hunk body line `+ ++ b/skeptics.yaml` ignored, `/dev/null` ignored, word-boundary non-false-positive (`"author"`, `"rapid"`) + dotted code signal (`"sync.Mutex"`) + extensionless path signal (`"Dockerfile"`), `.skeptics/` Tier 1 beating repo charter stuffed with 20 signals, `Skipped` reasons & `ExplicitCharters` mode, hard cap `maxReviewers=1,2,6`, determinism.
   - Interface / pseudocode:
     ```go
     package estimator

     type Selection struct {
         CharterID      string
         Group          charter.Group
         Source         charter.Source
         Reason         string
         MatchedSignals []string
     }
     type Result struct {
         RecommendedMode evidence.Mode
         EffectiveMode   evidence.Mode
         TargetKind      charter.TargetKind
         ScopeTier       ScopeTier
         Metrics         ScopeMetrics
         MaxReviewers    int
         MatchedSignals  []string
         Selected        []Selection
         Skipped         []Selection
     }
     func ClassifyInputs(targets []string, diffSpec string) (InputClassification, error)
     func Estimate(req Request) (Result, error)
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily remove `RoleRules` exclusion, cap patch-header extraction at 64 KiB, and demote `.skeptics/` Tier 1 into Tier 3; confirm `estimator_test.go` fails on all three tests. Restore.
3. **Green (Minimal Implementation)**
   - Implement `types.go`, `classify.go`, `signals.go`, and `estimate.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Verify `internal/estimator` imports ONLY `internal/charter`, `internal/evidence`, `internal/secerr`, and stdlib.
   - Write `internal/estimator/context.md`.

---

## Stage 4: `AccessPolicy`, Runtime 24 KiB Budget Guard, `stderr` Diagnostics & `EstimateSummary` (`internal/review`, `internal/report`)
**Files touched:** `internal/review/types.go`, `internal/review/prompts.go`, `internal/review/normalize.go`, `internal/review/orchestrator.go`, `internal/review/orchestrator_test.go`, `internal/review/prompts_test.go`, `internal/review/context.md`, `internal/report/markdown.go`, `internal/report/json.go`, `internal/report/report_test.go`, `internal/report/context.md`

1. **Red (Tests & Guards First)**
   - Guards in `internal/review`:
     - `AccessPolicy` (`AccessAuto = "auto"`, `AccessInline = "inline"`, `AccessReadOnly = "read-only"`): `ParseAccessPolicy(raw string)` (exact lowercase; `""` defaults to `AccessAuto` inside `validateRequest(req)`, invalid → `secerr.ErrValidation`).
     - `ResolveToolPolicy(mode evidence.Mode, access AccessPolicy, supportsReadOnlyTools bool) (provider.ToolPolicy, error)`:
       - `AccessReadOnly` + `ModeBAR` → `secerr.ErrIsolation` (exit `3`).
       - `AccessReadOnly` + `!supportsReadOnlyTools` → `secerr.ErrValidation` (exit `2`).
       - `AccessInline` → `provider.ToolPolicyNone` (even in CAR on tool-capable providers).
       - `AccessAuto` → `ToolPolicyReadOnly` iff `mode == ModeCAR && supportsReadOnlyTools`, else `ToolPolicyNone`.
     - `ValidateCharterPromptBudget(c charter.Charter, mode evidence.Mode) error`: builds Stage 2 & Stage 3 `(SystemPrompt + JSONSchema)` (checking both `usesTools=false` and `usesTools=true` when CAR) and fails closed with `secerr.ErrValidation` if any pair `> provider.MaxClaudeFlagBytes` (`24 << 10`). Called in `validateRequest(req)` for every charter in `req.Charters`, and reused directly by `prompts_test.go` (eliminating `>=` vs `>` 1-byte drift).
     - Add `AccessPolicy AccessPolicy` and `Estimate *EstimateSummary` to `review.Request` (and `Estimate *EstimateSummary` on `review.Result`, where `EstimateSelection` carries `CharterID`, `Group`, `Source`, `Reason`, `MatchedSignals []string`).
     - In `review.Run`: copy `req.Estimate` into `res.Estimate` before `NormalizeResult(res)`, and emit a structured `stage=estimate` diagnostic line to `req.Stderr` via `diagLogger` when `req.Estimate != nil`.
     - `NormalizeResult`: deep-clones `res.Estimate` and normalizes all slices (`MatchedSignals`, `Selected`, and every `Selected[i].MatchedSignals`) to non-nil `[]`.
   - Guards in `internal/report`:
     - `RenderMarkdown` includes Estimator metadata lines in `Run Metadata` when `res.Estimate != nil` (omitted cleanly when `nil`).
     - `RenderJSON` emits additive `"estimate": ...` (`omitempty`) in `schema_version: 1` with non-nil `[]` slices.
   - Failing tests:
     - `internal/review/orchestrator_test.go`: `AccessPolicy` matrix (`""`, `auto`, `inline` forcing `ToolPolicyNone` + `InlinePack` in CAR on tool-capable mock, `read-only` failing `ErrIsolation` in BAR and `ErrValidation` on non-tool mock, invalid string → `ErrValidation`); runtime rejection of an oversized repo charter (>24 KiB via Stage 2 `Mission` AND via Stage 3 `Stage3Guidance`!) in `Run()`; `stderr` `stage=estimate` diagnostic line emitted when `req.Estimate != nil`; `NormalizeResult` deep-cloning and normalizing nil slices inside `*EstimateSummary` and `EstimateSelection.MatchedSignals`.
     - `internal/report/report_test.go`: Markdown & JSON rendering with `Estimate == nil` (unchanged M2 shape) and `Estimate != nil` (metadata rendered, `schema_version: 1`, zero `null` slices including nested `selected[].matched_signals`).
   - Interface / pseudocode:
     ```go
     // internal/review/types.go
     type AccessPolicy string
     const (
         AccessAuto     AccessPolicy = "auto"
         AccessInline   AccessPolicy = "inline"
         AccessReadOnly AccessPolicy = "read-only"
     )
     type EstimateSelection struct {
         CharterID      string   `json:"charter_id"`
         Group          string   `json:"group"`
         Source         string   `json:"source"`
         Reason         string   `json:"reason"`
         MatchedSignals []string `json:"matched_signals"`
     }
     type EstimateSummary struct {
         RecommendedMode string              `json:"recommended_mode"`
         EffectiveMode   string              `json:"effective_mode"`
         TargetKind      string              `json:"target_kind"`
         ScopeTier       string              `json:"scope_tier"`
         MaxReviewers    int                 `json:"max_reviewers"`
         MatchedSignals  []string            `json:"matched_signals"`
         Selected        []EstimateSelection `json:"selected"`
     }
     func ParseAccessPolicy(raw string) (AccessPolicy, error)
     func ResolveToolPolicy(mode evidence.Mode, access AccessPolicy, supportsReadOnlyTools bool) (provider.ToolPolicy, error)
     func ValidateCharterPromptBudget(c charter.Charter, mode evidence.Mode) error
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily allow `AccessReadOnly` in BAR mode inside `ResolveToolPolicy` and skip `ValidateCharterPromptBudget` in `validateRequest`; verify `orchestrator_test.go` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement `AccessPolicy`, `ResolveToolPolicy`, `ValidateCharterPromptBudget`, `Request.Estimate` + `stderr` logging, `NormalizeResult` deep-clone, and `report` rendering.
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Update `internal/review/context.md` and `internal/report/context.md`.

---

## Stage 5: CLI 4-Caller Mode Resolution, Shared `prepareReviewPanel`, Overrides & `skeptics estimate` (`internal/cli`)
**Files touched:** `internal/cli/bootstrap.go`, `internal/cli/estimate.go`, `internal/cli/estimate_test.go`, `internal/cli/review.go`, `internal/cli/review_mock.go`, `internal/cli/review_test.go`, `internal/cli/root.go`, `internal/cli/stage.go`, `internal/cli/probe.go`, `internal/cli/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - **4-caller `loadTwoPhaseConfig` (`bootstrap.go`):**
       - Update `--mode` flag help text to `"Review/staging mode: auto, bar, or car"`.
       - Explicit `modeFallbackPolicy`: `fallbackBAR` (`probe`), `fallbackCAR` (`stage`), `fallbackEstimate` (`review`, `estimate`).
       - In `fallbackEstimate`: ALWAYS calls `estimator.ClassifyInputs(targets, diffSpec)` upfront (failing with `ErrValidation` if both empty, before staging!), storing `TargetKind` and `RecommendedMode`. When Phase 1 trusted `DefaultMode == "auto"`, uses `RecommendedMode` to decide `allowRepoConfig`.
       - **Phase 2 CAR→BAR downgrade without breaking Layer 6 `--mode auto`:** Does **NOT** clear `CLI.Mode` when `modeFlag == "auto"`; instead, if `cfg.RepoDowngradedToBAR` is `true` AND CLI did NOT explicitly pass `--mode car`, honors the repo downgrade (`effectiveMode = bar`, suppresses `.skeptics/charters/` and repo `rules`); otherwise if `cfg.DefaultMode == "auto"`, substitutes `RecommendedMode` (`"car"`).
     - **Unified `prepareReviewPanel` helper (`bootstrap.go`) shared by `runReview` and `runEstimate`:**
       - Validates `--max-reviewers <= 0` and empty `--access ""` via `fs.Visit` (`ErrValidation`).
       - Resolves provider config & constructs provider upfront (using decoupled `defaultReviewMockConfig(func() []string { return selectedIDs })`, where `selectedIDs` is read **inside** `ResponseFunc` at runtime, never at construction time!) and runs `review.ResolveToolPolicy(effectiveMode, accessPolicy, prov.Capabilities().SupportsReadOnlyTools)` **before** `sf.stageWorkspace` (proving zero workspace staged on upfront failure!).
       - Stages workspace (`sf.stageWorkspace`), loads built-in 12 charters + CAR-only `charter.LoadRepoCharters` (ONLY when `allowRepoConfig && effectiveMode == evidence.ModeCAR`), validates ALL loaded repo charters via `review.ValidateCharterPromptBudget`, runs `estimator.Estimate` (including `ExplicitCharters` when `--charters` is set), enforces deduplicated `len(selected) <= explicitMaxReviewers` conflict guard (`ErrValidation`), and validates all selected charters via `review.ValidateCharterPromptBudget`.
     - **`skeptics estimate` (`estimate.go`):** Reuses `prepareReviewPanel`, cleans up temp workspace on exit (`--keep-stage` logged to `stderr`), zero LLM calls, prints structured text or `--json` summary (mode, target kind, resolved access policy, scope tier & metrics, matched signals, loaded repo charters, selected & skipped reviewers with reasons).
   - Failing tests in `internal/cli/estimate_test.go` and `internal/cli/review_test.go`:
     - `skeptics estimate`: small focused spec → `bar`/`spec` (3–4 reviewers), `docs/prd.md` → `bar`/`spec` (capped at `6`), `--diff`/code → `car`/`code`, `--json` contract, `--profile daytime` (`read-only`) vs `--profile overnight` (`inline`; `--access read-only` → exit `2` with `observedWS == ""`), `--access read-only` in BAR → exit `3` with `observedWS == ""`, empty targets+diff → exit `2` with `observedWS == ""`, `--charters a,b --max-reviewers 1` conflict → exit `2`, BAR auto-detection ignores malicious repo `skeptics.yaml` and `.skeptics/charters/`, CAR loads valid `.skeptics/charters/custom.yaml`, oversized repo charter fails with exit `2`, `--charters` override output (`Selected` + `Skipped`).
     - `skeptics review`: `--mode auto --profile ci` end-to-end on spec (BAR) and code (CAR) asserting `stderr` contains `stage=estimate`, `--mode bar --target main.go` (`(bar, code)` excludes `test-integrity`), `--mode car --target spec.md` (`(car, spec)` excludes `test-integrity`), Layer 2/4 `default_mode: bar` + CLI `--mode auto --target main.go` (no `skeptics.yaml`) stays `car`, Layer 3 `skeptics.yaml` `default_mode: bar` + `--mode auto` downgrades to `bar` and suppresses `.skeptics/charters/`, `--max-reviewers 2`, `--access inline` in CAR, `--access read-only` upfront rejection with `observedWS == ""` (exit `3` BAR / exit `2` non-tool), deduplicated `--charters a,a --max-reviewers 1` succeeds while `--charters a,b --max-reviewers 1` exits `2`, `probe` & `stage` non-regression.
   - Interface / pseudocode:
     ```go
     // internal/cli/root.go
     // Add "estimate" subcommand dispatch alongside review, stage, probe, version.

     // internal/cli/review_mock.go
     func defaultReviewMockConfig(selectedCharters func() []string) *provider.MockConfig
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily clear `CLI.Mode` when `modeFlag == "auto"` in Phase 2 (breaking Layer 6 `--mode auto` over Layer 2 `default_mode: bar`) and skip upfront `ResolveToolPolicy` before staging; confirm `review_test.go` and `estimate_test.go` fail immediately (including `observedWS == ""`). Restore.
3. **Green (Minimal Implementation)**
   - Implement `bootstrap.go` (`loadTwoPhaseConfig` + `prepareReviewPanel`), `estimate.go`, `review.go` & `review_mock.go` updates, and `root.go` wiring.
   - Update existing M2 `review_test.go` default-panel expectations where dynamic Estimator routing replaces M2's fixed 4/5 counts (keeping explicit `--charters` N=1,2,4,5 scaling assertions intact!).
   - Pass command: `go vet ./... && go test -count=1 ./...`
4. **Refactor & Stage Exit**
   - Run `go mod tidy` and confirm zero diff to `go.mod`/`go.sum`.
   - Update `internal/cli/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test (local, Windows `pwsh`):**
  - `go vet ./...`
  - `go test -count=1 ./...`
  - Cross-platform Linux compile check:
    ```pwsh
    $env:GOOS="linux"; $env:GOARCH="amd64"
    go vet ./...
    foreach ($pkg in (go list ./...)) { go test -c -o NUL $pkg; if ($LASTEXITCODE -ne 0) { break } }
    Remove-Item Env:GOOS, Env:GOARCH
    ```
  - Build binary: `go build -o skeptics.exe ./cmd/skeptics` (remove before commit/EOD).
- **Smoke-Test Punchlist (user-facing):**
  1. **Offline `estimate` on `docs/prd.md`:** `./skeptics.exe estimate --target docs/prd.md` (and `--json`) → exits `0`, auto-selects `bar`/`spec`, capped at `6`, zero LLM calls.
  2. **Offline `estimate` on real diff:** `./skeptics.exe estimate --diff HEAD~1..HEAD` → exits `0`, auto-selects `car`/`code`, extracts patch paths, selects Core + triggered Specialists capped at `6`.
  3. **Offline `review --profile ci --mode auto`:** `./skeptics.exe review --profile ci --mode auto --target docs/prd.md --json-out tmp_m3.json` → exits `0`, `stderr` logs `stage=estimate`, Markdown includes Estimator metadata, JSON has `schema_version: 1` + `estimate`.
  4. **Live-provider auto-routed smoke:** `./skeptics.exe review --profile daytime --mode auto --target docs/specs/m3-estimator-routing-catalog.md --max-reviewers 3` → confirms Estimator-selected panel runs live on Claude CLI cleanly.
  5. **Cleanup:** Remove `skeptics.exe` and `tmp_m3.json`.
- **CI & Ship:**
  - Commit cleanly referencing `#4`, push to `origin/master`, watch GitHub Actions (`gh run watch`) on `ubuntu-latest` and `windows-latest` (`-race`), and close Issue `#4`.
- **Expected `context.md` Updates:**
  - `internal/safeyaml/context.md` (new)
  - `internal/config/context.md`
  - `internal/charter/context.md`
  - `internal/estimator/context.md` (new)
  - `internal/review/context.md`
  - `internal/report/context.md`
  - `internal/cli/context.md`

## Adversarial Review Log
- **Findings addressed:**
  - **B1 (Stage 2–4 `go test ./...` breakage):** Kept `charter.Select` (empty `requested`) filtering to Core until Stage 5 wires `estimator.Estimate`, and added explicit Stage 1 `bootstrap.go` Phase 1/2 `"auto"` fallback so `go vet ./... && go test -count=1 ./...` stays 100% green at every stage.
  - **B2 (`internal/safeyaml` Unix `O_NONBLOCK` & TOCTOU):** Added build-tagged `open_unix.go` (`O_NONBLOCK`) / `open_windows.go`, passed `*os.Root` to `VerifyConfinedDir`, added `ModeSymlink`/`ModeIrregular`/in-repo canonical path equality checks, and documented `os.ErrNotExist` + empty-YAML return contracts.
  - **B3 (Phase 2 `--mode auto` over Layer 2/4 `default_mode: bar`):** Replaced `CLI.Mode` clearing with explicit `Config.RepoDowngradedToBAR` tracking so Layer 6 `--mode auto` beats Layer 2/4 `default_mode: bar` while Layer 3 `skeptics.yaml` downgrade still works cleanly.
  - **B4 (Unconditional `ClassifyInputs` for explicit `--mode`):** `review` and `estimate` always run `ClassifyInputs` upfront so `(bar, code)` and `(car, spec)` truth-table cells work accurately.
  - **B5 (Estimator patch-header decoupling, Windows paths, smart matcher, scope counting, `Skipped`):** Decoupled full 4 MiB patch-header scanning from the 64 KiB content scan (ignoring hunk bodies & `/dev/null`), normalized paths with `filepath.ToSlash`, matched non-`/` signals against both path basenames and smart-boundary content, fixed diff scope file counting, read bounded prefixes via `os.OpenRoot` + `io.LimitReader`, and defined `Skipped []Selection` + `ExplicitCharters`.
  - **B6 (`Request.Estimate`, `stderr` diagnostics, shared `prepareReviewPanel`):** Added `AccessPolicy` + `Estimate` to `review.Request`, emitted `stage=estimate` to `stderr`, extracted shared `prepareReviewPanel` in `bootstrap.go`, tagged `Charter.Source` with `yaml:"-"`, enforced `root.Lstat` per dir entry, validated all loaded repo charters against `ValidateCharterPromptBudget`, added `observedWS == ""` assertions, and fixed `validateRequest` / `Stage3Guidance` / `prompts_test.go` boundary alignment.
- **Findings disputed (if any):** None.
