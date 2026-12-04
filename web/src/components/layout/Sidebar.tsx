import { useCallback, useId, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Link,
  useNavigate,
  useParams,
  useRouterState,
  useSearch,
} from '@tanstack/react-router';
import {
  AlertCircle,
  AppWindow,
  Bell,
  Bot,
  Check,
  ChevronLeft,
  ChevronRight,
  Clock,
  Layers,
  Loader2,
  LogOut,
  Moon,
  MoreHorizontal,
  Pencil,
  PenLine,
  Pin,
  PinOff,
  Plus,
  RotateCw,
  Search,
  Settings,
  SquarePen,
  Sun,
  Undo2,
  UserRound,
  Users,
  Workflow,
  ShieldQuestion,
  PanelLeftClose,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  appsQuery,
  meQuery,
  workflowRunsQuery,
  type Agent,
  type SessionGit,
} from '@/api/queries';
import { bytes, mib, vcpus } from '@/lib/overview';
import { ROLE_LABEL } from '@/lib/roles';
import { AgentStateDot } from '@/components/AgentStateBadge';
import { AgentAvatar } from '@/components/AgentAvatar';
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
import { agentDraftKey, useDraft, useHasDraft } from '@/lib/drafts';
import { useDraftImages } from '@/lib/attachments';
import { relTime, untilTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';
import {
  needsYou,
  scheduledWake,
  ThreadGlyph,
  threadState,
  type ThreadState,
} from '@/components/layout/ThreadGlyph';

const SETTLED_PREVIEW = 10;
const SETTLED_PAGE = 50;
/** localStorage key (agenthold.<key>) of the Settled section's fold. */
export const SETTLED_OPEN_PREF = 'sidebar.settledOpen';
/** localStorage key (agenthold.<key>) of the Scheduled section's fold. */
export const SCHEDULED_OPEN_PREF = 'sidebar.scheduledOpen';

export { scheduledWake };

/** How long a settled row takes to leave before the list drops it. */
const LEAVE_MS = 280;

const reducedMotion = () =>
  globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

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
  // Rows on their way out (being settled): they collapse before the list drops them.
  const [leaving, setLeaving] = useState<ReadonlySet<string>>(new Set());
  const unleave = (id: string) =>
    setLeaving((l) => {
      const n = new Set(l);
      n.delete(id);
      return n;
    });
  const navRef = useRef<HTMLElement>(null);
  const settleThread = (c: ChatEntry, value: boolean) => {
    const id = c.session.id;
    const run = () =>
      settle.mutate(
        { session: c.session, settle: value },
        {
          onSuccess: () =>
            setUndo({
              label: value ? 'Thread settled' : 'Thread unsettled',
              undo: () => settle.mutate({ session: c.session, settle: !value }),
            }),
          onSettled: () => unleave(id),
        },
      );
    if (!value) return run();
    // Keyboard focus would fall to the page with the row: hand it to the
    // next thread (or the one before), else to the Settled header.
    const rows = [
      ...(navRef.current?.querySelectorAll<HTMLElement>(
        '[data-thread-row]:not([data-leaving]) [data-thread-link]',
      ) ?? []),
    ];
    const at = rows.findIndex((r) => r.dataset.threadLink === id);
    const hadFocus = navRef.current?.contains(document.activeElement);
    setLeaving((l) => new Set(l).add(id));
    if (hadFocus) {
      const next = rows[at + 1] ?? rows[at - 1];
      if (next) next.focus();
      else
        navRef.current
          ?.querySelector<HTMLElement>('[data-section="Settled"]')
          ?.focus();
    }
    if (reducedMotion()) run();
    else window.setTimeout(run, LEAVE_MS);
  };

  const now = useNow(30_000);
  const done = useJustFinished(
    index.active.map((c) => c.session),
    search.s,
  );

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
  // Threads waiting on the user: an unanswered permission request or a
  // failed turn, newest first.
  const needs = index.active.filter(
    (c) => needsYou(c.session) && threadMatches(c),
  );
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
  const hasBelow =
    needs.length > 0 ||
    allSnoozed.length > 0 ||
    allScheduled.length > 0 ||
    index.settled.length > 0;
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
    <li
      key={c.session.id}
      data-thread-row
      data-leaving={leaving.has(c.session.id) || undefined}
      className="row-collapse"
    >
      <ThreadCard
        chat={c}
        showAgent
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
      />
    </li>
  );

  return (
    <nav
      ref={navRef}
      aria-label="Sidebar"
      className="flex h-full w-full flex-col bg-sidebar pt-(--safe-top) pl-(--safe-left) text-sm [--edge-color:var(--sidebar)] [--edge-size:0.5rem]"
    >
      {/* 0.5rem above a 3rem bar: the content sheet's inset plus the top bar. */}
      <div className="scroll-edge-t relative z-10 flex h-14 shrink-0 items-center gap-1 px-2.5 pt-2">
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
        <HideSidebarButton />
      </div>

      {view === 'threads' && (
        // The active list takes what it needs and scrolls past that; the
        // sections below follow it rather than sinking to the bottom.
        <div className="flex min-h-0 flex-1 flex-col">
          <div
            className={cn(
              'min-h-0 overflow-y-auto overscroll-contain px-2 py-2',
              hasBelow ? 'max-h-[62%] shrink-0' : 'flex-1',
            )}
          >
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
              {groups.map((g) => (
                <li key={g.name}>
                  <ThreadSection
                    label={g.name}
                    count={g.chats.length}
                    open={!foldedGroups.has(g.name)}
                    onToggle={() => toggleGroup(g.name)}
                  >
                    {g.chats.map(renderThread)}
                  </ThreadSection>
                </li>
              ))}
            </ul>
          </div>

          {hasBelow && (
            <div className="scroll-edge-b relative flex min-h-0 flex-1 flex-col">
              <div className="min-h-0 overflow-y-auto overscroll-contain px-2 pb-1">
                {needs.length > 0 && (
                  <NeedsYou chats={needs} activeSessionId={search.s} />
                )}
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
                        showAgent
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
                          onClick={() =>
                            setSettledLimit((l) => l + SETTLED_PAGE)
                          }
                          className="cursor-pointer px-2.5 py-1 text-xs text-muted-foreground hover:text-foreground"
                        >
                          Show{' '}
                          {Math.min(
                            settled.length - settledLimit,
                            SETTLED_PAGE,
                          )}{' '}
                          more
                        </button>
                      </li>
                    )}
                  </ThreadSection>
                )}
              </div>
            </div>
          )}
        </div>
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
        agentsRunning={
          index.agents.filter(({ agent }) => agent.state === 'running').length
        }
        appsCount={apps.data?.length ?? 0}
        appsRunning={
          apps.data?.filter((a) => a.state === 'running').length ?? 0
        }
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
  children,
}: {
  label: string;
  count: number;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  const listId = useId();
  return (
    <section className="flex flex-col">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={listId}
        onClick={onToggle}
        data-section={label}
        className="group flex h-7 w-full shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-2.5 text-2xs font-medium text-subtle-foreground transition-colors hover:bg-hover hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
      >
        <span>{label}</span>
        <BumpCount value={count} />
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
        className="space-y-px pb-1"
      >
        {open && children}
      </ul>
    </section>
  );
}

/** A section's count; it springs when it goes up (a thread just settled). */
function BumpCount({ value }: { value: number }) {
  const [prev, setPrev] = useState(value);
  const [bumps, setBumps] = useState(0);
  if (prev !== value) {
    setPrev(value);
    if (value > prev) setBumps((b) => b + 1);
  }
  return (
    <span
      key={bumps}
      className={cn(
        'font-normal tabular-nums opacity-80',
        bumps > 0 && 'count-bump',
      )}
    >
      {value}
    </span>
  );
}

/** Threads that wait on the user, above the rest: a shortcut to each, gone
 * when nothing waits. */
function NeedsYou({
  chats,
  activeSessionId,
}: {
  chats: ChatEntry[];
  activeSessionId?: string;
}) {
  return (
    <section aria-label="Needs you" className="materialize mb-1 flex flex-col">
      <h2 className="flex h-7 items-center gap-1.5 px-2.5 text-2xs font-medium text-warning">
        <span aria-hidden className="relative flex size-1.5">
          <span className="thread-glyph-ping absolute inset-0 rounded-full bg-warning" />
          <span className="relative size-1.5 rounded-full bg-warning" />
        </span>
        Needs you
        <BumpCount value={chats.length} />
      </h2>
      <ul aria-label="Threads that need you" className="space-y-px">
        {chats.map((c) => {
          const why = needsYou(c.session);
          const title = c.session.title || 'New thread';
          return (
            <li key={c.session.id}>
              <Link
                to="/a/$agentId"
                params={{ agentId: c.agent.id }}
                search={{ s: c.session.id }}
                aria-current={
                  activeSessionId === c.session.id ? 'page' : undefined
                }
                title={`${title} · ${c.agent.name}`}
                className={cn(
                  'flex h-7 items-center gap-2 rounded-lg pr-2.5 pl-1.5 transition-colors hover:bg-hover',
                  activeSessionId === c.session.id && 'bg-selected',
                )}
              >
                <span className="flex size-5 shrink-0 items-center justify-center">
                  {why === 'permission' ? (
                    <ShieldQuestion
                      className="size-3.5 text-warning"
                      aria-hidden
                    />
                  ) : (
                    <AlertCircle
                      className="size-3.5 text-destructive"
                      aria-hidden
                    />
                  )}
                </span>
                <span className="min-w-0 flex-1 truncate text-xs text-foreground">
                  {title}
                </span>
                <span
                  className={cn(
                    'shrink-0 text-2xs font-medium',
                    why === 'permission' ? 'text-warning' : 'text-destructive',
                  )}
                >
                  {why === 'permission' ? 'Approve' : 'Failed'}
                </span>
              </Link>
            </li>
          );
        })}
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
                      monogram
                      className="size-5"
                    />
                    <span
                      className={cn('min-w-0 flex-1 truncate', 'font-medium')}
                    >
                      {agent.name}
                    </span>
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
 * A thread row: its status glyph spans the row on the left, the title takes
 * up to two lines with the time beside it, and a status line below says what
 * is going on when anything is. The actions (⋯, or Wake for a snoozed thread)
 * float over the top-right corner on hover and focus while the text fades
 * under them, so nothing reflows.
 */
function ThreadCard({
  chat,
  showAgent,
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
}: {
  chat: ChatEntry;
  showAgent: boolean;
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
}) {
  const { session, agent } = chat;
  const [menuOpen, setMenuOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const rename = useRename();
  const title = session.title || 'New thread';
  const hasDraft = useHasDraft(session.id);
  const pinned = Boolean(session.pinnedAt);
  const subthreadsWorking = Boolean(subthreads?.some((c) => c.session.running));
  const state = threadState(session, { done, subthreadsWorking });
  const by =
    session.origin != null
      ? session.origin.agentId === agent.id
        ? 'sub-thread'
        : `from ${session.origin.agentName}`
      : me && session.createdBy.id !== me
        ? `by ${session.createdBy.name}`
        : null;
  const updated = new Date(session.updatedAt);
  const tooltip = [
    title,
    [agent.name, by].filter(Boolean).join(' · '),
    Number.isFinite(updated.getTime())
      ? `Last activity ${updated.toLocaleString()}`
      : '',
  ]
    .filter(Boolean)
    .join('\n');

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
      <div
        className={cn('thread-row group/thread relative', menuOpen && 'z-20')}
        data-menu-open={menuOpen || undefined}
      >
        <Link
          to="/a/$agentId"
          params={{ agentId: agent.id }}
          search={{ s: session.id }}
          aria-current={active ? 'page' : undefined}
          title={renaming ? undefined : tooltip}
          data-thread-link={session.id}
          className={cn(
            'flex gap-2 rounded-lg py-1.5 pr-2.5 pl-1.5 transition-colors hover:bg-hover focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
            active && 'bg-selected',
            menuOpen && 'bg-hover',
          )}
        >
          <ThreadGlyph chat={chat} state={state} showAgent={showAgent} />
          <span
            className={cn(
              'thread-fade grid min-w-0 flex-1 gap-0.5',
              session.snoozed && '[--fade-w:4.25rem]',
              // Touch has no hover: the ⋯ stays, and the time makes room for it.
              canManage &&
                (session.snoozed
                  ? '[@media(hover:none)]:pr-20'
                  : '[@media(hover:none)]:pr-6'),
            )}
          >
            <span className="flex min-w-0 items-start gap-2">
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
                <span
                  className={cn(
                    'line-clamp-2 min-w-0 flex-1 text-sm leading-5 font-medium break-words',
                    state === 'idle' && !active
                      ? 'text-foreground/85'
                      : 'text-foreground',
                  )}
                >
                  {title}
                </span>
              )}
              <span className="flex h-5 shrink-0 items-center gap-1 text-2xs text-subtle-foreground/70 tabular-nums">
                {pinned && (
                  <Pin
                    role="img"
                    aria-label="Pinned"
                    className="size-3 text-muted-foreground"
                  />
                )}
                <time dateTime={session.updatedAt}>
                  {relTime(session.updatedAt, now)}
                </time>
              </span>
            </span>
            <StatusLine
              chat={chat}
              state={state}
              hasDraft={hasDraft}
              by={by}
              now={now}
              queued={session.queuedCount ?? 0}
              subthreadsWorking={subthreadsWorking}
            />
          </span>
        </Link>

        {canManage && (
          <div
            className={cn(
              'absolute top-1 right-1 flex items-center opacity-0 transition-opacity duration-150 group-focus-within/thread:opacity-100 group-hover/thread:opacity-100 [@media(hover:none)]:opacity-100',
              menuOpen && 'z-10 opacity-100',
            )}
          >
            {session.snoozed && onWake && (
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
            )}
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
                  {onSettle && !session.snoozed && (
                    <MenuItem
                      onClick={() => {
                        close();
                        onSettle();
                      }}
                    >
                      <Check
                        className="size-3.5 text-muted-foreground"
                        aria-hidden
                      />
                      Settle
                    </MenuItem>
                  )}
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
                  {onSnooze && !session.snoozed && (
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

/** "Watching gh pr checks 146 --watch": the tasks the agent left running
 * after its turn, which keep the thread at work. */
function BackgroundLine({
  tasks,
}: {
  tasks: NonNullable<ChatEntry['session']['backgroundTasks']>;
}) {
  const first = tasks[0]?.description?.trim();
  const more = tasks.length - 1;
  return (
    <span
      className="flex min-w-0 items-center gap-1 text-info"
      title={tasks
        .map((t) => t.description?.trim() || 'Background task')
        .join('\n')}
    >
      <span className="shrink-0 font-medium">Watching</span>
      <span className="truncate text-info/75">
        {first
          ? `· ${first}${more > 0 ? ` +${more}` : ''}`
          : `· ${tasks.length} background task${tasks.length === 1 ? '' : 's'}`}
      </span>
    </span>
  );
}

/** A thread row's second line: what is going on, when anything is. */
function StatusLine({
  chat: { session, agent },
  state,
  hasDraft,
  by,
  now,
  queued,
  subthreadsWorking,
}: {
  chat: ChatEntry;
  state: ThreadState;
  hasDraft: boolean;
  by: string | null;
  now: number;
  queued: number;
  subthreadsWorking: boolean;
}) {
  const retry = session.retry;
  const main: ReactNode =
    state === 'permission' ? (
      <span className="truncate font-medium text-warning">
        Waiting for your approval
      </span>
    ) : state === 'retrying' && retry ? (
      <span
        className="flex min-w-0 items-center gap-1 text-warning"
        title={
          retry.reason
            ? `Retrying (${retry.attempt}/${retry.maxAttempts}): ${retry.reason}`
            : `Retrying (${retry.attempt}/${retry.maxAttempts})`
        }
      >
        <span className="shrink-0 font-medium tabular-nums">
          Retry {retry.attempt}/{retry.maxAttempts}
        </span>
        {retry.reason && (
          <span className="truncate text-warning/75">· {retry.reason}</span>
        )}
      </span>
    ) : state === 'working' ? (
      <span className="shimmer truncate">
        {subthreadsWorking ? 'Working, with sub-threads…' : 'Working…'}
      </span>
    ) : state === 'background' ? (
      <BackgroundLine tasks={session.backgroundTasks ?? []} />
    ) : state === 'queued' ? (
      <span className="truncate text-muted-foreground">
        {queued > 0
          ? `${queued} follow-up${queued === 1 ? '' : 's'} queued`
          : 'Sub-threads working…'}
      </span>
    ) : state === 'snoozed' ? (
      <span className="truncate text-muted-foreground">
        Snoozed
        {session.snoozedUntil &&
          ` · wakes ${untilTime(session.snoozedUntil, now)}`}
      </span>
    ) : state === 'scheduled' ? (
      <span
        className="truncate font-medium text-info tabular-nums"
        title={`The agent continues at ${new Date(session.wakesAt!).toLocaleTimeString()}`}
      >
        Continues {untilTime(session.wakesAt!, now)}
      </span>
    ) : state === 'failed' ? (
      <span className="flex min-w-0 items-center gap-1">
        <span className="shrink-0 font-medium text-destructive">Failed</span>
        <span className="truncate text-muted-foreground">
          · the last turn errored
        </span>
      </span>
    ) : state === 'done' ? (
      <span className="flex min-w-0 items-center gap-1">
        <span className="shrink-0 font-medium text-success">Done</span>
        <span className="truncate text-muted-foreground">· new reply</span>
      </span>
    ) : null;

  const extra = by || session.origin || agent.role === 'shared';
  if (!main && !hasDraft && !extra) return null;
  return (
    <span className="flex h-4 min-w-0 items-center gap-1.5 text-2xs text-subtle-foreground">
      {hasDraft && (
        <span className="flex shrink-0 items-center gap-1 font-medium text-warning">
          <PenLine className="size-3" aria-hidden />
          Draft
        </span>
      )}
      {main}
      {!main && by && <span className="min-w-0 truncate">{by}</span>}
      {session.origin && <Bot className="size-3 shrink-0" aria-hidden />}
      {agent.role === 'shared' && (
        <Users
          className="size-3 shrink-0"
          aria-label={`shared by ${agent.owner.name}`}
        />
      )}
    </span>
  );
}

/** A settled thread: compact, with Unsettle on hover. */
function SettledRow({
  chat: { session, agent },
  showAgent,
  now,
  active,
  onUnsettle,
}: {
  chat: ChatEntry;
  showAgent: boolean;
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
          'flex h-7 items-center gap-2 rounded-lg pr-2.5 pl-1.5 transition-colors hover:bg-hover',
          active && 'bg-selected',
        )}
      >
        <span className="flex size-5 shrink-0 items-center justify-center">
          {showAgent ? (
            <AgentAvatar
              name={agent.name}
              state={agent.state}
              className="size-4"
            />
          ) : (
            <Check className="size-3 text-subtle-foreground/60" aria-hidden />
          )}
        </span>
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
  agentsRunning,
  appsCount,
  appsRunning,
}: {
  view: SidebarView;
  onView: (v: SidebarView) => void;
  agentsCount: number;
  agentsRunning: number;
  appsCount: number;
  appsRunning: number;
}) {
  const shell = useShell();
  // Workflow runs that wait for input mark the Workflows button.
  const waitingRuns = useQuery({
    ...workflowRunsQuery('needs_input'),
    refetchInterval: 30_000,
  }).data?.length;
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
          aria-label={
            waitingRuns
              ? `Workflows (${waitingRuns} waiting for input)`
              : 'Workflows'
          }
          title={
            waitingRuns
              ? `Workflows · ${waitingRuns} waiting for input`
              : 'Workflows'
          }
          aria-current={inWorkflows ? 'page' : undefined}
          className={cn(iconNavCls(inWorkflows), 'relative')}
        >
          <Workflow className="size-4" aria-hidden />
          {!!waitingRuns && (
            <span
              aria-hidden
              className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-warning ring-2 ring-sidebar"
            />
          )}
        </Link>

        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            aria-pressed={view === 'agents'}
            aria-label={`Agents (${agentsCount}, ${agentsRunning} running)`}
            title={`Agents · ${agentsRunning} of ${agentsCount} running`}
            onClick={() => onView(view === 'agents' ? 'threads' : 'agents')}
            className={countNavCls(view === 'agents')}
          >
            <Bot className="size-4 shrink-0" aria-hidden />
            <RunningCount running={agentsRunning} total={agentsCount} />
          </button>

          {appsCount > 0 && (
            <button
              type="button"
              aria-pressed={view === 'apps'}
              aria-label={`Apps (${appsCount}, ${appsRunning} running)`}
              title={`Apps · ${appsRunning} of ${appsCount} running`}
              onClick={() => onView(view === 'apps' ? 'threads' : 'apps')}
              className={countNavCls(view === 'apps')}
            >
              <AppWindow className="size-4 shrink-0" aria-hidden />
              <RunningCount running={appsRunning} total={appsCount} />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

/** "2/7" with a green dot while any run, else just the total. */
function RunningCount({ running, total }: { running: number; total: number }) {
  return (
    <span aria-hidden className="flex items-center gap-1 text-2xs tabular-nums">
      {running > 0 ? (
        <>
          <span className="size-1.5 rounded-full bg-success" />
          <span>
            {running}
            <span className="text-subtle-foreground">/{total}</span>
          </span>
        </>
      ) : (
        total
      )}
    </span>
  );
}

/** Hides the sidebar: on the desktop it collapses (the top bar brings it
 * back), in the phone drawer it closes the drawer. */
function HideSidebarButton() {
  const { drawerOpen, setDrawerOpen, setCollapsed } = useShell();
  return (
    <button
      type="button"
      aria-label="Hide sidebar"
      title="Hide sidebar"
      onClick={() => {
        if (drawerOpen) return setDrawerOpen(false);
        setCollapsed(true);
        // The button goes with the sidebar: focus the one that brings it back.
        requestAnimationFrame(() =>
          document
            .querySelector<HTMLElement>('[aria-label="Show sidebar"]')
            ?.focus(),
        );
      }}
      className={cn(
        'pressable size-8 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        drawerOpen ? 'inline-flex md:hidden' : 'hidden md:inline-flex',
      )}
    >
      <PanelLeftClose className="size-4" aria-hidden />
    </button>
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
