import { useEffect, type CSSProperties, type Ref } from 'react';
import { Link } from '@tanstack/react-router';
import {
  ArrowLeft,
  ChevronLeft,
  ChevronRight,
  CornerDownRight,
  Folder,
  Settings,
  SquarePen,
} from 'lucide-react';
import { gitOf } from '@/components/layout/ThreadCard';
import { Button } from '@/components/ui/button';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { relTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';
import { accessOf } from '@/pages/AgentPage';
import { Planet, planetTint } from './Planet';
import { statusOf, type Orbiter } from './SolarSystem';
import { isWorking, ThreadStatus } from './threadStatus';

export type ThreadFilter = 'all' | 'open' | 'working' | 'settled';
const FILTERS: ThreadFilter[] = ['all', 'open', 'working', 'settled'];

export function matches(filter: ThreadFilter, s: ChatEntry['session']) {
  if (filter === 'open') return !s.settledAt;
  if (filter === 'working') return isWorking(s);
  if (filter === 'settled') return !!s.settledAt;
  return true;
}

/**
 * Inside one planet: the agent big on the left, every thread it has beside it
 * as moons, from the ones working now to the long settled.
 */
export function PlanetView({
  orbiter: o,
  threads,
  filter,
  onFilter,
  onClose,
  onStep,
  planetRef,
}: {
  orbiter: Orbiter;
  threads: ChatEntry[];
  filter: ThreadFilter;
  onFilter: (f: ThreadFilter) => void;
  onClose: () => void;
  onStep?: (dir: -1 | 1) => void;
  planetRef?: Ref<HTMLSpanElement>;
}) {
  const { agent } = o;
  const now = useNow(30_000);
  const counts = Object.fromEntries(
    FILTERS.map((f) => [
      f,
      threads.filter((c) => matches(f, c.session)).length,
    ]),
  ) as Record<ThreadFilter, number>;
  const shown = threads.filter((c) => matches(filter, c.session));
  const status = statusOf(agent, o.working.length);
  const canUse = accessOf(agent).canUse;

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
      const t = e.target as HTMLElement | null;
      if (t?.closest('input, textarea, [contenteditable], [role="menu"]'))
        return;
      if (e.key === 'Escape') onClose();
      else if (onStep && e.key === 'ArrowLeft') onStep(-1);
      else if (onStep && e.key === 'ArrowRight') onStep(1);
      else return;
      e.preventDefault();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose, onStep]);

  return (
    <div
      className="planet-view"
      role="region"
      aria-label={`${agent.name} threads`}
      style={planetTint(agent.name)}
    >
      <div className="sticky top-0 z-10 flex justify-start px-3 pt-1 @xl:px-5">
        <Button
          variant="ghost"
          size="sm"
          className="arrive text-muted-foreground"
          style={{ '--arrive-delay': '500ms' } as CSSProperties}
          onClick={onClose}
          title="Back to the system (Esc)"
        >
          <ArrowLeft className="size-4" />
          All agents
        </Button>
      </div>
      <div className="mx-auto grid min-h-[calc(100%-2.5rem)] max-w-6xl content-center items-center gap-x-12 gap-y-8 px-5 pb-10 @3xl:grid-cols-[minmax(0,5fr)_minmax(0,7fr)] @3xl:px-12">
        <section className="flex flex-col items-center text-center">
          <span
            ref={planetRef}
            className="arrive grid place-items-center"
            style={{ '--arrive-delay': '450ms' } as CSSProperties}
          >
            <Planet
              name={agent.name}
              state={agent.state}
              open={o.open}
              working={o.working.length}
              size="clamp(6.5rem, min(36cqh, 30cqw), 18rem)"
            />
          </span>
          <div
            className="arrive mt-8 flex items-center gap-1"
            style={{ '--arrive-delay': '560ms' } as CSSProperties}
          >
            {onStep && (
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-subtle-foreground"
                aria-label="Previous agent"
                title="Previous agent (←)"
                onClick={() => onStep(-1)}
              >
                <ChevronLeft className="size-4" />
              </Button>
            )}
            <h1 className="min-w-0 truncate px-1 text-3xl font-semibold tracking-tight @3xl:text-4xl">
              {agent.name}
            </h1>
            {onStep && (
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-subtle-foreground"
                aria-label="Next agent"
                title="Next agent (→)"
                onClick={() => onStep(1)}
              >
                <ChevronRight className="size-4" />
              </Button>
            )}
          </div>
          <p
            className={cn(
              'arrive mt-1 text-sm text-muted-foreground',
              o.working.length > 0 &&
                agent.state === 'running' &&
                'text-success',
              agent.state === 'error' && 'text-destructive',
            )}
            style={{ '--arrive-delay': '600ms' } as CSSProperties}
          >
            {status}
          </p>
          <p
            className="arrive mt-3 font-mono text-2xs tracking-wider text-subtle-foreground uppercase"
            style={{ '--arrive-delay': '640ms' } as CSSProperties}
          >
            {[agent.harness, agent.model, agent.nodeName]
              .filter(Boolean)
              .join(' · ')}
          </p>
          <div
            className="arrive mt-5 flex items-center gap-1"
            style={{ '--arrive-delay': '680ms' } as CSSProperties}
          >
            {canUse && (
              <Button asChild size="sm" variant="secondary">
                <Link to="/new" search={{ agent: agent.id }}>
                  <SquarePen className="size-3.5" />
                  New thread
                </Link>
              </Button>
            )}
            <Button
              asChild
              size="icon-sm"
              variant="ghost"
              className="text-muted-foreground"
            >
              <Link
                to="/a/$agentId/settings"
                params={{ agentId: agent.id }}
                aria-label="Agent settings"
                title="Agent settings"
              >
                <Settings className="size-4" />
              </Link>
            </Button>
          </div>
        </section>

        <section
          className="arrive flex min-w-0 flex-col @3xl:max-h-[78cqh]"
          style={{ '--arrive-delay': '620ms' } as CSSProperties}
        >
          <div
            role="group"
            aria-label="Filter threads"
            className="mb-2 flex flex-wrap items-center gap-x-1 px-1"
          >
            {FILTERS.map((f) => (
              <button
                key={f}
                type="button"
                aria-pressed={f === filter}
                onClick={() => onFilter(f)}
                className={cn(
                  'relative cursor-pointer rounded-md px-2 py-1 text-xs transition-colors hover:text-foreground',
                  f === filter
                    ? 'text-foreground after:absolute after:inset-x-2 after:-bottom-0.5 after:h-px after:bg-(--tint)'
                    : 'text-subtle-foreground',
                )}
              >
                {f[0].toUpperCase() + f.slice(1)}{' '}
                <span className="text-subtle-foreground tabular-nums">
                  {counts[f]}
                </span>
              </button>
            ))}
          </div>
          {shown.length ? (
            <ul
              aria-label="Agent threads"
              className="-mx-1 min-h-0 overflow-y-auto overscroll-contain pb-6 [scrollbar-width:thin] @3xl:[mask-image:linear-gradient(black_calc(100%-3rem),transparent)]"
            >
              {shown.map(({ session }, i) => {
                const project = gitOf(session)?.project;
                const working = isWorking(session);
                const title = session.title || 'New thread';
                return (
                  <li
                    key={session.id}
                    className="rise"
                    style={
                      {
                        '--i': i,
                        '--rise-delay': '650ms',
                      } as CSSProperties
                    }
                  >
                    <Link
                      to="/a/$agentId"
                      params={{ agentId: agent.id }}
                      search={{ s: session.id }}
                      title={title}
                      className="group flex items-center gap-3 rounded-xl px-3 py-2.5 transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <span
                        className="moon-glyph"
                        data-kind={
                          working
                            ? 'working'
                            : session.settledAt
                              ? 'settled'
                              : 'open'
                        }
                      />
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span
                          className={cn(
                            'truncate text-sm',
                            session.settledAt && 'text-muted-foreground',
                          )}
                        >
                          {session.origin && (
                            <CornerDownRight
                              className="mr-1 inline size-3.5 align-[-2px] text-subtle-foreground"
                              aria-label="Sub-thread"
                            />
                          )}
                          {title}
                        </span>
                        <span className="mt-0.5 flex min-w-0 items-center gap-3 text-xs text-subtle-foreground [&_svg]:size-3">
                          <span className="flex shrink-0 items-center gap-1 [&>span]:flex [&>span]:items-center [&>span]:gap-1">
                            <ThreadStatus session={session} now={now} />
                          </span>
                          {project && (
                            <span className="flex min-w-0 items-center gap-1">
                              <Folder className="shrink-0" aria-hidden />
                              <span className="truncate">{project}</span>
                            </span>
                          )}
                        </span>
                      </span>
                      <time
                        dateTime={session.updatedAt}
                        className="shrink-0 text-xs text-subtle-foreground tabular-nums"
                      >
                        {relTime(session.updatedAt, now)}
                      </time>
                    </Link>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="px-3 py-10 text-sm text-muted-foreground">
              {filter === 'all'
                ? 'No threads yet. An empty orbit.'
                : 'No threads match.'}
            </p>
          )}
        </section>
      </div>
    </div>
  );
}
