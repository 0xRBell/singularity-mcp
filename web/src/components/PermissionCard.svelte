<script lang="ts">
  import type { PermissionRequest } from '../lib/types';

  let {
    request,
    onResolve,
  }: {
    request: PermissionRequest;
    onResolve: (id: string, decision: 'approve' | 'deny') => Promise<void>;
  } = $props();

  let busy = $state(false);

  async function decide(decision: 'approve' | 'deny') {
    busy = true;
    try {
      await onResolve(request.id, decision);
    } finally {
      busy = false;
    }
  }
</script>

<div class="rounded-2xl border border-warning/35 bg-warning/8 p-4 text-[13px]">
  <div class="flex items-center justify-between gap-2">
    <div class="flex items-center gap-2">
      <span class="inline-block h-2 w-2 rounded-full bg-warning animate-pulse"></span>
      <span class="font-medium text-base-content">Permission Request</span>
      <span class="rounded-full bg-base-200 border border-base-content/10 px-2 py-0.5 text-[11px] text-base-content/70">
        {request.kind}
      </span>
    </div>
    <span class="font-mono-tabular text-xs text-base-content/60">{request.tool_name}</span>
  </div>

  {#if request.details_json && request.details_json !== '{}'}
    <pre class="font-mono-tabular mt-2.5 max-h-40 overflow-auto rounded-xl border border-base-content/10 bg-base-100/80 p-2.5 text-[11.5px] text-base-content/80">{request.details_json}</pre>
  {/if}

  {#if request.status === 'pending'}
    <div class="mt-3 flex items-center gap-2">
      <button
        type="button"
        disabled={busy}
        onclick={() => decide('approve')}
        class="btn btn-success btn-xs rounded-full px-3.5 text-xs font-medium"
      >
        Approve
      </button>
      <button
        type="button"
        disabled={busy}
        onclick={() => decide('deny')}
        class="btn btn-error btn-xs rounded-full px-3.5 text-xs font-medium"
      >
        Deny
      </button>
    </div>
  {:else}
    <div class="mt-2 text-xs text-base-content/60">
      Resolved: <span class="font-medium text-base-content">{request.status}</span>
      {#if request.resolution_reason}
        <span>({request.resolution_reason})</span>
      {/if}
    </div>
  {/if}
</div>
