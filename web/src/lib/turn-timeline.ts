import type { MessageBlock, Run, RunEvent, RunStatus, ToolCallStatus } from './types';

export type ToolCallBlock = Extract<MessageBlock, { kind: 'tool_call' }>;
export type ThoughtBlock = Extract<MessageBlock, { kind: 'thought' }>;
export type DiffBlock = Extract<MessageBlock, { kind: 'diff' }>;
export type WorkStepStatus = 'running' | 'completed' | 'failed' | 'cancelled';

export interface TurnWorkStep {
  id: string;
  narrationMd?: string;
  toolCalls: ToolCallBlock[];
  thoughts: ThoughtBlock[];
  diffs: DiffBlock[];
  summaryLabel: string;
  status: WorkStepStatus;
  durationMs?: number;
}

export interface TurnTimelineModel {
  workSteps: TurnWorkStep[];
  finalResponseMd: string;
  activeStatusLabel: string | null;
  errorMessage: string | null;
  totalToolCalls: number;
  totalDiffs: number;
}

export const LONG_TURN_FOLD_THRESHOLD = 4;
export const LONG_TURN_VISIBLE_TAIL = 2;

const CHECKLIST_TOOL_NAMES = new Set([
  'todowrite',
  'todo_write',
  'update_plan',
  'update_steps',
]);
const MCP_PREFIX_RE = /^mcp__[^_]+__/;

function isChecklistToolName(raw: string | undefined): boolean {
  if (!raw) return false;
  const norm = raw.trim().toLowerCase().replace(MCP_PREFIX_RE, '').replace(/[\s-]+/g, '_');
  return CHECKLIST_TOOL_NAMES.has(norm);
}

type ToolCategory = 'read' | 'edit' | 'command' | 'search' | 'other';

const READ_TOOLS = new Set([
  'read_file',
  'read',
  'view_file',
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
]);

function normalizeToolName(name: string): string {
  return name.trim().toLowerCase().replace(/[\s-]+/g, '_');
}

function classifyTool(name: string): ToolCategory {
  const norm = normalizeToolName(name);
  if (READ_TOOLS.has(norm)) return 'read';
  if (EDIT_TOOLS.has(norm)) return 'edit';
  if (COMMAND_TOOLS.has(norm)) return 'command';
  if (SEARCH_TOOLS.has(norm)) return 'search';
  if (norm.includes('read_file') || norm.includes('view_file')) return 'read';
  if (norm.includes('edit_file') || norm.includes('write_file') || norm.includes('patch')) {
    return 'edit';
  }
  if (norm.includes('bash') || norm.includes('shell') || norm.includes('run_command')) {
    return 'command';
  }
  if (norm.includes('grep') || norm.includes('ripgrep') || norm.includes('glob')) {
    return 'search';
  }
  return 'other';
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  return value as Record<string, unknown>;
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
  return base && base.length > 0 ? base : null;
}

function extractCommandPreview(input: unknown): string | null {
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
  if (!firstLine) return null;
  return firstLine.length > 36 ? `${firstLine.slice(0, 35)}…` : firstLine;
}

function mapAcpToolStatus(raw: unknown): ToolCallStatus {
  if (typeof raw !== 'string') return 'running';
  switch (raw.trim().toLowerCase()) {
    case 'completed':
    case 'complete':
    case 'done':
      return 'completed';
    case 'failed':
    case 'error':
      return 'failed';
    case 'denied':
      return 'denied';
    case 'cancelled':
    case 'canceled':
      return 'cancelled';
    default:
      return 'running';
  }
}

function buildSimpleUnifiedDiff(path: string, oldText: string | undefined, newText: string | undefined): string {
  const lines: string[] = [`--- a/${path}`, `+++ b/${path}`];
  if (oldText) {
    for (const line of oldText.split('\n')) {
      lines.push(`-${line}`);
    }
  }
  if (newText) {
    for (const line of newText.split('\n')) {
      lines.push(`+${line}`);
    }
  }
  return lines.join('\n');
}

function extractContentOutputsAndDiffs(content: unknown): {
  outputText: string | null;
  diffs: DiffBlock[];
} {
  if (!Array.isArray(content)) return { outputText: null, diffs: [] };
  const textParts: string[] = [];
  const diffs: DiffBlock[] = [];

  for (const item of content) {
    const rec = asRecord(item);
    if (!rec) continue;

    // ACP ToolCallContent: { type: 'diff', path, oldText?, newText } or nested { diff: { ... } }
    const diffObj = rec.type === 'diff' ? rec : asRecord(rec.diff);
    if (diffObj && typeof diffObj.path === 'string') {
      const unified =
        typeof diffObj.unifiedDiff === 'string'
          ? diffObj.unifiedDiff
          : buildSimpleUnifiedDiff(
              diffObj.path,
              typeof diffObj.oldText === 'string' ? diffObj.oldText : undefined,
              typeof diffObj.newText === 'string' ? diffObj.newText : undefined,
            );
      diffs.push({ kind: 'diff', path: diffObj.path, unifiedDiff: unified });
      continue;
    }

    // ACP ToolCallContent: { type: 'content', content: { type: 'text', text } }
    const inner = asRecord(rec.content);
    if (inner && typeof inner.text === 'string' && inner.text.trim().length > 0) {
      textParts.push(inner.text);
      continue;
    }
    if (typeof rec.text === 'string' && rec.text.trim().length > 0) {
      textParts.push(rec.text);
    }
  }

  return {
    outputText: textParts.length > 0 ? textParts.join('\n') : null,
    diffs,
  };
}

function formatRawOutput(raw: unknown): string | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw === 'string') return raw.trim().length > 0 ? raw : undefined;
  try {
    const s = JSON.stringify(raw, null, 2);
    return s && s !== '{}' && s !== 'null' ? s : undefined;
  } catch {
    return undefined;
  }
}

function isRunActive(status: RunStatus): boolean {
  return status === 'running' || status === 'waiting_permission';
}

/**
 * Projects chronologically ordered RunEvents for a single Run into Singularity-compatible
 * interleaved MessageBlock[]. Suppresses recognized checklist tool calls and guarantees
 * zero orphaned 'running' blocks once a Run is terminal.
 */
export function runEventsToBlocks(events: readonly RunEvent[], run: Run): MessageBlock[] {
  const blocks: MessageBlock[] = [];
  const toolByCallId = new Map<string, { block: ToolCallBlock; startedAtMs: number }>();
  const suppressedCallIds = new Set<string>();
  const seenDiffKeys = new Set<string>();

  for (const ev of events) {
    let payload: Record<string, unknown> | null = null;
    try {
      payload = asRecord(JSON.parse(ev.payload_json));
    } catch {
      payload = null;
    }

    switch (ev.kind) {
      case 'text_chunk': {
        const text = typeof payload?.text === 'string' ? payload.text : '';
        if (!text) break;
        const last = blocks[blocks.length - 1];
        if (last && last.kind === 'text') {
          last.text += text;
        } else {
          blocks.push({ kind: 'text', text });
        }
        break;
      }

      case 'thought_chunk': {
        const text = typeof payload?.text === 'string' ? payload.text : '';
        if (!text) break;
        const last = blocks[blocks.length - 1];
        if (last && last.kind === 'thought') {
          last.text += text;
        } else {
          blocks.push({ kind: 'thought', text });
        }
        break;
      }

      case 'tool_call': {
        if (!payload) break;
        const callId = String(payload.toolCallId ?? `tc-${ev.id}`);
        const rawName = typeof payload.name === 'string' ? payload.name : undefined;
        const rawTitle = typeof payload.title === 'string' ? payload.title : undefined;
        if (isChecklistToolName(rawName) || isChecklistToolName(rawTitle)) {
          suppressedCallIds.add(callId);
          break;
        }
        const displayName = rawName?.trim() || rawTitle?.trim() || 'tool';
        const status = mapAcpToolStatus(payload.status);
        const { outputText, diffs } = extractContentOutputsAndDiffs(payload.content);
        const output = outputText ?? formatRawOutput(payload.rawOutput);
        const startedAtMs = Date.parse(ev.created_at);

        const existing = toolByCallId.get(callId);
        if (existing) {
          existing.block.name = displayName;
          if (rawTitle) existing.block.title = rawTitle;
          if (payload.rawInput !== undefined) existing.block.input = payload.rawInput;
          if (output !== undefined) existing.block.output = output;
          existing.block.status = status;
        } else {
          const block: ToolCallBlock = {
            kind: 'tool_call',
            callId,
            name: displayName,
            ...(rawTitle ? { title: rawTitle } : {}),
            ...(payload.rawInput !== undefined ? { input: payload.rawInput } : {}),
            ...(output !== undefined ? { output } : {}),
            status,
          };
          toolByCallId.set(callId, {
            block,
            startedAtMs: Number.isFinite(startedAtMs) ? startedAtMs : Date.now(),
          });
          blocks.push(block);
        }

        for (const diff of diffs) {
          const dKey = `${callId}:${diff.path}:${diff.unifiedDiff.length}`;
          if (!seenDiffKeys.has(dKey)) {
            seenDiffKeys.add(dKey);
            blocks.push(diff);
          }
        }
        break;
      }

      case 'tool_update': {
        if (!payload) break;
        const callId = String(payload.toolCallId ?? '');
        if (!callId || suppressedCallIds.has(callId)) break;

        const rawName = typeof payload.name === 'string' ? payload.name : undefined;
        const rawTitle = typeof payload.title === 'string' ? payload.title : undefined;
        if (isChecklistToolName(rawName) || isChecklistToolName(rawTitle)) {
          suppressedCallIds.add(callId);
          break;
        }

        let entry = toolByCallId.get(callId);
        if (!entry) {
          const block: ToolCallBlock = {
            kind: 'tool_call',
            callId,
            name: rawName?.trim() || rawTitle?.trim() || 'tool',
            ...(rawTitle ? { title: rawTitle } : {}),
            status: 'running',
          };
          const ts = Date.parse(ev.created_at);
          entry = { block, startedAtMs: Number.isFinite(ts) ? ts : Date.now() };
          toolByCallId.set(callId, entry);
          blocks.push(block);
        }

        if (rawName?.trim()) entry.block.name = rawName.trim();
        if (rawTitle?.trim()) entry.block.title = rawTitle.trim();
        if (payload.rawInput !== undefined && payload.rawInput !== null) {
          entry.block.input = payload.rawInput;
        }

        const { outputText, diffs } = extractContentOutputsAndDiffs(payload.content);
        const rawOut = formatRawOutput(payload.rawOutput);
        if (outputText !== null) {
          entry.block.output = outputText;
        } else if (rawOut !== undefined) {
          entry.block.output = rawOut;
        }

        if (payload.status !== undefined && payload.status !== null) {
          const nextStatus = mapAcpToolStatus(payload.status);
          entry.block.status = nextStatus;
          if (nextStatus !== 'running' && entry.block.durationMs === undefined) {
            const endMs = Date.parse(ev.created_at);
            if (Number.isFinite(endMs) && endMs >= entry.startedAtMs) {
              entry.block.durationMs = endMs - entry.startedAtMs;
            }
          }
        }

        for (const diff of diffs) {
          const dKey = `${callId}:${diff.path}:${diff.unifiedDiff.length}`;
          if (!seenDiffKeys.has(dKey)) {
            seenDiffKeys.add(dKey);
            blocks.push(diff);
          }
        }
        break;
      }

      case 'error': {
        const msg =
          typeof payload?.message === 'string'
            ? payload.message
            : typeof payload?.error === 'string'
              ? payload.error
              : ev.payload_json;
        if (msg) {
          blocks.push({ kind: 'error', message: msg });
        }
        break;
      }

      default:
        // plan, permission_requested, permission_resolved, status_changed are handled elsewhere
        break;
    }
  }

  // Finalize any stray running tool calls when the Run itself is terminal
  if (!isRunActive(run.status)) {
    const terminalStatus: ToolCallStatus =
      run.status === 'failed'
        ? 'failed'
        : run.status === 'cancelled' || run.status === 'interrupted'
          ? 'cancelled'
          : 'completed';
    for (const block of blocks) {
      if (block.kind === 'tool_call' && block.status === 'running') {
        block.status = terminalStatus;
      }
    }
  }

  if (run.error && !blocks.some((b) => b.kind === 'error')) {
    blocks.push({ kind: 'error', message: run.error });
  }

  return blocks;
}

export function formatDurationMs(durationMs: number): string {
  if (durationMs < 1000) {
    return `${Math.max(0, Math.round(durationMs))}ms`;
  }
  return `${(durationMs / 1000).toFixed(1)}s`;
}

export function buildStepSummaryLabel(
  toolCalls: readonly ToolCallBlock[],
  thoughts: readonly ThoughtBlock[],
  diffs: readonly DiffBlock[],
): string {
  const reads: ToolCallBlock[] = [];
  const edits: ToolCallBlock[] = [];
  const commands: ToolCallBlock[] = [];
  const searches: ToolCallBlock[] = [];
  const others: ToolCallBlock[] = [];

  for (const tc of toolCalls) {
    const cat = classifyTool(tc.name);
    if (cat === 'read') reads.push(tc);
    else if (cat === 'edit') edits.push(tc);
    else if (cat === 'command') commands.push(tc);
    else if (cat === 'search') searches.push(tc);
    else others.push(tc);
  }

  const parts: string[] = [];

  if (reads.length === 1) {
    const file = extractFileBasename(reads[0]!.input);
    parts.push(file ? `Read ${file}` : 'Read 1 file');
  } else if (reads.length > 1) {
    parts.push(`Read ${reads.length} files`);
  }

  if (searches.length === 1) {
    parts.push('Searched codebase');
  } else if (searches.length > 1) {
    parts.push(`Searched codebase (${searches.length})`);
  }

  if (edits.length === 1) {
    const file = extractFileBasename(edits[0]!.input);
    parts.push(file ? `Edited ${file}` : 'Edited 1 file');
  } else if (edits.length > 1) {
    parts.push(`Edited ${edits.length} files`);
  }

  if (commands.length === 1) {
    const cmd = extractCommandPreview(commands[0]!.input);
    parts.push(cmd ? `Ran ${cmd}` : 'Ran command');
  } else if (commands.length > 1) {
    parts.push(`Ran ${commands.length} commands`);
  }

  if (others.length > 0) {
    if (others.length === 1 && others[0]!.title && others[0]!.title !== others[0]!.name) {
      parts.push(others[0]!.title);
    } else {
      parts.push(`${others.length} tool ${others.length === 1 ? 'call' : 'calls'}`);
    }
  }

  if (diffs.length > 0) {
    parts.push(`${diffs.length} ${diffs.length === 1 ? 'file diff' : 'file diffs'}`);
  }

  if (parts.length === 0 && thoughts.length > 0) {
    return 'Thought';
  }

  return parts.join(' · ') || 'Step';
}

function computeStepStatus(
  toolCalls: readonly ToolCallBlock[],
  thoughts: readonly ThoughtBlock[],
  runStatus: RunStatus,
  isLastStepWithNoTrailingText: boolean,
): WorkStepStatus {
  const active = isRunActive(runStatus);
  const hasRunning = toolCalls.some((tc) => tc.status === 'running');
  if (hasRunning) {
    if (active) return 'running';
    if (runStatus === 'cancelled' || runStatus === 'interrupted') return 'cancelled';
    if (runStatus === 'failed') return 'failed';
    return 'completed';
  }
  if (toolCalls.some((tc) => tc.status === 'failed' || tc.status === 'denied')) {
    return 'failed';
  }
  if (toolCalls.some((tc) => tc.status === 'cancelled')) {
    return 'cancelled';
  }
  if (active && isLastStepWithNoTrailingText && toolCalls.length === 0 && thoughts.length > 0) {
    return 'running';
  }
  return 'completed';
}

function sumStepDurationMs(toolCalls: readonly ToolCallBlock[]): number | undefined {
  let total = 0;
  let hasAny = false;
  for (const tc of toolCalls) {
    if (typeof tc.durationMs === 'number' && Number.isFinite(tc.durationMs)) {
      total += tc.durationMs;
      hasAny = true;
    }
  }
  return hasAny ? total : undefined;
}

function deriveActiveStatusLabel(
  blocks: readonly MessageBlock[],
  runStatus: RunStatus,
): string | null {
  if (!isRunActive(runStatus)) return null;
  if (runStatus === 'waiting_permission') return 'Waiting for Permission';

  for (let i = blocks.length - 1; i >= 0; i -= 1) {
    const block = blocks[i]!;
    if (block.kind === 'tool_call' && block.status === 'running') {
      const cat = classifyTool(block.name);
      if (cat === 'read') {
        const file = extractFileBasename(block.input);
        return file ? `Reading ${file}…` : 'Reading files…';
      }
      if (cat === 'edit') {
        const file = extractFileBasename(block.input);
        return file ? `Editing ${file}…` : 'Editing files…';
      }
      if (cat === 'command') {
        const cmd = extractCommandPreview(block.input);
        return cmd ? `Running ${cmd.replace(/…+$/, '')}…` : 'Running command…';
      }
      if (cat === 'search') {
        return 'Searching codebase…';
      }
      return `Running ${block.name}…`;
    }
  }

  for (let i = blocks.length - 1; i >= 0; i -= 1) {
    const block = blocks[i]!;
    if (block.kind === 'thought') {
      return 'Thinking…';
    }
    if (block.kind === 'text' && block.text.trim().length > 0) {
      break;
    }
    if (block.kind === 'tool_call' || block.kind === 'diff') {
      break;
    }
  }

  return 'Working…';
}

function isStepWorkBlock(block: MessageBlock): block is ToolCallBlock | ThoughtBlock | DiffBlock {
  return block.kind === 'tool_call' || block.kind === 'thought' || block.kind === 'diff';
}

export function extractFinalResponseMd(
  blocks: readonly MessageBlock[],
  fallbackContentMd: string,
): string {
  let lastWorkIdx = -1;
  for (let i = 0; i < blocks.length; i += 1) {
    if (isStepWorkBlock(blocks[i]!)) {
      lastWorkIdx = i;
    }
  }
  if (lastWorkIdx === -1) {
    const text = blocks
      .filter((b): b is Extract<MessageBlock, { kind: 'text' }> => b.kind === 'text')
      .map((b) => b.text)
      .join('\n\n')
      .trim();
    return text || fallbackContentMd;
  }
  const trailing = blocks
    .slice(lastWorkIdx + 1)
    .filter((b): b is Extract<MessageBlock, { kind: 'text' }> => b.kind === 'text')
    .map((b) => b.text)
    .join('\n\n')
    .trim();
  return trailing || fallbackContentMd;
}

export function buildTurnTimeline(params: {
  blocks: readonly MessageBlock[];
  contentMd: string;
  status: RunStatus;
}): TurnTimelineModel {
  const { blocks, contentMd, status } = params;

  let errorMessage: string | null = null;
  let hasWorkBlock = false;
  let hasTextBlock = false;

  for (const block of blocks) {
    if (block.kind === 'error') {
      errorMessage = block.message;
    } else if (block.kind === 'text') {
      hasTextBlock = true;
    } else if (isStepWorkBlock(block)) {
      hasWorkBlock = true;
    }
  }

  const activeStatusLabel = deriveActiveStatusLabel(blocks, status);

  // Case 1: Text-only turn (no tool calls, thoughts, or diffs) -> zero work rail chrome
  if (!hasWorkBlock) {
    const textFromBlocks = hasTextBlock
      ? blocks
          .filter((b): b is Extract<MessageBlock, { kind: 'text' }> => b.kind === 'text')
          .map((b) => b.text)
          .join('\n\n')
      : '';
    return {
      workSteps: [],
      finalResponseMd: textFromBlocks.length > 0 ? textFromBlocks : contentMd,
      activeStatusLabel,
      errorMessage,
      totalToolCalls: 0,
      totalDiffs: 0,
    };
  }

  // Case 2: Legacy fallback mode (work blocks present, zero 'text' blocks)
  if (!hasTextBlock) {
    const toolCalls: ToolCallBlock[] = [];
    const thoughts: ThoughtBlock[] = [];
    const diffs: DiffBlock[] = [];
    for (const block of blocks) {
      if (block.kind === 'tool_call') toolCalls.push(block);
      else if (block.kind === 'thought') thoughts.push(block);
      else if (block.kind === 'diff') diffs.push(block);
    }
    const durationMs = sumStepDurationMs(toolCalls);
    const step: TurnWorkStep = {
      id: 'step-0',
      toolCalls,
      thoughts,
      diffs,
      summaryLabel: buildStepSummaryLabel(toolCalls, thoughts, diffs),
      status: computeStepStatus(
        toolCalls,
        thoughts,
        status,
        contentMd.trim().length === 0,
      ),
      ...(durationMs !== undefined ? { durationMs } : {}),
    };
    return {
      workSteps: [step],
      finalResponseMd: contentMd,
      activeStatusLabel,
      errorMessage,
      totalToolCalls: toolCalls.length,
      totalDiffs: diffs.length,
    };
  }

  // Case 3: Interleaved chronological mode
  interface RawStep {
    narrationMd?: string;
    toolCalls: ToolCallBlock[];
    thoughts: ThoughtBlock[];
    diffs: DiffBlock[];
  }

  const rawSteps: RawStep[] = [];
  let pendingNarration: string[] = [];
  let currentStep: RawStep | null = null;

  for (const block of blocks) {
    if (block.kind === 'text') {
      if (currentStep) {
        rawSteps.push(currentStep);
        currentStep = null;
      }
      pendingNarration.push(block.text);
    } else if (isStepWorkBlock(block)) {
      if (!currentStep) {
        const narration = pendingNarration.join('\n\n').trim();
        pendingNarration = [];
        currentStep = {
          ...(narration.length > 0 ? { narrationMd: narration } : {}),
          toolCalls: [],
          thoughts: [],
          diffs: [],
        };
      }
      if (block.kind === 'tool_call') currentStep.toolCalls.push(block);
      else if (block.kind === 'thought') currentStep.thoughts.push(block);
      else if (block.kind === 'diff') currentStep.diffs.push(block);
    }
  }

  if (currentStep) {
    rawSteps.push(currentStep);
  }

  const finalResponseMd = pendingNarration.join('\n\n').trim();

  let totalToolCalls = 0;
  let totalDiffs = 0;

  const workSteps: TurnWorkStep[] = rawSteps.map((raw, idx) => {
    totalToolCalls += raw.toolCalls.length;
    totalDiffs += raw.diffs.length;
    const isLast = idx === rawSteps.length - 1;
    const durationMs = sumStepDurationMs(raw.toolCalls);
    return {
      id: `step-${idx}`,
      ...(raw.narrationMd ? { narrationMd: raw.narrationMd } : {}),
      toolCalls: raw.toolCalls,
      thoughts: raw.thoughts,
      diffs: raw.diffs,
      summaryLabel: buildStepSummaryLabel(raw.toolCalls, raw.thoughts, raw.diffs),
      status: computeStepStatus(
        raw.toolCalls,
        raw.thoughts,
        status,
        isLast && finalResponseMd.length === 0,
      ),
      ...(durationMs !== undefined ? { durationMs } : {}),
    };
  });

  return {
    workSteps,
    finalResponseMd,
    activeStatusLabel,
    errorMessage,
    totalToolCalls,
    totalDiffs,
  };
}

export function computeVisibleWorkSteps(params: {
  workSteps: readonly TurnWorkStep[];
  status: RunStatus;
  compact: boolean;
  showAllSteps: boolean;
  compactExpanded: boolean;
}): {
  compactCollapsed: boolean;
  foldedCount: number;
  visibleSteps: readonly TurnWorkStep[];
} {
  const { workSteps, status, compact, showAllSteps, compactExpanded } = params;
  const active = isRunActive(status);

  if (compact && !active && workSteps.length > 0 && !compactExpanded) {
    return { compactCollapsed: true, foldedCount: 0, visibleSteps: [] };
  }

  if (!compact && !active && workSteps.length > LONG_TURN_FOLD_THRESHOLD && !showAllSteps) {
    const foldedCount = workSteps.length - LONG_TURN_VISIBLE_TAIL;
    return {
      compactCollapsed: false,
      foldedCount,
      visibleSteps: workSteps.slice(foldedCount),
    };
  }

  return {
    compactCollapsed: false,
    foldedCount: 0,
    visibleSteps: workSteps,
  };
}
