<script lang="ts">
  import { Check, Copy, RotateCcw } from '@lucide/svelte';
  import type { PermissionRequest, Run, RunEvent, Session } from '../lib/types';
  import {
    extractFinalResponseMd,
    formatDurationMs,
    runEventsToBlocks,
  } from '../lib/turn-timeline';
  import MarkdownContent from './MarkdownContent.svelte';
  import PermissionCard from './PermissionCard.svelte';
  import TurnTimeline from './TurnTimeline.svelte';

  let {
    session,
    runs,
    events,
    pendingPermissions,
    activeRunId,
    onResolvePermission,
    onRetry,
  }: {
    session: Session;
    runs: Run[];
    events: RunEvent[];
    pendingPermissions: PermissionRequest[];
    activeRunId: string | null;
    onResolvePermission: (id: string, decision: 'approve' | 'deny') => Promise<void>;
    onRetry: (prompt: string) => Promise<void>;
  } = $props();

  let copiedRunId = $state<string | null>(null);
  let retryingRunId = $state<string | null>(null);

  function eventsForRun(runId: string): RunEvent[] {
    return events.filter((e) => e.run_id === runId);
  }

  function permissionsForRun(runId: string): PermissionRequest[] {
    return pendingPermissions.filter((p) => p.run_id === runId);
  }

  function formatTimestamp(iso: string): string {
    const ms = Date.parse(iso);
    if (!Number.isFinite(ms)) return '';
    return new Date(ms).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }

  function formatRunDuration(run: Run): string | null {
    const start = Date.parse(run.started_at);
    const end = run.completed_at ? Date.parse(run.completed_at) : NaN;
    if (!Number.isFinite(start) || !Number.isFinite(end)) return null;
    return formatDurationMs(Math.max(0, end - start));
  }

  async function copyRunResponse(run: Run, text: string): Promise<void> {
    if (!text.trim()) return;
    try {
      await navigator.clipboard.writeText(text);
      copiedRunId = run.id;
      setTimeout(() => {
        if (copiedRunId === run.id) copiedRunId = null;
      }, 1500);
    } catch {
      // Clipboard unavailable
    }
  }

  async function handleRetry(run: Run): Promise<void> {
    if (activeRunId || retryingRunId) return;
    retryingRunId = run.id;
    try {
      await onRetry(run.prompt);
    } finally {
      if (retryingRunId === run.id) retryingRunId = null;
    }
  }

  const runViews = $derived(
    runs.map((run) => {
      const runEvents = eventsForRun(run.id);
      const blocks = runEventsToBlocks(runEvents, run);
      const perms = permissionsForRun(run.id);
      const isTerminal =
        run.status === 'completed' ||
        run.status === 'failed' ||
        run.status === 'cancelled' ||
        run.status === 'interrupted';
      const copyableText = extractFinalResponseMd(blocks, run.output_text);
      const duration = formatRunDuration(run);
      const toolCount = blocks.filter((b) => b.kind === 'tool_call').length;
      return {
        run,
        blocks,
        perms,
        isTerminal,
        copyableText,
        duration,
        toolCount,
      };
    }),
  );
</script>

<div class="flex-1 overflow-y-auto px-4 pt-4 pb-6 sm:px-6">
  <div class="mx-auto max-w-[760px] space-y-8">
    {#each runViews as { run, blocks, perms, isTerminal, copyableText, duration, toolCount } (run.id)}
      <article class="space-y-4">
        <!-- Human/Harness prompt bubble (Singularity style) -->
        <div class="flex flex-col items-end gap-1">
          <div class="human-bubble max-w-[85%] rounded-2xl px-4 py-2.5 text-base-content">
            <MarkdownContent content={run.prompt} />
          </div>
          {#if run.started_at}
            <span class="font-mono-tabular pr-1 text-[11px] text-base-content/40">
              {formatTimestamp(run.started_at)}
            </span>
          {/if}
        </div>

        <!-- Assistant turn -->
        <div class="space-y-1">
          <!-- Clean Singularity-style assistant header -->
          <div class="flex items-center gap-2 text-[12px]">
            <span class="font-semibold text-base-content/90">{session.provider_id}</span>
            {#if session.model}
              <span class="text-base-content/35">·</span>
              <span class="font-mono-tabular text-[11.5px] text-base-content/55">
                {session.model}
              </span>
            {/if}
            {#if run.started_at}
              <span class="text-base-content/35">·</span>
              <span class="font-mono-tabular text-[11px] text-base-content/42">
                {formatTimestamp(run.started_at)}
              </span>
            {/if}
          </div>

          <!-- Interleaved work rail, live status, and unboxed Markdown final response -->
          <TurnTimeline
            {blocks}
            contentMd={run.output_text}
            status={run.status}
            interruptionReason={run.error || run.stop_reason || null}
            checklist={run.id === activeRunId ? session.checklist : null}
            pendingPermissionCount={perms.length}
            startedAt={run.started_at}
            announce={run.id === activeRunId}
            resetKey={run.id}
          >
            {#snippet errorActions()}
              <button
                type="button"
                disabled={Boolean(activeRunId) || retryingRunId === run.id}
                onclick={() => void handleRetry(run)}
                class="btn btn-ghost btn-xs rounded-full gap-1 border border-error/25 px-2.5 text-[11.5px] text-error hover:bg-error/10 disabled:opacity-40"
              >
                <RotateCcw class="h-3 w-3" />
                <span>Retry</span>
              </button>
            {/snippet}

            {#snippet interruptedActions()}
              <button
                type="button"
                disabled={Boolean(activeRunId) || retryingRunId === run.id}
                onclick={() => void handleRetry(run)}
                class="btn btn-ghost btn-xs rounded-full gap-1 border border-base-content/12 px-2.5 text-[11.5px] text-base-content/75 hover:bg-base-content/8 hover:text-base-content disabled:opacity-40"
              >
                <RotateCcw class="h-3 w-3" />
                <span>Retry</span>
              </button>
            {/snippet}
          </TurnTimeline>

          <!-- Inline ask-ui Permission Request cards -->
          {#if perms.length > 0}
            <div class="space-y-2 pt-2">
              {#each perms as pr (pr.id)}
                <PermissionCard request={pr} onResolve={onResolvePermission} />
              {/each}
            </div>
          {/if}

          <!-- Quiet footer under completed/terminal response -->
          {#if isTerminal && (copyableText.trim() || duration || toolCount > 0)}
            <div class="flex items-center justify-between gap-2 pt-1.5 text-[11.5px] text-base-content/45">
              <div class="flex items-center gap-1.5">
                {#if copyableText.trim()}
                  <button
                    type="button"
                    onclick={() => void copyRunResponse(run, copyableText)}
                    class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11.5px] text-base-content/50 transition-colors hover:bg-base-200/80 hover:text-base-content"
                    title="Copy final response"
                  >
                    {#if copiedRunId === run.id}
                      <Check class="h-3 w-3 text-success" />
                      <span class="text-success">Copied</span>
                    {:else}
                      <Copy class="h-3 w-3" />
                      <span>Copy</span>
                    {/if}
                  </button>
                {/if}
              </div>

              <div class="font-mono-tabular flex items-center gap-2 text-[11px] text-base-content/40">
                {#if toolCount > 0}
                  <span>{toolCount} {toolCount === 1 ? 'tool' : 'tools'}</span>
                {/if}
                {#if toolCount > 0 && duration}
                  <span>·</span>
                {/if}
                {#if duration}
                  <span>{duration}</span>
                {/if}
              </div>
            </div>
          {/if}
        </div>
      </article>
    {/each}
  </div>
</div>
