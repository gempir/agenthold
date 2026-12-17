import { useEffect, useRef, type CSSProperties } from 'react';
import { blobFor, mountPlanet, type BlobColor } from '@/lib/planet';
import { isTransient, type SandboxState } from '@/api/queries';
import { stateLabel } from '@/components/AgentStateBadge';
import { useAgentWorking } from '@/hooks/useAgentWorking';
import { cn } from '@/lib/utils';

export { blobFor, rng, seeded, kindFor } from '@/lib/planet';
export type { AgentBlob, BlobColor } from '@/lib/planet';

export const blobCss = ({ dl, chroma, hue }: BlobColor) =>
  `oklch(calc(var(--blob-l) + ${dl}) ${chroma} ${hue})`;

export type Mood = 'awake' | 'asleep' | 'busy' | 'offline' | 'broken';

export function moodFor(state: SandboxState): Mood {
  if (state === 'sleeping') return 'asleep';
  if (state === 'unreachable') return 'offline';
  if (state === 'error') return 'broken';
  if (isTransient(state)) return 'busy';
  return 'awake';
}

/** An agent's planet as an icon. Its look comes from the name. Given a state,
 * it also shows it: dimmed while asleep, grey when offline, pulsing while
 * waking or stopping, and a red dot marks errors. It turns while `active`;
 * given only `agentId`, while any thread of that agent works. Without a state
 * it is decoration only. */
export function AgentAvatar({
  agentId,
  active,
  ...props
}: {
  name: string;
  /** Turn whenever this agent has a working thread (unless `active` says). */
  agentId?: string;
  state?: SandboxState;
  /** Works right now: the planet turns. */
  active?: boolean;
  className?: string;
}) {
  if (agentId && active === undefined)
    return <AgentAvatarLive agentId={agentId} {...props} />;
  return <AgentGlobe active={active} {...props} />;
}

function AgentAvatarLive({
  agentId,
  ...props
}: {
  agentId: string;
  name: string;
  state?: SandboxState;
  className?: string;
}) {
  return <AgentGlobe active={useAgentWorking(agentId)} {...props} />;
}

function AgentGlobe({
  name,
  state,
  active,
  className,
}: {
  name: string;
  state?: SandboxState;
  active?: boolean;
  className?: string;
}) {
  return (
    <Globe
      name={name}
      state={state}
      active={active}
      label={state ? stateLabel(state) : undefined}
      className={cn('agent-avatar size-6 shrink-0', className)}
    />
  );
}

/** A world in the agent's colors, lit from the upper left and slowly
 * turning (briskly while it works). Its surface is generated from the name
 * (`@/lib/planet`); until it is ready, and where canvas is unavailable, the
 * agent's base color stands in. */
export function Globe({
  name,
  state,
  active,
  label,
  className,
}: {
  name: string;
  state?: SandboxState;
  active?: boolean;
  /** Names the globe for screen readers; without it, it is hidden. */
  label?: string;
  className?: string;
}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const planet = useRef<ReturnType<typeof mountPlanet> | null>(null);
  const mood = state ? moodFor(state) : undefined;
  const still = mood === 'offline';
  const opts = useRef({ name, active, still });
  useEffect(() => {
    // Mounted once per canvas; later changes go through update().
    if (!canvas.current) return;
    const p = mountPlanet(canvas.current, opts.current);
    planet.current = p;
    return () => {
      p.unmount();
      planet.current = null;
    };
  }, []);
  useEffect(() => {
    const next = { name, active, still };
    const prev = opts.current;
    opts.current = next;
    if (
      prev.name !== next.name ||
      prev.active !== next.active ||
      prev.still !== next.still
    )
      planet.current?.update(next);
  }, [name, active, still]);
  const [base] = blobFor(name).colors;
  return (
    <span
      {...(label
        ? { role: 'img', 'aria-label': label }
        : { 'aria-hidden': true })}
      className={cn('globe size-full', className)}
      data-mood={mood}
      data-active={active || undefined}
      data-transient={(state && isTransient(state)) || undefined}
      style={{ '--globe-base': blobCss(base) } as CSSProperties}
    >
      <canvas ref={canvas} className="globe-canvas" />
      {mood === 'broken' && <span className="globe-flag bg-destructive" />}
    </span>
  );
}
