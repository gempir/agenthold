import { useCallback, useEffect, useId, useState, type ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useParams, useSearch } from '@tanstack/react-router';
import { ChevronRight, Layers, PenLine, Search } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { harnessesQuery, meQuery, type Agent } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { readPref, useShell, writePref } from '@/components/layout/shell';
import { useChatIndex, type ChatEntry } from '@/hooks/useChatIndex';
import { useJustFinished } from '@/hooks/useJustFinished';
import { UndoToast, type UndoAction } from '@/components/layout/UndoToast';
import { useSettle } from '@/hooks/useSettle';
import { prefetchSessionHistory } from '@/lib/sessionCache';
import { agentDraftKey, useDraft } from '@/lib/drafts';
import { useDraftImages } from '@/lib/attachments';
import { useNow } from '@/lib/time';
import { cn } from '@/lib/utils';
import { AgentsSidebarView } from './SidebarAgents';
import { SettledRow, SubthreadRows, ThreadCard, gitOf } from './ThreadCard';
import { Footer, NewThreadLink } from './SidebarFooter';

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
  c.session.parentKind !== 'claude_subagent' &&
  (c.agent.role === 'owner' || c.agent.role === 'shared');

export const SNOOZE_OPTIONS = [
  { label: '1 hour', hours: 1 },
  { label: '3 hours', hours: 3 },
  { label: 'Tomorrow 9:00 AM', tomorrow: true },
  { label: 'Indefinitely', indefinite: true },
] as const;

export function Sidebar() {
  const me = useQuery(meQuery);
  const harnesses = useQuery(harnessesQuery);
  const index = useChatIndex();
  const params = useParams({ strict: false }) as {
    agentId?: string;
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
  const nativeChildren = new Map<string, ChatEntry[]>();
  const entries = [...index.active, ...index.settled];
  const byId = new Map(entries.map((c) => [c.session.id, c]));
  const nativeParents = new Map<string, ChatEntry>();
  for (const entry of entries) {
    const { session } = entry;
    if (session.parentKind !== 'claude_subagent' || !session.origin) continue;
    const parent = byId.get(session.origin.sessionId);
    if (!parent) continue;
    nativeParents.set(session.id, parent);
    const children = nativeChildren.get(parent.session.id) ?? [];
    children.push(entry);
    nativeChildren.set(parent.session.id, children);
  }
  for (const children of nativeChildren.values()) {
    children.sort((a, b) =>
      a.session.createdAt.localeCompare(b.session.createdAt),
    );
  }
  const visibleAncestors = new Set<string>();
  for (const entry of entries) {
    if (!threadMatches(entry)) continue;
    let parent = nativeParents.get(entry.session.id);
    while (parent && !visibleAncestors.has(parent.session.id)) {
      visibleAncestors.add(parent.session.id);
      parent = nativeParents.get(parent.session.id);
    }
  }
  const rootMatches = (entry: ChatEntry) =>
    !nativeParents.has(entry.session.id) &&
    (visibleAncestors.has(entry.session.id) || threadMatches(entry));
  const allSnoozed = index.active.filter((c) => c.session.snoozed);
  const snoozed = allSnoozed.filter(rootMatches);
  // Threads whose agent scheduled a wake-up wait in their own section,
  // soonest first.
  const allScheduled = index.active
    .filter((c) => scheduledWake(c.session) !== undefined)
    .sort((a, b) => scheduledWake(a.session)! - scheduledWake(b.session)!);
  const scheduled = allScheduled.filter(rootMatches);
  const scheduledIds = new Set(allScheduled.map((c) => c.session.id));
  const active = index.active.filter(
    (c) =>
      !c.session.snoozed && !scheduledIds.has(c.session.id) && rootMatches(c),
  );
  const allSettled = index.settled.filter(
    (entry) => !nativeParents.has(entry.session.id),
  );
  const settled = allSettled.filter(rootMatches);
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
        harnessMeta={harnesses.data?.find(
          (h) => h.id === (c.session.harness || c.agent.harness),
        )}
        subthreads={[
          ...(childrenByParent.get(c.session.id) ?? []),
          ...(nativeChildren.get(c.session.id) ?? []),
        ]}
        nativeChildren={nativeChildren}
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
            aria-label="Search threads and agents"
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
              {allSettled.length > 0 && (
                <ThreadSection
                  label="Settled"
                  count={q ? settled.length : allSettled.length}
                  open={showSettled}
                  onToggle={() => setSettledOpen(!showSettled)}
                >
                  {settled.length === 0 && (
                    <li className="px-2.5 py-1.5 text-xs text-subtle-foreground">
                      No matching settled threads.
                    </li>
                  )}
                  {settled.slice(0, settledLimit).map((c) => (
                    <li key={c.session.id}>
                      <SettledRow
                        chat={c}
                        now={now}
                        active={search.s === c.session.id}
                        onUnsettle={
                          canUse(c) ? () => settleThread(c, false) : undefined
                        }
                      />
                      <SubthreadRows
                        subthreads={nativeChildren.get(c.session.id)}
                        activeSessionId={search.s}
                        doneIds={done}
                        now={now}
                        title={c.session.title}
                        nativeChildren={nativeChildren}
                      />
                    </li>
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

      <UndoToast action={undo} onClose={closeUndo} />
      <Footer view={view} onView={setView} agentsCount={index.agents.length} />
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
