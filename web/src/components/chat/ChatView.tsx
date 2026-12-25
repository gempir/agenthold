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
  Brain,
  Check,
  CircleAlert,
  GitBranch,
  Loader2,
  PauseCircle,
  RotateCw,
  ShieldCheck,
  ShieldQuestion,
  Sparkles,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { setDraft } from '@/lib/drafts';
import {
  QuoteSelectionPopover,
  RewindAction,
} from '@/components/chat/MessageActions';
import {
  BackgroundTasksStatus,
  ChatNotice,
  CompactionMarker,
  PauseBanner,
  RetryBanner,
  WorkingStatus,
} from '@/components/chat/ChatStatus';
import { UserMessage } from '@/components/chat/UserMessage';
import {
  ToolCard,
  ToolKindIcon,
  toolSummary,
} from '@/components/chat/ToolCard';
import { CheckHarnessUpdates } from '@/components/chat/CheckHarnessUpdates';
import { ThreadViewSettings } from '@/components/chat/ThreadViewSettings';
import { useThreadViewPrefs } from '@/lib/threadViewPrefs';
import { HtmlRenderCard } from '@/components/chat/HtmlRenderCard';
import { McpAppCard } from '@/components/chat/McpAppCard';
import { useSessionStream } from '@/components/chat/useSessionStream';
import {
  harnessesQuery,
  meQuery,
  modelsQuery,
  sessionQueueQuery,
  sessionReviewCommentsQuery,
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
  type SubthreadItem,
  type Viewer,
} from '@/lib/session';
import { threadLinkHandlers } from '@/components/agent/panelTabs';
import Markdown, { type OpenFile } from '@/components/chat/Markdown';
import { cn } from '@/lib/utils';
import { Disclosure } from './Disclosure';
import { Plan } from './Plan';
import { SessionComposer, harnessCommands } from './SessionComposer';

const INITIAL_VISIBLE_GROUPS = 30;
const REVEAL_GROUP_STEP = 30;
const LOAD_OLDER_THRESHOLD_PX = 400;

function Thought({ text }: { text: string }) {
  const [prefs] = useThreadViewPrefs();
  const [choice, setChoice] = useState<boolean | null>(null);
  const open = choice ?? prefs.expandWork;
  return (
    <Disclosure
      label="Thinking"
      icon={<Brain className="size-3.5 shrink-0" aria-hidden />}
      open={open}
      onToggle={() => setChoice(!open)}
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

/** The latest line of a thought, without markdown emphasis. */
function thoughtLine(text: string): string {
  const lines = text
    .split('\n')
    .map((l) => l.replace(/[*_`#>]+/g, '').trim())
    .filter(Boolean);
  return lines.at(-1) ?? '';
}

/** One line for the step the agent is on: what a folded work row shows while it runs. */
function WorkStep({ item }: { item: ChatItem }) {
  const iconClass = 'size-3.5 shrink-0 text-subtle-foreground';
  let icon = <Sparkles className={iconClass} aria-hidden />;
  let text = '';
  let detail = '';
  if (item.kind === 'thought') {
    icon = <Brain className={iconClass} aria-hidden />;
    text = thoughtLine(item.text) || 'Thinking';
  } else if (item.kind === 'tool') {
    icon = (
      <ToolKindIcon kind={item.toolKind} className={iconClass} aria-hidden />
    );
    ({ title: text, detail } = toolSummary(item));
  }
  return (
    <span
      data-testid="work-step"
      className="flash-in flex min-w-0 items-center gap-1.5 text-muted-foreground"
    >
      {icon}
      <span className="min-w-0 truncate">
        {text}
        {detail && (
          <span className="ml-2 font-mono text-2xs text-subtle-foreground">
            {detail}
          </span>
        )}
      </span>
    </span>
  );
}

/** Consecutive tool calls and thoughts folded into one row: a tally, or the step the agent is on. */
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
  const [prefs] = useThreadViewPrefs();
  // null follows the thread view setting (folded by default).
  const [choice, setChoice] = useState<boolean | null>(null);
  const open = choice ?? prefs.expandWork;
  const lastTool = items.filter((item) => item.kind === 'tool').at(-1);
  const failed = lastTool?.status === 'failed';
  // Folded and running: show the step the agent is on instead of a tally.
  const step = live && !open ? items.at(-1) : undefined;
  return (
    <Disclosure
      label={
        <span
          className={cn(
            'flex min-w-0 items-center gap-1',
            live && 'pulse-slow',
          )}
        >
          {step ? (
            <WorkStep
              key={step.kind === 'tool' ? `t-${step.id}` : `s-${step.seq}`}
              item={step}
            />
          ) : (
            <span className="truncate text-subtle-foreground">
              {workSummary(items)}
            </span>
          )}
          {failed && !step && (
            <span className="shrink-0 text-destructive">· failed</span>
          )}
        </span>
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
        {status === 'running' && live?.paused ? (
          <span
            className="flex shrink-0 items-center gap-1 rounded-md border border-warning/30 bg-warning-soft px-2 py-0.5 text-2xs font-medium text-warning"
            title={`Paused: ${live.paused.reason}`}
          >
            <PauseCircle className="size-3" aria-hidden />
            Paused
          </span>
        ) : status === 'running' && live?.retry ? (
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
          sessionId={sessionId}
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
    case 'plan':
      return item.entries.length > 0 ? <Plan entries={item.entries} /> : null;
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
    case 'pause':
      return <PauseBanner item={item} />;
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
  agentName,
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
  /** Draws the agent's blob as the working indicator. */
  agentName?: string;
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
  }, [visibleGroups, running, pinToBottom]);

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

  let last: ChatItem | undefined;
  for (let i = state.items.length - 1; i >= 0; i--) {
    if (state.items[i].kind !== 'plan') {
      last = state.items[i];
      break;
    }
  }
  const lastVisibleGroup = visibleGroups[visibleGroups.length - 1];
  const lastLiveGroupIdx =
    lastVisibleGroup?.kind === 'item' && lastVisibleGroup.item.kind === 'plan'
      ? visibleGroups.length - 2
      : visibleGroups.length - 1;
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

  let activePause: { reason?: string } | null = null;
  let sawSettledPause = false;
  if (running) {
    for (let i = state.items.length - 1; i >= 0; i--) {
      const it = state.items[i];
      if (it.kind === 'user' || it.kind === 'turn_end') break;
      if (it.kind === 'pause') {
        if (it.status === 'paused') {
          activePause = { reason: it.reason };
        } else {
          sawSettledPause = true;
        }
        break;
      }
    }
    if (!activePause && !sawSettledPause && session?.paused) {
      activePause = { reason: session.paused.reason };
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
                live={running && i === lastLiveGroupIdx}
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
          {!running && session?.backgroundTasks && (
            <BackgroundTasksStatus tasks={session.backgroundTasks} />
          )}
          {running && (
            <WorkingStatus
              since={state.turnStartedAt}
              agentName={agentName}
              paused={!!activePause}
              tone={activePause || activeRetry ? 'warning' : 'info'}
              label={
                activePause
                  ? 'Paused · waiting for resources'
                  : activeRetry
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
        {canUse ? (
          <SessionComposer
            sessionId={sessionId}
            agentId={agentId}
            agentName={agentName}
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
        <div className="mt-1.5 flex min-w-0 items-center gap-2 [[data-keyboard-open=true]_&]:hidden md:flex">
          <div className="min-w-0 flex-1">{composerFooter}</div>
          {agentId && <CheckHarnessUpdates agentId={agentId} />}
          <ThreadViewSettings />
        </div>
      </div>
    </div>
  );
}
