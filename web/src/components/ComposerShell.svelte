<script lang="ts">
  import { tick, type Snippet } from 'svelte';

  export type ComposerVariant = 'floating' | 'nested';

  interface Props {
    value?: string;
    placeholder?: string;
    ariaLabel?: string;
    disabled?: boolean;
    rows?: number;
    variant?: ComposerVariant;
    autofocus?: boolean;
    promptHistory?: readonly string[];
    resetKey?: string;
    onSend?: () => void;
    toolbarLeft?: Snippet;
    toolbarRight?: Snippet;
  }

  let {
    value = $bindable(''),
    placeholder = '',
    ariaLabel = 'Prompt',
    disabled = false,
    rows = 2,
    variant = 'floating',
    autofocus = false,
    promptHistory = [],
    resetKey = '',
    onSend,
    toolbarLeft,
    toolbarRight,
  }: Props = $props();

  let textareaEl = $state<HTMLTextAreaElement | null>(null);
  let historyIndex = $state<number | null>(null);
  let historyDraft = $state('');
  let lastResetKey = '';

  let shellClass = $derived(
    variant === 'nested'
      ? 'floating-composer rounded-[14px] bg-base-200 px-4 pt-3.5 pb-2.5 transition-all focus-within:ring-1 focus-within:ring-primary/55'
      : 'floating-composer rounded-2xl bg-base-200/95 px-4 pt-3.5 pb-2.5 transition-all focus-within:ring-1 focus-within:ring-primary/55',
  );

  let toolbarLeftClass = $derived(
    variant === 'floating'
      ? 'flex min-w-0 flex-1 items-center gap-1.5'
      : 'flex min-w-0 flex-1 flex-wrap items-center gap-1.5',
  );

  function syncComposerSize(): void {
    if (!textareaEl) return;
    const style = getComputedStyle(textareaEl);
    const fontSize = Number.parseFloat(style.fontSize) || 14;
    const lineHeight =
      style.lineHeight === 'normal'
        ? fontSize * 1.625
        : Number.parseFloat(style.lineHeight) || fontSize * 1.625;
    const paddingY =
      (Number.parseFloat(style.paddingTop) || 0) +
      (Number.parseFloat(style.paddingBottom) || 0);
    const borderY =
      (Number.parseFloat(style.borderTopWidth) || 0) +
      (Number.parseFloat(style.borderBottomWidth) || 0);
    const minRows = Math.max(1, rows);
    const maxRows = Math.max(minRows, 8);
    const minHeight = Math.ceil(minRows * lineHeight + paddingY + borderY);
    const maxHeight = Math.ceil(maxRows * lineHeight + paddingY + borderY);

    const prevScrollTop = textareaEl.scrollTop;
    textareaEl.style.height = `${minHeight}px`;
    const nextHeight = Math.min(maxHeight, Math.max(minHeight, textareaEl.scrollHeight));
    textareaEl.style.height = `${nextHeight}px`;
    textareaEl.scrollTop = prevScrollTop;
  }

  $effect(() => {
    void value;
    void rows;
    if (!textareaEl) return;
    syncComposerSize();
  });

  $effect(() => {
    const el = textareaEl;
    if (!el || typeof ResizeObserver === 'undefined') return;
    let lastWidth = el.clientWidth;
    const observer = new ResizeObserver(() => {
      if (el.clientWidth === lastWidth) return;
      lastWidth = el.clientWidth;
      syncComposerSize();
    });
    observer.observe(el);
    return () => observer.disconnect();
  });

  $effect(() => {
    const key = resetKey;
    if (key === lastResetKey) return;
    lastResetKey = key;
    historyIndex = null;
    historyDraft = '';
  });

  $effect(() => {
    if (!autofocus) return;
    queueMicrotask(() => textareaEl?.focus());
  });

  export function focus(): void {
    textareaEl?.focus();
  }

  export function resetAfterSend(): void {
    value = '';
    historyIndex = null;
    historyDraft = '';
  }

  function handleInput(): void {
    historyIndex = null;
  }

  function handleKeydown(e: KeyboardEvent): void {
    if (
      promptHistory.length > 0 &&
      (e.key === 'ArrowUp' || e.key === 'ArrowDown') &&
      !e.shiftKey &&
      !e.altKey &&
      !e.ctrlKey &&
      !e.metaKey &&
      !e.isComposing
    ) {
      const el = e.currentTarget as HTMLTextAreaElement;
      const start = el.selectionStart ?? value.length;
      const end = el.selectionEnd ?? value.length;
      if (start === end) {
        if (e.key === 'ArrowUp' && start === 0) {
          e.preventDefault();
          if (historyIndex === null) {
            historyDraft = value;
            historyIndex = promptHistory.length - 1;
          } else if (historyIndex > 0) {
            historyIndex -= 1;
          }
          value = promptHistory[historyIndex] ?? '';
          void tick().then(() => textareaEl?.setSelectionRange(0, 0));
          return;
        }
        if (e.key === 'ArrowDown' && historyIndex !== null && end === value.length) {
          e.preventDefault();
          if (historyIndex < promptHistory.length - 1) {
            historyIndex += 1;
            value = promptHistory[historyIndex] ?? '';
          } else {
            historyIndex = null;
            value = historyDraft;
          }
          const len = value.length;
          void tick().then(() => textareaEl?.setSelectionRange(len, len));
          return;
        }
      }
    }

    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && !e.isComposing) {
      e.preventDefault();
      onSend?.();
      return;
    }

    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      onSend?.();
    }
  }
</script>

<div class="relative w-full">
  <div class={shellClass} role="group">
    <textarea
      bind:this={textareaEl}
      {rows}
      bind:value
      oninput={handleInput}
      onkeydown={handleKeydown}
      {placeholder}
      {disabled}
      aria-label={ariaLabel}
      class="block w-full resize-none overflow-auto bg-transparent p-0 text-[14px] leading-[1.625] text-base-content placeholder:text-base-content/38 focus:outline-none disabled:opacity-50"
    ></textarea>

    <div class="mt-2 flex min-w-0 items-center justify-between gap-2">
      <div class={toolbarLeftClass}>
        {#if toolbarLeft}
          {@render toolbarLeft()}
        {/if}
      </div>

      <div class="flex min-w-0 shrink items-center justify-end gap-1.5">
        {#if toolbarRight}
          {@render toolbarRight()}
        {/if}
      </div>
    </div>
  </div>
</div>
