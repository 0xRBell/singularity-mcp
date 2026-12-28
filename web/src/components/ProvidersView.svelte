<script lang="ts">
  import { api } from '../lib/api';
  import type { PermissionPolicy, ProviderSummary } from '../lib/types';

  let {
    providers,
    onRefresh,
  }: {
    providers: ProviderSummary[];
    onRefresh: () => Promise<void>;
  } = $props();

  let testing = $state<Record<string, boolean>>({});
  let testResult = $state<Record<string, { ok: boolean; text: string }>>({});
  let editingId = $state<string | null>(null);
  let editName = $state('');
  let editCmd = $state('');
  let editArgs = $state('');
  let editPolicy = $state<PermissionPolicy>('read-only');
  let editModel = $state('');
  let editEffort = $state('');
  let editEnabled = $state(true);
  let copiedKey = $state('');
  let activeSnippetKey = $state('claude-code');

  function startEdit(p: ProviderSummary) {
    editingId = p.id;
    editName = p.name;
    editCmd = p.command ?? '';
    editArgs = (p.args ?? []).join(' ');
    editPolicy = p.default_permission_policy;
    editModel = p.default_model ?? '';
    editEffort = p.default_effort ?? '';
    editEnabled = p.enabled;
  }

  async function saveEdit() {
    if (!editingId) return;
    await api.upsertProvider(editingId, {
      name: editName.trim() || editingId,
      command: editCmd.trim(),
      args: editArgs.trim() ? editArgs.trim().split(/\s+/) : [],
      enabled: editEnabled,
      default_permission_policy: editPolicy,
      default_model: editModel.trim() || undefined,
      default_effort: editEffort.trim() || undefined,
    });
    editingId = null;
    await onRefresh();
  }

  async function toggleEnabled(p: ProviderSummary) {
    await api.upsertProvider(p.id, {
      name: p.name,
      command: p.command ?? '',
      args: p.args ?? [],
      enabled: !p.enabled,
      default_permission_policy: p.default_permission_policy,
      default_model: p.default_model,
      default_effort: p.default_effort,
    });
    await onRefresh();
  }

  async function runTest(id: string) {
    testing[id] = true;
    try {
      const res = await api.testProvider(id);
      if (res.ok) {
        const info = res.agent_info?.name ? `${res.agent_info.name} ${res.agent_info.version ?? ''}`.trim() : 'connected';
        const modelCount = res.catalog?.models?.length ?? 0;
        const effortCount = res.catalog?.efforts?.length ?? 0;
        const catalogInfo = modelCount > 0 || effortCount > 0 ? ` · ${modelCount} models, ${effortCount} effort levels` : '';
        testResult[id] = { ok: true, text: `OK (ACP v${res.protocol_version ?? '?'} · ${info}${catalogInfo})` };
        await onRefresh();
      } else {
        testResult[id] = { ok: false, text: res.error ?? 'Failed' };
      }
    } catch (err) {
      testResult[id] = { ok: false, text: err instanceof Error ? err.message : String(err) };
    } finally {
      testing[id] = false;
    }
  }

  const origin = typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:4737';
  const mcpUrl = `${origin}/mcp`;

  const snippets = $derived([
    {
      key: 'claude-code',
      label: 'Claude Code',
      transport: 'Streamable HTTP',
      hint: 'Run in your terminal',
      code: `claude mcp add --transport http singularity ${mcpUrl}`,
    },
    {
      key: 'claude-desktop',
      label: 'Claude Desktop',
      transport: 'stdio bridge',
      hint: 'claude_desktop_config.json',
      code: JSON.stringify(
        {
          mcpServers: {
            singularity: {
              command: 'singularity-mcp',
              args: ['stdio'],
            },
          },
        },
        null,
        2
      ),
    },
    {
      key: 'codex',
      label: 'Codex',
      transport: 'Streamable HTTP',
      hint: '~/.codex/config.toml',
      code: `[mcp_servers.singularity]\nurl = "${mcpUrl}"`,
    },
    {
      key: 'agy',
      label: 'Antigravity',
      transport: 'Streamable HTTP',
      hint: '~/.gemini/config/mcp_config.json',
      code: JSON.stringify(
        {
          mcpServers: {
            singularity: {
              serverUrl: mcpUrl,
            },
          },
        },
        null,
        2
      ),
    },
    {
      key: 'opencode',
      label: 'OpenCode',
      transport: 'Streamable HTTP',
      hint: 'opencode.json (or: opencode mcp add singularity --global --url ' + mcpUrl + ')',
      code: JSON.stringify(
        {
          $schema: 'https://opencode.ai/config.json',
          mcp: {
            servers: {
              singularity: {
                type: 'remote',
                url: mcpUrl,
                enabled: true,
              },
            },
          },
        },
        null,
        2
      ),
    },
    {
      key: 'grok',
      label: 'Grok Build',
      transport: 'Streamable HTTP',
      hint: '~/.grok/config.toml (or: grok mcp add --transport http singularity ' + mcpUrl + ')',
      code: `[mcp_servers.singularity]\nurl = "${mcpUrl}"`,
    },
  ]);

  const activeSnippet = $derived(snippets.find((s) => s.key === activeSnippetKey) ?? snippets[0]);

  async function copySnippet(key: string, code: string) {
    await navigator.clipboard.writeText(code);
    copiedKey = key;
    setTimeout(() => {
      if (copiedKey === key) copiedKey = '';
    }, 1800);
  }
</script>

<div class="h-full overflow-y-auto px-6 py-6">
  <div class="mx-auto max-w-4xl space-y-8">
    <section>
      <div>
        <h1 class="text-lg font-semibold tracking-tight text-base-content">ACP Providers</h1>
        <p class="mt-0.5 text-[13px] text-base-content/55">
          Auto-detected from PATH and persisted in <code class="font-mono-tabular">config.yaml</code>.
        </p>
      </div>

      <div class="mt-4 space-y-2.5">
        {#each providers as p (p.id)}
          <div class="floating-panel rounded-2xl border border-base-content/10 bg-base-200 p-4">
            {#if editingId === p.id}
              <div class="grid grid-cols-2 gap-3 text-xs">
                <label>
                  <span class="text-base-content/60">Name</span>
                  <input bind:value={editName} class="input input-sm mt-1 w-full rounded-xl border-base-content/12 bg-base-100" />
                </label>
                <label>
                  <span class="text-base-content/60">Default Permission Policy</span>
                  <select bind:value={editPolicy} class="select select-sm mt-1 w-full rounded-xl border-base-content/12 bg-base-100">
                    <option value="read-only">read-only</option>
                    <option value="ask-ui">ask-ui</option>
                    <option value="auto-approve">auto-approve</option>
                  </select>
                </label>
                <label>
                  <span class="text-base-content/60">Command</span>
                  <input bind:value={editCmd} class="input input-sm font-mono-tabular mt-1 w-full rounded-xl border-base-content/12 bg-base-100" />
                </label>
                <label>
                  <span class="text-base-content/60">Args (space-separated)</span>
                  <input bind:value={editArgs} class="input input-sm font-mono-tabular mt-1 w-full rounded-xl border-base-content/12 bg-base-100" />
                </label>
                <label>
                  <span class="text-base-content/60">Default Model</span>
                  {#if p.catalog?.models && p.catalog.models.length > 0}
                    <select bind:value={editModel} class="select select-sm mt-1 w-full rounded-xl border-base-content/12 bg-base-100">
                      <option value="">Provider default ({p.catalog.default_model || 'auto'})</option>
                      {#each p.catalog.models as m}
                        <option value={m.id}>{m.name}</option>
                      {/each}
                    </select>
                  {:else}
                    <input bind:value={editModel} placeholder="auto (click Test to discover models)" class="input input-sm font-mono-tabular mt-1 w-full rounded-xl border-base-content/12 bg-base-100" />
                  {/if}
                </label>
                <label>
                  <span class="text-base-content/60">Default Effort</span>
                  {#if p.catalog?.efforts && p.catalog.efforts.length > 0}
                    <select bind:value={editEffort} class="select select-sm mt-1 w-full rounded-xl border-base-content/12 bg-base-100">
                      <option value="">Provider default ({p.catalog.default_effort || 'auto'})</option>
                      {#each p.catalog.efforts as ef}
                        <option value={ef.id}>{ef.name}</option>
                      {/each}
                    </select>
                  {:else}
                    <input bind:value={editEffort} placeholder="e.g. low, medium, high" class="input input-sm font-mono-tabular mt-1 w-full rounded-xl border-base-content/12 bg-base-100" />
                  {/if}
                </label>
              </div>
              <div class="mt-3 flex gap-2">
                <button type="button" onclick={saveEdit} class="btn btn-primary btn-xs rounded-full px-3.5">Save</button>
                <button type="button" onclick={() => (editingId = null)} class="btn btn-ghost btn-xs rounded-full px-3">Cancel</button>
              </div>
            {:else}
              <div class="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-[14px] font-medium text-base-content">{p.name}</span>
                    <span class="font-mono-tabular text-xs text-base-content/45">{p.id}</span>
                    <span
                      class="rounded-full px-2 py-0.5 text-[11px] font-medium {p.available
                        ? 'bg-success/15 text-success'
                        : 'bg-base-300 text-base-content/50'}"
                    >
                      {p.available ? 'Available' : 'Not on PATH'}
                    </span>
                    <span class="rounded-full border border-base-content/10 bg-base-100/70 px-2 py-0.5 text-[11px] text-base-content/65">
                      {p.default_permission_policy}
                    </span>
                    {#if p.default_model}
                      <span class="font-mono-tabular rounded-full border border-base-content/10 bg-base-100/70 px-2 py-0.5 text-[11px] text-base-content/70">
                        {p.default_model}
                      </span>
                    {/if}
                    {#if p.default_effort}
                      <span class="rounded-full border border-base-content/10 bg-base-100/70 px-2 py-0.5 text-[11px] text-base-content/65">
                        effort: {p.default_effort}
                      </span>
                    {/if}
                  </div>
                  <div class="font-mono-tabular mt-1 text-xs text-base-content/55">
                    {p.command} {(p.args ?? []).join(' ')}
                  </div>
                  {#if testResult[p.id]}
                    <div class="mt-1.5 text-xs {testResult[p.id].ok ? 'text-success' : 'text-error'}">
                      {testResult[p.id].text}
                    </div>
                  {/if}
                </div>

                <div class="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={testing[p.id]}
                    onclick={() => runTest(p.id)}
                    class="btn btn-ghost btn-xs rounded-full border border-base-content/12 px-3 text-xs font-normal"
                  >
                    {testing[p.id] ? 'Testing...' : 'Test'}
                  </button>
                  <button
                    type="button"
                    onclick={() => startEdit(p)}
                    class="btn btn-ghost btn-xs rounded-full border border-base-content/12 px-3 text-xs font-normal"
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    onclick={() => toggleEnabled(p)}
                    class="btn btn-xs rounded-full px-3 text-xs font-medium {p.enabled
                      ? 'btn-primary btn-soft'
                      : 'btn-ghost border border-base-content/12 text-base-content/50'}"
                  >
                    {p.enabled ? 'Enabled' : 'Disabled'}
                  </button>
                </div>
              </div>
            {/if}
          </div>
        {/each}
      </div>
    </section>

    <section>
      <div class="flex flex-wrap items-end justify-between gap-2">
        <div>
          <h2 class="text-[15px] font-semibold tracking-tight text-base-content">Connect a Harness via MCP</h2>
          <p class="mt-0.5 text-[13px] text-base-content/55">
            Select a Harness to copy its Singularity MCP configuration.
          </p>
        </div>
        <span class="font-mono-tabular rounded-full border border-base-content/10 bg-base-200 px-3 py-1 text-[11px] text-base-content/60">
          {mcpUrl}
        </span>
      </div>

      <div class="floating-panel mt-3.5 overflow-hidden rounded-2xl border border-base-content/10 bg-base-200">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-base-content/8 px-3.5 py-2.5">
          <div class="flex flex-wrap items-center gap-1">
            {#each snippets as snip (snip.key)}
              <button
                type="button"
                onclick={() => (activeSnippetKey = snip.key)}
                class="rounded-full px-3 py-1 text-xs font-medium transition-colors duration-150 {activeSnippet.key === snip.key
                  ? 'bg-primary text-primary-content'
                  : 'text-base-content/65 hover:bg-base-300/70 hover:text-base-content'}"
              >
                {snip.label}
              </button>
            {/each}
          </div>

          <button
            type="button"
            onclick={() => copySnippet(activeSnippet.key, activeSnippet.code)}
            class="btn btn-ghost btn-xs rounded-full border border-base-content/12 px-3 text-xs"
          >
            {copiedKey === activeSnippet.key ? 'Copied!' : 'Copy'}
          </button>
        </div>

        <div class="p-4">
          <div class="mb-2.5 flex flex-wrap items-center justify-between gap-2 text-[11.5px]">
            <span class="font-mono-tabular text-base-content/55">{activeSnippet.hint}</span>
            <span class="rounded-full bg-base-300/80 px-2.5 py-0.5 text-[11px] text-base-content/70">
              {activeSnippet.transport}
            </span>
          </div>
          <pre class="font-mono-tabular overflow-x-auto rounded-xl border border-base-content/8 bg-base-100 p-3.5 text-xs leading-relaxed text-base-content/90">{activeSnippet.code}</pre>
        </div>
      </div>
    </section>
  </div>
</div>
