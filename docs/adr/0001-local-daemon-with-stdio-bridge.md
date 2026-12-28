# Local HTTP daemon with thin stdio bridge

We run `singularity-mcp` as a single persistent local HTTP daemon (serving both the Svelte 5 dashboard and MCP over Streamable HTTP at `/mcp`), paired with a thin `singularity-mcp stdio` subcommand that bridges stdio MCP clients to the running daemon. Most local MCP servers are pure stdio processes spawned per Harness, but a pure stdio design would split state across multiple Harness instances, complicate SQLite write coordination, and make it harder to serve a unified live dashboard and keep warm ACP subprocess pools alive.

## Considered Options

- **Pure stdio MCP server per Harness** (with a separate background daemon or shared SQLite polling): rejected because each Harness would fight over subprocess lifecycle and dashboard ownership, and `air` hot-reloads would sever every connected Harness.
- **Streamable HTTP only**: rejected because some Harnesses (such as older Claude Desktop configurations) still require a stdio MCP command.

## Consequences

- Multiple Harnesses (e.g. Claude Desktop and Claude Code simultaneously) share one dashboard, one SQLite database, and one warm ACP subprocess pool.
- Harnesses using the `stdio` bridge require the local daemon to be running (or auto-started on demand).
