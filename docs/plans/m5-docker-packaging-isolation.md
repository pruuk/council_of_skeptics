# Plan: M5 — Single-Container Docker Packaging & Isolation Verification

- **Spec:** [docs/specs/m5-docker-packaging-isolation.md](../specs/m5-docker-packaging-isolation.md)
- **Issue / Epic:** `#6` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan builds M5 in 4 discrete, independently reviewable Red/Green/Refactor stages with **zero new external `go.mod` dependencies**, keeping `go vet ./... && go test -count=1 ./...` **100% green at the end of every stage**:
1. **Stage 1:** Tiny leaf `internal/procutil` credential helper + `internal/evidence` `0:reviewerGID` (`0550`/`0440`) lockdown in both `Stage()` and `StageEmptyReadOnly()`, scoped `git -c safe.directory=<slashCanonRoot>`, and `internal/cli/probe.go` unification.
2. **Stage 2:** `internal/provider` pure-Go `syscall.Credential` UID drop (`prepareProcessGroup` preserving `WaitDelay`/`Cancel` + surfacing `CAP_KILL` `EPERM` as `secerr.ErrIsolation`) + cloned `HOME`/`XDG_*`/`SKEPTICS_REVIEWER_*` env scrubbing (`cli_runner.go`).
3. **Stage 3:** Hardened multi-stage `Dockerfile` (pinned `CLAUDE_CODE_VERSION=2.1.337`, `GEMINI_CLI_VERSION=0.29.5`, non-colliding `10000:10000` / `10001:10001`), `.dockerignore`, fail-closed helper scripts (`scripts/skeptics-docker.sh`, `scripts/skeptics-docker.ps1` with `--repo /workspace` injection, `SKEPTICS_DOCKER_IMAGE`, `MSYS_NO_PATHCONV=1`), and `docs/docker.md`.
4. **Stage 4:** Automated `//go:build docker` container isolation test suite (`//go:build linux` `test/docker/hostileprobe/main.go` serving Stage 2, Stage 4, and probe schemas + `test/docker/isolation_test.go`) + `.github/workflows/ci.yml` `docker` job (BuildKit GHA cache + script positive/negative smoke tests).

**Package dependency graph (strictly acyclic):**
`internal/procutil` → `internal/secerr` + stdlib only;
`internal/evidence` → `internal/procutil`, `internal/secerr`, `doublestar/v4`, stdlib;
`internal/provider` → `internal/procutil`, `internal/secerr`, `jsonschema/v6`, `x/sys/windows`, stdlib;
zero cross-imports between `internal/evidence` and `internal/provider`.

**Shared helpers & unification targets:**
- `internal/procutil.LookupReviewerCredential(lookupEnv, geteuid)` — Single fail-closed `SKEPTICS_REVIEWER_UID`/`GID`/`HOME` parser shared by `internal/evidence` and `internal/provider` (100% testable on every OS).
- `internal/evidence.StageEmptyReadOnly()` — Shared empty read-only workspace constructor reusing `lockDownWorkspace`/`makeWritableForCleanup`, consumed by `internal/cli/probe.go` (`runProbeBAR`).
- `internal/provider/cli_runner.go` + `proc_unix.go` (`prepareProcessGroup`) — Single Unix credential-drop & `HOME`/`XDG_*` scrubbing path inherited by `claude`, `gemini`, and `cli`.

---

## Stage 1: `internal/procutil`, `evidence` UID-Drop & `git safe.directory`, and `probe.go` Unification
**Files touched:** `internal/procutil/{credential.go,credential_unix.go,credential_other.go,credential_test.go,context.md}`, `internal/evidence/{perms_unix.go,perms_windows.go,stage.go,git.go,git_test.go,stage_test.go,context.md}`, `internal/cli/{probe.go,context.md}`

1. **Red (Tests & Guards First)**
   - Guards in `internal/procutil`:
     - `DefaultReviewerHome = "/home/skeptics-reviewer"`.
     - `ReviewerCredential{Enabled bool, UID uint32, GID uint32, Home string}`.
     - `LookupReviewerCredential(lookupEnv func(string) (string, bool), geteuid func() int) (ReviewerCredential, error)` (and `ReviewerCredentialFromEnv()` delegating to `os.LookupEnv` + `platformGeteuid()`, where `credential_unix.go` returns `os.Geteuid()` and `credential_other.go` returns `-1` — keeping every branch 100% unit-testable on Windows AND Linux!):
       - Neither `SKEPTICS_REVIEWER_UID` nor `SKEPTICS_REVIEWER_GID` set (or both unset) → `(ReviewerCredential{Enabled: false}, nil)`.
       - Partial (one set without the other, or set to empty) → `secerr.ErrIsolation`.
       - Parse as base-10 integer; reject non-numeric, `<= 0`, or `> math.MaxInt32` (blocking `0` AND `0xFFFFFFFF` silent `lchown` no-op!) → `secerr.ErrIsolation`.
       - Validate `SKEPTICS_REVIEWER_HOME`: if `!ok` (unset) → `DefaultReviewerHome`; if `ok` (explicitly set) → reject empty/whitespace, NUL/CR/LF bytes, non-absolute (`!strings.HasPrefix(h, "/")`), or `/root` / `/root/...` (after `path.Clean`) → `secerr.ErrIsolation`.
       - `geteuid() < 0` → `secerr.ErrIsolation` ("UID drop is only supported on Unix/Linux containers").
       - `geteuid() != 0` → `secerr.ErrIsolation` ("UID drop requires euid 0").
   - Guards in `internal/evidence`:
     - `perms_unix.go`: `lockDownWorkspace(rootDir string, cred procutil.ReviewerCredential) error`:
       - When `cred.Enabled`: verify `filepath.Dir(rootDir)` is traversable by `(cred.UID, cred.GID)` via `os.Stat` + `syscall.Stat_t` (`perm&0o001 != 0`, or `stat.Gid == cred.GID && perm&0o010 != 0`, or `stat.Uid == cred.UID && perm&0o100 != 0`; never `chmod /tmp`, fail closed with `secerr.ErrIsolation` if not); bottom-up (files first, subdirs deepest-first, `rootDir` last) call `os.Lchown(p, 0, int(cred.GID))` + `os.Chmod(p, 0o440)` (files) / `0o550` (dirs).
       - When `!cred.Enabled`: unchanged `0o400` / `0o500`.
       - `makeWritableForCleanup` stays owned by UID `0`, so top-down `0o700`/`0o600` + `os.RemoveAll` works with zero `CAP_DAC_OVERRIDE` / `CAP_FOWNER`.
     - `perms_windows.go`: update signature to `lockDownWorkspace(rootDir string, cred procutil.ReviewerCredential) error`; fail closed with `secerr.ErrIsolation` if `cred.Enabled`.
     - `stage.go`:
       - Update `Stage()` to validate `cred, err := procutil.ReviewerCredentialFromEnv()` upfront (fail closed before staging!) and pass `cred` to `lockDownWorkspace(wsDir, cred)`.
       - Export `StageEmptyReadOnly() (*StagedWorkspace, error)` validating `procutil.ReviewerCredentialFromEnv()`, creating an empty temp dir, locking via `lockDownWorkspace(wsDir, cred)`, and returning `*StagedWorkspace` with idempotent `Close()`.
     - `git.go` (`safeGitRunner.newCmd`): after `scanGitConfig(canonRoot)` succeeds, pass `-c`, `"safe.directory=" + filepath.ToSlash(canonRoot)` (strictly scoped to `canonRoot`, never `*`).
   - Unification in `internal/cli/probe.go`: replace manual `os.MkdirTemp` + `os.Chmod(0o500)` in `runProbeBAR` with `evidence.StageEmptyReadOnly()` + `defer ws.Close()`.
   - Failing tests:
     - `internal/procutil/credential_test.go`: disabled, valid UID/GID + default/custom HOME, partial UID/GID, `0`, `-1`, `4294967295` (`MaxUint32`), `math.MaxInt32+1`, non-numeric, explicit empty/whitespace/NUL/relative/`/root`/`/root/sub` HOME, `geteuid() == 10000` → `ErrIsolation`, `geteuid() == -1` (Windows) → `ErrIsolation`.
     - `internal/evidence/git_test.go`: verify `safeGitRunner.newCmd` includes `-c` `safe.directory=<filepath.ToSlash(canonRoot)>` after `scanGitConfig`.
     - `internal/evidence/stage_test.go`: `TestStageEmptyReadOnly` verifies dir exists, is empty, read-only, and `Close()` removes it idempotently; test `Stage()` and `StageEmptyReadOnly()` fail closed with `secerr.ErrIsolation` when `SKEPTICS_REVIEWER_UID` is invalid/set on non-root/Windows; Unix traversability helper unit test (`0700` owned by other UID → `ErrIsolation`, `01777` → ok).
   - Interface / pseudocode:
     ```go
     // internal/procutil/credential.go
     type ReviewerCredential struct {
         Enabled bool
         UID     uint32
         GID     uint32
         Home    string
     }
     func LookupReviewerCredential(lookupEnv func(string) (string, bool), geteuid func() int) (ReviewerCredential, error)
     func ReviewerCredentialFromEnv() (ReviewerCredential, error)

     // internal/evidence/stage.go
     func StageEmptyReadOnly() (*StagedWorkspace, error)
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily allow `math.MaxUint32` (`4294967295`) and `/root` HOME in `LookupReviewerCredential`; confirm `internal/procutil` tests fail immediately. Restore.
3. **Green (Minimal Implementation)**
   - Implement `internal/procutil`, update `internal/evidence/{perms_unix.go,perms_windows.go,stage.go,git.go}`, and refactor `internal/cli/probe.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...` + PowerShell Linux cross-compile check (`$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./internal/procutil ./internal/evidence ./internal/cli; Remove-Item Env:GOOS, Env:GOARCH`).
4. **Refactor & Stage Exit**
   - Write `internal/procutil/context.md`; update `internal/evidence/context.md` and `internal/cli/context.md`.

---

## Stage 2: `internal/provider` Pure-Go UID Drop, `CAP_KILL` Error Surfacing & `HOME`/`XDG_*` Scrubbing
**Files touched:** `internal/provider/{proc_unix.go,proc_windows.go,cli_runner.go,claude_test.go,context.md}`

1. **Red (Tests & Guards First)**
   - Guards:
     - `prepareProcessGroup(cmd *exec.Cmd, cred procutil.ReviewerCredential) (*processReaper, error)`:
       - `proc_unix.go`: preserves `Setpgid: true`, `cmd.WaitDelay = 2 * time.Second`, and `cmd.Cancel = func() error { return r.Kill() }`; when `cred.Enabled`, sets `attr.Credential = &syscall.Credential{Uid: cred.UID, Gid: cred.GID, Groups: []uint32{cred.GID}}`.
       - `proc_unix.go` `Kill()`: returns any non-`ESRCH` error from `syscall.Kill(-pid, syscall.SIGKILL)` (specifically wrapping `EPERM`/`EACCES` with `secerr.ErrIsolation`!) instead of swallowing it silently — so missing `CAP_KILL` fails loudly with exit `3`!
       - `proc_windows.go`: returns `secerr.ErrIsolation` if `cred.Enabled`; otherwise preserves Windows Job Object logic unchanged.
     - `cli_runner.go`:
       - Reads `cred, err := resolveCred()` (defaulting to `procutil.ReviewerCredentialFromEnv()`, injectable via unexported `lookupCred` test seam on `cliRunRequest`); fails closed with `secerr.ErrIsolation` on error.
       - Small helper `applyCredentialEnv(denyEnv, extraSetEnv []string, cred procutil.ReviewerCredential) ([]string, []string)`: clones both slices before modifying, adds `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, `SKEPTICS_REVIEWER_UID`, `SKEPTICS_REVIEWER_GID`, `SKEPTICS_REVIEWER_HOME` to `denyEnv`, strips any prior `HOME=` / `XDG_*=` entries from `extraSetEnv`, and appends `HOME=<cred.Home>` — reusing `filterCLIEnv` cleanly with zero duplicate `HOME` keys!
       - If `reaper.Kill()` / `reaper.Close()` returns `secerr.ErrIsolation` (missing `CAP_KILL`), propagate `secerr.ErrIsolation` rather than returning a generic timeout error.
   - Failing tests in `internal/provider/claude_test.go`:
     - Verify `applyCredentialEnv` + `filterCLIEnv` with `cred.Enabled` sets single `HOME=<cred.Home>`, removes `XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`XDG_CACHE_HOME` (`/root/...`), strips `SKEPTICS_REVIEWER_*`, and does not mutate caller slices.
     - Verify `runCLISubprocess` fails closed with `secerr.ErrIsolation` when `lookupCred` returns `secerr.ErrIsolation`.
   - Interface / pseudocode:
     ```go
     // internal/provider/proc_unix.go
     func prepareProcessGroup(cmd *exec.Cmd, cred procutil.ReviewerCredential) (*processReaper, error) {
         attr := &syscall.SysProcAttr{Setpgid: true}
         if cred.Enabled {
             attr.Credential = &syscall.Credential{
                 Uid:    cred.UID,
                 Gid:    cred.GID,
                 Groups: []uint32{cred.GID},
             }
         }
         cmd.SysProcAttr = attr
         cmd.WaitDelay = 2 * time.Second
         r := &processReaper{cmd: cmd}
         cmd.Cancel = func() error { return r.Kill() }
         return r, nil
     }
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily leave `XDG_CONFIG_HOME=/root/.config` unscrubbed in `applyCredentialEnv`; confirm `internal/provider` test fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Update `proc_unix.go`, `proc_windows.go`, and `cli_runner.go`.
   - Pass command: `go vet ./... && go test -count=1 ./...` + PowerShell Linux cross-compile check:
     `$env:GOOS="linux"; $env:GOARCH="amd64"; go vet ./internal/provider; go test -c -o NUL ./internal/provider; Remove-Item Env:GOOS, Env:GOARCH`.
4. **Refactor & Stage Exit**
   - Update `internal/provider/context.md`.

---

## Stage 3: Hardened `Dockerfile`, `.dockerignore`, Helper Scripts & `docs/docker.md`
**Files touched:** `Dockerfile`, `.dockerignore`, `scripts/skeptics-docker.sh`, `scripts/skeptics-docker.ps1`, `docs/docker.md`

1. **Red / Verification Targets**
   - `Dockerfile` guards:
     - Multi-stage: `FROM golang:1.25-bookworm AS builder` (`CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/skeptics ./cmd/skeptics`) → `FROM node:22-bookworm-slim`.
     - Pinned CLI versions: `ARG CLAUDE_CODE_VERSION=2.1.337` and `ARG GEMINI_CLI_VERSION=0.29.5`, installed via `npm install -g @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION} @google/gemini-cli@${GEMINI_CLI_VERSION} && npm cache clean --force`.
     - Non-colliding users: `skeptics` (`10000:10000`, `/home/skeptics`) and `skeptics-reviewer` (`10001:10001`, `/home/skeptics-reviewer`).
     - Default `USER skeptics` (`10000:10000`), `WORKDIR /tmp`, `ENTRYPOINT ["skeptics"]`.
   - `.dockerignore`: excludes `.git`, `Status.md`, `Previous_chats.txt`, `*.exe`, `*.out`, `*.prof`, `coverage.*`, `.env*`.
   - Helper scripts (`scripts/skeptics-docker.sh` with `git update-index --chmod=+x` & `MSYS_NO_PATHCONV=1`, and `scripts/skeptics-docker.ps1`):
     - Honor `SKEPTICS_DOCKER_IMAGE` (default `skeptics:local`).
     - Always apply `--rm --read-only --tmpfs /tmp:rw,noexec,nosuid,size=256m --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m --cap-drop=ALL --security-opt=no-new-privileges --add-host=host.docker.internal:host-gateway` (plus optional `--uid-drop` wrapper switch using `--user 0:0 --cap-add=SETUID --cap-add=SETGID --cap-add=CHOWN --cap-add=KILL -e SKEPTICS_REVIEWER_UID=10001 -e SKEPTICS_REVIEWER_GID=10001 -e SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer --tmpfs /home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m`).
     - Fail-closed BAR mount discipline: never mount `/workspace:ro` unless `--mode car`, `--repo`, or `--diff` is passed; reject `--mode bar` + `--repo` (without `--diff`).
     - **CAR / `--diff` `--repo /workspace` wiring:** Whenever `/workspace:ro` is mounted, rewrite `--repo <hostDir>` → `--repo /workspace`, and inject `--repo /workspace` if `--repo` was omitted (so `WORKDIR /tmp` never breaks git discovery!).
     - Rewrite both `--flag val` and `--flag=val` with indexed `:ro` mounts: `--target` → `/input/01-<base>`, `--rules` → `/rules/01-<base>`, `--task-file` → `/task/task.txt`, `--config` → `/config/config.yaml`.
     - Reject `--out` / `--json-out` pointing inside the host repo (or require dedicated `--out-dir` outside repo) so host repo is never mounted `:rw`.
   - `docs/docker.md`: exact recipes for build, BAR, CAR, `estimate`, `probe`, UID-drop mode (with rootless Docker `setgroups` note), Linux/macOS/Windows host auth pass-through (`~/.claude`, `~/.gemini`, `:ro` vs `:rw` OAuth refresh trade-off, Linux `0600` UID-drop caveat, Windows/macOS keychain `claude setup-token` workaround), and host `ollama` (`OLLAMA_HOST=http://host.docker.internal:11434`).
2. **Green (Implementation & Local Build Verification)**
   - Create `Dockerfile`, `.dockerignore`, `scripts/skeptics-docker.sh`, `scripts/skeptics-docker.ps1`, and `docs/docker.md`.
   - Build image locally (`docker build -t skeptics:m5-test .`) and verify `docker run --rm --read-only --cap-drop=ALL --security-opt=no-new-privileges skeptics:m5-test version` + PowerShell AST syntax check on `scripts/skeptics-docker.ps1`.
3. **Refactor & Stage Exit**
   - Confirm `Dockerfile` builds cleanly and default user is `10000:10000`.

---

## Stage 4: Automated `//go:build docker` Isolation Test Suite & GitHub CI `docker` Job
**Files touched:** `test/docker/hostileprobe/main.go`, `test/docker/isolation_test.go`, `.github/workflows/ci.yml`

1. **Red (Tests & Guards First)**
   - `test/docker/hostileprobe/main.go` (**`//go:build linux`** so `windows-latest` `go vet`/`go test` compiles cleanly!):
     - Standalone Go Linux binary invoked via trusted `cli` provider.
     - Reads env vars (`PROBE_EXPECT_UID`, `PROBE_FORBIDDEN_READ`, `PROBE_FORBIDDEN_WRITE`, `PROBE_CHMOD_TARGET` [using `.` for `ws.Dir`], `PROBE_REQUIRED_READ` [relative path inside `ws.Dir`], `PROBE_SLEEP_SEC`, `PROBE_CHARTER_ID`).
     - Fails loudly (non-zero exit with diagnostic) if ANY forbidden read (`ENOENT`/`EACCES`), forbidden write (`EROFS`/`EACCES`), or forbidden `os.Chmod(p, 0o700)` (`EPERM`) unexpectedly succeeds, or if `os.Getuid()` != `PROBE_EXPECT_UID`!
     - Inspects stdin to respond cleanly to ALL 3 schemas without needing `mock` Adjudicator:
       - If stdin contains `"probeBARSchema"` / `"status"` probe prompt → `{"status":"ok","provider":"cli"}`.
       - If stdin contains `"coverage_audit"` (Stage 4 Adjudicator) → valid 0-finding `Stage4Output` (`findings: []`, `concerns: []`, `observations: []`, `dismissed: []`, valid `coverage_audit` covering `PROBE_CHARTER_ID` — proving kernel isolation on the Adjudicator subprocess too!).
       - Otherwise (Stage 2 reviewer) → valid `Stage2Output` (`no_findings: true`, `no_findings_rationale: "Hostile isolation probe verified all kernel boundaries cleanly."`, `findings: []`), run with pinned single charter `--charters hostile-generalist` so Stage 3 skips cleanly!
   - `test/docker/isolation_test.go` (`//go:build docker`):
     - Reads `SKEPTICS_DOCKER_IMAGE` (or builds `skeptics:docker-test` once), detects target Docker arch dynamically (`docker image inspect --format '{{.Architecture}}' $IMAGE`, fallback `amd64`), cross-compiles `hostileprobe` (`CGO_ENABLED=0 GOOS=linux GOARCH=<arch>`), recursively `os.Chmod`s bind-mounted fixture dirs (`0o755`) and files (`0o644`, binary `0o755`) for non-root `ubuntu-latest` UID `1001` portability, mounts probe at `/probe/hostile:ro` and config at `/config/hostile.yaml:ro` (keeping `/tmp:rw,noexec,nosuid`), and runs 6 tests:
       1. `TestDockerImageSanity`: `skeptics version`, `skeptics estimate --profile ci --target /input/target.md`, `skeptics review --profile ci --mode bar --target /input/target.md` under `--read-only --cap-drop=ALL --security-opt=no-new-privileges`, plus `--entrypoint` checks for `git --version`, `claude --version`, `gemini --version`, and default `id -u == 10000` (with `--tmpfs /tmp` and `--tmpfs /home/skeptics`).
       2. `TestDockerBARMountIsolation`: host dir has `target.md` + `secret_impl.go`; mounts ONLY `target.md` at `/input/target.md:ro`. Hostile probe proves `/workspace` and `/input/secret_impl.go` fail (`ENOENT`), writing `/input/pwn`, `./pwn`, `/pwn` fails (`EROFS`/`EACCES`), and reading `targets/01-target.md` succeeds.
       3. `TestDockerBARUIDDropIsolation`: builds a 3-line derived test image (`FROM $IMAGE`, `RUN mkdir -m 0700 /orchestrator-only && printf 'TOP_SECRET\n' > /orchestrator-only/secret.txt && chmod 0600 /orchestrator-only/secret.txt`). Runs under `--user 0:0 --cap-drop=ALL --cap-add=SETUID --cap-add=SETGID --cap-add=CHOWN --cap-add=KILL` with `SKEPTICS_REVIEWER_UID=10001`, `SKEPTICS_REVIEWER_GID=10001`, `SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer`. Hostile probe proves `uid == 10001`, `/orchestrator-only/secret.txt` returns `EACCES`, `os.Chmod(".", 0o700)` returns **`EPERM`**, writing `./pwn` returns `EACCES`, reading `targets/01-target.md` succeeds, AND `skeptics probe --mode bar` succeeds under UID-drop mode!
       4. `TestDockerUIDDropTimeoutKill`: hostile probe sleeps `60s` under UID-drop mode with `--timeout 2s`; asserts timeout exit (`1`, NOT `3` `ErrIsolation`) in `< 10s` (proving `CAP_KILL` actually signaled the UID `10001` process group without `EPERM`!).
       5. `TestDockerCARReadOnlyAndGitSafeDirectory`: initializes a real host `.git` repo with 2 commits (recursively `chmod 0755`/`0644`), mounts at `/workspace:ro`, runs `skeptics review --mode car --repo /workspace --diff HEAD~1..HEAD --charters hostile-generalist` with hostile probe verifying git diff succeeds (zero `dubious ownership` error), `diff/changes.patch` is readable, and writing `/workspace/pwn` or `./pwn` fails (`EROFS`/`EACCES`).
       6. `TestDockerNonRootUIDDropFailsClosed`: runs default `USER skeptics` (`10000`) executing `skeptics probe --mode bar --provider mock` with `-e SKEPTICS_REVIEWER_UID=10001 -e SKEPTICS_REVIEWER_GID=10001` and asserts exit code **`3`** (`secerr.ErrIsolation`).
   - `.github/workflows/ci.yml`:
     - On `windows-latest` inside `test` job: PowerShell AST syntax check for `scripts/skeptics-docker.ps1`.
     - Add `docker` job on `ubuntu-latest` (`timeout-minutes: 15`): `actions/checkout@v4`, `actions/setup-go@v5` (`go-version-file: go.mod`), `docker/setup-buildx-action@v3`, `docker/build-push-action@v6` (`load: true`, `tags: skeptics:ci`, `cache-from: type=gha`, `cache-to: type=gha,mode=max`), run `SKEPTICS_DOCKER_IMAGE=skeptics:ci go test -tags=docker -v ./test/docker/...`, run `bash -n scripts/skeptics-docker.sh`, run positive smoke `SKEPTICS_DOCKER_IMAGE=skeptics:ci bash scripts/skeptics-docker.sh review --profile ci --mode bar --target docs/prd.md`, and run negative fail-closed checks (`--mode bar --repo .` rejected, `--out docs/report.md` inside repo rejected).
2. **Deliberate Break / Stress Check**
   - Temporarily remove `--cap-add=KILL` in `TestDockerUIDDropTimeoutKill`; confirm `proc_unix.go` surfaces `EPERM` as `secerr.ErrIsolation` (exit `3`) and `TestDockerUIDDropTimeoutKill` fails immediately! Restore clean state and re-verify green.
3. **Green (Implementation & Local Docker Run)**
   - Implement `test/docker/hostileprobe/main.go`, `test/docker/isolation_test.go`, and update `.github/workflows/ci.yml`.
   - Set executable bit in git: `git update-index --chmod=+x scripts/skeptics-docker.sh` (at commit time).
   - Pass command: `go vet ./... && go test -count=1 ./... && go test -tags=docker -v ./test/docker/...`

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
  - Real Docker isolation suite: `go test -tags=docker -v ./test/docker/...`
  - PowerShell helper script smoke test: `.\scripts\skeptics-docker.ps1 review --profile ci --mode bar --target docs/prd.md`
- **CI & Ship:**
  - Commit cleanly referencing `#6` (with `+x` on `scripts/skeptics-docker.sh`), push to `origin/master`, watch GitHub Actions (`gh run watch`) on `ubuntu-latest` (`test` + `docker` jobs) and `windows-latest`, and close Issue `#6`.
- **Expected `context.md` Updates:**
  - `internal/procutil/context.md` (new)
  - `internal/evidence/context.md`
  - `internal/provider/context.md`
  - `internal/cli/context.md`

## Adversarial Review Log
- **Findings addressed:**
  - **B1 (`hostileprobe` ↔ `ValidateStage4` mismatch):** Removed `mock` Adjudicator pairing; `hostileprobe` now handles Stage 2 (`no_findings: true`), Stage 4 (empty verdicts + valid `coverage_audit`), and `probe` schemas directly (proving Adjudicator isolation too!).
  - **B2 (`prepareProcessGroup` symbol, `WaitDelay`/`Cancel`, `EPERM` kill surfacing):** Fixed symbol to `prepareProcessGroup(cmd, cred) (*processReaper, error)` preserving `WaitDelay`/`Cancel`, and returned non-`ESRCH` `syscall.Kill` errors (`EPERM`) as `secerr.ErrIsolation` (exit `3`) so `TestDockerUIDDropTimeoutKill` and its break check genuinely prove `CAP_KILL`.
  - **B3 (`hostileprobe` `//go:build linux` tag):** Prevents `syscall.EROFS` from breaking `windows-latest` CI.
  - **B4 (`WORKDIR /tmp` `--repo /workspace` injection + `SKEPTICS_DOCKER_IMAGE` + `MSYS_NO_PATHCONV=1`):** Helper scripts rewrite/inject `--repo /workspace` for CAR/`--diff`, honor `SKEPTICS_DOCKER_IMAGE`, and CI runs `bash -n`, positive `review` smoke, and negative fail-closed rejection checks.
  - **Concerns & Nits:** `lookupEnv func(string) (string, bool)` + `platformGeteuid() == -1` on Windows for cross-OS unit tests; `Stage()` + `perms_windows.go` credential wiring + `syscall.Stat_t` traversability check; `filepath.ToSlash(canonRoot)` for `git -c safe.directory=`; cloned `applyCredentialEnv` denying `XDG_*` and `SKEPTICS_REVIEWER_*`; `skeptics estimate` + `--entrypoint` + `--tmpfs /home/skeptics` in `TestDockerImageSanity`; relative `ws.Dir` paths (`.`, `./pwn`) in `hostileprobe`; recursive `0755`/`0644` chmod on `.git` fixtures; dynamic Docker arch detection; `go-version-file: go.mod` in CI `docker` job.
- **Findings disputed (if any):** None.
