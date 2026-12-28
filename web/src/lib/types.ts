export type PermissionPolicy = 'read-only' | 'auto-approve' | 'ask-ui';

export type SessionStatus = 'idle' | 'running' | 'waiting_permission' | 'error';

export type RunStatus =
  | 'running'
  | 'waiting_permission'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'interrupted';

export type RunEventKind =
  | 'text_chunk'
  | 'thought_chunk'
  | 'tool_call'
  | 'tool_update'
  | 'plan'
  | 'permission_requested'
  | 'permission_resolved'
  | 'status_changed'
  | 'error';

export type PermissionKind = 'read' | 'write' | 'shell' | 'other';
export type PermissionStatus = 'pending' | 'approved' | 'denied';

export type ChecklistItemStatus = 'pending' | 'in_progress' | 'completed' | 'skipped' | 'failed';

export interface ChecklistItem {
  title: string;
  status: ChecklistItemStatus;
}

export interface Checklist {
  items: ChecklistItem[];
  run_id?: string;
  updated_at: string;
}

export type ToolCallStatus = 'running' | 'completed' | 'failed' | 'denied' | 'cancelled';

export type MessageBlock =
  | { kind: 'text'; text: string }
  | { kind: 'thought'; text: string }
  | {
      kind: 'tool_call';
      callId: string;
      name: string;
      title?: string;
      input?: unknown;
      output?: string;
      status: ToolCallStatus;
      durationMs?: number;
    }
  | {
      kind: 'diff';
      path: string;
      unifiedDiff: string;
    }
  | { kind: 'error'; message: string };

export interface ConfigChoice {
  id: string;
  name: string;
  description?: string;
}

export interface ProviderCatalog {
  model_config_id?: string;
  models?: ConfigChoice[];
  default_model?: string;
  effort_config_id?: string;
  efforts?: ConfigChoice[];
  default_effort?: string;
}

export interface ProviderSummary {
  id: string;
  name: string;
  command?: string;
  args?: string[];
  env_keys?: string[];
  enabled: boolean;
  available: boolean;
  default_permission_policy: PermissionPolicy;
  default_model?: string;
  default_effort?: string;
  catalog?: ProviderCatalog;
}

export interface Session {
  id: string;
  provider_id: string;
  acp_session_id?: string;
  cwd: string;
  title: string;
  model?: string;
  effort?: string;
  mode?: string;
  permission_policy: PermissionPolicy;
  harness_name?: string;
  status: SessionStatus;
  checklist?: Checklist | null;
  created_at: string;
  updated_at: string;
}

export interface Run {
  id: string;
  session_id: string;
  prompt: string;
  status: RunStatus;
  output_text: string;
  stop_reason?: string;
  error?: string;
  tool_call_count: number;
  usage_json?: string;
  started_at: string;
  completed_at?: string;
}

export interface RunEvent {
  id: number;
  run_id: string;
  session_id: string;
  kind: RunEventKind;
  payload_json: string;
  created_at: string;
}

export interface PermissionRequest {
  id: string;
  run_id: string;
  session_id: string;
  tool_name: string;
  kind: PermissionKind;
  details_json: string;
  status: PermissionStatus;
  selected_option_id?: string;
  resolution_reason?: string;
  created_at: string;
  resolved_at?: string;
}

export interface SessionDetailResponse {
  session: Session;
  runs: Run[];
  events: RunEvent[];
  pending_permissions: PermissionRequest[];
}

export interface SSEMessage {
  type:
    | 'session.updated'
    | 'run.updated'
    | 'run.event'
    | 'permission.requested'
    | 'permission.resolved';
  session_id?: string;
  run_id?: string;
  payload: unknown;
}
