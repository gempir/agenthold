import { AGENT_HOME } from '@/lib/files';
import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  ArrowDown,
  ArrowUpRight,
  Check,
  ChevronRight,
  Circle,
  CircleAlert,
  GitBranch,
  ListTodo,
  Loader2,
  MessageSquare,
  RotateCw,
  ShieldCheck,
  ShieldQuestion,
  X,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { setDraft, useDraft } from '@/lib/drafts';
import {
  Composer,
  DEFAULT_COMPOSER_PLACEHOLDER,
  type ComposerSubmitOptions,
} from '@/components/chat/Composer';
import { parseSlashCommand } from '@/components/chat/ComposerMenu';
import {
  QuoteSelectionPopover,
  RewindAction,
} from '@/components/chat/MessageActions';
import { QueuedMessages } from '@/components/chat/QueuedMessages';
import {
  BackgroundTasksStatus,
  ChatNotice,
  CompactionMarker,
  RetryBanner,
  WorkingStatus,
  formatTokens,
} from '@/components/chat/ChatStatus';
import { UserMessage } from '@/components/chat/UserMessage';
import {
  toImagePayload,
  uploadFileAttachments,
  useAttachments,
  type Attachment,
  type FileAttachment,
} from '@/lib/attachments';
import {
  serializeComposerContext,
  useComposerContext,
  type ComposerContextChip,
} from '@/lib/composerContext';
import { pushStash } from '@/lib/composerStash';
import { ToolCard } from '@/components/chat/ToolCard';
import { HtmlRenderCard } from '@/components/chat/HtmlRenderCard';
import { McpAppCard } from '@/components/chat/McpAppCard';
import { useSessionStream } from '@/components/chat/useSessionStream';
import {
  harnessesQuery,
  meQuery,
  modelsQuery,
  sessionGuestRequestsQuery,
  sessionQueueQuery,
  sessionReviewCommentsQuery,
  type GuestRequest,
  type QueuedMessage,
  type SandboxState,
  type Session,
  type SessionReviewComment,
} from '@/api/queries';
import { Avatar } from '@/components/Avatar';
import { HarnessIcon } from '@/components/HarnessIcon';
import {
  groupItems,
  type ChatItem,
  type ContextUsage,
  type HarnessCommand,
  type HarnessCommands,
  type PlanEntry,
  type SubthreadItem,
  type Viewer,
} from '@/lib/session';
import { threadLinkHandlers } from '@/components/agent/panelTabs';
import Markdown, { type OpenFile } from '@/components/chat/Markdown';
import { cn } from '@/lib/utils';

const INITIAL_VISIBLE_GROUPS = 30;
const REVEAL_GROUP_STEP = 30;
const LOAD_OLDER_THRESHOLD_PX = 400;

/** A quiet expandable row: the shape every secondary chat element takes. */
function Disclosure({
  label,
  icon,
  open,
  onToggle,
  children,
}: {
  label: ReactNode;
  icon?: ReactNode;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0 text-sm">
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="group -ml-1.5 flex items-center gap-1.5 rounded-lg px-1.5 py-0.5 text-left text-muted-foreground transition-colors hover:bg-hover hover:text-foreground"
      >
        {icon}
        <span>{label}</span>
        <ChevronRight
          className={cn(
            'size-3.5 opacity-60 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100',
            open && 'rotate-90',
          )}
          aria-hidden
        />
      </button>
      {open && (
        <div className="relative mt-1 ml-1.5 min-w-0 pl-3 before:absolute before:inset-y-1 before:left-0 before:w-px before:bg-border">
          {children}
        </div>
      )}
    </div>
  );
}

function Thought({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Disclosure
      label="Thinking"
      open={open}
      onToggle={() => setOpen((o) => !o)}
    >
      <p className="py-1 text-sm whitespace-pre-wrap text-muted-foreground">
        {text}
      </p>
    </Disclosure>
  );
}

function workSummary(items: ChatItem[]): string {
  const tools = items.filter((i) => i.kind === 'tool').length;
  const thoughts = items.length - tools;
  const parts = [];
  if (tools) parts.push(`${tools} tool call${tools === 1 ? '' : 's'}`);
  if (thoughts) parts.push('thinking');
  return parts.join(', ');
}

/** Consecutive tool calls and thoughts folded into one "Worked" row. */
const WorkGroup = memo(function WorkGroup({
  items,
  live,
  sessionId,
  canUse,
  running,
}: {
  items: ChatItem[];
  live: boolean;
  sessionId: string;
  canUse: boolean;
  running: boolean;
}) {
  // null follows the default: open while the agent is still on this step.
  const [choice, setChoice] = useState<boolean | null>(null);
  const open = choice ?? live;
  const lastTool = items.filter((item) => item.kind === 'tool').at(-1);
  const failed = lastTool?.status === 'failed';
  return (
    <Disclosure
      label={
        <>
          {live ? <span className="shimmer">Working</span> : 'Worked'}
          <span className="text-subtle-foreground">
            {' '}
            · {workSummary(items)}
          </span>
          {failed && <span className="text-destructive"> · failed</span>}
        </>
      }
      open={open}
      onToggle={() => setChoice(!open)}
    >
      <div className="grid min-w-0 gap-px py-0.5">
        {items.map((it, i) =>
          it.kind === 'tool' ? (
            <ToolCard
              key={`${it.id}-${i}`}
              tool={it}
              sessionId={sessionId}
              canUse={canUse}
              running={running}
            />
          ) : it.kind === 'thought' ? (
            <Thought key={`t-${it.seq}-${i}`} text={it.text} />
          ) : null,
        )}
      </div>
    </Disclosure>
  );
});

const Plan = memo(function Plan({ entries }: { entries: PlanEntry[] }) {
  const [open, setOpen] = useState(true);
  const done = entries.filter((e) => e.status === 'completed').length;
  return (
    <Disclosure
      label={`Plan · ${done}/${entries.length} done`}
      icon={<ListTodo className="size-3.5" aria-hidden />}
      open={open}
      onToggle={() => setOpen((o) => !o)}
    >
      <ul aria-label="Plan" className="grid gap-1 py-1 text-sm">
        {entries.map((e, i) => (
          <li key={i} className="flex items-start gap-2">
            {e.status === 'completed' ? (
              <Check
                className="mt-0.5 size-4 shrink-0 text-success"
                aria-hidden
              />
            ) : e.status === 'in_progress' ? (
              <Loader2
                className="mt-0.5 size-4 shrink-0 animate-spin text-info"
                aria-hidden
              />
            ) : (
              <Circle
                className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
            )}
            <span
              className={
                e.status === 'completed'
                  ? 'text-muted-foreground line-through'
                  : ''
              }
            >
              {e.content}
            </span>
          </li>
        ))}
      </ul>
    </Disclosure>
  );
});

function Permission({
  item,
  sessionId,
  canUse,
}: {
  item: Extract<ChatItem, { kind: 'permission' }>;
  sessionId: string;
  canUse: boolean;
}) {
  const answer = useMutation({
    mutationFn: (optionId: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/permissions/{requestId}', {
          params: { path: { sessionId, requestId: item.requestId } },
          body: { optionId },
        }),
      ),
  });
  if (item.resolved) {
    const opt = item.options.find(
      (o) => o.optionId === item.resolved?.optionId,
    );
    const name = opt?.name ?? item.resolved.optionId;
    return (
      <p className="flex items-center gap-2 py-1 text-sm text-muted-foreground">
        <ShieldCheck className="size-3.5 shrink-0" aria-hidden />
        <span className="min-w-0 truncate">
          Permission for {item.title}:{' '}
          {item.resolved.by === 'auto' ? `auto-approved (${name})` : name}
        </span>
      </p>
    );
  }
  return (
    <div
      role="group"
      aria-label="Permission request"
      className="grid gap-3 rounded-xl border border-warning/25 bg-warning-soft p-3 text-sm"
    >
      <p className="flex items-start gap-2">
        <ShieldQuestion
          className="mt-0.5 size-4 shrink-0 text-warning"
          aria-hidden
        />
        <span>
          Permission requested: <strong>{item.title}</strong>
        </span>
      </p>
      {canUse ? (
        <div className="flex flex-wrap gap-2 pl-6">
          {item.options.map((o) => (
            <Button
              key={o.optionId}
              size="sm"
              variant={o.kind?.startsWith('reject') ? 'outline' : 'default'}
              disabled={answer.isPending}
              onClick={() => answer.mutate(o.optionId)}
            >
              {o.name}
            </Button>
          ))}
        </div>
      ) : (
        <p className="pl-6 text-muted-foreground">
          Waiting for someone who can use this agent.
        </p>
      )}
      <ErrorText error={answer.error} />
    </div>
  );
}

/** Opening threads from the chat: beside it, or in the main view. */
type ThreadOpeners = {
  onOpenSubthread?: (sessionId: string) => void;
  onOpenSubthreadInMain?: (sessionId: string) => void;
};

function SubthreadCard({
  item,
  live,
  onOpenSubthread,
  onOpenSubthreadInMain,
}: {
  item: SubthreadItem;
  live?: Session;
} & ThreadOpeners) {
  const harnesses = useQuery(harnessesQuery);
  const harnessId = live?.harness || item.harness;
  const harnessMeta = harnesses.data?.find((h) => h.id === harnessId);
  const harnessName = harnessMeta?.name ?? harnessId;
  const title = live?.title || item.title;
  const isRunning = live ? live.running : item.status === 'running';
  const status: SubthreadItem['status'] = isRunning
    ? 'running'
    : live?.lastTurnFailed || item.status === 'failed'
      ? 'failed'
      : item.status === 'idle' && !live
        ? 'idle'
        : 'completed';
  const branch = live?.git?.branch || item.branch;
  const nativeSubagent =
    (live?.parentKind ?? item.parentKind) === 'claude_subagent';

  return (
    <div
      data-testid="subthread-card"
      className="rounded-xl border border-border bg-card p-3 transition-colors hover:border-border-strong"
    >
      <div className="flex flex-wrap items-center gap-2">
        <HarnessIcon
          harness={harnessId}
          iconUrl={harnessMeta?.iconUrl}
          className="size-4 shrink-0"
        />
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
          {title}
        </span>
        {status === 'running' && live?.retry ? (
          <span className="flex shrink-0 items-center gap-1 rounded-md border border-warning/30 bg-warning-soft px-2 py-0.5 text-2xs font-medium text-warning tabular-nums">
            <RotateCw className="size-3 animate-spin" aria-hidden />
            Retrying {live.retry.attempt}/{live.retry.maxAttempts}
          </span>
        ) : status === 'running' ? (
          <span className="flex shrink-0 items-center gap-1 rounded-md border border-info/25 bg-info-soft px-2 py-0.5 text-2xs font-medium text-info">
            <Loader2 className="size-3 animate-spin" aria-hidden />
            Working
          </span>
        ) : status === 'failed' ? (
          <span className="flex shrink-0 items-center gap-1 rounded-md border border-destructive/25 bg-destructive-soft px-2 py-0.5 text-2xs font-medium text-destructive">
            <CircleAlert className="size-3" aria-hidden />
            Failed
          </span>
        ) : status === 'completed' ? (
          <span className="flex shrink-0 items-center gap-1 rounded-md border border-success/25 bg-success-soft px-2 py-0.5 text-2xs font-medium text-success">
            <Check className="size-3" aria-hidden />
            Done
          </span>
        ) : null}
        <Link
          to="/a/$agentId"
          params={{ agentId: item.agentId }}
          search={{ s: item.sessionId }}
          title={
            onOpenSubthread
              ? 'Open beside this thread (⌘-click: open in the main view)'
              : undefined
          }
          {...threadLinkHandlers(
            item.sessionId,
            onOpenSubthread,
            onOpenSubthreadInMain,
          )}
          className="inline-flex shrink-0 items-center gap-1 rounded-md border border-input bg-transparent px-2.5 py-1 text-xs font-medium text-foreground transition-colors hover:border-border-strong hover:bg-hover"
        >
          {status === 'running' ? 'Watch live' : 'Jump in'}
          <ArrowUpRight className="size-3.5" aria-hidden />
        </Link>
      </div>
      <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted-foreground">
        {harnessName && (
          <span>
            {harnessName} {nativeSubagent ? 'subagent' : 'sub-thread'}
          </span>
        )}
        {item.model && <span className="font-mono">{item.model}</span>}
        {branch ? (
          <span className="flex items-center gap-1 font-mono">
            <GitBranch className="size-3" aria-hidden />
            {branch}
          </span>
        ) : (
          !nativeSubagent && <span>Shared worktree</span>
        )}
      </div>
      {item.summary && status !== 'running' && (
        <p className="mt-2 line-clamp-2 text-xs leading-relaxed text-muted-foreground">
          {item.summary}
        </p>
      )}
    </div>
  );
}

const Item = memo(function Item({
  item,
  sessionId,
  canUse,
  running,
  hasWorktree,
  onRewound,
  myName,
  liveSubthread,
  onOpenFile,
  onOpenSubthread,
  onOpenSubthreadInMain,
}: {
  item: ChatItem;
  sessionId: string;
  canUse: boolean;
  running: boolean;
  hasWorktree: boolean;
  onRewound: (promptText: string) => void;
  myName?: string;
  liveSubthread?: Session;
  onOpenFile?: OpenFile;
} & ThreadOpeners) {
  switch (item.kind) {
    case 'subthread':
      return (
        <SubthreadCard
          item={item}
          live={liveSubthread}
          onOpenSubthread={onOpenSubthread}
          onOpenSubthreadInMain={onOpenSubthreadInMain}
        />
      );
    case 'user':
      return (
        <UserMessage
          text={item.text}
          images={item.images}
          author={item.user !== myName ? item.user : undefined}
        >
          {canUse && !running && item.seq > 0 && (
            <RewindAction
              sessionId={sessionId}
              seq={item.seq}
              fallbackText={item.text}
              hasWorktree={hasWorktree}
              onRewound={onRewound}
            />
          )}
        </UserMessage>
      );
    case 'agent':
      return (
        <div data-assistant-message="true" className="min-w-0 text-prose">
          <Markdown text={item.text} onOpenFile={onOpenFile} />
        </div>
      );
    case 'thought':
      return <Thought text={item.text} />;
    case 'tool':
      return (
        <ToolCard
          tool={item}
          sessionId={sessionId}
          canUse={canUse}
          running={running}
        />
      );
    case 'visual':
      return <HtmlRenderCard item={item} sessionId={sessionId} />;
    case 'mcp_app':
      return (
        <McpAppCard
          app={item}
          sessionId={sessionId}
          canUse={canUse}
          running={running}
        />
      );
    case 'permission':
      return <Permission item={item} sessionId={sessionId} canUse={canUse} />;
    case 'turn_end':
      return item.stopReason === 'end_turn' || !item.stopReason ? null : (
        <p className="text-xs text-muted-foreground">
          Turn ended: {item.stopReason}
        </p>
      );
    case 'error':
      return (
        <p
          role="alert"
          className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive-soft px-3 py-2 text-sm text-destructive"
        >
          <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
          {item.message}
        </p>
      );
    case 'notice':
      return <ChatNotice>{item.message}</ChatNotice>;
    case 'compaction':
      return <CompactionMarker item={item} />;
    case 'retry':
      return <RetryBanner item={item} />;
  }
});

function Presence({ viewers, myId }: { viewers: Viewer[]; myId?: string }) {
  if (!myId) return null;
  const others = viewers.filter((v) => v.id !== myId);
  if (others.length === 0) return null;
  const activeNotes = others
    .filter((v) => v.activity && v.activity !== 'idle')
    .map((v) =>
      v.activity === 'typing'
        ? `${v.name} is typing…`
        : `${v.name} is viewing diff`,
    );
  return (
    <div className="flex items-center gap-2">
      {activeNotes.length > 0 && (
        <span
          data-testid="presence-activity"
          className="rounded-full border bg-card/90 px-2.5 py-0.5 text-xs text-muted-foreground shadow-xs"
        >
          {activeNotes.join(' · ')}
        </span>
      )}
      <ul aria-label="Viewers" className="flex items-center -space-x-1.5">
        {others.map((v) => {
          const activityText =
            v.activity === 'typing'
              ? ' · typing'
              : v.activity === 'viewing_diff'
                ? ' · viewing diff'
                : '';
          const label = v.name + activityText;
          return (
            <li
              key={v.id}
              title={label}
              aria-label={label}
              className="rounded-full ring-2 ring-background"
            >
              <Avatar name={v.name} url={v.avatarUrl} size="sm" />
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function GuestRequestCards({
  sessionId,
  requests,
  canUse,
}: {
  sessionId: string;
  requests: GuestRequest[];
  canUse: boolean;
}) {
  const qc = useQueryClient();
  const pending = Array.isArray(requests)
    ? requests.filter((r) => r.status === 'pending')
    : [];
  const invalidate = () =>
    qc.invalidateQueries({
      queryKey: sessionGuestRequestsQuery(sessionId).queryKey,
    });
  const approve = useMutation({
    mutationFn: (requestId: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/guest-requests/{requestId}/approve', {
          params: { path: { sessionId, requestId } },
        }),
      ),
    onSuccess: () => void invalidate(),
  });
  const dismiss = useMutation({
    mutationFn: (requestId: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/guest-requests/{requestId}/dismiss', {
          params: { path: { sessionId, requestId } },
        }),
      ),
    onSuccess: () => void invalidate(),
  });
  if (pending.length === 0) return null;
  return (
    <div
      data-testid="guest-request-cards"
      className="mb-2 grid gap-2"
      aria-label="Guest message requests"
    >
      {pending.map((r) => (
        <div
          key={r.id}
          role="group"
          aria-label={`Guest request from ${r.guestName}`}
          className="grid gap-2 rounded-lg border border-warning/30 bg-warning-soft p-3 text-sm"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <p className="text-xs font-medium text-warning">
                Guest request · {r.guestName}
              </p>
              <p className="mt-1 whitespace-pre-wrap text-foreground">
                {r.text}
              </p>
            </div>
          </div>
          {canUse ? (
            <div className="flex flex-wrap gap-2">
              <Button
                type="button"
                size="sm"
                disabled={approve.isPending || dismiss.isPending}
                onClick={() => approve.mutate(r.id)}
              >
                Approve &amp; Send
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={approve.isPending || dismiss.isPending}
                onClick={() => dismiss.mutate(r.id)}
              >
                Dismiss
              </Button>
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">
              Waiting for the owner or a collaborator to approve.
            </p>
          )}
          <ErrorText error={approve.error ?? dismiss.error} />
        </div>
      ))}
    </div>
  );
}

function UsagePill({ usage }: { usage: ContextUsage | null }) {
  if (!usage || (usage.used <= 0 && usage.size <= 0)) return null;
  const pct =
    usage.size > 0
      ? Math.min(100, Math.round((usage.used / usage.size) * 100))
      : null;
  const label =
    usage.size > 0
      ? `${formatTokens(usage.used)} / ${formatTokens(usage.size)}`
      : `${formatTokens(usage.used)} tokens`;
  return (
    <span
      title={
        pct !== null
          ? `Context window: ${usage.used.toLocaleString()} / ${usage.size.toLocaleString()} tokens (${pct}%)${pct >= 80 ? '. Nearly full: /compact summarizes earlier messages to free it.' : ''}`
          : `Tokens used: ${usage.used.toLocaleString()}`
      }
      className={cn(
        'shrink-0 tabular-nums text-xs text-muted-foreground',
        pct !== null && pct >= 80 && 'text-warning',
      )}
    >
      {label}
    </span>
  );
}

/** The text a /compact sends: the command itself when the harness compacts
 * natively, else a request to summarize (the best a harness without
 * compaction can do). */
function compactPrompt(note: string, native: boolean): string {
  if (native) return note ? `/compact ${note}` : '/compact';
  return note
    ? `Please summarize and compact the conversation context. Focus on: ${note}`
    : 'Please summarize and compact the conversation context so we can continue cleanly.';
}

/** The advertised commands, if they are from the harness the session runs on
 * now (a thread can switch harnesses). */
function harnessCommands(
  c: HarnessCommands | null,
  harness?: string,
): HarnessCommand[] | undefined {
  if (!c) return undefined;
  if (c.harness && harness && c.harness !== harness) return undefined;
  return c.list;
}

function SessionComposer({
  sessionId,
  agentId,
  cwd,
  running,
  sleeping,
  offline,
  meta,
  usage,
  queuedMessages,
  onQueueMutated,
  sentHistory,
  onSent,
  onTypingChange,
  commands,
}: {
  sessionId: string;
  agentId?: string;
  cwd?: string;
  running: boolean;
  sleeping: boolean;
  offline: boolean;
  meta?: ReactNode;
  usage?: ContextUsage | null;
  /** Slash commands the harness advertises; /compact goes to it natively. */
  commands?: HarnessCommand[];
  queuedMessages: QueuedMessage[];
  onQueueMutated: () => void;
  sentHistory: string[];
  onSent: () => void;
  onTypingChange?: (typing: boolean) => void;
}) {
  const qc = useQueryClient();
  const [text, setText] = useDraft(sessionId);
  const typingTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const handleTextChange = (next: string) => {
    setText(next);
    if (!onTypingChange) return;
    clearTimeout(typingTimer.current);
    if (next.trim().length > 0) {
      onTypingChange(true);
      typingTimer.current = setTimeout(() => onTypingChange(false), 3000);
    } else {
      onTypingChange(false);
    }
  };
  useEffect(() => () => clearTimeout(typingTimer.current), []);
  const att = useAttachments(sessionId, agentId);
  const ctx = useComposerContext(sessionId);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<Error | null>(null);
  const [sideChat, setSideChat] = useState<Session | null>(null);
  const [commandNote, setCommandNote] = useState<string | null>(null);
  const path = { params: { path: { sessionId } } };

  const invalidateQueue = () => {
    onQueueMutated();
    return qc.invalidateQueries({
      queryKey: sessionQueueQuery(sessionId).queryKey,
    });
  };

  const send = useMutation({
    mutationFn: (v: { text: string; images: Attachment[] }) =>
      unwrap(
        api.POST('/sessions/{sessionId}/prompt', {
          ...path,
          body: {
            text: v.text,
            ...(v.images.length && { images: toImagePayload(v.images) }),
          },
        }),
      ),
    onSuccess: () => {
      setText('');
      att.clear();
      ctx.clear();
      onSent();
    },
  });

  const enqueue = useMutation({
    mutationFn: (v: { text: string; images: Attachment[]; steer: boolean }) =>
      unwrap(
        api.POST('/sessions/{sessionId}/queue', {
          ...path,
          body: {
            text: v.text,
            steer: v.steer,
            ...(v.images.length && { images: toImagePayload(v.images) }),
          },
        }),
      ),
    onSuccess: () => {
      setText('');
      att.clear();
      ctx.clear();
      void invalidateQueue();
      onSent();
    },
  });

  const sendQueuedNow = useMutation({
    mutationFn: (messageId: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/queue/{messageId}/send-now', {
          params: { path: { sessionId, messageId } },
        }),
      ),
    onSuccess: () => void invalidateQueue(),
  });

  const deleteQueued = useMutation({
    mutationFn: (messageId: string) =>
      unwrap(
        api.DELETE('/sessions/{sessionId}/queue/{messageId}', {
          params: { path: { sessionId, messageId } },
        }),
      ),
    onSuccess: () => void invalidateQueue(),
  });

  const startSide = useMutation({
    mutationFn: (question: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/side-chats', {
          ...path,
          body: {
            ...(question && {
              text: question,
              title: question.slice(0, 60),
            }),
          },
        }),
      ),
    onSuccess: (created) => {
      setText('');
      att.clear();
      ctx.clear();
      setSideChat(created);
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
  });

  const setPlanMode = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/sessions/{sessionId}/settings', {
          ...path,
          body: { permissionMode: 'plan' },
        }),
      ),
    onSuccess: () => {
      setCommandNote('Switched permission mode to Plan');
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
  });

  const cancel = useMutation({
    mutationFn: () => unwrap(api.POST('/sessions/{sessionId}/cancel', path)),
  });

  const openModelPicker = () => {
    document
      .querySelector<HTMLButtonElement>('[data-model-picker-trigger="true"]')
      ?.click();
  };

  const nativeCompact = !!commands?.some((c) => c.name === 'compact');

  const handleSlashMenuPick = (command: string) => {
    setCommandNote(null);
    switch (command) {
      case 'clear':
        setText('');
        att.clear();
        ctx.clear();
        setUploadError(null);
        return;
      case 'model':
        openModelPicker();
        return;
      case 'plan':
        setPlanMode.mutate();
        return;
      case 'compact': {
        const promptText = compactPrompt('', nativeCompact);
        if (running) {
          enqueue.mutate({ text: promptText, images: [], steer: false });
        } else {
          send.mutate({ text: promptText, images: [] });
        }
        return;
      }
    }
  };

  const handleEditQueued = (msg: QueuedMessage) => {
    if (text.trim()) pushStash(text, sessionId);
    setText(msg.text);
    deleteQueued.mutate(msg.id);
  };

  const handleEditLatestQueued = () => {
    const latest = queuedMessages[queuedMessages.length - 1];
    if (latest) handleEditQueued(latest);
  };

  const handleInlineLargePaste = (f: FileAttachment) => {
    if (!f.pasteText) return;
    setText(text ? `${text}\n${f.pasteText}` : f.pasteText);
    att.removeFile(f.id);
  };

  const handleSubmit = async (opts?: ComposerSubmitOptions) => {
    setUploadError(null);
    setCommandNote(null);
    const trimmed = text.trim();
    const slash = parseSlashCommand(trimmed);
    if (slash) {
      if (slash.command === 'clear') {
        handleSlashMenuPick('clear');
        return;
      }
      if (slash.command === 'model') {
        setText('');
        openModelPicker();
        return;
      }
      if (slash.command === 'plan') {
        setText('');
        setPlanMode.mutate();
        return;
      }
      if (slash.command === 'side' || slash.command === 'btw') {
        startSide.mutate(slash.question);
        return;
      }
    }

    let promptBody = trimmed;
    if (slash?.command === 'compact') {
      promptBody = compactPrompt(slash.note, nativeCompact);
    } else if (slash?.command === 'goal' && slash.criteria) {
      promptBody = `Goal: ${slash.criteria}\n\nWork thoroughly and verify all completion criteria before finishing.`;
    }

    let uploadedChips: ComposerContextChip[] = [];
    if (att.files.length > 0 && agentId) {
      setUploading(true);
      try {
        const uploaded = await uploadFileAttachments(agentId, att.files);
        uploadedChips = uploaded.map((u) => ({
          id: `uploaded:${u.id}`,
          kind: 'file',
          path: `${AGENT_HOME}/${u.path}`,
          label: u.name,
          size: u.size,
        }));
      } catch (e) {
        setUploadError(
          e instanceof Error ? e : new Error('Could not upload attachment'),
        );
        return;
      } finally {
        setUploading(false);
      }
    }

    const finalText = serializeComposerContext(
      [...ctx.chips, ...uploadedChips],
      promptBody,
    );
    if (!finalText && att.items.length === 0) return;

    const mode = opts?.mode ?? (running ? 'queue' : 'send');
    if (running || mode === 'queue' || mode === 'steer') {
      enqueue.mutate({
        text: finalText,
        images: att.items,
        steer: mode === 'steer',
      });
    } else {
      send.mutate({ text: finalText, images: att.items });
    }
  };

  const err =
    uploadError ??
    send.error ??
    enqueue.error ??
    sendQueuedNow.error ??
    deleteQueued.error ??
    startSide.error ??
    setPlanMode.error ??
    cancel.error;

  return (
    <div className="grid gap-2">
      <ErrorText error={err} />
      {commandNote && (
        <div
          role="status"
          className="flex items-center justify-between gap-2 rounded-xl border bg-card/80 px-3 py-1.5 text-xs text-muted-foreground"
        >
          <span>{commandNote}</span>
          <button
            type="button"
            aria-label="Dismiss notice"
            onClick={() => setCommandNote(null)}
            className="rounded p-0.5 hover:text-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>
      )}
      {sideChat && (
        <div
          role="status"
          data-testid="side-chat-banner"
          className="flex items-center justify-between gap-2 rounded-xl border bg-card/80 px-3 py-1.5 text-xs"
        >
          <span className="flex min-w-0 items-center gap-1.5 text-foreground">
            <MessageSquare
              className="size-3.5 shrink-0 text-info"
              aria-hidden
            />
            <span className="truncate">
              Side chat started: {sideChat.title || 'Side chat'}
            </span>
          </span>
          <div className="flex shrink-0 items-center gap-1.5">
            {sideChat.agentId && (
              <Link
                to="/a/$agentId"
                params={{ agentId: sideChat.agentId }}
                search={{ s: sideChat.id }}
                className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-0.5 font-medium text-foreground hover:bg-accent"
              >
                Open side chat
                <ArrowUpRight className="size-3" aria-hidden />
              </Link>
            )}
            <button
              type="button"
              aria-label="Dismiss side chat notice"
              onClick={() => setSideChat(null)}
              className="rounded p-0.5 text-muted-foreground hover:text-foreground"
            >
              <X className="size-3.5" />
            </button>
          </div>
        </div>
      )}
      <QueuedMessages
        messages={queuedMessages}
        busy={sendQueuedNow.isPending || deleteQueued.isPending}
        onSendNow={(id) => sendQueuedNow.mutate(id)}
        onEdit={handleEditQueued}
        onRemove={(id) => deleteQueued.mutate(id)}
      />
      <Composer
        value={text}
        onChange={handleTextChange}
        running={running}
        busy={
          uploading ||
          send.isPending ||
          enqueue.isPending ||
          startSide.isPending ||
          cancel.isPending
        }
        disabled={offline}
        agentId={agentId}
        cwd={cwd}
        sessionId={sessionId}
        attachments={att.items}
        fileAttachments={att.files}
        contextChips={ctx.chips}
        attachError={att.error}
        onAttach={att.add}
        onRemoveAttachment={att.remove}
        onRemoveFileAttachment={att.removeFile}
        onLargePaste={(pasted) => void att.addLargePaste(pasted)}
        onInlineLargePaste={handleInlineLargePaste}
        onAddContextChip={ctx.add}
        onRemoveContextChip={ctx.remove}
        onSlashCommand={handleSlashMenuPick}
        harnessCommands={commands}
        onEditLatestQueued={
          queuedMessages.length > 0 ? handleEditLatestQueued : undefined
        }
        sentHistory={sentHistory}
        onSubmit={(opts) => void handleSubmit(opts)}
        onStop={() => cancel.mutate()}
        meta={
          meta || usage ? (
            <div className="flex min-w-0 items-center gap-2">
              {meta}
              <UsagePill usage={usage ?? null} />
            </div>
          ) : undefined
        }
        placeholder={
          sleeping
            ? 'Send a message to wake the agent…'
            : DEFAULT_COMPOSER_PLACEHOLDER
        }
      />
    </div>
  );
}

function ReconnectIndicator() {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setVisible(true), 1000);
    return () => clearTimeout(timer);
  }, []);

  if (!visible) return null;
  return (
    <p className="material pointer-events-none absolute right-4 bottom-full mb-2 flex items-center gap-2 rounded-full px-3 py-1.5 text-xs text-muted-foreground shadow-sm md:right-8">
      <Loader2 className="size-3 animate-spin" aria-hidden />
      Reconnecting…
    </p>
  );
}

export default function ChatView({
  sessionId,
  agentId,
  session,
  subthreads,
  canUse,
  initialRunning = false,
  agentState,
  composerMeta,
  composerFooter,
  notice,
  compact,
  onOpenFile,
  onOpenSubthread,
  onOpenSubthreadInMain,
}: {
  sessionId: string;
  agentId?: string;
  /** Session metadata (used for worktree rewind option and cwd file search). */
  session?: Session;
  /** Child sub-threads of this session, for live running state and titles. */
  subthreads?: Session[];
  canUse: boolean;
  agentState?: SandboxState;
  initialRunning?: boolean;
  /** Harness/model line shown inside the composer. */
  composerMeta?: ReactNode;
  /** A quiet line under the composer, e.g. the thread's git branch. */
  composerFooter?: ReactNode;
  /** Agent state banner shown right above the composer. */
  notice?: ReactNode;
  /** Narrow layout, e.g. in the side panel. */
  compact?: boolean;
  /** Makes file links in replies open in the file viewer. */
  onOpenFile?: OpenFile;
} & ThreadOpeners) {
  const qc = useQueryClient();
  const me = useQuery(meQuery);
  const [liveQueue, setLiveQueue] = useState<{
    sessionId: string;
    messages: QueuedMessage[];
  } | null>(null);
  const handleQueueUpdated = useCallback(
    (messages: QueuedMessage[]) => {
      setLiveQueue({ sessionId, messages });
      void qc.cancelQueries({
        queryKey: sessionQueueQuery(sessionId).queryKey,
      });
      qc.setQueryData(sessionQueueQuery(sessionId).queryKey, messages);
    },
    [qc, sessionId],
  );
  const handleGuestRequest = useCallback(
    (req: GuestRequest) => {
      qc.setQueryData<GuestRequest[]>(
        sessionGuestRequestsQuery(sessionId).queryKey,
        (prev) => {
          const list = prev ?? [];
          const exists = list.some((r) => r.id === req.id);
          return exists
            ? list.map((r) => (r.id === req.id ? req : r))
            : [...list, req];
        },
      );
    },
    [qc, sessionId],
  );
  const handleReviewCommentsUpdated = useCallback(
    (comments: SessionReviewComment[]) => {
      qc.setQueryData(sessionReviewCommentsQuery(sessionId).queryKey, comments);
    },
    [qc, sessionId],
  );
  const {
    state,
    running,
    connected,
    hydrated,
    hasMore,
    loadingOlder,
    loadOlder,
    viewers,
    reload,
    sendPresence,
  } = useSessionStream(sessionId, initialRunning, handleQueueUpdated, {
    onTurnEnd: () => {
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: modelsQuery(agentId).queryKey,
        });
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
    onRetry: () => {
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
    onGuestRequest: handleGuestRequest,
    onReviewCommentsUpdated: handleReviewCommentsUpdated,
  });

  // Stabilize callback props so memoized chat rows and Markdown never re-render
  // when parent wrappers pass fresh inline closures.
  const openFileRef = useRef(onOpenFile);
  const openSubthreadRef = useRef(onOpenSubthread);
  const openSubthreadInMainRef = useRef(onOpenSubthreadInMain);
  useEffect(() => {
    openFileRef.current = onOpenFile;
    openSubthreadRef.current = onOpenSubthread;
    openSubthreadInMainRef.current = onOpenSubthreadInMain;
  }, [onOpenFile, onOpenSubthread, onOpenSubthreadInMain]);
  const hasOpenFile = Boolean(onOpenFile);
  const stableOpenFile = useMemo<OpenFile | undefined>(
    () =>
      hasOpenFile
        ? (path, line) => openFileRef.current?.(path, line)
        : undefined,
    [hasOpenFile],
  );
  const hasOpenSubthread = Boolean(onOpenSubthread);
  const stableOpenSubthread = useMemo(
    () =>
      hasOpenSubthread
        ? (id: string) => openSubthreadRef.current?.(id)
        : undefined,
    [hasOpenSubthread],
  );
  const hasOpenSubthreadInMain = Boolean(onOpenSubthreadInMain);
  const stableOpenSubthreadInMain = useMemo(
    () =>
      hasOpenSubthreadInMain
        ? (id: string) => openSubthreadInMainRef.current?.(id)
        : undefined,
    [hasOpenSubthreadInMain],
  );

  useEffect(() => {
    const onActivity = (ev: Event) => {
      const detail = (ev as CustomEvent<{ activity?: string }>).detail;
      if (
        detail?.activity === 'typing' ||
        detail?.activity === 'viewing_diff' ||
        detail?.activity === 'idle'
      ) {
        sendPresence(detail.activity);
      }
    };
    globalThis.addEventListener?.('agenthold:presence-activity', onActivity);
    return () =>
      globalThis.removeEventListener?.(
        'agenthold:presence-activity',
        onActivity,
      );
  }, [sendPresence]);
  const guestRequestsQ = useQuery(sessionGuestRequestsQuery(sessionId));
  const queueQ = useQuery({
    ...sessionQueueQuery(sessionId),
    enabled: canUse,
  });
  const queuedMessages =
    liveQueue?.sessionId === sessionId
      ? liveQueue.messages
      : (queueQ.data ?? []);
  const subthreadStates = useMemo(
    () =>
      state.items
        .filter((i) => i.kind === 'subthread')
        .map((i) => `${i.sessionId}:${i.status}`)
        .join(','),
    [state.items],
  );
  useEffect(() => {
    if (agentId && subthreadStates) {
      void qc.invalidateQueries({ queryKey: ['agents', agentId, 'sessions'] });
    }
  }, [agentId, subthreadStates, qc]);

  const groups = useMemo(() => groupItems(state.items), [state.items]);
  const [visibleCount, setVisibleCount] = useState(INITIAL_VISIBLE_GROUPS);
  const hiddenLocalCount = Math.max(0, groups.length - visibleCount);
  const visibleGroups = useMemo(
    () => (hiddenLocalCount > 0 ? groups.slice(hiddenLocalCount) : groups),
    [groups, hiddenLocalCount],
  );
  const hasEarlier = hiddenLocalCount > 0 || hasMore;

  const containerRef = useRef<HTMLDivElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const lastScrollTop = useRef(0);
  const prependAnchorRef = useRef<{
    scrollHeight: number;
    scrollTop: number;
  } | null>(null);
  const [atBottom, setAtBottom] = useState(true);
  const pinToBottom = useCallback((el: HTMLDivElement) => {
    el.scrollTop = Math.max(0, el.scrollHeight - el.clientHeight);
    lastScrollTop.current = el.scrollTop;
  }, []);

  // Position at the bottom synchronously before paint on initial load / new
  // messages, or preserve exact scroll position when prepending older history.
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const anchor = prependAnchorRef.current;
    if (anchor) {
      prependAnchorRef.current = null;
      const delta = el.scrollHeight - anchor.scrollHeight;
      if (delta > 0) {
        el.scrollTop = anchor.scrollTop + delta;
      }
      return;
    }
    if (stick.current) pinToBottom(el);
  }, [visibleGroups, state.plan, running, pinToBottom]);

  // Keep the latest message pinned above the composer when the viewport
  // shrinks (e.g. mobile keyboard opening) or content grows (images/cards).
  useEffect(() => {
    const el = scroller.current;
    const content = contentRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => {
      if (stick.current && !prependAnchorRef.current) {
        pinToBottom(el);
      }
    });
    ro.observe(el);
    if (content) ro.observe(content);
    return () => ro.disconnect();
  }, [pinToBottom]);

  const revealOlder = useCallback(() => {
    const el = scroller.current;
    if (hiddenLocalCount > 0) {
      if (el) {
        prependAnchorRef.current = {
          scrollHeight: el.scrollHeight,
          scrollTop: el.scrollTop,
        };
      }
      setVisibleCount((c) => c + REVEAL_GROUP_STEP);
      return;
    }
    if (hasMore && !loadingOlder) {
      void loadOlder(() => {
        const cur = scroller.current;
        if (cur) {
          prependAnchorRef.current = {
            scrollHeight: cur.scrollHeight,
            scrollTop: cur.scrollTop,
          };
        }
        // Expand the local window so newly prepended history renders immediately.
        setVisibleCount((c) => c + REVEAL_GROUP_STEP);
      });
    }
  }, [hiddenLocalCount, hasMore, loadingOlder, loadOlder]);

  const toBottom = () => {
    const el = scroller.current;
    stick.current = true;
    setAtBottom(true);
    if (el) pinToBottom(el);
  };

  const hasWorktree =
    Boolean(session?.project && !session.project.direct) ||
    Boolean(session?.git?.branch);

  const handleRewound = useCallback(
    (promptText: string) => {
      setDraft(sessionId, promptText);
      reload();
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
    [sessionId, reload, agentId, qc],
  );

  const sentHistory = useMemo(
    () =>
      state.items
        .filter((i) => i.kind === 'user' && i.text.trim().length > 0)
        .map((i) => (i as Extract<ChatItem, { kind: 'user' }>).text),
    [state.items],
  );

  const subthreadById = useMemo(() => {
    if (!subthreads?.length) return undefined;
    return new Map(subthreads.map((s) => [s.id, s]));
  }, [subthreads]);

  const last = state.items[state.items.length - 1];
  const awaitingPermission =
    last?.kind === 'permission' && !last.resolved && running;
  let activeRetry: {
    attempt: number;
    maxAttempts: number;
    status: 'waiting' | 'retrying';
  } | null = null;
  let settledRetryAttempt = 0;
  if (running) {
    for (let i = state.items.length - 1; i >= 0; i--) {
      const it = state.items[i];
      if (it.kind === 'user' || it.kind === 'turn_end') break;
      if (it.kind === 'retry') {
        if (it.status === 'waiting' || it.status === 'retrying') {
          activeRetry = {
            attempt: it.attempt,
            maxAttempts: it.maxAttempts,
            status: it.status,
          };
        } else {
          settledRetryAttempt = Math.max(settledRetryAttempt, it.attempt);
        }
        break;
      }
    }
    if (
      !activeRetry &&
      session?.retry &&
      session.retry.attempt > settledRetryAttempt
    ) {
      activeRetry = {
        attempt: session.retry.attempt,
        maxAttempts: session.retry.maxAttempts,
        status: session.retry.status,
      };
    }
  }

  return (
    <div ref={containerRef} className="relative flex min-h-0 flex-1 flex-col">
      <QuoteSelectionPopover
        sessionId={sessionId}
        containerRef={containerRef}
        enabled={canUse}
      />
      <div
        className={cn(
          'pointer-events-none absolute inset-x-0 top-2 z-10 mx-auto hidden w-full max-w-3xl justify-end px-4 md:flex md:px-8',
          compact && 'md:hidden',
        )}
      >
        <div className="pointer-events-auto">
          <Presence viewers={viewers} myId={me.data?.user.id} />
        </div>
      </div>
      <div
        ref={scroller}
        data-testid="chat-scroll"
        onScroll={(e) => {
          const el = e.currentTarget;
          const bottom = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
          // A queued scroll event can arrive after the viewport or content
          // resizes. Keep following the tail unless the scroll actually moved up.
          if (
            stick.current &&
            !bottom &&
            el.scrollTop >= lastScrollTop.current
          ) {
            pinToBottom(el);
            return;
          }
          lastScrollTop.current = el.scrollTop;
          stick.current = bottom;
          if (bottom !== atBottom) setAtBottom(bottom);
          const scrollable = el.scrollHeight > el.clientHeight + 20;
          if (
            scrollable &&
            !bottom &&
            el.scrollTop < LOAD_OLDER_THRESHOLD_PX &&
            hasEarlier
          ) {
            revealOlder();
          }
        }}
        className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain [overflow-anchor:none]"
      >
        <div
          ref={contentRef}
          className={cn(
            'mx-auto flex w-full max-w-3xl flex-col gap-4 pt-6 pr-[max(1rem,var(--safe-right))] pb-10 pl-[max(1rem,var(--safe-left))] md:px-8',
            compact && 'px-3 pt-4 pb-6 md:px-4',
          )}
        >
          {hasEarlier && (
            <div className="flex justify-center">
              <button
                type="button"
                disabled={loadingOlder}
                onClick={revealOlder}
                className="pressable inline-flex items-center gap-1.5 rounded-full border border-border bg-card/70 px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-hover hover:text-foreground disabled:opacity-60"
              >
                {loadingOlder && (
                  <Loader2 className="size-3 animate-spin" aria-hidden />
                )}
                {loadingOlder
                  ? 'Loading earlier messages…'
                  : 'Load earlier messages'}
              </button>
            </div>
          )}
          {state.items.length === 0 && !running && (
            <p className="py-16 text-center text-sm text-muted-foreground">
              {hydrated ? 'No messages yet.' : 'Loading conversation…'}
            </p>
          )}
          {visibleGroups.map((g, i) =>
            g.kind === 'work' ? (
              <WorkGroup
                key={`w-${g.items[0].seq}`}
                items={g.items}
                live={running && i === visibleGroups.length - 1}
                sessionId={sessionId}
                canUse={canUse}
                running={running}
              />
            ) : (
              <Item
                key={`${g.item.kind}-${g.item.seq}`}
                item={g.item}
                sessionId={sessionId}
                canUse={canUse}
                running={running}
                hasWorktree={hasWorktree}
                onRewound={handleRewound}
                myName={me.data?.user.name}
                liveSubthread={
                  g.item.kind === 'subthread'
                    ? subthreadById?.get(g.item.sessionId)
                    : undefined
                }
                onOpenFile={stableOpenFile}
                onOpenSubthread={stableOpenSubthread}
                onOpenSubthreadInMain={stableOpenSubthreadInMain}
              />
            ),
          )}
          {state.plan && state.plan.length > 0 && <Plan entries={state.plan} />}
          {!running && session?.backgroundTasks && (
            <BackgroundTasksStatus tasks={session.backgroundTasks} />
          )}
          {running && (
            <WorkingStatus
              since={state.turnStartedAt}
              tone={activeRetry ? 'warning' : 'info'}
              label={
                activeRetry
                  ? activeRetry.status === 'waiting'
                    ? `Retrying (${activeRetry.attempt}/${activeRetry.maxAttempts})…`
                    : `Retrying (${activeRetry.attempt}/${activeRetry.maxAttempts})`
                  : agentState === 'sleeping' || agentState === 'starting'
                    ? 'Waking the agent…'
                    : awaitingPermission
                      ? 'Waiting for approval'
                      : 'Working'
              }
            />
          )}
        </div>
      </div>

      <div
        className={cn(
          'scroll-edge-b relative z-10 mx-auto w-full max-w-3xl shrink-0 pr-[max(1rem,var(--safe-right))] pb-[max(0.75rem,var(--safe-bottom-trim))] pl-[max(1rem,var(--safe-left))] [[data-keyboard-open=true]_&]:pb-2 md:px-8 md:pb-3',
          compact && 'px-3 pb-3 md:px-3 md:pb-3',
        )}
      >
        {!atBottom && (
          <button
            type="button"
            onClick={toBottom}
            aria-label="Scroll to latest"
            className="material materialize absolute -top-11 left-1/2 flex size-8 -translate-x-1/2 items-center justify-center rounded-full border border-border text-muted-foreground hover:text-foreground active:scale-95 starting:translate-y-2"
          >
            <ArrowDown className="size-4" />
          </button>
        )}
        {(!connected || !hydrated) && <ReconnectIndicator key={sessionId} />}
        {notice}
        <GuestRequestCards
          sessionId={sessionId}
          requests={guestRequestsQ.data ?? []}
          canUse={canUse}
        />
        {canUse ? (
          <SessionComposer
            sessionId={sessionId}
            agentId={agentId}
            cwd={session?.cwd}
            running={running}
            sleeping={agentState === 'sleeping'}
            offline={agentState === 'unreachable'}
            meta={composerMeta}
            usage={state.usage}
            commands={harnessCommands(state.commands, session?.harness)}
            queuedMessages={queuedMessages}
            onQueueMutated={() => setLiveQueue(null)}
            sentHistory={sentHistory}
            onSent={() => {
              sendPresence('idle');
              toBottom();
            }}
            onTypingChange={(typing) =>
              sendPresence(typing ? 'typing' : 'idle')
            }
          />
        ) : (
          <p className="rounded-xl border border-dashed border-border px-4 py-3 text-center text-sm text-muted-foreground">
            {session?.parentKind === 'claude_subagent'
              ? 'Read-only transcript'
              : 'You have read-only access to this session.'}
          </p>
        )}
        {composerFooter && (
          <div className="mt-1.5 empty:hidden [[data-keyboard-open=true]_&]:hidden md:block">
            {composerFooter}
          </div>
        )}
      </div>
    </div>
  );
}
