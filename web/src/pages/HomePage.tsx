import { Link, useNavigate, useSearch } from '@tanstack/react-router';
import { Check, ListFilter, Plus, Settings, SquarePen, X } from 'lucide-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { AgentOrbit } from '@/components/home/AgentOrbit';
import { isWorking, ThreadTree } from '@/components/home/ThreadTree';
import { Crumb, TopBar } from '@/components/layout/TopBar';
import { useShell } from '@/components/layout/shell';
import { Button } from '@/components/ui/button';
import { Menu, MenuItem } from '@/components/ui/menu';
import { useChatIndex } from '@/hooks/useChatIndex';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';
import { cn } from '@/lib/utils';
import { accessOf } from './AgentPage';

export function HomePage() {
  useDocumentTitle('Home');
  const { openNewAgent } = useShell();
  const { agents, chats, loading, error } = useChatIndex();
  const search = useSearch({ from: '/app/' });
  const navigate = useNavigate({ from: '/app/' });
  const change = (patch: Partial<typeof search>) =>
    void navigate({
      to: '/',
      search: { ...search, ...patch },
      replace: true,
      resetScroll: false,
    });

  // Polling can reorder the chat index. Keep the agents in predictable places.
  const visible = agents
    .map(({ agent }) => agent)
    .filter(
      (a) =>
        !(search.hideOffline && a.state === 'unreachable') &&
        !(search.hideSleeping && a.state === 'sleeping'),
    )
    .sort((a, b) => a.name.localeCompare(b.name));
  const selected = visible.find((a) => a.id === search.agent);
  const counts = new Map(visible.map((a) => [a.id, { open: 0, working: 0 }]));
  const scoped = chats.filter(({ agent, session }) => {
    const count = counts.get(agent.id);
    if (!count) return false;
    if (!session.settledAt) count.open++;
    if (isWorking(session)) count.working++;
    return !selected || agent.id === selected.id;
  });
  const groups = {
    all: scoped,
    open: scoped.filter((c) => !c.session.settledAt),
    working: scoped.filter((c) => isWorking(c.session)),
    settled: scoped.filter((c) => c.session.settledAt),
  };
  const filter = search.threads ?? 'all';
  const matching = groups[filter];
  const hidden = Number(!!search.hideOffline) + Number(!!search.hideSleeping);
  const canStart = selected
    ? accessOf(selected).canUse
    : agents.some(({ agent }) => accessOf(agent).canUse);

  return (
    <>
      <TopBar
        actions={
          <>
            {!!agents.length && (
              <Button variant="ghost" size="sm" onClick={openNewAgent}>
                <Plus className="size-3.5" />
                New agent
              </Button>
            )}
            {canStart && (
              <Button asChild size="sm" className="ml-1">
                <Link to="/new" search={{ agent: selected?.id }}>
                  <SquarePen className="size-3.5" />
                  New thread
                </Link>
              </Button>
            )}
          </>
        }
      >
        <Crumb current>Home</Crumb>
      </TopBar>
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
          <div className="home-sky relative">
            <div className="mx-auto max-w-6xl px-4 pt-5 @xl:px-8 @3xl:px-12 @3xl:pt-8">
              <section aria-label="Agents">
                <div className="flex items-center justify-between">
                  <h1 className="flex items-baseline gap-2 text-xl font-semibold tracking-tight">
                    Agents{' '}
                    <span className="text-sm font-normal text-muted-foreground tabular-nums">
                      {visible.length}
                      {visible.length !== agents.length &&
                        ` of ${agents.length}`}
                    </span>
                  </h1>
                  <Menu
                    align="end"
                    trigger={({ open, toggle }) => (
                      <Button
                        variant={hidden ? 'secondary' : 'ghost'}
                        size="sm"
                        aria-haspopup="menu"
                        aria-expanded={open}
                        onClick={toggle}
                      >
                        <ListFilter className="size-4" />
                        Agent filters{hidden ? ` (${hidden})` : ''}
                      </Button>
                    )}
                  >
                    {() => (
                      <>
                        {(
                          [
                            ['hideSleeping', 'Hide sleeping', 'sleeping'],
                            ['hideOffline', 'Hide offline', 'unreachable'],
                          ] as const
                        ).map(([key, label, state]) => (
                          <MenuItem
                            key={key}
                            role="menuitemcheckbox"
                            aria-checked={!!search[key]}
                            onClick={() =>
                              change({
                                [key]: !search[key] || undefined,
                                agent:
                                  selected?.state === state
                                    ? undefined
                                    : selected?.id,
                              })
                            }
                          >
                            <Check
                              aria-hidden
                              className={cn(
                                'size-4',
                                !search[key] && 'invisible',
                              )}
                            />
                            {label}
                          </MenuItem>
                        ))}
                      </>
                    )}
                  </Menu>
                </div>
                {visible.length ? (
                  <div className="home-agents flex flex-wrap justify-center gap-y-7 py-7 @2xl:py-12">
                    {visible.map((agent) => (
                      <AgentOrbit
                        key={agent.id}
                        agent={agent}
                        {...counts.get(agent.id)!}
                        selected={selected === agent}
                        onSelect={() =>
                          change({
                            agent: selected === agent ? undefined : agent.id,
                          })
                        }
                      />
                    ))}
                  </div>
                ) : (
                  <div className="flex flex-col items-center gap-3 py-20 text-sm text-muted-foreground">
                    All agents are hidden.
                    <Button
                      variant="secondary"
                      onClick={() =>
                        change({
                          hideOffline: undefined,
                          hideSleeping: undefined,
                          agent: undefined,
                        })
                      }
                    >
                      Show all agents
                    </Button>
                  </div>
                )}
              </section>
              {!!visible.length && (
                <section aria-label="Threads">
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
                    <div className="flex min-w-0 items-center gap-2">
                      <h2 className="text-xl font-semibold tracking-tight">
                        Threads
                      </h2>
                      {selected && (
                        <>
                          <Button
                            variant="secondary"
                            size="sm"
                            className="min-w-0"
                            aria-label="Show all agents"
                            onClick={() => change({ agent: undefined })}
                          >
                            <AgentAvatar
                              name={selected.name}
                              className="size-4"
                            />
                            <span className="truncate">{selected.name}</span>
                            <X className="size-3.5 shrink-0" />
                          </Button>
                          <Button
                            asChild
                            size="icon-sm"
                            variant="ghost"
                            className="shrink-0 text-muted-foreground"
                          >
                            <Link
                              to="/a/$agentId/settings"
                              params={{ agentId: selected.id }}
                              aria-label="Agent settings"
                              title="Agent settings"
                            >
                              <Settings className="size-4" />
                            </Link>
                          </Button>
                        </>
                      )}
                    </div>
                    <div
                      role="group"
                      aria-label="Filter threads"
                      className="flex max-w-full items-center gap-0.5 rounded-xl bg-sidebar p-1"
                    >
                      {(['all', 'open', 'working', 'settled'] as const).map(
                        (key) => (
                          <Button
                            key={key}
                            size="sm"
                            variant="ghost"
                            aria-pressed={key === filter}
                            onClick={() =>
                              change({
                                threads: key === 'all' ? undefined : key,
                              })
                            }
                            className={cn(
                              'min-w-0 gap-1 px-2 capitalize @lg:gap-1.5 @lg:px-3',
                              key === filter
                                ? 'bg-popover shadow-control hover:bg-popover'
                                : 'text-muted-foreground',
                            )}
                          >
                            {key[0].toUpperCase() + key.slice(1)}
                            <span className="text-2xs text-subtle-foreground tabular-nums @max-xs:hidden">
                              {groups[key].length}
                            </span>
                          </Button>
                        ),
                      )}
                    </div>
                  </div>
                  {matching.length > 0 ? (
                    <ThreadTree
                      key={`${selected?.id}-${filter}`}
                      chats={matching}
                    />
                  ) : loading ? (
                    <Loading />
                  ) : (
                    <div className="flex flex-col items-center gap-2 py-12 text-sm text-muted-foreground">
                      {filter === 'all'
                        ? 'No threads yet.'
                        : 'No matching threads.'}
                      {filter !== 'all' && (
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => change({ threads: undefined })}
                        >
                          Show all threads
                        </Button>
                      )}
                    </div>
                  )}
                </section>
              )}
            </div>
          </div>
        )}
      </div>
    </>
  );
}
