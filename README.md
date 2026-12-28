<p align="center">
  <img src="docs/assets/banner.jpg" alt="singularity-mcp" width="100%" />
</p>

# singularity-mcp

Local orchestration service that bridges MCP-speaking **Harnesses** (Claude Desktop, Claude Code, Codex, Cursor, etc.) to ACP-speaking **Providers** (`claude-code-acp`, `codex-acp`, `agy`, `opencode`, `grok`), paired with a live web dashboard for observing and steering **Sessions**.

## Architecture

`singularity-mcp` runs as a single local Go daemon with an embedded Svelte 5 dashboard and SQLite state store:

```text
  MCP Harness (HTTP) ──────┐
                           ├──► singularity-mcp daemon (http://127.0.0.1:4737)
  MCP Harness (stdio) ──►  │      ├── /mcp       Streamable HTTP MCP server
    singularity-mcp stdio ─┘      ├── /api/*     REST API + SSE live event stream
                                  ├── /          Embedded Svelte 5 dashboard
                                  ├── SQLite     Sessions, Runs, RunEvents, Permissions, Checklists
                                  └── ACP Pool   Warm subprocesses per Session (cwd-confined)
```

Multiple **Harnesses** share one daemon, one SQLite database, one warm ACP subprocess pool, and one live dashboard. See [ADR-0001](docs/adr/0001-local-daemon-with-stdio-bridge.md) and [GLOSSARY.md](GLOSSARY.md) for architecture and domain terminology.

## Features

- **MCP → ACP Bridge**: Expose any ACP-capable coding agent as standard MCP tools with sync-with-fallback or async execution, progress notifications, and subscribable run resources.
- **Interleaved Session Timeline**: Chronological work rail showing agent narration, collapsible tool-call steps with deterministic summaries and durations, nested thoughts, formatted tool I/O, inline unified file diffs, phase-aware live working indicators, and Markdown responses with GitHub PR `#123` chips.
- **Live Agent Checklists**: Native ACP `plan` updates (plus normalization/suppression of `TodoWrite`, `todo_write`, `update_plan`, and `update_steps` tool calls) render in a docked, human-read-only **Checklist** strip above the composer ([ADR-0002](docs/adr/0002-native-acp-agent-checklists.md)).
- **Permission Policies**: Per-**Provider** defaults and per-**Session** overrides supporting `read-only`, `auto-approve`, and `ask-ui` (interactive Approve/Deny cards directly in the dashboard).
- **Zero-Config Provider Presets**: Auto-detects installed ACP **Providers** on `PATH` and queries live model and reasoning-effort catalogs.
- **Crash-Safe Persistence**: SQLite WAL storage with automatic boot reconciliation of orphaned **Runs**, pending **Permission Requests**, and in-flight **Checklist** items.

## Quick Start

### Prerequisites

- **Go** 1.24+
- **Node.js** + **pnpm** (to build the Svelte 5 dashboard)
- At least one ACP-compatible **Provider** on your `PATH` (e.g., `claude-code-acp`, `codex-acp`, `agy`, `opencode`, `grok`)

### Build & Run

```bash
# Build frontend (web/dist) and Go binary (bin/singularity-mcp)
make build

# Start the daemon (default http://127.0.0.1:4737)
./bin/singularity-mcp serve
```

Open **http://127.0.0.1:4737** in your browser to access the dashboard.

### Development Mode

Run Go hot-reload (`air`) and Vite dev server together:

```bash
make dev
```

Or run them separately:

```bash
make dev-go   # Go daemon with air hot-reload
make dev-web  # Svelte 5 + Vite dev server
```

### Tests & Verification

```bash
make test                                        # Go test suite with -race
make vet                                         # Go static analysis
pnpm --dir web check && pnpm --dir web build     # Svelte typecheck & production build
```

## Connecting MCP Harnesses

### Streamable HTTP (Recommended)

Point any MCP client that supports Streamable HTTP to:

```text
http://127.0.0.1:4737/mcp
```

If `server.auth_token` is configured, pass `Authorization: Bearer <token>`.

### Stdio Bridge

For **Harnesses** that require a stdio MCP command (such as Claude Desktop), use the built-in `stdio` bridge subcommand:

```json
{
  "mcpServers": {
    "singularity": {
      "command": "/path/to/singularity-mcp",
      "args": ["stdio"]
    }
  }
}
```

Optional flags for `singularity-mcp stdio`:
- `--config <path>` — path to `config.yaml`
- `--url <url>` — override daemon MCP URL (default `http://<host>:<port>/mcp`)

Optional flags for `singularity-mcp serve`:
- `--config <path>` — path to `config.yaml`
- `--host <host>` — listen host (default `127.0.0.1`)
- `--port <port>` — listen port (default `4737`)

## Configuration

Default config path: `~/.config/singularity-mcp/config.yaml` (override with `SINGULARITY_MCP_CONFIG`).

```yaml
server:
  host: 127.0.0.1
  port: 4737
  auth_token: "" # Optional bearer token for /api/* and /mcp

storage:
  db_path: ~/.local/share/singularity-mcp/state.db

security:
  allowed_roots: [] # Optional list of allowed base directories for Session cwds

runtime:
  idle_ttl_seconds: 900
  default_sync_timeout_seconds: 120
  permission_timeout_seconds: 300

providers:
  claude-code:
    name: Claude Code
    command: claude-code-acp
    args: []
    enabled: true
    default_permission_policy: read-only
    default_model: ""
    default_effort: ""
```

### Environment Variable Overrides

| Variable | Description |
| --- | --- |
| `SINGULARITY_MCP_CONFIG` | Path to `config.yaml` |
| `SINGULARITY_MCP_HOST` | Override `server.host` |
| `SINGULARITY_MCP_PORT` | Override `server.port` |
| `SINGULARITY_MCP_AUTH_TOKEN` | Override `server.auth_token` |
| `SINGULARITY_MCP_DB_PATH` | Override `storage.db_path` |

### Built-in Provider Presets

When absent from `config.yaml`, these presets are seeded automatically and enabled if their command is found on `PATH`:

| Provider ID | Name | Command | Default Policy |
| --- | --- | --- | --- |
| `claude-code` | Claude Code | `claude-code-acp` | `read-only` |
| `codex` | Codex | `codex-acp` | `read-only` |
| `agy` | Antigravity | `agy acp` | `read-only` |
| `opencode` | OpenCode | `opencode acp` | `read-only` |
| `grok` | Grok Build | `grok agent stdio` | `read-only` |

Providers can also be edited, tested, and probed from the **Providers** tab in the dashboard.

## MCP Tools & Resources

### Tools

| Tool | Description |
| --- | --- |
| `list_providers` | List configured ACP **Providers**, availability, and default **Permission Policy** (secrets/commands redacted). |
| `create_session` | Start a new **Session** on a **Provider** in `cwd` and execute an initial **Run** (sync with background fallback, or `async: true`). |
| `resume_session` | Execute a follow-up **Run** on an existing **Session** (with optional `model`, `effort`, or `permission_policy` overrides). |
| `get_run` | Fetch status and output for a **Run**, with optional `wait_seconds` (0–300) long-poll. |
| `list_sessions` | List recent and active **Sessions** filtered by `provider`, `status`, or `cwd`. |
| `cancel_run` | Cancel an active **Run** via ACP `session/cancel`. |

### Resources

- `singularity://runs/{run_id}` — JSON snapshot of a **Run**'s status, output, and pending permission info; supports MCP resource subscriptions for push completion notifications.
- `singularity://skills/orchestrate` — Embedded `singularity-orchestrate` Markdown playbook covering async fan-out/fan-in, timeout fallback handling, Session reuse, and Permission Policy rules.

### Prompts

- `singularity-orchestrate` — Loads the `singularity-orchestrate` playbook (with an optional `goal` argument) for multi-step or parallel ACP orchestration.

## Dashboard HTTP & SSE API

| Method & Path | Description |
| --- | --- |
| `GET /api/health` | Daemon health and version |
| `GET /api/providers` | List configured **Providers** and cached catalogs |
| `PUT /api/providers/{id}` | Create or update a **Provider** configuration |
| `POST /api/providers/{id}/test` | Initialize a **Provider** and probe its live catalog |
| `GET /api/providers/{id}/catalog` | Get cached (or `?refresh=1` live) model/effort catalog |
| `GET /api/sessions` | List **Sessions** |
| `POST /api/sessions` | Create a **Session** and start its initial **Run** |
| `GET /api/sessions/{id}` | Fetch **Session** detail, **Runs**, chronological `RunEvents`, and pending **Permission Requests** |
| `DELETE /api/sessions/{id}/checklist` | Dismiss the **Session**'s **Checklist** when idle (`409` while a **Run** is active) |
| `POST /api/sessions/{id}/runs` | Start a follow-up **Run** on a **Session** |
| `POST /api/runs/{id}/cancel` | Cancel an active **Run** |
| `POST /api/permissions/{id}/resolve` | Approve or deny a pending `ask-ui` **Permission Request** |
| `GET /api/events` | Server-Sent Events stream (`session.updated`, `run.updated`, `run.event`, `permission.requested`, `permission.resolved`) |

## Documentation

- [GLOSSARY.md](GLOSSARY.md) — Canonical domain vocabulary
- [docs/adr/0001-local-daemon-with-stdio-bridge.md](docs/adr/0001-local-daemon-with-stdio-bridge.md) — Local HTTP daemon + stdio bridge architecture
- [docs/adr/0002-native-acp-agent-checklists.md](docs/adr/0002-native-acp-agent-checklists.md) — Native-ACP, agent-driven Checklists
- [docs/specs/0001-singularity-mcp-v1.md](docs/specs/0001-singularity-mcp-v1.md) — v1 design specification
