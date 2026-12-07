# Plan: M6 — MCP Server Mode

- **Spec:** [m6-mcp-server.md](../specs/m6-mcp-server.md)
- **Issue / Epic:** `#7` (Parent: `#1`)
- **Status:** `Approved`

## Overview & Unification Targets
This plan implements M6 (`skeptics mcp`) in 4 discrete Red/Green/Refactor stages:
1. **Stage 1:** Harden path canonicalization in `internal/evidence` (kernel/component-aware symlink + multi-hop Windows NTFS junction canonicalizer, plus case-aware lexical containment) and add a synchronous `OnProgress` hook to `internal/review`.
2. **Stage 2:** Extract the shared, stdout-free application core into `internal/service` (Option C) — including `providerFlags` validation, `OnProgress` Stage 1→4 plumbing, and `ListCharters` — and convert `internal/cli` into a thin flag/formatting layer with zero behavioral drift.
3. **Stage 3:** Build `internal/mcpserver` on `github.com/modelcontextprotocol/go-sdk/mcp` directly consuming `internal/service` (zero adapter glue), with dual-root `--root` allowlist (including ancestor-symlink existence-oracle prevention and strict pre-`ResolveEffectiveMode` ordering), caller bounds, optional `--max-concurrent-reviews`, monotonic progress notifications, cancel-aware `IOTransport`, graceful `sync.WaitGroup` shutdown, and all 4 MCP tools.
4. **Stage 4:** Wire `skeptics mcp` in `internal/cli/mcp.go` + `cmd/skeptics/main.go` stdout protection, add portable real-subprocess stdio smoke tests, and write `docs/mcp.md` + `docs/docker.md` MCP section.

**Shared helpers reused/unified:**
- `internal/evidence.CanonicalizePath`, `CheckContainedPath`, `IsLexicallyContained` (shared by `evidence.Stage` and `mcpserver.RootAllowlist`).
- `internal/service.Service` (`Review`, `Estimate`, `Probe`, `ListCharters`, `Stage`, `ValidateTrustedConfig`, `ResolveEffectiveMode`, `NewSyncWriter`) shared by both `internal/cli` and `internal/mcpserver`.
- `internal/review.Request.OnProgress` consumed by `internal/service` → `internal/mcpserver`.

---

## Stage 1: Canonical Path Hardening (`internal/evidence`) & `OnProgress` Hook (`internal/review`)
**Files touched:** `internal/evidence/containment.go`, `internal/evidence/canonical_windows.go`, `internal/evidence/canonical_unix.go`, `internal/evidence/stage.go`, `internal/evidence/containment_test.go`, `internal/evidence/context.md`, `internal/review/types.go`, `internal/review/orchestrator.go`, `internal/review/orchestrator_test.go`, `internal/review/context.md`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `evidence.CanonicalizePath(path string) (string, error)`:
       - Preserves underlying OS errors via `%w` (so `errors.Is(err, os.ErrNotExist)` stays intact for callers).
       - **Windows (`canonical_windows.go`):** Resolves `filepath.Abs`, opens the path via `windows.CreateFile` with `FILE_FLAG_BACKUP_SEMANTICS` (handles both files and directories, resolving **both intermediate and trailing** symlinks and chained NTFS junctions in the kernel), calls `windows.GetFinalPathNameByHandle(..., FILE_NAME_NORMALIZED)`, normalizes `\\?\X:\...` → `X:\...` and `\\?\UNC\...` → `\\...`, and fails closed with `secerr.ErrIsolation` on unresolvable volume-GUID/device paths or errors (wrapping `os.ErrNotExist` when the target does not exist).
       - **Unix (`canonical_unix.go`):** Resolves `filepath.Abs` + `filepath.EvalSymlinks` (which resolves all intermediate and trailing symlinks on Unix, detecting loops via kernel `ELOOP`), wrapping errors with `secerr.ErrIsolation` while preserving `%w`.
     - `evidence.IsLexicallyContained(baseAbs, candAbs string) bool`: pure lexical `filepath.Rel` check without touching the filesystem; on `runtime.GOOS == "windows"`, case-folds (`strings.ToLower`) both cleaned absolute paths before `filepath.Rel` so differing directory/file case (`C:\Workspace` vs `C:\workspace\main.go`) does not false-reject.
     - Upgrade `evidence.CheckContainedPath`, `stage.go`'s `checkSymlinkOrJunctionContained`, `canonRepoRoot` (`stage.go:78`), and `canonTarget` (`stage.go:265`) to use `CanonicalizePath` (preserving `secerr.ErrValidation` wrapping at `stage.go:78,265`).
     - Add `OnProgress func(stage, message string)` to `review.Request`; invoke synchronously from `review.Run`'s orchestrator goroutine before Stage 2 (`"stage2"`), Stage 3 (`"stage3"`, omitted when Stage 3 short-circuits), and Stage 4 (`"stage4"`).
   - **Failing tests to write:**
     - `internal/evidence/containment_test.go`:
       - Multi-hop symlink chain inside root escaping outside root → rejected with `secerr.ErrIsolation`.
       - Symlink cycle (`a -> b -> a`) → fails closed with `secerr.ErrIsolation`.
       - Missing path preserves `errors.Is(err, os.ErrNotExist)` alongside `secerr.ErrIsolation`.
       - `IsLexicallyContained` matrix: exact match, nested subpath, prefix collision (`/tmp/proj-evil` vs `/tmp/proj`), `..` traversal, and Windows mixed-case directory segments (`C:\Workspace` vs `C:\workspace\main.go`).
       - Windows-specific test (`mklink /J` in `t.TempDir()`): verifies both an **intermediate** NTFS junction (`root\junc\secret.txt` where `junc -> outside`) and a **2-hop chained** NTFS junction (`root\j1 -> root\j2 -> outside`) fail closed under `CheckContainedPath` and resolve to the true final target under `CanonicalizePath`.
     - `internal/review/orchestrator_test.go`:
       - Verify `OnProgress` receives `["stage2", "stage3", "stage4"]` in strict order on normal multi-finding run.
       - Verify `OnProgress` receives `["stage2", "stage4"]` (skipping `"stage3"`) when Stage 2 yields 0 findings or 1 charter.
       - Verify `OnProgress` is nil-safe.
   - **Key interface / pseudocode:**
     ```go
     // canonical_windows.go
     func CanonicalizePath(path string) (string, error) {
         abs, err := filepath.Abs(path)
         if err != nil {
             return "", fmt.Errorf("%w: abs %q: %w", secerr.ErrIsolation, path, err)
         }
         p16, err := windows.UTF16PtrFromString(abs)
         if err != nil { ... }
         h, err := windows.CreateFile(p16, 0,
             windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
             nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
         if err != nil {
             return "", fmt.Errorf("%w: open %q: %w", secerr.ErrIsolation, path, err)
         }
         defer windows.CloseHandle(h)
         finalPath, err := getFinalPathName(h) // strips \\?\X:\ -> X:\, \\?\UNC\ -> \\, rejects Volume{...}
         ...
     }
     ```

2. **Deliberate Break / Stress Check**
   - Temporarily bypass `GetFinalPathNameByHandle` (return `filepath.EvalSymlinks(abs)` on Windows) → confirm the intermediate + 2-hop NTFS junction test in `containment_test.go` fails; restore.
   - Temporarily remove `"stage3"` emission in `orchestrator.go` → confirm `orchestrator_test.go` fails; restore.

3. **Green (Minimal Implementation)**
   - Implement `CanonicalizePath` (`canonical_windows.go`, `canonical_unix.go`) & `IsLexicallyContained` (`containment.go`), update `CheckContainedPath` and `stage.go` (`78, 265, 739-753`).
   - Add `OnProgress` to `review.Request` (`types.go`) and emit `"stage2"`, `"stage3"`, `"stage4"` synchronously in `orchestrator.go`.
   - Run: `go vet ./internal/evidence/... ./internal/review/... && go test -count=1 ./internal/evidence/... ./internal/review/...`.

4. **Refactor & Stage Exit**
   - Confirm zero duplicate symlink/junction containment logic remains in `stage.go`.
   - Update `internal/evidence/context.md` and `internal/review/context.md`.

---

## Stage 2: Extract Shared `internal/service` Core & Thin `internal/cli` Layer
**Files touched:** `internal/service/{service.go,bootstrap.go,review.go,estimate.go,probe.go,stage.go,charters.go,mock.go,service_test.go,context.md}`, `internal/cli/{root.go,bootstrap.go,review.go,estimate.go,probe.go,stage.go,review_mock.go,cli_test.go,review_test.go,estimate_test.go,context.md}`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `service.Service` carries injectable `ProviderFactory`, `LoadOptionsHook`, and `OnWorkspace` (documented as requiring concurrency-safety under concurrent MCP calls); **no** method accepts `stdout io.Writer`.
     - `service.NewSyncWriter(w io.Writer) io.Writer` is idempotent (returns `w` directly if already `*syncWriter`; `io.Discard` if `nil`) and used in `Review`, `Estimate`, `Probe`, and `Stage`.
     - Shared validation moved into `internal/service` (enforced identically for CLI and MCP):
       - Blank/whitespace element rejection for `targets`, `rules`, `charters`, and whitespace-only `repo` (`secerr.ErrValidation`).
       - `profile != "" && provider != ""` mutual exclusion (`secerr.ErrValidation`).
       - `config.ValidateModel(req.Model)` whenever `req.Model != ""` (including when `req.Provider != ""`, closing CLI-flag injection!).
       - Bare `provider == "cli"` rejection (`secerr.ErrValidation`).
       - `*MaxReviewers <= 0`, `*MaxConcurrency <= 0`, `*MaxRetries < 0`, `Timeout < 0` rejection (`secerr.ErrValidation`).
     - `service.ReviewRequest` carries `OnProgress func(stage, message string)` (emitting `"stage1"` after `prepareReviewPanel` succeeds and forwarding `"stage2"`–`"stage4"` from `review.Run`), plus CLI-only fields (`KeepStage`, `TaskFile`, `MaxInlineBytes`) left zeroed by MCP. Preserves `--keep-stage` `stderr` logging (`skeptics: kept staged workspace: <dir>`) strictly after `prepareReviewPanel` and before `review.Run`.
     - `service.StageOutput` captures `{Manifest evidence.Manifest, WorkspaceDir string}` before `ws.Close()` (keeping `ws` only when `KeepStage == true`). `service.ReviewOutput` carries `{Result review.Result}`. `buildTargetSummary` moves to `internal/service`.
     - `service.ValidateTrustedConfig(configPath string) error` runs Phase-1 `config.Load(AllowRepoConfig: false, ExplicitConfigPath: configPath)`.
     - `service.ResolveEffectiveMode(req ModeCheckRequest) (evidence.Mode, error)` runs Phase-1 trusted config + `estimator.ClassifyInputs` to determine whether an omitted-`repo` MCP call resolves to CAR (used by `--root` implicit-CWD guard).
     - `service.ListCharters` enforces Phase-1 trusted `DefaultMode` suppression (`mode == "bar"` or (`mode == ""` && trusted `DefaultMode == "bar"`)), implements exact `mode`/`target_kind` filtering, rejects invalid `mode` (`"auto"`) or `target_kind` (`ErrValidation`), and initializes both `Charters` and `ActivationSignals` to non-nil `[]`.
     - `service.Probe` defaults empty `mode == ""` to `evidence.ModeBAR` (rejecting `"auto"` with `ErrValidation`); `service.ProbeResult` carries JSON fields (`Status`, `Mode`, `Provider`, `Model`, `Delivery`, `NonceVerified`, `DurationMs`) plus `json:"-"` CLI fields (`Duration time.Duration`, `Output string`).
   - **Failing tests to write (`internal/service/service_test.go`):**
     - `NewSyncWriter` idempotency + concurrent write `-race` safety.
     - Shared validation: blank `targets`/`rules`/`charters`/`repo`, `profile`+`provider` conflict, invalid `model: "--bad"` when `provider != ""`, bare `provider: "cli"`, `*MaxReviewers <= 0`, `*MaxConcurrency <= 0`, `*MaxRetries < 0`, `Timeout < 0`.
     - `ValidateTrustedConfig` rejects missing/invalid/untrusted config and accepts valid config.
     - `Review` emits `OnProgress` sequence `["stage1", "stage2", "stage3", "stage4"]` (and `["stage1", "stage2", "stage4"]` when Stage 3 skips).
     - `ListCharters`: all 12 built-ins, CAR repo charters, `mode: "bar"` suppression, trusted `default_mode: bar` suppression when `mode == ""`, explicit `mode: "car"` override, `mode`-only / `target_kind`-only / both filtering, invalid `mode` (`"auto"`) / `target_kind`, non-nil empty slices.
     - `Probe`: BAR (`delivery: "none"`, `nonce_verified: false`), CAR (`delivery: "inline"|"read-only-tools"`, `nonce_verified: true`), `""` → `"bar"`, `"auto"` rejected.
     - White-box `loadTwoPhaseConfig` tests split out from `internal/cli/review_test.go:434, 630` (keeping the end-to-end `r.Run("review", ...)` and `r.Run("stage", ...)` assertions in `internal/cli/review_test.go`!).
   - **Key interface / pseudocode:**
     ```go
     package service

     type Service struct {
         ProviderFactory func(cfg provider.ProviderConfig) (provider.Provider, error)
         LoadOptionsHook func(opts *config.LoadOptions)
         OnWorkspace     func(dir string) // must be concurrency-safe under concurrent MCP calls
     }

     func (s *Service) ValidateTrustedConfig(configPath string) error
     func (s *Service) ResolveEffectiveMode(req ModeCheckRequest) (evidence.Mode, error)
     func (s *Service) Review(ctx context.Context, req ReviewRequest, stderr io.Writer) (ReviewOutput, error)
     func (s *Service) Estimate(ctx context.Context, req EstimateRequest, stderr io.Writer) (EstimateJSON, error)
     func (s *Service) Probe(ctx context.Context, req ProbeRequest, stderr io.Writer) (ProbeResult, error)
     func (s *Service) Stage(ctx context.Context, req StageRequest, stderr io.Writer) (StageOutput, error)
     func (s *Service) ListCharters(req ListChartersRequest) (ListChartersResult, error)
     ```

2. **Deliberate Break / Stress Check**
   - Temporarily remove `config.ValidateModel(req.Model)` from `internal/service` → confirm `service_test.go` catches `provider: "claude", model: "--bad"`; restore.
   - Temporarily remove `default_mode: bar` suppression in `service.ListCharters` → confirm `service_test.go` catches untrusted repo charter leak; restore.

3. **Green (Minimal Implementation)**
   - Move `bootstrap.go` core, `review_mock.go` (`DefaultReviewMockConfig`), `ExtractProbeToken`, `EstimateJSON` types, and `Review`/`Estimate`/`Probe`/`Stage`/`ListCharters` into `internal/service`.
   - Keep `internal/cli` thin:
     - `Runner` adds `Stdin io.Reader` and `service() *service.Service`.
     - `internal/cli/estimate.go` exports `type EstimateJSON = service.EstimateJSON`, `type EstimateMetricsJSON = service.EstimateMetricsJSON`, `type EstimateSelectionJSON = service.EstimateSelectionJSON`.
     - `internal/cli/review.go`, `estimate.go`, `probe.go`, `stage.go` parse CLI flags, enforce CLI-only guards (`--out`, `--json-out`, `--fail-on`, explicit `--mode ""` rejection on `probe`), call `r.service().*`, and format stdout.
     - Update `cli_test.go:319,365` to `service.ExtractProbeToken`, `review_test.go` 5 call sites to `service.DefaultReviewMockConfig`, and split the 2 hybrid `loadTwoPhaseConfig` tests cleanly so zero CLI end-to-end coverage is lost.
   - Run: `go vet ./... && go test -count=1 ./...`.

4. **Refactor & Stage Exit**
   - Delete `internal/cli/review_mock.go`; verify `internal/service` imports neither `internal/cli` nor `internal/mcpserver`.
   - Create `internal/service/context.md` and update `internal/cli/context.md`.

---

## Stage 3: `internal/mcpserver` Package (Guards, 4 Tools, Progress, Concurrency & Shutdown)
**Files touched:** `go.mod`, `go.sum`, `internal/mcpserver/{roots.go,errors.go,progress.go,transport.go,server.go,roots_test.go,server_test.go,context.md}`

1. **Red (Tests & Guards First)**
   - **Dependency:** `go get github.com/modelcontextprotocol/go-sdk` (pinned in `go.mod`/`go.sum`).
   - **Guards:**
     - Compile-time check: `var _ Backend = (*service.Service)(nil)`.
     - `RootAllowlist` (`roots.go`):
       - `ParseRoots(raw []string) (*RootAllowlist, error)` rejects empty/whitespace entries (`secerr.ErrValidation`), verifies each root exists and is a directory, and stores both cleaned `absRoot` (`filepath.Abs`) and `canonRoot` (`evidence.CanonicalizePath`).
       - `ResolveAndCheck(candidate string) (string, error)`:
         1. Reject empty/whitespace with `secerr.ErrValidation`.
         2. Compute `absCand, err := filepath.Abs(candidate)`.
         3. Lexical pre-check: require `evidence.IsLexicallyContained(r.absRoot, absCand) || evidence.IsLexicallyContained(r.canonRoot, absCand)` for at least one root; else immediately return `secerr.ErrTrustBoundary` referencing **only** `candidate` (no filesystem stat/existence oracle, no host path leakage).
         4. Call `canonCand, err := evidence.CanonicalizePath(absCand)`:
            - If `err != nil`: walk ancestor components from `absCand` up to the matched `absRoot`/`canonRoot`. If **any** ancestor is a symlink/reparse point (`os.Lstat` has `ModeSymlink|ModeIrregular`), or if the deepest existing ancestor canonicalizes outside `canonRoot`, or if `!errors.Is(err, os.ErrNotExist)`, fail closed with `secerr.ErrTrustBoundary` (referencing only `candidate`). Return `secerr.ErrValidation` **only** when every existing ancestor inside the root is a real directory contained in `canonRoot` and the leaf fails with `os.ErrNotExist`.
         5. Verify `evidence.IsLexicallyContained(r.canonRoot, canonCand)` for at least one root; else return `secerr.ErrTrustBoundary` (referencing only `candidate`, never `canonCand` or symlink targets). Return `canonCand`.
       - **Strict ordering for implicit-CWD guard:** In `skeptics_review` and `skeptics_estimate`, validate and rewrite all explicit host paths (`repo`, `targets`, `rules`) via `allowlist.ResolveAndCheck` **strictly before** calling `backend.ResolveEffectiveMode` (passing the canonicalized `targets`). Only then, if `repo == ""` and allowlist is active: if `strings.TrimSpace(diff) != ""` or effective mode is `evidence.ModeCAR`, call `allowlist.ResolveAndCheck(".")`; on failure return `secerr.ErrTrustBoundary` hinting to pass an explicit `repo` inside `--root` (or `mode: "bar"` for BAR spec reviews).
     - MCP caller override bounds (validated before `Backend` call):
       - `max_concurrency != nil`: `[1, 16]`
       - `max_reviewers != nil`: `[1, 20]`
       - `max_retries != nil`: `[0, 5]`
       - `timeout != ""`: valid Go duration in `(0, 30m]` (whitespace-only, `<= 0`, or `> 30m` rejected)
       - `provider == "cli"`: rejected (`secerr.ErrValidation`)
     - Explicit `"additionalProperties": false` on all 4 tool input schemas (set explicitly on `mcp.Tool.InputSchema` if SDK does not emit it by default).
     - Deterministic 8-category error mapping (`errors.go`): `canceled` > `timeout` > `busy` > `trust_boundary` > `isolation` > `validation` > `provider` (`provider.Err*` + `review.ErrSemanticValidation`) > `internal`, returned as `(&mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "[<cat>] <msg>"}}}, nil, nil)`.
     - Non-blocking semaphore for `--max-concurrent-reviews` (`N > 0`: fail-fast `busy`; `N == 0`: unlimited).
     - Monotonic `progressEmitter` (`progress.go`): maps `"stage1".."stage5"` → `1..5`, enforces `progress > lastProgress` under mutex, skips when `ctx.Err() != nil`, logs delivery errors to `stderr`.
     - Cancel-aware `io.ReadCloser` + non-closing `io.WriteCloser` (`transport.go`) for `mcp.IOTransport`: `Read` unblocks immediately on `ctx.Done()` or `Close()` without closing caller-owned `r.Stdin`/`stdout`. `Serve` tracks active handlers in a `sync.WaitGroup` (waiting for canceled handlers' cleanup before returning) and normalizes clean EOF (`io.EOF` / `mcp.ErrConnectionClosed` when `ctx.Err() == nil`) to `nil`.
   - **Failing tests to write:**
     - `internal/mcpserver/roots_test.go`:
       - `ParseRoots` rejects `""`, `"   "`, non-existent path, regular file.
       - Symlinked `--root` accepts paths under both `absRoot` and `canonRoot`.
       - Lexical out-of-root non-existent path returns `secerr.ErrTrustBoundary` (no existence oracle) and error message does not contain resolved host paths.
       - Intermediate symlink escape (`root/escape/nonexistent` where `escape -> /outside`) and intermediate dangling symlink (`root/dangling/sub`) both fail with `secerr.ErrTrustBoundary` (no outside-root existence oracle).
       - Prefix collision (`/tmp/proj-evil` vs `/tmp/proj`), `..` traversal, symlink escape, and Windows 2-hop NTFS junction escape all fail with `secerr.ErrTrustBoundary`.
       - Ordering + implicit CWD guard: out-of-root `targets` rejected before `ResolveEffectiveMode`; `repo == ""` + CAR/diff fails when CWD is outside `--root`; `repo == ""` + `mode: "auto"` on `.md` spec succeeds when CWD is outside `--root`; whitespace-only `diff: "   "` does not trigger implicit-CWD guard.
     - `internal/mcpserver/server_test.go` (official SDK `mcp.NewClient` + `mcp.NewInMemoryTransports()` + real `*service.Service` / fake `Backend`):
       - Startup validation fails on invalid `--config`, bad `--root`, `--max-concurrent-reviews < 0`.
       - `tools/list` returns all 4 tools with `additionalProperties: false` and none of `config`/`task_file`/`max_inline_bytes`/`out`/`json_out`/`keep_stage`/`fail_on`.
       - Runtime `tools/call` passing unknown forbidden fields (`config`, `out`, `task_file`, `keep_stage`) is rejected.
       - `skeptics_review`: BAR & CAR, `include_json: false` (1 block) & `include_json: true` (2 blocks with `schema_version: 1` JSON), monotonic `notifications/progress` (5-step & Stage-3-skip), client cancellation cancels provider and waits for cleanup before `Serve` returns (using a deterministic cleanup barrier in a fake `Backend`).
       - `skeptics_estimate`: valid `EstimateJSON`, zero LLM calls.
       - `skeptics_list_charters`: built-ins, CAR repo charters, `mode: "bar"` suppression, trusted `default_mode: bar` suppression, out-of-root `repo` rejected even when `mode: "bar"`, `mode`/`target_kind` filtering, non-nil slices.
       - `skeptics_probe`: BAR & CAR JSON contract, `"auto"` rejection.
       - Override bounds & shared validation: `timeout: "0s"`, `"-5s"`, `"   "`, `"31m"`, `max_concurrency: 0/-1/17`, `max_reviewers: 0/-1/21`, `max_retries: -1/6`, `provider: "cli"`, `profile`+`provider` conflict, `model: "-bad"` all return `[validation]`.
       - Concurrency: 2 simultaneous `skeptics_review` calls succeed under default `MaxConcurrentReviews: 0` (under `-race`), and second call fails fast with `[busy]` under `MaxConcurrentReviews: 1` while `skeptics_estimate` still succeeds.
       - Error mapping: all 8 categories (including `review.ErrSemanticValidation` → `[provider]`) return `IsError: true` and keep session alive.
       - Blocked-pipe shutdown test: `Serve` over `io.Pipe` returns promptly when `ctx` is canceled even though `Reader` is blocked on unread pipe, and returns `nil` on clean EOF.
   - **Key interface / pseudocode:**
     ```go
     package mcpserver

     type Backend interface {
         ValidateTrustedConfig(configPath string) error
         ResolveEffectiveMode(req service.ModeCheckRequest) (evidence.Mode, error)
         Review(ctx context.Context, req service.ReviewRequest, stderr io.Writer) (service.ReviewOutput, error)
         Estimate(ctx context.Context, req service.EstimateRequest, stderr io.Writer) (service.EstimateJSON, error)
         Probe(ctx context.Context, req service.ProbeRequest, stderr io.Writer) (service.ProbeResult, error)
         ListCharters(req service.ListChartersRequest) (service.ListChartersResult, error)
     }

     var _ Backend = (*service.Service)(nil)
     ```

2. **Deliberate Break / Stress Check**
   - Temporarily remove `additionalProperties: false` from `skeptics_review` schema → confirm runtime forbidden-field test catches it; restore.
   - Temporarily remove `absRoot` from lexical pre-check → confirm symlinked `--root` test fails; restore.
   - Temporarily remove `WaitGroup.Wait()` on shutdown → confirm deterministic cleanup-barrier test fails (cleanup not yet finished when `Serve` returns); restore.

3. **Green (Minimal Implementation)**
   - Implement `roots.go`, `errors.go`, `progress.go`, `transport.go`, `server.go`.
   - Run: `go vet ./... && go test -count=1 -v ./internal/mcpserver/...`.

4. **Refactor & Stage Exit**
   - Review all 4 tool descriptions and JSON schemas for clarity to coding agents.
   - Create `internal/mcpserver/context.md`.

---

## Stage 4: `skeptics mcp` Subcommand, `main.go` Stdout Guard, Subprocess Smoke Test & Docs
**Files touched:** `cmd/skeptics/main.go`, `internal/cli/root.go`, `internal/cli/mcp.go`, `internal/cli/mcp_test.go`, `internal/cli/context.md`, `docs/mcp.md`, `docs/docker.md`

1. **Red (Tests & Guards First)**
   - **Guards:**
     - `cmd/skeptics/main.go`: before calling `cli.Run`, if `len(os.Args) > 1 && os.Args[1] == "mcp"`, capture `realStdout := os.Stdout`, set `os.Stdout = os.Stderr` with `defer func() { os.Stdout = realStdout }()`, and pass `realStdout` as `stdout` to `cli.Run`.
     - `internal/cli/mcp.go`: parses `--config`, repeatable `--root`, `--max-concurrent-reviews` (rejecting positional args and invalid values with `secerr.ErrValidation`), wraps `stderr` in a single server-wide `service.NewSyncWriter(stderr)`, and invokes `mcpserver.Serve`.
     - `internal/cli/root.go`: dispatches `"mcp"`, updates usage text and missing/unknown subcommand error messages to include `mcp`.
   - **Failing tests to write (`internal/cli/mcp_test.go`):**
     - Flag validation tests (`--max-concurrent-reviews -1`, missing `--root` dir, unexpected positional arg, `--help`).
     - Portable real-subprocess stdio smoke test:
       - Build `../../cmd/skeptics` into `filepath.Join(t.TempDir(), binName)` (with `.exe` suffix on `runtime.GOOS == "windows"`).
       - Isolate `cmd.Env` (temp `HOME`/`USERPROFILE`/`XDG_CONFIG_HOME`/`APPDATA`, stripping `SKEPTICS_*`) so host user config never interferes.
       - Connect via `mcp.NewClient` + `&mcp.CommandTransport{Command: cmd}` (`bin mcp --root <repoRoot>`), execute `tools/list` → `skeptics_list_charters` → `skeptics_estimate` (`profile: "ci"`) → `skeptics_review` (`profile: "ci"`, `mode: "bar"`, `include_json: true`) → `skeptics_probe` (`profile: "ci"`) → close session → wait for child exit (ensuring Windows releases `.exe` before `t.TempDir()` cleanup) and assert clean exit code `0`.

2. **Deliberate Break / Stress Check**
   - Temporarily add a stray `fmt.Println("debug")` in `service.Review` AND temporarily comment out `os.Stdout = os.Stderr` in `cmd/skeptics/main.go` → confirm the subprocess test fails (corrupted JSON-RPC); restore `os.Stdout = os.Stderr` → confirm the test passes even with the stray print; remove the stray print.

3. **Green (Minimal Implementation)**
   - Implement `cmd/skeptics/main.go` stdout capture/redirect for `mcp`, `internal/cli/mcp.go`, and `internal/cli/root.go` dispatch.
   - Author `docs/mcp.md` (Antigravity, Claude Code, and hardened Docker `docker run -i --rm --init --read-only --tmpfs /tmp:rw,noexec,nosuid,size=256m --tmpfs /home/skeptics:rw,noexec,nosuid,size=64m --cap-drop=ALL --security-opt=no-new-privileges -v "${PWD}:/workspace:ro" skeptics:latest mcp --root /workspace --max-concurrent-reviews 1` with host-vs-`/workspace` path note and provider credential guidance) and add a short pointer in `docs/docker.md`.
   - Run: `go vet ./... && go test -count=1 ./...`.

4. **Refactor & Stage Exit**
   - Verify Linux cross-compile (`GOOS=linux GOARCH=amd64 go vet ./...`).
   - Update `internal/cli/context.md`.

---

## Final Verification & Smoke Plan
- **Build & Test:**
  - `go vet ./...` (Windows + Linux `amd64` cross-compile)
  - `go test -count=1 ./...`
  - `docker build -t skeptics:m6-verify .` + `go test -tags=docker -count=1 -v ./test/docker/...` (verify M5 Docker image still builds and passes all 6 isolation tests cleanly with `go-sdk` added)
- **User-Facing Smoke Punchlist (Deterministic + Docker):**
  - Live `skeptics mcp` subprocess stdio round-trip (`initialize` → `tools/list` → `skeptics_list_charters` → `skeptics_estimate` → `skeptics_review` → `skeptics_probe` → clean EOF exit `0`) using `profile: "ci"`.
  - Live Dockerized `skeptics mcp` stdio round-trip (`docker run -i --rm --init --read-only ... -v "${PWD}:/workspace:ro" skeptics:m6-verify mcp --root /workspace --max-concurrent-reviews 1`) running `initialize` + `tools/list` + `skeptics_estimate`, then remove temporary `skeptics:m6-verify` image.
- **Live End-to-End Dogfooding Verification (Real Provider, Real Codebase):**
  - Verify live provider availability via `skeptics_probe` (`claude`, plus `ollama`/`gemini` if active locally).
  - Run a **real live BAR review** via `skeptics mcp` (`skeptics_review`) on a real artifact (e.g., `docs/specs/m6-mcp-server.md` or another target the user picks) and inspect the actual 3-tier Markdown report + Coverage & Blind-Spot Audit.
  - Run a **real live CAR review** via `skeptics mcp` (`skeptics_review`) against a real code diff/package in `skeptics_council` itself (e.g., `internal/mcpserver` or the M6 diff), verifying real multi-stage execution, structured JSON conformance, progress notifications, and triaging any real findings the Council surfaces before closing Epic `#1`.
- **CI & Ship:**
  - Commit M6 on `master`, push, check GitHub Actions CI, and close Issue `#7`.
- **Expected `context.md` Updates:**
  - `internal/evidence/context.md`
  - `internal/review/context.md`
  - `internal/service/context.md` (new)
  - `internal/mcpserver/context.md` (new)
  - `internal/cli/context.md`

## Adversarial Review Log
- **Findings addressed:**
  - Upgraded Stage 1 `CanonicalizePath` on Windows to kernel `windows.GetFinalPathNameByHandle` (`FILE_FLAG_BACKUP_SEMANTICS`), defeating both intermediate and multi-hop NTFS junctions and `\??\`/`\\?\` verbatim path mangling while preserving `%w` OS errors; upgraded `stage.go:78,265` as well.
  - Added Windows case-folding (`strings.ToLower`) in `IsLexicallyContained`.
  - Added `OnProgress` Stage 1→4 plumbing, `config.ValidateModel`, `profile`+`provider` mutual exclusion, `*int` bounds, `KeepStage` stderr ordering, `StageOutput`/`ReviewOutput`, `buildTargetSummary`, and `Estimate` `NewSyncWriter` into Stage 2 `internal/service`.
  - Fixed Stage 2 `internal/cli` test migration (`service.ExtractProbeToken`, `service.DefaultReviewMockConfig`, splitting the 2 hybrid `loadTwoPhaseConfig` tests without dropping CLI end-to-end coverage).
  - Closed both Stage 3 `--root` existence oracles (validate/canonicalize explicit paths strictly before `ResolveEffectiveMode`; walk ancestors on canonicalization failure; never leak `canonCand`/symlink targets in `[trust_boundary]` errors; trim `diff`; reject empty `--root` in `ParseRoots`).
  - Specified cancel-aware `io.ReadCloser` adapter in Stage 3 `transport.go`, added lower-bound/whitespace/`model`/`profile`+`provider`/BAR-out-of-root tests, made all break checks falsifiable (including deterministic cleanup barrier for `WaitGroup`), and made Stage 4 subprocess smoke test Windows/Linux portable with `.exe` suffix and isolated `cmd.Env`.
- **Findings disputed:** None.
