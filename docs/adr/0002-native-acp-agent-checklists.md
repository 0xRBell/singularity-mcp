# Native-ACP, agent-driven Checklists

A **Checklist** shows the live work steps a **Provider** plans and checks off during a **Session**. `singularity-mcp` drives **Checklists** exclusively from native ACP `plan` updates plus ACP-client normalization of recognized raw checklist tool calls (`TodoWrite`, `todo_write`, `update_plan`, `update_steps`), persists the active **Checklist** on the **Session** (`sessions.checklist_json`), and keeps it read-only for humans in the dashboard aside from expand/collapse and idle dismissal. We do not inject a competing checklist MCP tool or allow humans to edit items.

## Considered Options

- **Inject a custom MCP checklist tool**: works on **Providers** without a built-in checklist mechanism, but competes with the native tools (`TodoWrite`, `update_plan`, `update_steps`) that frontier models are already trained to call.
- **Shared human + agent editable checklist**: lets users add or toggle items directly, but causes clobber conflicts every time a **Provider** emits a full-list ACP `plan` replacement and would require feeding human diffs back into prompts.

## Consequences

- Recognized raw checklist tool calls are normalized into `plan` updates, persisted on the **Session**, and suppressed from `tool_call`/`tool_update` events so they do not duplicate progress as noisy pills in the work rail or inflate `tool_call_count`.
- **Checklists** are exposed only to the dashboard REST/SSE API (`GET /api/sessions/:id`, `DELETE /api/sessions/:id/checklist`, `session.updated`), keeping MCP tool payloads for **Harnesses** lean.
- **Providers** that neither emit ACP `plan` updates nor call a recognized checklist tool simply do not render a **Checklist** strip until their runtime supports one.
