import { Fragment, useEffect, useRef, useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import {
  CornerDownLeft,
  FileCode2,
  FolderKanban,
  GitBranch,
  GitPullRequest,
  MessageSquare,
  MessageSquarePlus,
  Moon,
  PanelLeft,
  Search,
  Server,
  Settings,
  Wrench,
  type LucideIcon,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { ACCOUNT_SETTINGS_NAV } from '@/pages/AccountSettings';
import { projectsQuery, type Agent, type Session } from '@/api/queries';
import { AgentAvatar } from '@/components/AgentAvatar';
import { useChatIndex } from '@/hooks/useChatIndex';
import { useShell } from './shell';
import { getTheme, setTheme } from '@/lib/theme';
import { relTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';

/**
 * The URL hash a palette hit opens a thread at: `#seq-<n>`, the sequence
 * number of the matched event (the prompt, message or tool call). The
 * transcript scrolls to the item that holds that event.
 */
export const seqHash = (seq: number) => `seq-${seq}`;

/** The event sequence number in a `#seq-<n>` hash, if any. */
export function parseSeqHash(hash: string): number | undefined {
  const m = /^#?seq-(\d+)$/.exec(hash);
  return m ? Number(m[1]) : undefined;
}

const PR_LINK = /github\.com\/[\w.-]+\/[\w.-]+\/pull\/(\d+)|\bPR #(\d+)/i;

type Group =
  | 'Recent'
  | 'Threads'
  | 'In conversations'
  | 'Projects'
  | 'Environments'
  | 'Actions';

interface Item {
  id: string;
  group: Group;
  label: string;
  snippet?: string;
  icon?: LucideIcon;
  /** The thread's agent, shown as its avatar. */
  agent?: Agent;
  session?: Session;
  /** What matched, for content hits. */
  kind?: string;
  run: () => void;
}

/** text with each occurrence of q marked. */
function Highlight({ text, q }: { text: string; q: string }): ReactNode {
  if (!q) return text;
  const lower = text.toLowerCase();
  const needle = q.toLowerCase();
  const out: ReactNode[] = [];
  let i = 0;
  for (;;) {
    const j = lower.indexOf(needle, i);
    if (j < 0) break;
    if (j > i) out.push(text.slice(i, j));
    out.push(
      <mark
        key={j}
        className="rounded-sm bg-warning-soft px-0.5 text-foreground"
      >
        {text.slice(j, j + needle.length)}
      </mark>,
    );
    i = j + needle.length;
  }
  out.push(text.slice(i));
  return out;
}

/** The icon of a content hit: a PR link, a file a tool touched, a tool call or a message. */
function hitIcon(field: string, snippet: string): LucideIcon {
  if (PR_LINK.test(snippet)) return GitPullRequest;
  if (field === 'tool')
    return /[\w-]+\/[\w./-]+\.\w+/.test(snippet) ? FileCode2 : Wrench;
  if (field === 'branch') return GitBranch;
  if (field === 'project') return FolderKanban;
  return MessageSquare;
}

const KIND_LABEL: Record<string, string> = {
  message: 'message',
  tool: 'tool call',
  branch: 'branch',
  project: 'project',
  title: 'title',
};

/**
 * ⌘K: one search across every thread (titles, branches and projects of the
 * loaded threads at once; messages, tool calls, PR links and files touched
 * from the server's search) plus projects, environments and actions. A
 * content hit opens its thread at the matched event (`#seq-<n>`).
 */
export function CommandPalette() {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [debounced, setDebounced] = useState('');
  const [selected, setSelected] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const previousFocus = useRef<HTMLElement | null>(null);
  const navigate = useNavigate();
  const shell = useShell();
  const index = useChatIndex();
  const projects = useQuery(projectsQuery);
  const now = useNow(60_000, open);
  useEffect(() => {
    const show = () => {
      previousFocus.current = document.activeElement as HTMLElement;
      setOpen(true);
      setSelected(0);
    };
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing) return;
      // On macOS, Option+N reports a dead key instead of "n".
      if (
        e.altKey &&
        !e.metaKey &&
        !e.ctrlKey &&
        !e.shiftKey &&
        e.code === 'KeyN'
      ) {
        e.preventDefault();
        if (e.repeat) return;
        setOpen(false);
        setQuery('');
        void navigate({ to: '/new' });
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        show();
      }
    };
    window.addEventListener('keydown', key);
    window.addEventListener('agenthold:search', show);
    return () => {
      window.removeEventListener('keydown', key);
      window.removeEventListener('agenthold:search', show);
    };
  }, [navigate]);
  useEffect(() => {
    if (open) input.current?.focus();
  }, [open]);
  useEffect(() => {
    const t = setTimeout(() => setDebounced(query.trim()), 200);
    return () => clearTimeout(t);
  }, [query]);
  const search = useQuery({
    queryKey: ['session-search', debounced],
    enabled: open && debounced.length > 1,
    queryFn: () =>
      unwrap(
        api.GET('/sessions/search', {
          params: { query: { q: debounced, limit: 30 } },
        }),
      ),
    staleTime: 10_000,
  });
  useEffect(() => {
    list.current
      ?.querySelector('[aria-selected="true"]')
      ?.scrollIntoView?.({ block: 'nearest' });
  }, [selected]);
  const close = () => {
    setOpen(false);
    setQuery('');
    previousFocus.current?.focus();
  };
  const q = query.trim();
  const items: Item[] = [];
  const match = (s: string) => s.toLowerCase().includes(q.toLowerCase());
  const agentById = new Map(index.agents.map((x) => [x.agent.id, x.agent]));
  const openThread = (agentId: string, sessionId: string, seq?: number) => {
    void navigate({
      to: '/a/$agentId',
      params: { agentId },
      search: { s: sessionId },
      ...(seq ? { hash: seqHash(seq) } : {}),
    });
  };

  const threadHits = q
    ? index.chats.filter(({ session }) =>
        match(
          [
            session.title,
            session.git?.branch,
            session.git?.project,
            session.project?.name,
            session.project?.branch,
          ].join(' '),
        ),
      )
    : index.active.slice(0, 6);
  for (const { session, agent } of threadHits.slice(0, q ? 12 : 6))
    items.push({
      id: session.id,
      group: q ? 'Threads' : 'Recent',
      label: session.title || 'New thread',
      agent,
      session,
      run: () => openThread(agent.id, session.id),
    });
  for (const r of search.data ?? []) {
    const snippet = r.snippet ?? '';
    const found = items.find((i) => i.id === r.session.id);
    // Title, branch and project hits are already listed from the index.
    if (found && r.matchField !== 'message' && r.matchField !== 'tool')
      continue;
    const agent = agentById.get(r.session.agentId);
    items.push({
      id: `hit-${r.session.id}-${r.matchSeq ?? r.matchField}`,
      group: 'In conversations',
      label: r.session.title || 'New thread',
      snippet,
      icon: hitIcon(r.matchField, snippet),
      kind: PR_LINK.test(snippet) ? 'pull request' : KIND_LABEL[r.matchField],
      agent,
      session: r.session,
      run: () => openThread(r.session.agentId, r.session.id, r.matchSeq),
    });
  }
  for (const p of projects.data ?? [])
    if (q && match(p.name)) {
      items.push({
        id: 'project-' + p.id,
        group: 'Projects',
        label: p.name,
        icon: FolderKanban,
        run: () => {
          void navigate({
            to: '/projects/$projectId',
            params: { projectId: p.id },
          });
        },
      });
      items.push({
        id: 'new-' + p.id,
        group: 'Projects',
        label: 'New thread in ' + p.name,
        icon: MessageSquarePlus,
        run: () => {
          void navigate({
            to: '/projects/$projectId',
            params: { projectId: p.id },
          });
        },
      });
    }
  for (const { agent } of index.agents)
    if (q && match(agent.name))
      items.push({
        id: 'agent-' + agent.id,
        group: 'Environments',
        label: agent.name,
        agent,
        run: () => {
          void navigate({
            to: '/a/$agentId/settings',
            params: { agentId: agent.id },
          });
        },
      });
  for (const [label, icon, run] of [
    [
      'New thread',
      MessageSquarePlus,
      () => {
        void navigate({ to: '/new' });
      },
    ],
    ['Toggle sidebar', PanelLeft, () => shell.setCollapsed(!shell.collapsed)],
    [
      'Toggle theme',
      Moon,
      () => setTheme(getTheme() === 'dark' ? 'light' : 'dark'),
    ],
    [
      'Open Settings',
      Settings,
      () => {
        void navigate({ to: '/settings' });
      },
    ],
  ] as [string, LucideIcon, () => void][])
    if (match(label))
      items.push({ id: label, group: 'Actions', label, icon, run });
  for (const page of ACCOUNT_SETTINGS_NAV.filter((p) => !p.admin))
    if (q && match('Settings ' + page.label))
      items.push({
        id: page.to,
        group: 'Actions',
        label: 'Settings: ' + page.label,
        icon: Settings,
        run: () => {
          void navigate({ to: page.to });
        },
      });
  // Keep each group together, in a fixed order.
  const ORDER: Group[] = [
    'Recent',
    'Threads',
    'In conversations',
    'Projects',
    'Environments',
    'Actions',
  ];
  items.sort((a, b) => ORDER.indexOf(a.group) - ORDER.indexOf(b.group));
  if (!open) return null;
  const current = Math.min(selected, Math.max(0, items.length - 1));
  const searching = search.isFetching && debounced === q && q.length > 1;
  return (
    <div
      className="fixed inset-x-0 top-(--vv-top,0px) z-50 flex h-(--vv-height,100dvh) justify-center bg-black/45 px-4 pt-[max(1rem,calc(var(--safe-top)+0.75rem))] pb-4 transition-opacity duration-150 md:pt-[12vh] starting:opacity-0"
      onClick={close}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Command palette"
        className="material materialize flex h-fit max-h-full w-full max-w-2xl origin-top flex-col overflow-hidden rounded-2xl border border-border text-popover-foreground"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            e.preventDefault();
            close();
          }
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault();
            setSelected(
              (current + (e.key === 'ArrowDown' ? 1 : -1) + items.length) %
                Math.max(1, items.length),
            );
          }
          if (e.key === 'Enter' && items[current]) {
            e.preventDefault();
            items[current].run();
            close();
          }
          if (e.key === 'Tab') {
            e.preventDefault();
            input.current?.focus();
          }
        }}
      >
        <div className="flex items-center gap-2.5 px-4">
          <Search
            className={cn(
              'size-4 shrink-0 text-subtle-foreground',
              searching && 'motion-safe:animate-pulse',
            )}
            aria-hidden
          />
          <input
            ref={input}
            role="combobox"
            aria-label="Search commands and threads"
            aria-expanded
            aria-controls="command-results"
            aria-activedescendant={
              items[current] ? 'command-' + current : undefined
            }
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelected(0);
            }}
            className="h-13 w-full bg-transparent text-base text-foreground placeholder:text-subtle-foreground focus:outline-none md:text-[15px]"
            placeholder="Search threads, messages, tool calls, files, PRs…"
          />
          <kbd className="hidden shrink-0 rounded-md bg-hover px-1.5 py-0.5 font-sans text-2xs text-subtle-foreground md:block">
            esc
          </kbd>
        </div>
        <div
          ref={list}
          id="command-results"
          role="listbox"
          className="scroll-edge-t relative max-h-[min(60vh,calc(var(--vv-height,100dvh)-8rem))] overflow-auto px-1.5 pb-1.5"
        >
          {items.map((item, i) => {
            const Icon = item.icon;
            const first = i === 0 || items[i - 1].group !== item.group;
            return (
              <Fragment key={item.id}>
                {first && (
                  <p
                    role="presentation"
                    className="px-2.5 pt-2.5 pb-1 text-2xs font-medium text-subtle-foreground"
                  >
                    {item.group}
                  </p>
                )}
                <button
                  type="button"
                  role="option"
                  aria-selected={i === current}
                  id={'command-' + i}
                  className={cn(
                    'flex w-full cursor-pointer items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm',
                    i === current ? 'bg-selected' : 'hover:bg-hover',
                  )}
                  onMouseMove={() => i !== current && setSelected(i)}
                  onClick={() => {
                    item.run();
                    close();
                  }}
                >
                  <span className="relative mt-px flex size-5 shrink-0 items-center justify-center">
                    {item.agent && (item.session || !Icon) ? (
                      <AgentAvatar
                        name={item.agent.name}
                        state={item.agent.state}
                        active={item.session?.running}
                        className="size-5"
                      />
                    ) : (
                      Icon && (
                        <Icon
                          className="size-4 text-muted-foreground"
                          aria-hidden
                        />
                      )
                    )}
                    {item.agent && item.session && Icon && (
                      <span className="absolute -right-1 -bottom-1 flex size-3.5 items-center justify-center rounded-full bg-popover shadow-control">
                        <Icon className="size-2.5 text-muted-foreground" />
                      </span>
                    )}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="flex min-w-0 items-baseline gap-2">
                      <span
                        className={cn(
                          'truncate',
                          i === current && 'font-medium',
                        )}
                      >
                        <Highlight text={item.label} q={q} />
                      </span>
                      {item.session && (
                        <span className="ml-auto flex shrink-0 items-center gap-1.5 text-2xs text-subtle-foreground">
                          {item.kind && <span>{item.kind}</span>}
                          {item.kind && item.agent && (
                            <span aria-hidden>·</span>
                          )}
                          {item.agent && <span>{item.agent.name}</span>}
                          <span aria-hidden>·</span>
                          <span className="tabular-nums">
                            {relTime(item.session.updatedAt, now)}
                          </span>
                        </span>
                      )}
                    </span>
                    {item.snippet && (
                      <span className="mt-0.5 line-clamp-2 block text-xs font-normal break-words text-muted-foreground">
                        <Highlight text={item.snippet} q={q} />
                      </span>
                    )}
                  </span>
                  {i === current && (
                    <CornerDownLeft
                      className="mt-1 hidden size-3.5 shrink-0 text-subtle-foreground md:block"
                      aria-hidden
                    />
                  )}
                </button>
              </Fragment>
            );
          })}
          {items.length === 0 && (
            <p className="px-3 py-8 text-center text-sm text-muted-foreground">
              {searching ? 'Searching conversations…' : 'No results.'}
            </p>
          )}
        </div>
        <div className="scroll-edge-t relative hidden items-center gap-3 px-4 py-2 text-2xs text-subtle-foreground md:flex">
          <span>
            <kbd className="font-sans">↑↓</kbd> to move
          </span>
          <span>
            <kbd className="font-sans">↵</kbd> to open
          </span>
          <span className="ml-auto flex items-center gap-1">
            <Server className="size-3" aria-hidden />
            Searches every thread you can see, including messages and tool calls
          </span>
        </div>
      </div>
    </div>
  );
}
