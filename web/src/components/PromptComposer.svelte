<script lang="ts">
  import { formatShortPath, pathBasename } from '../lib/paths';
  import type {
    Checklist,
    PermissionPolicy,
    ProviderCatalog,
    ProviderSummary,
  } from '../lib/types';
  import ChecklistStrip from './ChecklistStrip.svelte';
  import ComposerShell from './ComposerShell.svelte';
  import ModelPicker, { type ModelSelectionValue } from './ModelPicker.svelte';
  import PolicyToggle from './PolicyToggle.svelte';

  interface Props {
    sessionId: string;
    providerId: string;
    cwd: string;
    providers: ProviderSummary[];
    activeRunId: string | null;
    checklist?: Checklist | null;
    defaultPolicy: PermissionPolicy;
    defaultModel?: string;
    defaultEffort?: string;
    promptHistory?: readonly string[];
    onSend: (payload: {
      prompt: string;
      policy: PermissionPolicy;
      model?: string;
      effort?: string;
    }) => Promise<void>;
    onCancel: (runId: string) => Promise<void>;
    onDismissChecklist?: () => Promise<void>;
    onCatalogLoaded?: (providerId: string, catalog: ProviderCatalog) => void;
  }

  let {
    sessionId,
    providerId,
    cwd,
    providers,
    activeRunId,
    checklist = null,
    defaultPolicy,
    defaultModel,
    defaultEffort,
    promptHistory = [],
    onSend,
    onCancel,
    onDismissChecklist,
    onCatalogLoaded,
  }: Props = $props();

  let prompt = $state('');
  let policy = $state<PermissionPolicy>('read-only');
  let model = $state('');
  let effort = $state('');
  let sending = $state(false);
  let stopping = $state(false);
  let composerRef = $state<{ resetAfterSend: () => void } | null>(null);

  let activeProvider = $derived(providers.find((p) => p.id === providerId) ?? null);
  let isRunning = $derived(Boolean(activeRunId));

  $effect(() => {
    policy = defaultPolicy;
  });

  $effect(() => {
    model = defaultModel ?? activeProvider?.default_model ?? activeProvider?.catalog?.default_model ?? '';
  });

  $effect(() => {
    effort = defaultEffort ?? activeProvider?.default_effort ?? activeProvider?.catalog?.default_effort ?? '';
  });

  function handleModelChange(next: ModelSelectionValue): void {
    model = next.modelId;
    effort = next.effort;
  }

  async function submit(): Promise<void> {
    const text = prompt.trim();
    if (!text || isRunning || sending) return;
    sending = true;
    try {
      await onSend({
        prompt: text,
        policy,
        model: model.trim() || undefined,
        effort: effort.trim() || undefined,
      });
      composerRef?.resetAfterSend();
    } finally {
      sending = false;
    }
  }

  async function stop(): Promise<void> {
    if (!activeRunId || stopping) return;
    stopping = true;
    try {
      await onCancel(activeRunId);
    } finally {
      stopping = false;
    }
  }

  let cwdLabel = $derived(pathBasename(cwd) || formatShortPath(cwd));
</script>

<div class="shrink-0 px-4 pt-1 pb-5 sm:px-6">
  <div class="mx-auto w-full max-w-[760px]">
    <ChecklistStrip
      {checklist}
      {isRunning}
      resetKey={sessionId}
      onDismiss={onDismissChecklist}
    />
    <ComposerShell
      bind:this={composerRef}
      bind:value={prompt}
      variant="floating"
      rows={2}
      {promptHistory}
      resetKey={sessionId}
      disabled={sending}
      placeholder={isRunning
        ? 'Run is active — stop or wait to send another prompt...'
        : 'Ask for a change…'}
      ariaLabel="Follow-up prompt"
      onSend={() => void submit()}
    >
      {#snippet toolbarLeft()}
        {#if cwdLabel}
          <span
            class="font-mono-tabular hidden min-w-0 max-w-[180px] items-center gap-1 text-[11px] text-base-content/45 lg:inline-flex"
            title={cwd}
          >
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
              class="h-3 w-3 shrink-0"
            >
              <path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />
            </svg>
            <span class="truncate">{cwdLabel}</span>
          </span>
        {/if}

        <PolicyToggle bind:value={policy} disabled={isRunning} />
      {/snippet}

      {#snippet toolbarRight()}
        <div class="min-w-0 shrink">
          <ModelPicker
            {providers}
            lockedProviderId={providerId}
            selectedProviderId={providerId}
            selectedModelId={model}
            selectedEffort={effort}
            align="right"
            disabled={isRunning}
            onChange={handleModelChange}
            {onCatalogLoaded}
          />
        </div>

        {#if isRunning}
          <button
            type="button"
            disabled={stopping}
            onclick={() => void stop()}
            class="btn btn-soft btn-error btn-sm btn-circle shrink-0"
            title="Stop active Run"
            aria-label="Stop active Run"
          >
            <svg
              viewBox="0 0 24 24"
              fill="currentColor"
              aria-hidden="true"
              class="h-3.5 w-3.5"
            >
              <rect width="18" height="18" x="3" y="3" rx="2" />
            </svg>
          </button>
        {/if}

        <button
          type="button"
          disabled={!prompt.trim() || sending || isRunning}
          onclick={() => void submit()}
          class="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-content shadow-sm transition-all hover:brightness-110 disabled:bg-primary/22 disabled:text-primary/70 disabled:shadow-none"
          title={isRunning ? 'Wait for active Run to finish' : 'Send prompt'}
          aria-label="Send prompt"
        >
          {#if sending}
            <span class="loading loading-spinner loading-xs"></span>
          {:else}
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2.2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
              class="h-4 w-4"
            >
              <path d="m5 12 7-7 7 7" />
              <path d="M12 19V5" />
            </svg>
          {/if}
        </button>
      {/snippet}
    </ComposerShell>
  </div>
</div>
