# Council of Skeptics

**Council of Skeptics** is a local, multi-perspective adversarial review tool (CLI + MCP server) for specs, plans, code changes, and long-form prose/copy (novels, game scripts, docs).

Single-agent reviews tend to suffer from sycophancy, blind spots, and anchoring bias—especially when the same model or conversation that wrote a spec or patch is asked to review it. Council of Skeptics runs an independent panel of specialist reviewers under strict evidence boundaries, forces them to challenge each other's claims, and produces a deduplicated, evidence-backed Markdown report.

It runs on **existing AI subscriptions** (`claude`, `gemini`, or custom CLIs) and **local models** (`ollama`)—no paid API keys required.

---

## How It Works

### Two Evidence Isolation Modes
Every review runs in one of two modes (auto-selected by the Estimator or set explicitly via `--mode`):

| Mode | Best For | What Reviewers See | What Is Blocked |
| :--- | :--- | :--- | :--- |
| **BAR** *(Blind Adversarial Review)* | Specs, plans, PRDs, ADRs, isolated docs | Only the target file(s) and explicit rules | No repo tree, no git history, no prior conversation |
| **CAR** *(Contextual Adversarial Review)* | Code diffs, branches, packages, and **Plan CAR** (`--target plan.md --repo .` under `--mode auto`) | Diff, targets, surrounding repo files, `context.md` (in a read-only staged workspace) | No write access to your repo; secrets redacted before staging |

### The 5-Stage Skeptics' Room Protocol
1. **Stage 1 — Stage & Estimate:** Validates inputs, scores role-scoped risk signals with redacted match context (`signal_contexts`, zero LLM calls), selects mode (including Plan CAR when `--repo` is passed with spec/plan targets) + reviewer charters (promoting `ruleset-compliance` to Tier 1 when `--rules` are provided), and freezes an isolated read-only workspace with secret redaction.
2. **Stage 2 — Independent Investigation:** Runs selected specialist charters in parallel with **zero visibility** into each other's findings, tagging every finding with `evidence_basis` (`verified_source` | `target_text_only`) and a mode-appropriate `verification_hint`.
3. **Stage 3 — Anonymized Challenge Round:** Shares anonymized Stage 2 findings across the panel so reviewers challenge unsupported claims and flawed recommendations, consolidate root causes, and promote genuinely new cross-finding discoveries (`S3-*`) into Stage 4.
4. **Stage 4 — Adjudication & Coverage Audit:** A separate Adjudicator evaluates all `F-*` and `S3-*` findings and challenges without defaulting to majority vote, enforces monotonic provenance and deterministic `target_text_only` confidence capping, writes concise single-line titles, and audits charter coverage and blind spots.
5. **Stage 5 — 3-Tier Report:** Outputs a deterministic Markdown report (opening with a **Triage Summary Table**, human-readable duration, concise `### A-001: <title>` headings, `evidence_basis`, `verification_hint`, and charter-attributed `Source Findings`) plus optional `schema_version: 1` JSON separated into:
   - **Findings (Actionable):** Confirmed, evidence-backed defects worth fixing.
   - **Concerns (Investigate):** Plausible risks or ambiguities needing verification.
   - **Observations (Informational):** Non-blocking improvements and alternatives.

### 19 Built-In Charters (+ Repo-Local Custom Charters)
- **Engineering Core (5):** `intent-requirements`, `ruleset-compliance`, `architecture-anti-sprawl`, `hostile-generalist`, `test-integrity` (specs/plans & code)
- **Engineering Specialists (7):** `security-abuse`, `state-data-integrity`, `concurrency-distributed`, `api-integration-contracts`, `rules-interactions-emergent`, `performance-resilience`, `product-ux-design`
- **Editorial / Copy (`--kind copy`, 7):** `copy-prose-craft`, `copy-ai-tells`, `copy-narrative-coherence`, `copy-continuity-canon`, `copy-commercial-viability`, `copy-interactive-game`, `copy-hostile-reader` — reviews novels, game text, marketing copy, and docs against optional story bibles or style guides (`--rules`), flagging AI writing tells, canon/continuity breaks, pacing, and commercial viability. Large manuscripts (`> 512 KiB`, up to `4 MiB`) automatically split into overlapping sections with cross-section continuity synthesis.
- **Custom Charters:** Repositories can add domain-specific specialists in `.skeptics/charters/*.yaml` (loaded in CAR mode only, with strict trust-boundary validation).

### Low-Token Mode (`--lite` / `lite: true`)
Pass `--lite` on the CLI (or `lite: true` in MCP) to cut token usage for fast or budget-conscious runs:
- Caps the reviewer panel to at most 3 reviewers (`min(max_reviewers, 3)`).
- Skips Stage 3 (the anonymized challenge round) and goes straight from independent investigation to adjudication.
- Uses faster/cheaper models by default (`sonnet` for Claude, `gemini-2.5-flash` for Gemini, or your profile's `lite_model`).

---

## Installation

### Prerequisites
- At least one supported provider:
  - **Claude Code CLI** (`claude`, signed in with your subscription) — default `daytime` profile
  - **Gemini CLI** (`gemini`, signed in with your account) — `gemini` profile
  - **Ollama** running locally (`http://localhost:11434`) — `overnight` profile
  - **Built-in Mock** (`--profile ci`) — deterministic offline testing, zero LLM calls
- **Go 1.25+** *(only required if building from source; not needed for pre-built binaries)*

### Option 1: Pre-Built Binaries (Recommended)
Download the latest archive for your OS/architecture (`linux`, `darwin`, `windows` — `amd64`/`arm64`) from [GitHub Releases](https://github.com/pruuk/council_of_skeptics/releases), verify against `checksums.txt`, extract `skeptics` (or `skeptics.exe`), and place it on your `PATH`.

```bash
skeptics version
```

### Option 2: Install with Go
```bash
go install github.com/pruuk/council_of_skeptics/cmd/skeptics@latest
skeptics version
```
Make sure `$(go env GOPATH)/bin` is on your `PATH`.

### Option 3: Build from Source
```bash
git clone https://github.com/pruuk/council_of_skeptics.git
cd council_of_skeptics
go install ./cmd/skeptics
skeptics version
```

---

## Quick Start (CLI)

1. **Verify provider connectivity and isolation flags:**
   ```bash
   skeptics probe --provider claude --mode bar
   ```
2. **Preview the reviewer panel and signal match contexts (instant, zero LLM calls):**
   ```bash
   skeptics estimate --target docs/my-spec.md
   skeptics estimate --target docs/my-plan.md --repo . --json   # Plan CAR auto-selected
   skeptics estimate --repo . --diff HEAD~1..HEAD --json
   ```
3. **Run a Blind Adversarial Review (BAR) on a spec or plan (omit `--repo`), or Plan CAR (`--repo .`):**
   ```bash
   skeptics review --target docs/my-spec.md --out review.md           # BAR (blind)
   skeptics review --target docs/my-plan.md --repo . --out review.md  # Plan CAR (read-only repo)
   ```
4. **Run a Contextual Adversarial Review (CAR) on a code diff or package:**
   ```bash
   skeptics review --mode car --repo . --diff HEAD~1..HEAD --out review.md
   skeptics review --mode car --repo . --target internal/auth --max-reviewers 4
   ```
5. **Run an Editorial / Copy Review on a chapter, novel, or game script (with optional style guide / story bible):**
   ```bash
   skeptics review --kind copy --target draft/chapter-01.md --rules docs/story-bible.md --out editorial-review.md
   ```
6. **Run in low-token `--lite` mode (up to 3 reviewers, skips Stage 3, cheaper models):**
   ```bash
   skeptics review --lite --target docs/my-spec.md --out review.md
   ```
7. **Offline dry run (deterministic CI mock):**
   ```bash
   skeptics review --profile ci --mode bar --target docs/prd.md
   ```

### Useful CLI Flags
- `--kind code|copy`: Select engineering review (default `code`) or editorial/prose review (`copy`).
- `--mode auto|bar|car`: Override Estimator mode selection.
- `--lite`: Low-token mode (`<= 3` reviewers, skips Stage 3 challenge round, uses cheaper models).
- `--rules <file>`: Pass a style guide, story bible, or engineering ruleset (repeatable; promotes `ruleset-compliance` / grounds canon checks).
- `--exclude-glob <pattern>`: Exclude matching paths from CAR git diff and surrounding repo staging (repeatable, portable forward-slash globs, max 64 total; explicit `--target` and `--rules` files are never excluded).
- `--profile <name>`: Choose a named profile (`daytime`, `gemini`, `overnight`, `ci`, or a custom profile from `config.yaml`).
- `--provider claude|gemini|ollama|mock` + `--model <name>`: Override provider/model directly.
- `--max-reviewers <N>` / `--charters <id1,id2>`: Cap panel size or pin exact charters.
- `--max-concurrency <N>`: Cap parallel Stage 2/3 reviewers (defaults to `1` for Ollama, `3` otherwise).
- `--out <file>` / `--json-out <file>`: Write Markdown and/or `schema_version: 1` JSON artifacts.
- `--fail-on critical|high|medium|low`: Exit with code `4` if any Tier 1 Finding meets/exceeds the threshold (for CI gates).

---

## MCP Server Mode (Antigravity, Claude Code, Cursor)

`skeptics mcp` exposes Council of Skeptics as a local stdio MCP server so coding agents can invoke reviews directly during planning and implementation.

### Available MCP Tools (7)
- **Async review workflow (recommended for real multi-stage reviews):**
  - `skeptics_start_review` — Starts a 5-stage review in the background and returns a `job_id` immediately (`<1s`), avoiding host MCP tool timeouts (e.g., 3-minute deadlines).
  - `skeptics_get_review` — Long-polls (`wait_seconds`, default `45`, max `120`) for live stage/reviewer progress + `next_action` guidance and returns the complete Markdown (+ optional JSON) report when finished.
  - `skeptics_cancel_review` — Cleanly cancels an in-flight review and removes staged temp files.
- **Synchronous & utility tools:**
  - `skeptics_review` — Synchronous review (best for small/fast runs or CI mock tests).
  - `skeptics_estimate` — Instant zero-LLM panel preview.
  - `skeptics_list_charters` — Lists built-in charters (and CAR repo charters when applicable).
  - `skeptics_probe` — Verifies provider health and isolation.

### Auto-Saved Timestamped Reports
By default (`--save-reports=true`), completed MCP reviews automatically save pure Markdown into `<target-dir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md` (or `<first-stem>-plus-<N>-<YYYYMMDD-HHMMSS>.md` for multi-target reviews; safely confined via `os.OpenRoot` + `O_EXCL` so existing files are never overwritten). Pass `--save-reports=false` to disable disk writes (e.g., in read-only Docker containers).

### Antigravity Setup
Add `"skeptics"` to `~/.gemini/config/mcp_config.json`:
```json
{
  "mcpServers": {
    "skeptics": {
      "command": "skeptics",
      "args": [
        "mcp",
        "--root", "/path/to/your/workspaces"
      ]
    }
  }
}
```
*(Repeat `--root` for multiple workspace roots, or omit it for unrestricted local access.)*

### Claude Code Setup
```bash
# macOS / Linux
claude mcp add -s user skeptics -- skeptics mcp --root /path/to/your/workspaces

# Windows PowerShell
$cfg = '{"command":"skeptics","args":["mcp","--root","C:\\path\\to\\your\\workspaces"]}'
claude mcp add-json -s user skeptics $cfg
```

See [docs/mcp.md](docs/mcp.md) for full MCP configuration details, caller bounds, and hardened Docker stdio examples.

---

## Configuration & Provider Profiles

Council of Skeptics loads config in 6 layers (later overrides earlier):
1. Built-in defaults (`daytime`, `gemini`, `overnight`, `ci`)
2. User config (`~/.config/skeptics/config.yaml` on Linux/macOS, `%AppData%\skeptics\config.yaml` on Windows)
3. Repo-local `skeptics.yaml` *(CAR mode only; strictly allowlisted to `default_mode`, `rules`, `extra_exclude_globs`)*
4. Explicit `--config <path>`
5. Environment variables (`SKEPTICS_PROFILE`, `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY`, `SKEPTICS_GEMINI_BINARY`)
6. CLI / MCP overrides

Example mixed profile in your user `config.yaml` (assigning different providers per role):
```yaml
default_profile: mixed
profiles:
  mixed:
    provider: claude
    timeout: 5m
    roles:
      security-abuse:
        provider: gemini
      adjudicator:
        provider: claude
        effort: high
```

---

## Running in Docker

For portable deployment and hardened Linux container isolation (including optional UID/GID drop so reviewer subprocesses cannot tamper with staged files), see [docs/docker.md](docs/docker.md):
```bash
docker build -t skeptics:latest .
./scripts/skeptics-docker.sh review --profile ci --mode bar --target docs/prd.md
```

---

## Project Layout & Documentation

```text
cmd/skeptics/        CLI binary entrypoint, signal handling, MCP stdout protection
internal/
  cli/               Thin CLI subcommands and flag parsing
  mcpserver/         Stdio MCP server, async jobStore, --root allowlist, report auto-save
  service/           Shared stdout-free application core used by both CLI and MCP
  review/            Stages 2–4 orchestrator, JSON schemas, prompts, repair loop
  report/            Stage 5 Markdown/JSON rendering and --fail-on threshold checks
  estimator/         Zero-LLM input classifier, signal scanner, and panel selector
  evidence/          Stage 1 BAR/CAR read-only staging, git runner, secret redaction
  charter/           19 built-in YAML charters (12 engineering + 7 editorial/copy) + CAR repo-local charter loader
  provider/          Claude, Gemini, Ollama, custom CLI, mock, and retry adapters
  config/            6-layer YAML config loader and profile/role validation
  safeyaml/          Confined alias-free YAML reader for untrusted repo files
  procutil/          Linux container UID/GID drop credential helper
  secerr/            Shared error taxonomy and deterministic CLI exit codes
docs/
  prd.md             Product Requirements Document
  mcp.md             MCP server setup (Antigravity, Claude Code, Docker stdio)
  docker.md          Docker packaging, auth pass-through, and isolation guide
```

Every package includes a local `context.md` explaining its purpose, key files, invariants, and test commands.

## Development & Testing
```bash
go vet ./...
go test -race ./...
# Container isolation tests (requires Docker):
go test -tags=docker -count=1 -v ./test/docker/...
```
