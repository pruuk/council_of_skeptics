# Spec: M5 — Single-Container Docker Packaging & Isolation Verification

- **Issue / Epic:** `#6` (Parent: `#1`)
- **Status:** `Approved`
- **Go Module:** `github.com/pruuk/council_of_skeptics`

## 1. Intent
Package Council of Skeptics into a single, hardened `docker run` container image with both **mount-level** and **in-container kernel UID-drop** isolation, document host auth pass-through for subscription CLIs (`claude`, `gemini`) and local `ollama`, and prove BAR, CAR, and UID-drop isolation invariants automatically in both local tests and GitHub Actions CI.

## 2. Verified Facts
- **Local Docker:** `Docker 29.9.3` (`linux/x86_64`) is running locally, enabling real container builds and isolation test execution.
- **GitHub Actions CI (`.github/workflows/ci.yml`):** Currently runs a `test` job on `[ubuntu-latest, windows-latest]` (`go vet ./...`, `go test -race ./...`). `ubuntu-latest` includes Docker and runs as host UID `1001` (`runner`).
- **Base image (`node:22-bookworm-slim`):** Already defines user/group `node` at UID/GID `1000:1000`; creating new users at `1000:1000` fails `docker build`. Non-colliding IDs (`10000:10000` for `skeptics`, `10001:10001` for `skeptics-reviewer`) avoid any collision.
- **M1–M4 isolation & subprocess architecture:**
  - `internal/evidence/perms_unix.go` implements `lockDownWorkspace` (`0400` files, `0500` dirs bottom-up) and `makeWritableForCleanup` (`0700`/`0600` top-down).
  - `internal/evidence/git.go` (`safeGitRunner.newCmd`) sets `GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_GLOBAL=/dev/null` and runs `scanGitConfig(canonRoot)` before invoking `git`; Debian Bookworm ships Git 2.39+ which aborts with `fatal: detected dubious ownership` on bind-mounted host repos with mismatched UIDs unless `-c safe.directory=<canonRoot>` is passed.
  - `internal/cli/probe.go` (`runProbeBAR`) currently creates its own `os.MkdirTemp` + `0500` dir directly instead of going through `internal/evidence`.
  - `internal/provider/cli_runner.go` + `proc_unix.go` spawns all headless CLI subprocesses (`claude`, `gemini`, `cli`) with `SysProcAttr{Setpgid: true}` and reaps `-pgid` via `syscall.Kill(-pid, SIGKILL)`. `baseCLIEnvAllowlist` passes through `XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`XDG_CACHE_HOME`.
  - `internal/config/load.go` and `internal/cli/bootstrap.go` read `OLLAMA_HOST` and pass it via `OllamaConfig.Host` (reachable from Docker Desktop via `http://host.docker.internal:11434` and on Linux via `--add-host=host.docker.internal:host-gateway`).
- **Linux kernel DAC & capability invariants for UID drop:**
  - Under `--cap-drop=ALL`, UID `0` has NO implicit DAC or signal bypass.
  - Keeping staged files owned by **`0:reviewerGID`** (`root:10001`) with permissions **`0550`** (dirs) / **`0440`** (files) means: (a) the dropped reviewer (`10001:10001`) reads via group bits, gets **`EACCES`** on write, AND gets **`EPERM`** on `chmod` (not the owner!); and (b) the UID `0` orchestrator owns `ws.Dir`, so `InlinePack()`, `makeWritableForCleanup()`, and `os.RemoveAll()` all work without `CAP_DAC_OVERRIDE` or `CAP_FOWNER`.
  - Signaling a UID `10001` child process group from UID `0` (`syscall.Kill(-pid, SIGKILL)`) requires **`CAP_KILL`**.
  - Minimal UID-drop capability set: **`--cap-drop=ALL --cap-add=SETUID --cap-add=SETGID --cap-add=CHOWN --cap-add=KILL --security-opt=no-new-privileges`**.

## 3. Prior Art & Unification Plan
- **New tiny leaf package `internal/procutil`:** Holds `ReviewerCredential`, `ReviewerCredentialFromEnv()`, and injectable `LookupReviewerCredential(getenv, geteuid)` (imports only `internal/secerr` and stdlib) — shared by `internal/evidence` and `internal/provider` with zero circular imports and zero pollution of `internal/secerr`.
- **Reuse `internal/evidence/perms_unix.go` & add `evidence.StageEmptyReadOnly()`:** Extend `lockDownWorkspace` to apply `0:reviewerGID` + `0550`/`0440` when UID drop is active (and `0500`/`0400` otherwise). Extract `evidence.StageEmptyReadOnly()` and reuse it in `internal/cli/probe.go` (`runProbeBAR`) so BAR probes inherit identical UID-drop ownership and cleanup.
- **Reuse `internal/evidence/git.go`:** Pass `-c safe.directory=<canonRoot>` in `safeGitRunner.newCmd` strictly after `scanGitConfig(canonRoot)` succeeds (scoped to `canonRoot`, never `*`), fixing Docker `:ro` bind-mount dubious-ownership errors for all CAR diffs and `git ls-files`.
- **Reuse `internal/provider/proc_unix.go` & `cli_runner.go`:** Wire `procutil.LookupReviewerCredential` into `runCLISubprocess` / `proc_unix.go` (`SysProcAttr.Credential`), automatically granting kernel UID-drop isolation to `claude`, `gemini`, and `cli`.
- **Reuse M4 `CustomCLIProvider` (`cli`) for automated hostile Docker isolation tests:** Cross-compile a tiny standalone Linux Go binary (`test/docker/hostileprobe`) mounted at `/probe/hostile:ro` with trusted config `/config/hostile.yaml:ro` to actively test real kernel `ENOENT`/`EROFS`/`EACCES`/`EPERM` enforcement inside the built Docker image.

## 4. User Rulings
- **Q:** What should be baked into the single M5 Docker image? → **Ruling:** Batteries-included single image: Go `skeptics` binary + `git` + Node 22 + `@anthropic-ai/claude-code` + `@google/gemini-cli` (ready for `claude`, `gemini`, `ollama`, `cli`, `mock`).
- **Q:** How should BAR/CAR container isolation be enforced and verified in M5? → **Ruling:** Hardened container runtime (`--read-only --tmpfs /tmp --cap-drop=ALL --security-opt=no-new-privileges`) + mount-only-target discipline for BAR (documented + thin helper scripts) + **in-container UID drop for reviewer subprocesses** + automated Docker isolation tests using a hostile probe CLI.
- **Q:** Should GitHub Actions CI build the Docker image and run the automated isolation tests? → **Ruling:** Yes — add a `docker` job on `ubuntu-latest` in `.github/workflows/ci.yml` that builds the image and runs the automated BAR/CAR isolation tests on every push/PR.

## 5. What the User Gets
1. **Single Multi-Stage `Dockerfile` + `.dockerignore`:**
   - **Builder stage (`golang:1.25-bookworm`):** Compiles static/native Linux `skeptics` binary (`CGO_ENABLED=0`) cleanly.
   - **Runtime stage (`node:22-bookworm-slim`):** Installs `git`, `ca-certificates`, pinned `ARG CLAUDE_CODE_VERSION` (`@anthropic-ai/claude-code`) and `ARG GEMINI_CLI_VERSION` (`@google/gemini-cli`) with `npm cache clean --force`, copies `/usr/local/bin/skeptics`, creates non-colliding users `skeptics` (`10000:10000`, `/home/skeptics`) and `skeptics-reviewer` (`10001:10001`, `/home/skeptics-reviewer`), sets default non-root `USER skeptics`, and sets `ENTRYPOINT ["skeptics"]`.
   - Supports two hardened runtime modes:
     - **Standard non-root mode (default):** `docker run --rm --read-only --tmpfs /tmp:rw,noexec,nosuid,size=256m --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m --cap-drop=ALL --security-opt=no-new-privileges ...` (BAR mounts ONLY target file(s) at `/input/...:ro`; CAR mounts repo at `/workspace:ro`).
     - **UID-drop defense-in-depth mode:** `docker run --rm --user 0:0 --read-only --tmpfs /tmp:rw,noexec,nosuid,size=256m --tmpfs /home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m --cap-drop=ALL --cap-add=SETUID --cap-add=SETGID --cap-add=CHOWN --cap-add=KILL --security-opt=no-new-privileges -e SKEPTICS_REVIEWER_UID=10001 -e SKEPTICS_REVIEWER_GID=10001 -e SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer ...` — orchestrator runs as `0:0` (able to read `0700 root:root` orchestrator-only mounts and chown `ws.Dir` group to `10001`), while every reviewer subprocess drops permanently via Go `syscall.Credential` to `10001:10001`.
2. **In-Container Pure-Go UID Drop (`internal/procutil`, `internal/evidence`, `internal/provider`, `internal/cli`):**
   - Activated strictly on Unix when `SKEPTICS_REVIEWER_UID` / `SKEPTICS_REVIEWER_GID` are set (zero behavior change on Windows or normal host runs).
   - **Fail-closed guards (`secerr.ErrIsolation`, exit `3`):**
     - Partial UID/GID (one set without the other) → `ErrIsolation`.
     - Invalid, non-numeric, `<= 0`, or `> math.MaxInt32` (blocking UID/GID `0` AND `0xFFFFFFFF` silent `lchown` no-op!) → `ErrIsolation`.
     - `SKEPTICS_REVIEWER_HOME` set to empty/whitespace, relative path, or `/root` (or `/root/...`) → `ErrIsolation`.
     - Unix `geteuid() != 0` when UID drop is requested → `ErrIsolation` (never silently skipping privilege drop!).
     - Windows when UID drop is requested → `ErrIsolation`.
   - When active:
     - `evidence.Stage` and `evidence.StageEmptyReadOnly` verify parent temp dir (`filepath.Dir(wsDir)`) is traversable (never `chmod /tmp`), recursively `os.Lchown` staged files/dirs and `ws.Dir` to `(0, cred.GID)` and lock permissions to **`0550`** (dirs) / **`0440`** (files).
     - `CLIRunner` (`cli_runner.go` + `proc_unix.go`) sets `SysProcAttr.Credential = &syscall.Credential{Uid: cred.UID, Gid: cred.GID, Groups: []uint32{cred.GID}}`, sets `HOME` to `cred.Home` (defaulting to `/home/skeptics-reviewer` when `SKEPTICS_REVIEWER_HOME` is unset, never `/root`), and scrubs `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME` so no `/root/...` paths leak to the dropped reviewer.
3. **Fail-Closed Cross-Platform Helper Scripts (`scripts/skeptics-docker.sh` & `scripts/skeptics-docker.ps1`):**
   - Construct hardened `docker run` invocations (`--read-only`, `--tmpfs /tmp:rw,noexec,nosuid,size=256m`, `--cap-drop=ALL`, `--security-opt=no-new-privileges`, `--add-host=host.docker.internal:host-gateway`).
   - **Fail-closed BAR mount discipline:** Never mounts `/workspace:ro` unless CAR is explicitly requested (`--mode car`, `--repo`, or `--diff`). Rejects `--mode bar` combined with `--repo` (unless `--diff` is passed, matching M1/M2 semantics) so BAR never accidentally mounts the repo tree.
   - **Full path rewriting & collision safety:** Handles both `--flag val` and `--flag=val`, resolves relative paths to absolute paths, mounts repeatable `--target` at `/input/01-<base>`, `/input/02-<base>` (`:ro`), repeatable `--rules` at `/rules/01-<base>` (`:ro`), `--task-file` at `/task/task.txt:ro`, `--config` at `/config/config.yaml:ro`. Rejects `--out`/`--json-out` pointing inside the host repo (or uses stdout / dedicated `--out-dir` `:rw` mount outside the repo) so the host repo is never mounted read-write.
4. **Comprehensive Docker & Host Auth Documentation (`docs/docker.md`):**
   - Exact `docker build` and `docker run` recipes for BAR, CAR, `estimate`, `probe`, and UID-drop mode (noting standard Docker daemon / Docker Desktop WSL2 requirement vs. rootless Docker `setgroups` caveat).
   - Honest host auth pass-through matrix across **Linux**, **macOS**, and **Windows**:
     - Directory-level auth mounts (`~/.gemini`, `~/.claude`) explaining `:ro` vs `:rw` OAuth token-refresh trade-offs and the Linux `0600` host-UID caveat under UID-drop mode.
     - Windows/macOS OS-keychain caveat for `claude` with the `claude setup-token` / container-local login workaround.
     - `ollama`: `OLLAMA_HOST=http://host.docker.internal:11434` (+ `--add-host=host.docker.internal:host-gateway` on Linux).
5. **Automated Container Isolation Verification Suite (`test/docker/isolation_test.go`, `//go:build docker`):**
   - Cross-compiles `test/docker/hostileprobe` (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64`), mounts it at `/probe/hostile:ro` with trusted `--config /config/hostile.yaml:ro` (keeping `/tmp` strictly `noexec`), `os.Chmod`s host fixture dirs to `0o755` and files to `0o644` (ensuring portability on both Windows Docker Desktop and non-root `ubuntu-latest` UID `1001`), and runs 6 automated container tests:
     1. **Image sanity:** `skeptics version`, `git --version`, `claude --version`, `gemini --version`, and `skeptics review --profile ci --mode bar --target /input/target.md` under `--read-only --cap-drop=ALL --security-opt=no-new-privileges`.
     2. **BAR mount isolation (standard non-root):** Host repo has `docs/target.md` + `secret_impl.go`; only `docs/target.md` is mounted at `/input/target.md:ro`. Hostile probe verifies `secret_impl.go` and `/workspace` return `ENOENT`, writing `/input` or `ws.Dir` or `/` fails (`EROFS`/`EACCES`), and reading staged `ws.Dir` succeeds.
     3. **BAR UID-drop isolation (`SKEPTICS_REVIEWER_UID=10001`, `SKEPTICS_REVIEWER_GID=10001`):** Uses a tiny test-only image layer (`FROM $IMAGE`) creating a real `0700 root:root` `/orchestrator-only/secret.txt` inside the container (portable across Windows Docker Desktop AND non-root `ubuntu-latest`!). Hostile probe proves `os.Getuid() == 10001`, reading `/orchestrator-only/secret.txt` returns `EACCES`, `os.Chmod(wsDir, 0o700)` returns **`EPERM`**, writing to `ws.Dir` returns `EACCES`, and reading staged files in `ws.Dir` succeeds (plus `skeptics probe --mode bar` succeeds under UID-drop mode!).
     4. **UID-drop timeout & process-tree kill (`CAP_KILL`):** Hostile probe sleeps past `--timeout 2s` under UID-drop mode; verifies orchestrator kills the UID `10001` process group cleanly and exits promptly (no hang/EPERM).
     5. **CAR read-only + git dubious-ownership isolation (`--read-only`, `/workspace:ro`):** Mounts a real `.git` repository with a commit; verifies `skeptics review --mode car --diff HEAD~1..HEAD` succeeds without `dubious ownership` errors, hostile probe reads staged files cleanly, and mutating `/workspace` or `ws.Dir` fails (`EROFS`/`EACCES`).
     6. **Fail-closed non-root UID-drop guard:** Running default `USER skeptics` (`10000`) with `SKEPTICS_REVIEWER_UID=10001` exits with code **`3`** (`secerr.ErrIsolation`).
   - Wired into `.github/workflows/ci.yml` as a `docker` job on `ubuntu-latest` (`timeout-minutes: 15`, BuildKit GHA layer caching via `docker/setup-buildx-action` + `docker/build-push-action`, passing `SKEPTICS_DOCKER_IMAGE` to `go test -tags=docker -v ./test/docker/...`, plus smoke-testing `scripts/skeptics-docker.sh`), and a PowerShell syntax check for `scripts/skeptics-docker.ps1` on `windows-latest`.

## 6. Design Outline

### Files & Packages Touched
- `Dockerfile`, `.dockerignore` (repo root)
- `internal/procutil/{credential.go,credential_unix.go,credential_other.go,credential_test.go,context.md}` *(new tiny leaf package)*
- `internal/evidence/{perms_unix.go,perms_windows.go,stage.go,git.go,git_test.go,stage_test.go,context.md}`
- `internal/provider/{proc_unix.go,cli_runner.go,claude_test.go,context.md}`
- `internal/cli/{probe.go,context.md}`
- `scripts/{skeptics-docker.sh,skeptics-docker.ps1}`
- `docs/docker.md`
- `test/docker/{isolation_test.go,hostileprobe/main.go}`
- `.github/workflows/ci.yml`

### Package Dependency Graph (Strictly Acyclic)
- `internal/procutil` → `internal/secerr` + stdlib only.
- `internal/evidence` → `internal/procutil`, `internal/secerr`, `doublestar/v4`, stdlib.
- `internal/provider` → `internal/procutil`, `internal/secerr`, `jsonschema/v6`, `x/sys/windows`, stdlib.
- Zero cross-imports between `internal/evidence` and `internal/provider`.

### Hostile Probe Contract (`test/docker/hostileprobe/main.go`)
- Tiny standalone Go binary configured via `provider: cli` (with `mock` Adjudicator via `Profile.Roles` for `review` tests, and standalone for `probe` tests).
- Receives target paths to probe via `env_allowlist` (`PROBE_SECRET_PATH`, `PROBE_WRITE_PATH`, `PROBE_EXPECT_UID`, `PROBE_SLEEP_SEC`).
- Executes real `os.Getuid()`, `os.ReadFile`, `os.WriteFile`, `os.Chmod(wsDir, 0o700)` assertions and returns a valid Stage 2 JSON response (or probe JSON response) encoding the verified kernel error results—failing loudly if ANY isolation check unexpectedly succeeds!

## 7. Agent Post-Brainstorm Decisions
- **`0:reviewerGID` (`0550`/`0440`) ownership + `--cap-add=KILL` (replacing `10001:10001` + `CAP_FOWNER`):** Prevents a hostile UID `10001` reviewer from running `chmod 0700 .` on `ws.Dir`, allows UID `0` orchestrator `InlinePack()` and `ws.Close()` without `CAP_DAC_OVERRIDE`/`CAP_FOWNER`, and enables `proc_unix.go` `Kill()` across UID boundaries.
- **Pure-Go `syscall.SysProcAttr.Credential` instead of `gosu`:** Zero setuid helper binaries, works cleanly under `no-new-privileges`.
- **Non-colliding container UIDs `10000:10000` (`skeptics`) and `10001:10001` (`skeptics-reviewer`):** Avoids `node:22-bookworm-slim`'s pre-existing `node` (`1000:1000`).
- **Tiny shared leaf package `internal/procutil`:** Shares `LookupReviewerCredential` across `internal/evidence` and `internal/provider` cleanly.
- **Scoped `-c safe.directory=<canonRoot>` in `safeGitRunner.newCmd`:** Fixes Git 2.39+ dubious-ownership failures on bind-mounted `:ro` repos inside Docker (only after `scanGitConfig(canonRoot)` succeeds).
- **Test-only derived Docker layer + cross-compiled Go `hostileprobe` binary:** Makes `test/docker/isolation_test.go` 100% portable across Windows Docker Desktop AND non-root `ubuntu-latest` CI without CRLF or NTFS permission issues.

## 8. Scope / Out of Scope
- **In scope (M5):**
  - Multi-stage batteries-included `Dockerfile` (pinned `claude` + `gemini` CLI versions, `skeptics` `10000:10000`, `skeptics-reviewer` `10001:10001`) + `.dockerignore`.
  - Pure-Go Unix UID-drop support (`internal/procutil`, `internal/evidence`, `internal/provider`, `internal/cli/probe.go`) + scoped `git safe.directory` fix.
  - Fail-closed helper scripts (`scripts/skeptics-docker.sh`, `scripts/skeptics-docker.ps1`) and host auth / Docker guide (`docs/docker.md`).
  - Automated `//go:build docker` isolation test suite (`test/docker/isolation_test.go` + `hostileprobe`).
  - GitHub Actions `docker` CI job on `ubuntu-latest` (with BuildKit GHA cache) + PowerShell script syntax check on `windows-latest`.
- **Out of scope (deferred to M6 / post-v1):**
  - MCP server mode (M6).
  - Publishing prebuilt images to GHCR/Docker Hub (post-v1).
  - Windows native containers (Linux container image only; runs on Windows via Docker Desktop WSL2).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Strictly acyclic package graph (`go vet ./...`).
  - `procutil.LookupReviewerCredential`: rejects partial UID/GID, `<= 0`, `> math.MaxInt32` (blocking `0xFFFFFFFF`), non-numeric, invalid/relative/`/root` `SKEPTICS_REVIEWER_HOME`, `geteuid() != 0`, and Windows — all returning `secerr.ErrIsolation` (exit `3`).
  - `evidence.Stage` / `StageEmptyReadOnly`: verifies parent temp dir traversability (never `chmod /tmp`), sets `0:reviewerGID` + `0550`/`0440` when UID drop active; `safeGitRunner` scopes `-c safe.directory=<canonRoot>` strictly after `scanGitConfig`.
  - `cli_runner.go`: overrides `HOME` to `cred.Home` (default `/home/skeptics-reviewer`) and scrubs `XDG_*` when UID drop active.
  - `Dockerfile`: pinned `ARG CLAUDE_CODE_VERSION` & `ARG GEMINI_CLI_VERSION`, non-root default `USER skeptics` (`10000:10000`).
- **Tests:**
  - `internal/procutil`: unit tests via injectable `LookupReviewerCredential(getenv, geteuid)` covering disabled, valid UID/GID + default/custom HOME, partial UID/GID, `0`, negative, `4294967295` (`MaxUint32`), `math.MaxInt32+1`, invalid/relative/`/root` HOME, `geteuid != 0`, and Windows.
  - `internal/evidence`: `safeGitRunner` passes `-c safe.directory=<canonRoot>`; `StageEmptyReadOnly` creates, locks, and cleans up cleanly.
  - `internal/provider`: `filterCLIEnv` overrides `HOME` and scrubs `XDG_*` when UID drop active; fails closed with `ErrIsolation` on invalid credential.
  - `test/docker/isolation_test.go` (`//go:build docker`): all 6 container tests (image sanity, BAR mount isolation, BAR UID-drop + `chmod` `EPERM` + `probe --mode bar`, UID-drop timeout/`CAP_KILL`, CAR read-only + real `.git` `--diff`, non-root + `SKEPTICS_REVIEWER_UID` → exit `3`), plus `scripts/skeptics-docker.sh` smoke test in CI `docker` job and PowerShell parser check on `windows-latest`.

## 10. Definition of Done

M5 is done when a user can build and run Council of Skeptics in a single hardened Docker container for both BAR and CAR reviews, with verified kernel-level isolation and clear host auth instructions:

### User-Facing Outcomes (Must Be Observable & Verified)
- [ ] **Single `docker build` + `docker run` works cleanly:** `docker build -t skeptics:local .` builds a reproducible non-root image (`10000:10000`) containing `skeptics`, `git`, `node`, pinned `claude`, and pinned `gemini`, and runs `skeptics version`, `skeptics estimate`, and `skeptics review --profile ci` under `--read-only --cap-drop=ALL --security-opt=no-new-privileges`.
- [ ] **BAR mount & UID-drop isolation are proven against a hostile reviewer:** Automated Docker tests prove a hostile reviewer cannot read unmounted host repo files (`ENOENT`), cannot read `0700 root:root` orchestrator-only files under UID drop (`EACCES`), cannot `chmod` `ws.Dir` (`EPERM`), cannot mutate `/input` or `ws.Dir` (`EROFS`/`EACCES`), is cleanly reaped on timeout (`CAP_KILL`), and fails closed (`exit 3`) if UID drop is requested without root.
- [ ] **CAR read-only + git isolation is proven:** Automated Docker tests prove `skeptics review --mode car --diff HEAD~1..HEAD` works on a `:ro` bind-mounted `.git` repo without `dubious ownership` errors, while mutating `/workspace` or `ws.Dir` fails (`EROFS`/`EACCES`).
- [ ] **Helper scripts & auth docs are clear and fail-closed:** `scripts/skeptics-docker.sh`, `scripts/skeptics-docker.ps1`, and `docs/docker.md` enforce BAR mount discipline, handle repeatable flags/paths safely, and document host auth pass-through (Linux/macOS/Windows, `:ro` vs `:rw` refresh caveats, Windows/macOS keychain workarounds, and host `ollama`).
- [ ] **Local Docker isolation suite & GitHub CI `docker` job pass green:** `go test -tags=docker -v ./test/docker/...` passes locally on Docker Desktop AND in GitHub Actions `ubuntu-latest` CI.

### Engineering & Release Gates
- [ ] All planned stages implemented and reviewed with zero weakened tests or guards.
- [ ] `go vet ./...`, `go test -count=1 ./...` (and `-race` in CI), cross-platform Linux build check, and `go test -tags=docker -v ./test/docker/...` pass cleanly.
- [ ] `context.md` created/updated in every touched package (`internal/procutil`, `internal/evidence`, `internal/provider`, `internal/cli`).
- [ ] GitHub CI green on `ubuntu-latest` (unit + `docker` job) and `windows-latest`, and Issue `#6` updated/closed.
