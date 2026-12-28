<script lang="ts">
  import { api } from '../lib/api';
  import type { ConfigChoice, ProviderCatalog, ProviderSummary } from '../lib/types';
  import ModelIcon from './ModelIcon.svelte';

  export interface ModelSelectionValue {
    providerId: string;
    modelId: string;
    effort: string;
  }

  interface Props {
    providers: ProviderSummary[];
    selectedProviderId: string;
    selectedModelId: string;
    selectedEffort: string;
    lockedProviderId?: string | null;
    align?: 'left' | 'right';
    disabled?: boolean;
    onChange: (next: ModelSelectionValue) => void;
    onCatalogLoaded?: (providerId: string, catalog: ProviderCatalog) => void;
  }

  let {
    providers,
    selectedProviderId,
    selectedModelId,
    selectedEffort,
    lockedProviderId = null,
    align = 'right',
    disabled = false,
    onChange,
    onCatalogLoaded,
  }: Props = $props();

  let modelMenuOpen = $state(false);
  let reasoningMenuOpen = $state(false);
  let searchQuery = $state('');
  let refreshing = $state(false);
  let refreshError = $state<string | null>(null);
  let rootEl = $state<HTMLDivElement | null>(null);
  let searchInputEl = $state<HTMLInputElement | null>(null);

  const FALLBACK_EFFORTS: ConfigChoice[] = [
    { id: 'low', name: 'Low' },
    { id: 'medium', name: 'Medium' },
    { id: 'high', name: 'High' },
    { id: 'xhigh', name: 'XHigh' },
  ];

  let visibleProviders = $derived.by(() => {
    if (lockedProviderId) {
      return providers.filter((p) => p.id === lockedProviderId);
    }
    return providers.filter((p) => p.enabled);
  });

  let activeProvider = $derived(
    visibleProviders.find((p) => p.id === selectedProviderId) ??
      providers.find((p) => p.id === selectedProviderId) ??
      visibleProviders[0] ??
      null,
  );

  let effectiveModelId = $derived(
    selectedModelId || activeProvider?.default_model || activeProvider?.catalog?.default_model || '',
  );

  let activeModelOption = $derived(
    effectiveModelId
      ? (activeProvider?.catalog?.models?.find((m) => m.id === effectiveModelId) ?? null)
      : null,
  );

  let effortOptions = $derived.by((): ConfigChoice[] => {
    if (!activeProvider) return [];
    const cat = activeProvider.catalog;
    if (cat?.efforts && cat.efforts.length > 0) {
      return cat.efforts;
    }
    // If catalog was already probed with models and no efforts, hide reasoning selector
    if (cat && (cat.models?.length ?? 0) > 0 && (!cat.efforts || cat.efforts.length === 0)) {
      return [];
    }
    return FALLBACK_EFFORTS;
  });

  let effectiveEffort = $derived(
    selectedEffort || activeProvider?.default_effort || activeProvider?.catalog?.default_effort || '',
  );

  let activeEffortOption = $derived(
    effectiveEffort ? (effortOptions.find((e) => e.id === effectiveEffort) ?? null) : null,
  );

  let totalModelsCount = $derived(
    visibleProviders.reduce((sum, p) => sum + (p.catalog?.models?.length ?? 0), 0),
  );

  let normalizedQuery = $derived(searchQuery.trim().toLowerCase());

  let filteredGroups = $derived.by(() => {
    const q = normalizedQuery;
    return visibleProviders
      .map((provider) => {
        const models = provider.catalog?.models ?? [];
        const providerMatches =
          !q ||
          provider.name.toLowerCase().includes(q) ||
          provider.id.toLowerCase().includes(q);
        const matchingModels = q
          ? models.filter(
              (m) =>
                providerMatches ||
                m.name.toLowerCase().includes(q) ||
                m.id.toLowerCase().includes(q) ||
                (m.description?.toLowerCase().includes(q) ?? false),
            )
          : models;
        return {
          provider,
          models: matchingModels,
          showDefaultRow: models.length === 0 && providerMatches,
        };
      })
      .filter((group) => group.models.length > 0 || group.showDefaultRow);
  });

  let buttonLabel = $derived.by(() => {
    if (!activeProvider) {
      return visibleProviders.length === 0 ? 'No Provider' : 'Select Model';
    }
    if (effectiveModelId) {
      return activeModelOption?.name ?? effectiveModelId;
    }
    return activeProvider.name;
  });

  let buttonSubLabel = $derived.by(() => {
    if (!activeProvider) return null;
    if (effectiveModelId) return activeProvider.name;
    return null;
  });

  function statusDotClass(provider: ProviderSummary): string {
    if (provider.available && provider.enabled) return 'bg-success';
    if (provider.enabled) return 'bg-warning';
    return 'bg-base-content/35';
  }

  async function refreshModels(forceRefresh = false): Promise<void> {
    if (refreshing || visibleProviders.length === 0) return;
    refreshing = true;
    refreshError = null;
    try {
      const targets = visibleProviders.filter((p) => p.available || p.id === selectedProviderId);
      const list = targets.length > 0 ? targets : visibleProviders;
      const results = await Promise.allSettled(
        list.map(async (p) => {
          const cat = await api.getProviderCatalog(p.id, forceRefresh);
          onCatalogLoaded?.(p.id, cat);
        }),
      );
      const failed = results.filter((r) => r.status === 'rejected');
      if (failed.length === results.length && failed.length > 0) {
        const reason = failed[0] as PromiseRejectedResult;
        refreshError = reason.reason instanceof Error ? reason.reason.message : 'Failed to discover models';
      }
    } finally {
      refreshing = false;
    }
  }

  function toggleModelMenu(): void {
    if (disabled) return;
    reasoningMenuOpen = false;
    modelMenuOpen = !modelMenuOpen;
    if (modelMenuOpen) {
      searchQuery = '';
      if (totalModelsCount === 0 && visibleProviders.length > 0 && !refreshing) {
        void refreshModels(false);
      }
      queueMicrotask(() => searchInputEl?.focus());
    }
  }

  function toggleReasoningMenu(): void {
    if (disabled) return;
    modelMenuOpen = false;
    reasoningMenuOpen = !reasoningMenuOpen;
  }

  function closeMenus(): void {
    modelMenuOpen = false;
    reasoningMenuOpen = false;
  }

  function selectProviderAndModel(provider: ProviderSummary, modelId: string): void {
    const nextEfforts = provider.catalog?.efforts ?? [];
    const preserveEffort =
      selectedEffort &&
      (nextEfforts.length === 0 || nextEfforts.some((e) => e.id === selectedEffort))
        ? selectedEffort
        : '';

    onChange({
      providerId: provider.id,
      modelId,
      effort: preserveEffort,
    });
    closeMenus();
  }

  function selectEffort(effortId: string): void {
    onChange({
      providerId: activeProvider?.id ?? selectedProviderId,
      modelId: selectedModelId,
      effort: effortId,
    });
    closeMenus();
  }

  function handleWindowClick(e: MouseEvent): void {
    if (!modelMenuOpen && !reasoningMenuOpen) return;
    const target = e.target as Node | null;
    if (rootEl && target && !rootEl.contains(target)) {
      closeMenus();
    }
  }

  function handleWindowKeydown(e: KeyboardEvent): void {
    if (e.key === 'Escape' && (modelMenuOpen || reasoningMenuOpen)) {
      e.preventDefault();
      closeMenus();
    }
  }

  function handleRefreshClick(e: MouseEvent): void {
    e.stopPropagation();
    void refreshModels(true);
  }
</script>

<svelte:window onclick={handleWindowClick} onkeydown={handleWindowKeydown} />

<div bind:this={rootEl} class="relative flex min-w-0 flex-nowrap items-center gap-1">
  <!-- Unified Minimal Model Picker (Singularity style) -->
  <div class="relative min-w-0 shrink">
    <button
      type="button"
      {disabled}
      onclick={toggleModelMenu}
      aria-haspopup="listbox"
      aria-expanded={modelMenuOpen}
      aria-label="Model and Provider"
      title={buttonSubLabel ? `${buttonLabel} via ${buttonSubLabel}` : buttonLabel}
      class="inline-flex h-7 max-w-[140px] min-w-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-[12px] font-medium text-base-content/85 transition-colors hover:bg-base-300/65 hover:text-base-content focus:outline-none disabled:opacity-50 sm:max-w-[190px]"
    >
      <ModelIcon
        modelId={effectiveModelId}
        modelName={activeModelOption?.name}
        providerId={activeProvider?.id}
        providerName={activeProvider?.name}
        class="h-3 w-3"
      />
      <span class="truncate">{buttonLabel}</span>
    </button>

    {#if modelMenuOpen}
      <div
        role="listbox"
        aria-label="Available models across connected providers"
        class="floating-panel absolute bottom-full z-40 mb-2 flex w-80 flex-col overflow-hidden rounded-2xl border border-base-content/10 bg-base-200 {align === 'right'
          ? 'right-0'
          : 'left-0'}"
      >
        <div class="flex items-center justify-between gap-2 border-b border-base-content/8 px-3 py-2">
          {#if totalModelsCount > 5}
            <div class="flex min-w-0 flex-1 items-center gap-1.5">
              <svg
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                class="h-3.5 w-3.5 shrink-0 text-base-content/40"
              >
                <circle cx="11" cy="11" r="8" />
                <path d="m21 21-4.3-4.3" />
              </svg>
              <input
                bind:this={searchInputEl}
                bind:value={searchQuery}
                type="text"
                placeholder="Filter models or providers..."
                class="min-w-0 flex-1 bg-transparent text-[12px] text-base-content placeholder:text-base-content/40 focus:outline-none"
              />
            </div>
          {:else}
            <span class="text-[11px] font-semibold tracking-wider text-base-content/50 uppercase">
              {lockedProviderId ? 'Models' : 'Models & Providers'}
            </span>
          {/if}
          <button
            type="button"
            disabled={refreshing}
            onclick={handleRefreshClick}
            title="Probe connected ACP providers for available models and reasoning options"
            aria-label="Refresh available models"
            class="btn btn-ghost btn-xs btn-circle text-base-content/55 hover:text-base-content"
          >
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
              class="h-3 w-3 {refreshing ? 'animate-spin' : ''}"
            >
              <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
              <path d="M21 3v5h-5" />
              <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
              <path d="M8 16H3v5" />
            </svg>
          </button>
        </div>

        <div class="max-h-72 overflow-y-auto p-1.5">
          {#if refreshError}
            <div class="mb-1.5 rounded-xl bg-warning/15 px-2.5 py-2 text-[11px] leading-snug text-warning">
              {refreshError}
            </div>
          {/if}

          {#if visibleProviders.length === 0}
            <div class="px-3 py-4 text-center text-[12px] text-base-content/50">
              No enabled Providers yet. Enable one in Providers.
            </div>
          {:else if filteredGroups.length === 0}
            <div class="px-3 py-4 text-center text-[12px] text-base-content/50">
              No models match "{searchQuery.trim()}".
            </div>
          {:else}
            {#each filteredGroups as group (group.provider.id)}
              <div class="mb-1.5 last:mb-0">
                <div
                  class="flex items-center justify-between gap-2 px-2.5 pt-1.5 pb-1 text-[10px] font-semibold tracking-wider text-base-content/45 uppercase"
                >
                  <span class="flex min-w-0 items-center gap-1.5">
                    <span
                      class="inline-block h-1.5 w-1.5 shrink-0 rounded-full {statusDotClass(group.provider)}"
                    ></span>
                    <ModelIcon
                      providerId={group.provider.id}
                      providerName={group.provider.name}
                      class="h-3 w-3 opacity-80"
                    />
                    <span class="truncate">{group.provider.name}</span>
                  </span>
                  <span class="font-mono-tabular shrink-0 font-normal lowercase opacity-75">
                    {group.provider.id}
                  </span>
                </div>

                {#if group.models.length > 0}
                  {#each group.models as model (model.id)}
                    <button
                      type="button"
                      role="option"
                      aria-selected={activeProvider?.id === group.provider.id && effectiveModelId === model.id}
                      onclick={() => selectProviderAndModel(group.provider, model.id)}
                      class="flex w-full items-center justify-between gap-2 rounded-xl px-2.5 py-1.5 text-left text-[12px] transition-colors {activeProvider?.id === group.provider.id && effectiveModelId === model.id
                        ? 'bg-primary/15 font-medium text-base-content'
                        : 'text-base-content/80 hover:bg-base-300/65'}"
                    >
                      <span class="flex min-w-0 items-center gap-2">
                        <ModelIcon
                          modelId={model.id}
                          modelName={model.name}
                          providerId={group.provider.id}
                          providerName={group.provider.name}
                          class="h-4 w-4"
                        />
                        <span class="min-w-0">
                          <span class="flex items-center gap-1.5">
                            <span class="truncate">{model.name}</span>
                            {#if model.id === group.provider.default_model || model.id === group.provider.catalog?.default_model}
                              <span
                                class="rounded bg-base-300/80 px-1 py-0.2 text-[9px] font-normal text-base-content/50"
                              >
                                default
                              </span>
                            {/if}
                          </span>
                          {#if model.description}
                            <span class="block truncate text-[10px] text-base-content/45">
                              {model.description}
                            </span>
                          {/if}
                        </span>
                      </span>
                      {#if activeProvider?.id === group.provider.id && effectiveModelId === model.id}
                        <svg
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          stroke-width="2.2"
                          stroke-linecap="round"
                          stroke-linejoin="round"
                          aria-hidden="true"
                          class="h-3.5 w-3.5 shrink-0 text-primary"
                        >
                          <path d="M20 6 9 17l-5-5" />
                        </svg>
                      {/if}
                    </button>
                  {/each}
                {:else}
                  <button
                    type="button"
                    role="option"
                    aria-selected={activeProvider?.id === group.provider.id && !selectedModelId}
                    onclick={() => selectProviderAndModel(group.provider, '')}
                    class="flex w-full items-center justify-between gap-2 rounded-xl px-2.5 py-1.5 text-left text-[12px] transition-colors {activeProvider?.id === group.provider.id && !selectedModelId
                      ? 'bg-primary/15 font-medium text-base-content'
                      : 'text-base-content/80 hover:bg-base-300/65'}"
                  >
                    <span class="flex min-w-0 items-center gap-2">
                      <ModelIcon
                        providerId={group.provider.id}
                        providerName={group.provider.name}
                        class="h-4 w-4"
                      />
                      <span class="min-w-0">
                        <span class="block truncate">{group.provider.name} (Default)</span>
                        <span class="flex items-center gap-1.5 truncate text-[10px] text-base-content/45">
                          {#if refreshing}
                            <span class="loading loading-spinner loading-xs"></span>
                            <span>Discovering models...</span>
                          {:else if group.provider.catalog}
                            <span>Uses provider default model</span>
                          {:else}
                            <span>Click refresh above to fetch models</span>
                          {/if}
                        </span>
                      </span>
                    </span>
                    {#if activeProvider?.id === group.provider.id && !selectedModelId}
                      <svg
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="2.2"
                        stroke-linecap="round"
                        stroke-linejoin="round"
                        aria-hidden="true"
                        class="h-3.5 w-3.5 shrink-0 text-primary"
                      >
                        <path d="M20 6 9 17l-5-5" />
                      </svg>
                    {/if}
                  </button>
                {/if}
              </div>
            {/each}
          {/if}
        </div>
      </div>
    {/if}
  </div>

  <!-- Reasoning / Effort Selector -->
  {#if effortOptions.length > 0 && activeProvider}
    <div class="relative shrink-0">
      <button
        type="button"
        {disabled}
        onclick={toggleReasoningMenu}
        aria-haspopup="listbox"
        aria-expanded={reasoningMenuOpen}
        aria-label="Reasoning effort"
        title="Reasoning: {activeEffortOption?.name ?? (effectiveEffort || 'Default')}"
        class="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-full px-2 text-[11px] font-medium text-base-content/55 transition-colors hover:bg-base-300/65 hover:text-base-content focus:outline-none disabled:opacity-50"
      >
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
          class="h-3 w-3 shrink-0 text-base-content/50"
        >
          <path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z" />
          <path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z" />
          <path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4" />
        </svg>
        <span class="max-w-[90px] truncate">
          {activeEffortOption?.name ?? (effectiveEffort || 'Default')}
        </span>
      </button>

      {#if reasoningMenuOpen}
        <div
          role="listbox"
          aria-label="Reasoning effort"
          class="floating-panel absolute bottom-full z-40 mb-2 w-52 overflow-hidden rounded-2xl border border-base-content/10 bg-base-200 p-1.5 {align === 'right'
            ? 'right-0'
            : 'left-0'}"
        >
          <div
            class="px-2.5 pt-1 pb-1.5 text-[10px] font-semibold tracking-wider text-base-content/45 uppercase"
          >
            Reasoning
          </div>

          <button
            type="button"
            role="option"
            aria-selected={!selectedEffort}
            onclick={() => selectEffort('')}
            class="flex w-full items-center justify-between gap-2 rounded-xl px-2.5 py-1.5 text-left text-[12px] transition-colors {!selectedEffort
              ? 'bg-primary/15 font-medium text-base-content'
              : 'text-base-content/80 hover:bg-base-300/65'}"
          >
            <span class="truncate">Default</span>
            {#if !selectedEffort}
              <svg
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2.2"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
                class="h-3.5 w-3.5 shrink-0 text-primary"
              >
                <path d="M20 6 9 17l-5-5" />
              </svg>
            {/if}
          </button>

          {#each effortOptions as level (level.id)}
            <button
              type="button"
              role="option"
              aria-selected={selectedEffort === level.id}
              onclick={() => selectEffort(level.id)}
              class="flex w-full items-center justify-between gap-2 rounded-xl px-2.5 py-1.5 text-left text-[12px] transition-colors {selectedEffort === level.id
                ? 'bg-primary/15 font-medium text-base-content'
                : 'text-base-content/80 hover:bg-base-300/65'}"
            >
              <span class="min-w-0">
                <span class="block truncate">{level.name}</span>
                {#if level.description}
                  <span class="block truncate text-[10px] text-base-content/45">
                    {level.description}
                  </span>
                {/if}
              </span>
              {#if selectedEffort === level.id}
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2.2"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  class="h-3.5 w-3.5 shrink-0 text-primary"
                >
                  <path d="M20 6 9 17l-5-5" />
                </svg>
              {/if}
            </button>
          {/each}
        </div>
      {/if}
    </div>
  {/if}
</div>
