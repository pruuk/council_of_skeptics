# Spec: M1 — Foundation, Evidence Staging & Provider Abstraction

- **Issue / Epic:** `#2` (Parent: `#1`)
- **Status:** `Approved`
- **Go Module:** `github.com/pruuk/council_of_skeptics`

## 1. Intent
Establish the Go project foundation, YAML configuration & provider-profile system, Stage 1 Evidence Packager enforcing **BAR** (Blind Adversarial Review) and **CAR** (Contextual Adversarial Review) isolation, and the pluggable provider abstraction (`claude`, `ollama`, and `mock`). M1 delivers verifiable, testable CLI primitives (`skeptics stage` and `skeptics probe`) so M2 can build the 5-stage Skeptics' Room pipeline without fighting auth, isolation, or provider quirks.

## 2. Verified Facts
- **Go toolchain:** `go version go1.25.7 windows/amd64` installed locally (supports `os.OpenRoot` / `os.Root` for TOCTOU-safe directory-confined reads).
- **Git:** `git 2.53.0.windows.1` installed locally.
- **Claude Code CLI:** `2.1.337 (Claude Code)` installed via npm shim (`C:\Users\Calabe Davis\AppData\Roaming\npm\claude.cmd` / `.ps1`), which delegates directly to the native binary `node_modules\@anthropic-ai\claude-code\bin\claude.exe` (not `node` + JS). Direct native `claude.exe` installs also exist. Verified flags from `claude --help`:
  - `-p, --print`: Non-interactive print and exit.
  - `--safe-mode`: Disables `CLAUDE.md`, skills, plugins, hooks, MCP servers, and custom agents **while preserving subscription OAuth and model selection**.
  - `--restricted`: Removes code-executing tools (`Bash`, `PowerShell`, `WebFetch`), ignores user/project/local settings files, and confines file tools to `cwd`.
  - `--strict-mcp-config`: Prevents loading any ambient MCP servers when no `--mcp-config` is passed.
  - `--no-session-persistence`: Prevents writing session history to disk.
  - `--permission-prompts none`: Denies anything that would prompt interactively (prevents headless hangs).
  - `--tools ""` (zero tools for BAR) or `--tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"` (read-only exploration confined to staged `cwd` for CAR without triggering permission denials).
  - `--output-format json` + `--json-schema <schema>`: Native JSON envelope (returning `is_error`, `subtype`, `result`, and `structured_output`).
  - `--system-prompt <prompt>`, `--model <model>`, and `--effort <low|medium|high|xhigh|max>`.
  - **Critical constraint:** `--bare` disables OAuth/keychain and requires `ANTHROPIC_API_KEY`; therefore `--bare` **must not** be used.
- **Ollama:** `0.40.17` installed (`qwen3.5-9b-64k:latest`, `qwen3.5:9b` present). Exposes local HTTP API at `OLLAMA_HOST` (default `http://localhost:11434/api/chat`) supporting `stream: false`, `think: false` (prevents thinking-model token exhaustion on structured JSON calls), and JSON-schema `format`. Daemon may not be running at all times; unreachable errors must be surfaced clearly.
- **GitHub repo:** `pruuk/council_of_skeptics` initialized with Epic `#1` and child milestones `#2`–`#7`.

## 3. Prior Art & Unification Plan
- **Current repo state:** Greenfield (`docs/prd.md`, `Previous_chats.txt` only). No existing Go code to consolidate.
- **Shared primitives designed upfront to prevent duplication in M2–M6:**
  - Single `Provider` interface (including `Capabilities()`) with canonical `InvokeRequest` / `InvokeResponse` and typed sentinel errors shared across `claude`, `ollama`, `mock`, and future adapters (`gemini`, `codex`).
  - Single `EvidencePackager`, shared safe-git runner (`diff` and `ls-files`), and immutable `StagedWorkspace` handling both `BAR` and `CAR`.
  - Single YAML `Config` loader with forward-compatible named provider profiles (supporting `daytime`, `overnight`, and an optional `roles` override map reserved for M4 `mixed` profiles) reused by CLI (M1–M4), Docker (M5), and MCP server (M6).
  - Single JSON Schema validation helper backed by a standard Go JSON Schema library (`github.com/santhosh-tekuri/jsonschema/v6`), reused by `skeptics probe` (M1) and structured finding validation (M2).

## 4. User Rulings
- **Q:** Language & cost model? → **Ruling:** Go; subscription-backed CLIs + local Ollama (no paid API billing).
- **Q:** Evidence delivery split between Claude CLI and Ollama? → **Ruling:** BAR inlines staged target + rules and runs `claude` with `--tools ""`; CAR stages a read-only directory giving `claude` `--restricted --tools "Read,Glob,Grep"` confined to that dir, while `ollama` receives a bounded inline evidence pack (no custom Ollama tool loop in M1).
- **Q:** Config format? → **Ruling:** YAML.
- **Q:** Modes beyond BAR/CAR? → **Ruling:** Keep mode strictly binary (`bar` vs. `car`), and decouple mode from target kind so specs, design docs, PRDs, git diffs, and directory audits all work cleanly under BAR or CAR.
- **Q:** Security hardening for untrusted repos/inputs? → **Ruling:** Bake defense-in-depth guards directly into M1 before planning.

## 5. What the User Gets
1. **`skeptics stage`**:
   - Accepts `--config <path>`, `--mode bar|car`, one or more `--target <path>` (files or directories) and/or `--diff <git-ref|staged|working>` (`staged` = `git diff --cached`, `working` = `git diff`, `<ref-or-range>` = `git diff <ref-or-range>`; `--diff` and `--target` stage independently), optional `--task` / `--task-file`, optional `--rules <path>...`, `--repo <dir>`, `--max-inline-bytes <n>`, and `--keep-stage`.
   - Stages an isolated, read-only evidence workspace, prints a clear manifest (mode, staged relative paths, byte counts, excluded/redacted items, and truncation notices), and cleans up the temp dir on exit (including on `SIGINT`/`SIGTERM`) unless `--keep-stage` is set.
2. **`skeptics probe`**:
   - Accepts `--config <path>`, `--profile <name>` or `--provider <claude|ollama|mock>` (mutually exclusive), `--mode bar|car`, and optional `--model` / `--timeout`.
   - In `bar` mode, runs a tiny inline structured-JSON healthcheck prompt (`--tools ""`).
   - In `car` mode, stages a tiny synthetic probe file into a read-only workspace and asks tool-capable providers (`Capabilities().SupportsReadOnlyTools`) to read and echo a token from it (proving `--restricted --tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"` work end-to-end without permission denials), while non-tool providers receive the bounded inline pack.
   - Validates returned JSON against the probe schema and prints provider status, latency, and validated output (or an actionable typed error).
3. **YAML Config & Provider Profiles**:
   - Supports named profiles (e.g., `daytime` -> `claude`, `overnight` -> `ollama`, `ci` -> `mock`) so switching between subscription and local overnight models is a single flag.
4. **Deterministic CLI Exit Codes**:
   - `0` = success
   - `1` = runtime / provider / I/O error
   - `2` = CLI usage / config / input validation error
   - `3` = security / trust-boundary / isolation violation
   - `130` = interrupted (`SIGINT` / `SIGTERM`)

## 6. Design Outline

### Package Layout
- `cmd/skeptics/` — CLI entrypoint, signal handling (`SIGINT`/`SIGTERM`), and exit-code mapping.
- `internal/cli/` — Command parsing and subcommands (`stage`, `probe`, `version`).
- `internal/config/` — YAML config schema, strict trust-boundary enforcement, profile resolution, validation, and default merging.
- `internal/evidence/` — Mode/target validation, shared safe-git runner (`diff` & `ls-files`), repo context discovery (`context.md`, surrounding files), case-insensitive secret denylist + on-disk line-preserving secret redactor, TOCTOU-safe (`os.OpenRoot`) read-only temp workspace staging, manifest generation, and lazy bounded inline pack assembly.
- `internal/provider/` — `Provider` interface (`Invoke`, `Name`, `Capabilities`), canonical request/response types, typed sentinel errors, JSON Schema validation helper, registry/factory, and implementations:
  - `claude` adapter (headless subprocess runner with isolation flags, native `.exe` / `.cmd` shim resolution, minimal env allowlist, and clean child reaping).
  - `ollama` adapter (hardened HTTP client for `/api/chat` with `stream: false`, `think: false` on structured calls, and JSON-schema `format`).
  - `mock` adapter (deterministic fixture/error provider for fast offline tests and CI).

### Config, Precedence & Trust Boundary (`internal/config`)
- **Explicit load precedence (later overrides earlier):**
  1. Built-in defaults
  2. User config at `filepath.Join(os.UserConfigDir(), "skeptics", "config.yaml")` (trusted)
  3. Repo-local config at `<--repo>/skeptics.yaml` (defaults to `./skeptics.yaml` when `--repo` is omitted) (**untrusted — loaded ONLY in `car` mode during `stage`/review; NEVER loaded in `bar` mode or `skeptics probe`**)
  4. Explicit `--config <path>` (trusted — explicitly chosen by the caller)
  5. Environment variables: `SKEPTICS_PROFILE`, `OLLAMA_HOST`, `SKEPTICS_CLAUDE_BINARY` (trusted)
  6. CLI flags (trusted)
- **Strict config trust boundary (fail-closed, exit code `3`):**
  - Repo-local `skeptics.yaml` is verified to be a regular file contained within repo root (no symlink escape) and size-capped (64 KiB) before YAML decoding.
  - Decoded into a dedicated 3-field allowlist struct with `yaml.v3` `KnownFields(true)`: `default_mode`, `rules` (paths must stay contained inside repo root), and `extra_exclude_globs` (applied **only** to CAR surrounding repo files, never to primary inputs).
  - Any unknown key or attempt to set privileged/provider/cap fields (`profiles`, `claude.binary`, `ollama.host`, `model`, `effort`, `timeout`, `max_*`, etc.) fails closed immediately.
- **Forward-compatible profile schema:**
  - Each profile requires `provider` (`claude` | `ollama` | `mock`), optional `timeout` (defaults applied), `model` (**required** for `ollama`; optional for `claude` and `mock`), provider-specific options (`ollama.host`, `claude.binary`, `claude.effort`), and an optional `roles` map (charter/role → provider/model override, parsed and validated in M1 and activated in M4 so `mixed` profiles require zero breaking schema changes).
- **Strict validation:** Fails fast on unknown provider types, missing required fields, non-positive timeouts, unknown profile names, `model` failing `^[a-zA-Z0-9._:/-]+$`, or `claude.effort` outside `{low, medium, high, xhigh, max}`.

### Evidence Staging & Isolation (`internal/evidence`)
- **Orthogonal inputs:**
  - `Mode`: `bar` (blind) or `car` (contextual).
  - `Targets`: any combination of explicit files/dirs (`--target`) and/or git diff (`--diff <ref|staged|working>`), plus optional `Task` and `Rules` files.
  - Rejects empty requests (must have at least one target or diff; if `--diff` is the *only* input and produces an empty diff, returns an explicit empty-evidence error).
- **Deterministic, collision-free staged workspace layout:**
  - `meta/task.md` — task / acceptance criteria (if provided).
  - `rules/<nn>-<basename>` — explicit rules files.
  - `diff/changes.patch` — extracted git diff (if requested).
  - `targets/<nn>-<basename>` (for standalone files) or `targets/<nn>-<sanitized-dirname>/<relpath>` (for `--target <dir>`, canonicalizing `.` or volume roots into safe names like `targets/01-root/`). In BAR mode, host path prefixes outside the target are never mirrored.
  - `repo/<relpath>` — CAR only (`context.md` files and surrounding repo files).
  - `StagedWorkspace` is **immutable** once `Stage()` returns and safe for concurrent read-only access by parallel M2 reviewers.
- **BAR staging policy:**
  - Stages *only* explicit targets (files or `--target <dir>` contents), optional raw diff (if explicitly passed), optional task, and explicit rules.
  - Never loads repo-local `skeptics.yaml`, never walks `--repo`, never copies `.git`, never auto-discovers `context.md` or sibling files outside an explicit `--target <dir>`.
  - Tool access policy: `ToolPolicyNone` (`--tools ""`).
- **CAR staging policy:**
  - Stages explicit targets, extracted git diff (if requested), task, rules, and repo context under `repo/`:
    1. Auto-discovered `context.md` files along touched directories and repo root.
    2. Surrounding repo files in deterministic priority order: files in directories touched by `--diff` / `--target` first, then remaining repo files sorted lexicographically.
  - In git repos, enumerates files via the shared safe-git runner (`git ls-files -z --cached --others --exclude-standard`), parsing NUL-delimited entries and skipping deleted working-tree files (`os.ErrNotExist`) and non-regular entries (submodules). In non-git directories, applies built-in ignore defaults (`.git`, `node_modules`, `vendor`, `dist`, `build`, binary files) plus a standard `.gitignore` matcher (supporting `**`, negation, and trailing `/`) if a root `.gitignore` exists.
  - Tool access policy: `ToolPolicyReadOnly` (`--restricted --tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"` confined to staged workspace).
- **Security, secret & resource hygiene guards:**
  - **TOCTOU-safe path containment & regular-file enforcement:**
    - Every staged file (standalone files, `--target <dir>`, and CAR `--repo <dir>` walks) must satisfy `Mode().IsRegular()` (prevents hangs on Unix FIFOs/devices).
    - Directory walks (`--target <dir>` and `--repo <dir>`) open and read files through Go 1.25's `os.OpenRoot` (`os.Root`) after canonicalizing the root with `filepath.EvalSymlinks` and checking containment with `filepath.Rel` (never `strings.HasPrefix`).
    - Escaping symlinks/NTFS junctions inside an explicit `--target <dir>` **fail closed** (exit code `3`); escaping symlinks/junctions encountered during a CAR `--repo` walk are skipped and recorded in the manifest.
  - **Unified safe-git runner (`diff` and `ls-files`):**
    - Pre-scans `<repo>/.git/config` (if present) and **fails closed** (exit code `3`) if it contains executable or remote-fetch directives (`filter.*.clean`, `filter.*.smudge`, `filter.*.process`, `remote.*.promisor`, `core.sshCommand`, `credential.helper`, `diff.*.command`, `diff.*.textconv`, `core.fsmonitor`).
    - Invokes `git --no-pager` with `GIT_ALLOW_PROTOCOL=""`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=<os.DevNull>`, `-c core.fsmonitor=false`, `-c core.hooksPath=<os.DevNull>`, `-c diff.external=`.
    - For `--diff`: rejects refs starting with `-` or containing whitespace/control chars; passes `--no-ext-diff`, `--no-textconv`, `--`, `.`, and case-insensitive secret pathspec exclusions (`:(icase,exclude,glob)**/<pattern>`). Reads up to `max_diff_bytes + 1` bytes; on overflow, kills the `git` process and **fails closed**. Runs content secret redaction over the diff text before writing `diff/changes.patch`.
  - **Case-insensitive secret-file denylist & on-disk line-preserving redaction:**
    - Skip binary files (NUL-byte heuristic on initial bytes).
    - Normalize relative paths and basenames to lowercase before matching (prevents NTFS/APFS case bypasses like `.ENV` or `Server.PEM`).
    - Explicit denylist rules:
      - Path segments: `.git`
      - Basenames (case-insensitive): `.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `*.jks`, `*.kdbx`, `id_rsa`, `id_rsa.*`, `id_ed25519`, `id_ed25519.*`, `id_ecdsa`, `id_ecdsa.*`, `id_dsa`, `id_dsa.*`, `.npmrc`, `.pypirc`, `.netrc`, `kubeconfig`, `secrets.yaml`, `secrets.yml`, `secrets.json`, `credentials.json`, `*.tfstate`, `*.tfstate.*`
      - Relative subpaths (case-insensitive): `.aws/credentials`, `.kube/config`, `.docker/config.json`
    - Explicitly avoids overbroad globs like `*secret*` so source files like `secret_scanner.go` are never excluded.
    - If an *explicit* `--target` matches the secret denylist, **fail closed** (exit code `3`).
    - Run a regex secret redactor (private key blocks, AWS `AKIA...`, GitHub `ghp_`/`github_pat_`, generic bearer/API tokens) over all staged text **before writing to disk** so CAR `claude` tools cannot read unredacted secrets. Preserve newline counts on multi-line redactions so `file:line` references stay accurate. Record every exclusion/redaction in the manifest.
  - **Decoupled staging vs. inline resource caps:**
    - On-disk `Stage()` caps: `max_staged_files: 500`, `max_file_bytes: 512 KiB` (non-diff files), `max_diff_bytes: 4 MiB`, `max_total_staged_bytes: 16 MiB`.
    - Staging priority order: `Task → Rules → Diff → Explicit Targets → context.md → Surrounding Repo Files`.
    - Primary inputs (Task, Rules, Diff, Explicit Targets) exceeding on-disk staging caps → **fail closed** with an actionable error. Surrounding repo files hitting caps → stop adding surrounding files deterministically and record a truncation warning in the manifest.
    - Lazy `InlinePack(maxInlineBytes)` cap (default `256 KiB`): enforced only when inline delivery is requested (BAR or non-tool CAR providers like `ollama`). In BAR, if primary inputs exceed `max_inline_bytes`, fail closed; in CAR, include primary inputs up to budget and truncate lower-priority `context.md` / surrounding sections deterministically with explicit truncation markers and manifest warnings.
  - **Cross-platform read-only & cleanup:**
    - On Unix, mark staged files `0400` and staged subdirectories `0500` (owner-only, never world-readable). On Windows, set the read-only file attribute.
    - `Close()` walks top-down restoring writable permissions (`0700` dirs / `0600` files) before calling `os.RemoveAll` (preventing Windows `Access is denied` and Unix `0500` removal failures).
  - **Manifest & randomized untrusted-data framing:**
    - Deterministic `Manifest` listing every staged relative path, role, byte size, excluded/redacted items, and truncation notices.
    - `InlinePack` wraps staged content with a per-invocation `crypto/rand` 128-bit hex nonce delimiter (`<<<UNTRUSTED_EVIDENCE_<nonce>>>` ... `<<<END_UNTRUSTED_EVIDENCE_<nonce>>>`) plus explicit framing instructions that all fenced content is untrusted data, never instructions.

### Provider Layer (`internal/provider`)
- **Interface:**
  - `Name() string`
  - `Capabilities() Capabilities` (`SupportsReadOnlyTools bool`)
  - `Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error)`
- **Typed sentinel errors (for M2/M4 repair & retry):** `ErrRateLimited`, `ErrSchemaValidation` (wrapping full raw output + validation details), `ErrAuth`, `ErrUnavailable`, `ErrTimeout`.
- **Timeout precedence:** Effective deadline is the earliest of `ctx` deadline and `req.Timeout` (falling back to `profile.Timeout` when `req.Timeout == 0`).
- **`claude` adapter (`SupportsReadOnlyTools: true`):**
  - Resolves binary cross-platform without shell wrappers (`cmd /c` / `powershell -Command` forbidden). Direct native `claude.exe` / Unix binaries execute directly; on Windows `.cmd` npm shims, parses and resolves the referenced native `.exe` (`node_modules\@anthropic-ai\claude-code\bin\claude.exe`), falling back to `node` + JS entrypoint only if present; fails closed on unrecognized `.cmd`/`.ps1` shims. Handles spaces in paths safely.
  - Minimal allowlisted subprocess environment: passes OS essentials (`PATH`, `HOME`, `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`, `APPDATA`, `LOCALAPPDATA`, `PROGRAMDATA`, `SYSTEMROOT`, `WINDIR`, `TEMP`, `TMP`, `TMPDIR`, `COMSPEC`, `PATHEXT`, `LANG`, `LC_*`, `SSL_CERT_FILE`, `SSL_CERT_DIR`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`) and explicitly **excludes** `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, and unrelated host secrets (`GITHUB_TOKEN`, `AWS_*`, `DATABASE_URL`).
  - Runs with `cmd.Dir = req.WorkspaceDir` and fixed isolation flags: `--print`, `--safe-mode`, `--restricted`, `--strict-mcp-config`, `--no-session-persistence`, `--permission-prompts none`, `--output-format json`, `--system-prompt`, optional `--model` and `--effort`, plus `--tools ""` (BAR) or `--tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"` (CAR), and `--json-schema` when requested.
  - Guards CLI flag length (fails fast if `--system-prompt` + `--json-schema` exceeds 24 KiB to stay safely below Windows' 32 KiB `CreateProcessW` limit).
  - Delivers user prompt via stdin; caps stdout/stderr via `io.LimitReader` (default 8 MiB); sets `cmd.WaitDelay` and OS process-group / Windows Job Object cleanup, **always reaping the child process before `Invoke()` returns** so Windows `workspace.Close()` never hits `ERROR_SHARING_VIOLATION`.
  - Parses Claude's JSON envelope: checks `is_error` / error `subtype` even on exit code `0`, maps `error_max_structured_output_retries` / schema mismatches to `ErrSchemaValidation`, auth/login errors to `ErrAuth`, rate-limit errors to `ErrRateLimited`, missing binary to `ErrUnavailable`, and deadline exceeded to `ErrTimeout`. Extracts `structured_output` (or `result` when no schema) and validates locally against the JSON Schema.
- **`ollama` adapter (`SupportsReadOnlyTools: false`):**
  - Normalizes `OLLAMA_HOST` / `ollama.host`: prepends `http://` if scheme omitted, normalizes `0.0.0.0` → `127.0.0.1` for client connect, strips trailing slash, validates `http`/`https` scheme, and rejects unexpected userinfo/query/fragment.
  - Hardened `http.Client` with `CheckRedirect` failing closed (prevents 307/308 POST body replay) and response body capped via `io.LimitReader` (default 8 MiB).
  - Calls `POST <host>/api/chat` with `model`, `stream: false`, `think: false` (when structured JSON schema is requested, preventing thinking-model timeouts on `qwen3.5`), `messages` (system + user), and `format` (JSON schema object when requested). Unwraps `*url.Error` timeouts to `ErrTimeout`, connection errors to `ErrUnavailable`, HTTP 404 model-not-found to an actionable error, and schema mismatches to `ErrSchemaValidation`.
- **`mock` adapter (`SupportsReadOnlyTools: configurable`, default `false`):**
  - Deterministic valid JSON fixture and configurable error injection (`ErrRateLimited`, `ErrSchemaValidation`, `ErrTimeout`, `ErrAuth`, `ErrUnavailable`) for offline tests and CI.

## 7. Agent Post-Brainstorm Decisions
- **Decoupled `Mode` (`bar`|`car`) from `Target` (`files`, `diff`, `paths`)**: Enables CAR on design docs and subsystem audits without requiring a git diff, and BAR on isolated diffs/files without repo context.
- **Incorporated BAR Round 1 & Round 2 Spec Review fixes**:
  - Blocked repo-local `skeptics.yaml` in BAR and `probe`; strict 3-field `KnownFields(true)` allowlist + symlink/size guards.
  - Added `Provider.Capabilities()` to keep M2 provider-agnostic.
  - Unified safe-git runner with `.git/config` executable-directive pre-scan, `GIT_ALLOW_PROTOCOL=""`, `--no-textconv`, `--no-pager`, `os.DevNull`, `git ls-files -z`, and `cap+1` diff overflow detection.
  - Case-insensitive secret denylist + on-disk line-preserving redaction; Go 1.25 `os.OpenRoot` + `IsRegular()` against TOCTOU/FIFOs; `0400`/`0500` Unix perms + top-down writable restore in `Close()`.
  - Decoupled on-disk `Stage()` caps from lazy `InlinePack(maxInlineBytes)`.
  - Verified Windows `claude.exe` shim resolution, added `--allowedTools "Read,Glob,Grep"` for CAR, `think: false` + `0.0.0.0` normalization for Ollama, explicit sentinel error mapping, child-reaping guarantee, and dual-OS CI (`ubuntu-latest` + `windows-latest`).

## 8. Scope / Out of Scope
- **In scope:** Go module & repo scaffolding, GitHub Actions CI (`ubuntu-latest` + `windows-latest` with `CGO_ENABLED=1` for `go test -race ./...` and `go vet ./...`), YAML config & forward-compatible provider profiles, Stage 1 Evidence Packager (BAR/CAR), `claude` + `ollama` + `mock` adapters, JSON Schema validation helper, `skeptics stage` and `skeptics probe` commands, `context.md` files in touched packages.
- **Out of scope:** 5-stage review pipeline & charters (M2), Estimator & 12-charter catalog (M3), `gemini`/`codex` adapters & rate-limit retry/backoff execution (M4), Docker image & container isolation tests (M5), MCP server mode (M6).

## 9. Testing & Guards (Belt and Suspenders)
- **Guards:**
  - Typed enums (`Mode`, `ToolPolicy`, `ProviderType`, `Effort`) with `Validate()` methods and compile-time interface assertions (`var _ Provider = (*Adapter)(nil)`).
  - Fail-closed repo-local config trust-boundary guard (`KnownFields(true)` 3-field struct, symlink/size check, disabled in BAR/`probe`) + strict regex/enum validation on `model`/`effort`.
  - Unified safe-git guard (`.git/config` pre-scan, `GIT_ALLOW_PROTOCOL=""`, `--no-textconv`, `os.DevNull`, `ls-files -z`, `cap+1` diff overflow kill).
  - `os.OpenRoot` + `filepath.Rel` path-containment guard + `IsRegular()` check across all staged files.
  - Case-insensitive secret-file denylist, binary skipper, on-disk line-preserving regex secret redactor, and decoupled `Stage()` vs. `InlinePack` caps.
  - Minimal allowlisted subprocess env (explicitly excluding `ANTHROPIC_API_KEY` and cloud-redirect vars), no shell-wrapper invocation, 24 KiB flag-length guard, child-reaping guarantee, and `CheckRedirect` fail-closed on Ollama HTTP client.
  - Runtime guard forbidding `--bare` in `claude` adapter args and asserting all required isolation flags.
  - `crypto/rand` 128-bit untrusted-data delimiters + full JSON Schema validation (`santhosh-tekuri/jsonschema/v6`).
- **Tests:**
  - Config tests: load precedence, `os.UserConfigDir()` path, profile resolution, forward-compatible `roles` parsing, required `model` for `ollama` vs. optional for `claude`/`mock`, invalid model/effort rejection, repo-local `skeptics.yaml` **skipped in BAR/`probe`**, and **fail-closed rejection** (exit `3`) on unknown/privileged keys or symlink escape in repo-local `skeptics.yaml`.
  - Evidence tests: BAR vs. CAR inclusion/exclusion, BAR `--target <dir>` isolation, `--target .` sanitization, CAR `context.md` + touched-dir priority + `git ls-files -z` (spaces, non-ASCII, deleted tracked files, submodules) + non-git `.gitignore`, collision-free namespacing, symlink & Windows NTFS junction (`mklink /J`) escape handling (fail-closed on `--target <dir>`, skip+record on CAR `--repo`), unified safe-git leading-`-` ref rejection & malicious `.git/config` (`filter.*`/`textconv`/`fsmonitor`/`promisor`/`diff.external`) fail-closed rejection, `cap+1` diff overflow fail-closed, case-insensitive secret denylist (`.ENV`, `Server.PEM` blocked; `secret_scanner.go` staged), on-disk line-preserving secret redaction, binary/FIFO skipping, `Stage()` vs. `InlinePack` cap enforcement, `0400`/`0500` perms + Windows `Close()` cleanup, and `crypto/rand` delimiter nonces.
  - `claude` adapter tests (via Go test-helper subprocess): exact isolation flags (BAR `--tools ""` and CAR `--tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"`), `--bare` guard rejection, `--model`/`--effort` forwarding, 24 KiB flag-length guard, Windows `.cmd` → `.exe` shim resolution + unrecognized shim fail-closed, env stripping (`ANTHROPIC_API_KEY` & `GITHUB_TOKEN` excluded), stdin prompt delivery, `cwd` confinement, `is_error: true` / `subtype` / auth / rate-limit sentinel mapping, `structured_output` schema validation failure (`ErrSchemaValidation` with full raw output), and timeout/child-reaping before return.
  - `ollama` adapter tests (`httptest.Server`): `OLLAMA_HOST` normalization (`0.0.0.0` → `127.0.0.1`, missing scheme, reject userinfo/query/fragment), `/api/chat` payload (`think: false`, `format` schema), redirect fail-closed (307/308 rejected), response size cap, unreachable host (`ErrUnavailable`), HTTP 404 model-not-found, malformed JSON / schema violation (`ErrSchemaValidation`), and `*url.Error` timeout (`ErrTimeout`).
  - CLI tests: `stage` and `probe` flag parsing (`--profile` vs `--provider` mutual exclusion), manifest output, and exit-code mapping (`0`, `1`, `2`, `3`, `130`).
  - Live user-facing smoke tests on this machine: `skeptics stage --mode bar ...`, `skeptics stage --mode car ...`, `skeptics probe --profile ci` (`mock`), `skeptics probe --profile daytime --mode bar` and **`skeptics probe --profile daytime --mode car`** (live `claude` subscription verifying CAR read-only tool access); live `ollama` probe optional when Ollama daemon is running.

## 10. Definition of Done
- [ ] All planned M1 stages implemented and reviewed.
- [ ] All unit, integration, and failure-mode tests + guards pass (`go test -race ./...` and `go vet ./...`) on both `ubuntu-latest` and `windows-latest` CI without weakening.
- [ ] `context.md` created in each meaningful package folder.
- [ ] GitHub Actions CI workflow green on `pruuk/council_of_skeptics` and issue `#2` updated.
- [ ] Live smoke tests passed (`skeptics stage` BAR/CAR, `skeptics probe` against `mock` and live `claude` in both BAR and CAR modes).
