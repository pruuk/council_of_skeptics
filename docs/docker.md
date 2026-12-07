# Running Council of Skeptics in Docker

Council of Skeptics ships as a single, hardened multi-stage Linux container image (`Dockerfile`) containing:
- Static `skeptics` binary (`/usr/local/bin/skeptics`) built from `golang:1.25-bookworm`
- `node:22-bookworm-slim` runtime with `git`, `ca-certificates`, pinned `@anthropic-ai/claude-code`, and pinned `@google/gemini-cli`
- Non-colliding unprivileged users:
  - `skeptics` (`10000:10000`, `/home/skeptics`) — default container `USER`
  - `skeptics-reviewer` (`10001:10001`, `/home/skeptics-reviewer`) — reviewer target user for UID-drop mode

The image supports two hardened isolation modes:
1. **Standard non-root mode (default):** Runs as `10000:10000` with `--read-only`, `--tmpfs /tmp:rw,noexec,nosuid`, `--cap-drop=ALL`, and `--security-opt=no-new-privileges`. BAR mounts **only** the explicit target file(s) at `/input/...:ro`; CAR mounts the repository at `/workspace:ro`.
2. **UID-drop defense-in-depth mode:** Orchestrator runs as `0:0` with minimal capabilities (`SETUID`, `SETGID`, `CHOWN`, `KILL`) and drops every reviewer subprocess permanently via pure-Go `syscall.Credential` to `10001:10001`. Staged files are owned `0:10001` (`0550`/`0440`), preventing a hostile reviewer from modifying or `chmod`-ing the staged workspace or reading `0700 root:root` orchestrator-only mounts.

---

## 1. Building the Image

```bash
docker build -t skeptics:local .
```

To override the pinned CLI versions at build time:

```bash
docker build \
  --build-arg CLAUDE_CODE_VERSION=2.1.337 \
  --build-arg GEMINI_CLI_VERSION=0.29.5 \
  -t skeptics:local .
```

Verify the build and default user:

```bash
docker run --rm --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  skeptics:local version
```

---

## 2. Quick Start with Helper Scripts

Thin fail-closed wrappers are provided for Bash/macOS/Linux/Git Bash (`scripts/skeptics-docker.sh`) and PowerShell (`scripts/skeptics-docker.ps1`).

Both scripts:
- Honor `SKEPTICS_DOCKER_IMAGE` (default: `skeptics:local`).
- Always apply `--rm --read-only --tmpfs /tmp:rw,noexec,nosuid,size=256m --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m --cap-drop=ALL --security-opt=no-new-privileges --add-host=host.docker.internal:host-gateway`.
- **Enforce BAR mount discipline:** Never mount `/workspace:ro` unless `--mode car`, `--repo`, or `--diff` is passed; reject `--mode bar` combined with `--repo` (without `--diff`).
- **Wire CAR `--repo /workspace`:** Rewrite `--repo <hostDir>` to `--repo /workspace`, and inject `--repo /workspace` if `--repo` was omitted (since container `WORKDIR` is `/tmp`).
- **Rewrite file inputs to indexed `:ro` mounts:** `--target` → `/input/01-<base>`, `--rules` → `/rules/01-<base>`, `--task-file` → `/task/task.txt`, `--config` → `/config/config.yaml` (supports both `--flag val` and `--flag=val`).
- **Protect the host repo from writes:** Reject `--out`, `--json-out`, or `--out-dir` pointing inside the host repository so the repo is never mounted `:rw`.
- Accept wrapper-only flags:
  - `--uid-drop` — enable in-container UID drop (`10001:10001`)
  - `--claude-auth <dir>` — mount host Claude auth directory `:ro`
  - `--gemini-auth <dir>` — mount host Gemini auth directory `:ro`
  - `--out-dir <dir>` — dedicated `:rw` output directory outside the host repo

### Examples (Bash)

```bash
# BAR review (mounts ONLY docs/prd.md, never the repo)
./scripts/skeptics-docker.sh review --profile ci --mode bar --target docs/prd.md

# CAR review with git diff (mounts repo :ro and injects --repo /workspace)
./scripts/skeptics-docker.sh review --profile ci --mode car --diff HEAD~1..HEAD

# Estimate panel without LLM calls
./scripts/skeptics-docker.sh estimate --profile ci --target docs/prd.md

# Probe in UID-drop mode
./scripts/skeptics-docker.sh --uid-drop probe --mode bar --provider mock

# Write report to an output directory outside the repo
mkdir -p /tmp/skeptics-out
./scripts/skeptics-docker.sh --out-dir /tmp/skeptics-out \
  review --profile ci --mode bar --target docs/prd.md --out report.md
```

### Examples (PowerShell)

```pwsh
# BAR review
.\scripts\skeptics-docker.ps1 review --profile ci --mode bar --target docs/prd.md

# CAR review with git diff
.\scripts\skeptics-docker.ps1 review --profile ci --mode car --diff HEAD~1..HEAD

# Probe in UID-drop mode
.\scripts\skeptics-docker.ps1 --uid-drop probe --mode bar --provider mock
```

---

## 3. Raw `docker run` Recipes

### BAR (Blind Artifact Review — Mount Target Only)

Never mount your repository in BAR mode. Mount only the explicit target file(s) under `/input/...:ro`:

```bash
docker run --rm --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  --add-host=host.docker.internal:host-gateway \
  -v "$(pwd)/docs/spec.md:/input/01-spec.md:ro" \
  skeptics:local review --profile ci --mode bar --target /input/01-spec.md
```

### CAR (Context-Aware Review — Read-Only Repo)

Mount the repository at `/workspace:ro` and pass `--repo /workspace` (container `WORKDIR` is `/tmp`). `skeptics` automatically scopes `git -c safe.directory=/workspace` after scanning `.git/config`, so Git 2.39+ dubious-ownership checks do not break bind-mounted host repos:

```bash
docker run --rm --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  --add-host=host.docker.internal:host-gateway \
  -v "$(pwd):/workspace:ro" \
  skeptics:local review --profile ci --mode car --repo /workspace --diff HEAD~1..HEAD
```

### `estimate` and `probe`

```bash
# Estimate (no LLM calls)
docker run --rm --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  -v "$(pwd)/docs/spec.md:/input/01-spec.md:ro" \
  skeptics:local estimate --profile ci --target /input/01-spec.md

# Probe BAR
docker run --rm --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  skeptics:local probe --mode bar --provider mock
```

---

## 4. UID-Drop Defense-in-Depth Mode

In UID-drop mode, the `skeptics` orchestrator runs as UID `0:0` with only four narrow Linux capabilities (`SETUID`, `SETGID`, `CHOWN`, `KILL`) and drops every reviewer subprocess (`claude`, `gemini`, `cli`) to `10001:10001` via Go's `syscall.SysProcAttr.Credential`:

```bash
docker run --rm --read-only \
  --user 0:0 \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m \
  --cap-drop=ALL \
  --cap-add=SETUID --cap-add=SETGID --cap-add=CHOWN --cap-add=KILL \
  --security-opt=no-new-privileges \
  --add-host=host.docker.internal:host-gateway \
  -e SKEPTICS_REVIEWER_UID=10001 \
  -e SKEPTICS_REVIEWER_GID=10001 \
  -e SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer \
  -v "$(pwd)/docs/spec.md:/input/01-spec.md:ro" \
  skeptics:local review --profile ci --mode bar --target /input/01-spec.md
```

**How it enforces kernel isolation:**
- Staged workspaces are `lchown`-ed to `0:10001` with `0550` (dirs) / `0440` (files). The `10001` reviewer reads via group bits, receives `EACCES` on writes, and receives `EPERM` if it attempts `chmod`.
- The `0:0` orchestrator owns the workspace, so `InlinePack()` and `os.RemoveAll()` work without `CAP_DAC_OVERRIDE` or `CAP_FOWNER`.
- `CAP_KILL` allows the `0:0` orchestrator to `SIGKILL` a timed-out `10001` reviewer process group; missing `CAP_KILL` fails loudly with exit code `3` (`secerr.ErrIsolation`).
- `HOME` is forced to `SKEPTICS_REVIEWER_HOME` (`/home/skeptics-reviewer`), and `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, and `SKEPTICS_REVIEWER_*` are scrubbed from reviewer subprocesses.
- Requesting `SKEPTICS_REVIEWER_UID`/`GID` without root (e.g. under default `USER skeptics`) fails closed with exit code `3`.

> **Rootless Docker caveat:** UID-drop mode requires standard Docker Engine (Linux) or Docker Desktop (Windows WSL2 / macOS VM). Rootless Docker or tightly restricted user-namespace runtimes that block `setgroups(2)` or unmapped UID transitions will reject `syscall.Credential` drops with `EPERM`. Use standard non-root mode (`USER skeptics`, `10000:10000`) on rootless Docker.

---

## 5. Host Auth Pass-Through (Linux, macOS, Windows)

Subscription CLIs (`claude`, `gemini`) store credentials differently across operating systems. Review the matrix below before mounting host auth directories.

| Provider | Linux | macOS | Windows (Docker Desktop WSL2) |
| --- | --- | --- | --- |
| **`claude`** | `~/.claude` file credentials (watch `0600` host UID; see below) | OAuth token lives in **macOS Keychain**, NOT `~/.claude` — use `claude setup-token` | OAuth token lives in **Windows Credential Manager**, NOT `~/.claude` — use `claude setup-token` |
| **`gemini`** | Mount `~/.gemini` to `<home>/.gemini:ro` (or `:rw` for token refresh) | Mount `~/.gemini` to `<home>/.gemini:ro` (or `:rw` for token refresh) | Mount `%USERPROFILE%\.gemini` to `<home>/.gemini:ro` (or `:rw` for token refresh) |
| **`ollama`** | `OLLAMA_HOST=http://host.docker.internal:11434` + `--add-host=host.docker.internal:host-gateway` | `OLLAMA_HOST=http://host.docker.internal:11434` | `OLLAMA_HOST=http://host.docker.internal:11434` |

### `:ro` vs `:rw` OAuth Token-Refresh Trade-Off
- **Read-only (`:ro`, default in helper scripts):** Safest choice. Prevents any reviewer subprocess from modifying or corrupting host auth state. If an OAuth access token expires, refresh it on the host (`claude` / `gemini`) and re-run.
- **Read-write (`:rw`):** Allows the CLI inside the container to persist refreshed OAuth tokens automatically, at the cost of allowing the reviewer process to write to the mounted auth directory. Prefer a dedicated container-only auth directory rather than your primary host home directory if you mount `:rw`.

### Linux `0600` Host-UID Caveat (Standard & UID-Drop Modes)
On Linux, `~/.claude` and `~/.gemini` files are typically mode `0600` owned by your host UID (e.g. `1000`), which container UID `10000` (`skeptics`) and UID `10001` (`skeptics-reviewer`) cannot read.
- **Standard mode workaround:** Run with `--user "$(id -u):$(id -g)"` (and matching `--tmpfs /home/skeptics:rw,nosuid,uid=$(id -u),gid=$(id -g),size=64m`), OR copy credentials into a dedicated container auth directory readable by UID `10000`.
- **UID-drop mode workaround:** Copy the required credential files into a dedicated directory readable by UID `10001` (`chown -R 10001:10001` or group-readable `10001`), or for `claude` pass a subscription OAuth token via `CLAUDE_CODE_OAUTH_TOKEN` (note: built-in `claude` and `gemini` adapters intentionally strip pay-as-you-go `ANTHROPIC_API_KEY` / `GEMINI_API_KEY`).

### Windows & macOS Keychain Workaround for `claude`
On macOS and Windows, `claude` stores OAuth credentials in the OS keychain rather than `~/.claude`. Bind-mounting `~/.claude` into a Linux container will not authenticate `claude`.

Use one of these workarounds:
1. **Long-lived OAuth token (`claude setup-token`):** Run `claude setup-token` on the host, export the resulting token as `CLAUDE_CODE_OAUTH_TOKEN`, and pass `-e CLAUDE_CODE_OAUTH_TOKEN` to `docker run` (the helper scripts forward `CLAUDE_CODE_OAUTH_TOKEN` automatically when set).
2. **Container-local login:** Mount a dedicated Docker volume or host directory at `/home/skeptics/.claude:rw` and run an interactive login once inside the container (`docker run -it --rm --entrypoint claude -v skeptics-claude-auth:/home/skeptics/.claude skeptics:local`), then mount `skeptics-claude-auth:/home/skeptics/.claude:ro` for reviews.

---

## 6. Connecting to Host `ollama`

`skeptics` reads `OLLAMA_HOST` directly. To reach an `ollama` daemon running on your host machine:

```bash
# Linux / macOS
OLLAMA_HOST=http://host.docker.internal:11434 \
  ./scripts/skeptics-docker.sh probe --mode bar --provider ollama --model qwen2.5-coder:7b
```

```pwsh
# Windows PowerShell
$env:OLLAMA_HOST = 'http://host.docker.internal:11434'
.\scripts\skeptics-docker.ps1 probe --mode bar --provider ollama --model qwen2.5-coder:7b
```

- On **Docker Desktop (Windows / macOS)**, `host.docker.internal` resolves automatically.
- On **Linux**, pass `--add-host=host.docker.internal:host-gateway` (already included in `scripts/skeptics-docker.sh`) and ensure the host `ollama` service binds to an interface reachable from the Docker bridge (e.g. `OLLAMA_HOST=0.0.0.0:11434` on the host, firewalled to the Docker subnet).

---

## 7. Running `skeptics mcp` (MCP Stdio Server) in Docker

The same hardened image can run `skeptics mcp` over `stdio` for coding agents (Antigravity, Claude Code, etc.) using `docker run -i --rm --init` (never `-t`), `--root /workspace`, and `--max-concurrent-reviews 1`. Do **not** use `scripts/skeptics-docker.sh` / `.ps1` for persistent MCP stdio servers.

See [docs/mcp.md](mcp.md) for copy-paste Docker MCP commands, client JSON configs, path-translation notes (`/workspace`), and BAR mount-discipline guidance.
