import { useId, type CSSProperties, type ReactNode } from 'react';
import { isTransient, type SandboxState } from '@/api/queries';
import { stateLabel } from '@/components/AgentStateBadge';
import { useAgentWorking } from '@/hooks/useAgentWorking';
import { cn } from '@/lib/utils';

function hash(s: string): number {
  let h = 2166136261;
  for (const c of s) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return h >>> 0;
}

/** Small seeded PRNG (mulberry32), so a name always draws the same planet. */
export function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** Stable 0–1 numbers from a name, so each planet keeps its character. */
export function seeded(name: string, salt = 0) {
  let h = 2166136261 ^ salt;
  for (const c of name) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return (h >>> 0) / 4294967296;
}

export type BlobColor = {
  /** Lightness offset from the theme's --blob-l. */
  dl: number;
  chroma: number;
  hue: number;
};

export type AgentBlob = {
  /** Base color, then two that go with it. */
  colors: [BlobColor, BlobColor, BlobColor];
};

const round = (n: number) => Math.round(n * 100) / 100;

/** Hue offsets of the second and third color: analogous, split-complementary
 * or triadic, so some agents are calm and some are bright. */
const SCHEMES: [number, number][] = [
  [40, 80],
  [-45, 45],
  [150, 210],
  [120, 240],
  [60, -60],
];

/** An agent's colors, from its name: the same name always gets the same
 * three, which its planet and everything tinted after it are drawn in. */
export function blobFor(name: string): AgentBlob {
  const rand = rng(hash(name));
  const between = (lo: number, hi: number) => lo + rand() * (hi - lo);

  // Skip the draws that once shaped the old blob outline (a count, a turn and
  // two per point), so every agent keeps the colors it always had.
  const skip = 1 + 2 * (5 + Math.floor(rand() * 3));
  for (let i = 0; i < skip; i++) rand();

  const hue = Math.floor(rand() * 360);
  const [o1, o2] = SCHEMES[Math.floor(rand() * SCHEMES.length)];
  const color = (h: number): BlobColor => ({
    dl: round(between(-0.07, 0.07)),
    chroma: round(between(0.13, 0.19)),
    hue: ((Math.round(h + between(-12, 12)) % 360) + 360) % 360,
  });
  rand(); // Once the angle of the blob's color spots; kept for the same reason.

  return {
    colors: [color(hue), color(hue + o1), color(hue + o2)],
  };
}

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

type Kind = 'gas' | 'rock' | 'ice';

const c = (color: BlobColor, dl = 0, chroma = 1) =>
  `oklch(calc(var(--blob-l) + ${(color.dl + dl).toFixed(2)}) ${(color.chroma * chroma).toFixed(3)} ${color.hue})`;

/** A wavy band across the globe, seamless every 100 units so it can turn. */
function band(y: number, h: number, amp: number, k: number, phase: number) {
  const edge = (y0: number, from: number, to: number, step: number) => {
    let d = '';
    for (let x = from; step > 0 ? x <= to : x >= to; x += step)
      d += `${d ? 'L' : 'M'}${x} ${(y0 + amp * Math.sin((x / 100) * Math.PI * 2 * k + phase)).toFixed(2)}`;
    return d;
  };
  return `${edge(y, 0, 100, 5)}${edge(y + h, 100, 0, -5).replace('M', 'L')}Z`;
}

/** A soft, lumpy landmass around a point. */
function land(rand: () => number, cx: number, cy: number, r: number) {
  const n = 7;
  const pts = Array.from({ length: n }, (_, i) => {
    const a = (i / n) * Math.PI * 2;
    const d = r * (0.55 + rand() * 0.6);
    return [cx + Math.cos(a) * d, cy + Math.sin(a) * d * 0.8];
  });
  let d = '';
  for (let i = 0; i < n; i++) {
    const [x1, y1] = pts[i];
    const [x2, y2] = pts[(i + 1) % n];
    const mx = (x1 + x2) / 2;
    const my = (y1 + y2) / 2;
    d +=
      i === 0
        ? `M${mx.toFixed(1)} ${my.toFixed(1)}`
        : `Q${x1.toFixed(1)} ${y1.toFixed(1)} ${mx.toFixed(1)} ${my.toFixed(1)}`;
  }
  const [x0, y0] = pts[0];
  const [x1, y1] = pts[1];
  return `${d}Q${x0.toFixed(1)} ${y0.toFixed(1)} ${((x0 + x1) / 2).toFixed(1)} ${((y0 + y1) / 2).toFixed(1)}Z`;
}

/** The surface, drawn twice side by side so it can turn without a seam. */
function Surface({ kind, name }: { kind: Kind; name: string }) {
  const rand = rng(Math.floor(seeded(name, 29) * 2 ** 32));
  const [c0, c1, c2] = blobFor(name).colors;
  const tile: ReactNode[] = [];
  if (kind === 'gas') {
    let y = 4;
    let i = 0;
    while (y < 96) {
      const h = 4 + rand() * 11;
      const col = [c0, c1, c2][i % 3];
      tile.push(
        <path
          key={`b${i}`}
          d={band(
            y,
            h,
            0.6 + rand() * 1.8,
            1 + Math.floor(rand() * 3),
            rand() * 6,
          )}
          style={{ fill: c(col, (rand() - 0.5) * 0.12) }}
          fillOpacity={(0.35 + rand() * 0.45).toFixed(2)}
        />,
      );
      if (rand() < 0.45)
        tile.push(
          <path
            key={`l${i}`}
            d={band(y + h - 0.4, 0.7, 0.8, 2, rand() * 6)}
            fill="black"
            fillOpacity="0.14"
          />,
        );
      y += h * (0.7 + rand() * 0.5);
      i++;
    }
    // A great storm, somewhere south of the equator.
    const sx = 15 + rand() * 70;
    const sy = 55 + rand() * 18;
    tile.push(
      <g key="storm">
        <ellipse
          cx={sx}
          cy={sy}
          rx={7}
          ry={3.6}
          style={{ fill: c(c2, -0.06) }}
          fillOpacity="0.85"
        />
        <ellipse
          cx={sx - 0.8}
          cy={sy - 0.4}
          rx={4}
          ry={1.8}
          style={{ fill: c(c2, 0.1, 0.7) }}
          fillOpacity="0.8"
        />
      </g>,
    );
  } else if (kind === 'rock') {
    for (let i = 0; i < 6; i++)
      tile.push(
        <path
          key={`m${i}`}
          d={land(rand, rand() * 100, 18 + rand() * 64, 9 + rand() * 13)}
          style={{ fill: c(i % 3 ? c1 : c2, -0.04 - rand() * 0.06) }}
          fillOpacity={(0.55 + rand() * 0.35).toFixed(2)}
        />,
      );
    for (let i = 0; i < 6; i++) {
      const x = rand() * 100;
      const y = 15 + rand() * 70;
      const r = 1.2 + rand() * 3.2;
      tile.push(
        <g key={`c${i}`}>
          <circle cx={x} cy={y} r={r} fill="black" fillOpacity="0.16" />
          <circle
            cx={x - r * 0.25}
            cy={y - r * 0.25}
            r={r * 0.75}
            fill="none"
            stroke="white"
            strokeOpacity="0.14"
            strokeWidth={0.5}
          />
        </g>,
      );
    }
  } else {
    for (let i = 0; i < 5; i++)
      tile.push(
        <path
          key={`s${i}`}
          d={band(
            20 + rand() * 60,
            1 + rand() * 3,
            1.5,
            1 + (i % 2),
            rand() * 6,
          )}
          fill="white"
          fillOpacity={(0.08 + rand() * 0.14).toFixed(2)}
        />,
      );
    tile.push(
      <path
        key="sea"
        d={land(rand, rand() * 100, 50, 16)}
        style={{ fill: c(c1, -0.08) }}
        fillOpacity="0.35"
      />,
    );
  }
  return (
    <g className="globe-spin">
      <g>{tile}</g>
      <g transform="translate(100 0)">{tile}</g>
    </g>
  );
}

/** A world in the agent's colors, lit from the upper left. */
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
  const id = useId().replace(/[^\w-]/g, '');
  const [c0, c1, c2] = blobFor(name).colors;
  const k = seeded(name, 17);
  const kind: Kind = k < 0.45 ? 'gas' : k < 0.75 ? 'rock' : 'ice';
  const mood = state ? moodFor(state) : undefined;
  return (
    <svg
      viewBox="0 0 100 100"
      {...(label
        ? { role: 'img', 'aria-label': label }
        : { 'aria-hidden': true })}
      className={cn('globe size-full', className)}
      data-mood={mood}
      data-active={active || undefined}
      data-transient={(state && isTransient(state)) || undefined}
      style={
        {
          '--spin': `${(active ? 26 : 70) + seeded(name, 23) * 40}s`,
        } as CSSProperties
      }
    >
      <defs>
        <clipPath id={`${id}c`}>
          <circle cx="50" cy="50" r="46" />
        </clipPath>
        <linearGradient id={`${id}b`} x1="0" y1="0" x2="0.3" y2="1">
          {kind === 'ice' ? (
            <>
              <stop offset="0" style={{ stopColor: c(c0, 0.16, 0.45) }} />
              <stop offset="1" style={{ stopColor: c(c1, 0.06, 0.6) }} />
            </>
          ) : (
            <>
              <stop offset="0" style={{ stopColor: c(c0, 0.04) }} />
              <stop
                offset="1"
                style={{ stopColor: c(kind === 'rock' ? c0 : c1, -0.06) }}
              />
            </>
          )}
        </linearGradient>
        <radialGradient id={`${id}s`} cx="0.36" cy="0.32" r="0.78">
          <stop offset="0" stopColor="black" stopOpacity="0" />
          <stop offset="0.5" stopColor="black" stopOpacity="0" />
          <stop offset="0.82" stopColor="black" stopOpacity="0.42" />
          <stop offset="1" stopColor="black" stopOpacity="0.72" />
        </radialGradient>
        <radialGradient id={`${id}h`} cx="0.33" cy="0.27" r="0.32">
          <stop offset="0" stopColor="white" stopOpacity="0.38" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
        <radialGradient id={`${id}p`} cx="0.5" cy="0.5" r="0.5">
          <stop offset="0.6" stopColor="white" stopOpacity="0.85" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={`${id}r`} x1="0.2" y1="0.1" x2="0.8" y2="0.9">
          <stop
            offset="0"
            style={{ stopColor: c(c2, 0.2, 0.8) }}
            stopOpacity="0.9"
          />
          <stop
            offset="0.55"
            style={{ stopColor: c(c2, 0.1) }}
            stopOpacity="0"
          />
        </linearGradient>
      </defs>
      <g clipPath={`url(#${id}c)`}>
        <rect width="100" height="100" fill={`url(#${id}b)`} />
        <Surface kind={kind} name={name} />
        {kind === 'ice' && (
          <>
            <ellipse cx="50" cy="5" rx="34" ry="14" fill={`url(#${id}p)`} />
            <ellipse cx="50" cy="97" rx="28" ry="11" fill={`url(#${id}p)`} />
          </>
        )}
        <rect width="100" height="100" fill={`url(#${id}s)`} />
        <rect width="100" height="100" fill={`url(#${id}h)`} />
      </g>
      {/* Atmosphere: a thin lit rim on the side facing the light. */}
      <circle
        cx="50"
        cy="50"
        r="45.6"
        fill="none"
        stroke={`url(#${id}r)`}
        strokeWidth="1.6"
      />
      {mood === 'broken' && (
        <circle cx="82" cy="82" r="8" className="fill-destructive" />
      )}
    </svg>
  );
}
