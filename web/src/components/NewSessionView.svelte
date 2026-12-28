<script lang="ts">
  import { api } from '../lib/api';
  import { formatShortPath, pathBasename } from '../lib/paths';
  import type {
    PermissionPolicy,
    ProviderCatalog,
    ProviderSummary,
    Session,
  } from '../lib/types';
  import ComposerShell from './ComposerShell.svelte';
  import ModelPicker, { type ModelSelectionValue } from './ModelPicker.svelte';
  import PolicyToggle from './PolicyToggle.svelte';

  const RECENT_CWDS_KEY = 'singularity-mcp-recent-cwds';

  interface Props {
    providers: ProviderSummary[];
    sessions: Session[];
    onCreate: (payload: {
      provider: string;
      prompt: string;
      cwd: string;
      model?: string;
      effort?: string;
      permission_policy: PermissionPolicy;
      title?: string;
    }) => Promise<void>;
    onCatalogLoaded?: (providerId: string, catalog: ProviderCatalog) => void;
  }

  let { providers, sessions, onCreate, onCatalogLoaded }: Props = $props();

  let prompt = $state('');
  let providerId = $state('');
  let modelId = $state('');
  let effort = $state('');
  let policy = $state<PermissionPolicy>('read-only');
  let cwd = $state('');
  let title = $state('');
  let editingTitle = $state(false);
  let submitting = $state(false);
  let errorMsg = $state<string | null>(null);

  // Directory popover state
  let cwdMenuOpen = $state(false);
  let cwdDraft = $state('');
  let cwdSearch = $state('');
  let savedCwds = $state<string[]>(loadSavedCwds());

  let composerRef = $state<{
    focus: () => void;
    resetAfterSend: () => void;
  } | null>(null);
  let cwdMenuRoot = $state<HTMLDivElement | null>(null);
  let cwdInputEl = $state<HTMLInputElement | null>(null);
  let titleInputEl = $state<HTMLInputElement | null>(null);

  function loadSavedCwds(): string[] {
    if (typeof localStorage === 'undefined') return [];
    try {
      const raw = localStorage.getItem(RECENT_CWDS_KEY);
      if (!raw) return [];
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed)
        ? parsed.filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
        : [];
    } catch {
      return [];
    }
  }

  function rememberCwd(path: string): void {
    const trimmed = path.trim();
    if (!trimmed) return;
    const next = [trimmed, ...savedCwds.filter((p) => p !== trimmed)].slice(0, 12);
    savedCwds = next;
    try {
      localStorage.setItem(RECENT_CWDS_KEY, JSON.stringify(next));
    } catch {
      // ignore
    }
  }

  let enabledProviders = $derived(providers.filter((p) => p.enabled));

  let recentCwds = $derived.by(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const p of savedCwds) {
      const t = p.trim();
      if (t && !seen.has(t)) {
        seen.add(t);
        out.push(t);
      }
    }
    for (const s of sessions) {
      const t = s.cwd.trim();
      if (t && !seen.has(t)) {
        seen.add(t);
        out.push(t);
      }
    }
    return out;
  });

  let filteredRecentCwds = $derived.by(() => {
    const q = cwdSearch.trim().toLowerCase();
    if (!q) return recentCwds;
    return recentCwds.filter((p) => p.toLowerCase().includes(q));
  });

  // Initialize default provider once providers load
  $effect(() => {
    if (!providerId && enabledProviders.length > 0) {
      const preferred = enabledProviders.find((p) => p.available) ?? enabledProviders[0];
      providerId = preferred.id;
      policy = preferred.default_permission_policy;
      modelId = preferred.default_model ?? preferred.catalog?.default_model ?? '';
      effort = preferred.default_effort ?? preferred.catalog?.default_effort ?? '';
    }
  });

  // Initialize cwd from most recent directory when available
  $effect(() => {
    if (!cwd && recentCwds.length > 0) {
      cwd = recentCwds[0];
    }
  });

  // Lazily probe catalog for selected provider if not yet cached
  let probedProviderId = '';
  $effect(() => {
    const id = providerId;
    if (!id || id === probedProviderId) return;
    const found = providers.find((p) => p.id === id);
    if (!found) return;
    if (found.catalog && ((found.catalog.models?.length ?? 0) > 0 || (found.catalog.efforts?.length ?? 0) > 0)) {
      probedProviderId = id;
      return;
    }
    probedProviderId = id;
    api
      .getProviderCatalog(id, false)
      .then((cat) => {
        onCatalogLoaded?.(id, cat);
        if (providerId === id) {
          if (!modelId && cat.default_model) modelId = cat.default_model;
          if (!effort && cat.default_effort) effort = cat.default_effort;
        }
      })
      .catch(() => {
        // ignore background discovery errors
      });
  });

  let displayCwdName = $derived(cwd.trim() ? pathBasename(cwd) || formatShortPath(cwd) : '');
  let displayShortPath = $derived(cwd.trim() ? formatShortPath(cwd) : '');
  let canSubmit = $derived(Boolean(prompt.trim()) && enabledProviders.length > 0 && !submitting);

  function toggleCwdMenu(): void {
    if (submitting) return;
    cwdMenuOpen = !cwdMenuOpen;
    if (cwdMenuOpen) {
      cwdSearch = '';
      cwdDraft = formatShortPath(cwd);
      queueMicrotask(() => cwdInputEl?.focus());
    }
  }

  function selectCwd(nextPath: string): void {
    const trimmed = nextPath.trim();
    if (!trimmed) return;
    cwd = trimmed;
    rememberCwd(trimmed);
    cwdMenuOpen = false;
    errorMsg = null;
    queueMicrotask(() => composerRef?.focus());
  }

  function handleCwdFormSubmit(e: SubmitEvent): void {
    e.preventDefault();
    if (!cwdDraft.trim()) return;
    selectCwd(cwdDraft);
  }

  function handleModelChange(next: ModelSelectionValue): void {
    const providerChanged = next.providerId !== providerId;
    providerId = next.providerId;
    modelId = next.modelId;
    effort = next.effort;
    if (providerChanged) {
      const found = providers.find((p) => p.id === next.providerId);
      if (found) {
        policy = found.default_permission_policy;
      }
    }
  }

  function handleWindowClick(e: MouseEvent): void {
    if (!cwdMenuOpen) return;
    const target = e.target as Node | null;
    if (target && cwdMenuRoot && !cwdMenuRoot.contains(target)) {
      cwdMenuOpen = false;
    }
  }

  function handleWindowKeydown(e: KeyboardEvent): void {
    if (e.key === 'Escape' && cwdMenuOpen) {
      e.preventDefault();
      e.stopPropagation();
      cwdMenuOpen = false;
      queueMicrotask(() => composerRef?.focus());
    }
  }

  async function handleSubmit(): Promise<void> {
    const cleanPrompt = prompt.trim();
    if (!cleanPrompt || submitting) return;
    if (!providerId) {
      errorMsg = 'Enable at least one ACP Provider in Providers first.';
      return;
    }
    if (!cwd.trim()) {
      errorMsg = 'Set a working directory before starting a Session.';
      cwdMenuOpen = true;
      cwdDraft = '';
      queueMicrotask(() => cwdInputEl?.focus());
      return;
    }

    submitting = true;
    errorMsg = null;
    cwdMenuOpen = false;
    try {
      const cleanCwd = cwd.trim();
      rememberCwd(cleanCwd);
      await onCreate({
        provider: providerId,
        cwd: cleanCwd,
        prompt: cleanPrompt,
        model: modelId.trim() || undefined,
        effort: effort.trim() || undefined,
        permission_policy: policy,
        title: title.trim() || undefined,
      });
      composerRef?.resetAfterSend();
      title = '';
      editingTitle = false;
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : String(err);
    } finally {
      submitting = false;
    }
  }
</script>

<svelte:window onclick={handleWindowClick} onkeydown={handleWindowKeydown} />

<div class="relative flex h-full min-h-0 min-w-0 flex-col">
  <div class="flex min-h-0 flex-1 flex-col items-center justify-center overflow-y-auto px-6 py-12">
    <div class="flex w-full max-w-[680px] flex-col items-center">
      <!-- Centered Hero Heading (Singularity NewCodeSessionView style) -->
      <h1 class="text-center text-[26px] font-normal tracking-tight text-base-content sm:text-[28px]">
        {displayCwdName ? 'What are we building?' : 'What should this Session work on?'}
      </h1>

      {#if displayShortPath}
        <div
          class="mt-2 inline-flex max-w-full items-center gap-1.5 rounded-full px-3 py-0.5 text-[12px] text-base-content/45"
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
            class="h-3.5 w-3.5 shrink-0 opacity-65"
          >
            <path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />
          </svg>
          <span class="font-mono-tabular truncate">{displayShortPath}</span>
        </div>
      {:else}
        <div
          class="mt-2 inline-flex max-w-full items-center gap-1.5 rounded-full px-3 py-0.5 text-[12px] text-base-content/45"
        >
          <span>Select a working directory below to begin</span>
        </div>
      {/if}

      {#if errorMsg}
        <div
          role="alert"
          class="mt-5 flex w-full items-start justify-between gap-2 rounded-2xl border border-error/25 bg-error/10 px-4 py-2.5 text-[12px] text-error"
        >
          <span class="leading-relaxed">{errorMsg}</span>
          <button
            type="button"
            onclick={() => (errorMsg = null)}
            class="shrink-0 opacity-70 hover:opacity-100"
            aria-label="Dismiss error"
          >
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
              class="h-3.5 w-3.5"
            >
              <path d="M18 6 6 18" />
              <path d="m6 6 12 12" />
            </svg>
          </button>
        </div>
      {/if}

      <!-- Outer Setup Shell wrapping the nested Floating Composer -->
      <div class="mt-7 w-full rounded-[20px] border border-base-content/8 bg-base-300/45 p-1.5">
        <!-- Directory / Context Strip -->
        <div class="flex flex-wrap items-center justify-between gap-2 px-2 pt-1 pb-2">
          <div class="flex min-w-0 flex-wrap items-center gap-1">
            <!-- Working Directory Picker -->
            <div bind:this={cwdMenuRoot} class="relative min-w-0">
              <button
                type="button"
                disabled={submitting}
                onclick={toggleCwdMenu}
                aria-haspopup="listbox"
                aria-expanded={cwdMenuOpen}
                aria-label="Select working directory"
                title={cwd || 'Choose working directory'}
                class="inline-flex max-w-[260px] items-center gap-1.5 rounded-lg px-2 py-1 text-[12px] font-medium text-base-content/85 transition-colors hover:bg-base-200/75 hover:text-base-content disabled:opacity-50"
              >
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  class="h-3.5 w-3.5 shrink-0 text-primary/80"
                >
                  <path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />
                </svg>
                <span class="truncate">{displayCwdName || 'Select directory…'}</span>
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  class="h-3 w-3 shrink-0 text-base-content/45 transition-transform {cwdMenuOpen
                    ? 'rotate-180'
                    : ''}"
                >
                  <path d="m6 9 6 6 6-6" />
                </svg>
              </button>

              {#if cwdMenuOpen}
                <div
                  role="listbox"
                  aria-label="Working directories"
                  class="floating-panel absolute top-full left-0 z-40 mt-1.5 flex w-80 flex-col overflow-hidden rounded-2xl border border-base-content/10 bg-base-200"
                >
                  {#if recentCwds.length > 4}
                    <div class="flex items-center gap-1.5 border-b border-base-content/8 px-3 py-2">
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
                        bind:value={cwdSearch}
                        type="text"
                        placeholder="Filter recent directories..."
                        class="min-w-0 flex-1 bg-transparent text-[12px] text-base-content placeholder:text-base-content/40 focus:outline-none"
                      />
                    </div>
                  {/if}

                  {#if recentCwds.length > 0}
                    <div class="max-h-56 overflow-y-auto p-1.5">
                      <div
                        class="px-2.5 pt-1 pb-1 text-[10px] font-semibold tracking-wider text-base-content/45 uppercase"
                      >
                        Recent Directories
                      </div>
                      {#if filteredRecentCwds.length === 0}
                        <div class="px-3 py-3 text-center text-[12px] text-base-content/50">
                          No directories match "{cwdSearch.trim()}".
                        </div>
                      {:else}
                        {#each filteredRecentCwds as dir (dir)}
                          <button
                            type="button"
                            role="option"
                            aria-selected={dir === cwd}
                            onclick={() => selectCwd(dir)}
                            class="flex w-full items-center justify-between gap-2 rounded-xl px-2.5 py-1.5 text-left text-[12px] transition-colors {dir === cwd
                              ? 'bg-primary/15 font-medium text-base-content'
                              : 'text-base-content/80 hover:bg-base-300/65'}"
                          >
                            <span class="flex min-w-0 items-center gap-2">
                              <svg
                                viewBox="0 0 24 24"
                                fill="none"
                                stroke="currentColor"
                                stroke-width="2"
                                stroke-linecap="round"
                                stroke-linejoin="round"
                                aria-hidden="true"
                                class="h-3.5 w-3.5 shrink-0 text-base-content/50"
                              >
                                <path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />
                              </svg>
                              <span class="min-w-0">
                                <span class="block truncate">{pathBasename(dir) || dir}</span>
                                <span class="font-mono-tabular block truncate text-[10px] text-base-content/45">
                                  {formatShortPath(dir)}
                                </span>
                              </span>
                            </span>
                            {#if dir === cwd}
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
                      {/if}
                    </div>
                  {/if}

                  <div class="{recentCwds.length > 0 ? 'border-t border-base-content/8' : ''} p-2">
                    <form onsubmit={handleCwdFormSubmit} class="space-y-2">
                      <div class="px-1 text-[10px] font-semibold tracking-wider text-base-content/45 uppercase">
                        Working Directory Path
                      </div>
                      <div class="flex items-center gap-1.5">
                        <input
                          bind:this={cwdInputEl}
                          bind:value={cwdDraft}
                          type="text"
                          placeholder="~/github/my-project"
                          aria-label="Working directory path"
                          class="input input-xs font-mono-tabular h-7 min-w-0 flex-1 rounded-lg border-base-content/12 bg-base-100 text-[11.5px] focus:border-primary focus:outline-none"
                        />
                        <button
                          type="submit"
                          disabled={!cwdDraft.trim()}
                          class="btn btn-primary btn-xs h-7 rounded-lg px-2.5 text-[11px] font-medium"
                        >
                          Set
                        </button>
                      </div>
                    </form>
                  </div>
                </div>
              {/if}
            </div>
          </div>

          <!-- Quiet optional title toggle -->
          <div class="flex shrink-0 items-center">
            {#if editingTitle}
              <input
                bind:this={titleInputEl}
                bind:value={title}
                type="text"
                placeholder="Session title (optional)"
                aria-label="Session title"
                onblur={() => {
                  if (!title.trim()) editingTitle = false;
                }}
                onkeydown={(e) => {
                  if (e.key === 'Escape') {
                    title = '';
                    editingTitle = false;
                    composerRef?.focus();
                  } else if (e.key === 'Enter') {
                    e.preventDefault();
                    composerRef?.focus();
                  }
                }}
                class="w-44 rounded-lg border border-base-content/10 bg-base-200/80 px-2 py-0.5 text-[11.5px] text-base-content placeholder:text-base-content/40 focus:border-primary/50 focus:outline-none"
              />
            {:else}
              <button
                type="button"
                disabled={submitting}
                onclick={() => {
                  editingTitle = true;
                  queueMicrotask(() => titleInputEl?.focus());
                }}
                class="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11.5px] text-base-content/50 transition-colors hover:bg-base-200/75 hover:text-base-content disabled:opacity-50"
                title="Set an optional custom title (otherwise derived from your prompt)"
              >
                <svg
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                  class="h-3 w-3 opacity-70"
                >
                  <path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z" />
                </svg>
                <span>Title</span>
              </button>
            {/if}
          </div>
        </div>

        <!-- Nested Inner Floating Composer Card -->
        <ComposerShell
          bind:this={composerRef}
          bind:value={prompt}
          variant="nested"
          rows={3}
          disabled={submitting}
          autofocus={true}
          placeholder={displayCwdName
            ? `Ask for a change in ${displayCwdName}…`
            : 'Describe the task for this Session…'}
          ariaLabel="Opening prompt for Session"
          onSend={() => void handleSubmit()}
        >
          {#snippet toolbarLeft()}
            <PolicyToggle bind:value={policy} disabled={submitting} />
          {/snippet}

          {#snippet toolbarRight()}
            <div class="min-w-0 shrink">
              <ModelPicker
                {providers}
                selectedProviderId={providerId}
                selectedModelId={modelId}
                selectedEffort={effort}
                align="right"
                disabled={submitting}
                onChange={handleModelChange}
                {onCatalogLoaded}
              />
            </div>

            <button
              type="button"
              disabled={!canSubmit}
              onclick={() => void handleSubmit()}
              class="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-content shadow-sm transition-all hover:brightness-110 disabled:bg-primary/22 disabled:text-primary/70 disabled:shadow-none"
              title="Start Session"
              aria-label="Start Session"
            >
              {#if submitting}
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
  </div>
</div>
