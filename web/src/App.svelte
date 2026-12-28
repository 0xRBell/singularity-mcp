<script lang="ts">
  import { onMount } from 'svelte';
  import { api } from './lib/api';
  import { createSSEClient } from './lib/sse.svelte';
  import type {
    PermissionPolicy,
    PermissionRequest,
    ProviderCatalog,
    ProviderSummary,
    Run,
    RunEvent,
    Session,
    SSEMessage,
  } from './lib/types';
  import SessionList from './components/SessionList.svelte';
  import RunTimeline from './components/RunTimeline.svelte';
  import PromptComposer from './components/PromptComposer.svelte';
  import NewSessionView from './components/NewSessionView.svelte';
  import ProvidersView from './components/ProvidersView.svelte';

  type Theme = 'singularity-dark' | 'singularity-light';

  let theme = $state<Theme>('singularity-dark');
  let tab = $state<'sessions' | 'providers'>('sessions');
  let providers = $state<ProviderSummary[]>([]);
  let sessions = $state<Session[]>([]);
  let loadingSessions = $state(true);
  let selectedSessionId = $state<string | null>(null);
  let selectedSession = $state<Session | null>(null);
  let runs = $state<Run[]>([]);
  let events = $state<RunEvent[]>([]);
  let pendingPermissions = $state<PermissionRequest[]>([]);

  let providerFilter = $state('');
  let statusFilter = $state('');
  let errorBanner = $state('');

  const activeRunId = $derived(
    runs.find((r) => r.status === 'running' || r.status === 'waiting_permission')?.id ?? null
  );
  const promptHistory = $derived(runs.map((r) => r.prompt));

  const sse = createSSEClient(handleSSE);

  function applyTheme(next: Theme) {
    theme = next;
    if (typeof document !== 'undefined') {
      document.documentElement.setAttribute('data-theme', next);
    }
    try {
      localStorage.setItem('singularity-mcp-theme', next);
    } catch {
      // ignore
    }
  }

  function toggleTheme() {
    applyTheme(theme === 'singularity-dark' ? 'singularity-light' : 'singularity-dark');
  }

  function handleSSE(msg: SSEMessage) {
    switch (msg.type) {
      case 'session.updated': {
        const sess = msg.payload as Session;
        const idx = sessions.findIndex((s) => s.id === sess.id);
        if (idx >= 0) {
          sessions[idx] = sess;
        } else {
          sessions = [sess, ...sessions];
        }
        if (selectedSessionId === sess.id) {
          selectedSession = sess;
        }
        break;
      }
      case 'run.updated': {
        const run = msg.payload as Run;
        if (run.session_id !== selectedSessionId) return;
        const idx = runs.findIndex((r) => r.id === run.id);
        if (idx >= 0) {
          runs[idx] = run;
        } else {
          runs = [...runs, run];
        }
        break;
      }
      case 'run.event': {
        const ev = msg.payload as RunEvent;
        if (ev.session_id !== selectedSessionId) return;
        if (!events.some((e) => e.id === ev.id)) {
          events = [...events, ev];
        }
        if (ev.kind === 'text_chunk') {
          try {
            const text = JSON.parse(ev.payload_json).text ?? '';
            const idx = runs.findIndex((r) => r.id === ev.run_id);
            if (idx >= 0) {
              runs[idx] = { ...runs[idx], output_text: runs[idx].output_text + text };
            }
          } catch {
            // ignore
          }
        }
        break;
      }
      case 'permission.requested': {
        const pr = msg.payload as PermissionRequest;
        if (pr.session_id !== selectedSessionId) return;
        if (!pendingPermissions.some((p) => p.id === pr.id)) {
          pendingPermissions = [...pendingPermissions, pr];
        }
        break;
      }
      case 'permission.resolved': {
        const pr = msg.payload as PermissionRequest;
        if (pr.session_id !== selectedSessionId) return;
        pendingPermissions = pendingPermissions.filter((p) => p.id !== pr.id);
        break;
      }
    }
  }

  async function refreshAll() {
    try {
      const [provList, sessList] = await Promise.all([api.listProviders(), api.listSessions()]);
      providers = provList;
      sessions = sessList;
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    } finally {
      loadingSessions = false;
    }
  }

  async function selectSession(id: string) {
    tab = 'sessions';
    selectedSessionId = id;
    if (typeof window !== 'undefined') {
      window.history.replaceState(null, '', `/sessions/${id}`);
    }
    try {
      const detail = await api.getSession(id);
      selectedSession = detail.session;
      runs = detail.runs ?? [];
      events = detail.events ?? [];
      pendingPermissions = detail.pending_permissions ?? [];
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    }
  }

  function openNewSession() {
    tab = 'sessions';
    selectedSessionId = null;
    selectedSession = null;
    runs = [];
    events = [];
    pendingPermissions = [];
    if (typeof window !== 'undefined') {
      window.history.replaceState(null, '', '/');
    }
  }

  function handleCatalogLoaded(providerId: string, catalog: ProviderCatalog) {
    providers = providers.map((p) => (p.id === providerId ? { ...p, catalog } : p));
  }

  async function handleCreateSession(payload: {
    provider: string;
    prompt: string;
    cwd: string;
    model?: string;
    effort?: string;
    permission_policy: PermissionPolicy;
    title?: string;
  }) {
    const res = await api.createSession(payload);
    sessions = [res.session, ...sessions.filter((s) => s.id !== res.session.id)];
    await selectSession(res.session.id);
  }

  async function handleFollowUp(payload: {
    prompt: string;
    policy: PermissionPolicy;
    model?: string;
    effort?: string;
  }) {
    if (!selectedSessionId) return;
    try {
      const res = await api.createRun(selectedSessionId, {
        prompt: payload.prompt,
        model: payload.model,
        effort: payload.effort,
        permission_policy: payload.policy,
      });
      if (!runs.some((r) => r.id === res.run.id)) {
        runs = [...runs, res.run];
      }
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    }
  }

  async function handleCancel(runId: string) {
    try {
      const res = await api.cancelRun(runId);
      const idx = runs.findIndex((r) => r.id === runId);
      if (idx >= 0) runs[idx] = res.run;
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    }
  }

  async function handleResolvePermission(id: string, decision: 'approve' | 'deny') {
    try {
      await api.resolvePermission(id, decision);
      pendingPermissions = pendingPermissions.filter((p) => p.id !== id);
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    }
  }

  async function handleRetryRun(prompt: string) {
    if (!selectedSession) return;
    await handleFollowUp({
      prompt,
      policy: selectedSession.permission_policy,
      model: selectedSession.model,
      effort: selectedSession.effort,
    });
  }

  async function handleDismissChecklist() {
    if (!selectedSessionId) return;
    try {
      const res = await api.dismissChecklist(selectedSessionId);
      selectedSession = res.session;
      const idx = sessions.findIndex((s) => s.id === res.session.id);
      if (idx >= 0) sessions[idx] = res.session;
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : String(err);
    }
  }

  onMount(() => {
    try {
      const saved = localStorage.getItem('singularity-mcp-theme');
      if (saved === 'singularity-light' || saved === 'singularity-dark') {
        applyTheme(saved);
      }
    } catch {
      // ignore
    }

    sse.connect();
    refreshAll().then(() => {
      const match = window.location.pathname.match(/^\/sessions\/([^/]+)$/);
      if (match) {
        selectSession(match[1]);
      } else if (sessions.length > 0) {
        selectSession(sessions[0].id);
      }
    });
    return () => sse.disconnect();
  });

  const isHeroEmpty = $derived(tab === 'sessions' && !selectedSession);
</script>

<div class="flex h-screen gap-2.5 bg-base-100 p-2.5 text-base-content">
  <!-- Floating left rail (Singularity shell: no heavy full-width top bar) -->
  <aside
    class="floating-panel flex h-full w-72 shrink-0 flex-col rounded-2xl border border-base-content/10 bg-base-200 overflow-hidden"
  >
    <div class="flex items-center justify-between px-4 pt-3.5 pb-2.5">
      <div class="flex items-center gap-2 text-[13px] font-semibold tracking-tight">
        <span class="inline-block h-2 w-2 rounded-full bg-primary"></span>
        <span>Singularity</span>
        <span class="font-mono-tabular text-[11px] font-normal text-base-content/45">MCP</span>
      </div>
      <div class="flex items-center gap-1.5 text-[11px] text-base-content/50" title="Live event stream">
        <span
          class="h-1.5 w-1.5 rounded-full {sse.state === 'connected'
            ? 'bg-success'
            : sse.state === 'reconnecting'
              ? 'bg-warning animate-pulse'
              : 'bg-base-content/30'}"
        ></span>
        <span>{sse.state === 'connected' ? 'Live' : sse.state}</span>
      </div>
    </div>

    <!-- Pill-shaped view switcher -->
    <div class="px-3 pb-2.5">
      <div class="grid grid-cols-2 rounded-full bg-base-300/70 p-0.5 text-[12px]">
        <button
          type="button"
          onclick={() => (tab = 'sessions')}
          class="rounded-full py-1 font-medium transition-colors duration-150 {tab === 'sessions'
            ? 'bg-base-200 text-base-content shadow-xs'
            : 'text-base-content/60 hover:text-base-content'}"
        >
          Sessions
        </button>
        <button
          type="button"
          onclick={() => (tab = 'providers')}
          class="rounded-full py-1 font-medium transition-colors duration-150 {tab === 'providers'
            ? 'bg-base-200 text-base-content shadow-xs'
            : 'text-base-content/60 hover:text-base-content'}"
        >
          Providers
        </button>
      </div>
    </div>

    <SessionList
      {sessions}
      {providers}
      selectedId={tab === 'sessions' ? selectedSessionId : null}
      loading={loadingSessions}
      bind:providerFilter
      bind:statusFilter
      onSelect={selectSession}
      onNewSession={openNewSession}
    />

    <!-- Quiet rail footer with Light/Dark toggle -->
    <div class="flex items-center justify-between border-t border-base-content/8 px-3.5 py-2.5 text-[12px]">
      <span class="font-mono-tabular text-[11px] text-base-content/45">
        {providers.filter((p) => p.enabled).length} active providers
      </span>
      <button
        type="button"
        onclick={toggleTheme}
        class="rounded-full border border-base-content/10 bg-base-100/70 px-2.5 py-0.5 text-[11px] text-base-content/70 transition-colors hover:border-base-content/20 hover:text-base-content"
      >
        {theme === 'singularity-dark' ? 'Light' : 'Dark'}
      </button>
    </div>
  </aside>

  <!-- Main workbench stage -->
  <main
    class="flex flex-1 min-w-0 flex-col overflow-hidden rounded-2xl {isHeroEmpty
      ? 'ambient-glow-hero'
      : 'ambient-glow-subtle'}"
  >
    {#if errorBanner}
      <div
        class="mx-4 mt-2 flex items-center justify-between rounded-xl border border-error/30 bg-error/10 px-3.5 py-2 text-xs text-error"
      >
        <span>{errorBanner}</span>
        <button type="button" onclick={() => (errorBanner = '')} class="underline">Dismiss</button>
      </div>
    {/if}

    {#if tab === 'sessions'}
      {#if selectedSession}
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-base-content/8 px-6 py-3">
          <div class="min-w-0">
            <h1 class="truncate text-[14px] font-semibold text-base-content">{selectedSession.title}</h1>
            <div class="mt-0.5 flex flex-wrap items-center gap-2 text-[12px] text-base-content/55">
              <span class="font-mono-tabular rounded-full bg-base-200 border border-base-content/10 px-2 py-0.5 text-[11px] text-base-content/80">
                {selectedSession.provider_id}
              </span>
              <span class="rounded-full bg-base-200 border border-base-content/10 px-2 py-0.5 text-[11px]">
                {selectedSession.permission_policy}
              </span>
              {#if selectedSession.model}
                <span class="font-mono-tabular rounded-full bg-base-200 border border-base-content/10 px-2 py-0.5 text-[11px] text-base-content/75">
                  {selectedSession.model}
                </span>
              {/if}
              {#if selectedSession.effort}
                <span class="rounded-full bg-base-200 border border-base-content/10 px-2 py-0.5 text-[11px] text-base-content/65">
                  effort: {selectedSession.effort}
                </span>
              {/if}
              <span class="font-mono-tabular truncate text-[11px] text-base-content/45">{selectedSession.cwd}</span>
            </div>
          </div>
          {#if selectedSession.harness_name}
            <span class="rounded-full border border-base-content/10 bg-base-200/80 px-2.5 py-0.5 text-[11px] text-base-content/60">
              via {selectedSession.harness_name}
            </span>
          {/if}
        </div>

        <RunTimeline
          session={selectedSession}
          {runs}
          {events}
          {pendingPermissions}
          {activeRunId}
          onResolvePermission={handleResolvePermission}
          onRetry={handleRetryRun}
        />

        <PromptComposer
          sessionId={selectedSession.id}
          providerId={selectedSession.provider_id}
          cwd={selectedSession.cwd}
          {providers}
          {activeRunId}
          checklist={selectedSession.checklist}
          defaultPolicy={selectedSession.permission_policy}
          defaultModel={selectedSession.model}
          defaultEffort={selectedSession.effort}
          {promptHistory}
          onSend={handleFollowUp}
          onCancel={handleCancel}
          onDismissChecklist={handleDismissChecklist}
          onCatalogLoaded={handleCatalogLoaded}
        />
      {:else}
        <NewSessionView
          {providers}
          {sessions}
          onCreate={handleCreateSession}
          onCatalogLoaded={handleCatalogLoaded}
        />
      {/if}
    {:else}
      <ProvidersView {providers} onRefresh={refreshAll} />
    {/if}
  </main>
</div>
