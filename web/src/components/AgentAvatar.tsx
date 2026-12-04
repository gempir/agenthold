import { useId, type CSSProperties } from 'react';
import { isTransient, type SandboxState } from '@/api/queries';
import { stateLabel } from '@/components/AgentStateBadge';
import { cn } from '@/lib/utils';

/** Side of the drawing box; the blob is centred in it. */
const S = 32;
const C = S / 2;

function hash(s: string): number {
  let h = 2166136261;
  for (const c of s) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return h >>> 0;
}

/** Small seeded PRNG (mulberry32), so a name always draws the same blob. */
function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export type BlobColor = {
  /** Lightness offset from the theme's --blob-l. */
  dl: number;
  chroma: number;
  hue: number;
};

export type Spot = { cx: number; cy: number; r: number };

export type AgentBlob = {
  /** Closed, smooth outline in a 32×32 box. */
  path: string;
  /** Base fill, then the colors of the two spots blended over it. */
  colors: [BlobColor, BlobColor, BlobColor];
  spots: [Spot, Spot];
};

const round = (n: number) => Math.round(n * 100) / 100;

/** A smooth closed path through points (Catmull-Rom as cubic Béziers). */
function smoothClosed(pts: [number, number][]): string {
  const n = pts.length;
  const at = (i: number) => pts[(i + n) % n];
  let d = `M${round(pts[0][0])} ${round(pts[0][1])}`;
  for (let i = 0; i < n; i++) {
    const [x0, y0] = at(i - 1);
    const [x1, y1] = at(i);
    const [x2, y2] = at(i + 1);
    const [x3, y3] = at(i + 2);
    d += `C${round(x1 + (x2 - x0) / 6)} ${round(y1 + (y2 - y0) / 6)} ${round(
      x2 - (x3 - x1) / 6,
    )} ${round(y2 - (y3 - y1) / 6)} ${round(x2)} ${round(y2)}`;
  }
  return `${d}Z`;
}

/** Hue offsets of the second and third color: analogous, split-complementary
 * or triadic, so some agents are calm and some are bright. */
const SCHEMES: [number, number][] = [
  [40, 80],
  [-45, 45],
  [150, 210],
  [120, 240],
  [60, -60],
];

/** The blob for an agent name: an organic outline and three colors blended
 * as a mesh gradient. The same name always draws the same blob. */
export function blobFor(name: string): AgentBlob {
  const rand = rng(hash(name));
  const between = (lo: number, hi: number) => lo + rand() * (hi - lo);

  // Outline: 5–7 points around the centre at slightly different radii.
  const n = 5 + Math.floor(rand() * 3);
  const turn = rand() * Math.PI * 2;
  const pts: [number, number][] = [];
  for (let i = 0; i < n; i++) {
    const a = turn + (i / n) * Math.PI * 2 + between(-0.15, 0.15);
    const r = C * between(0.82, 0.98);
    pts.push([C + Math.cos(a) * r, C + Math.sin(a) * r]);
  }

  const hue = Math.floor(rand() * 360);
  const [o1, o2] = SCHEMES[Math.floor(rand() * SCHEMES.length)];
  const color = (h: number): BlobColor => ({
    dl: round(between(-0.07, 0.07)),
    chroma: round(between(0.13, 0.19)),
    hue: ((Math.round(h + between(-12, 12)) % 360) + 360) % 360,
  });

  // Two soft spots on opposite sides, so all three colors show.
  const a = rand() * Math.PI * 2;
  const spot = (angle: number): Spot => {
    const d = between(6, 10);
    return {
      cx: round(C + Math.cos(angle) * d),
      cy: round(C + Math.sin(angle) * d),
      r: round(between(14, 19)),
    };
  };

  return {
    path: smoothClosed(pts),
    colors: [color(hue), color(hue + o1), color(hue + o2)],
    spots: [spot(a), spot(a + Math.PI + between(-0.8, 0.8))],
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

/** The letter drawn inside a blob: the name's first letter or digit. */
export function monogramOf(name: string): string {
  const m = /[\p{L}\p{N}]/u.exec(name);
  return m ? m[0].toUpperCase() : '';
}

/** An agent's gradient blob. Its look comes from the name. Given a state, it
 * also shows it: opacity softens while asleep, turns monochrome and faded when
 * offline, swirls while waking or stopping, and a red dot marks errors.
 * Without a state it is decoration only. With monogram, the name's first
 * letter sits inside, so agents of similar colors still tell apart (meant for
 * sizes of 20px and up). */
export function AgentAvatar({
  name,
  state,
  active,
  monogram,
  className,
}: {
  name: string;
  state?: SandboxState;
  /** Works right now: the blob churns faster. */
  active?: boolean;
  /** Draws the name's first letter inside the blob. */
  monogram?: boolean;
  className?: string;
}) {
  const id = useId().replace(/[^\w-]/g, '');
  const blob = blobFor(name);
  const mood = state ? moodFor(state) : undefined;
  const [base, c1, c2] = blob.colors;
  // Every blob wobbles at its own pace and phase, so a list of them never pulses in unison.
  const h = hash(name);
  const style = {
    '--avatar-dur': `${2.5 + (h % 15) / 10}s`,
    '--avatar-delay': `-${((h >>> 8) % 70) / 10}s`,
  } as CSSProperties;
  return (
    <svg
      viewBox={`0 0 ${S} ${S}`}
      data-mood={mood}
      data-active={active || undefined}
      style={style}
      {...(state
        ? { role: 'img', 'aria-label': stateLabel(state) }
        : { 'aria-hidden': true })}
      className={cn('agent-avatar size-6 shrink-0', className)}
    >
      <defs>
        <clipPath id={`${id}c`}>
          <path d={blob.path} />
        </clipPath>
        {[c1, c2].map((c, i) => (
          <radialGradient key={i} id={`${id}g${i}`}>
            <stop offset="0" style={{ stopColor: blobCss(c) }} />
            <stop
              offset="1"
              style={{ stopColor: blobCss(c), stopOpacity: 0 }}
            />
          </radialGradient>
        ))}
        <radialGradient id={`${id}h`} cx="0.3" cy="0.25" r="0.6">
          <stop offset="0" stopColor="white" stopOpacity="0.35" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
      </defs>
      <g className="avatar-body">
        <g clipPath={`url(#${id}c)`}>
          <rect width={S} height={S} style={{ fill: blobCss(base) }} />
          <g className="avatar-mesh">
            {blob.spots.map((s, i) => (
              <g key={i} className={`avatar-spot avatar-spot-${i}`}>
                <circle {...s} fill={`url(#${id}g${i})`} />
              </g>
            ))}
          </g>
          {[
            [11, 3],
            [19, 5],
            [15, 1],
          ].map(([x, k]) => (
            <circle
              key={x}
              cx={x}
              cy={28}
              r={1.3 + k / 4}
              className="avatar-bubble"
              style={{ animationDelay: `calc(var(--avatar-delay) * ${k / 3})` }}
            />
          ))}
          <rect width={S} height={S} fill={`url(#${id}h)`} />
        </g>
        {monogram && (
          <text
            x={C}
            y={C}
            dy="0.36em"
            textAnchor="middle"
            className="avatar-monogram"
            style={{ fill: `oklch(0.26 0.07 ${base.hue})` }}
          >
            {monogramOf(name)}
          </text>
        )}
      </g>
      {mood === 'broken' && (
        <circle cx={26} cy={26} r={5} className="fill-destructive" />
      )}
    </svg>
  );
}
