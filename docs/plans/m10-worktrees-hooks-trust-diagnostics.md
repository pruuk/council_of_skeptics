# Plan: M10 — CAR Linked Worktrees, `core.hooksPath`, Trust Diagnostics & Version SHA

- **Spec:** [m10-worktrees-hooks-trust-diagnostics.md](../specs/m10-worktrees-hooks-trust-diagnostics.md)
- **Issue / Epic:** `#14` (Parent: `#13`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan delivers M10 (`#14`) in **3 discrete, independently testable Red/Green/Refactor stages**:
1. **Stage 1 — Shared Bounded Trust-Boundary Formatter & `skeptics version` Build SHA (`internal/secerr`, `internal/cli`):** Add `secerr.FormatTrustBoundaryViolations` (count cap `10 + (+N more)`, `160`-rune entry cap, Unicode `Cc` + `Cf` + `U+2028/U+2029` stripping, remediation hint) and wire `cli.runVersion` to `debug.ReadBuildInfo` + `formatVersion` (`skeptics <base> (<sha7>[-dirty])`).
2. **Stage 2 — Linked Git Worktrees, `config.worktree`, `core.hooksPath` & Resolve-Once `safeGitRunner` (`internal/evidence`):** Add `RootPolicy{Enforce, Roots}` to `StageRequest` and `newSafeGitRunner(policy)`, resolve & validate git layout once per `Stage` call (`resolveAndScanGitLayout`, never cached across requests) with lexical allowlist-first Case B checks (`gitDir` allowlist → `commondir` → `commonDir` allowlist → exact `<commonDir>/worktrees` parent → `<gitDir>/gitdir` back-link → `HEAD`/`objects`), probe `commondir` on plain `.git/` directories too, scan all 4 config files (`config` + `config.worktree` in both `gitDir` and `commonDir`) via `secerr.FormatTrustBoundaryViolations`, de-list `core.hooksPath` while adding `core.worktree`, and pin `--git-dir`, `--work-tree`, `-c core.hooksPath=<os.DevNull>`, and validated `safe.directory` entries in `newCmd`.
3. **Stage 3 — `RootPolicy` Plumbing (`internal/service` → `internal/mcpserver` + `internal/cli`) & MCP Aggregated `--root` Diagnostics:** Expose `allowlist.RootPolicy() evidence.RootPolicy`, forward it through `service` (`stageParams.rootPolicy` → `evidence.StageRequest.RootPolicy`), aggregate all out-of-root path errors in `resolveAndCheckStagePaths` via `secerr.FormatTrustBoundaryViolations`, and verify CLI `estimate`/`review` and MCP `estimate`/`review`/`start_review` end-to-end on real linked worktrees.

**Shared helpers reused/unified:**
- `secerr.FormatTrustBoundaryViolations` in `internal/secerr` (used by BOTH `internal/evidence/git.go` and `internal/mcpserver/server.go`).
- `evidence.CanonicalizePath` & `evidence.IsLexicallyContained` (reused for Case B allowlist, exact parent, and `<gitDir>/gitdir` back-link checks).
- `evidence.RootPolicy` passed via a single shared `stageParams.rootPolicy` field in `internal/service`.

---

## Stage 1: Shared Trust-Boundary Formatter & `skeptics version` Build SHA
**Files touched:**
- `internal/secerr/errors.go` & `internal/secerr/errors_test.go`
- `internal/cli/root.go` & `internal/cli/cli_test.go`
- `internal/secerr/context.md`, `internal/cli/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `secerr.FormatTrustBoundaryViolations(prefix string, violations []string, hint string) error`:
    - Strips `unicode.IsControl(r)` (ASCII `< 0x20`/`0x7f` + C1), `unicode.Is(unicode.Cf, r)` (bidi controls, zero-width, TAG `U+E0000..U+E007F`), and `U+2028`/`U+2029`, collapsing whitespace runs to single spaces.
    - Truncates each violation entry to `<= 160` runes (`157` runes + `"..."` when `> 160` runes; exact `160` runes kept intact with no `"..."`).
    - Caps displayed violations at `10` entries (appending `; ... (+N more)` when `len(violations) > 10`).
    - Wraps `secerr.ErrTrustBoundary` and appends `hint` when non-empty.
  - `cli.formatVersion(base string, info *debug.BuildInfo) string` wired into `runVersion` via injectable `readBuildInfo = debug.ReadBuildInfo`:
    - Exact format `skeptics <base> (<sha7>)` or `skeptics <base> (<sha7>-dirty)` (no space before `-dirty`).
    - Revisions `< 7` chars printed as-is without slice panic; `nil` `BuildInfo` or empty `vcs.revision` (even if `vcs.modified == "true"`) returns `skeptics <base>`.
- **Failing tests to write first:**
  1. `internal/secerr`: `TestFormatTrustBoundaryViolations` covering 1 item, exact 10 items (no `(+N more)`), 11 items (`(+1 more)`), 15 items (`(+5 more)`), exact `160` runes (no `...`) vs `161` runes (`157` + `...`), whitespace-run collapse, and control/format stripping (`\r\n`, `\x1b`, `\x7f`, `\u009b`, `\u2028`, `\u2029`, `\u200b`, `\u202e`, `\U000E0041`), hint formatting, and `errors.Is(err, secerr.ErrTrustBoundary)`.
  2. `internal/cli`: `TestFormatVersion` table (clean 40-char SHA, dirty 40-char SHA, 3-char short SHA, `nil` BuildInfo, empty revision with `vcs.modified == "true"`) PLUS `TestRunVersion_UsesBuildInfo` invoking `r.Run([]string{"version"})` with stubbed `readBuildInfo` to prove `runVersion` is actually wired (`A-002`).

### 2. Deliberate Break / Stress Check
- Temporarily raise count cap from `10` to `12` and confirm the 11-item `(+1 more)` test fails.
- Temporarily revert `runVersion` to ignore `readBuildInfo` and confirm `TestRunVersion_UsesBuildInfo` fails.

### 3. Green (Minimal Implementation)
- Implement `FormatTrustBoundaryViolations` in `internal/secerr`.
- Implement `formatVersion` and wire `runVersion` to `readBuildInfo` + `formatVersion` in `internal/cli/root.go`.
- Verify: `go vet ./internal/secerr/... ./internal/cli/... && go test -count=1 ./internal/secerr/... ./internal/cli/...`.

### 4. Refactor & Stage Exit
- Confirm `internal/secerr` remains an acyclic leaf package (stdlib only).
- Update `internal/secerr/context.md` and `internal/cli/context.md`.

---

## Stage 2: Linked Git Worktrees, `config.worktree`, `core.hooksPath` & Resolve-Once `safeGitRunner`
**Files touched:**
- `internal/evidence/types.go`
- `internal/evidence/stage.go`
- `internal/evidence/git.go`
- `internal/evidence/git_test.go`
- `internal/evidence/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `RootPolicy{Enforce bool, Roots []string}` on `evidence.StageRequest` and `newSafeGitRunner(policy)`:
    - If `Enforce && len(Roots) == 0`, fail closed with `secerr.ErrTrustBoundary`.
    - Canonicalizes `policy.Roots` via `CanonicalizePath` inside `resolveAndScanGitLayout` so containment checks are consistent across Windows 8.3/junction aliases.
  - **Single resolve-once lifecycle (`A-003`):** Each `evidence.Stage` call constructs a fresh `newSafeGitRunner(req.RootPolicy)`. The runner resolves & scans `gitLayout{canonRoot, gitDir, commonDir, safeDirs}` once on first use (never cached across requests!), and `newCmd` reads only that immutable `gitLayout`.
  - **All-layout `commondir` & Case A/B containment (`A-007`, `A-010`):**
    - `.git` symlink: strict `canonRoot` containment (unchanged).
    - `.git` directory (`info.IsDir()`): `gitDir = gitEntry`; still probes `<gitDir>/commondir` and rejects any `commondir` escaping `canonRoot` (`A-010`)!
    - `.git` regular file (`gitdir:`):
      - **Case A (in `canonRoot`):** `IsLexicallyContained(canonRoot, gitDir)` → `commondir` (if present) must also resolve inside `canonRoot`.
      - **Case B (linked worktree outside `canonRoot`), strict allowlist-first order (`A-007`):**
        1. If `policy.Enforce`: check cleaned absolute `gitDir` lexically against canonicalized `policy.Roots` **before** any `CanonicalizePath`/stat/read under `gitDir`, mapping any pre-allowlist failure to one uniform root-boundary error; then canonicalize and re-check `gitDir` against `policy.Roots`.
        2. Read `<gitDir>/commondir` (regular file contained in `gitDir`); resolve target relative to `gitDir`. If `policy.Enforce`: check cleaned absolute `commonDir` against `policy.Roots` BEFORE canonicalizing/statting inside `commonDir`, then canonicalize and re-check `commonDir` against `policy.Roots` (uniform error!).
        3. Exact parent invariant: `CanonicalizePath(filepath.Dir(gitDir)) == CanonicalizePath(filepath.Join(commonDir, "worktrees"))` (rejects nested `<commonDir>/a/worktrees/x`).
        4. Back-link invariant: read `<gitDir>/gitdir` (regular file contained in `gitDir`), resolve relative to `gitDir` via `CanonicalizePath`, and verify equality with `CanonicalizePath(filepath.Join(canonRoot, ".git"))` (on mismatch, fail closed with `secerr.ErrTrustBoundary` + `git worktree repair` hint).
        5. Structure check: `<commonDir>/HEAD` is a regular file contained in `commonDir` and `<commonDir>/objects` is a directory contained in `commonDir`.
    - Scans ALL 4 config files (skipping non-existent, enforcing containment within owning git dir): `<gitDir>/config`, `<gitDir>/config.worktree`, `<commonDir>/config`, `<commonDir>/config.worktree` (when `commonDir != ""`), collecting ALL violations across all 4 files into one `secerr.FormatTrustBoundaryViolations` error (reporting key class + sanitized file basename only, never raw config values or subsection names).
  - `checkForbiddenGitDirective`: removes `"hookspath"` from `case "core":`, adds `"worktree"` to `case "core":`, keeps all other read-time RCE/network directives blocked.
  - `safeGitRunner.newCmd`: uses the validated immutable `gitLayout` to pass:
    - `--git-dir=<slash(layout.gitDir)>`, `--work-tree=<slash(layout.canonRoot)>`, `--no-pager`
    - `-c safe.directory=<slash(layout.canonRoot)>` (plus `-c safe.directory=<slash(layout.gitDir)>` and `-c safe.directory=<slash(layout.commonDir)>` when linked worktree `commonDir != ""`)
    - `-c core.fsmonitor=false`, `-c core.hooksPath=<os.DevNull>`, `-c diff.external=`
- **Failing tests to write first:**
  1. Real `git worktree add` integration test: CAR `Stage` (`Diff` + `ListFiles`) succeeds on a real linked worktree under:
     - `RootPolicy{Enforce: false}` (unrestricted),
     - `RootPolicy{Enforce: true, Roots: [singleCoveringParent]}`, and
     - **2-root policy** (`worktree` in `rootA`, `parentRepo` in `rootB`, tested in both `[rootA, rootB]` and `[rootB, rootA]` orders, `A-006`).
     - Also assert resolve-once / no cross-request caching: mutating `<commonDir>/config` with `core.fsmonitor` between two `Stage` calls makes the 2nd call fail (`A-003`).
  2. `newCmd` argv-level unit test (normal repo + linked worktree): asserts exact `--git-dir`, `--work-tree`, `-c core.hooksPath=<os.DevNull>`, `-c core.fsmonitor=false`, `-c diff.external=`, and forward-slash `safe.directory` entries.
  3. Table-driven Case A/B + plain-`.git/` negative containment tests (`A-001`, `A-007`, `A-010`):
     - Build every row by mutating ONE thing in a shared valid worktree base fixture and **first assert the unmodified base fixture passes `resolveAndScanGitLayout`**.
     - Each row asserts BOTH `errors.Is(err, secerr.ErrTrustBoundary)` AND a **guard-specific message fragment** proving the exact guard fired:
       - missing `commondir`, symlinked `commondir`, wrong parent dir name, nested `<commonDir>/a/worktrees/x`, missing `HEAD`, non-regular `HEAD`, missing `objects`, mismatched `<gitDir>/gitdir` back-link (cross-repo borrowing), Case A `commondir` escape, plain `.git/` dir with escaping `commondir` (`A-010`), symlinked `.git` escape, symlinked `config`/`config.worktree` escape, `RootPolicy{Enforce: true, Roots: nil}`.
     - Paired uniformity rows (`A-007`): out-of-root `gitDir` existing vs. non-existent returns byte-identical error; out-of-root `commonDir` with `HEAD`/`objects` present vs. absent returns byte-identical error!
  4. Exhaustive forbidden-directive table test covering EVERY retained directive in §6.2 (`[include]`, `[includeIf]`, `filter.*.clean/smudge/process`, `remote.*.promisor`, `extensions.partialClone`, `core.sshCommand`, `core.gitProxy`, `core.askPass`, `core.fsmonitor`, `core.worktree`, `credential.helper`, `diff.external/command/textconv`), PLUS `config.worktree` forbidden directive test (`extensions.worktreeConfig = true` + `diff.x.textconv` / `filter.x.clean` in both `<gitDir>/config.worktree` and `<commonDir>/config.worktree`), PLUS positive `core.hooksPath = .githooks` test (passing `resolveAndScanGitLayout`, `Diff`, `ListFiles`).
  5. 4-file split aggregation & hostile-subsection test (`A-004`, `A-005`): 2 forbidden keys in `<gitDir>/config` + 2 in `<commonDir>/config` + 1 in `<gitDir>/config.worktree` + 1 in `<commonDir>/config.worktree` all reported in one error; exact 10-key (no suffix) and 11-key (`(+1 more)`) cap checks; hostile subsection & value containing `"ATTACKER_MARKER_99"` asserts `!strings.Contains(err, "ATTACKER_MARKER_99")` and exact key-class format (`diff.*.textconv`).

### 2. Deliberate Break / Stress Check
- Temporarily omit `<commonDir>/config.worktree` (and `<gitDir>/config.worktree`) from the scan list and confirm the 4-file test fails (`A-005`).
- Temporarily disable exact-parent, `<gitDir>/gitdir` back-link, `HEAD`/`objects`, or `commonDir` allowlist check and confirm the corresponding single-guard row fails (`A-001`).
- Temporarily drop `-c core.hooksPath=<os.DevNull>` from `newCmd` and confirm the `newCmd` argv test fails.
- Temporarily return early after the first config file and confirm the 4-file aggregation test fails.

### 3. Green (Minimal Implementation)
- Implement `RootPolicy`, `gitLayout`, `resolveAndScanGitLayout`, 4-file config scanning, `core.hooksPath` removal + `core.worktree` addition, `secerr.FormatTrustBoundaryViolations` aggregation, and `newCmd` argv pinning.
- Verify: `go vet ./internal/evidence/...`, Linux cross-compile `GOOS=linux GOARCH=amd64 go vet ./internal/evidence/...`, and `go test -count=1 -v ./internal/evidence/...`.

### 4. Refactor & Stage Exit
- Confirm `internal/evidence` stays strictly acyclic (imports only `internal/procutil`, `internal/secerr`, `doublestar`, stdlib).
- Update `internal/evidence/context.md`.

---

## Stage 3: `RootPolicy` Plumbing (`internal/service` → `internal/mcpserver` + `internal/cli`) & MCP Aggregated `--root` Diagnostics
**Files touched:**
- `internal/service/bootstrap.go`, `internal/service/review.go`, `internal/service/estimate.go`, `internal/service/stage.go`
- `internal/mcpserver/allowlist.go` (or existing allowlist file), `internal/mcpserver/server.go`, `internal/mcpserver/jobs.go`
- `internal/mcpserver/server_test.go`, `internal/mcpserver/jobs_test.go`
- `internal/cli/review_test.go`
- `internal/service/context.md`, `internal/mcpserver/context.md`

### 1. Red (Tests & Guards First)
- **Guards:**
  - `allowlist.RootPolicy() evidence.RootPolicy`: returns `{Enforce: true, Roots: canonicalRoots}` when `--root` is active, `{Enforce: false}` when unrestricted.
  - `service`: `ReviewRequest`, `EstimateRequest`, `StageRequest` carry `RootPolicy evidence.RootPolicy` forwarded through single `stageParams.rootPolicy` into `evidence.StageRequest.RootPolicy`.
  - `mcpserver.resolveAndCheckStagePaths`: collects ALL out-of-root / escape violations across `repo`, `targets`, and `rules` and formats them via `secerr.FormatTrustBoundaryViolations` (bounded, sanitized, actionable `--root` hint).
- **Failing tests to write first:**
  1. Table-driven MCP worktree test covering **all 3 staging tools** (`skeptics_estimate`, `skeptics_review`, and async `skeptics_start_review` polled via `skeptics_get_review` for terminal error/result, `A-016`):
     - Real linked worktree + parent repo BOTH inside `--root` → succeeds on all 3 tools!
     - Real linked worktree inside `--root` whose parent repo is **outside** `--root` → fails with `[trust_boundary]` on **all 3 tools**!
  2. CLI linked-worktree test (`internal/cli/review_test.go`, `A-008`): both `skeptics estimate` and `skeptics review` (mock provider) succeed in CAR mode on a real linked worktree with `core.hooksPath = .githooks`.
  3. MCP multi-path aggregation test: request with out-of-root `repo` + 2 out-of-root `targets` + 1 out-of-root `rules` returns ONE `[trust_boundary]` error listing all 4 violations + `--root` hint; 12 out-of-root targets caps cleanly at 10 + `(+2 more)`.

### 2. Deliberate Break / Stress Check
- Temporarily drop `RootPolicy` forwarding in `service.Review` (leaving `Estimate` wired) and confirm both `skeptics_review` and `skeptics_start_review` (via `skeptics_get_review`) out-of-root worktree parent tests fail immediately.

### 3. Green (Minimal Implementation)
- Wire `allowlist.RootPolicy()` through `mcpserver` → `service` → `evidence.StageRequest.RootPolicy`.
- Update `resolveAndCheckStagePaths` to collect all path violations and call `secerr.FormatTrustBoundaryViolations`.
- Verify: `rg -n "evidence.StageRequest" internal/service` confirms every construction sets `RootPolicy`; run `go vet ./...`, Linux cross-compile `go vet ./...`, and `go test -count=1 ./...`.

### 4. Refactor & Stage Exit
- Update `internal/service/context.md` and `internal/mcpserver/context.md`.

---

## DoD Measurement & Verification Matrix

| DoD Item | Objective Measurement / Metric | Automated Verification |
| --- | --- | --- |
| **DoD #1 (Linked Worktrees & Containment):** CAR on real linked worktrees succeeds (CLI + MCP `estimate`/`review`/`start_review`); out-of-root parent, cross-repo borrowing, `config.worktree` RCE, and forged gitfiles fail closed | - Real `git worktree add` succeeds in CLI `estimate` & `review`, unrestricted `Stage`, 1-root & 2-root restricted `Stage`, and all 3 MCP tools.<br>- Unmodified base fixture passes; all 14+ single-guard negative rows assert `ErrTrustBoundary` + guard-specific message fragment; paired out-of-root existence-oracle rows return byte-identical errors. | `go test -count=1 -v ./internal/evidence/... ./internal/mcpserver/... ./internal/cli/...` |
| **DoD #2 (`core.hooksPath` & Retained Directives):** Repos with `.githooks` pass CAR; `-c core.hooksPath=<os.DevNull>` pinned; all 15+ retained RCE/network/worktree directives blocked | - Repo with `core.hooksPath = .githooks` passes `resolveAndScanGitLayout`, `Diff`, `ListFiles`.<br>- `newCmd` argv test asserts `-c core.hooksPath=<os.DevNull>`, `--git-dir`, `--work-tree`, and forward-slash `safe.directory`.<br>- Exhaustive table test asserts `ErrTrustBoundary` on every retained directive + `config.worktree`. | `go test -count=1 -v -run 'TestGit|TestScanGit|TestSafeGit|TestResolveAndScan' ./internal/evidence/...` |
| **DoD #3 (Aggregated, Sanitized Trust Diagnostics):** 4-file git-config violations & multi-path MCP `--root` violations reported together, capped at 10 + `(+N more)`, `Cc`/`Cf`/bidi stripped, zero raw subsections | - 4-file split test (`gitDir/config`, `commonDir/config`, `gitDir/config.worktree`, `commonDir/config.worktree`) reports all 6 keys in 1 error.<br>- Hostile `"ATTACKER_MARKER_99"` appears nowhere in error.<br>- MCP multi-path test reports `repo` + `targets` + `rules` in 1 error; exact `10` and `11` boundaries verified. | `go test -count=1 -v ./internal/secerr/... ./internal/evidence/... ./internal/mcpserver/...` |
| **DoD #4 (`skeptics version` Build SHA):** Prints `skeptics <base> (<sha7>[-dirty])` from VCS build info | - `TestFormatVersion` + `TestRunVersion_UsesBuildInfo` pass all 5 cases.<br>- `go build` binary `skeptics version` matches `git rev-parse --short=7 HEAD`. | `go test -count=1 -v -run 'TestFormatVersion|TestRunVersion' ./internal/cli/...` + live `go build` version check. |

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...`
  - Linux cross-compile check: `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./...; Remove-Item Env:GOOS, Env:GOARCH`
  - `go test -count=1 ./...`
- **Live Worktree & Version Smoke Check:**
  - Build scratch binary via `go build` and assert `skeptics version` contains `git rev-parse --short=7 HEAD`.
  - Run `skeptics estimate --mode car --repo <temp-linked-worktree> --diff HEAD~1..HEAD` on a real linked worktree with `core.hooksPath = .githooks` and verify exit `0`.
- **Milestone Adversarial Review (SOP):**
  - Run **Council of Skeptics CAR** via live MCP (`skeptics_start_review` + `skeptics_get_review`) over the completed M10 diff (`1a0e3f3..HEAD`), fix any actionable findings, and re-verify.
- **CI & Ship:**
  - Commit cleanly, push to `origin master`, close Issue `#14`.
- **Expected `context.md` Updates:**
  - `internal/secerr/context.md`, `internal/cli/context.md`, `internal/evidence/context.md`, `internal/service/context.md`, `internal/mcpserver/context.md`.

## Adversarial Review Log
- **Findings addressed (live MCP BAR on M10 plan + spec, 6 reviewers including `test-integrity`, `6m 50s`, 0 timeouts):**
  - `A-001` (High): Every Case A/B negative row now mutates a shared base fixture (asserted to pass unmodified) and checks both `ErrTrustBoundary` AND a guard-specific message fragment; expanded deliberate breaks.
  - `A-002` & `A-009` (Medium/Low): Wired `runVersion` to injectable `readBuildInfo` + `formatVersion` with `TestRunVersion_UsesBuildInfo` and `git rev-parse --short=7 HEAD` smoke assertion; widened formatter stripping to `unicode.Is(unicode.Cf, r)` (`U+200B`, `U+E0041`) and added `160`/`161` rune boundary tests.
  - `A-003` (Medium): Pinned resolve-once per `Stage` call lifecycle (no cross-request caching) with a 2-call config-mutation regression test.
  - `A-004` & `A-005` (Medium): Added `"ATTACKER_MARKER_99"` absence assertion for hostile subsections/values and added `<commonDir>/config.worktree` to both the 4-file aggregation test and deliberate break list.
  - `A-006` & `A-008` (Medium/Low): Added 2-root positive test (both root orderings) and CLI `skeptics review` + `skeptics estimate` linked-worktree test.
  - `A-007` (Medium): Enforced lexical allowlist check before `CanonicalizePath`/stat on `gitDir`/`commonDir` with paired byte-identical existence-oracle tests.
  - `A-010` & `A-016` (Concerns): Always probe `commondir` on plain `.git/` directories too (with negative row), and explicitly poll `skeptics_get_review` for `skeptics_start_review` terminal `[trust_boundary]` assertion.
- **Findings disputed:** None (kept `RootPolicy{Enforce: bool, Roots: []string}` rather than inverting to `Unrestricted: bool` to avoid breaking unrelated existing `StageRequest` test constructors, while enforcing fail-closed `Enforce && len(Roots) == 0` and testing all 3 MCP tools + CLI).
