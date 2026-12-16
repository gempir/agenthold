import { useState, type CSSProperties, type Ref } from 'react';
import type { Agent } from '@/api/queries';
import { stateLabel } from '@/components/AgentStateBadge';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { cn } from '@/lib/utils';
import { Planet, planetTint, seeded } from './Planet';
import { Sun } from './Sun';
import { isWorking } from './threadStatus';

export type Orbiter = {
  agent: Agent;
  open: number;
  working: ChatEntry[];
};

/** How big each orbit is (as a share of the system) and how long it takes. */
export function orbitOf(i: number, n: number) {
  const step = Math.min(0.74 / n, 0.24);
  const f = 0.26 + step * (i + 1);
  // Kepler: the period grows with the orbit's size to the power of 1.5.
  const T = 160 * Math.pow(f / 0.5, 1.5);
  return { f, T, step };
}

export function statusOf(agent: Agent, working: number) {
  if (agent.state === 'running')
    return working ? `${working} working` : 'Ready';
  if (agent.state === 'unreachable') return 'Offline';
  return stateLabel(agent.state);
}

/**
 * The home page's sky: every agent a planet on its own orbit around a sun.
 * Orbits are ellipses (a tilted plane seen from above) and planets on the near
 * side pass in front of the sun. Hovering a planet or its orbit stops the
 * system and tells what that agent is working on; clicking dives in.
 */
export function SolarSystem({
  orbiters,
  onDive,
  zoomed,
  systemRef,
}: {
  orbiters: Orbiter[];
  onDive: (agent: Agent, planet: HTMLElement) => void;
  /** The camera is inside a planet (the page sets the transform). */
  zoomed?: boolean;
  systemRef?: Ref<HTMLDivElement>;
}) {
  const [hovered, setHovered] = useState<string>();
  const n = orbiters.length;
  const working = orbiters.reduce((s, o) => s + o.working.length, 0);
  const open = orbiters.reduce((s, o) => s + o.open, 0);
  return (
    <div
      ref={systemRef}
      className={cn('solar', (hovered || zoomed) && 'paused')}
      data-zoomed={zoomed ? '' : undefined}
      inert={zoomed}
    >
      <svg
        className="solar-orbits"
        viewBox="-1 -1 2 2"
        preserveAspectRatio="none"
        aria-hidden
      >
        {orbiters.map(({ agent }, i) => {
          const { f } = orbitOf(i, n);
          return (
            <g key={agent.id} style={planetTint(agent.name)}>
              <ellipse
                className="line"
                rx={f}
                ry={f}
                data-offline={agent.state === 'unreachable' || undefined}
                data-hovered={hovered === agent.id || undefined}
              />
              <ellipse
                className="hit"
                rx={f}
                ry={f}
                onMouseEnter={() => setHovered(agent.id)}
                onMouseLeave={() => setHovered(undefined)}
                onClick={(e) => {
                  const planet = (
                    e.currentTarget.ownerSVGElement?.parentElement ?? undefined
                  )?.querySelector<HTMLElement>(
                    `[data-agent="${CSS.escape(agent.id)}"] .planet`,
                  );
                  if (planet) onDive(agent, planet);
                }}
              />
            </g>
          );
        })}
      </svg>
      <div
        className="solar-sun group"
        title={`${n} ${n === 1 ? 'agent' : 'agents'} · ${working} working · ${open} open ${open === 1 ? 'thread' : 'threads'}`}
      >
        <Sun active={working > 0} paused={zoomed} />
      </div>
      {orbiters.map((o, i) => {
        const { f, T, step } = orbitOf(i, n);
        // Bigger planets where there is room; each a little different.
        const scale = 0.8 + seeded(o.agent.name, 5) * 0.4;
        const style = {
          '--f': f,
          '--T': `${T.toFixed(1)}s`,
          '--phase': seeded(o.agent.name, 1).toFixed(3),
          '--size': `clamp(1.5rem, calc(var(--W) * ${(step * 0.3 * scale).toFixed(4)}), ${(4.25 * scale).toFixed(2)}rem)`,
        } as CSSProperties;
        const isHovered = !zoomed && hovered === o.agent.id;
        const status = statusOf(o.agent, o.working.length);
        return (
          <div
            key={o.agent.id}
            className="orb"
            style={style}
            data-agent={o.agent.id}
            data-hovered={isHovered || undefined}
          >
            <div className="orb-x">
              <button
                type="button"
                className="solar-planet orb-depth"
                data-hovered={isHovered || undefined}
                aria-label={`${o.agent.name}, ${status}, ${o.open} open ${o.open === 1 ? 'thread' : 'threads'}`}
                aria-describedby={isHovered ? `tip-${o.agent.id}` : undefined}
                onMouseEnter={() => setHovered(o.agent.id)}
                onMouseLeave={() => setHovered(undefined)}
                onFocus={() => setHovered(o.agent.id)}
                onBlur={() => setHovered(undefined)}
                onClick={(e) => {
                  const planet =
                    e.currentTarget.querySelector<HTMLElement>('.planet');
                  if (planet) onDive(o.agent, planet);
                }}
              >
                <Planet
                  name={o.agent.name}
                  state={o.agent.state}
                  open={o.open}
                  working={o.working.length}
                />
                <span
                  className={cn(
                    'solar-label',
                    o.working.length > 0 &&
                      o.agent.state === 'running' &&
                      'text-success!',
                  )}
                >
                  {o.agent.name}
                </span>
                {isHovered && (
                  <PlanetTip id={`tip-${o.agent.id}`} orbiter={o} />
                )}
              </button>
            </div>
          </div>
        );
      })}
    </div>
  );
}

function PlanetTip({ id, orbiter: o }: { id: string; orbiter: Orbiter }) {
  const status = statusOf(o.agent, o.working.length);
  const shown = o.working.slice(0, 4);
  return (
    <span
      id={id}
      role="tooltip"
      className="solar-tip material materialize rounded-xl px-3 py-2.5 text-xs shadow-raised"
      style={planetTint(o.agent.name)}
    >
      <span className="flex items-baseline gap-2">
        <span className="text-sm font-semibold text-foreground">
          {o.agent.name}
        </span>
        <span
          className={cn(
            'text-muted-foreground',
            o.working.length > 0 && 'text-success',
            o.agent.state === 'error' && 'text-destructive',
          )}
        >
          {status}
        </span>
      </span>
      {shown.length > 0 ? (
        <span className="mt-2 grid gap-1.5">
          {shown.map(({ session }) => (
            <span
              key={session.id}
              className="flex items-center gap-2 text-foreground"
            >
              <span
                className="moon-glyph"
                data-kind={isWorking(session) ? 'working' : 'open'}
              />
              <span className="line-clamp-2 min-w-0">
                {session.title || 'New thread'}
              </span>
            </span>
          ))}
          {o.working.length > shown.length && (
            <span className="pl-4 text-subtle-foreground">
              and {o.working.length - shown.length} more working
            </span>
          )}
        </span>
      ) : (
        <span className="mt-1 block text-muted-foreground">
          Nothing running ·{' '}
          {o.open
            ? `${o.open} open ${o.open === 1 ? 'thread' : 'threads'}`
            : 'all threads settled'}
        </span>
      )}
    </span>
  );
}
