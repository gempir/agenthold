import { useEffect, useRef, useState } from 'react';
import { Shrink } from 'lucide-react';
import { formatTokens } from '@/components/chat/ChatStatus';
import type { ContextUsage } from '@/lib/session';
import { cn } from '@/lib/utils';

/** Fill at which the ring warns that the context is nearly full. */
const WARN = 80;
const FULL = 95;

/**
 * How full the conversation's context window is, as a small ring in the
 * composer's toolbar. Hovering shows the numbers; clicking pins them with
 * a way to compact the conversation (natively when the harness has a
 * /compact command, else by asking the agent to summarize).
 */
export function ContextRing({
  usage,
  native,
  onCompact,
  disabled,
}: {
  usage: ContextUsage | null;
  /** The harness compacts on its own command. */
  native: boolean;
  onCompact?: () => void;
  disabled?: boolean;
}) {
  const [hover, setHover] = useState(false);
  const [pinned, setPinned] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!pinned) return;
    const down = (e: MouseEvent) => {
      if (!root.current?.contains(e.target as Node)) setPinned(false);
    };
    const key = (e: KeyboardEvent) => e.key === 'Escape' && setPinned(false);
    document.addEventListener('mousedown', down);
    document.addEventListener('keydown', key);
    return () => {
      document.removeEventListener('mousedown', down);
      document.removeEventListener('keydown', key);
    };
  }, [pinned]);
  if (!usage || (usage.used <= 0 && usage.size <= 0)) return null;
  const pct =
    usage.size > 0
      ? Math.min(100, Math.round((usage.used / usage.size) * 100))
      : null;
  const numbers =
    usage.size > 0
      ? `${formatTokens(usage.used)} / ${formatTokens(usage.size)}`
      : `${formatTokens(usage.used)} tokens`;
  const tone =
    pct === null || pct < WARN
      ? 'text-muted-foreground'
      : pct < FULL
        ? 'text-warning'
        : 'text-destructive';
  const R = 6.5;
  const C = 2 * Math.PI * R;
  const open = pinned || hover;
  return (
    <div
      ref={root}
      className="relative"
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
    >
      <button
        type="button"
        data-testid="context-ring"
        aria-label={`Context window: ${numbers}${pct !== null ? ` (${pct}%)` : ''}`}
        aria-expanded={pinned}
        aria-haspopup="dialog"
        onClick={() => setPinned((p) => !p)}
        className={cn(
          'pressable flex h-7 shrink-0 items-center gap-1 rounded-full px-1.5 text-2xs font-medium tabular-nums hover:bg-hover focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
          tone,
          pinned && 'bg-hover',
        )}
      >
        <svg width={16} height={16} viewBox="0 0 16 16" aria-hidden>
          <circle
            cx={8}
            cy={8}
            r={R}
            fill="none"
            stroke="currentColor"
            strokeOpacity={0.22}
            strokeWidth={2.25}
          />
          {pct !== null && (
            <circle
              cx={8}
              cy={8}
              r={R}
              fill="none"
              stroke="currentColor"
              strokeWidth={2.25}
              strokeLinecap="round"
              strokeDasharray={`${(Math.max(pct, 3) / 100) * C} ${C}`}
              transform="rotate(-90 8 8)"
              className="transition-[stroke-dasharray] duration-500 ease-(--ease-spring)"
            />
          )}
        </svg>
        {pct !== null && pct >= WARN && <span>{pct}%</span>}
      </button>
      {open && (
        <div
          role="dialog"
          aria-label="Context window"
          className="material materialize absolute bottom-full left-1/2 z-40 mb-2 w-60 origin-bottom -translate-x-1/2 rounded-xl border border-border p-3 text-xs text-popover-foreground"
        >
          <div className="flex items-baseline justify-between gap-2">
            <span className="font-medium">Context window</span>
            {pct !== null && (
              <span className={cn('tabular-nums', tone)}>{pct}%</span>
            )}
          </div>
          <p className="mt-0.5 text-muted-foreground tabular-nums">
            {usage.size > 0
              ? `${usage.used.toLocaleString()} of ${usage.size.toLocaleString()} tokens`
              : `${usage.used.toLocaleString()} tokens used`}
          </p>
          {pct !== null && (
            <span className="mt-2 block h-1.5 overflow-hidden rounded-full bg-selected">
              <span
                className={cn(
                  'block h-full rounded-full bg-current',
                  pct < WARN ? 'text-info' : tone,
                )}
                style={{ width: `${Math.max(pct, 2)}%` }}
              />
            </span>
          )}
          {onCompact && (
            <>
              <p className="mt-2.5 text-2xs text-muted-foreground">
                {native
                  ? 'Compacting summarizes earlier messages to free the window.'
                  : 'This harness has no /compact: the agent is asked to summarize instead.'}
              </p>
              <button
                type="button"
                disabled={disabled}
                onClick={() => {
                  setPinned(false);
                  setHover(false);
                  onCompact();
                }}
                className="pressable mt-2 flex h-7 w-full items-center justify-center gap-1.5 rounded-lg bg-hover font-medium text-foreground hover:bg-selected disabled:opacity-50"
              >
                <Shrink className="size-3.5" aria-hidden />
                {native ? 'Compact now' : 'Summarize to free context'}
              </button>
            </>
          )}
        </div>
      )}
    </div>
  );
}
