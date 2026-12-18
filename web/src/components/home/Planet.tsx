import { type CSSProperties } from 'react';
import { type SandboxState } from '@/api/queries';
import {
  blobCss,
  blobFor,
  Globe,
  kindFor,
  rng,
  seeded,
} from '@/components/AgentAvatar';
import { cn } from '@/lib/utils';

export { seeded };

/** The colors a planet is drawn in, for things that belong to it. */
export function planetTint(name: string): CSSProperties {
  const [base, glow] = blobFor(name).colors;
  return {
    '--tint': blobCss(base),
    '--glow': blobCss(glow),
  } as CSSProperties;
}

const MAX_MOONS = 7;

/**
 * An agent drawn as a planet: a globe in the agent's colors (a banded gas
 * giant, a rocky world or an ice world), a fine ring on some of them, and a
 * moon for each thread still open (bright while it works). Size it with
 * `--size` through `style` or `size`.
 */
export function Planet({
  name,
  state,
  open = 0,
  working = 0,
  size,
  className,
  style,
}: {
  name: string;
  state?: SandboxState;
  open?: number;
  working?: number;
  size?: string;
  className?: string;
  style?: CSSProperties;
}) {
  const ringed = seeded(name, 7) < 0.4;
  const moons = Math.min(MAX_MOONS, Math.max(open, working));
  const lit = Math.min(working, moons);
  const tilt = Math.round((seeded(name, 3) - 0.5) * 36);
  return (
    <span
      aria-hidden
      data-state={state}
      data-kind={kindFor(name)}
      className={cn('planet', className)}
      style={
        {
          ...planetTint(name),
          '--tilt': `${tilt}deg`,
          ...(size ? { '--size': size } : {}),
          ...style,
        } as CSSProperties
      }
    >
      <span className="planet-plane">
        {ringed && <Ring name={name} half="back" />}
        <span className="planet-body">
          <Globe name={name} state={state} active={working > 0} />
        </span>
        {ringed && <Ring name={name} half="front" />}
        {moons > 0 && (
          <span className="planet-moons">
            {Array.from({ length: moons }, (_, i) => (
              <span
                key={i}
                className="orb"
                style={
                  {
                    '--f': 1 - (i % 3) * 0.12,
                    // Working moons hurry; idle ones drift.
                    '--T': `${(i < lit ? 7 : 16) + (i % 3) * 2.5}s`,
                    '--phase': ((i * 0.381966 + seeded(name, 11)) % 1).toFixed(
                      3,
                    ),
                  } as CSSProperties
                }
              >
                <span className="orb-x">
                  <span className={cn('planet-moon', i < lit && 'lit')} />
                </span>
              </span>
            ))}
          </span>
        )}
      </span>
    </span>
  );
}

/** Fine bands with a gap or two, like ice and dust seen from far away. */
function Ring({ name, half }: { name: string; half: 'back' | 'front' }) {
  const rand = rng(Math.floor(seeded(name, 19) * 2 ** 32));
  const bands: [number, number, number][] = [];
  let r = 49;
  while (r > 37) {
    const w = 0.3 + rand() * 1.1;
    bands.push([r, 0.12 + rand() * 0.4, w]);
    // Now and then a wider gap.
    r -= 1.1 + rand() * (rand() < 0.2 ? 3.2 : 1.4);
  }
  return (
    <svg
      className={`planet-ring ${half}`}
      viewBox="-50 -50 100 100"
      preserveAspectRatio="none"
    >
      {bands.map(([r, o, w]) => (
        <ellipse
          key={r}
          rx={r}
          ry={r}
          strokeOpacity={o.toFixed(2)}
          style={{ strokeWidth: `calc(var(--size) * ${(w / 85).toFixed(4)})` }}
        />
      ))}
    </svg>
  );
}
