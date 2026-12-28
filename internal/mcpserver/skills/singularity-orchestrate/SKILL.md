---
name: singularity-orchestrate
description: Orchestrate multi-step or parallel ACP coding-agent Sessions via singularity-mcp with safe permission policies, async fan-out/fan-in, and recovery rules.
---

# singularity-orchestrate

Playbook for coordinating ACP **Providers** through `singularity-mcp` without duplicating work, stalling on permissions, or losing Session context.

## 1. Discover Before Starting

1. Call `list_providers` to verify which Providers are enabled and available, and inspect each Provider's `default_permission_policy`.
2. Check `list_sessions` (optionally filtered by `cwd` or `provider`) if you might be continuing prior work on the same repository.
3. Always pass an absolute canonical `cwd`.

## 2. Choose `create_session` vs `resume_session`

- **`resume_session`**: Use for follow-up turns on the same task, repo, and Provider. Reuses the warm ACP subprocess and full conversation context.
- **`create_session`**: Use for an isolated task, a different `cwd`, a different Provider, or when running independent tasks in parallel.

## 3. Sync vs Async Execution (Fan-Out / Fan-In)

- **Single quick call:** Call `create_session` / `resume_session` with default sync behavior (falls back to background execution after `timeout_seconds`, default 120s).
- **Parallel or long-running work:** Pass `async: true` so each call returns `session_id`, `run_id`, and `resource_uri` immediately without blocking.
  - Launch all independent Sessions first.
  - Collect results via `get_run(run_id, wait_seconds=...)` (0–300s long-poll) or subscribe to `singularity://runs/{run_id}` for push completion notifications.

## 4. Timeout Fallback Is Not Failure

If a sync call returns `status: "running"` (or `next_action` tells you to call `get_run`):
- The Run is **still executing in the background**.
- **Do not** call `create_session` again with the same prompt — that spawns duplicate work.
- Follow up with `get_run(run_id, wait_seconds=...)` or subscribe to `singularity://runs/{run_id}`.

## 5. Permission Policies

| Policy | When to use |
| --- | --- |
| `read-only` | Default for reviews, audits, research, and planning. |
| `ask-ui` | Edits or commands that need human approval in the dashboard. |
| `auto-approve` | Only when the user explicitly wants unattended edits in that workspace. |

## 6. Handling Non-Completed States

- **`waiting_permission`**: Stop polling aggressively, do not retry, and do not cancel unless asked. Surface `dashboard_url` and `pending_permission` (`tool_name`, `kind`) so the user can approve or deny in the dashboard, then resume waiting via `get_run` or `singularity://runs/{run_id}`.
- **`failed` / `interrupted`**: Inspect `error` and `stop_reason` before retrying. Report the root cause; only retry with a deliberate change (or `resume_session` if partial context is still useful).
- **`cancelled`**: Do not automatically restart unless the user asks.
- Use `cancel_run(run_id)` explicitly if a running task is no longer needed or going down the wrong path.
