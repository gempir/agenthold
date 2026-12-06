import { useCallback, useEffect, useId, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Link,
  useNavigate,
  useParams,
  useRouterState,
  useSearch,
} from '@tanstack/react-router';
import {
  AlarmClock,
  AlertCircle,
  AppWindow,
  Bell,
  Bot,
  Check,
  ChevronLeft,
  ChevronRight,
  Clock,
  HardDrive,
  Layers,
  Loader2,
  LogOut,
  Moon,
  MoreHorizontal,
  PenLine,
  Pencil,
  Pin,
  PinOff,
  Plus,
  Radar,
  RotateCw,
  Search,
  Settings,
  SquarePen,
  Sun,
  Undo2,
  UserRound,
  Users,
  Workflow,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  appsQuery,
  meQuery,
  modelsQuery,
  type Agent,
  type SessionGit,
} from '@/api/queries';
import { bytes, mib, vcpus } from '@/lib/overview';
import { ROLE_LABEL } from '@/lib/roles';
import { AgentStateDot } from '@/components/AgentStateBadge';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import { Avatar } from '@/components/Avatar';
import { HarnessIcon } from '@/components/HarnessIcon';
import { ErrorText } from '@/components/Spinner';
import { Menu, MenuItem, MenuSeparator } from '@/components/ui/menu';
import {
  readPref,
  useShell,
  writePref,
  type SidebarView,
} from '@/components/layout/shell';
import { useChatIndex, type ChatEntry } from '@/hooks/useChatIndex';
import { useJustFinished } from '@/hooks/useJustFinished';
import { useLogout } from '@/hooks/useLogout';
import { useRename } from '@/hooks/useRename';
import { UndoToast, type UndoAction } from '@/components/layout/UndoToast';
import { useSettle } from '@/hooks/useSettle';
import { getTheme, setTheme, type Theme } from '@/lib/theme';
import { prefetchSessionHistory } from '@/lib/sessionCache';
import { agentDraftKey, useDraft, useHasDraft } from '@/lib/drafts';
import { useDraftImages } from '@/lib/attachments';
import { effectiveModel, shortModelName } from '@/lib/models';
import { relTime, untilTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';

const SETTLED_PREVIEW = 10;
const SETTLED_PAGE = 50;
/** localStorage key (agenthold.<key>) of the Settled section's fold. */
export const SETTLED_OPEN_PREF = 'sidebar.settledOpen';
/** localStorage key (agenthold.<key>) of the Scheduled section's fold. */
export const SCHEDULED_OPEN_PREF = 'sidebar.scheduledOpen';

/** When the server continues an idle thread with its agent's scheduled
 * wake-up (a due one runs within seconds). */
export function scheduledWake(session: ChatEntry['session']) {
  if (session.snoozed || session.running || !session.wakesAt) return undefined;
  const at = new Date(session.wakesAt).getTime();
  return Number.isFinite(at) ? at : undefined;
}

/** The command palette's shortcut, as shown in the search field. */
const SEARCH_KEYS = /mac|iphone|ipad/i.test(
  globalThis.navigator?.platform ?? '',
)
  ? '⌘K'
  : 'Ctrl K';

/** Who may settle: whoever may send prompts to the agent. */
const canUse = (c: ChatEntry) =>
  c.agent.role === 'owner' || c.agent.role === 'shared';

const SNOOZE_OPTIONS = [
  { label: '1 hour', hours: 1 },
  { label: '3 hours', hours: 3 },
  { label: 'Tomorrow 9:00 AM', tomorrow: true },
  { label: 'Indefinitely', indefinite: true },
] as const;

export function Sidebar() {
  const me = useQuery(meQuery);
  const apps = useQuery(appsQuery);
  const index = useChatIndex();
  const params = useParams({ strict: false }) as {
    agentId?: string;
    appId?: string;
  };
  const search = useSearch({ strict: false }) as { s?: string };
  const { sidebarView: view, setSidebarView: setView } = useShell();
  const [query, setQuery] = useState('');
  const [settledLimit, setSettledLimit] = useState(SETTLED_PREVIEW);
  // Project groups are open unless folded here.
  const [foldedGroups, setFoldedGroups] = useState<Set<string>>(new Set());
  const [settledOpen, setSettledOpenState] = useState(
    () => readPref(SETTLED_OPEN_PREF, '1') === '1',
  );
  const [snoozedOpen, setSnoozedOpen] = useState(true);
  const [scheduledOpen, setScheduledOpenState] = useState(
    () => readPref(SCHEDULED_OPEN_PREF, '1') === '1',
  );
  const settle = useSettle();
  const qc = useQueryClient();
  const [undo, setUndo] = useState<UndoAction | null>(null);
  const closeUndo = useCallback(() => setUndo(null), []);
  const change = async (
    c: ChatEntry,
    action: 'pin' | 'unpin' | 'snooze' | 'unsnooze',
    until?: string,
    record = true,
  ) => {
    try {
      const params = { path: { sessionId: c.session.id } };
      const result =
        action === 'snooze'
          ? await unwrap(
              api.POST('/sessions/{sessionId}/snooze', {
                params,
                body: { until },
              }),
            )
          : await unwrap(
              api.POST(
                action === 'pin'
                  ? '/sessions/{sessionId}/pin'
                  : action === 'unpin'
                    ? '/sessions/{sessionId}/unpin'
                    : '/sessions/{sessionId}/unsnooze',
                { params },
              ),
            );
      qc.setQueryData<ChatEntry['session'][]>(
        ['agents', c.agent.id, 'sessions'],
        (list) => list?.map((s) => (s.id === result.id ? result : s)),
      );
      await qc.invalidateQueries({
        queryKey: ['agents', c.agent.id, 'sessions'],
      });
      if (record)
        setUndo({
          label: 'Thread updated',
          undo: () => {
            void change(
              c,
              action === 'pin'
                ? 'unpin'
                : action === 'unpin'
                  ? 'pin'
                  : c.session.snoozed
                    ? 'snooze'
                    : 'unsnooze',
              c.session.snoozedUntil,
              false,
            );
          },
        });
    } catch (error) {
      setActionError(error);
    }
  };
  const [actionError, setActionError] = useState<unknown>(null);
  const settleThread = (c: ChatEntry, value: boolean) =>
    settle.mutate(
      { session: c.session, settle: value },
      {
        onSuccess: () =>
          setUndo({
            label: value ? 'Thread settled' : 'Thread unsettled',
            undo: () => settle.mutate({ session: c.session, settle: !value }),
          }),
      },
    );

  const now = useNow(30_000);
  const done = useJustFinished(
    index.active.map((c) => c.session),
    search.s,
  );

  // Quietly warm the tails of the top active threads in the background so
  // switching threads (even without hovering, e.g. on touch or via Cmd+K) is instant.
  const warmKey = index.active
    .filter((c) => c.session.id !== search.s)
    .slice(0, 6)
    .map((c) => `${c.session.id}:${c.session.updatedAt}`)
    .join(',');
  useEffect(() => {
    if (!warmKey) return;
    if (typeof window === 'undefined' || 'Bun' in globalThis) return;
    const targets = warmKey.split(',').map((pair) => {
      const idx = pair.indexOf(':');
      return { id: pair.slice(0, idx), updatedAt: pair.slice(idx + 1) };
    });
    let cancelled = false;
    const run = async () => {
      for (let i = 0; i < targets.length && !cancelled; i += 2) {
        if (document.visibilityState === 'hidden') return;
        const batch = targets.slice(i, i + 2);
        await Promise.all(
          batch.map((t) =>
            prefetchSessionHistory(t.id, { updatedAt: t.updatedAt }),
          ),
        );
      }
    };
    const timer = window.setTimeout(() => void run(), 150);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [warmKey]);

  const setScheduledOpen = (o: boolean) => {
    setScheduledOpenState(o);
    writePref(SCHEDULED_OPEN_PREF, o ? '1' : '0');
  };
  const setSettledOpen = (o: boolean) => {
    setSettledOpenState(o);
    writePref(SETTLED_OPEN_PREF, o ? '1' : '0');
  };

  const q = query.trim().toLowerCase();
  const matches = (...xs: string[]) =>
    !q || xs.some((x) => x.toLowerCase().includes(q));

  const agents = index.agents.filter(({ agent }) =>
    matches(agent.name, agent.owner.name),
  );
  const threadMatches = ({ session, agent }: ChatEntry) =>
    matches(
      session.title,
      agent.name,
      session.git?.project ?? '',
      session.git?.branch ?? '',
      session.project?.name ?? '',
    );
  const allSnoozed = index.active.filter((c) => c.session.snoozed);
  const snoozed = allSnoozed.filter(threadMatches);
  // Threads whose agent scheduled a wake-up wait in their own section,
  // soonest first.
  const allScheduled = index.active
    .filter((c) => scheduledWake(c.session) !== undefined)
    .sort((a, b) => scheduledWake(a.session)! - scheduledWake(b.session)!);
  const scheduled = allScheduled.filter(threadMatches);
  const scheduledIds = new Set(allScheduled.map((c) => c.session.id));
  const active = index.active.filter(
    (c) =>
      !c.session.snoozed && !scheduledIds.has(c.session.id) && threadMatches(c),
  );
  const settled = index.settled.filter(threadMatches);
  // The compact sub-thread rows show one level. Keep deeper threads and
  // pinned threads at the top level so every thread remains visible.
  const activeById = new Map(active.map((c) => [c.session.id, c]));
  const parentOf = ({ session, agent }: ChatEntry) =>
    !session.pinnedAt && session.origin?.agentId === agent.id
      ? activeById.get(session.origin.sessionId)
      : undefined;
  const childrenByParent = new Map<string, ChatEntry[]>();
  const topActive: ChatEntry[] = [];
  for (const c of active) {
    const parent = parentOf(c);
    if (parent && !parentOf(parent)) {
      const parentId = parent.session.id;
      const list = childrenByParent.get(parentId) ?? [];
      list.push(c);
      childrenByParent.set(parentId, list);
    } else {
      topActive.push(c);
    }
  }
  topActive.sort(
    (a, b) =>
      Number(Boolean(b.session.pinnedAt)) - Number(Boolean(a.session.pinnedAt)),
  );
  for (const list of childrenByParent.values()) {
    list.sort((a, b) => a.session.createdAt.localeCompare(b.session.createdAt));
  }
  // Active threads group under their project, in order of first appearance.
  const groups: { name: string; chats: ChatEntry[] }[] = [];
  for (const c of topActive) {
    const name = gitOf(c.session)?.project || 'No project';
    let g = groups.find((x) => x.name === name);
    if (!g) groups.push((g = { name, chats: [] }));
    g.chats.push(c);
  }
  const toggleGroup = (name: string) =>
    setFoldedGroups((f) => {
      const n = new Set(f);
      if (!n.delete(name)) n.add(name);
      return n;
    });
  // A search looks into folded threads too.
  const showSnoozed = snoozedOpen || (!!q && snoozed.length > 0);
  const showScheduled = scheduledOpen || (!!q && scheduled.length > 0);
  const showSettled = settledOpen || (!!q && settled.length > 0);

  const renderThread = (c: ChatEntry) => (
    <li key={c.session.id}>
      <ThreadCard
        chat={c}
        subthreads={childrenByParent.get(c.session.id)}
        activeSessionId={search.s}
        now={now}
        active={search.s === c.session.id}
        done={done.has(c.session.id)}
        doneIds={done}
        me={me.data?.user.id}
        canManage={canUse(c)}
        onSettle={canUse(c) ? () => settleThread(c, true) : undefined}
        onTogglePin={
          canUse(c)
            ? () => void change(c, c.session.pinnedAt ? 'unpin' : 'pin')
            : undefined
        }
        onSnooze={
          canUse(c) ? (until) => void change(c, 'snooze', until) : undefined
        }
        onWake={canUse(c) ? () => void change(c, 'unsnooze') : undefined}
        settling={settle.isPending}
      />
    </li>
  );

  return (
    <nav
      aria-label="Sidebar"
      className="flex h-full w-full flex-col bg-sidebar pt-(--safe-top) pl-(--safe-left) text-sm [--edge-color:var(--sidebar)] [--edge-size:0.5rem]"
    >
      <div className="scroll-edge-t relative z-10 flex h-11 shrink-0 items-center gap-1 px-2.5">
        <Link
          to="/"
          aria-label="agenthold"
          title="agenthold"
          onClick={() => setView('threads')}
          className="pressable shrink-0 rounded-lg focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          <span
            aria-hidden
            className="flex size-8 items-center justify-center rounded-lg text-foreground hover:bg-hover"
          >
            <Layers className="size-4.5" />
          </span>
        </Link>
        <div className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-lg bg-hover px-2 text-muted-foreground transition-[background-color,box-shadow] focus-within:bg-selected focus-within:ring-3 focus-within:ring-ring/30 hover:bg-selected">
          <button
            type="button"
            aria-label="Open command palette"
            onClick={() => window.dispatchEvent(new Event('agenthold:search'))}
            className="cursor-pointer hover:text-foreground"
          >
            <Search className="size-3.5 shrink-0" aria-hidden />
          </button>
          <input
            type="search"
            aria-label="Search threads, agents and apps"
            placeholder="Search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="peer min-w-0 flex-1 bg-transparent text-base text-foreground placeholder:text-subtle-foreground focus:outline-none md:text-sm"
          />
          <kbd
            aria-hidden
            className="shrink-0 font-sans text-2xs text-subtle-foreground peer-focus:hidden max-md:hidden"
          >
            {SEARCH_KEYS}
          </kbd>
        </div>
        <NewThreadLink />
      </div>

      {view === 'threads' && (
        <>
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pt-1 pb-2">
            <ErrorText error={index.error ?? settle.error} />
            <ErrorText error={actionError} />
            <ul aria-label="Threads" className="grid grid-cols-1 gap-px">
              {index.agents.map(({ agent }) =>
                agent.role === 'owner' || agent.role === 'shared' ? (
                  <DraftRow key={agent.id} agent={agent} query={q} />
                ) : null,
              )}
              {topActive.length === 0 && (
                <li className="px-2.5 py-2 text-xs text-subtle-foreground">
                  No active threads.
                </li>
              )}
              {/* One project needs no foldable header: only threads of two or
                  more projects are grouped. */}
              {groups.length === 1 && groups[0].chats.map(renderThread)}
              {groups.length > 1 &&
                groups.map((g) => (
                  <li key={g.name}>
                    <ThreadSection
                      label={g.name}
                      count={g.chats.length}
                      open={!foldedGroups.has(g.name)}
                      onToggle={() => toggleGroup(g.name)}
                      unbounded
                    >
                      {g.chats.map(renderThread)}
                    </ThreadSection>
                  </li>
                ))}
            </ul>
          </div>

          {(allSnoozed.length > 0 ||
            allScheduled.length > 0 ||
            index.settled.length > 0) && (
            <div className="scroll-edge-b relative flex max-h-[55%] shrink-0 flex-col px-2 pb-1">
              {allSnoozed.length > 0 && (
                <ThreadSection
                  label="Snoozed"
                  count={q ? snoozed.length : allSnoozed.length}
                  open={showSnoozed}
                  onToggle={() => setSnoozedOpen(!showSnoozed)}
                >
                  {snoozed.length === 0 && (
                    <li className="px-2.5 py-1.5 text-xs text-subtle-foreground">
                      No matching snoozed threads.
                    </li>
                  )}
                  {snoozed.map(renderThread)}
                </ThreadSection>
              )}
              {allScheduled.length > 0 && (
                <ThreadSection
                  label="Scheduled"
                  count={q ? scheduled.length : allScheduled.length}
                  open={showScheduled}
                  onToggle={() => setScheduledOpen(!showScheduled)}
                >
                  {scheduled.length === 0 && (
                    <li className="px-2.5 py-1.5 text-xs text-subtle-foreground">
                      No matching scheduled threads.
                    </li>
                  )}
                  {scheduled.map(renderThread)}
                </ThreadSection>
              )}
              {index.settled.length > 0 && (
                <ThreadSection
                  label="Settled"
                  count={q ? settled.length : index.settled.length}
                  open={showSettled}
                  onToggle={() => setSettledOpen(!showSettled)}
                >
                  {settled.length === 0 && (
                    <li className="px-2.5 py-1.5 text-xs text-subtle-foreground">
                      No matching settled threads.
                    </li>
                  )}
                  {settled.slice(0, settledLimit).map((c) => (
                    <SettledRow
                      key={c.session.id}
                      chat={c}
                      now={now}
                      active={search.s === c.session.id}
                      onUnsettle={
                        canUse(c) ? () => settleThread(c, false) : undefined
                      }
                    />
                  ))}
                  {settled.length > settledLimit && (
                    <li>
                      <button
                        type="button"
                        onClick={() => setSettledLimit((l) => l + SETTLED_PAGE)}
                        className="cursor-pointer px-2.5 py-1 text-xs text-muted-foreground hover:text-foreground"
                      >
                        Show{' '}
                        {Math.min(settled.length - settledLimit, SETTLED_PAGE)}{' '}
                        more
                      </button>
                    </li>
                  )}
                </ThreadSection>
              )}
            </div>
          )}
        </>
      )}

      {view === 'agents' && (
        <AgentsSidebarView
          agents={agents}
          loading={index.loading}
          error={index.error}
          query={q}
          currentAgentId={params.agentId}
          onBack={() => setView('threads')}
        />
      )}

      {view === 'apps' && (
        <AppsSidebarView query={q} onBack={() => setView('threads')} />
      )}

      <UndoToast action={undo} onClose={closeUndo} />
      <Footer
        view={view}
        onView={setView}
        agentsCount={index.agents.length}
        appsCount={apps.data?.length ?? 0}
      />
    </nav>
  );
}

function DraftRow({ agent, query }: { agent: Agent; query: string }) {
  const draftKey = agentDraftKey(agent.id);
  const [text] = useDraft(draftKey);
  const images = useDraftImages(draftKey);
  const preview = text.trim().replace(/\s+/g, ' ') || images[0]?.name;
  if (
    !preview ||
    ![preview, agent.name, 'Draft'].some((value) =>
      value.toLowerCase().includes(query),
    )
  )
    return null;

  return (
    <li>
      <Link
        to="/new"
        search={{ agent: agent.id }}
        activeOptions={{ exact: true }}
        activeProps={{ className: 'bg-selected' }}
        title={`Draft · ${agent.name}`}
        className="flex min-w-0 items-center gap-2 rounded-lg px-2.5 py-1.5 hover:bg-hover"
      >
        <PenLine
          className="size-3.5 shrink-0 text-muted-foreground"
          aria-hidden
        />
        <span className="min-w-0 flex-1 truncate text-sm">{preview}</span>
        <span className="shrink-0 text-xs text-muted-foreground">Draft</span>
      </Link>
    </li>
  );
}

function ThreadSection({
  label,
  count,
  open,
  onToggle,
  unbounded,
  children,
}: {
  unbounded?: boolean;
  label: string;
  count: number;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  const listId = useId();
  return (
    <section className="flex min-h-0 flex-col">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={listId}
        onClick={onToggle}
        className="group flex h-7 w-full shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2.5 text-2xs font-medium text-subtle-foreground transition-colors hover:bg-hover hover:text-foreground"
      >
        <span>{label}</span>
        <span className="font-normal tabular-nums opacity-80">{count}</span>
        <ChevronRight
          aria-hidden
          className={cn(
            'ml-auto size-3.5 transition-[rotate] duration-300 ease-(--ease-spring)',
            open && 'rotate-90',
          )}
        />
      </button>
      <ul
        id={listId}
        aria-label={label + ' threads'}
        hidden={!open}
        className={cn(
          'space-y-px pb-1',
          !unbounded && 'max-h-[40vh] overflow-y-auto',
        )}
      >
        {open && children}
      </ul>
    </section>
  );
}

function AgentsSidebarView({
  agents,
  loading,
  error,
  query: q,
  currentAgentId,
  onBack,
}: {
  agents: ReturnType<typeof useChatIndex>['agents'];
  loading: boolean;
  error: unknown;
  query: string;
  currentAgentId?: string;
  onBack: () => void;
}) {
  const shell = useShell();
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 px-2">
        <button
          type="button"
          onClick={onBack}
          aria-label="Back to threads"
          className="pressable flex h-7 items-center gap-1 rounded-lg pr-2 pl-1 text-xs font-medium text-muted-foreground hover:bg-hover hover:text-foreground"
        >
          <ChevronLeft className="size-3.5" aria-hidden />
          <span>Agents</span>
        </button>
        <button
          type="button"
          onClick={shell.openNewAgent}
          aria-label="New agent"
          title="New agent"
          className="pressable ml-auto flex size-7 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground"
        >
          <Plus className="size-4" />
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-1">
        <ErrorText error={error} />
        <ul aria-label="Agents" className="grid grid-cols-1 gap-px">
          {loading && agents.length === 0 && <SkeletonRows n={3} />}
          {!loading && agents.length === 0 && (
            <li className="px-2.5 py-2 text-xs text-subtle-foreground">
              {q ? 'No matching agents.' : 'No agents yet.'}
            </li>
          )}
          {agents.map(({ agent }) => {
            const current = currentAgentId === agent.id;
            const move = agent.move;
            const pct =
              move && move.totalBytes > 0
                ? Math.min(
                    100,
                    Math.round((move.doneBytes / move.totalBytes) * 100),
                  )
                : 0;
            return (
              <li key={agent.id} className="group relative">
                <Link
                  to="/a/$agentId/settings"
                  params={{ agentId: agent.id }}
                  aria-current={current ? 'page' : undefined}
                  className={cn(
                    'flex flex-col rounded-lg py-1.5 pr-8 pl-2.5 transition-colors hover:bg-hover',
                    current && 'bg-selected',
                  )}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <AgentAvatar
                      name={agent.name}
                      state={agent.state}
                      className="size-5"
                    />
                    <span
                      className={cn('min-w-0 flex-1 truncate', 'font-medium')}
                    >
                      {agent.name}
                    </span>
                    {agent.diskUsage?.low && (
                      <HardDrive
                        className="size-3.5 shrink-0 text-warning"
                        aria-label="disk nearly full"
                      >
                        <title>Disk nearly full</title>
                      </HardDrive>
                    )}
                    {agent.role === 'shared' && (
                      <Users
                        className="size-3.5 shrink-0 text-subtle-foreground"
                        aria-label={`shared by ${agent.owner.name}`}
                      />
                    )}
                  </span>
                  <span className="truncate pl-7 text-2xs text-subtle-foreground">
                    {agentMeta(agent)}
                  </span>
                  {move && (
                    <span className="grid gap-1 pl-5">
                      <span className="truncate text-xs text-muted-foreground">
                        Moving to {move.toNodeName}
                        {move.state === 'copying' && ` · ${pct}%`}
                      </span>
                      <span
                        role="progressbar"
                        aria-label={`Moving ${agent.name}`}
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={pct}
                        className="h-1 overflow-hidden rounded-full bg-hover"
                      >
                        <span
                          className="block h-full bg-primary transition-[width]"
                          style={{ width: `${pct}%` }}
                        />
                      </span>
                    </span>
                  )}
                </Link>
                <Link
                  to="/a/$agentId"
                  params={{ agentId: agent.id }}
                  aria-label={`New thread with ${agent.name}`}
                  title="New thread"
                  className="absolute top-1.5 right-1 flex size-6 items-center justify-center rounded-md text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 hover:bg-selected hover:text-foreground focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
                >
                  <Plus className="size-3.5" />
                </Link>
              </li>
            );
          })}
        </ul>
      </div>
    </div>
  );
}

/** "2 vCPU · 4 GiB · 3.1 GiB disk · korriban": an agent's size and node. */
export function agentMeta(a: Agent): string {
  return [
    `${vcpus(a.cpus)} vCPU`,
    mib(a.memoryMb),
    a.diskBytes != null && `${bytes(a.diskBytes)} disk`,
    a.nodeName,
  ]
    .filter(Boolean)
    .join(' · ');
}

/** Apps: machines without a harness, reached at their URLs. */
function AppsSidebarView({
  query: q,
  onBack,
}: {
  query: string;
  onBack: () => void;
}) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const params = useParams({ strict: false }) as { appId?: string };
  const apps = useQuery(appsQuery);
  const create = useMutation({
    mutationFn: (name: string) => unwrap(api.POST('/apps', { body: { name } })),
    onSuccess: async (app) => {
      await qc.invalidateQueries({ queryKey: appsQuery.queryKey });
      await navigate({ to: '/apps/$appId', params: { appId: app.id } });
    },
  });
  const all = apps.data ?? [];
  const list = all.filter((a) => !q || a.name.toLowerCase().includes(q));
  const promptNewApp = () => {
    const name = globalThis.prompt?.('Name of the new app')?.trim();
    if (name) create.mutate(name);
  };
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 px-2">
        <button
          type="button"
          onClick={onBack}
          aria-label="Back to threads"
          className="pressable flex h-7 items-center gap-1 rounded-lg pr-2 pl-1 text-xs font-medium text-muted-foreground hover:bg-hover hover:text-foreground"
        >
          <ChevronLeft className="size-3.5" aria-hidden />
          <span>Apps</span>
        </button>
        <button
          type="button"
          disabled={create.isPending}
          onClick={promptNewApp}
          aria-label="New app"
          title="New app"
          className="pressable ml-auto flex size-7 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground disabled:opacity-50"
        >
          <Plus className="size-4" />
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-1">
        <ErrorText error={apps.error ?? create.error} />
        <ul aria-label="Apps" className="grid grid-cols-1 gap-0.5">
          {apps.isPending && <SkeletonRows n={3} />}
          {apps.isSuccess && list.length === 0 && (
            <li className="px-2.5 py-2 text-xs text-subtle-foreground">
              {q
                ? 'No matching apps.'
                : 'No apps yet. Agents create them with deploy_app.'}
            </li>
          )}
          {list.map((a) => (
            <li key={a.id}>
              <Link
                to="/apps/$appId"
                params={{ appId: a.id }}
                aria-current={params.appId === a.id ? 'page' : undefined}
                title={a.url || a.name}
                className={cn(
                  'grid grid-cols-1 rounded-lg px-2.5 py-1.5 transition-colors hover:bg-hover',
                  params.appId === a.id && 'bg-selected',
                )}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <AgentStateDot state={a.state} />
                  <span className="min-w-0 flex-1 truncate font-medium">
                    {a.name}
                  </span>
                </span>
                {a.url && (
                  <span className="truncate pl-5 text-2xs text-subtle-foreground">
                    {a.url.replace(/^https?:\/\//, '').replace(/\/$/, '')}
                  </span>
                )}
              </Link>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

/**
 * A thread row: crisp two-line layout with zero extra vertical gap, and an
 * inline hover/focus action strip (Pin, Settle / Wake, and More menu for Snooze)
 * anchored cleanly in the top-right slot where the timestamp lives.
 */
function ThreadCard({
  chat: { session, agent },
  subthreads,
  activeSessionId,
  now,
  active,
  done,
  doneIds,
  me,
  canManage,
  onSettle,
  onTogglePin,
  onSnooze,
  onWake,
  settling,
}: {
  chat: ChatEntry;
  subthreads?: ChatEntry[];
  activeSessionId?: string;
  now: number;
  active: boolean;
  done: boolean;
  doneIds: Set<string>;
  me?: string;
  canManage: boolean;
  onSettle?: () => void;
  onTogglePin?: () => void;
  onSnooze?: (until?: string) => void;
  onWake?: () => void;
  settling: boolean;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const rename = useRename();
  const title = session.title || 'New thread';
  const hasDraft = useHasDraft(session.id);
  const pinned = Boolean(session.pinnedAt);
  const by =
    session.origin != null
      ? session.origin.agentId === agent.id
        ? 'sub-thread'
        : `from ${session.origin.agentName}`
      : me && session.createdBy.id !== me
        ? `by ${session.createdBy.name}`
        : null;

  // Idle, but not finished: it has follow-ups queued or sub-threads still working.
  const waiting =
    (session.queuedCount ?? 0) > 0 ||
    Boolean(subthreads?.some((c) => c.session.running));

  // Idle, but tasks it left running (a monitor, a background shell, a
  // subagent) still work and will wake it.
  const tasks = session.running ? [] : (session.backgroundTasks ?? []);
  const watching = tasks.length > 0;

  const working = session.running || waiting || watching;
  // The agent's own color, so the spinner matches its blob.
  const tint = blobCss(blobFor(agent.name).colors[0]);

  // The model the thread works on, in the timer's quiet style.
  const catalog = useQuery({
    ...modelsQuery(
      agent.id,
      session.harness && session.harness !== agent.harness
        ? session.harness
        : undefined,
    ),
    enabled: canManage,
    staleTime: 5 * 60_000,
  }).data;
  const modelId = effectiveModel(
    catalog,
    session.model?.model || agent.model || '',
  );
  const modelLabel = modelId ? shortModelName(catalog, modelId) : '';

  const wakeAt = scheduledWake(session);
  const status = hasDraft ? (
    <span className="flex shrink-0 items-center gap-1 text-2xs font-medium text-warning">
      <PenLine className="size-3" aria-hidden />
      Draft
    </span>
  ) : session.running && session.retry ? (
    <span
      className="flex shrink-0 items-center gap-1 text-2xs font-medium text-warning tabular-nums"
      title={
        session.retry.reason
          ? `Retrying (${session.retry.attempt}/${session.retry.maxAttempts}): ${session.retry.reason}`
          : `Retrying (${session.retry.attempt}/${session.retry.maxAttempts})`
      }
    >
      <RotateCw className="size-3 animate-spin" aria-hidden />
      Retry {session.retry.attempt}/{session.retry.maxAttempts}
    </span>
  ) : watching ? (
    <span
      className="flex min-w-0 items-center gap-1 text-2xs font-medium text-info"
      title={tasks
        .map((t) => t.description?.trim() || 'Background task')
        .join('\n')}
    >
      <Radar className="size-3 shrink-0" aria-hidden />
      <span className="truncate">
        Watching
        {tasks[0]?.description?.trim()
          ? ` · ${tasks[0].description.trim()}`
          : ''}
        {tasks.length > 1 ? ` +${tasks.length - 1}` : ''}
      </span>
    </span>
  ) : wakeAt !== undefined ? (
    <span
      className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-info tabular-nums"
      title={`The agent continues at ${new Date(wakeAt).toLocaleTimeString()}`}
    >
      <AlarmClock className="size-3" aria-hidden />
      {untilTime(session.wakesAt!, now)}
    </span>
  ) : session.lastTurnFailed ? (
    <span className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-destructive">
      <AlertCircle className="size-3" aria-hidden />
      Failed
    </span>
  ) : done ? (
    <span className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-success">
      <Check className="size-3" aria-hidden />
      Done
    </span>
  ) : (
    <span className="shrink-0 text-2xs text-subtle-foreground/60 tabular-nums">
      {relTime(session.updatedAt, now)}
    </span>
  );

  const saveRename = (value: string) => {
    setRenaming(false);
    const next = value.trim();
    if (next && next !== session.title)
      rename.mutate({ session, title: next.slice(0, 200) });
  };

  const actionBtn =
    'pressable flex size-6 items-center justify-center rounded-[7px] text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50';

  return (
    <div>
      <div className={cn('group/thread relative', menuOpen && 'z-20')}>
        <Link
          to="/a/$agentId"
          params={{ agentId: agent.id }}
          search={{ s: session.id }}
          aria-current={active ? 'page' : undefined}
          onPointerEnter={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          onFocus={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          onPointerDown={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          className={cn(
            'grid grid-cols-1 gap-0.5 rounded-lg px-2.5 py-1.5 transition-colors group-hover/thread:bg-hover',
            active && 'bg-selected',
            menuOpen && 'bg-hover',
          )}
        >
          <span
            className={cn(
              'flex min-w-0 items-center gap-1.5 text-sm leading-5 font-medium text-foreground',
            )}
          >
            {pinned && (
              <Pin
                role="img"
                aria-label="Pinned"
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            {renaming ? (
              <input
                autoFocus
                aria-label="Thread title"
                defaultValue={session.title}
                maxLength={200}
                onFocus={(e) => e.currentTarget.select()}
                onClick={(e) => e.preventDefault()}
                onBlur={(e) => saveRename(e.currentTarget.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') saveRename(e.currentTarget.value);
                  if (e.key === 'Escape') setRenaming(false);
                }}
                className="min-w-0 flex-1 rounded border border-border bg-background px-1 py-0 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
            ) : (
              <span className="min-w-0 flex-1 truncate">{title}</span>
            )}
            {working && (
              <span className={cn('ml-1 flex shrink-0 items-center')}>
                <Loader2
                  role="img"
                  aria-label={
                    session.running
                      ? 'running'
                      : watching
                        ? 'watching in the background'
                        : 'waiting'
                  }
                  style={{ color: tint }}
                  className={cn(
                    'size-3.5 shrink-0',
                    session.running && 'animate-spin',
                    watching && 'animate-[spin_3s_linear_infinite]',
                  )}
                />
              </span>
            )}
          </span>
          <span
            className={cn(
              'flex h-4 min-w-0 items-center gap-1.5 text-2xs text-subtle-foreground',
              canManage &&
                (session.snoozed
                  ? 'group-has-[:focus-visible]/thread:pr-24 group-hover/thread:pr-24 [@media(hover:none)]:pr-24'
                  : 'group-has-[:focus-visible]/thread:pr-26 group-hover/thread:pr-26 [@media(hover:none)]:pr-9'),
              menuOpen && (session.snoozed ? 'pr-24' : 'pr-26'),
            )}
          >
            <AgentAvatar
              name={agent.name}
              state={agent.state}
              active={working}
              className="size-4"
            />
            {modelLabel && (
              <span
                className="max-w-[45%] min-w-0 shrink-0 truncate text-subtle-foreground/60"
                title={modelLabel}
              >
                {modelLabel}
              </span>
            )}
            {by && (
              <span className="max-w-[45%] min-w-0 shrink-0 truncate text-muted-foreground">
                {by}
              </span>
            )}
            {session.origin && <Bot className="size-3 shrink-0" aria-hidden />}
            {agent.role === 'shared' && (
              <Users
                className="size-3 shrink-0"
                aria-label={`shared by ${agent.owner.name}`}
              />
            )}
            <span
              className={cn(
                'ml-auto flex shrink-0 items-center',
                canManage &&
                  'group-has-[:focus-visible]/thread:hidden group-hover/thread:hidden',
                menuOpen && 'hidden',
              )}
            >
              {status}
            </span>
          </span>
        </Link>

        {canManage && (
          <div
            className={cn(
              'absolute top-[23px] right-0.5 flex items-center rounded-lg bg-popover p-px opacity-0 shadow-control transition-opacity duration-100 [@media(hover:none)]:bg-transparent [@media(hover:none)]:shadow-none group-has-[:focus-visible]/thread:opacity-100 group-hover/thread:opacity-100 [@media(hover:none)]:opacity-100',
              menuOpen && 'z-10 opacity-100',
            )}
          >
            {onTogglePin && (
              <button
                type="button"
                aria-label={pinned ? 'Unpin' : 'Pin'}
                title={pinned ? 'Unpin' : 'Pin'}
                onClick={onTogglePin}
                className={cn(
                  actionBtn,
                  !session.snoozed && '[@media(hover:none)]:hidden',
                  pinned && 'text-foreground',
                )}
              >
                {pinned ? (
                  <PinOff className="size-3" aria-hidden />
                ) : (
                  <Pin className="size-3" aria-hidden />
                )}
              </button>
            )}
            {session.snoozed ? (
              onWake && (
                <button
                  type="button"
                  aria-label="Wake"
                  title="Wake thread"
                  onClick={onWake}
                  className="pressable inline-flex h-6 items-center gap-1 rounded-[7px] px-1.5 text-2xs font-medium text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <Bell className="size-3" aria-hidden />
                  Wake
                </button>
              )
            ) : (
              <>
                <Menu
                  align="end"
                  onOpenChange={setMenuOpen}
                  trigger={({ open, toggle }) => (
                    <button
                      type="button"
                      className={cn(
                        actionBtn,
                        open && 'bg-selected text-foreground',
                      )}
                      aria-label={`Actions for ${title}`}
                      aria-haspopup="menu"
                      aria-expanded={open}
                      title="More actions"
                      onClick={toggle}
                    >
                      <MoreHorizontal className="size-3.5" aria-hidden />
                    </button>
                  )}
                >
                  {(close) => (
                    <>
                      {onTogglePin && (
                        <MenuItem
                          onClick={() => {
                            onTogglePin();
                            close();
                          }}
                        >
                          {pinned ? (
                            <PinOff
                              className="size-3.5 text-muted-foreground"
                              aria-hidden
                            />
                          ) : (
                            <Pin
                              className="size-3.5 text-muted-foreground"
                              aria-hidden
                            />
                          )}
                          {pinned ? 'Unpin' : 'Pin'}
                        </MenuItem>
                      )}
                      <MenuItem
                        onClick={() => {
                          setRenaming(true);
                          close();
                        }}
                      >
                        <Pencil
                          className="size-3.5 text-muted-foreground"
                          aria-hidden
                        />
                        Rename
                      </MenuItem>
                      {onSettle && (
                        <MenuItem
                          onClick={() => {
                            onSettle();
                            close();
                          }}
                        >
                          <Check
                            className="size-3.5 text-muted-foreground"
                            aria-hidden
                          />
                          Settle
                        </MenuItem>
                      )}
                      {onSnooze && (
                        <>
                          <MenuSeparator />
                          <span className="flex items-center gap-1.5 px-2 py-1 text-2xs font-medium text-subtle-foreground">
                            <Clock className="size-3" aria-hidden />
                            Snooze
                          </span>
                          {SNOOZE_OPTIONS.map((opt) => (
                            <MenuItem
                              key={opt.label}
                              className="pl-7.5"
                              onClick={() => {
                                if ('indefinite' in opt) {
                                  onSnooze(undefined);
                                } else if ('tomorrow' in opt) {
                                  const tomorrow = new Date();
                                  tomorrow.setDate(tomorrow.getDate() + 1);
                                  tomorrow.setHours(9, 0, 0, 0);
                                  onSnooze(tomorrow.toISOString());
                                } else {
                                  onSnooze(
                                    new Date(
                                      Date.now() + opt.hours * 3600000,
                                    ).toISOString(),
                                  );
                                }
                                close();
                              }}
                            >
                              {opt.label}
                            </MenuItem>
                          ))}
                        </>
                      )}
                    </>
                  )}
                </Menu>
                {onSettle && (
                  <button
                    type="button"
                    onClick={onSettle}
                    disabled={settling}
                    aria-label={`Settle thread ${title}`}
                    title="Settle thread"
                    className="pressable inline-flex h-6 items-center rounded-[7px] px-1.5 text-2xs font-medium text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50 [@media(hover:none)]:hidden"
                  >
                    Settle
                  </button>
                )}
              </>
            )}
          </div>
        )}
      </div>

      {subthreads && subthreads.length > 0 && (
        <ul
          aria-label={`Sub-threads of ${title}`}
          className="relative mb-1 ml-4 grid grid-cols-1 pl-2.5 before:absolute before:inset-y-1 before:left-0 before:w-px before:bg-border"
        >
          {subthreads.map(({ session: sub, agent: subAgent }) => {
            const subActive = activeSessionId === sub.id;
            const subDone = doneIds.has(sub.id);
            const subTitle = sub.title || 'Sub-thread';
            return (
              <li key={sub.id}>
                <Link
                  to="/a/$agentId"
                  params={{ agentId: subAgent.id }}
                  search={{ s: sub.id }}
                  aria-current={subActive ? 'page' : undefined}
                  title={subTitle}
                  onPointerEnter={() =>
                    void prefetchSessionHistory(sub.id, {
                      updatedAt: sub.updatedAt,
                    })
                  }
                  onFocus={() =>
                    void prefetchSessionHistory(sub.id, {
                      updatedAt: sub.updatedAt,
                    })
                  }
                  onPointerDown={() =>
                    void prefetchSessionHistory(sub.id, {
                      updatedAt: sub.updatedAt,
                    })
                  }
                  className={cn(
                    'flex h-6.5 items-center gap-1.5 rounded-lg pr-2.5 pl-2 text-xs text-muted-foreground transition-colors hover:bg-hover hover:text-foreground',
                    subActive && 'bg-selected text-foreground',
                  )}
                >
                  <HarnessIcon
                    harness={sub.harness || subAgent.harness}
                    className="size-3 shrink-0"
                  />
                  <span className="min-w-0 flex-1 truncate">{subTitle}</span>
                  {sub.running && sub.retry ? (
                    <span
                      className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-warning tabular-nums"
                      title={
                        sub.retry.reason
                          ? `Retrying (${sub.retry.attempt}/${sub.retry.maxAttempts}): ${sub.retry.reason}`
                          : `Retrying (${sub.retry.attempt}/${sub.retry.maxAttempts})`
                      }
                    >
                      <RotateCw className="size-3 animate-spin" aria-hidden />
                      {sub.retry.attempt}/{sub.retry.maxAttempts}
                    </span>
                  ) : sub.running ? (
                    <Loader2
                      role="img"
                      aria-label="running"
                      className="size-3 shrink-0 animate-spin text-info"
                    />
                  ) : sub.lastTurnFailed ? (
                    <AlertCircle
                      role="img"
                      aria-label="failed"
                      className="size-3 shrink-0 text-destructive"
                    />
                  ) : subDone ? (
                    <Check
                      className="size-3 shrink-0 text-success"
                      aria-hidden
                    />
                  ) : (
                    <span className="shrink-0 text-2xs text-subtle-foreground tabular-nums">
                      {relTime(sub.updatedAt, now)}
                    </span>
                  )}
                </Link>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

/** A settled thread: compact, with Unsettle on hover. */
function SettledRow({
  chat: { session, agent },
  now,
  active,
  onUnsettle,
}: {
  chat: ChatEntry;
  now: number;
  active: boolean;
  onUnsettle?: () => void;
}) {
  const title = session.title || 'New thread';
  const hasDraft = useHasDraft(session.id);
  return (
    <li className="group relative">
      <Link
        to="/a/$agentId"
        params={{ agentId: agent.id }}
        search={{ s: session.id }}
        aria-current={active ? 'page' : undefined}
        title={[title, agent.name, session.git?.project, session.git?.branch]
          .filter(Boolean)
          .join(' · ')}
        className={cn(
          'flex h-7 items-center gap-2 rounded-lg px-2.5 transition-colors hover:bg-hover',
          active && 'bg-selected',
        )}
      >
        <AgentAvatar name={agent.name} state={agent.state} className="size-4" />
        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground group-hover:text-foreground">
          {title}
        </span>
        <span
          className={cn(
            'shrink-0 text-2xs text-subtle-foreground/60 tabular-nums',
            onUnsettle &&
              'group-focus-within:invisible group-hover:invisible [@media(hover:none)]:invisible',
          )}
        >
          {hasDraft ? (
            <span className="flex items-center gap-1 font-medium text-warning">
              <PenLine className="size-3" aria-hidden />
              Draft
            </span>
          ) : (
            relTime(session.updatedAt, now)
          )}
        </span>
      </Link>
      {onUnsettle && (
        <button
          type="button"
          onClick={onUnsettle}
          aria-label={`Unsettle thread ${title}`}
          title="Unsettle thread"
          className="absolute top-0.5 right-1 flex size-6 cursor-pointer items-center justify-center rounded-lg text-muted-foreground opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-selected hover:text-foreground focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
        >
          <Undo2 className="size-3.5" />
        </button>
      )}
    </li>
  );
}

/** Where a thread works: its repository, or for a project thread the
 * project and the thread's branch. */
const gitOf = (s: ChatEntry['session']): SessionGit | undefined =>
  s.git ??
  (s.project && { project: s.project.name, branch: s.project.branch ?? '' });

function SkeletonRows({ n, tall }: { n: number; tall?: boolean }) {
  return (
    <>
      {Array.from({ length: n }, (_, i) => (
        <li
          key={i}
          aria-hidden
          className={cn(
            'mx-2 my-1 animate-pulse rounded-lg bg-hover',
            tall ? 'h-9' : 'h-6',
          )}
        />
      ))}
    </>
  );
}

/** Bottom menu bar: profile icon, settings button, workflows, and Agents/Apps switchers. */
function Footer({
  view,
  onView,
  agentsCount,
  appsCount,
}: {
  view: SidebarView;
  onView: (v: SidebarView) => void;
  agentsCount: number;
  appsCount: number;
}) {
  const shell = useShell();
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const me = useQuery(meQuery);
  const logout = useLogout();
  const [theme, setThemeState] = useState<Theme>(getTheme);
  const user = me.data?.user;
  const inSettings = pathname.startsWith('/settings');
  const inWorkflows = pathname.startsWith('/workflows');

  const iconNavCls = (active: boolean) =>
    cn(
      'pressable flex size-8 shrink-0 items-center justify-center rounded-lg focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
      active
        ? 'bg-selected text-foreground'
        : 'text-muted-foreground hover:bg-hover hover:text-foreground',
    );

  const countNavCls = (active: boolean) =>
    cn(
      'pressable flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2 text-xs font-medium focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
      active
        ? 'bg-selected text-foreground'
        : 'text-muted-foreground hover:bg-hover hover:text-foreground',
    );

  return (
    <div className="@container relative z-10 shrink-0 px-2 pt-1 pb-[max(0.5rem,var(--safe-bottom-trim))]">
      <div className="flex items-center gap-1">
        <Menu
          side="top"
          align="start"
          trigger={({ open, toggle }) => (
            <button
              type="button"
              aria-haspopup="menu"
              aria-expanded={open}
              aria-label="Account menu"
              title={user?.name ?? 'Account'}
              onClick={toggle}
              className={iconNavCls(open)}
            >
              {user ? (
                <Avatar name={user.name} url={user.avatarUrl} size="sm" />
              ) : (
                <UserRound className="size-4" aria-hidden />
              )}
            </button>
          )}
        >
          {(close) => (
            <>
              {user && (
                <>
                  <div className="flex items-center gap-2 px-2 py-1.5">
                    <Avatar name={user.name} url={user.avatarUrl} size="sm" />
                    <div className="grid min-w-0 leading-tight">
                      <span className="truncate text-sm font-medium">
                        {user.name}
                      </span>
                      {me.data?.role && (
                        <span className="text-xs text-muted-foreground">
                          {ROLE_LABEL[me.data.role]}
                        </span>
                      )}
                    </div>
                  </div>
                  <MenuSeparator />
                </>
              )}
              <MenuItem
                onClick={() => {
                  close();
                  shell.openNewAgent();
                }}
              >
                <Bot className="size-4 text-muted-foreground" aria-hidden />
                New agent
              </MenuItem>
              <MenuItem
                onClick={() => {
                  close();
                  void navigate({ to: '/settings/profile' });
                }}
              >
                <UserRound
                  className="size-4 text-muted-foreground"
                  aria-hidden
                />
                Profile
              </MenuItem>
              <MenuItem
                onClick={() => {
                  const next = theme === 'dark' ? 'light' : 'dark';
                  setTheme(next);
                  setThemeState(next);
                }}
              >
                {theme === 'dark' ? (
                  <Sun className="size-4 text-muted-foreground" aria-hidden />
                ) : (
                  <Moon className="size-4 text-muted-foreground" aria-hidden />
                )}
                {theme === 'dark' ? 'Light theme' : 'Dark theme'}
              </MenuItem>
              <MenuSeparator />
              <MenuItem
                onClick={() => {
                  close();
                  logout.mutate();
                }}
              >
                <LogOut className="size-4 text-muted-foreground" aria-hidden />
                Sign out
              </MenuItem>
            </>
          )}
        </Menu>

        <Link
          to="/settings"
          aria-label="Settings"
          title="Settings"
          aria-current={inSettings ? 'page' : undefined}
          className={iconNavCls(inSettings)}
        >
          <Settings className="size-4" aria-hidden />
        </Link>

        <Link
          to="/workflows"
          aria-label="Workflows"
          title="Workflows"
          aria-current={inWorkflows ? 'page' : undefined}
          className={iconNavCls(inWorkflows)}
        >
          <Workflow className="size-4" aria-hidden />
        </Link>

        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            aria-pressed={view === 'agents'}
            aria-label={`Agents (${agentsCount})`}
            title="Agents"
            onClick={() => onView(view === 'agents' ? 'threads' : 'agents')}
            className={countNavCls(view === 'agents')}
          >
            <Bot className="size-4 shrink-0" aria-hidden />
            <span className="text-2xs tabular-nums">{agentsCount}</span>
          </button>

          {appsCount > 0 && (
            <button
              type="button"
              aria-pressed={view === 'apps'}
              aria-label={`Apps (${appsCount})`}
              title="Apps"
              onClick={() => onView(view === 'apps' ? 'threads' : 'apps')}
              className={countNavCls(view === 'apps')}
            >
              <AppWindow className="size-4 shrink-0" aria-hidden />
              <span className="text-2xs tabular-nums">{appsCount}</span>
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

/** New thread: opens the new-thread page, where agent, model and project are picked. */
function NewThreadLink() {
  return (
    <Link
      to="/new"
      aria-label="New thread"
      aria-keyshortcuts="Alt+N"
      title="New thread (Option + N)"
      className="pressable inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
    >
      <SquarePen className="size-4" />
    </Link>
  );
}
