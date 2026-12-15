import type { CSSProperties } from 'react';
import type { SandboxState } from '@/api/queries';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import { cn } from '@/lib/utils';

/** Stable 0–1 numbers from a name, so each planet keeps its character. */
export function seeded(name: string, salt = 0) {
  let h = 2166136261 ^ salt;
  for (const c of name) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return (h >>> 0) / 4294967296;
}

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
 * An agent drawn as a planet: its blob with a glow in its own color, a ring on
 * about half of them, and a moon for each thread still open (bright while it
 * works). Size it with `--size` through `style` or `size`.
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
  const ringed = seeded(name, 7) < 0.55;
  const moons = Math.min(MAX_MOONS, Math.max(open, working));
  const lit = Math.min(working, moons);
  const tilt = Math.round((seeded(name, 3) - 0.5) * 44);
  return (
    <span
      aria-hidden
      data-state={state}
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
        {ringed && <span className="planet-ring back" />}
        <span className="planet-body">
          <AgentAvatar
            name={name}
            state={state}
            active={working > 0}
            className="size-full"
          />
        </span>
        {ringed && <span className="planet-ring front" />}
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
