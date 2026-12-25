import type { components } from '@/api/schema';

export type SessionEvent = components['schemas']['SessionEvent'];
export type QueuedMessage = components['schemas']['QueuedMessage'];

export type ToolKind =
  | 'read'
  | 'edit'
  | 'delete'
  | 'move'
  | 'search'
  | 'execute'
  | 'think'
  | 'fetch'
  | 'other';
export type ToolStatus = 'pending' | 'in_progress' | 'completed' | 'failed';

export type ToolContent =
  | { type: 'content'; content: { type: string; text?: string } }
  | { type: 'diff'; path: string; oldText?: string | null; newText: string }
  | { type: 'terminal'; terminalId: string };

export interface ToolLocation {
  path: string;
  line?: number | null;
}

export interface VisualItem {
  kind: 'visual';
  seq: number;
  title: string;
  html: string;
  height?: number;
}

export interface McpAppAction {
  name: string;
  label?: string;
  description?: string;
  readOnly?: boolean;
}

export interface McpAppPayload {
  title: string;
  html: string;
  server?: string;
  toolCallId?: string;
  resourceUri?: string;
  actions?: McpAppAction[];
  height?: number;
}

export interface McpAppItem extends McpAppPayload {
  kind: 'mcp_app';
  seq: number;
}

/** Tool fields a slim page cuts to a preview. */
const TRUNCATABLE = ['rawInput', 'rawOutput', 'content'] as const;
export type TruncatedField = (typeof TRUNCATABLE)[number];

/** Where the whole of something a slim page cut is stored. A rewind reuses
 * sequence numbers, so the time is needed to tell the events apart. */
export interface EventRef {
  seq: number;
  at: string;
}

export interface PromptImage {
  mimeType: string;
  /** Base64; empty when `ref` says where to load the image from. */
  data: string;
  ref?: EventRef & { index: number };
}

export interface ToolCall {
  kind: 'tool';
  id: string;
  seq: number;
  title: string;
  toolKind: ToolKind;
  status: ToolStatus;
  content: ToolContent[];
  locations: ToolLocation[];
  rawInput?: unknown;
  rawOutput?: unknown;
  /** Fields that hold only a preview, and the event with their whole value. */
  truncated?: Partial<Record<TruncatedField, EventRef>>;
  mcpApp?: McpAppPayload;
}

export interface PermissionOption {
  optionId: string;
  name: string;
  kind?: string;
}

export interface PlanEntry {
  content: string;
  priority?: string;
  status: string;
}

export interface PlanItem {
  kind: 'plan';
  seq: number;
  entries: PlanEntry[];
}

export interface SubthreadItem {
  kind: 'subthread';
  parentKind?: 'claude_subagent';
  seq: number;
  sessionId: string;
  agentId: string;
  title: string;
  harness: string;
  model?: string;
  cwd?: string;
  branch?: string;
  status: 'running' | 'completed' | 'failed' | 'idle';
  summary?: string;
}

export type ChatItem =
  | {
      kind: 'user';
      seq: number;
      text: string;
      user?: string;
      images?: PromptImage[];
      chunked: boolean;
    }
  | { kind: 'agent'; seq: number; text: string }
  | { kind: 'thought'; seq: number; text: string }
  | ToolCall
  | PlanItem
  | SubthreadItem
  | VisualItem
  | McpAppItem
  | {
      kind: 'permission';
      seq: number;
      requestId: string;
      title: string;
      options: PermissionOption[];
      resolved?: { optionId: string; by: string };
    }
  | CompactionItem
  | RetryItem
  | PauseItem
  | { kind: 'turn_end'; seq: number; stopReason: string }
  | { kind: 'notice' | 'error'; seq: number; message: string };

export type PauseStatus = 'paused' | 'resumed' | 'cancelled';

/** A pause while a turn waits for host CPU or memory to recover. */
export interface PauseItem {
  kind: 'pause';
  seq: number;
  status: PauseStatus;
  reason?: string;
  pausedAt?: string;
}

export type RetryStatus =
  'waiting' | 'retrying' | 'succeeded' | 'failed' | 'cancelled';

/** An automatic retry attempt after a server restart or transient interruption. */
export interface RetryItem {
  kind: 'retry';
  seq: number;
  attempt: number;
  maxAttempts: number;
  status: RetryStatus;
  reason?: string;
  backoffMs?: number;
  retryAt?: string;
}

/** A context compaction: the harness summarized the conversation to free
 * context, on request (/compact) or on its own (auto). */
export interface CompactionItem {
  kind: 'compaction';
  seq: number;
  status: 'in_progress' | 'completed' | 'failed';
  trigger?: 'manual' | 'auto';
  preTokens?: number;
  postTokens?: number;
  error?: string;
}

export interface ContextUsage {
  used: number;
  size: number;
}

/** A slash command the session's harness advertises. */
export interface HarnessCommand {
  name: string;
  description: string;
  hint?: string;
}

/** The slash commands the harness last advertised, and which harness. */
export interface HarnessCommands {
  harness?: string;
  list: HarnessCommand[];
}

export interface ChatState {
  items: ChatItem[];
  usage: ContextUsage | null;
  commands: HarnessCommands | null;
  lastSeq: number;
  /** When the current turn began (server time of its prompt); null between
   * turns or when the prompt is not loaded. */
  turnStartedAt: string | null;
}

export const initialChatState: ChatState = {
  items: [],
  usage: null,
  commands: null,
  lastSeq: 0,
  turnStartedAt: null,
};

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj =>
  !!v && typeof v === 'object' && !Array.isArray(v);
const str = (v: unknown, d = ''): string => (typeof v === 'string' ? v : d);

function chunkText(u: Obj): string {
  const c = u.content;
  return isObj(c) && typeof c.text === 'string' ? c.text : '';
}

function appendChunk(
  items: ChatItem[],
  kind: 'agent' | 'thought' | 'user',
  seq: number,
  text: string,
): ChatItem[] {
  let targetIdx = items.length - 1;
  // A plan update interleaved mid-stream shouldn't split consecutive agent/thought chunks.
  if (kind !== 'user' && targetIdx >= 0 && items[targetIdx].kind === 'plan') {
    targetIdx--;
  }
  const target = targetIdx >= 0 ? items[targetIdx] : undefined;
  if (
    target &&
    target.kind === kind &&
    (target.kind !== 'user' || target.chunked)
  ) {
    const next = items.slice();
    next[targetIdx] = { ...target, text: target.text + text };
    return next;
  }
  if (kind === 'user')
    return [...items, { kind, seq, text, chunked: true } as ChatItem];
  return [...items, { kind, seq, text }];
}

/** Updates the current turn's plan item in place, or appends a new one for this
 * turn. Past turns' plans stay anchored where they occurred. */
function upsertPlan(
  items: ChatItem[],
  seq: number,
  entries: PlanEntry[],
): ChatItem[] {
  let existing = -1;
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (it.kind === 'user' || it.kind === 'turn_end') break;
    if (it.kind === 'plan') {
      existing = i;
      break;
    }
  }
  if (existing >= 0) {
    if (entries.length === 0) {
      return [...items.slice(0, existing), ...items.slice(existing + 1)];
    }
    const prev = items[existing] as PlanItem;
    const next = items.slice();
    next[existing] = { ...prev, entries };
    return next;
  }
  if (entries.length === 0) return items;
  return [...items, { kind: 'plan', seq, entries }];
}

function parseMcpAppActions(raw: unknown): McpAppAction[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const out: McpAppAction[] = [];
  for (const item of raw) {
    if (!isObj(item)) continue;
    const name = str(item.name).trim();
    if (!name) continue;
    const label = str(item.label).trim();
    const description = str(item.description).trim();
    const readOnly = Boolean(item.readOnly ?? item.read_only);
    out.push({
      name,
      ...(label ? { label } : {}),
      ...(description ? { description } : {}),
      ...(readOnly ? { readOnly } : {}),
    });
  }
  return out.length > 0 ? out : undefined;
}

function parseMcpAppPayload(
  d: Obj,
  fallbackTitle?: string,
  fallbackToolCallId?: string,
): McpAppPayload | undefined {
  const html = str(d.html) || str(d.text);
  if (!html.trim()) return undefined;
  const title = str(d.title).trim() || fallbackTitle?.trim() || 'MCP App';
  const server = str(d.server).trim();
  const toolCallId =
    str(d.toolCallId).trim() ||
    str(d.tool_call_id).trim() ||
    fallbackToolCallId?.trim() ||
    '';
  const resourceUri =
    str(d.resourceUri).trim() ||
    str(d.resource_uri).trim() ||
    str(d.uri).trim();
  const actions = parseMcpAppActions(d.actions);
  const height =
    typeof d.height === 'number' && Number.isFinite(d.height) && d.height > 0
      ? d.height
      : undefined;
  return {
    title,
    html,
    ...(server ? { server } : {}),
    ...(toolCallId ? { toolCallId } : {}),
    ...(resourceUri ? { resourceUri } : {}),
    ...(actions ? { actions } : {}),
    ...(height ? { height } : {}),
  };
}

function extractMcpAppFromObj(
  obj: Obj,
  fallbackTitle?: string,
  fallbackToolCallId?: string,
): McpAppPayload | undefined {
  // Convention 1: _meta.ui ({ html, title?, resourceUri?, server?, actions?, resource?: { text/html, uri } })
  if (isObj(obj._meta) && isObj(obj._meta.ui)) {
    const ui = obj._meta.ui;
    const direct = parseMcpAppPayload(ui, fallbackTitle, fallbackToolCallId);
    if (direct) return direct;
    if (isObj(ui.resource)) {
      const merged: Obj = { ...ui, ...ui.resource };
      const nested = parseMcpAppPayload(
        merged,
        fallbackTitle,
        fallbackToolCallId,
      );
      if (nested) return nested;
    }
  }

  // Convention 2: ui_resource or uiResource object
  const uiRes = isObj(obj.ui_resource)
    ? obj.ui_resource
    : isObj(obj.uiResource)
      ? obj.uiResource
      : null;
  if (uiRes) {
    const parsed = parseMcpAppPayload(uiRes, fallbackTitle, fallbackToolCallId);
    if (parsed) return parsed;
  }

  // Convention 3: content array containing ui:// or text/html embedded resource
  if (Array.isArray(obj.content)) {
    for (const entry of obj.content) {
      if (!isObj(entry)) continue;
      const inner = isObj(entry.content) ? entry.content : entry;
      const res = isObj(inner.resource)
        ? inner.resource
        : inner.type === 'resource'
          ? inner
          : null;
      if (res) {
        const uri = str(res.uri);
        const mime = str(res.mimeType).toLowerCase();
        if (uri.startsWith('ui://') || mime.includes('text/html')) {
          const parsed = parseMcpAppPayload(
            res,
            fallbackTitle,
            fallbackToolCallId,
          );
          if (parsed) return parsed;
        }
      }
      // JSON text block carrying _meta.ui / ui_resource (some MCP adapters serialize tool results as JSON text)
      if (typeof inner.text === 'string' && inner.text.trim().startsWith('{')) {
        try {
          const decoded: unknown = JSON.parse(inner.text);
          if (isObj(decoded)) {
            const parsed = extractMcpAppFromObj(
              decoded,
              fallbackTitle,
              fallbackToolCallId,
            );
            if (parsed) return parsed;
          }
        } catch {
          // plain text, not JSON
        }
      }
    }
  }

  return undefined;
}

/**
 * Detects MCP App UI payloads embedded in ACP tool_call / tool_call_update events
 * (supports _meta.ui.html, ui_resource, and ui:// / text/html MCP resources).
 */
export function extractMcpAppFromTool(
  u: Obj,
  fallbackTitle?: string,
): McpAppPayload | undefined {
  const toolCallId = str(u.toolCallId);
  const title = str(u.title) || fallbackTitle;
  const fromRoot = extractMcpAppFromObj(u, title, toolCallId);
  if (fromRoot) return fromRoot;
  if (isObj(u.rawOutput)) {
    const fromOut = extractMcpAppFromObj(u.rawOutput, title, toolCallId);
    if (fromOut) return fromOut;
  }
  if (typeof u.rawOutput === 'string' && u.rawOutput.trim().startsWith('{')) {
    try {
      const decoded: unknown = JSON.parse(u.rawOutput);
      if (isObj(decoded)) {
        const fromStr = extractMcpAppFromObj(decoded, title, toolCallId);
        if (fromStr) return fromStr;
      }
    } catch {
      // not JSON
    }
  }
  return undefined;
}

function toolFields(u: Obj, fallbackTitle?: string): Partial<ToolCall> {
  const out: Partial<ToolCall> = {};
  if (typeof u.title === 'string') out.title = u.title;
  if (typeof u.kind === 'string') out.toolKind = u.kind as ToolKind;
  if (typeof u.status === 'string') out.status = u.status as ToolStatus;
  if (Array.isArray(u.content)) out.content = u.content as ToolContent[];
  if (Array.isArray(u.locations)) out.locations = u.locations as ToolLocation[];
  if (u.rawInput != null) out.rawInput = u.rawInput;
  if (u.rawOutput != null) out.rawOutput = u.rawOutput;
  const mcpApp = extractMcpAppFromTool(u, fallbackTitle);
  if (mcpApp) out.mcpApp = mcpApp;
  return out;
}

/** The tool's cut fields after an event that set `fields`: a later event's value
 * replaces an earlier one, whole or cut. */
function truncatedAfter(
  prev: ToolCall['truncated'],
  fields: Partial<ToolCall>,
  ev: SessionEvent,
): ToolCall['truncated'] {
  const next = { ...prev };
  for (const f of TRUNCATABLE) {
    if (fields[f] === undefined) continue;
    if (ev.truncated?.includes(f)) next[f] = { seq: ev.seq, at: ev.at };
    else delete next[f];
  }
  return Object.keys(next).length > 0 ? next : undefined;
}

function upsertTool(items: ChatItem[], ev: SessionEvent, u: Obj): ChatItem[] {
  const seq = ev.seq;
  const id = str(u.toolCallId);
  const idx = items.findIndex((i) => i.kind === 'tool' && i.id === id);
  const prev = idx >= 0 ? (items[idx] as ToolCall) : undefined;
  const fields = toolFields(u, prev?.title);
  const truncated = truncatedAfter(prev?.truncated, fields, ev);
  if (truncated || prev?.truncated) fields.truncated = truncated;
  if (idx >= 0 && prev) {
    const next = items.slice();
    next[idx] = { ...prev, ...fields };
    return next;
  }
  const t: ToolCall = {
    kind: 'tool',
    id,
    seq,
    title: id,
    toolKind: 'other',
    status: 'pending',
    content: [],
    locations: [],
    ...fields,
  };
  return [...items, t];
}

const num = (v: unknown): number | undefined =>
  typeof v === 'number' && v > 0 ? v : undefined;

/** Folds a context_compaction update: "in_progress" opens a compaction item,
 * "completed" / "failed" settle the open one (or add one when the start was
 * not reported). A completed compaction with a known size resets the usage. */
function applyCompaction(s: ChatState, seq: number, u: Obj): ChatState {
  const status =
    u.status === 'completed' || u.status === 'failed'
      ? u.status
      : 'in_progress';
  const trigger =
    u.trigger === 'manual' || u.trigger === 'auto' ? u.trigger : undefined;
  const preTokens = num(u.preTokens);
  const postTokens = num(u.postTokens);
  const error = str(u.error) || undefined;
  let open = -1;
  for (let i = s.items.length - 1; i >= 0; i--) {
    const it = s.items[i];
    if (it.kind === 'compaction' && it.status === 'in_progress') {
      open = i;
      break;
    }
  }
  const usage =
    status === 'completed' && postTokens !== undefined && s.usage
      ? { ...s.usage, used: postTokens }
      : s.usage;
  if (open >= 0) {
    if (status === 'in_progress') return s;
    const prev = s.items[open] as CompactionItem;
    const next: CompactionItem = {
      ...prev,
      status,
      ...((trigger ?? prev.trigger) && { trigger: trigger ?? prev.trigger }),
      ...(preTokens !== undefined && { preTokens }),
      ...(postTokens !== undefined && { postTokens }),
      ...(error && { error }),
    };
    const items = s.items.slice();
    items[open] = next;
    return { ...s, items, usage };
  }
  const item: CompactionItem = {
    kind: 'compaction',
    seq,
    status,
    ...(trigger && { trigger }),
    ...(preTokens !== undefined && { preTokens }),
    ...(postTokens !== undefined && { postTokens }),
    ...(error && { error }),
  };
  return { ...s, items: [...s.items, item], usage };
}

function applyRetry(s: ChatState, seq: number, d: Obj): ChatState {
  const attempt =
    typeof d.attempt === 'number' && d.attempt >= 1 ? Math.floor(d.attempt) : 1;
  const maxAttempts =
    typeof d.maxAttempts === 'number' && d.maxAttempts >= 1
      ? Math.floor(d.maxAttempts)
      : 3;
  const rawStatus = str(d.status);
  const status: RetryStatus =
    rawStatus === 'waiting' ||
    rawStatus === 'retrying' ||
    rawStatus === 'succeeded' ||
    rawStatus === 'failed' ||
    rawStatus === 'cancelled'
      ? rawStatus
      : 'retrying';
  const reason = str(d.reason) || undefined;
  const backoffMsVal = num(d.backoffMs);
  const retryAt = str(d.retryAt) || undefined;

  // Search back to the latest user prompt for an existing card of this attempt.
  let existing = -1;
  const items = s.items.slice();
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (it.kind === 'user') break;
    if (it.kind === 'retry') {
      if (it.attempt === attempt && existing < 0) {
        existing = i;
      } else if (
        it.attempt < attempt &&
        (it.status === 'waiting' || it.status === 'retrying')
      ) {
        items[i] = { ...it, status: 'failed' };
      }
    }
  }
  if (existing >= 0) {
    const prev = items[existing] as RetryItem;
    items[existing] = {
      ...prev,
      maxAttempts,
      status,
      reason: reason ?? prev.reason,
      backoffMs: backoffMsVal ?? prev.backoffMs,
      retryAt: status === 'waiting' ? (retryAt ?? prev.retryAt) : undefined,
    };
    return { ...s, items };
  }
  const item: RetryItem = {
    kind: 'retry',
    seq,
    attempt,
    maxAttempts,
    status,
    ...(reason ? { reason } : {}),
    ...(backoffMsVal !== undefined ? { backoffMs: backoffMsVal } : {}),
    ...(status === 'waiting' && retryAt ? { retryAt } : {}),
  };
  return { ...s, items: [...items, item] };
}

function applyPause(s: ChatState, seq: number, d: Obj): ChatState {
  const rawStatus = str(d.status);
  const status: PauseStatus =
    rawStatus === 'paused' ||
    rawStatus === 'resumed' ||
    rawStatus === 'cancelled'
      ? rawStatus
      : 'paused';
  const reason = str(d.reason) || undefined;
  const pausedAt = str(d.pausedAt) || undefined;

  let existing = -1;
  const items = s.items.slice();
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (it.kind === 'user') break;
    if (it.kind === 'pause' && it.status === 'paused') {
      existing = i;
      break;
    }
  }
  if (existing >= 0) {
    const prev = items[existing] as PauseItem;
    items[existing] = {
      ...prev,
      status,
      reason: reason ?? prev.reason,
      pausedAt:
        status === 'paused' ? (pausedAt ?? prev.pausedAt) : prev.pausedAt,
    };
    return { ...s, items };
  }
  const item: PauseItem = {
    kind: 'pause',
    seq,
    status,
    ...(reason ? { reason } : {}),
    ...(pausedAt ? { pausedAt } : {}),
  };
  return { ...s, items: [...items, item] };
}

/** Marks any in-flight retry attempt in the current turn as succeeded once the
 * harness produces real work again (defense-in-depth alongside backend recovery). */
function settleRetryingOnWork(items: ChatItem[]): ChatItem[] {
  let changed = false;
  let next = items;
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i];
    if (it.kind === 'user' || it.kind === 'turn_end') break;
    if (it.kind === 'retry' && it.status === 'retrying') {
      if (!changed) {
        next = items.slice();
        changed = true;
      }
      next[i] = { ...it, status: 'succeeded', retryAt: undefined };
    }
    if (it.kind === 'pause' && it.status === 'paused') {
      if (!changed) {
        next = items.slice();
        changed = true;
      }
      next[i] = { ...it, status: 'resumed' };
    }
  }
  return next;
}

function applyUpdate(s: ChatState, ev: SessionEvent, u: Obj): ChatState {
  const seq = ev.seq;
  switch (u.sessionUpdate) {
    case 'agent_message_chunk':
      return {
        ...s,
        items: appendChunk(
          settleRetryingOnWork(s.items),
          'agent',
          seq,
          chunkText(u),
        ),
      };
    case 'agent_thought_chunk':
      return {
        ...s,
        items: appendChunk(
          settleRetryingOnWork(s.items),
          'thought',
          seq,
          chunkText(u),
        ),
      };
    case 'user_message_chunk':
      return { ...s, items: appendChunk(s.items, 'user', seq, chunkText(u)) };
    case 'tool_call':
    case 'tool_call_update': {
      const items = upsertTool(settleRetryingOnWork(s.items), ev, u);
      const call = items.find(
        (item) => item.kind === 'tool' && item.id === u.toolCallId,
      );
      if (
        call?.kind === 'tool' &&
        /\bupdate_steps$/i.test(call.title) &&
        isObj(u.rawInput) &&
        Array.isArray(u.rawInput.steps)
      ) {
        const plan = u.rawInput.steps.flatMap((step) =>
          isObj(step) && typeof step.title === 'string'
            ? [
                {
                  content: step.title,
                  status:
                    step.status === 'done' ? 'completed' : str(step.status),
                },
              ]
            : [],
        );
        return { ...s, items: upsertPlan(items, seq, plan) };
      }
      return { ...s, items };
    }
    case 'plan': {
      const items = settleRetryingOnWork(s.items);
      if (!Array.isArray(u.entries)) return { ...s, items };
      return {
        ...s,
        items: upsertPlan(items, seq, u.entries as PlanEntry[]),
      };
    }
    case 'available_commands_update': {
      const list = Array.isArray(u.availableCommands)
        ? u.availableCommands.filter(isObj).flatMap((c) => {
            const name = str(c.name).trim();
            if (!name) return [];
            const hint = isObj(c.input) ? str(c.input.hint) : '';
            return [
              {
                name,
                description: str(c.description),
                ...(hint && { hint }),
              },
            ];
          })
        : [];
      const harness = str(u.harness);
      return {
        ...s,
        commands: { ...(harness && { harness }), list },
      };
    }
    case 'context_compaction':
      return applyCompaction(
        { ...s, items: settleRetryingOnWork(s.items) },
        seq,
        u,
      );
    case 'usage_update': {
      const used = typeof u.used === 'number' ? u.used : (s.usage?.used ?? 0);
      const size = typeof u.size === 'number' ? u.size : (s.usage?.size ?? 0);
      return { ...s, usage: { used, size } };
    }
    default:
      return s;
  }
}

/** Pure reducer: folds one event into the render model. Events at or below
 * lastSeq are ignored so reconnect replays never duplicate content. */
export function applyEvent(s: ChatState, ev: SessionEvent): ChatState {
  if (ev.seq <= s.lastSeq) return s;
  const d: Obj = isObj(ev.data) ? ev.data : {};
  let next: ChatState = s;
  switch (ev.type) {
    case 'prompt': {
      const user = isObj(d.user) ? str(d.user.name) : undefined;
      next = {
        ...s,
        items: [
          ...s.items,
          {
            kind: 'user',
            seq: ev.seq,
            text: str(d.text),
            user,
            ...(Array.isArray(d.images) && d.images.length
              ? {
                  images: d.images.flatMap((im: unknown, index) =>
                    isObj(im)
                      ? [
                          {
                            mimeType: str(im.mimeType),
                            data: str(im.data),
                            ...(!im.data &&
                              ev.truncated?.includes('images') && {
                                ref: { seq: ev.seq, at: ev.at, index },
                              }),
                          },
                        ]
                      : [],
                  ),
                }
              : {}),
            chunked: false,
          },
        ],
      };
      break;
    }
    case 'update':
      next = applyUpdate(s, ev, d);
      break;
    case 'permission': {
      const tc = isObj(d.toolCall) ? d.toolCall : {};
      next = {
        ...s,
        items: [
          ...settleRetryingOnWork(s.items),
          {
            kind: 'permission',
            seq: ev.seq,
            requestId: str(d.requestId),
            title: str(tc.title, str(tc.toolCallId, 'Permission requested')),
            options: Array.isArray(d.options)
              ? (d.options as PermissionOption[])
              : [],
          },
        ],
      };
      break;
    }
    case 'permission_resolved': {
      const rid = str(d.requestId);
      next = {
        ...s,
        items: s.items.map((i) =>
          i.kind === 'permission' && i.requestId === rid
            ? {
                ...i,
                resolved: { optionId: str(d.optionId), by: str(d.by) },
              }
            : i,
        ),
      };
      break;
    }
    case 'turn_end': {
      const stopReason = str(d.stopReason);
      const retrySettled: RetryStatus =
        stopReason === 'end_turn' || !stopReason
          ? 'succeeded'
          : stopReason === 'cancelled'
            ? 'cancelled'
            : 'failed';
      next = {
        ...s,
        items: [
          // Settle any open compaction or retry still in progress when the turn ends.
          ...s.items.map((it) => {
            if (it.kind === 'compaction' && it.status === 'in_progress') {
              return { ...it, status: 'failed' as const };
            }
            if (
              it.kind === 'retry' &&
              (it.status === 'waiting' || it.status === 'retrying')
            ) {
              return { ...it, status: retrySettled, retryAt: undefined };
            }
            if (it.kind === 'pause' && it.status === 'paused') {
              return {
                ...it,
                status:
                  stopReason === 'cancelled'
                    ? ('cancelled' as const)
                    : ('resumed' as const),
              };
            }
            return it;
          }),
          { kind: 'turn_end', seq: ev.seq, stopReason },
        ],
      };
      break;
    }
    case 'retry':
      next = applyRetry(s, ev.seq, d);
      break;
    case 'pause':
      next = applyPause(s, ev.seq, d);
      break;
    case 'error':
    case 'notice':
      next = {
        ...s,
        items: [
          ...s.items,
          { kind: ev.type, seq: ev.seq, message: str(d.message) },
        ],
      };
      break;
    case 'subthread': {
      const sessionId = str(d.sessionId);
      if (!sessionId) break;
      const rawStatus = str(d.status, 'running');
      const status: SubthreadItem['status'] =
        rawStatus === 'completed' ||
        rawStatus === 'failed' ||
        rawStatus === 'idle'
          ? rawStatus
          : 'running';
      const idx = s.items.findIndex(
        (i) => i.kind === 'subthread' && i.sessionId === sessionId,
      );
      if (idx >= 0) {
        const prev = s.items[idx] as SubthreadItem;
        const updated: SubthreadItem = {
          ...prev,
          title: str(d.title) || prev.title,
          harness: str(d.harness) || prev.harness,
          model: str(d.model) || prev.model,
          cwd: str(d.cwd) || prev.cwd,
          branch: str(d.branch) || prev.branch,
          status,
          summary: str(d.summary) || prev.summary,
        };
        const items = s.items.slice();
        items[idx] = updated;
        next = { ...s, items };
      } else {
        const entry: SubthreadItem = {
          kind: 'subthread',
          ...(d.parentKind === 'claude_subagent' && {
            parentKind: d.parentKind,
          }),
          seq: ev.seq,
          sessionId,
          agentId: str(d.agentId),
          title: str(d.title, 'Sub-thread'),
          harness: str(d.harness),
          ...(str(d.model) && { model: str(d.model) }),
          ...(str(d.cwd) && { cwd: str(d.cwd) }),
          ...(str(d.branch) && { branch: str(d.branch) }),
          status,
          ...(str(d.summary) && { summary: str(d.summary) }),
        };
        next = { ...s, items: [...s.items, entry] };
      }
      break;
    }
    case 'visual': {
      const html = str(d.html);
      if (!html.trim()) break;
      const height =
        typeof d.height === 'number' &&
        Number.isFinite(d.height) &&
        d.height > 0
          ? d.height
          : undefined;
      const entry: VisualItem = {
        kind: 'visual',
        seq: ev.seq,
        title: str(d.title).trim(),
        html,
        ...(height ? { height } : {}),
      };
      next = { ...s, items: [...s.items, entry] };
      break;
    }
    case 'mcp_app': {
      const payload = parseMcpAppPayload(d);
      if (!payload) break;
      if (payload.toolCallId) {
        const idx = s.items.findIndex(
          (i) => i.kind === 'tool' && i.id === payload.toolCallId,
        );
        if (idx >= 0) {
          const items = s.items.slice();
          items[idx] = { ...(items[idx] as ToolCall), mcpApp: payload };
          next = { ...s, items };
          break;
        }
      }
      const entry: McpAppItem = {
        kind: 'mcp_app',
        seq: ev.seq,
        ...payload,
      };
      next = { ...s, items: [...s.items, entry] };
      break;
    }
  }
  return { ...next, lastSeq: ev.seq, turnStartedAt: turnStart(s, ev) };
}

/** Every turn begins with a prompt (resumed turns continue theirs) and ends
 * with turn_end: the prompt's time is when the turn started. */
function turnStart(s: ChatState, ev: SessionEvent): string | null {
  if (ev.type === 'turn_end') return null;
  if (ev.type === 'prompt') return ev.at || s.turnStartedAt;
  return s.turnStartedAt;
}

/**
 * Applies metadata-only events (such as `available_commands_update`,
 * `usage_update`) from earlier in a truncated log without adding items
 * or changing `lastSeq`. Only fills fields not already populated by newer
 * events.
 */
export function applyMetaEvents(
  s: ChatState,
  metaEvents: readonly SessionEvent[] | undefined,
): ChatState {
  if (!metaEvents || metaEvents.length === 0) return s;
  let metaState = initialChatState;
  for (const ev of metaEvents) {
    metaState = applyEvent(metaState, ev);
  }
  const commands = s.commands ?? metaState.commands;
  const usage = s.usage ?? metaState.usage;
  // A page starting mid-turn comes with the turn's prompt; a turn boundary
  // inside the page (prompt or turn_end) takes precedence.
  const turnStartedAt =
    s.turnStartedAt ??
    (s.items.some(
      (i) => i.kind === 'turn_end' || (i.kind === 'user' && !i.chunked),
    )
      ? null
      : metaState.turnStartedAt);
  if (
    commands === s.commands &&
    usage === s.usage &&
    turnStartedAt === s.turnStartedAt
  )
    return s;
  return { ...s, commands, usage, turnStartedAt };
}

export function applyEvents(
  state: ChatState,
  events: readonly SessionEvent[],
): ChatState {
  return events.reduce(applyEvent, state);
}

export type ChatAction =
  | { type: 'event'; event: SessionEvent }
  | {
      type: 'events';
      events: SessionEvent[];
      metaEvents?: SessionEvent[];
      lastSeq?: number;
    }
  | { type: 'replace'; state: ChatState }
  | { type: 'reset' };

export function chatReducer(s: ChatState, action: ChatAction): ChatState {
  switch (action.type) {
    case 'reset':
      return initialChatState;
    case 'replace':
      return action.state;
    case 'events': {
      let next = applyEvents(s, action.events);
      if (action.metaEvents?.length) {
        next = applyMetaEvents(next, action.metaEvents);
      }
      if (action.lastSeq !== undefined && action.lastSeq > next.lastSeq) {
        next = { ...next, lastSeq: action.lastSeq };
      }
      return next;
    }
    case 'event':
      return applyEvent(s, action.event);
  }
}

export type ViewerActivity = 'idle' | 'typing' | 'viewing_diff';

export interface Viewer {
  id: string;
  name: string;
  avatarUrl: string;
  role: string;
  activity?: ViewerActivity;
}

export type StreamMessage =
  | { type: 'status'; running: boolean }
  | { type: 'presence'; viewers: Viewer[] }
  | {
      type: 'queue_updated';
      sessionId: string;
      messages: QueuedMessage[];
      count: number;
    }
  | {
      type: 'review_comments_updated';
      sessionId: string;
      comments: components['schemas']['SessionReviewComment'][];
    }
  | {
      type: 'backlog';
      events: SessionEvent[];
      oldestSeq?: number;
      lastSeq?: number;
      hasMore?: boolean;
      metaEvents?: SessionEvent[];
    }
  | { type: 'event'; event: SessionEvent };

/** Parses a stream text frame; null for anything unrecognised. */
export function parseStreamMessage(text: string): StreamMessage | null {
  try {
    const m: unknown = JSON.parse(text);
    if (!isObj(m)) return null;
    if (m.type === 'status' && typeof m.running === 'boolean')
      return { type: 'status', running: m.running };
    if (m.type === 'backlog' && Array.isArray(m.events)) {
      const events = m.events.filter(
        (e): e is SessionEvent =>
          isObj(e) && typeof e.seq === 'number' && typeof e.type === 'string',
      );
      const metaEvents = Array.isArray(m.metaEvents)
        ? m.metaEvents.filter(
            (e): e is SessionEvent =>
              isObj(e) &&
              typeof e.seq === 'number' &&
              typeof e.type === 'string',
          )
        : undefined;
      return {
        type: 'backlog',
        events,
        ...(typeof m.oldestSeq === 'number' ? { oldestSeq: m.oldestSeq } : {}),
        ...(typeof m.lastSeq === 'number' ? { lastSeq: m.lastSeq } : {}),
        ...(typeof m.hasMore === 'boolean' ? { hasMore: m.hasMore } : {}),
        ...(metaEvents && metaEvents.length > 0 ? { metaEvents } : {}),
      };
    }
    if (m.type === 'presence' && Array.isArray(m.viewers)) {
      const viewers = m.viewers.filter(isObj).map((v) => {
        const rawAct = str(v.activity);
        const activity: ViewerActivity | undefined =
          rawAct === 'typing' || rawAct === 'viewing_diff' || rawAct === 'idle'
            ? rawAct
            : undefined;
        return {
          id: str(v.id),
          name: str(v.name),
          avatarUrl: str(v.avatarUrl),
          role: str(v.role),
          ...(activity ? { activity } : {}),
        };
      });
      return { type: 'presence', viewers: viewers.filter((v) => v.id) };
    }
    if (m.type === 'review_comments_updated' && Array.isArray(m.comments)) {
      return {
        type: 'review_comments_updated',
        sessionId: str(m.sessionId),
        comments:
          m.comments as unknown as components['schemas']['SessionReviewComment'][],
      };
    }
    if (m.type === 'queue_updated' && Array.isArray(m.messages)) {
      const messages: QueuedMessage[] = m.messages.filter(isObj).map((q) => ({
        id: str(q.id),
        sessionId: str(q.sessionId, str(m.sessionId)),
        userId: str(q.userId),
        userName: str(q.userName),
        text: str(q.text),
        steer: Boolean(q.steer),
        createdAt: str(q.createdAt),
        ...(Array.isArray(q.images) && q.images.length
          ? {
              images: q.images.filter(isObj).map((im) => ({
                mimeType: str(im.mimeType) as NonNullable<
                  QueuedMessage['images']
                >[number]['mimeType'],
                data: str(im.data),
              })),
            }
          : {}),
      }));
      return {
        type: 'queue_updated',
        sessionId: str(m.sessionId),
        messages,
        count: typeof m.count === 'number' ? m.count : messages.length,
      };
    }
    if (typeof m.seq === 'number' && typeof m.type === 'string')
      return { type: 'event', event: m as unknown as SessionEvent };
  } catch {
    // not JSON
  }
  return null;
}

export function sessionStreamUrl(
  loc: { protocol: string; host: string },
  sessionId: string,
  after: number,
  opts?: { tail?: number; batch?: boolean; slim?: boolean },
): string {
  const scheme = loc.protocol === 'https:' ? 'wss' : 'ws';
  const params = new URLSearchParams();
  if (opts?.batch) params.set('batch', '1');
  if (opts?.tail && after === 0) params.set('tail', String(opts.tail));
  params.set('after', String(after));
  if (opts?.slim) params.set('slim', '1');
  return `${scheme}://${loc.host}/api/v1/sessions/${encodeURIComponent(sessionId)}/stream?${params.toString()}`;
}

/** Reconnect delay: 500ms doubling up to 10s. */
export const backoffMs = (attempt: number) =>
  Math.min(10_000, 500 * 2 ** attempt);

export type ChatGroup =
  { kind: 'work'; items: ChatItem[] } | { kind: 'item'; item: ChatItem };

const isWork = (i: ChatItem) =>
  (i.kind === 'tool' && !i.mcpApp) || i.kind === 'thought';

const isTurnBoundary = (i: ChatItem) =>
  i.kind === 'user' || i.kind === 'turn_end';

const isTrailingTurnStatus = (i: ChatItem) =>
  i.kind === 'permission' ||
  i.kind === 'retry' ||
  i.kind === 'pause' ||
  i.kind === 'error' ||
  i.kind === 'notice';

function groupTurnItems(turnItems: ChatItem[]): ChatGroup[] {
  const plans: PlanItem[] = [];
  const out: ChatGroup[] = [];
  let run: ChatItem[] = [];
  const flush = () => {
    if (run.length === 1) out.push({ kind: 'item', item: run[0] });
    else if (run.length > 1) out.push({ kind: 'work', items: run });
    run = [];
  };
  for (const i of turnItems) {
    if (i.kind === 'plan') {
      if (i.entries.length > 0) plans.push(i);
      continue;
    }
    if (isWork(i)) run.push(i);
    else {
      flush();
      out.push({ kind: 'item', item: i });
    }
  }
  flush();
  if (plans.length > 0) {
    let insertAt = out.length;
    while (insertAt > 0) {
      const prev = out[insertAt - 1];
      if (prev.kind === 'item' && isTrailingTurnStatus(prev.item)) {
        insertAt--;
      } else {
        break;
      }
    }
    out.splice(
      insertAt,
      0,
      ...plans.map((item) => ({ kind: 'item' as const, item })),
    );
  }
  return out;
}

/** Folds runs of two or more consecutive tool calls and thoughts into one
 * "work" group so the conversation reads as messages, not as a log, and places
 * each turn's plan at the end of that turn's agent output. */
export function groupItems(items: ChatItem[]): ChatGroup[] {
  const out: ChatGroup[] = [];
  let turn: ChatItem[] = [];
  const flushTurn = () => {
    if (turn.length > 0) {
      out.push(...groupTurnItems(turn));
      turn = [];
    }
  };
  for (const i of items) {
    if (isTurnBoundary(i)) {
      flushTurn();
      out.push({ kind: 'item', item: i });
    } else {
      turn.push(i);
    }
  }
  flushTurn();
  return out;
}
