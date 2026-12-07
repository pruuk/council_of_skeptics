# Running Council of Skeptics as an MCP Server (`skeptics mcp`)

`skeptics mcp` exposes Council of Skeptics as a local **Model Context Protocol (MCP)** server over `stdio` (newline-delimited JSON-RPC on `stdin`/`stdout`; all diagnostics and retry logs strictly on `stderr`). Coding agents such as Antigravity and Claude Code can call BAR and CAR reviews, preview panels without LLM calls, inspect charters, and verify provider health directly—without shelling out to ad-hoc CLI commands.

---

## 1. Exposed MCP Tools

All four tools use strict JSON Schemas (`additionalProperties: false`) and return `TextContent` blocks. Tool-level failures return `IsError: true` with a deterministic category prefix (`[canceled]`, `[timeout]`, `[busy]`, `[trust_boundary]`, `[isolation]`, `[validation]`, `[provider]`, `[internal]`) without terminating the JSON-RPC session.

| Tool | Purpose | Key Inputs | Output |
| --- | --- | --- | --- |
| `skeptics_review` | Run the full 5-stage BAR/CAR review pipeline. Emits monotonic `notifications/progress` (`1..5`) when the client provides a `progressToken`. | `targets`, `repo`, `diff`, `rules`, `task`, `mode` (`auto`/`bar`/`car`), `access` (`auto`/`inline`/`read-only`), `profile`, `provider`, `model`, `charters`, `max_reviewers`, `max_concurrency`, `timeout`, `max_retries`, `include_json` | Block 0: deduplicated 3-tier Markdown report. Block 1 (when `include_json: true`): `schema_version: 1` JSON report. |
| `skeptics_estimate` | Preview resolved mode, access policy, target kind, scope tier, matched activation signals, loaded repo charters, selected reviewers, adjudicator, and skipped reviewers with **zero LLM calls**. | `targets`, `repo`, `diff`, `rules`, `task`, `mode`, `access`, `profile`, `provider`, `model`, `charters`, `max_reviewers`, `timeout`, `max_retries` | Formatted `EstimateJSON` payload. |
| `skeptics_list_charters` | List the 12 built-in charters and (when `repo` is provided and permitted by mode/trusted config) valid CAR repo-local charters from `.skeptics/charters/*.yaml`. | `repo`, `mode` (`bar`/`car` only; `auto` is rejected), `target_kind` (`code`/`spec`) | JSON with `charters` array (`id`, `name`, `group`, `source`, `targets`, `key_question`, `activation_signals`). |
| `skeptics_probe` | Verify provider connectivity, isolation flags, and structured JSON output in `bar` or `car` mode. Never loads repo-local `skeptics.yaml`. | `mode` (`bar` default or `car`; `auto` is rejected), `profile`, `provider`, `model`, `timeout`, `max_retries` | JSON (`status`, `mode`, `provider`, `model`, `delivery`, `nonce_verified`, `duration_ms`). |

---

## 2. Startup Flags & Security Model

```text
skeptics mcp [--config <path>] [--root <dir> ...] [--max-concurrent-reviews <N>]
```

- **`--config <path>`**: Optional trusted YAML config file pinned at server startup. Validated upfront via Phase-1 trusted config loading (`AllowRepoConfig: false`) before accepting MCP requests. Never exposed as an MCP tool argument.
- **`--root <dir>` (repeatable)**: Optional allowlist of host directories. Each root is canonicalized (resolving symlinks and Windows NTFS junctions) and verified to exist at startup. When active:
  - Every explicit tool path (`repo`, `targets`, `rules`) must resolve inside at least one configured `--root` and is rewritten to its canonical absolute path before staging.
  - Lexical out-of-root paths and symlink/junction escapes fail closed with `[trust_boundary]` without leaking resolved host paths.
  - When `repo` is omitted and the call resolves to CAR or specifies `diff`, the server verifies that its current working directory is inside `--root` (pure BAR spec reviews succeed even when CWD is outside `--root`, such as Docker `WORKDIR /tmp`).
- **`--max-concurrent-reviews <N>`**: Optional cap on simultaneous `skeptics_review` tool calls. Default `0` means unlimited (allowing multiple agents/projects to run concurrently); when `N > 0` and `N` reviews are active, additional `skeptics_review` calls fail fast with `[busy]` while `skeptics_estimate`, `skeptics_list_charters`, and `skeptics_probe` remain responsive.

### Trust Boundaries & Belt-and-Suspenders Guards
- **Read-only on the host:** File-writing and host-path escape CLI flags (`config`, `task_file`, `max_inline_bytes`, `out`, `json_out`, `keep_stage`, `fail_on`) are omitted from all MCP tool schemas and rejected at runtime (`additionalProperties: false`).
- **Bounded caller overrides:** To limit resource exhaustion from prompt-injected callers, MCP tool overrides are bounded to `max_concurrency` in `[1, 16]`, `max_reviewers` in `[1, 20]`, `max_retries` in `[0, 5]`, and `timeout` in `(0, 30m]`. Bare `provider: "cli"` is rejected (define a `provider: cli` profile in trusted `--config` instead).
- **Stdout purity:** `internal/service` never accepts a `stdout` writer, and `cmd/skeptics/main.go` redirects process-global `os.Stdout` to `os.Stderr` for `skeptics mcp` while passing the real `stdout` exclusively to `mcp.IOTransport`.
- **Provider credential scoping:** Pass only the provider credentials needed for your configured providers (e.g. `CLAUDE_CODE_OAUTH_TOKEN`, `OLLAMA_HOST`, or a read-only mounted auth directory). Built-in `claude` and `gemini` adapters strip pay-as-you-go `ANTHROPIC_API_KEY` / `GEMINI_API_KEY` from reviewer subprocesses.

---

## 3. Client Configuration Examples

### Antigravity

Add a `skeptics` entry to your Antigravity MCP configuration (e.g. `~/.gemini/antigravity/mcp_config.json`):

```json
{
  "mcpServers": {
    "skeptics": {
      "command": "skeptics",
      "args": [
        "mcp",
        "--root",
        "/path/to/your/workspace"
      ]
    }
  }
}
```

On Windows, use the full path to `skeptics.exe` (or ensure it is on `PATH`) and forward slashes or escaped backslashes for `--root`:

```json
{
  "mcpServers": {
    "skeptics": {
      "command": "skeptics.exe",
      "args": [
        "mcp",
        "--root",
        "C:/path/to/your/workspace"
      ]
    }
  }
}
```

### Claude Code

Register `skeptics` as a stdio MCP server via the Claude Code CLI:

```bash
claude mcp add --transport stdio skeptics -- \
  skeptics mcp --root /path/to/your/workspace
```

Or add it directly to `.mcp.json` (project-scoped) or `~/.claude.json`:

```json
{
  "mcpServers": {
    "skeptics": {
      "command": "skeptics",
      "args": [
        "mcp",
        "--root",
        "/path/to/your/workspace"
      ]
    }
  }
}
```

---

## 4. Dockerized Stdio MCP

You can run `skeptics mcp` inside the hardened Linux container image from [docs/docker.md](docker.md):

```bash
docker run -i --rm --init --read-only \
  --tmpfs /tmp:rw,noexec,nosuid,size=256m \
  --tmpfs /home/skeptics:rw,noexec,nosuid,size=64m \
  --cap-drop=ALL --security-opt=no-new-privileges \
  -v "${PWD}:/workspace:ro" \
  skeptics:latest mcp --root /workspace --max-concurrent-reviews 1
```

As an MCP client JSON config (replace `/path/to/repo` with your absolute host repo path; add `-e OLLAMA_HOST=http://host.docker.internal:11434 --add-host=host.docker.internal:host-gateway` or `-e CLAUDE_CODE_OAUTH_TOKEN` / auth bind mounts as needed per [docs/docker.md](docker.md)):

```json
{
  "mcpServers": {
    "skeptics-docker": {
      "command": "docker",
      "args": [
        "run", "-i", "--rm", "--init", "--read-only",
        "--tmpfs", "/tmp:rw,noexec,nosuid,size=256m",
        "--tmpfs", "/home/skeptics:rw,noexec,nosuid,size=64m",
        "--cap-drop=ALL",
        "--security-opt=no-new-privileges",
        "-v", "/path/to/repo:/workspace:ro",
        "skeptics:latest",
        "mcp",
        "--root", "/workspace",
        "--max-concurrent-reviews", "1"
      ]
    }
  }
}
```

### Important Docker MCP Caveats
- **Never pass `-t` / `--tty`:** Always use `-i` (interactive stdin) without `-t`. Allocating a TTY injects control sequences / CRLF translation that corrupts JSON-RPC framing over `stdout`.
- **Always pass `--root /workspace` and `--max-concurrent-reviews 1`:** Container `WORKDIR` is `/tmp`. Passing `--root /workspace` prevents tools from staging `/tmp` (including concurrent review tempdirs) or mounted credential directories. `--max-concurrent-reviews 1` prevents concurrent reviews inside a single container from sharing `/tmp` tmpfs and reviewer UID/GID.
- **Host-vs-`/workspace` path translation:** Tool calls execute inside the container, so callers must pass container paths under `/workspace` (for example, `repo: "/workspace"`, `targets: ["/workspace/docs/spec.md"]`), **not** host filesystem paths.
- **BAR mount-discipline trade-off:** Mounting the full repository at `/workspace:ro` lets one persistent MCP container serve both BAR and CAR calls (BAR still stages only the requested target file(s) into an isolated read-only evidence directory). If you require strict container-mount-level BAR isolation where the repo is never mounted into the container at all, mount only a dedicated specs/targets directory at `/workspace:ro` (for a BAR-only MCP server) or use one-shot CLI Docker invocations.
- **Helper scripts are CLI-only:** `scripts/skeptics-docker.sh` and `scripts/skeptics-docker.ps1` are designed for one-shot CLI commands (`review`, `estimate`, `probe`) and should **not** be used to launch persistent `skeptics mcp` stdio servers.
