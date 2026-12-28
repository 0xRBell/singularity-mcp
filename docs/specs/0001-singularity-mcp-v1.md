# Singularity MCP v1

**One-liner:** `singularity-mcp` owns the local HTTP daemon, SQLite state, ACP **Provider** subprocess pool, MCP Streamable HTTP + `stdio` bridge, and embedded Svelte 5 dashboard; **Harnesses** own high-level orchestration and **Providers** own model inference and agent loops.
**Status:** Implemented
**Depends on:** None
**References:** [GLOSSARY.md](../../GLOSSARY.md), [ADR 0001: Local HTTP daemon with thin stdio bridge](../adr/0001-local-daemon-with-stdio-bridge.md)

## 1. Non-Goals & Scope Fence
- **Do NOT implement multi-user auth, TLS termination, or remote hosting.** Leave only an optional `auth_token` bearer-token middleware seam on the HTTP listener for future remote/tunnel use.
- **Do NOT implement an ACP server (agent) mode.** This service is strictly an ACP Client + MCP Server.
- **Do NOT implement cross-Session orchestration, DAG workflows, or built-in prompt chaining inside the daemon.** Orchestration belongs to the calling **Harness**.
- **Do NOT implement automatic Provider binary installation or package-manager downloads.** Auto-detection checks `$PATH` only; missing binaries are surfaced as unavailable in the UI and `list_providers`.
- **Do NOT implement token cost billing or external telemetry exporters.** Persist raw ACP usage metadata in SQLite as a nullable JSON column (`usage_json`) as a seam for future reporting.
- **Do NOT implement WebSockets.** Real-time dashboard streaming uses Server-Sent Events (SSE) only.
- **Do NOT expose raw ACP event firehoses in MCP tool responses.** Full event logs live in SQLite and the dashboard; MCP responses return compact final text and metadata only.

## 2. Invariants & Security Boundaries
- **Loopback-only by default:** The HTTP daemon binds to `127.0.0.1:4737` by default. Non-loopback bind addresses require explicit configuration (`host` flag/config).
- **Optional bearer auth:** When `auth_token` is non-empty in config, every request to `/mcp` and `/api/*` (including `/api/events`) MUST present `Authorization: Bearer <token>` (or `?token=<token>` for `EventSource` SSE) or receive HTTP `401`.
- **Workspace (`cwd`) validation:** Every `create_session` call MUST resolve `cwd` to a canonical absolute path (`filepath.EvalSymlinks` + `filepath.Abs`), verify it exists and is a directory, and — when `allowed_roots` is non-empty — verify `cwd` is equal to or a descendant of at least one configured root. Reject violations with a clear error before spawning any subprocess.
- **Client `fs` & `terminal` confinement:** ACP `fs/read_text_file`, `fs/write_text_file`, and `terminal/create` callbacks MUST canonicalize target paths and reject any path outside the **Session**'s `cwd`.
- **Permission Policy enforcement:** Every ACP `session/request_permission` callback and every mutating client `fs/write_text_file` or `terminal/create` callback MUST pass through the **Session**'s **Permission Policy**:
  - `read-only`: auto-approve read/search actions; auto-reject write/edit/shell/destructive actions.
  - `auto-approve`: auto-approve all permission requests.
  - `ask-ui`: persist a `pending` **Permission Request**, transition the **Run** to `waiting_permission`, emit an SSE event, and block until resolved via the dashboard API or until `permission_timeout_seconds` (default `300`) elapses, at which point auto-deny with reason `timeout`.
- **Single active Run per Session:** At most one **Run** per **Session** may be in `running` or `waiting_permission` state at any time. Overlapping `resume_session` calls on a busy **Session** MUST be rejected with error code `session_busy`.
- **Storage layering:** Only `internal/store` executes SQL. All database writes use parameterized queries against embedded pure-Go SQLite (`modernc.org/sqlite`) in WAL mode with `busy_timeout=5000`.
- **Startup orphan reconciliation:** On daemon startup, before accepting HTTP/MCP traffic, any **Run** with `status IN ('running', 'waiting_permission')` MUST be updated to `interrupted` (with `error = 'daemon_restarted'`), and any `pending` **Permission Request** updated to `denied` (with `resolution_reason = 'daemon_restarted'`).
- **Config secrets hygiene:** Provider `env` values (e.g., API keys) MUST NOT be logged at info/debug levels or returned by `list_providers` MCP tool responses.

## 3. Data & Contract Changes

### 3.1 SQLite Schema (`internal/store`)

| Table | Column | Type / Values | Default / Nullability / Notes |
| --- | --- | --- | --- |
| `sessions` | `id` | `TEXT PRIMARY KEY` | UUIDv7 / ULID string |
| `sessions` | `provider_id` | `TEXT NOT NULL` | Matches Provider key in config |
| `sessions` | `acp_session_id` | `TEXT` | Nullable until ACP `session/new` succeeds |
| `sessions` | `cwd` | `TEXT NOT NULL` | Canonical absolute directory path |
| `sessions` | `title` | `TEXT NOT NULL` | Default: first 80 chars of initial prompt |
| `sessions` | `model` | `TEXT` | Nullable; requested model override |
| `sessions` | `mode` | `TEXT` | Nullable; requested ACP mode override |
| `sessions` | `permission_policy` | `TEXT NOT NULL` | `read-only` \| `auto-approve` \| `ask-ui` |
| `sessions` | `harness_name` | `TEXT` | Nullable; calling **Harness** identifier |
| `sessions` | `status` | `TEXT NOT NULL` | `idle` \| `running` \| `waiting_permission` \| `error` |
| `sessions` | `created_at` | `TEXT NOT NULL` | RFC3339Nano UTC |
| `sessions` | `updated_at` | `TEXT NOT NULL` | RFC3339Nano UTC |
| `runs` | `id` | `TEXT PRIMARY KEY` | UUIDv7 / ULID string |
| `runs` | `session_id` | `TEXT NOT NULL` | FK → `sessions(id)` ON DELETE CASCADE |
| `runs` | `prompt` | `TEXT NOT NULL` | User/Harness prompt text |
| `runs` | `status` | `TEXT NOT NULL` | `running` \| `waiting_permission` \| `completed` \| `failed` \| `cancelled` \| `interrupted` |
| `runs` | `output_text` | `TEXT NOT NULL` | Default `''`; accumulated final assistant text |
| `runs` | `stop_reason` | `TEXT` | Nullable; ACP stop reason (`end_turn`, `cancelled`, etc.) |
| `runs` | `error` | `TEXT` | Nullable; error message or `daemon_restarted` |
| `runs` | `tool_call_count` | `INTEGER NOT NULL` | Default `0` |
| `runs` | `usage_json` | `TEXT` | Nullable JSON seam for token usage |
| `runs` | `started_at` | `TEXT NOT NULL` | RFC3339Nano UTC |
| `runs` | `completed_at` | `TEXT` | Nullable RFC3339Nano UTC |
| `run_events` | `id` | `INTEGER PRIMARY KEY AUTOINCREMENT` | Monotonic sequence per DB |
| `run_events` | `run_id` | `TEXT NOT NULL` | FK → `runs(id)` ON DELETE CASCADE |
| `run_events` | `session_id` | `TEXT NOT NULL` | Denormalized for fast session-wide queries |
| `run_events` | `kind` | `TEXT NOT NULL` | `text_chunk` \| `thought_chunk` \| `tool_call` \| `tool_update` \| `plan` \| `permission_requested` \| `permission_resolved` \| `status_changed` \| `error` |
| `run_events` | `payload_json` | `TEXT NOT NULL` | Raw structured JSON payload |
| `run_events` | `created_at` | `TEXT NOT NULL` | RFC3339Nano UTC |
| `permission_requests` | `id` | `TEXT PRIMARY KEY` | UUIDv7 / ULID string |
| `permission_requests` | `run_id` | `TEXT NOT NULL` | FK → `runs(id)` ON DELETE CASCADE |
| `permission_requests` | `session_id` | `TEXT NOT NULL` | FK → `sessions(id)` ON DELETE CASCADE |
| `permission_requests` | `tool_name` | `TEXT NOT NULL` | Action/tool title from ACP request |
| `permission_requests` | `kind` | `TEXT NOT NULL` | `read` \| `write` \| `shell` \| `other` |
| `permission_requests` | `details_json` | `TEXT NOT NULL` | Arguments, diff preview, and ACP options |
| `permission_requests` | `status` | `TEXT NOT NULL` | `pending` \| `approved` \| `denied` |
| `permission_requests` | `selected_option_id` | `TEXT` | Nullable; ACP option ID returned to agent |
| `permission_requests` | `resolution_reason` | `TEXT` | Nullable; `policy` \| `user` \| `timeout` \| `cancelled` \| `daemon_restarted` |
| `permission_requests` | `created_at` | `TEXT NOT NULL` | RFC3339Nano UTC |
| `permission_requests` | `resolved_at` | `TEXT` | Nullable RFC3339Nano UTC |

Indexes: `runs(session_id, started_at DESC)`, `run_events(run_id, id ASC)`, `permission_requests(status, created_at ASC)`.

### 3.2 Configuration File (`~/.config/singularity-mcp/config.yaml`)

| Key | Type | Default | Notes |
| --- | --- | --- | --- |
| `server.host` | `string` | `"127.0.0.1"` | Bind address; overridable via `--host` / `SINGULARITY_MCP_HOST` |
| `server.port` | `int` | `4737` | Listen port; overridable via `--port` / `SINGULARITY_MCP_PORT` |
| `server.auth_token` | `string` | `""` | Optional bearer token; empty disables auth |
| `storage.db_path` | `string` | `"~/.local/share/singularity-mcp/state.db"` | SQLite file path |
| `security.allowed_roots` | `[]string` | `[]` | Empty = unrestricted local paths |
| `runtime.idle_ttl_seconds` | `int` | `900` | Warm ACP subprocess idle eviction (15m) |
| `runtime.default_sync_timeout_seconds` | `int` | `120` | Sync MCP tool wait window before background fallback |
| `runtime.permission_timeout_seconds` | `int` | `300` | `ask-ui` auto-deny timeout (5m) |
| `providers.<id>.name` | `string` | preset display name | Human-readable label |
| `providers.<id>.command` | `string` | preset binary | Executable name or absolute path |
| `providers.<id>.args` | `[]string` | preset args | CLI arguments |
| `providers.<id>.env` | `map[string]string` | `{}` | Extra env vars merged onto daemon env |
| `providers.<id>.enabled` | `bool` | auto-detected on first boot | User-toggleable in config or UI |
| `providers.<id>.default_permission_policy` | `string` | `"read-only"` | `read-only` \| `auto-approve` \| `ask-ui` |

**Built-in Provider presets** (seeded when absent from config; `enabled: true` only if primary binary resolves via `exec.LookPath`):
1. `claude-code`: `command: "claude-code-acp"` (fallback detection hint: `npx -y @zed-industries/claude-code-acp`)
2. `codex`: `command: "codex-acp"` (fallback detection hint: `npx -y @zed-industries/codex-acp`)
3. `agy`: `command: "agy"`, `args: ["acp"]`
4. `opencode`: `command: "opencode"`, `args: ["acp"]`
5. `grok`: `command: "grok"`, `args: ["agent", "stdio"]` (fallback detection hint: `npx -y @xai-official/grok agent stdio`)

### 3.3 MCP Tool Contracts (`/mcp` Streamable HTTP & `stdio` bridge)

| Tool | Inputs (JSON Schema) | Output (JSON) | Notes |
| --- | --- | --- | --- |
| `list_providers` | `{}` | `{ providers: [{ id, name, enabled, available, default_permission_policy }] }` | Never returns `env` secrets |
| `create_session` | `{ provider: string, prompt: string, cwd: string, model?: string, mode?: string, permission_policy?: string, async?: bool (default false), timeout_seconds?: int (default 120), title?: string, harness_name?: string }` | `{ session_id, run_id, status, output?, stop_reason?, error?, duration_ms, tool_call_count, dashboard_url, next_action? }` | If `async: false` and `timeout_seconds` expires while active, returns `status: "running"` + `next_action: "call get_run with wait_seconds"` without cancelling |
| `resume_session` | `{ session_id: string, prompt: string, permission_policy?: string, async?: bool (default false), timeout_seconds?: int (default 120) }` | Same shape as `create_session` | Rejects with `session_busy` if another **Run** is active on `session_id` |
| `get_run` | `{ run_id: string, wait_seconds?: int (default 0, max 300) }` | Same shape as `create_session` + `pending_permission?: { id, tool_name, kind }` | Long-polls until **Run** completes or `wait_seconds` elapses; emits MCP progress notifications while waiting |
| `list_sessions` | `{ provider?: string, status?: string, cwd?: string, limit?: int (default 20, max 100) }` | `{ sessions: [{ id, provider_id, title, cwd, status, permission_policy, updated_at, dashboard_url }] }` | Ordered by `updated_at DESC` |
| `cancel_run` | `{ run_id: string }` | `{ run_id, status }` | Sends ACP `session/cancel`; idempotent if already terminal |

**MCP Resources & Push Notifications (`resources/subscribe`, Tasks, & Events):**
- **Subscribable Run Resource (`singularity://runs/{run_id}`):** Declares `resources.subscribe: true`. Reading returns the same compact JSON payload as `get_run`. On every **Run** state transition (`waiting_permission`, `completed`, `failed`, `cancelled`, `interrupted`), the server calls `Server.ResourceUpdated` to push `notifications/resources/updated` to subscribed **Harnesses**.
- **MCP Tasks (`io.modelcontextprotocol/tasks`):** `create_session` and `resume_session` accept task-augmented calls (returning a durable task handle mapped 1:1 to `run_id`), with `tasks/get`, `tasks/result`, `tasks/cancel`, and `notifications/tasks/status` mapping Run states (`running` → `working`, `waiting_permission` → `input_required`, `completed` → `completed`, `failed`/`interrupted` → `failed`, `cancelled` → `cancelled`).
- **MCP Events (`io.modelcontextprotocol/events`):** Emits typed event notifications (`run.permission_requested`, `run.completed`, `run.failed`, `run.cancelled`) for **Harnesses** that negotiate event subscriptions, alongside `get_run(wait_seconds=...)` as the universal fallback.
- *SDK note:* Use native `github.com/modelcontextprotocol/go-sdk/mcp` APIs for `ResourceUpdated` and any Tasks/Events primitives present in the resolved SDK version; register custom JSON-RPC handlers/notifications on the MCP server for any extension methods not yet exposed natively by the SDK.

### 3.4 Dashboard REST & SSE API (`internal/httpapi`)

| Method & Path | Request / Query | Response |
| --- | --- | --- |
| `GET /api/health` | — | `200 { status: "ok", version }` |
| `GET /api/providers` | — | `200 { providers: [...] }` (includes `command`, `args`, `enabled`, `available`, `default_permission_policy`, `env_keys` — never `env` values) |
| `PUT /api/providers/{id}` | `{ name, command, args, env?, enabled, default_permission_policy }` | `200 { provider }` (persists to `config.yaml`) |
| `POST /api/providers/{id}/test` | — | `200 { ok, protocol_version?, agent_info?, error? }` (spawns subprocess, runs ACP `initialize`, terminates cleanly) |
| `GET /api/sessions` | `?provider=&status=&limit=` | `200 { sessions: [...] }` |
| `POST /api/sessions` | `{ provider, prompt, cwd, permission_policy?, model?, mode?, title? }` | `201 { session, run }` (starts Run asynchronously for UI) |
| `GET /api/sessions/{id}` | — | `200 { session, runs: [...], events: [...], pending_permissions: [...] }` |
| `POST /api/sessions/{id}/runs` | `{ prompt, permission_policy? }` | `201 { run }` (starts follow-up Run asynchronously) |
| `POST /api/runs/{id}/cancel` | — | `200 { run }` |
| `POST /api/permissions/{id}/resolve` | `{ decision: "approve" \| "deny", option_id?: string }` | `200 { permission_request }` |
| `GET /api/events` | `?session_id=` (optional filter) | `200 text/event-stream` emitting `session.updated`, `run.updated`, `run.event`, `permission.requested`, `permission.resolved`, plus `: ping` every 15s |

## 4. State Transitions & Edge Cases

### Lifecycle
**Run:**
`running` --(ACP `session/request_permission` under `ask-ui`)--> `waiting_permission`
`waiting_permission` --(UI approve/deny OR timeout)--> `running`
`running` --(ACP `session/prompt` returns)--> `completed`
`running` | `waiting_permission` --(`cancel_run` / ACP cancel)--> `cancelled`
`running` | `waiting_permission` --(subprocess crash / protocol error)--> `failed`
`running` | `waiting_permission` --(daemon restart reconciliation)--> `interrupted`

**Session:** mirrors its latest active **Run** (`running` / `waiting_permission`), otherwise `idle` (or `error` if the latest **Run** ended in `failed` / `interrupted`).

### Edge Cases & Failure Modes

| Scenario | Expected Behavior |
| --- | --- |
| Concurrent `resume_session` on a **Session** with an active **Run** | Reject immediately with `session_busy` (HTTP `409` on REST, MCP tool error on `/mcp`); never interleave prompts on one ACP subprocess. |
| Synchronous `create_session` / `resume_session` exceeds `timeout_seconds` | Do NOT cancel the **Run**. Return `status: "running"`, `session_id`, `run_id`, and `next_action` instructing the **Harness** to call `get_run(run_id, wait_seconds=...)`. |
| Warm ACP subprocess evicted after `idle_ttl_seconds` or daemon restart, then `resume_session` is called | Spawn a fresh subprocess for the **Provider**, call `initialize`, then attempt ACP `session/resume` (if supported) else `session/load` (if `loadSession` capability is true). If the **Provider** supports neither, fail the **Run** with error code `session_not_resumable` and message explaining the **Provider** cannot reload cold sessions. |
| **Provider** subprocess crashes mid-Run (unexpected EOF / non-zero exit) | Mark **Run** `failed` with stderr tail in `error`, resolve any pending **Permission Requests** as `denied` (`cancelled`), evict dead handle from warm pool, and emit SSE `run.updated`. |
| `ask-ui` **Permission Request** receives no user decision within `permission_timeout_seconds` | Auto-deny with `resolution_reason: "timeout"`, unblock the ACP callback with a reject outcome, transition **Run** back to `running`, and emit `permission.resolved`. |
| Duplicate or late `POST /api/permissions/{id}/resolve` after timeout/resolution | Return HTTP `409 Conflict` with current resolved state; never double-send on the ACP channel. |
| Daemon killed or reloaded by `air` while **Runs** are active | On next startup, reconcile all `running`/`waiting_permission` **Runs** → `interrupted` (`daemon_restarted`) and `pending` **Permission Requests** → `denied` (`daemon_restarted`). |
| `singularity-mcp stdio` bridge started while daemon is unreachable | Return a structured JSON-RPC error explaining the daemon is not reachable at the configured URL (default `http://127.0.0.1:4737/mcp`) and how to start `singularity-mcp`. |
| Invalid or disallowed `cwd` passed to `create_session` | Reject before creating a DB row or spawning a subprocess with error code `invalid_cwd` (non-existent, not a directory, or outside `allowed_roots`). |
| Provider attempts `fs/read_text_file`, `fs/write_text_file`, or `terminal/create` outside `cwd` | Reject the ACP client RPC with a permission/path error (`path_outside_cwd`); log a `tool_update`/`error` event on the **Run**. |

## 5. Exact Touchpoints (Files / Tools / UI)
- **Reuse / extend:**
  - [GLOSSARY.md](../../GLOSSARY.md) — canonical domain terms.
  - [ADR 0001](../adr/0001-local-daemon-with-stdio-bridge.md) — daemon + stdio bridge architecture.
- **Packages / files (all `(new)`):**
  - `go.mod`, `go.sum`, `Makefile`, `.air.toml` — Go 1.25 module, dev/build targets, `air` config.
  - `internal/domain/` — `types.go` (Session, Run, RunEvent, PermissionPolicy, PermissionRequest, ProviderConfig, sentinel errors).
  - `internal/config/` — `config.go`, `presets.go` (YAML load/save, env/flag overrides, `$PATH` auto-detection for Claude Code, Codex, `agy acp`, OpenCode).
  - `internal/store/` — `sqlite.go`, `migrations.go`, `sessions.go`, `runs.go`, `events.go`, `permissions.go`.
  - `internal/events/` — `bus.go` (in-process fan-out pub/sub for SSE & `get_run` long-poll).
  - `internal/acp/` — `client.go` (`coder/acp-go-sdk` `Client` impl), `fs.go` (`cwd`-jailed file read/write), `terminal.go` (`cwd`-jailed subprocess manager), `policy.go` (**Permission Policy** evaluator & `ask-ui` waiter), `pool.go` (warm subprocess pool + idle reaper).
  - `internal/runner/` — `runner.go` (Session/Run lifecycle coordinator, per-Session mutex, cold resume/load, event persistence, output accumulation).
  - `internal/mcpserver/` — `server.go`, `tools.go`, `resources.go`, `tasks.go` (`modelcontextprotocol/go-sdk/mcp` server + 6 tools + `singularity://runs/{run_id}` subscribable resources + MCP Tasks/Events + Streamable HTTP handler + progress notifications).
  - `internal/bridge/` — `stdio.go` (`singularity-mcp stdio` forwarding bridge to `/mcp`).
  - `internal/httpapi/` — `router.go`, `providers.go`, `sessions.go`, `permissions.go`, `sse.go`, `middleware.go` (bearer auth, loopback/CORS).
  - `internal/webui/` — `embed.go` (`//go:embed` wrapper for `web/dist` with SPA fallback).
  - `cmd/singularity-mcp/` — `main.go` (`serve` default command + `stdio` subcommand).
  - `web/` — Svelte 5 + Vite + Tailwind CSS (`pnpm`), `src/lib/api.ts`, `src/lib/sse.svelte.ts`, `src/routes/` or `src/components/` (`SessionList.svelte`, `RunTimeline.svelte`, `PermissionCard.svelte`, `PromptComposer.svelte`, `ProvidersView.svelte`, `McpConfigModal.svelte`).
- **UI / surface:**
  - Two top-level navigation views: **Sessions** (default) and **Providers**.
  - **Sessions view** (split pane):
    ```
    +---------------------+--------------------------------------------------+
    | [+ New Session]     | Session Title  [provider] [policy] [cwd]         |
    | Filter: Provider    |--------------------------------------------------|
    | Filter: Status      | Run #1  [completed · 14.2s · 4 tools]            |
    |---------------------|  > prompt...                                     |
    | * Review auth PR    |  [thought (collapsible)]                         |
    |   codex · running   |  [tool: read_file ... (collapsible)]             |
    | o Refactor store    |  [Permission Request: Approve / Deny] (if ask-ui)|
    |   agy · idle        |  Final assistant response (markdown)             |
    |                     |--------------------------------------------------|
    |                     | [ Follow-up prompt...            ] [Send][Cancel]|
    +---------------------+--------------------------------------------------+
    ```
  - **States:** `loading` (skeleton rows), `empty` (prompt to start a Session or copy MCP config), `error` (dismissible banner + SSE reconnect indicator), `disabled` (Send disabled while a Run is active on the selected Session; Cancel enabled only while active).
  - **Providers view:** table/cards showing each configured **Provider**, `$PATH` detection badge (`Available` / `Not found`), **Test Connection** button, enable/disable toggle, inline editor for command/args/default **Permission Policy**/env, and a **Copy MCP Config** panel with ready-to-paste snippets for Claude Desktop (`stdio` bridge), Claude Code (`Streamable HTTP`), and Codex.

## 6. Ordered Milestones
1. **Milestone 1 — Scaffold, domain contracts, config presets, & SQLite store:** Initialize Go 1.25 module, `Makefile`, `.air.toml`, shared domain types, YAML config + `$PATH` preset detection (`claude-code`, `codex`, `agy`, `opencode`), and pure-Go SQLite store with migrations and startup orphan reconciliation.
   - *Owns:* `go.mod`, `go.sum`, `Makefile`, `.air.toml`, `internal/domain/**`, `internal/config/**`, `internal/store/**`
   - *Exit check:* `go test -race ./internal/domain/... ./internal/config/... ./internal/store/...` passes.
2. **Milestone 2 — Event bus, ACP client runtime, permission gate, & Run orchestrator** *(depends on M1)*: Build the pub/sub event bus, `coder/acp-go-sdk` client with `cwd`-jailed `fs` and `terminal` handlers, **Permission Policy** engine (`read-only`, `auto-approve`, `ask-ui` + timeout), warm subprocess pool with idle TTL + cold `session/resume`/`session/load`, and per-Session Run coordinator.
   - *Owns:* `internal/events/**`, `internal/acp/**`, `internal/runner/**`
   - *Exit check:* `go test -race ./internal/events/... ./internal/acp/... ./internal/runner/...` passes against a fake ACP agent test helper.
3. **Milestone 3 — MCP server, push notifications, & `stdio` bridge** *(depends on M2; parallel with M4 and M5)*: Implement the 6 MCP tools over `github.com/modelcontextprotocol/go-sdk/mcp` Streamable HTTP (`/mcp`), hybrid sync/async execution with non-destructive timeout fallback, compact response shaping, subscribable `singularity://runs/{run_id}` resources (`notifications/resources/updated`), MCP Tasks & Events support, and the `stdio` bridge.
   - *Owns:* `internal/mcpserver/**`, `internal/bridge/**`
   - *Exit check:* `go test -race ./internal/mcpserver/... ./internal/bridge/...` passes end-to-end tool calls, resource subscription push notifications, and Tasks/Events flows over HTTP and stdio.
4. **Milestone 4 — Dashboard REST & SSE HTTP API** *(depends on M2; parallel with M3 and M5)*: Implement `/api/*` endpoints, `/api/events` SSE stream with heartbeats, Provider `initialize` connection test, **Permission Request** resolve endpoint, and optional bearer-token auth middleware.
   - *Owns:* `internal/httpapi/**`
   - *Exit check:* `go test -race ./internal/httpapi/...` passes API, SSE streaming, and auth middleware tests.
5. **Milestone 5 — Svelte 5 dashboard UI** *(depends on M1; parallel with M3 and M4)*: Build the Svelte 5 + Vite + Tailwind CSS frontend (`pnpm`) with live SSE store, Sessions & Runs timeline, inline `ask-ui` Approve/Deny cards, manual prompt composer, Providers management + test button, and MCP snippet copy.
   - *Owns:* `web/**`
   - *Exit check:* `pnpm --dir web install && pnpm --dir web check && pnpm --dir web build` succeeds cleanly.
6. **Milestone 6 — Daemon binary, `embed.FS` packaging, & dev loop** *(depends on M3, M4, M5)*: Wire `cmd/singularity-mcp` (`serve` + `stdio`), embed `web/dist` via `internal/webui`, verify `make build` produces a single self-contained binary, and add end-to-end daemon smoke tests.
   - *Owns:* `cmd/singularity-mcp/**`, `internal/webui/**`
   - *Exit check:* `make build && go test -race ./...` passes and the compiled binary serves `/`, `/api/health`, and `/mcp`.

## 7. Verification ("Done When")

### Automated Gates
- `go test -race ./...`
- `go vet ./...`
- `pnpm --dir web check`
- `pnpm --dir web build`
- `make build`

### Behavioral Checks (Unit / Integration)
- `(M1)` Config loader seeds `claude-code`, `codex`, `agy` (`agy acp`), and `opencode` presets and sets `enabled` based on `$PATH` resolution without overwriting existing user entries.
- `(M1)` Store startup reconciliation transitions `running` and `waiting_permission` **Runs** to `interrupted` (`daemon_restarted`) and `pending` **Permission Requests** to `denied` (`daemon_restarted`).
- `(M2)` `cwd` validation rejects non-existent paths, files, and paths outside `allowed_roots` with `invalid_cwd`; `fs` and `terminal` callbacks reject symlink/path escapes outside `cwd` with `path_outside_cwd`.
- `(M2)` **Permission Policy** `read-only` auto-approves reads and rejects writes/shell; `auto-approve` approves all; `ask-ui` pauses **Run** in `waiting_permission`, resumes on approve/deny, and auto-denies after `permission_timeout_seconds` with `timeout`.
- `(M2)` Concurrent `resume_session` on a busy **Session** returns `session_busy` without interrupting the active **Run**.
- `(M2)` Warm subprocess pool reuses the live process on `resume_session` within `idle_ttl_seconds`, evicts after TTL, and falls back to cold `session/resume` → `session/load` (or returns `session_not_resumable` when unsupported).
- `(M2)` Unexpected **Provider** subprocess exit marks the **Run** `failed`, denies pending **Permission Requests**, and evicts the dead process from the pool.
- `(M3)` Synchronous `create_session` that exceeds `timeout_seconds` returns `status: "running"` with `session_id` + `run_id` while the **Run** continues and completes via `get_run(run_id, wait_seconds=...)`.
- `(M3)` `list_providers` omits all `env` secret values; `create_session`/`resume_session`/`get_run` return compact final assistant text + metadata + `dashboard_url` (no raw event firehose).
- `(M3)` Subscribing to `singularity://runs/{run_id}` receives `notifications/resources/updated` on `waiting_permission` and terminal **Run** states, and reading the resource returns the latest compact Run payload.
- `(M3)` Task-augmented `create_session`/`resume_session` returns a task handle mapped to `run_id`, reflects `working`/`input_required`/`completed`/`failed`/`cancelled` via `tasks/get` and `tasks/result`, supports `tasks/cancel`, and emits `io.modelcontextprotocol/events` notifications on **Run** state transitions.
- `(M3)` `singularity-mcp stdio` forwards MCP tool calls to a running `/mcp` endpoint and returns a clear error when the daemon is unreachable.
- `(M4)` Bearer auth middleware enforces `401` on `/mcp` and `/api/*` when `auth_token` is configured and allows unauthenticated loopback requests when empty.
- `(M4)` Duplicate `POST /api/permissions/{id}/resolve` after resolution returns `409 Conflict`.
- `(M4)` `GET /api/events` streams `run.event`, `permission.requested`, and `run.updated` SSE frames in order.
- `(M6)` Single built binary serves the embedded Svelte 5 UI on `127.0.0.1:4737`, `/api/health`, and `/mcp` with zero external runtime asset files.

### Manual / Visual Checks
- Start `make dev` (`air` + Vite proxy), edit a Go file and a Svelte file, and confirm both hot-reload cleanly while the dashboard SSE reconnects automatically.
- Launch a real **Session** against an installed local **Provider** (e.g., `agy acp` or `codex-acp`) from the dashboard and from an external **Harness** (Claude Code or Claude Desktop), verifying live streaming, `ask-ui` Approve/Deny, and `resume_session` continuity.
