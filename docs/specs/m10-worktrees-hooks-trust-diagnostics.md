# Spec: M10 — CAR Linked Worktrees, `core.hooksPath`, Trust Diagnostics & Version SHA

- **Issue / Epic:** `#14` (Parent: `#13`)
- **Status:** `Approved`

## 1. Intent
Unblock CAR reviews on real-world repositories (CritBench, DOGMud, and any repo using linked git worktrees or `.githooks`) without weakening security isolation:
- Linked git worktrees (`.git` file pointing to `<commonDir>/worktrees/<name>` with valid back-link and `commondir`) work seamlessly in CAR reviews when safely contained within allowed roots (or valid local parent git repo in unrestricted CLI/MCP).
- Repositories configuring `core.hooksPath` (e.g., `.githooks` for pre-commit gates) are no longer refused, because every read-only git invocation already neutralizes hooks via `-c core.hooksPath=<os.DevNull>`.
- Both git-config scanning and MCP `--root` path validation report **all** violations within their layer in one bounded, sanitized pass with actionable remediation hints instead of failing one item at a time.
- `skeptics version` prints the embedded VCS commit SHA (`vcs.revision` + `-dirty` if `vcs.modified`) so field feedback entries always capture the exact build.

## 2. Verified Facts
- `internal/evidence/git.go` (`lines 100-157`) — `scanGitConfig` currently resolves `.git` gitfile `gitdir` and `<gitdir>/commondir` using `CheckContainedPath(canonRoot, ...)`, which rejects **every** linked git worktree by construction because a linked worktree's `gitdir` always resides in `<main-repo>/.git/worktrees/<name>` outside the worktree folder `canonRoot`.
- `internal/evidence/git.go` (`lines 398-404`) — `safeGitRunner.newCmd` **already** passes `-c core.hooksPath=<os.DevNull>`, `-c core.fsmonitor=false`, `-c diff.external=`, `--no-pager`, and `-c safe.directory=<canonRoot>` on every read-only git invocation (`diff`, `ls-files`), and `buildSafeGitEnv` strips inherited `GIT_*` env vars and sets `GIT_ALLOW_PROTOCOL=`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=<os.DevNull>`.
- `internal/evidence/git.go` (`lines 328-359`) — `checkForbiddenGitDirective` currently blocks `core.hookspath` alongside read-time RCE/network keys (`core.sshcommand`, `core.gitproxy`, `core.askpass`, `core.fsmonitor`, `filter.clean/smudge/process`, `diff.external/command/textconv`, `credential.helper`, `remote.promisor`, `extensions.partialClone`, `[include]`/`[includeIf]`), returning on the very first violation.
- `internal/evidence/stage.go` & `types.go` — `StageRequest` currently has no root-allowlist policy field, so `evidence.Stage` cannot verify whether a linked worktree's parent `.git` directory falls inside MCP's `--root` allowlist.
- `internal/mcpserver/server.go` — maintains canonicalized `allowedRoots []string` from `--root` flags and checks explicit tool paths (`repo`, `targets`, `rules`) before delegating to `internal/service`.
- `internal/cli/root.go` (`lines 19-20, 89-103`) — `runVersion` prints `skeptics <Version>` (`"0.1.0-dev"`) without consulting `runtime/debug.ReadBuildInfo()`.

## 3. Prior Art & Unification Plan
- **Reuse `CanonicalizePath` & `IsLexicallyContained` (`internal/evidence/containment.go`):** Validate linked-worktree `gitdir`, `commondir`, and `<gitdir>/gitdir` back-link containment against `canonRoot` or `RootPolicy` using the exact same Windows NTFS-junction-aware containment primitives already used for targets and `--root`.
- **Single `secerr.FormatTrustBoundaryViolations` helper (`internal/secerr`):** One shared helper that enforces the count cap (`10` + `(+N more)`), per-entry length cap (`160` runes), control-character stripping, and remediation hint — reused by BOTH `internal/evidence/git.go` and `internal/mcpserver/server.go`.
- **Single `RootPolicy` struct (`internal/evidence/types.go`):** Explicit `{Enforce bool, Roots []string}` value (so `Enforce: true` with empty `Roots` fails closed rather than failing open), forwarded via one shared `stageParams.rootPolicy` field in `internal/service` into `evidence.StageRequest.RootPolicy`.
- **Resolve-once `safeGitRunner` (`internal/evidence/git.go`):** `safeGitRunner` stores `RootPolicy` in its constructor (`newSafeGitRunner(policy)`), resolves & validates the git layout once per repo (`resolveAndScanGitLayout`) returning an immutable `gitLayout{canonRoot, gitDir, commonDir, safeDirs}`, and passes validated `--git-dir`, `--work-tree`, and `safe.directory` args in `newCmd`.

## 4. User Rulings
- **Q:** v3 roadmap scope & priority (from `docs/field-feedback.md` review) → **Ruling:** Approved 2-milestone v3 split with M10 (`#14`) unblocking linked git worktrees, `core.hooksPath`, aggregated trust diagnostics, and `skeptics version` build SHA first.

## 5. What the User Gets
- **Linked git worktrees work out of the box in CAR:** Running `skeptics estimate` or `skeptics review` on a linked worktree succeeds when the worktree and its parent `.git` repo are within the configured `--root` allowlist (or unrestricted CLI), while blocking arbitrary `.git` pointers, cross-repo worktree borrowing, and out-of-root parents.
- **Repos with `.githooks` (`core.hooksPath`) work out of the box in CAR:** `core.hooksPath` is neutralized per git invocation (`-c core.hooksPath=<os.DevNull>`) rather than blocking the entire repo, while read-time RCE, `core.worktree`, `config.worktree`, and network-fetch directives remain strictly blocked.
- **Aggregated, bounded, actionable trust-boundary errors:** Within git-config scanning (across `config`, `config.worktree`, and `commondir` configs) and within MCP `--root` path validation, all violations are reported together in one sanitized message (capped at 10 + `(+N more)`) with clear remediation guidance. *(Note: MCP path validation runs before staging/git-config scanning, so cross-layer violation classes still surface in order.)*
- **Exact commit SHA in `skeptics version`:** Prints `skeptics 0.1.0-dev (<sha7>)` or `skeptics 0.1.0-dev (<sha7>-dirty)` automatically from Go build info (falling back cleanly to `skeptics 0.1.0-dev` when VCS metadata is unavailable).

## 6. Design Outline

### 6.1 Linked Git Worktree Containment (`internal/evidence/git.go`, `types.go`, `stage.go`)
- **Explicit `RootPolicy` Plumbing:**
  - Add `RootPolicy{Enforce bool, Roots []string}` to `evidence.StageRequest` (and forward via `service` from `mcpserver` when `--root` is configured: `Enforce: true, Roots: allowedRoots`; unrestricted CLI/MCP uses `Enforce: false`).
  - If `Enforce == true && len(Roots) == 0`, fail closed with `secerr.ErrTrustBoundary`.
- **Two-Mode Containment Rule for `.git` Regular Gitfile (`gitdir: <target>`) with Strict Allowlist-First Ordering:**
  - Resolve `gitDir` via `CanonicalizePath(candidate)` and verify it is an existing directory.
  - **Case A (Contained in `canonRoot`):** If `IsLexicallyContained(canonRoot, gitDir)` is true, allow as today; `commondir` (if present) must also resolve inside `canonRoot`.
  - **Case B (Linked Git Worktree outside `canonRoot`):** Enforce in **strict order** (allowlist BEFORE any file reads/stats under external paths to avoid out-of-root existence oracles):
    1. **Allowlist check on `gitDir`:** If `policy.Enforce`, verify `gitDir` is lexically contained within at least one canonical root in `policy.Roots`. If not, fail closed immediately with a uniform `secerr.ErrTrustBoundary` error advising the user to include the parent repo root in `--root` (without probing files inside `gitDir`).
    2. **Read `<gitDir>/commondir` & Allowlist check on `commonDir`:** Verify `<gitDir>/commondir` is a regular file contained inside `gitDir`, resolve its target (relative to `gitDir` if relative) via `CanonicalizePath` → `commonDir`. If `policy.Enforce`, verify `commonDir` is lexically contained within `policy.Roots` BEFORE statting anything inside `commonDir`.
    3. **Exact Parent Invariant:** Verify `CanonicalizePath(filepath.Dir(gitDir))` equals `CanonicalizePath(filepath.Join(commonDir, "worktrees"))` (case-insensitive via canonicalized paths on Windows) — proving `gitDir` is literally `<commonDir>/worktrees/<name>` and rejecting nested `<commonDir>/a/worktrees/x`.
    4. **Back-Link Invariant (`<gitDir>/gitdir`):** Verify `<gitDir>/gitdir` is a regular file contained inside `gitDir`; resolve its trimmed content (relative to `gitDir` if relative) via `CanonicalizePath` and verify it equals `CanonicalizePath(filepath.Join(canonRoot, ".git"))` (failing closed with `secerr.ErrTrustBoundary` and a hint to run `git worktree repair` if the worktree was moved). This prevents a hostile `.git` file from borrowing another repository's worktree admin directory.
    5. **Common Git Dir Structure:** Verify `<commonDir>/HEAD` is a regular file (contained in `commonDir`) and `<commonDir>/objects` is a directory (contained in `commonDir`).
  - **Symlinked `.git` directory:** Keep strict `canonRoot` containment for `.git` symlinks (git creates regular gitfiles for linked worktrees, never `.git` symlinks).
- **Config Scanning (including `config.worktree`), Pinned `--git-dir`/`--work-tree`, & `safe.directory`:**
  - Scan ALL four config locations (skipping non-existent files, enforcing containment & non-symlink checks within their owning git dir):
    - `<gitDir>/config` and `<gitDir>/config.worktree` (contained in `gitDir`)
    - `<commonDir>/config` and `<commonDir>/config.worktree` (when `commonDir != ""`, contained in `commonDir`)
  - Only **after** all Case B checks and config scans succeed, `newCmd` passes:
    - `--git-dir=<filepath.ToSlash(layout.gitDir)>` and `--work-tree=<filepath.ToSlash(layout.canonRoot)>` (eliminating TOCTOU gitfile re-discovery and neutralizing `core.worktree`)
    - `-c safe.directory=<filepath.ToSlash(layout.canonRoot)>` plus (when linked worktree `commonDir != ""`) `-c safe.directory=<filepath.ToSlash(layout.gitDir)>` and `-c safe.directory=<filepath.ToSlash(layout.commonDir)>`.

### 6.2 `core.hooksPath` Neutralization & Retained Forbidden Directives (`internal/evidence/git.go`)
- Remove `"hookspath"` from `checkForbiddenGitDirective`'s `case "core":` block because:
  1. `safeGitRunner` executes strictly read-only subcommands (`diff`, `ls-files`), which do not invoke git hooks.
  2. `safeGitRunner.newCmd` **already** passes `-c core.hooksPath=<os.DevNull>` on every invocation as defense-in-depth.
- Add `"worktree"` (`core.worktree`) to the forbidden `core.*` directives alongside all retained read-time RCE / credential / network directives:
  - `[include]`, `[includeIf]`
  - `filter.*.clean`, `filter.*.smudge`, `filter.*.process`
  - `remote.*.promisor`, `extensions.partialClone`
  - `core.sshCommand`, `core.gitProxy`, `core.askPass`, `core.fsmonitor`, `core.worktree`
  - `credential.helper`
  - `diff.external`, `diff.command`, `diff.textconv`
- Report config violations by key class and sanitized source basename/path only — **never** echoing config values or attacker-controlled subsection strings raw.

### 6.3 Shared Bounded & Sanitized Trust-Boundary Formatter (`internal/secerr`, `internal/evidence/git.go`, `internal/mcpserver/server.go`)
- Add `secerr.FormatTrustBoundaryViolations(prefix string, violations []string, hint string) error`:
  - Strips control characters (ASCII `< 0x20`/`0x7f`, C1, `U+2028/U+2029`, bidi controls) and bounds each violation entry to `160` runes.
  - Bounds total displayed entries to `10` (appending `; ... (+N more)` when `len(violations) > 10`).
  - Appends the remediation hint and wraps `secerr.ErrTrustBoundary`.
- **Git Config Aggregation (`internal/evidence/git.go`):** Collects all forbidden directives across `<gitDir>/config`, `<gitDir>/config.worktree`, `<commonDir>/config`, and `<commonDir>/config.worktree` before calling `secerr.FormatTrustBoundaryViolations`.
- **MCP `--root` Path Validation Aggregation (`internal/mcpserver/server.go`):** Collects all out-of-root / escape violations across `repo`, `targets`, and `rules` in `resolveAndCheckStagePaths` and formats them via `secerr.FormatTrustBoundaryViolations`.

### 6.4 Build Commit SHA in `skeptics version` (`internal/cli/root.go`)
- Add testable helper `formatVersion(base string, info *debug.BuildInfo) string`:
  - Reads `vcs.revision` and `vcs.modified` from `info.Settings` (safely handling `info == nil`).
  - If `vcs.revision` is empty (even if `vcs.modified == "true"`), returns `fmt.Sprintf("skeptics %s", base)`.
  - Truncates `vcs.revision` to first `7` characters (printing shorter revisions as-is without slicing panics).
  - Appends `"-dirty"` with **no space** when `vcs.modified == "true"`.
  - Returns `fmt.Sprintf("skeptics %s (%s)", base, rev)` — e.g. `skeptics 0.1.0-dev (1a0e3f3)` or `skeptics 0.1.0-dev (1a0e3f3-dirty)`.

## 7. Agent Post-Brainstorm Decisions
- **Scan `config.worktree` alongside `config` (`A-001`):** Scanning `<gitDir>/config.worktree` and `<commonDir>/config.worktree` closes the `extensions.worktreeConfig` bypass without blocking legitimate repos that use sparse-checkout or per-worktree settings.
- **Exact parent + `<gitDir>/gitdir` back-link + allowlist-first ordering (`A-007`, `A-008`):** Prevents cross-repo worktree borrowing and eliminates out-of-root existence oracles in restricted MCP mode.
- **Pin `--git-dir` & `--work-tree` in `newCmd` + block `core.worktree` (`A-015`, `A-016`):** Prevents git from re-discovering a swapped `.git` file or honoring a redirected worktree.
- **Shared `secerr.FormatTrustBoundaryViolations` + explicit `RootPolicy` (`A-006`, `A-009`, `A-012`):** Eliminates fail-open `nil` ambiguity and guarantees bounded, sanitized error output across both git-config and MCP layers.

## 8. Scope / Out of Scope
- **In scope:**
  - Linked git worktree support in `internal/evidence/git.go` with `RootPolicy` propagation (`mcpserver` → `service` → `evidence`), `config.worktree` scanning, `<gitDir>/gitdir` back-link validation, and `--git-dir`/`--work-tree`/`safe.directory` pinning.
  - Removing `core.hooksPath` from `checkForbiddenGitDirective` while adding `core.worktree` and preserving `-c core.hooksPath=<os.DevNull>` and all other forbidden directives.
  - Shared `secerr.FormatTrustBoundaryViolations` used by git-config scanning and MCP `--root` path validation.
  - `vcs.revision` / `vcs.modified` formatting in `skeptics version`.
- **Out of scope:**
  - Truncated-staging absence-claim guards, BAR merge hygiene, `Verification Hint` reordering, `api-integration-contracts` signals, `docs/mcp.md` updates, and archiving `docs/field-feedback.md` — those belong to **M11 (`#15`)**.
  - Cross-layer error aggregation across MCP path validation and post-staging git-config scanning (they execute in distinct phases).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - `RootPolicy{Enforce: true, Roots: nil}` fails closed (`secerr.ErrTrustBoundary`).
  - Case B strict ordering: allowlist check on `gitDir` → read `commondir` → allowlist check on `commonDir` → exact `<commonDir>/worktrees` parent → `<gitDir>/gitdir` back-link equals `<canonRoot>/.git` → `HEAD` regular file & `objects` dir.
  - Config scanner checks `<gitDir>/config`, `<gitDir>/config.worktree`, `<commonDir>/config`, and `<commonDir>/config.worktree` and never echoes raw config values/subsections.
  - `safeGitRunner.newCmd` injects `--git-dir`, `--work-tree`, `-c core.hooksPath=<os.DevNull>`, `-c core.fsmonitor=false`, `-c diff.external=`, and forward-slash `safe.directory` entries.
  - `secerr.FormatTrustBoundaryViolations` strips control chars, bounds entry length to `160` runes, and caps displayed items at `10` (`+N more`).
- **Tests:**
  - `internal/secerr`: unit tests for `FormatTrustBoundaryViolations` (exact `10` entries with no suffix, `11` entries with `(+1 more)`, `15` entries with `(+5 more)`, control-char stripping, `> 160`-rune truncation, hint inclusion).
  - `internal/evidence/git_test.go`:
    - Real `git worktree add` integration test: CAR `Stage` (`Diff` + `ListFiles`) succeeds on a real linked worktree when unrestricted (`Enforce: false`) AND when both worktree and parent repo sit inside `RootPolicy.Roots`.
    - `newCmd` argv-level unit test (normal repo + linked worktree): asserts `-c core.hooksPath=<os.DevNull>`, `-c core.fsmonitor=false`, `-c diff.external=`, `--git-dir`, `--work-tree`, and forward-slash `safe.directory` values.
    - Table-driven Case A/B negative containment tests (each row breaking exactly one guard): missing `commondir`, symlinked `commondir`, wrong parent dir name, nested `<commonDir>/a/worktrees/x`, missing/non-regular `HEAD`, missing `objects`, mismatched `<gitDir>/gitdir` back-link (cross-repo worktree borrowing), Case A `commondir` escape, symlinked `.git` escape, symlinked `config`/`config.worktree` escape, out-of-root `gitDir` with vs. without `commondir` producing uniform root error, out-of-root `commonDir`, and `Enforce: true` with empty `Roots`.
    - Exhaustive forbidden-directive table test covering EVERY retained directive in §6.2 (`[include]`, `[includeIf]`, `filter.*.clean/smudge/process`, `remote.*.promisor`, `extensions.partialClone`, `core.sshCommand`, `core.gitProxy`, `core.askPass`, `core.fsmonitor`, `core.worktree`, `credential.helper`, `diff.external/command/textconv`) + `config.worktree` forbidden directive test + positive `core.hooksPath = .githooks` test (passing `scanGitConfig`, `Diff`, `ListFiles`).
    - Split-file aggregation test: `>= 2` forbidden keys in `<gitDir>/config` + `>= 2` in `<commonDir>/config` + `1` in `<gitDir>/config.worktree` all reported in a single error; exact `10` and `11` key boundary checks; hostile long subsection string sanitized & never echoed raw.
  - `internal/mcpserver`:
    - Table-driven MCP test covering `skeptics_estimate`, `skeptics_review`, and `skeptics_start_review`: real linked worktree inside `--root` succeeds; linked worktree whose parent repo is outside `--root` fails with `[trust_boundary]` on **all** staging tools.
    - Multiple out-of-root paths (`repo` + `targets` + `rules`) reported together in one bounded, sanitized `[trust_boundary]` error.
  - `internal/cli`:
    - `formatVersion` table tests: clean 40-char SHA (`skeptics 0.1.0-dev (1a0e3f3)`), dirty SHA (`skeptics 0.1.0-dev (1a0e3f3-dirty)`), 3-char short SHA (`skeptics 0.1.0-dev (abc)`), `nil` BuildInfo (`skeptics 0.1.0-dev`), empty revision with `vcs.modified=true` (`skeptics 0.1.0-dev`).

## 10. Definition of Done
- [ ] Running `skeptics estimate` and `skeptics review` (CLI + MCP `estimate`/`review`/`start_review`) in CAR mode on a real linked git worktree succeeds when both worktree and parent repo are inside `--root` (or unrestricted CLI), while out-of-root parent repos, cross-repo worktree borrowing, `config.worktree` RCE directives, and forged `.git` gitfiles all fail closed with `[trust_boundary]`.
- [ ] Running CAR on a repository with `core.hooksPath = .githooks` succeeds without executing hooks (with `-c core.hooksPath=<os.DevNull>` verified in `newCmd` argv), while every retained read-time RCE/network/worktree directive remains blocked.
- [ ] Multiple git-config violations (across `config`, `config.worktree`, and `commondir` configs) and multiple MCP `--root` path violations each report all violations together in one bounded, sanitized `[trust_boundary]` error with remediation guidance.
- [ ] `skeptics version` prints `skeptics <base> (<sha7>)` (or `(<sha7>-dirty)` when modified) from Go build info, falling back cleanly when VCS metadata is absent.
