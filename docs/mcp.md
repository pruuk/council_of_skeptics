# Running Council of Skeptics as an MCP Server (`skeptics mcp`)

`skeptics mcp` exposes Council of Skeptics as a local **Model Context Protocol (MCP)** server over `stdio` (newline-delimited JSON-RPC on `stdin`/`stdout`; all diagnostics and retry logs strictly on `stderr`). Coding agents such as Antigravity and Claude Code can call BAR and CAR reviews, preview panels without LLM calls, inspect charters, and verify provider health directly—without shelling out to ad-hoc CLI commands.

---

## 1. Exposed MCP Tools

All seven tools use strict JSON Schemas (`additionalProperties: false`) and return `TextContent` blocks. Tool-level failures return `IsError: true` with a deterministic category prefix (`[canceled]`, `[timeout]`, `[busy]`, `[trust_boundary]`, `[isolation]`, `[validation]`, `[provider]`, `[internal]`) without terminating the JSON-RPC session.

| Tool | Purpose | Key Inputs | Output |
| --- | --- | --- | --- |
| `skeptics_start_review` | **(Recommended for thorough reviews)** Start an asynchronous 5-stage BAR/CAR review in the background and return a `job_id` immediately (`<1s`). Runs fast zero-LLM preflight validation (including the `512 KiB` default inline-budget check for inline-delivered reviews, or automatic sectioned-plan admission for large `kind: "copy"` manuscripts up to `4 MiB`) before acquiring a concurrency slot or issuing a `job_id`, failing fast with `[validation]` if primary evidence or sectioned budgets exceed limits. Under `mode: "auto"`, passing `repo` with spec/plan `targets` automatically activates **Plan CAR** (`target_kind: "spec"`, `mode: "car"`). Pass `kind: "copy"` for editorial/prose copy reviews (isolated editorial charters + editorial rubrics; pass story bibles or style guides in `rules`; optional `section_bytes` in `4096..393216` overrides automatic section sizing). For CAR reviews of planned work, pass the plan/spec path(s) in `rules` to check implementation against the plan; use optional `focus_paths` (CAR only, max 200 repo-relative paths) to prioritize specific files or directories in Tier 1. | Same inputs as `skeptics_review` (`targets`, `repo`, `diff`, `rules`, `focus_paths`, `exclude_globs`, `task`, `mode`, `kind` (`auto`/`code`/`spec`/`copy`, default `auto`), `access`, `profile`, `provider`, `model`, `charters`, `max_reviewers`, `max_concurrency`, `lite`, `timeout`, `max_retries`, `section_bytes`, `include_json`, `report_dir`) | JSON (`job_id`, `status: "running"`, `message` with explicit blocking guidance that callers are **not** notified automatically and must call `skeptics_get_review`). |
| `skeptics_get_review` | Long-poll an asynchronous review started by `skeptics_start_review` until completion, `wait_seconds` elapses, or the caller cancels (canceling a poll does **not** abort the background job). | `job_id` (required), `wait_seconds` (optional, default `45`, range `0..120`; Claude Code: stay `<= 90` to avoid host auto-backgrounding; Antigravity: up to `120`) | While running/canceling: JSON (`job_id`, `status`, `stage`, `message`, `elapsed_ms`, plus optional `completed_reviewers`, `total_reviewers`, `timed_out_reviewers`, and `next_action` while running). When completed: Block 0 Markdown report (including UTC `Completed At` in `## Run Metadata`) (+ Block 1 `schema_version: 1` JSON with `completed_at` when `include_json: true`). On failure/cancel: categorized tool error. |
| `skeptics_cancel_review` | Cancel an in-flight asynchronous review, cleanly terminating provider subprocesses and staging cleanup. Idempotent for already-finished jobs. | `job_id` (required) | JSON (`job_id`, `status`: `"canceled"`, `"canceling"`, `"completed"`, or `"failed"`). |
| `skeptics_review` | Run the full 5-stage BAR/CAR review pipeline synchronously. Emits monotonic `notifications/progress` (`1..5`) when the client provides a `progressToken`. Best for quick/small reviews; prefer `skeptics_start_review` + `skeptics_get_review` for thorough multi-reviewer reviews. | `targets`, `repo`, `diff`, `rules`, `focus_paths`, `exclude_globs`, `task`, `mode` (`auto`/`bar`/`car`), `kind` (`auto`/`code`/`spec`/`copy`, default `auto`), `access` (`auto`/`inline`/`read-only`), `profile`, `provider`, `model`, `charters`, `max_reviewers`, `max_concurrency`, `lite`, `timeout`, `max_retries`, `section_bytes` (`4096..393216`, `kind: "copy"` only), `include_json`, `report_dir` | Block 0: deduplicated 3-tier Markdown report (including UTC `Completed At` in `## Run Metadata`). Block 1 (when `include_json: true`): `schema_version: 1` JSON report (including `completed_at`). |
| `skeptics_estimate` | Fast **zero-LLM preflight** check: stages the workspace with zero LLM calls to preview resolved mode (including Plan CAR when `repo` is provided with spec/plan `targets` under `mode: "auto"`), access policy, target kind, scope tier, matched activation signals with redacted `signal_contexts`, loaded repo charters, selected reviewers, adjudicator, skipped reviewers, optional `sectioned` work-breakdown plan (for large `kind: "copy"` manuscripts, omitted on single-pass runs), and staging/timeout `warnings` (including unmatched valid `focus_paths` warnings; invalid `focus_paths` or budget overflows fail the call with a `[validation]` or `[trust_boundary]` error). | `targets`, `repo`, `diff`, `rules`, `focus_paths`, `exclude_globs`, `task`, `mode`, `kind` (`auto`/`code`/`spec`/`copy`, default `auto`), `access`, `profile`, `provider`, `model`, `charters`, `max_reviewers`, `lite`, `timeout`, `max_retries`, `section_bytes` (`4096..393216`, `kind: "copy"` only) | Formatted `EstimateJSON` payload. |
| `skeptics_list_charters` | List the 19 built-in charters (12 code/spec + 7 editorial copy) and (when `repo` is provided and permitted by mode/trusted config) valid CAR repo-local charters from `.skeptics/charters/*.yaml`. | `repo`, `mode` (`bar`/`car` only; `auto` is rejected), `target_kind` (`code`/`spec`/`copy`) | JSON with `charters` array (`id`, `name`, `group`, `source`, `targets`, `key_question`, `activation_signals`). |
| `skeptics_probe` | Verify provider connectivity, isolation flags, and structured JSON output in `bar` or `car` mode. Never loads repo-local `skeptics.yaml`. | `mode` (`bar` default or `car`; `auto` is rejected), `profile`, `provider`, `model`, `timeout`, `max_retries` | JSON (`status`, `mode`, `provider`, `model`, `delivery`, `nonce_verified`, `duration_ms`). |

### Recommended Async Review Workflow (`start` / `get` / `cancel`)

Thorough multi-reviewer BAR/CAR reviews on large plans or codebases routinely take 3–15+ minutes, which exceeds hard MCP host tool-call deadlines (such as Antigravity's 3-minute per-call timeout). Coding agents should use the async job workflow instead of synchronous `skeptics_review`:

1. *(Optional preflight)* Call **`skeptics_estimate`** first as a fast zero-LLM preflight check to verify resolved mode, scope tier, activation signals, inline budget (`512 KiB` default for inline-delivered reviews), and selected reviewers before launching a full review.
2. Call **`skeptics_start_review`** with the desired review inputs → runs zero-LLM preflight validation (failing fast with `[validation]` and an exact per-role byte breakdown if primary evidence exceeds the inline budget, without issuing a dead `job_id`) and returns `{"job_id": "rev_...", "status": "running", "message": "..."}` in `<1s`. **Callers are NOT notified automatically when the job finishes**—immediately proceed to step 3 and call `skeptics_get_review` rather than ending the turn. For CAR reviews of planned work, pass the plan or spec path(s) in `rules` so reviewers can verify intentional-by-plan behavior against the implementation. When `timeout` is omitted (and not pinned in trusted config), non-`mock` per-provider-call timeouts automatically scale by detected scope tier: **`3m` (`small`)**, **`5m` (`standard`)**, and **`10m` (`large`)** (max override `30m`).
3. Loop on **`skeptics_get_review`** with `job_id` (default `wait_seconds: 45`, max `120`; for **Claude Code**, stay `<= 90` to avoid host auto-backgrounding; for **Antigravity**, up to `120`; clients with shorter request limits should pass a smaller value) → receives live stage progress (`stage1`–`stage4`), `elapsed_ms`, structured `completed_reviewers`/`total_reviewers`/`timed_out_reviewers` counts, and a `next_action` hint while running, and returns the full Markdown (with UTC `Completed At` in `## Run Metadata`) (+ optional JSON with `completed_at`) report as soon as the job finishes.
4. Call **`skeptics_cancel_review`** with `job_id` at any time if you need to abort the in-flight review cleanly (disconnecting the MCP client also cancels all running jobs and waits for cleanup before exit).

Finished jobs are retained in memory for up to 1 hour (capped at 32 finished jobs, evicted oldest-first).

### Low-Token Lite Mode (`lite: true` / `--lite`)

Pass `lite: true` on `skeptics_start_review`, `skeptics_review`, or `skeptics_estimate` (or `--lite` on CLI `skeptics review` / `skeptics estimate`) to reduce token consumption and latency in a single flag:

- **Panel Cap:** When `max_reviewers` and explicit `charters` are omitted, caps the panel to `min(cfg.max_reviewers, 3)` (never raising a smaller configured cap such as `1` or `2`). Explicit `max_reviewers` or explicit `charters` remain respected.
- **Stage 3 Skip:** Skips Stage 3 anonymized cross-challenge in both single-pass and sectioned copy reviews (`N + 1` vs `2N + 1` single-pass calls — `4` vs `13` at defaults, **~70% fewer calls**; `7` vs `13` with `lite: true` and `max_reviewers: 6`, ~46% fewer). Stage 4 is explicitly notified that Stage 3 was intentionally skipped, `CoverageAudit.BlindSpots` records the skip, and `## Run Metadata` prints `- **Lite Mode:** true (Stage 3 skipped)`.
- **Cheaper Provider Defaults & `lite_model`:** Automatically resolves cheaper models per provider (`claude → sonnet`, `gemini → gemini-2.5-flash`; `ollama`/`mock`/`custom_cli` remain unchanged). Customize per profile or per role in trusted `config.yaml` via `lite_model`:

```yaml
profiles:
  daytime:
    provider: claude
    model: opus
    lite_model: haiku
    roles:
      adjudicator:
        model: opus
        lite_model: sonnet
```

Explicit `model` overrides take precedence on unpinned roles (same-provider guarded). In `--lite` mode, deliberate per-role `role.model` pins are preserved even when `--model` is passed (use `role.lite_model` to override a pinned role in lite mode). `skeptics_estimate` / `cli estimate --lite` surfaces `lite`, `skip_stage3`, resolved `model`, any differing `role_models`, and exact sectioned `worst_case_attempts` excluding Stage 3.

### Editorial / Copy Review Example (`kind: "copy"`)

Pass `kind: "copy"` on `skeptics_start_review`, `skeptics_review`, or `skeptics_estimate` to activate the isolated editorial charters (4 Core + up to 2 matched Specialists) and editorial Stage 2/3/4 rubrics. Supply your story bible or house style guide in `rules` so reviewers check continuity and style-guide rules directly against the staged text:

```json
{
  "tool": "skeptics_start_review",
  "arguments": {
    "kind": "copy",
    "targets": ["/path/to/novel/chapters/ch03.md"],
    "rules": [
      "/path/to/novel/story-bible.md",
      "/path/to/novel/style-guide.md"
    ]
  }
}
```

Use `skeptics_list_charters` with `{"target_kind": "copy"}` to inspect the 7 built-in editorial charters.

### Large-Manuscript Sectioned Copy Reviews (`> 512 KiB`, up to `4 MiB`)

For whole novels or large multi-chapter manuscripts in `kind: "copy"` mode (single files `> 512 KiB`, inline payloads `> 512 KiB`, or whenever `section_bytes` is explicitly supplied and splits into `>= 2` sections), Council of Skeptics automatically activates **Sectioned Copy Orchestration** (strictly `kind: "copy"` only; `code` and `spec` retain the `512 KiB` single-file/inline fail-closed limit):

- **Deterministic Splitting & Isolation:** Manuscripts up to **`4 MiB`** (`MaxManuscriptBytes`) are deterministically split along chapter/heading → scene-break → paragraph → UTF-8 rune boundaries into up to **`24` sections** (`S1..SK`) and delivered strictly via isolated inline per-section packs (`toolsEnabled = false`). Full-coverage copy charters run across every section; `copy-commercial-viability` scopes to bookends (`S1` and `SK`) when `K > 2`; `copy-continuity-canon` and `copy-narrative-coherence` emit compact `<= 4 KiB`/section continuity ledgers synthesized in Stage 2B before global Stage 3 and Stage 4 produce a single `schema_version: 1` report.
- **Optional `section_bytes` Override:** Pass `section_bytes` in `4096..393216` (`4 KiB`–`384 KiB`, `kind: "copy"` only; rejected on `code`/`spec` or out of range with `[validation]`) to control target section size. Values above the remaining inline budget after `framing + task + rules` are clamped automatically.
- **Zero-LLM `skeptics_estimate` Breakdown & Budgets:** When sectioned mode activates, `skeptics_estimate` includes a `sectioned` object (omitted completely on single-pass runs) with `section_count`, `section_max_bytes`, `total_manuscript_bytes`, `total_stage2_invocations` (hard cap `160`), `worst_case_attempts`, `total_planned_input_bytes` (hard cap **`40 MiB`**), `sections` (line ranges and byte counts), `assignments`, and `guidance`.
  - **Effective story-bible `rules` ceiling:** Every Stage 2A, 2B, 3, and 4 call includes staged `task + rules`. Under the `40 MiB` total planned input cap and the `512 KiB` Stage 2B/3/4 synthesis admission check (`framing + task + rules + K × 4 KiB + 64 KiB <= 512 KiB`), keep combined story-bible `rules` concise (typically `<= 100 KiB` for near-`4 MiB` / `24`-section novels) so pre-launch admission succeeds before any LLM call.
- **Orchestrating-Agent Work-Breakdown Guidance:**
  1. Always call **`skeptics_estimate`** first with `kind: "copy"` to inspect `sectioned.section_count`, `total_stage2_invocations`, `worst_case_attempts`, `total_planned_input_bytes`, and `assignments`.
  2. For a full end-to-end novel review, launch **`skeptics_start_review`** with the same inputs and poll **`skeptics_get_review`** (using `max_concurrency` to tune parallelism).
  3. To narrow cost or latency on very large manuscripts, override `charters` (e.g. a focused subset including at least one full-coverage charter), tune `section_bytes`, or dispatch targeted chapter files individually.

---

## 2. Startup Flags & Security Model

```text
skeptics mcp [--config <path>] [--root <dir> ...] [--max-concurrent-reviews <N>] [--save-reports=true|false]
```

- **`--config <path>`**: Optional trusted YAML config file pinned at server startup. Validated upfront via Phase-1 trusted config loading (`AllowRepoConfig: false`) before accepting MCP requests. Never exposed as an MCP tool argument.
- **`--root <dir>` (repeatable)**: Optional allowlist of host directories. Each root is canonicalized (resolving symlinks and Windows NTFS junctions) and verified to exist at startup. When active:
  - Every explicit tool path (`repo`, `targets`, `rules`) must resolve inside at least one configured `--root` and is rewritten to its canonical absolute path before staging.
  - When `repo` is set, relative `targets` and `rules` resolve against `repo` first (preferring the repo/worktree copy on collision, falling back to the server's current working directory only if missing in `repo` with a warning in `warnings` / `### Warnings`). `--root` containment (blocking both lexical `..` traversal and symlink/junction escapes) still applies to every resolved path.
  - Lexical out-of-root paths and symlink/junction escapes fail closed with `[trust_boundary]` (including up to 5 quoted allowed `--root` directories in the remediation hint) without leaking resolved host paths.
  - When `repo` is omitted and the call resolves to CAR or specifies `diff`, the server verifies that its current working directory is inside `--root` (pure BAR spec reviews succeed even when CWD is outside `--root`, such as Docker `WORKDIR /tmp`).
- **`--max-concurrent-reviews <N>`**: Optional cap on simultaneous review executions shared across both synchronous `skeptics_review` calls and background `skeptics_start_review` jobs. Default `0` means unlimited (subject to an internal safety cap of `16` simultaneous active async jobs); when `N > 0` and `N` reviews are active, additional review starts fail fast with `[busy]` while `skeptics_get_review`, `skeptics_cancel_review`, `skeptics_estimate`, `skeptics_list_charters`, and `skeptics_probe` remain responsive.
- **`--save-reports` (default `true`)**: Automatically saves completed Markdown review reports (from both async and sync reviews) to a server-derived timestamped file at `<target-dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` (multi-target reviews use `<first-stem>-plus-<N>-<YYYYMMDD-HHMMSS>.md` in the first target's directory; diff-only reviews use `<repo>/skeptics-reviews/diff-<timestamp>.md`).
  - **Optional `report_dir` override:** Callers of `skeptics_start_review` or `skeptics_review` may pass `report_dir` to write `<stem>-<YYYYMMDD-HHMMSS>.md` directly inside a chosen directory (with no nested `skeptics-reviews/` folder). Relative `report_dir` paths are resolved against `repo` (if `repo` is omitted, relative `report_dir` is rejected with `[validation]`; pass an absolute path inside `--root`). When `--root` is active, `report_dir` must resolve inside an allowed root; when `--root` is unset, `report_dir` must resolve inside `repo` (`[trust_boundary]` otherwise). Passing `report_dir` when `--save-reports=false` is rejected fail-closed with `[validation]`.
  - Writes are strictly confined via `os.OpenRoot` with per-segment `Lstat` checks at both prepare time and write time (rejecting symlinks, NTFS junctions/reparse points, non-directories, and missing grandparent trees; allowing a single non-existent leaf directory to be created concurrently-safely) and use `O_CREATE|O_EXCL` so existing reports are never overwritten (appending `-2`, `-3`, ... on same-second collisions).
  - The on-disk `.md` file always contains the **full** pure Markdown report (including UTC `Completed At` in `## Run Metadata`).
  - **Lean inline MCP summary (`> 24 KiB`):** When `--save-reports=true` and the report is durably written to disk, if the full inline response (`> Saved report: \`<abs-path>\`\n\n` + full Markdown) fits within **`24 KiB`** (`MaxInlineMCPReportBytes`), the full Markdown is returned inline unchanged. If it exceeds **`24 KiB`**, both `skeptics_review` and `skeptics_get_review` return a strictly `<= 24 KiB` lean inline summary (saved-path banner citing full byte size + `## Run Metadata`, byte-budgeted `### Warnings`, `## Panel Snapshot`, and capped `## Triage Summary` rows with `... (N more in saved report)` notices) so MCP host tool-result limits never spill or truncate the response—read the saved `.md` file on disk for complete Findings, Concerns, Observations, and Coverage Audit bodies.
  - **Shared-filesystem assumption & opt-out:** `--save-reports=true` assumes the MCP client and server share local filesystem read access (standard local `stdio` MCP). For sandboxed/remote clients or read-only containers that cannot read the server's saved `.md` file, pass `--save-reports=false` to disable both disk writes and lean inline truncation (always returning the full Markdown inline).
  - Saving is best-effort with zero silent data loss: if the target filesystem is read-only or a write fails, a warning is logged to `stderr` and the **full** Markdown report is returned inline unchanged. Pass `--save-reports=false` to disable auto-saving (recommended for read-only Docker containers).

### Trust Boundaries & Belt-and-Suspenders Guards
- **No arbitrary caller-controlled file writes:** File-writing and host-path escape CLI flags (`config`, `task_file`, `max_inline_bytes`, `out`, `json_out`, `keep_stage`, `fail_on`) are omitted from all MCP tool schemas and rejected at runtime (`additionalProperties: false`). Auto-saving (`--save-reports`, enabled by default) only writes server-derived, `O_EXCL`-created Markdown files inside an `os.OpenRoot`-confined `skeptics-reviews/` subfolder—or an optional `report_dir` override strictly confined inside `--root` (or inside `repo` when `--root` is unset)—and can be disabled with `--save-reports=false`.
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
  skeptics:latest mcp --root /workspace --max-concurrent-reviews 1 --save-reports=false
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
        "--max-concurrent-reviews", "1",
        "--save-reports=false"
      ]
    }
  }
}
```

### Important Docker MCP Caveats
- **Never pass `-t` / `--tty`:** Always use `-i` (interactive stdin) without `-t`. Allocating a TTY injects control sequences / CRLF translation that corrupts JSON-RPC framing over `stdout`.
- **Always pass `--root /workspace`, `--max-concurrent-reviews 1`, and `--save-reports=false`:** Container `WORKDIR` is `/tmp`. Passing `--root /workspace` prevents tools from staging `/tmp` (including concurrent review tempdirs) or mounted credential directories. `--max-concurrent-reviews 1` prevents concurrent reviews inside a single container from sharing `/tmp` tmpfs and reviewer UID/GID. `--save-reports=false` avoids read-only filesystem warnings when `/workspace` is mounted `:ro`.
- **Host-vs-`/workspace` path translation:** Tool calls execute inside the container, so callers must pass container paths under `/workspace` (for example, `repo: "/workspace"`, `targets: ["/workspace/docs/spec.md"]`), **not** host filesystem paths.
- **BAR mount-discipline trade-off:** Mounting the full repository at `/workspace:ro` lets one persistent MCP container serve both BAR and CAR calls (BAR still stages only the requested target file(s) into an isolated read-only evidence directory). If you require strict container-mount-level BAR isolation where the repo is never mounted into the container at all, mount only a dedicated specs/targets directory at `/workspace:ro` (for a BAR-only MCP server) or use one-shot CLI Docker invocations.
- **Helper scripts are CLI-only:** `scripts/skeptics-docker.sh` and `scripts/skeptics-docker.ps1` are designed for one-shot CLI commands (`review`, `estimate`, `probe`) and should **not** be used to launch persistent `skeptics mcp` stdio servers.
