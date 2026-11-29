import type { CSSProperties } from 'react';
import { cn } from '@/lib/utils';

/** Up to two letters for an agent: "web-dev" → "WD", "builder" → "BU". */
export function initials(name: string): string {
  const words = name
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
    .map((w) => [...w]);
  if (words.length === 0) return '?';
  const two =
    words.length > 1 ? [words[0][0], words[1][0]] : words[0].slice(0, 2);
  return two.join('').toUpperCase();
}

/** A hue per agent, stable across sessions, so its threads are found by color. */
export function agentHue(name: string): number {
  let h = 0;
  for (const c of name) h = (h * 31 + (c.codePointAt(0) ?? 0)) >>> 0;
  // Golden-angle steps keep neighbouring hashes apart.
  return Math.round((h * 137.508) % 360);
}

/** An agent's initials in a small rounded square, in the agent's own tint. */
export function AgentBadge({
  name,
  className,
}: {
  name: string;
  className?: string;
}) {
  return (
    <span
      aria-hidden
      style={{ '--hue': agentHue(name) } as CSSProperties}
      className={cn(
        'flex size-4 shrink-0 items-center justify-center rounded-[5px] bg-[oklch(var(--tint-l)_var(--tint-c)_var(--hue)/var(--tint-soft))] text-[9px] leading-none font-semibold text-[oklch(var(--tint-l)_var(--tint-c)_var(--hue))]',
        className,
      )}
    >
      {initials(name)}
    </span>
  );
}
