# Singularity MCP

Local orchestration service that bridges MCP-speaking **Harnesses** to ACP-speaking **Providers**, with a dashboard for observing and steering **Sessions**.

## Language

**Harness**:
An external MCP client application (such as Claude Desktop, Claude Code, or Codex) that invokes tools on this service.
_Avoid_: Client, caller, orchestrator

**Provider**:
A configured ACP-capable agent definition (command, arguments, environment, and defaults) that the service can spawn to execute work.
_Avoid_: ACP client, backend, model, runner

**Session**:
A persistent conversational context on a **Provider**, scoped to a working directory, that spans one or more **Runs** and can be resumed across turns.
_Avoid_: Thread, conversation, workspace

**Run**:
A single prompt execution within a **Session**, producing streamed events and a final response.
_Avoid_: Turn, job, task, invocation

**Permission Policy**:
A rule set governing how the service responds to a **Provider**'s **Permission Requests** (`read-only`, `auto-approve`, or `ask-ui`), defaulted per **Provider** and overridable per **Session**.
_Avoid_: Sandbox mode, approval mode

**Permission Request**:
An ACP callback from a **Provider** asking to perform a sensitive action during a **Run**, resolved either automatically by the **Session**'s **Permission Policy** or manually in the dashboard under `ask-ui`.
_Avoid_: Approval prompt, tool confirmation

**Checklist**:
A live, **Provider**-maintained list of work steps scoped to a **Session**, driven by native ACP `plan` updates or normalized checklist tool calls and read-only for humans aside from collapse and idle dismissal.
_Avoid_: Task tracker, todo list, plan card
