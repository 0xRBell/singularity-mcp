<script lang="ts">
  import type { PermissionPolicy } from '../lib/types';

  interface Props {
    value: PermissionPolicy;
    disabled?: boolean;
    onChange?: (next: PermissionPolicy) => void;
  }

  let { value = $bindable<PermissionPolicy>('read-only'), disabled = false, onChange }: Props = $props();

  function select(next: PermissionPolicy) {
    if (disabled || value === next) return;
    value = next;
    onChange?.(next);
  }
</script>

<div
  class="inline-flex shrink-0 items-center rounded-full border border-base-content/8 bg-base-100/70 p-0.5 text-[10.5px]"
  role="group"
  aria-label="Permission Policy"
  title="Read-only denies writes/shell; Ask requests UI approval; Auto approves tool calls automatically"
>
  <button
    type="button"
    {disabled}
    onclick={() => select('read-only')}
    aria-pressed={value === 'read-only'}
    class="rounded-full px-2 py-0.5 font-medium transition-colors disabled:opacity-50 {value === 'read-only'
      ? 'bg-base-300 text-base-content'
      : 'text-base-content/50 hover:text-base-content'}"
  >
    Read-only
  </button>
  <button
    type="button"
    {disabled}
    onclick={() => select('ask-ui')}
    aria-pressed={value === 'ask-ui'}
    class="rounded-full px-2 py-0.5 font-medium transition-colors disabled:opacity-50 {value === 'ask-ui'
      ? 'bg-base-300 text-base-content'
      : 'text-base-content/50 hover:text-base-content'}"
  >
    Ask
  </button>
  <button
    type="button"
    {disabled}
    onclick={() => select('auto-approve')}
    aria-pressed={value === 'auto-approve'}
    class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 font-medium transition-colors disabled:opacity-50 {value === 'auto-approve'
      ? 'bg-warning/20 text-warning'
      : 'text-base-content/50 hover:text-base-content'}"
  >
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      class="h-2.5 w-2.5 shrink-0"
    >
      <path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z" />
    </svg>
    Auto
  </button>
</div>
