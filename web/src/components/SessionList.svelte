<script lang="ts">
  import type { ProviderSummary, Session } from '../lib/types';
  import { sessionStatusToPhase } from '../lib/working-status';
  import WorkingIndicator from './WorkingIndicator.svelte';

  let {
    sessions,
    providers,
    selectedId,
    loading,
    providerFilter = $bindable(''),
    statusFilter = $bindable(''),
    onSelect,
    onNewSession,
  }: {
    sessions: Session[];
    providers: ProviderSummary[];
    selectedId: string | null;
    loading: boolean;
    providerFilter: string;
    statusFilter: string;
    onSelect: (id: string) => void;
    onNewSession: () => void;
  } = $props();

  const filtered = $derived(
    sessions.filter((s) => {
      if (providerFilter && s.provider_id !== providerFilter) return false;
      if (statusFilter && s.status !== statusFilter) return false;
      return true;
    })
  );
</script>

<div class="flex flex-1 min-h-0 flex-col">
  <div class="space-y-2 border-b border-base-content/8 px-3 pb-3">
    <button
      type="button"
      onclick={onNewSession}
      class="btn btn-primary btn-sm w-full rounded-full text-xs font-medium"
    >
      + New Session
    </button>

    <div class="grid grid-cols-2 gap-1.5">
      <select
        bind:value={providerFilter}
        class="select select-xs w-full rounded-full border-base-content/10 bg-base-100/80 text-[11px] text-base-content/80 focus:border-primary focus:outline-none"
      >
        <option value="">All Providers</option>
        {#each providers as p}
          <option value={p.id}>{p.name}</option>
        {/each}
      </select>

      <select
        bind:value={statusFilter}
        class="select select-xs w-full rounded-full border-base-content/10 bg-base-100/80 text-[11px] text-base-content/80 focus:border-primary focus:outline-none"
      >
        <option value="">All Status</option>
        <option value="running">running</option>
        <option value="waiting_permission">waiting</option>
        <option value="idle">idle</option>
        <option value="error">error</option>
      </select>
    </div>
  </div>

  <div class="flex-1 overflow-y-auto p-2 space-y-0.5">
    {#if loading}
      <div class="space-y-2 p-1">
        {#each [1, 2, 3] as _}
          <div class="h-11 animate-pulse rounded-xl bg-base-300/60"></div>
        {/each}
      </div>
    {:else if filtered.length === 0}
      <div class="px-3 py-6 text-center text-[12px] text-base-content/45">
        No Sessions yet.
      </div>
    {:else}
      {#each filtered as s (s.id)}
        <button
          type="button"
          onclick={() => onSelect(s.id)}
          class="w-full rounded-xl px-2.5 py-2 text-left transition-colors duration-150 {selectedId === s.id
            ? 'bg-base-300/85 text-base-content'
            : 'text-base-content/75 hover:bg-base-300/45 hover:text-base-content'}"
        >
          <div class="flex items-center gap-2">
            <WorkingIndicator phase={sessionStatusToPhase(s.status)} variant="dot" size="xs" />
            <span class="truncate text-[13px] font-medium">{s.title}</span>
          </div>
          <div class="mt-0.5 flex items-center justify-between pl-3.5 text-[11px] text-base-content/45">
            <span class="font-mono-tabular">{s.provider_id}</span>
            <span>{s.status}</span>
          </div>
        </button>
      {/each}
    {/if}
  </div>
</div>
