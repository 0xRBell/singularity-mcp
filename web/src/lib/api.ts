import type {
  PermissionPolicy,
  PermissionRequest,
  ProviderCatalog,
  ProviderSummary,
  Run,
  Session,
  SessionDetailResponse,
} from './types';

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
    ...init,
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    const msg = body?.error?.message ?? `HTTP ${res.status}`;
    throw new Error(msg);
  }
  return body as T;
}

export const api = {
  listProviders: async (): Promise<ProviderSummary[]> => {
    const res = await request<{ providers: ProviderSummary[] }>('/api/providers');
    return res.providers ?? [];
  },

  upsertProvider: async (
    id: string,
    payload: {
      name: string;
      command: string;
      args: string[];
      env?: Record<string, string>;
      enabled: boolean;
      default_permission_policy: PermissionPolicy;
      default_model?: string;
      default_effort?: string;
    }
  ): Promise<ProviderSummary> => {
    const res = await request<{ provider: ProviderSummary }>(`/api/providers/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
    return res.provider;
  },

  testProvider: async (
    id: string
  ): Promise<{
    ok: boolean;
    protocol_version?: number;
    agent_info?: { name?: string; version?: string };
    catalog?: ProviderCatalog;
    error?: string;
  }> => {
    return request(`/api/providers/${encodeURIComponent(id)}/test`, { method: 'POST' });
  },

  getProviderCatalog: async (id: string, refresh = false): Promise<ProviderCatalog> => {
    const qs = refresh ? '?refresh=1' : '';
    const res = await request<{ catalog: ProviderCatalog }>(`/api/providers/${encodeURIComponent(id)}/catalog${qs}`);
    return res.catalog ?? {};
  },

  listSessions: async (params?: { provider?: string; status?: string }): Promise<Session[]> => {
    const qs = new URLSearchParams();
    if (params?.provider) qs.set('provider', params.provider);
    if (params?.status) qs.set('status', params.status);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await request<{ sessions: Session[] }>(`/api/sessions${suffix}`);
    return res.sessions ?? [];
  },

  getSession: async (id: string): Promise<SessionDetailResponse> => {
    return request<SessionDetailResponse>(`/api/sessions/${encodeURIComponent(id)}`);
  },

  createSession: async (payload: {
    provider: string;
    prompt: string;
    cwd: string;
    model?: string;
    effort?: string;
    permission_policy?: PermissionPolicy;
    title?: string;
  }): Promise<{ session: Session; run: Run }> => {
    return request('/api/sessions', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  createRun: async (
    sessionId: string,
    payload: { prompt: string; model?: string; effort?: string; permission_policy?: PermissionPolicy }
  ): Promise<{ run: Run }> => {
    return request(`/api/sessions/${encodeURIComponent(sessionId)}/runs`, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  cancelRun: async (runId: string): Promise<{ run: Run }> => {
    return request(`/api/runs/${encodeURIComponent(runId)}/cancel`, { method: 'POST' });
  },

  dismissChecklist: async (sessionId: string): Promise<{ session: Session }> => {
    return request(`/api/sessions/${encodeURIComponent(sessionId)}/checklist`, { method: 'DELETE' });
  },

  resolvePermission: async (
    permissionId: string,
    decision: 'approve' | 'deny',
    optionId?: string
  ): Promise<{ permission_request: PermissionRequest }> => {
    return request(`/api/permissions/${encodeURIComponent(permissionId)}/resolve`, {
      method: 'POST',
      body: JSON.stringify({ decision, option_id: optionId }),
    });
  },
};
