import { countResolvedChecklistItems } from './checklist-strip';
import type { Checklist, MessageBlock, RunStatus, SessionStatus } from './types';

export type WorkingPhase =
  | 'thinking'
  | 'reading'
  | 'searching'
  | 'editing'
  | 'running_command'
  | 'running_tests'
  | 'finishing'
  | 'working'
  | 'waiting_approval'
  | 'error'
  | 'interrupted'
  | 'done'
  | 'idle';

export type WorkingAnimationKind =
  | 'dot_wave'
  | 'breathe_ring'
  | 'scan'
  | 'edit'
  | 'execute'
  | 'steady_warn'
  | 'static';

export type WorkingTone = 'primary' | 'warning' | 'error' | 'success' | 'neutral';

export interface WorkingStatusModel {
  phase: WorkingPhase;
  label: string;
  announcement: string | null;
  animation: WorkingAnimationKind;
  tone: WorkingTone;
  isActive: boolean;
  shimmerLabel: boolean;
  checklistCounter: string | null;
  startedAt: string | null;
}

const READ_TOOLS = new Set([
  'read_file',
  'read',
  'view_file',
  'view_file_outline',
  'view_code_item',
  'open_file',
  'cat',
  'read_resource',
  'get_file',
  'list_dir',
  'list_files',
  'ls',
]);

const EDIT_TOOLS = new Set([
  'edit_file',
  'write_file',
  'edit',
  'write',
  'replace_file_content',
  'multi_replace_file_content',
  'patch',
  'apply_patch',
  'create_file',
  'delete_file',
  'str_replace_editor',
  'notebook_edit',
]);

const COMMAND_TOOLS = new Set([
  'run_command',
  'bash',
  'shell',
  'exec',
  'terminal',
  'execute_command',
  'run_shell',
]);

const SEARCH_TOOLS = new Set([
  'grep',
  'grep_search',
  'search',
  'find',
  'find_by_name',
  'glob',
  'ripgrep',
  'codebase_search',
  'search_files',
  'search_web',
  'web_search',
  'fetch_url',
  'read_url',
]);

const TEST_CMD_RE =
  /\b(vitest|jest|pytest|mocha|rspec|ava|unittest|playwright\s+test|cypress|cargo\s+test|go\s+test|(?:pnpm|npm|yarn|bun)\s+(?:run\s+)?(?:--filter\s+\S+\s+)?test\b)/i;
const TYPECHECK_CMD_RE = /\b(typecheck|tsc|svelte-check|mypy|pyright)\b/i;
const LINT_CMD_RE = /\b(eslint|biome|oxlint|ruff|flake8|clippy|lint)\b/i;
const BUILD_CMD_RE =
  /\b((?:pnpm|npm|yarn|bun)\s+(?:run\s+)?(?:--filter\s+\S+\s+)?build\b|vite\s+build|cargo\s+build|go\s+build|webpack|esbuild|turbo\s+build)/i;

const PHASE_META: Record<
  WorkingPhase,
  {
    animation: WorkingAnimationKind;
    tone: WorkingTone;
    isActive: boolean;
    shimmerLabel: boolean;
    coarseAnnouncement: string | null;
  }
> = {
  thinking: {
    animation: 'dot_wave',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Thinking',
  },
  reading: {
    animation: 'scan',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Reading files',
  },
  searching: {
    animation: 'scan',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Searching codebase',
  },
  editing: {
    animation: 'edit',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Editing files',
  },
  running_command: {
    animation: 'execute',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Running command',
  },
  running_tests: {
    animation: 'execute',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Running tests',
  },
  finishing: {
    animation: 'breathe_ring',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Finishing response',
  },
  working: {
    animation: 'breathe_ring',
    tone: 'primary',
    isActive: true,
    shimmerLabel: true,
    coarseAnnouncement: 'Working',
  },
  waiting_approval: {
    animation: 'steady_warn',
    tone: 'warning',
    isActive: false,
    shimmerLabel: false,
    coarseAnnouncement: 'Waiting for Permission',
  },
  error: {
    animation: 'static',
    tone: 'error',
    isActive: false,
    shimmerLabel: false,
    coarseAnnouncement: 'Failed',
  },
  interrupted: {
    animation: 'static',
    tone: 'neutral',
    isActive: false,
    shimmerLabel: false,
    coarseAnnouncement: 'Stopped',
  },
  done: {
    animation: 'static',
    tone: 'success',
    isActive: false,
    shimmerLabel: false,
    coarseAnnouncement: 'Done',
  },
  idle: {
    animation: 'static',
    tone: 'neutral',
    isActive: false,
    shimmerLabel: false,
    coarseAnnouncement: null,
  },
};

export function buildWorkingStatus(params: {
  phase: WorkingPhase;
  label: string;
  announcement?: string | null;
  checklistCounter?: string | null;
  startedAt?: string | null;
}): WorkingStatusModel {
  const meta = PHASE_META[params.phase];
  return {
    phase: params.phase,
    label: params.label,
    announcement:
      params.announcement !== undefined ? params.announcement : meta.coarseAnnouncement,
    animation: meta.animation,
    tone: meta.tone,
    isActive: meta.isActive,
    shimmerLabel: meta.shimmerLabel,
    checklistCounter: params.checklistCounter ?? null,
    startedAt: params.startedAt ?? null,
  };
}

function normalizeToolName(name: string): string {
  return name.trim().toLowerCase().replace(/[\s-]+/g, '_');
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  return value as Record<string, unknown>;
}

function truncateClean(text: string, maxLen: number): string {
  const clean = text.replace(/\s+/g, ' ').trim();
  if (clean.length <= maxLen) return clean;
  return `${clean.slice(0, Math.max(1, maxLen - 1)).replace(/…+$/, '').trimEnd()}…`;
}

function extractFileBasename(input: unknown): string | null {
  const rec = asRecord(input);
  if (!rec) return null;
  const raw =
    rec.path ??
    rec.file_path ??
    rec.filePath ??
    rec.target_file ??
    rec.targetFile ??
    rec.filename ??
    rec.AbsolutePath ??
    rec.Path;
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim().replace(/[\\/]+$/, '');
  if (!trimmed) return null;
  const parts = trimmed.split(/[\\/]/);
  const base = parts[parts.length - 1]?.trim();
  if (!base) return null;
  return truncateClean(base, 28);
}

function extractRawCommand(input: unknown): string | null {
  let raw: unknown = null;
  if (typeof input === 'string') {
    raw = input;
  } else {
    const rec = asRecord(input);
    if (rec) {
      raw = rec.command ?? rec.cmd ?? rec.CommandLine;
    }
  }
  if (typeof raw !== 'string') return null;
  const firstLine = raw.trim().split(/\r?\n/)[0]?.trim() ?? '';
  return firstLine.length > 0 ? firstLine : null;
}

export function formatChecklistCounter(checklist: Checklist | null | undefined): string | null {
  if (!checklist || checklist.items.length === 0) return null;
  return `${countResolvedChecklistItems(checklist)}/${checklist.items.length}`;
}

export function getActiveChecklistItemTitle(checklist: Checklist | null | undefined): string | null {
  if (!checklist || checklist.items.length === 0) return null;
  const active = checklist.items.find((item) => item.status === 'in_progress');
  if (!active) return null;
  return truncateClean(active.title, 44);
}

export function classifyWorkingPhaseFromTool(
  name: string,
  input?: unknown,
): { phase: WorkingPhase; label: string; announcement: string } {
  const norm = normalizeToolName(name);

  if (READ_TOOLS.has(norm) || norm.includes('read_file') || norm.includes('view_file')) {
    const file = extractFileBasename(input);
    return {
      phase: 'reading',
      label: file ? `Reading ${file}…` : 'Reading files…',
      announcement: 'Reading files',
    };
  }

  if (
    SEARCH_TOOLS.has(norm) ||
    norm.includes('grep') ||
    norm.includes('ripgrep') ||
    norm.includes('glob')
  ) {
    if (norm.includes('web') || norm.includes('url')) {
      return {
        phase: 'searching',
        label: 'Searching web…',
        announcement: 'Searching web',
      };
    }
    return {
      phase: 'searching',
      label: 'Searching codebase…',
      announcement: 'Searching codebase',
    };
  }

  if (
    EDIT_TOOLS.has(norm) ||
    norm.includes('edit_file') ||
    norm.includes('write_file') ||
    norm.includes('patch')
  ) {
    const file = extractFileBasename(input);
    return {
      phase: 'editing',
      label: file ? `Editing ${file}…` : 'Editing files…',
      announcement: 'Editing files',
    };
  }

  if (
    COMMAND_TOOLS.has(norm) ||
    norm.includes('bash') ||
    norm.includes('shell') ||
    norm.includes('run_command')
  ) {
    const cmd = extractRawCommand(input);
    if (cmd) {
      if (TEST_CMD_RE.test(cmd)) {
        return { phase: 'running_tests', label: 'Running tests…', announcement: 'Running tests' };
      }
      if (TYPECHECK_CMD_RE.test(cmd)) {
        return { phase: 'running_tests', label: 'Running typecheck…', announcement: 'Running typecheck' };
      }
      if (LINT_CMD_RE.test(cmd)) {
        return { phase: 'running_tests', label: 'Running linter…', announcement: 'Running linter' };
      }
      if (BUILD_CMD_RE.test(cmd)) {
        return { phase: 'running_command', label: 'Building project…', announcement: 'Building project' };
      }
      if (/^git\s+(status|diff|log|show|branch)\b/i.test(cmd)) {
        return { phase: 'reading', label: 'Inspecting Git status…', announcement: 'Inspecting Git status' };
      }
    }
    return {
      phase: 'running_command',
      label: 'Running command…',
      announcement: 'Running command',
    };
  }

  const cleanName = truncateClean(name.trim() || 'tool', 28);
  return {
    phase: 'running_command',
    label: `Running ${cleanName}…`,
    announcement: 'Running tool',
  };
}

function hasTrailingThought(blocks: readonly MessageBlock[]): boolean {
  for (let i = blocks.length - 1; i >= 0; i -= 1) {
    const block = blocks[i]!;
    if (block.kind === 'thought') return true;
    if (block.kind === 'text' && block.text.trim().length > 0) return false;
    if (block.kind === 'tool_call' || block.kind === 'diff') return false;
  }
  return false;
}

function isFinishingAfterWork(blocks: readonly MessageBlock[], contentMd?: string): boolean {
  let sawWork = false;
  let sawTrailingText = false;
  for (const block of blocks) {
    if (block.kind === 'tool_call' || block.kind === 'diff') {
      sawWork = true;
      sawTrailingText = false;
    } else if (block.kind === 'text' && block.text.trim().length > 0) {
      if (sawWork) sawTrailingText = true;
    }
  }
  if (sawTrailingText) return true;
  const hasAnyTextBlock = blocks.some((b) => b.kind === 'text');
  return sawWork && !hasAnyTextBlock && Boolean(contentMd && contentMd.trim().length > 0);
}

export function deriveRunWorkingStatus(params: {
  blocks: readonly MessageBlock[];
  contentMd?: string;
  status: RunStatus;
  checklist?: Checklist | null;
  pendingPermissionCount?: number;
  startedAt?: string | null;
}): WorkingStatusModel {
  const checklistCounter = formatChecklistCounter(params.checklist);
  const startedAt = params.startedAt ?? null;

  if ((params.pendingPermissionCount ?? 0) > 0 || params.status === 'waiting_permission') {
    return buildWorkingStatus({
      phase: 'waiting_approval',
      label: 'Waiting for Permission',
      checklistCounter,
      startedAt,
    });
  }

  if (params.status === 'failed') {
    return buildWorkingStatus({ phase: 'error', label: 'Failed', checklistCounter });
  }

  if (params.status === 'cancelled' || params.status === 'interrupted') {
    return buildWorkingStatus({ phase: 'interrupted', label: 'Stopped', checklistCounter });
  }

  if (params.status === 'completed') {
    return buildWorkingStatus({ phase: 'done', label: 'Done', checklistCounter });
  }

  const { blocks } = params;
  for (let i = blocks.length - 1; i >= 0; i -= 1) {
    const block = blocks[i]!;
    if (block.kind === 'tool_call' && block.status === 'running') {
      const classified = classifyWorkingPhaseFromTool(block.name, block.input);
      return buildWorkingStatus({
        phase: classified.phase,
        label: classified.label,
        announcement: classified.announcement,
        checklistCounter,
        startedAt,
      });
    }
  }

  const trailingThought = hasTrailingThought(blocks);
  const activeChecklistTitle = getActiveChecklistItemTitle(params.checklist);

  if (activeChecklistTitle) {
    return buildWorkingStatus({
      phase: trailingThought ? 'thinking' : 'working',
      label: activeChecklistTitle,
      announcement: trailingThought ? 'Thinking' : 'Working',
      checklistCounter,
      startedAt,
    });
  }

  if (trailingThought) {
    return buildWorkingStatus({
      phase: 'thinking',
      label: 'Thinking…',
      checklistCounter,
      startedAt,
    });
  }

  if (isFinishingAfterWork(blocks, params.contentMd)) {
    return buildWorkingStatus({
      phase: 'finishing',
      label: 'Finishing up…',
      checklistCounter,
      startedAt,
    });
  }

  return buildWorkingStatus({
    phase: 'working',
    label: 'Working…',
    checklistCounter,
    startedAt,
  });
}

export function sessionStatusToPhase(status: SessionStatus): WorkingPhase {
  switch (status) {
    case 'running':
      return 'working';
    case 'waiting_permission':
      return 'waiting_approval';
    case 'error':
      return 'error';
    default:
      return 'idle';
  }
}

export function formatElapsedTime(
  startedAt: string | null | undefined,
  nowMs: number = Date.now(),
): string | null {
  if (!startedAt) return null;
  const startMs = Date.parse(startedAt);
  if (!Number.isFinite(startMs)) return null;
  const diffSec = Math.floor((nowMs - startMs) / 1000);
  if (diffSec < 1) return null;
  if (diffSec < 60) return `${diffSec}s`;
  const mins = Math.floor(diffSec / 60);
  const secs = diffSec % 60;
  if (mins < 60) {
    return `${mins}m ${String(secs).padStart(2, '0')}s`;
  }
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hours}h ${String(remMins).padStart(2, '0')}m`;
}

function isGenericActiveFallback(status: WorkingStatusModel): boolean {
  return (
    status.isActive &&
    ((status.phase === 'working' && status.label === 'Working…') ||
      (status.phase === 'thinking' && status.label === 'Thinking…'))
  );
}

export interface StatusSmootherOptions {
  minDwellMs?: number;
  announceCooldownMs?: number;
  onChange: (displayed: WorkingStatusModel, announcement: string | null) => void;
}

export interface StatusSmoother {
  push: (next: WorkingStatusModel) => void;
  dispose: () => void;
}

export function createStatusSmoother(options: StatusSmootherOptions): StatusSmoother {
  const minDwellMs = options.minDwellMs ?? 320;
  const announceCooldownMs = options.announceCooldownMs ?? 1600;

  let displayed: WorkingStatusModel | null = null;
  let lastCommittedAt = 0;
  let pending: WorkingStatusModel | null = null;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let lastAnnounced: string | null = null;
  let lastAnnouncedAt = -Infinity;
  let disposed = false;

  function clearTimer(): void {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  }

  function resolveAnnouncement(next: WorkingStatusModel, ts: number): string | null {
    const candidate = next.announcement;
    if (!candidate || candidate === lastAnnounced) {
      return lastAnnounced;
    }
    const urgent =
      next.phase === 'waiting_approval' || next.phase === 'error' || !next.isActive;
    if (urgent || ts - lastAnnouncedAt >= announceCooldownMs) {
      lastAnnounced = candidate;
      lastAnnouncedAt = ts;
    }
    return lastAnnounced;
  }

  function commit(next: WorkingStatusModel, ts: number, updateTimestamp: boolean): void {
    displayed = next;
    if (updateTimestamp) {
      lastCommittedAt = ts;
    }
    const announcement = resolveAnnouncement(next, ts);
    options.onChange(next, announcement);
  }

  function shouldCommitImmediately(
    prev: WorkingStatusModel,
    next: WorkingStatusModel,
  ): boolean {
    if (minDwellMs <= 0) return true;
    if (prev.isActive !== next.isActive) return true;
    if (prev.phase === 'waiting_approval' || next.phase === 'waiting_approval') return true;
    if (isGenericActiveFallback(prev) && !isGenericActiveFallback(next)) return true;
    return false;
  }

  return {
    push(next: WorkingStatusModel): void {
      if (disposed) return;
      const ts = Date.now();

      if (!displayed) {
        clearTimer();
        pending = null;
        commit(next, ts, true);
        return;
      }

      if (displayed.phase === next.phase && displayed.label === next.label) {
        if (pending) {
          pending = next;
          return;
        }
        if (
          displayed.checklistCounter !== next.checklistCounter ||
          displayed.startedAt !== next.startedAt
        ) {
          commit(next, ts, false);
        }
        return;
      }

      const elapsed = ts - lastCommittedAt;
      if (shouldCommitImmediately(displayed, next) || elapsed >= minDwellMs) {
        clearTimer();
        pending = null;
        commit(next, ts, true);
        return;
      }

      pending = next;
      if (timer === null) {
        const remaining = Math.max(1, minDwellMs - elapsed);
        timer = setTimeout(() => {
          timer = null;
          if (disposed || !pending) return;
          const toCommit = pending;
          pending = null;
          commit(toCommit, Date.now(), true);
        }, remaining);
      }
    },

    dispose(): void {
      disposed = true;
      clearTimer();
      pending = null;
    },
  };
}
