import { useNavigate, useSearch } from '@tanstack/react-router';
import { Check, ListFilter, Plus } from 'lucide-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { AgentOrbit } from '@/components/home/AgentOrbit';
import { AgentThreads } from '@/components/home/AgentThreads';
import { isWorking } from '@/components/home/ThreadTree';
import { TopBar } from '@/components/layout/TopBar';
import { useShell } from '@/components/layout/shell';
import { Button } from '@/components/ui/button';
import { Menu, MenuItem } from '@/components/ui/menu';
import { useChatIndex, type ChatEntry } from '@/hooks/useChatIndex';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';
import { cn } from '@/lib/utils';

export function HomePage() {
  useDocumentTitle('Home');
  const { openNewAgent } = useShell();
  const { agents, chats, loading, error } = useChatIndex();
  const { search } = useHomeFilters();
  const navigate = useNavigate();
  const filter = search.threads ?? 'all';

  // Polling can reorder the chat index. Keep the agents in predictable places.
  const visible = agents
    .map(({ agent }) => agent)
    .filter(
      (a) =>
        !(search.hideOffline && a.state === 'unreachable') &&
        !(search.hideSleeping && a.state === 'sleeping'),
    )
    .sort((a, b) => a.name.localeCompare(b.name));
  const byAgent = new Map(
    visible.map((a) => [
      a.id,
      { open: 0, working: 0, shown: [] as ChatEntry[] },
    ]),
  );
  for (const chat of chats) {
    const entry = byAgent.get(chat.agent.id);
    if (!entry) continue;
    const working = isWorking(chat.session);
    const settled = !!chat.session.settledAt;
    if (!settled) entry.open++;
    if (working) entry.working++;
    if (
      filter === 'all' ||
      (filter === 'open' && !settled) ||
      (filter === 'working' && working) ||
      (filter === 'settled' && settled)
    )
      entry.shown.push(chat);
  }

  return (
    <>
      <TopBar />
      <div className="@container min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[max(2rem,var(--safe-bottom))]">
        {error && (
          <div className="px-5 py-2">
            <ErrorText error={error} />
          </div>
        )}
        {agents.length === 0 ? (
          loading ? (
            <Loading />
          ) : (
            !error && (
              <div className="home-sky relative flex h-full flex-col items-center justify-center gap-4 px-5 text-center">
                <AgentAvatar name="agenthold" className="size-24" />
                <h1 className="text-2xl font-medium tracking-tight">
                  Welcome to agenthold
                </h1>
                <p className="max-w-sm text-sm text-muted-foreground">
                  Create your first agent to start a thread and follow its work
                  here.
                </p>
                <Button onClick={openNewAgent}>
                  <Plus className="size-4" />
                  New agent
                </Button>
              </div>
            )
          )
        ) : (
          <div className="home-sky relative min-h-full">
            <div className="mx-auto max-w-6xl px-4 pt-3 @xl:px-8 @3xl:px-12">
              <section aria-label="Agents">
                <div className="flex justify-end">
                  <HomeFilters />
                </div>
                {visible.length ? (
                  <div className="home-agents py-6 @2xl:py-12">
                    {visible.map((agent) => {
                      const { open, working, shown } = byAgent.get(agent.id)!;
                      return (
                        <div
                          key={agent.id}
                          className="flex min-w-0 flex-col items-center"
                        >
                          <AgentOrbit
                            agent={agent}
                            open={open}
                            working={working}
                            selected={false}
                            onSelect={() =>
                              void navigate({
                                to: '/a/$agentId',
                                params: { agentId: agent.id },
                              })
                            }
                          />
                          <AgentThreads
                            agentId={agent.id}
                            agentName={agent.name}
                            chats={shown}
                          />
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  <div className="py-20 text-center text-sm text-muted-foreground">
                    All agents are hidden.
                  </div>
                )}
              </section>
            </div>
          </div>
        )}
      </div>
    </>
  );
}

function useHomeFilters() {
  const search = useSearch({ from: '/app/' });
  const navigate = useNavigate();
  const change = (patch: Partial<typeof search>) =>
    void navigate({
      to: '/',
      search: { ...search, ...patch },
      replace: true,
      resetScroll: false,
    });

  return { search, change };
}

const THREAD_FILTERS = ['all', 'open', 'working', 'settled'] as const;

/** One quiet menu for which agents and which threads to show. */
function HomeFilters() {
  const { search, change } = useHomeFilters();
  const current = search.threads ?? 'all';
  const active =
    Number(!!search.hideOffline) +
    Number(!!search.hideSleeping) +
    Number(!!search.threads);
  return (
    <Menu
      align="end"
      trigger={({ open, toggle }) => (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label={active ? `Filters (${active})` : 'Filters'}
          title="Filters"
          onClick={toggle}
          className={cn(
            'text-subtle-foreground hover:text-foreground',
            active && 'text-foreground',
          )}
        >
          <ListFilter className="size-4" />
        </Button>
      )}
    >
      {() => (
        <>
          {(
            [
              ['hideSleeping', 'Hide sleeping'],
              ['hideOffline', 'Hide offline'],
            ] as const
          ).map(([key, label]) => (
            <MenuItem
              key={key}
              role="menuitemcheckbox"
              aria-checked={!!search[key]}
              onClick={() => change({ [key]: !search[key] || undefined })}
            >
              <Check
                aria-hidden
                className={cn('size-4', !search[key] && 'invisible')}
              />
              {label}
            </MenuItem>
          ))}
          {THREAD_FILTERS.map((key) => (
            <MenuItem
              key={key}
              role="menuitemradio"
              aria-checked={current === key}
              onClick={() =>
                change({ threads: key === 'all' ? undefined : key })
              }
            >
              <Check
                aria-hidden
                className={cn('size-4', current !== key && 'invisible')}
              />
              {key === 'all'
                ? 'All threads'
                : `${key[0].toUpperCase()}${key.slice(1)} threads`}
            </MenuItem>
          ))}
        </>
      )}
    </Menu>
  );
}
