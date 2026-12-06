# Plan: M1 — Foundation, Evidence Staging & Provider Abstraction

- **Spec:** [docs/specs/m1-foundation-staging-providers.md](../specs/m1-foundation-staging-providers.md)
- **Issue / Epic:** `#2` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan builds M1 in 6 discrete, independently testable Red/Green/Refactor stages, adding each third-party dependency in the stage that first imports it:
1. **Stage 1:** Go module, dual-OS CI (`ubuntu-latest` + `windows-latest`), and shared sentinel error taxonomy (`internal/secerr`).
2. **Stage 2:** YAML config loader, forward-compatible profile schema & fail-closed repo-config trust boundary (`internal/config`; adds `gopkg.in/yaml.v3`).
3. **Stage 3:** Case-insensitive secret denylist, on-disk line-preserving redactor, unified safe-git runner & FIFO/TOCTOU-safe path containment (`internal/evidence`).
4. **Stage 4:** Stage 1 Evidence Packager (BAR/CAR), bottom-up read-only perms + top-down `Close()`, `.gitignore` matching, and lazy `InlinePack` (`internal/evidence`; adds `github.com/bmatcuk/doublestar/v4`).
5. **Stage 5:** `Provider` interface (`Capabilities()`), factory `New(profile)`, JSON Schema validator, and `mock`, `ollama`, and `claude` adapters (`internal/provider`; adds `github.com/santhosh-tekuri/jsonschema/v6` and `golang.org/x/sys`).
6. **Stage 6:** CLI (`stage`, `probe`, `version`), signal-safe cleanup, exit-code mapping & live smoke tests (`cmd/skeptics`, `internal/cli`).

**Package dependency graph (strictly acyclic):**
`cmd/skeptics` → `internal/cli` → `{internal/config, internal/evidence, internal/provider, internal/secerr}`; `internal/config`, `internal/evidence`, `internal/provider` depend only on `internal/secerr` and stdlib/third-party packages (zero cross-imports among `config`/`evidence`/`provider`).

**Shared helpers / unification targets:**
- `internal/secerr` — Single sentinel error hierarchy (`ErrValidation`, `ErrTrustBoundary`, `ErrIsolation`, `ErrInterrupted`) and `ExitCode(err)` with explicit precedence.
- `internal/evidence/git.go` — Single `safeGitRunner` used by both `--diff` and CAR `git ls-files -z`.
- `internal/provider/schema.go` — Single `ValidateJSON(schemaBytes, payload)` helper (`santhosh-tekuri/jsonschema/v6`) shared by `claude`, `ollama`, `mock`, and M2 finding validation.
- `internal/provider/proc_*.go` — Build-tagged OS process-group (`proc_unix.go`) and Windows Job Object (`proc_windows.go`) process-tree reaper used by `claude` (and future M4 CLI adapters).

---

## Stage 1: Module Scaffolding, CI & Error Taxonomy
**Files touched:** `go.mod`, `.gitignore`, `.github/workflows/ci.yml`, `internal/secerr/errors.go`, `internal/secerr/errors_test.go`, `internal/secerr/context.md`

1. **Red (Tests & Guards First)**
   - Guards: Sentinel errors (`ErrValidation`, `ErrTrustBoundary`, `ErrIsolation`, `ErrInterrupted`) + `ExitCode(err error) int` with strict precedence:
     - `nil` → `0`
     - `ErrInterrupted` → `130` (mapped ONLY from `ErrInterrupted`, NEVER raw `context.Canceled`)
     - `ErrTrustBoundary` or `ErrIsolation` → `3`
     - `ErrValidation` → `2`
     - Any other non-nil error (including raw `context.Canceled`) → `1`
   - Failing tests in `internal/secerr/errors_test.go`:
     - Each sentinel (bare and wrapped via `fmt.Errorf("...: %w", ...)`) maps to its exact exit code.
     - Raw `context.Canceled` maps to `1` (not `130`).
     - Multi-wrapped errors respect explicit precedence (`ErrInterrupted` > `ErrTrustBoundary`/`ErrIsolation` > `ErrValidation` > `1`).
   - Interface / pseudocode:
     ```go
     package secerr

     var (
         ErrValidation    = errors.New("validation error")
         ErrTrustBoundary = errors.New("trust boundary violation")
         ErrIsolation     = errors.New("isolation violation")
         ErrInterrupted   = errors.New("interrupted")
     )

     func ExitCode(err error) int { ... }
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily map `ErrTrustBoundary` to `1` (or raw `context.Canceled` to `130`) in `ExitCode` and verify `go test ./internal/secerr` fails immediately. Restore.
3. **Green (Minimal Implementation)**
   - Initialize `go.mod` (`github.com/pruuk/council_of_skeptics`, `go 1.25`) with stdlib only (no unused deps).
   - Add `.gitignore` (ignoring built binaries, `*.exe`, coverage files, local `.env*`).
   - Add `.github/workflows/ci.yml` pinning `go-version-file: go.mod` across `ubuntu-latest` and `windows-latest`, ensuring 64-bit MinGW `gcc` is on `PATH` on Windows with `CGO_ENABLED=1`, running `go vet ./...` and `go test -race ./...`.
   - Implement `internal/secerr/errors.go`.
   - Pass command: `go vet ./... && go test -race ./internal/secerr`
4. **Refactor & Stage Exit**
   - Confirm `go mod tidy` produces zero diff.
   - Write `internal/secerr/context.md`.

---

## Stage 2: YAML Config, Forward-Compatible Profiles & Trust Boundary
**Files touched:** `go.mod`, `go.sum`, `internal/config/config.go`, `internal/config/load.go`, `internal/config/validate.go`, `internal/config/config_test.go`, `internal/config/context.md`

1. **Red (Tests & Guards First)**
   - Add `gopkg.in/yaml.v3`.
   - Guards:
     - Typed enums: `ProviderType` (`ProviderClaude`, `ProviderOllama`, `ProviderMock`), `Effort` (`EffortLow`, `EffortMedium`, `EffortHigh`, `EffortXHigh`, `EffortMax`), with `Validate()` methods.
     - Trusted `Config` holds `DefaultProfile`, `DefaultMode`, `StagingCaps` (`MaxStagedFiles`, `MaxFileBytes`, `MaxDiffBytes`, `MaxTotalStagedBytes`, `MaxInlineBytes`), and `Profiles map[string]Profile`.
     - Dedicated 3-field `repoConfigRaw` struct (`DefaultMode`, `Rules`, `ExtraExcludeGlobs`) decoded from `os.OpenRoot(repoRoot)`:
       - Missing `skeptics.yaml` (`os.ErrNotExist`) → no repo config (not an error).
       - `os.Root` escape / symlink / non-regular file → `secerr.ErrTrustBoundary`.
       - Read via `io.LimitReader(f, 64<<10+1)`; >64 KiB → `secerr.ErrTrustBoundary`; empty file (`io.EOF`) → empty repo config.
       - Decode into `yaml.Node` first: reject multi-document YAML (`---`), walk node tree and reject any `yaml.AliasNode` (blocks billion-laughs alias bombs), then decode into `repoConfigRaw` with `KnownFields(true)` (any unknown/privileged key → `secerr.ErrTrustBoundary`).
       - Validate every `rules` entry: reject `filepath.IsAbs`, `filepath.VolumeName != ""`, leading `/` or `\`, and verify via `os.OpenRoot(repoRoot)` + `EvalSymlinks` that it resolves to a regular file inside `repoRoot` (symlink escape → `secerr.ErrTrustBoundary`).
     - `LoadOptions.AllowRepoConfig` is computed strictly from trusted layers (`false` in BAR mode and `probe`; `true` only in CAR). If repo-local `skeptics.yaml` downgrades `default_mode` to `bar`, discard its `rules` and `extra_exclude_globs` to uphold BAR isolation.
     - Strict `Validate()`: positive `Timeout`, `Model` matching `^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$` (prevents leading-`-` flag injection; required for `ollama`, optional for `claude`/`mock`), `Claude.Effort` in valid enum, validated `Roles` map, valid `DefaultMode` (`""`, `"bar"`, `"car"`), and unknown profile resolution returning `secerr.ErrValidation`.
   - Failing tests in `internal/config/config_test.go`:
     - Full 6-layer precedence (defaults → `os.UserConfigDir()` → repo config [CAR] → `--config` → env `SKEPTICS_PROFILE`/`OLLAMA_HOST`/`SKEPTICS_CLAUDE_BINARY` → CLI flags).
     - Repo-local `skeptics.yaml` completely ignored when `AllowRepoConfig == false` (BAR / `probe`).
     - Repo-local `skeptics.yaml` downgrading `default_mode: bar` discards its `rules` and `extra_exclude_globs`.
     - Trust-boundary fail-closed (`ErrTrustBoundary`) on: `profiles`, `claude`, `ollama`, `model`, `effort`, `timeout`, `max_staged_files`, any unknown key, multi-doc YAML, `yaml.AliasNode` billion-laughs payload, >64 KiB file, symlinked `skeptics.yaml` escaping root, and symlinked `rules` entry (`evil.md -> outside`) or Windows drive-relative path (`\Windows\...`).
     - Validation failures (`ErrValidation`): unknown profile name, `ollama` missing `model`, non-positive `timeout`, leading-`-` `model` (`--bare`), invalid `effort`, invalid `default_mode`, and invalid `roles` override.
   - Key pseudocode:
     ```go
     type Profile struct {
         Provider ProviderType            `yaml:"provider"`
         Model    string                  `yaml:"model,omitempty"`
         Timeout  time.Duration           `yaml:"timeout,omitempty"`
         Claude   ClaudeOptions           `yaml:"claude,omitempty"`
         Ollama   OllamaOptions           `yaml:"ollama,omitempty"`
         Roles    map[string]RoleOverride `yaml:"roles,omitempty"`
     }

     func loadUntrustedRepoConfig(repoRoot string) (*repoConfigRaw, error) {
         // 1. root, err := os.OpenRoot(repoRoot) -> root.Stat("skeptics.yaml") (ErrNotExist => nil, nil; non-regular/escape => ErrTrustBoundary)
         // 2. f, err := root.Open("skeptics.yaml") -> read io.LimitReader(f, 64<<10+1)
         // 3. Parse yaml.Node -> reject multi-doc & any yaml.AliasNode => ErrTrustBoundary
         // 4. Decode with KnownFields(true) into repoConfigRaw => ErrTrustBoundary on unknown keys
         // 5. Verify each rules entry is relative and resolves inside repoRoot via root.Stat + EvalSymlinks
     }
     ```
2. **Deliberate Break / Stress Check**
   - Temporarily remove `KnownFields(true)` and verify repo-config `claude.binary` injection test fails. Restore.
   - Stress with two distinct payloads: (a) a 100 KiB YAML file (rejected by 64 KiB `LimitReader` before decode) and (b) a <1 KiB YAML alias-expansion billion-laughs payload (rejected by `yaml.AliasNode` check).
3. **Green (Minimal Implementation)**
   - Implement `config.go`, `load.go`, `validate.go`.
   - Pass command: `go test -race -v ./internal/config`
4. **Refactor & Stage Exit**
   - Ensure all errors cite exact config source file and field name.
   - Write `internal/config/context.md`.

---

## Stage 3: Secret Hygiene, Safe-Git Runner & Path Containment
**Files touched:** `internal/evidence/secrets.go`, `internal/evidence/secrets_test.go`, `internal/evidence/git.go`, `internal/evidence/git_test.go`, `internal/evidence/containment.go`, `internal/evidence/containment_test.go`, `internal/evidence/open_unix.go`, `internal/evidence/open_windows.go`

1. **Red (Tests & Guards First)**
   - Guards:
     - `IsSecretPath(relPath string) (matched bool, rule string)`: lowercases path & segments, checks segment `.git`, basenames (`.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `*.jks`, `*.kdbx`, `id_rsa`, `id_rsa.*`, `id_ed25519`, `id_ed25519.*`, `id_ecdsa`, `id_ecdsa.*`, `id_dsa`, `id_dsa.*`, `.npmrc`, `.pypirc`, `.netrc`, `kubeconfig`, `secrets.yaml`, `secrets.yml`, `secrets.json`, `credentials.json`, `*.tfstate`, `*.tfstate.*`), and subpaths (`.aws/credentials`, `.kube/config`, `.docker/config.json`).
     - `IsBinary(sample []byte) bool`: NUL-byte check on first 8 KiB.
     - `RedactSecrets(content []byte) ([]byte, []RedactionHit)`: redacts PEM private-key blocks (preserving exact `\n` count), AWS `AKIA[0-9A-Z]{16}`, GitHub `ghp_`/`github_pat_`, generic `Bearer <token>`, and `sk-...` API keys.
     - `safeGitRunner`:
       - Requires `.git` directly in `repoRoot` (sets `GIT_CEILING_DIRECTORIES` to parent of `repoRoot` so git never walks upward into an unscanned parent repo).
       - `scanGitConfig(repoRoot)`: resolves `.git/config` (if `.git` is a gitfile, validates `gitdir:` containment and also scans `<commondir>/config` for worktrees). Parses INI case-insensitively and **fails closed** (`secerr.ErrTrustBoundary`) on any `[include]`, `[includeIf ...]`, `filter.*.clean/smudge/process`, `remote.*.promisor`, `extensions.partialClone`, `core.sshCommand`, `core.hooksPath`, `core.gitProxy`, `core.askPass`, `core.fsmonitor`, `credential.helper`, `diff.external`, `diff.*.command`, or `diff.*.textconv`.
       - Minimal git env: allowlists OS essentials (`PATH`, `SYSTEMROOT`, `TEMP`, `TMP`, `HOME`, `USERPROFILE`) — strips inherited `GIT_*` (`GIT_EXTERNAL_DIFF`, `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, `GIT_SSH_COMMAND`, `GIT_DIR`, `GIT_WORK_TREE`) — and sets `GIT_ALLOW_PROTOCOL=""`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=<os.DevNull>`, `GIT_CEILING_DIRECTORIES=<parent>`.
       - Base args: `--no-pager`, `-c`, `core.fsmonitor=false`, `-c`, `core.hooksPath=<os.DevNull>`, `-c`, `diff.external=`.
       - `validateDiffRef(ref)`: rejects empty, leading `-`, whitespace, or control chars (`secerr.ErrValidation`).
       - `Diff(ctx, repoRoot, spec, maxBytes)`: supports `staged` (`--cached`), `working`, and `<ref-or-range>`; passes `--no-ext-diff`, `--no-textconv`, `--`, `.`, and `:(icase,exclude,glob)**/<pattern>` exclusions. Uses a bounded concurrent stdout/stderr writer (capping stderr at 64 KiB); on stdout exceeding `maxBytes`, cancels/kills git before `cmd.Wait()` (zero pipe deadlock!) and returns `secerr.ErrValidation`.
       - `ListFiles(ctx, repoRoot)`: runs `ls-files -z --cached --others --exclude-standard`, splits on `\x00`.
     - FIFO/TOCTOU-safe `ReadContainedFile(root *os.Root, rel string, maxBytes int64)`: calls `root.Stat(rel)` first (rejecting non-regular files such as Unix FIFOs/devices/dirs before `Open`), opens with `O_NONBLOCK` on Unix (`open_unix.go`) + re-checks `f.Stat().Mode().IsRegular()`, and reads up to `maxBytes + 1`. Same pre-`Stat` regular-file guard for standalone files (`ReadStandaloneFile`).
   - Failing tests:
     - `secrets_test.go`: `.ENV`, `Server.PEM`, `sub/.aws/credentials`, `.kube/config` blocked; `secret_scanner.go`, `credentials_provider.go` allowed; `IsBinary` detects NUL bytes; multi-line PEM + AWS + GitHub + `Bearer` redaction preserves exact newline count.
     - `git_test.go`: `staged`, `working`, and `HEAD~1..HEAD` diffs; leading-`-` and whitespace/control-char ref rejected; `.git/config` containing `filter.x.clean`, `diff.x.textconv`, `diff.external`, `core.fsmonitor`, `remote.origin.promisor`, or `[include] path = ...` fails closed with `ErrTrustBoundary` without executing payload; inherited `GIT_EXTERNAL_DIFF` stripped; `Diff` exceeding `maxBytes` kills git and fails closed without hanging; `Diff` excludes `.env`/`.ENV`; `ListFiles` handles spaces, non-ASCII, deleted tracked files, and submodules.
     - `containment_test.go`: `../escape` rejected; Unix symlink & Windows NTFS junction (`mklink /J`) rejected; directory rejected; Unix FIFO (`syscall.Mkfifo`, build-tagged Unix test) rejected immediately without hanging.
2. **Deliberate Break / Stress Check**
   - Temporarily disable `[include]` and `diff.external` checks in `scanGitConfig` — verify `git_test.go` fails. Restore.
   - Generate a 2 MiB diff with `maxBytes = 64 KiB` and verify `Diff` kills git and returns overflow error promptly (<2s, no pipe deadlock).
3. **Green (Minimal Implementation)**
   - Implement `secrets.go`, `git.go`, `containment.go`, `open_unix.go`, `open_windows.go`.
   - Pass command: `go test -race -v ./internal/evidence -run "TestSecret|TestGit|TestContain"`
4. **Refactor & Stage Exit**
   - Confirm `Diff` and `ListFiles` share `safeGitRunner.newCmd()` with zero duplicated git setup.

---

## Stage 4: Stage 1 Evidence Packager, Read-Only Cleanup & Lazy `InlinePack`
**Files touched:** `go.mod`, `go.sum`, `internal/evidence/types.go`, `internal/evidence/gitignore.go`, `internal/evidence/stage.go`, `internal/evidence/inline.go`, `internal/evidence/perms_unix.go`, `internal/evidence/perms_windows.go`, `internal/evidence/stage_test.go`, `internal/evidence/context.md`

1. **Red (Tests & Guards First)**
   - Add `github.com/bmatcuk/doublestar/v4` for a clean, deterministic, forward-slash-normalized `.gitignore` matcher (`gitignore.go`) supporting `#` comments, `**`, `!` negation, trailing `/` directories, and leading `/` anchoring in non-git directories.
   - Guards:
     - Typed `Mode` (`ModeBAR`, `ModeCAR`) with `Validate()`.
     - Collision-free staged namespaces: `meta/task.md`, `rules/<nn>-<base>`, `diff/changes.patch`, `targets/<nn>-<base|sanitized-dir>/...` (canonicalizing `.` / volume roots to `root`), `repo/<rel>`.
     - Explicit `--target <dir>` walk: inspect EVERY `WalkDir` entry where `d.Type()&os.ModeSymlink != 0` (covers Unix symlinks AND Windows NTFS junctions) — verify `EvalSymlinks` + `filepath.Rel` stays inside target dir; any escape **fails closed** (`secerr.ErrIsolation`). Inside CAR `--repo` walk, escaping symlinks/junctions are skipped and recorded in manifest.
     - Explicit `--target` / `--rules` matching secret denylist → fail closed (`secerr.ErrIsolation`). Primary inputs exceeding on-disk caps (`MaxFileBytes: 512 KiB`, `MaxDiffBytes: 4 MiB`, `MaxTotalStagedBytes: 16 MiB`, `MaxStagedFiles: 500`) → fail closed (`secerr.ErrValidation`). Surrounding repo files hitting caps → deterministic stop + manifest warning.
     - On-disk redaction before writing staged files; Unix files `0400`, dirs `0500` **bottom-up** (including `ws.Dir` itself); Windows read-only attribute. Idempotent `Close()` restores `0700`/`0600` **top-down** before `os.RemoveAll`. Partial temp dir cleaned up on any mid-stage error.
     - Lazy `ws.InlinePack(maxBytes int64)` using `crypto/rand` 128-bit hex nonce (`<<<UNTRUSTED_EVIDENCE_<nonce>>>` ... `<<<END_UNTRUSTED_EVIDENCE_<nonce>>>`) + explicit untrusted-data framing header. In BAR, primary inputs exceeding `maxBytes` fail closed (`ErrValidation`); in CAR, primary inputs exceeding `maxBytes` also fail closed (`ErrValidation`) while lower-priority `context.md` / surrounding sections truncate deterministically with markers.
   - Failing tests in `internal/evidence/stage_test.go`:
     - BAR mode: explicit targets + rules + task only; zero `.git`/`context.md`/sibling leakage; `--target <dir>` strips host prefixes and fails closed (`ErrIsolation`) on escaping symlink or Windows `mklink /J` junction.
     - CAR mode: diff + targets + rules + `context.md` + touched-dir priority surrounding files; `.gitignore` tests (`**`, `!negation`, trailing `/`) in both git and non-git repos; skips escaping symlink/junction in `--repo` + records in manifest; `extra_exclude_globs` skips surrounding files only (never primary targets).
     - Explicit `--target` or `--rules` matching `.env`/`.PEM` fails closed (`ErrIsolation`).
     - Primary input exceeding on-disk caps fails closed (`ErrValidation`) and leaves zero leaked temp dirs.
     - Empty request and empty-only-diff fail closed (`ErrValidation`).
     - `--target .` and duplicate basenames (`a/spec.md`, `b/spec.md`) stage without collision.
     - On-disk staged files contain `[REDACTED:...]` and read-only perms; `ws.Close()` succeeds twice (idempotent) on both Windows and Unix and removes `ws.Dir`.
     - `Stage()` succeeds on a 300 KiB diff while `ws.InlinePack(256 KiB)` enforces inline budget separately; CAR `InlinePack` truncates surrounding files deterministically; two `InlinePack` calls generate distinct 128-bit nonces and include untrusted-data framing instructions.
     - Concurrent read race test (`go test -race`) across goroutines reading immutable `StagedWorkspace`.
2. **Deliberate Break / Stress Check**
   - Remove top-down writable restore in `Close()` on Windows and confirm `TestCloseReadOnly` fails with `Access is denied`. Restore.
   - Remove the `d.Type()&os.ModeSymlink != 0` check in `--target <dir>` walk and verify the escaping junction/symlink test fails. Restore.
   - Stage 600 synthetic surrounding files with `MaxStagedFiles: 50` and verify deterministic truncation + manifest warning.
3. **Green (Minimal Implementation)**
   - Implement `types.go`, `gitignore.go`, `stage.go`, `inline.go`, `perms_unix.go`, `perms_windows.go`.
   - Pass command: `go test -race -v ./internal/evidence`
4. **Refactor & Stage Exit**
   - Verify `internal/evidence` has zero imports of `internal/config` or `internal/provider`.
   - Write `internal/evidence/context.md`.

---

## Stage 5: Provider Abstraction, Schema Validator & Adapters (`mock`, `ollama`, `claude`)
**Files touched:** `go.mod`, `go.sum`, `internal/provider/provider.go`, `internal/provider/factory.go`, `internal/provider/schema.go`, `internal/provider/mock.go`, `internal/provider/ollama.go`, `internal/provider/claude.go`, `internal/provider/shim.go`, `internal/provider/shim_windows.go`, `internal/provider/shim_other.go`, `internal/provider/proc_windows.go`, `internal/provider/proc_unix.go`, `internal/provider/*_test.go`, `internal/provider/context.md`

1. **Red (Tests & Guards First)**
   - Add `github.com/santhosh-tekuri/jsonschema/v6` and `golang.org/x/sys` (for Windows Job Objects in `proc_windows.go`).
   - Guards:
     - Compile-time interface assertions: `var _ Provider = (*MockProvider)(nil)`, `(*OllamaProvider)(nil)`, `(*ClaudeProvider)(nil)`.
     - `Provider` interface: `Name() string`, `Capabilities() Capabilities` (`SupportsReadOnlyTools bool`), `Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error)`.
     - Owned `ToolPolicy` enum (`ToolPolicyNone`, `ToolPolicyReadOnly`) with `Validate()` (keeps `internal/provider` decoupled from `internal/evidence`).
     - Provider factory `New(cfg ProviderConfig) (Provider, error)` dispatching `claude`, `ollama`, `mock` and failing fast on unknown provider.
     - Typed sentinel errors: `ErrRateLimited`, `ErrAuth`, `ErrUnavailable`, `ErrTimeout`, and `*SchemaValidationError` (`Is(ErrSchemaValidation) == true`, carrying full `RawOutput` and `Cause`).
     - Effective deadline helper: `min(ctx deadline, req.Timeout)` falling back to `profile.Timeout`.
     - `claude` adapter guards:
       - `req.WorkspaceDir != ""` required (fail closed with `secerr.ErrIsolation` so `cmd.Dir` never inherits host CWD).
       - `buildClaudeArgs(req) ([]string, error)` returns typed error (never panics) if `--bare` is present, any required isolation flag is missing (`--print`, `--safe-mode`, `--restricted`, `--strict-mcp-config`, `--no-session-persistence`, `--permission-prompts`, `none`, `--output-format`, `json`, `--tools`, plus `--allowedTools "Read,Glob,Grep"` in CAR), or `--system-prompt` + `--json-schema` exceeds 24 KiB.
       - Case-insensitive Windows env allowlist (`strings.ToUpper(key)`): explicitly strips `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, and non-allowlisted host secrets.
       - Pure OS-independent `.cmd` shim parser (`shim.go`, testable on both Linux and Windows) resolving native `.exe` first, `node`+JS fallback, fail-closed on unrecognized `.cmd`/`.ps1`; direct `.exe`/Unix binary runs directly.
       - Concurrent stdout/stderr readers with 8 MiB bounded buffer (killing process tree on overflow so `cmd.Wait()` never deadlocks).
       - `proc_unix.go` (`Setpgid: true` + `cmd.Cancel` calling `syscall.Kill(-pid, syscall.SIGKILL)`) and `proc_windows.go` (Job Object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, tolerating `ERROR_ACCESS_DENIED` if child already exited), always reaping child (`cmd.Wait()` bounded by `WaitDelay`) **before `Invoke()` returns**.
     - `ollama` adapter guards:
       - Host normalizer checking `!strings.Contains(raw, "://")` before `url.Parse`, normalizing `0.0.0.0` → `127.0.0.1`, stripping trailing `/`, validating `http`/`https`, rejecting userinfo, non-root path, query, or fragment.
       - `http.Client{CheckRedirect: failClosed}`, `io.LimitReader` (8 MiB), `think: false` when `JSONSchema` is set, and unwrapping both `*url.Error` and direct `context.DeadlineExceeded` from body reads to `ErrTimeout`.
   - Failing tests:
     - `schema_test.go`: valid JSON passes; missing required field / wrong type / invalid JSON returns `*SchemaValidationError` with full `RawOutput`.
     - `factory_test.go` + `mock_test.go`: factory creates all 3 providers, rejects unknown provider; mock returns deterministic JSON + injected sentinel errors.
     - `ollama_test.go` (`httptest.Server`): `localhost:11434`, `0.0.0.0:11434`, invalid userinfo/path/query/fragment rejected; `/api/chat` payload (`stream: false`, `think: false`, `format`); 307/308 redirect rejected; >8 MiB response rejected; unreachable → `ErrUnavailable`; 404 → actionable error; bad JSON / schema violation → `ErrSchemaValidation`; slow headers AND slow body read → `ErrTimeout`.
     - `claude_test.go` (using Go `TestHelperProcess` subprocess + OS-independent `shim_test.go`): BAR & CAR flags, `--model`/`--effort`, `--bare` guard error, 24 KiB flag-length error, empty `WorkspaceDir` → `ErrIsolation`, missing binary → `ErrUnavailable`, `.cmd` shim parsing (native `.exe`, `node`+JS, unknown `.cmd` fail-closed — runs on both Linux and Windows!), mixed-case Windows env (`Path`, `SystemRoot`) kept while `ANTHROPIC_API_KEY`/`ANTHROPIC_BASE_URL`/`CLAUDE_CODE_USE_BEDROCK`/`CLAUDE_CODE_USE_VERTEX`/`GITHUB_TOKEN` stripped, stdin delivery, `cwd == WorkspaceDir`, `is_error: true` on exit `0`, `error_max_structured_output_retries` & local `structured_output` schema failure → `ErrSchemaValidation` with full `RawOutput`, non-schema `result` extraction, auth/rate-limit stderr → `ErrAuth`/`ErrRateLimited`, >8 MiB stdout overflow kills child without deadlock, and timeout reaping verified by immediate `os.RemoveAll(wsDir)` after `Invoke()` returns.
2. **Deliberate Break / Stress Check**
   - Inject `--bare` into `buildClaudeArgs` and verify guard returns typed error. Remove.
   - Inject `ANTHROPIC_API_KEY=sk-test` and `Path=...` into parent env; verify `TestHelperProcess` sees `Path` and does NOT see `ANTHROPIC_API_KEY`.
   - Spawn a sleeping grandchild in `TestHelperProcess` with 200ms timeout; verify `Invoke()` returns `ErrTimeout` promptly and `os.RemoveAll(wsDir)` succeeds immediately afterward.
3. **Green (Minimal Implementation)**
   - Implement `provider.go`, `factory.go`, `schema.go`, `mock.go`, `ollama.go`, `claude.go`, `shim.go`, `shim_*.go`, `proc_*.go`.
   - Pass command: `go test -race -v ./internal/provider`
4. **Refactor & Stage Exit**
   - Confirm `ollama` and `claude` share `ValidateJSON` and `effectiveDeadline`.
   - Write `internal/provider/context.md`.

---

## Stage 6: CLI (`stage`, `probe`, `version`), Signal Cleanup & Smoke Tests
**Files touched:** `cmd/skeptics/main.go`, `internal/cli/root.go`, `internal/cli/stage.go`, `internal/cli/probe.go`, `internal/cli/cli_test.go`, `internal/cli/context.md`, `cmd/skeptics/context.md`

1. **Red (Tests & Guards First)**
   - Guards:
     - `cmd/skeptics/main.go` keeps `os.Exit(run())` outside `run()` so all `defer ws.Close()` calls execute cleanly on normal exit, error, and `SIGINT`/`SIGTERM` (translating `sigCtx.Err() != nil` into `secerr.ErrInterrupted` → exit `130`).
     - Repeatable `--target` and `--rules` flags (custom `stringSliceFlag`); `--profile` and `--provider` mutually exclusive (`secerr.ErrValidation`, exit `2`); `--task` and `--task-file` mutually exclusive (`secerr.ErrValidation`, exit `2`).
     - `probe --mode bar` stages an empty read-only temp dir (so `claude` never inherits host repo CWD).
     - `probe --mode car` stages a synthetic file containing a random 128-bit hex nonce and selects workspace-tool vs. inline delivery purely via `provider.Capabilities().SupportsReadOnlyTools` — and **explicitly asserts `returnedToken == expectedNonce`** (in addition to JSON Schema validation).
   - Failing tests in `internal/cli/cli_test.go`:
     - `stage` BAR & CAR repeatable `--target`/`--rules` parsing, manifest output, `--keep-stage` vs. default cleanup.
     - `stage --mode bar` and `probe --mode car` ignore a malicious repo-local `skeptics.yaml` and exit `0`.
     - `stage --mode car --repo <malicious-skeptics-yaml>` fails closed with exit code `3`.
     - `probe --profile` + `--provider` together → exit `2`; `--task` + `--task-file` together → exit `2`; unknown subcommand → exit `2`.
     - `probe --provider mock --mode bar` (inline) and `--mode car` with `SupportsReadOnlyTools: true` mock (verifying `WorkspaceDir`, `ToolPolicyReadOnly`, and echoed nonce equality — plus wrong-nonce failure!).
     - Signal/context interruption test verifying `workspace.Close()` runs and exit code is `130`.
     - `version` subcommand returns exit `0`.
2. **Deliberate Break / Stress Check**
   - Have CAR tool-capable mock return a valid-schema JSON with a *wrong* nonce token and verify `probe` fails (proves nonce equality check is not bypassed by schema-only validation).
   - Run `skeptics stage --mode car --repo <malicious-skeptics-yaml> --target foo.txt` and verify exit code `3` and zero staged files.
3. **Green (Minimal Implementation)**
   - Implement `cmd/skeptics/main.go` and `internal/cli/{root,stage,probe}.go`.
   - Pass command: `go test -race -v ./cmd/... ./internal/cli/...`
4. **Refactor & Stage Exit**
   - Build binary (`go build ./cmd/skeptics`) and run full verification suite.
   - Write `internal/cli/context.md` and `cmd/skeptics/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...`
  - `go test -race ./...`
  - `go build -o skeptics.exe ./cmd/skeptics` (Windows) / `go build ./cmd/skeptics` (Linux)
- **Live User-Facing Smoke Punchlist:**
  - [ ] `skeptics version` → exits `0`.
  - [ ] `skeptics stage --mode bar --target docs/prd.md` → prints BAR manifest containing only `targets/01-prd.md` (no `.git`, no `Previous_chats.txt`), cleans up temp dir.
  - [ ] `skeptics stage --mode car --repo . --target docs/prd.md` → prints CAR manifest containing `targets/` + `repo/` files (excluding `.git/` and secrets), cleans up temp dir.
  - [ ] `skeptics probe --profile ci --mode bar` (using built-in `ci`/`mock` profile) → exits `0`, prints validated JSON.
  - [ ] `skeptics probe --profile daytime --mode bar` (live `claude` subscription, no API key) → exits `0`, prints validated probe JSON.
  - [ ] `skeptics probe --profile daytime --mode car` (live `claude` subscription) → exits `0`, proves Claude read the synthetic staged file and echoed the exact nonce via `--restricted --tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep"` without permission denials.
  - [ ] *(Optional when Ollama daemon is running)* `skeptics probe --profile overnight --mode bar` (or `--provider ollama --model qwen3.5:9b`) → exits `0`, prints validated JSON.
- **CI & Ship:**
  - Commit M1 + docs/specs/plans, push to `origin` (`pruuk/council_of_skeptics`), watch GitHub Actions CI (`ubuntu-latest` + `windows-latest`) pass via `gh run watch`, and update GitHub issue `#2`.
- **Expected `context.md` Updates:**
  - `cmd/skeptics/context.md`
  - `internal/cli/context.md`
  - `internal/config/context.md`
  - `internal/evidence/context.md`
  - `internal/provider/context.md`
  - `internal/secerr/context.md`

## Adversarial Review Log
- **Findings addressed (from 2 independent blind plan reviewers):**
  - Moved third-party deps to the stages that first import them (`yaml.v3` Stage 2, `doublestar/v4` Stage 4, `jsonschema/v6` + `golang.org/x/sys` Stage 5); replaced unmaintained `sabhiram/go-gitignore` with a deterministic `doublestar/v4`-backed `.gitignore` matcher.
  - Fixed `ExitCode` to map ONLY `secerr.ErrInterrupted -> 130` (never raw `context.Canceled`) with explicit sentinel precedence.
  - Hardened repo-local `skeptics.yaml` loading: `os.OpenRoot` + `io.LimitReader(64 KiB + 1)`, reject multi-doc & `yaml.AliasNode`, verify `rules` via `os.OpenRoot` + `EvalSymlinks`, discard `rules`/`extra_exclude_globs` on CAR→BAR downgrade, and tightened `model` regex to `^[a-zA-Z0-9][a-zA-Z0-9._:/-]*$`.
  - Hardened `safeGitRunner` & `scanGitConfig`: added `diff.external`, `[include]`/`[includeIf]`, `core.hooksPath`, `core.gitProxy`, `core.askPass`, `extensions.partialClone`, worktree `commondir`, `GIT_CEILING_DIRECTORIES`, inherited `GIT_*` env stripping, and bounded non-deadlocking stdout/stderr capture.
  - Fixed Unix FIFO hang by calling `root.Stat` + `O_NONBLOCK` before reading; fixed `--target <dir>` `WalkDir` to explicitly fail closed on escaping symlinks & Windows NTFS junctions; locked down Unix perms `0400`/`0500` bottom-up (including `ws.Dir`) and restored `0700`/`0600` top-down in idempotent `Close()`.
  - Hardened `claude` & `ollama` adapters: concurrent bounded stdout/stderr readers + kill-on-overflow (no pipe deadlock), case-insensitive Windows env allowlist, `WorkspaceDir != ""` fail-closed guard, Unix `Setpgid` + `-pid` kill & Windows Job Object `ERROR_ACCESS_DENIED` tolerance, OS-independent `.cmd` shim parser tested cross-platform, `Provider` factory `New()`, `url.Parse` scheme pre-check + body-read `ErrTimeout` unwrap.
  - Added `probe --mode car` exact nonce-equality assertion + `SupportsReadOnlyTools: true` mock test, BAR/probe malicious-repo-config ignore tests, `os.Exit(run())` defer-safety in `main.go`, repeatable flag tests, and `--profile` live smoke tests.
- **Findings disputed:** None. Every substantive finding was valid and folded into the plan.
