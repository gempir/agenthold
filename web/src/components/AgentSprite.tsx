import type { CSSProperties } from 'react';
import { isTransient, type SandboxState } from '@/api/queries';
import { agentHue } from '@/components/AgentBadge';
import { stateLabel } from '@/components/AgentStateBadge';
import { cn } from '@/lib/utils';

const W = 12;
const H = 12;
const HALF = W / 2;

type Cell = readonly [x: number, y: number];

/** Small seeded PRNG (mulberry32) so a name always draws the same critter. */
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

function hash(s: string): number {
  let h = 2166136261;
  for (const c of s) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return h >>> 0;
}

export type Sprite = {
  /** Silhouette cells, mirrored left/right. */
  body: Cell[];
  /** Darker speckles on the body (spots, belly, texture). */
  marks: Cell[];
  hue: number;
};

const mirror = (cells: Cell[]): Cell[] => [
  ...cells,
  ...cells.map(([x, y]): Cell => [W - 1 - x, y]),
];

/** The critter for an agent name: a 12×12 left-right symmetric pixel sprite.
 * Rows 4–8 always hold the face, so every critter can show every expression. */
export function spriteFor(name: string): Sprite {
  const rand = rng(hash(name));
  const cells: Cell[] = [];
  // Head and torso: rows 2–10, each row a random width (face rows stay wide).
  for (let y = 2; y <= 10; y++) {
    const face = y >= 4 && y <= 8;
    const width = face
      ? 5 + Math.floor(rand() * 2)
      : 3 + Math.floor(rand() * 3);
    for (let x = HALF - width; x < HALF; x++) cells.push([x, y]);
  }
  // Top: antenna, horns, ears or nothing.
  const top = Math.floor(rand() * 5);
  if (top === 0) cells.push([5, 1], [5, 0]);
  else if (top === 1) cells.push([4, 1], [4, 0]);
  else if (top === 2) cells.push([2, 1], [2, 0], [3, 1]);
  else if (top === 3) cells.push([3, 1], [4, 1]);
  // Feet.
  if (rand() < 0.7) cells.push([2, 11], [3, 11]);
  else cells.push([4, 11], [5, 11]);
  // Arms stick out of the sides.
  if (rand() < 0.5) cells.push([0, 6 + Math.floor(rand() * 3)]);

  const key = new Set(cells.map(([x, y]) => `${x},${y}`));
  const marks: Cell[] = [];
  for (let y = 2; y <= 10; y++)
    for (let x = 0; x < HALF; x++) {
      const face = y >= 4 && y <= 8 && x >= 2 && x <= 4;
      const mouth = y >= 7 && y <= 8 && x >= 4;
      if (key.has(`${x},${y}`) && !face && !mouth && rand() < 0.14)
        marks.push([x, y]);
    }
  return {
    body: mirror(cells),
    marks: mirror(marks),
    hue: agentHue(name),
  };
}

export type Mood = 'awake' | 'asleep' | 'busy' | 'broken';

export function moodFor(state: SandboxState): Mood {
  if (state === 'sleeping') return 'asleep';
  if (state === 'error' || state === 'unreachable') return 'broken';
  if (isTransient(state)) return 'busy';
  return 'awake';
}

const px = (cells: Cell[], key: string) =>
  cells.map(([x, y]) => (
    <rect key={`${key}${x},${y}`} x={x} y={y} width={1} height={1} />
  ));

/** The face, in pixels, for each mood. Left eye at x=3, right at x=8. */
function Face({ mood }: { mood: Mood }) {
  if (mood === 'asleep')
    return (
      <>
        <g className="sprite-face">
          {px(
            [
              [2, 5],
              [3, 5],
              [4, 5],
              [7, 5],
              [8, 5],
              [9, 5],
            ],
            'e',
          )}
          {px(
            [
              [5, 8],
              [6, 8],
            ],
            'm',
          )}
        </g>
      </>
    );
  if (mood === 'broken')
    return (
      <g className="sprite-face">
        {px(
          [
            [2, 4],
            [4, 4],
            [3, 5],
            [2, 6],
            [4, 6],
            [7, 4],
            [9, 4],
            [8, 5],
            [7, 6],
            [9, 6],
            [4, 8],
            [5, 7],
            [6, 7],
            [7, 8],
          ],
          'x',
        )}
      </g>
    );
  if (mood === 'busy')
    return (
      <g className="sprite-face">
        <g className="sprite-look">
          {px(
            [
              [3, 4],
              [3, 5],
              [8, 4],
              [8, 5],
            ],
            'e',
          )}
        </g>
        {px(
          [
            [5, 8],
            [6, 8],
          ],
          'm',
        )}
      </g>
    );
  return (
    <g className="sprite-face">
      <g className="sprite-blink">
        {px(
          [
            [3, 4],
            [3, 5],
            [8, 4],
            [8, 5],
          ],
          'e',
        )}
      </g>
      {px(
        [
          [4, 7],
          [5, 8],
          [6, 8],
          [7, 7],
        ],
        'm',
      )}
    </g>
  );
}

/** An agent's pixel critter. Its look comes from the name; its face and motion
 * follow the agent's state: awake and blinking, asleep with floating Zs,
 * bobbing while waking or stopping, cross-eyed when something is wrong. */
export function AgentSprite({
  name,
  state = 'running',
  className,
}: {
  name: string;
  state?: SandboxState;
  className?: string;
}) {
  const sprite = spriteFor(name);
  const mood = moodFor(state);
  return (
    <svg
      role="img"
      aria-label={stateLabel(state)}
      viewBox={`0 0 ${W} ${H}`}
      shapeRendering="crispEdges"
      data-mood={mood}
      style={{ '--hue': sprite.hue } as CSSProperties}
      className={cn('agent-sprite size-6 shrink-0', className)}
    >
      <g className="sprite-body">
        <g className="fill-[oklch(var(--tint-l)_var(--tint-c)_var(--hue))]">
          {px(sprite.body, 'b')}
        </g>
        <g className="fill-[oklch(var(--tint-l)_var(--tint-c)_var(--hue))] brightness-75">
          {px(sprite.marks, 'k')}
        </g>
        <g className="fill-[oklch(0.2_0.03_var(--hue))]">
          <Face mood={mood} />
        </g>
      </g>
      {mood === 'asleep' && (
        <g className="sprite-zs fill-[oklch(var(--tint-l)_var(--tint-c)_var(--hue))]">
          <rect className="sprite-z1" x={9} y={0} width={2} height={1} />
          <rect className="sprite-z2" x={10} y={0} width={1} height={1} />
        </g>
      )}
    </svg>
  );
}
