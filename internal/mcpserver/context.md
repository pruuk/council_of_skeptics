# `internal/mcpserver`

## Purpose
Implements the local Model Context Protocol (MCP) server for Council of Skeptics on top of `github.com/modelcontextprotocol/go-sdk/mcp`, consuming `internal/service` directly via the narrow `Backend` interface (`var _ Backend = (*service.Service)(nil)`). Never imports `internal/cli`.

## Key Files
- `server.go` — `Config`, `Backend` interface, `Server`/`NewServer`, MCP caller override bounds (`max_concurrency` `[1, 16]`, `max_reviewers` `[1, 20]`, `max_retries` `[0, 5]`, `timeout` `(0, 30m]`, bare `provider: "cli"` rejection), optional fail-fast `--max-concurrent-reviews` semaphore, explicit `additionalProperties: false` input schemas, and handlers for all 4 tools (`skeptics_review`, `skeptics_estimate`, `skeptics_list_charters`, `skeptics_probe`).
- `roots.go` — `RootAllowlist` (`ParseRoots`, `ResolveAndCheck`) enforcing optional `--root` directory confinement with dual-root (`absRoot` + `canonRoot`) lexical pre-checks, canonical path rewriting via `evidence.CanonicalizePath`, and ancestor-walk symlink/junction existence-oracle prevention.
- `errors.go` — `ErrBusy` sentinel and deterministic 8-category tool error mapping (`canceled` > `timeout` > `busy` > `trust_boundary` > `isolation` > `validation` > `provider` > `internal`) returned as `CallToolResult{IsError: true}` without terminating the MCP session.
- `progress.go` — Per-call mutex-guarded monotonic `progressEmitter` mapping `"stage1".."stage5"` → `1..5` (`total: 5`) for best-effort `notifications/progress`.
- `transport.go` — Cancel-aware `io.ReadCloser` + non-closing `io.WriteCloser` for `mcp.IOTransport`, `Serve`, and `Server.Run` with `sync.WaitGroup` handler drain and clean-EOF (`io.EOF` / `mcp.ErrConnectionClosed`) → `nil` normalization.
- `roots_test.go`, `server_test.go` — Unit and in-memory SDK protocol client↔server tests covering allowlist/junction/oracle/implicit-CWD guards, schemas, forbidden fields, all 4 tools, progress notifications, concurrency/busy cap, all 8 error categories, deterministic cleanup-barrier shutdown, and blocked-pipe cancellation.

## Invariants
- Never import `internal/cli`.
- All tool input schemas MUST set `"additionalProperties": false` and omit CLI-only/host-write fields (`config`, `task_file`, `max_inline_bytes`, `out`, `json_out`, `keep_stage`, `fail_on`).
- Explicit host paths (`repo`, `targets`, `rules`) MUST be validated and rewritten via `RootAllowlist.ResolveAndCheck` strictly before calling `Backend.ResolveEffectiveMode` for the implicit-CWD guard.
- `[trust_boundary]` errors MUST reference only the caller-supplied path string (never resolved host paths or symlink targets).
