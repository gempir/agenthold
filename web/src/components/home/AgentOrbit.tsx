import type { CSSProperties } from 'react';
import { Moon, Unplug } from 'lucide-react';
import type { Agent } from '@/api/queries';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import { stateLabel } from '@/components/AgentStateBadge';
import { cn } from '@/lib/utils';

export function AgentOrbit({
  agent,
  open,
  working,
  selected,
  onSelect,
}: {
  agent: Agent;
  open: number;
  working: number;
  selected: boolean;
  onSelect: () => void;
}) {
  const { name, state } = agent;
  const [base, glow] = blobFor(name).colors;
  const status =
    state === 'running'
      ? working
        ? `${working} working`
        : 'Ready'
      : state === 'unreachable'
        ? 'Offline'
        : stateLabel(state);
  // One satellite per open thread, up to the point where they would overlap.
  const satellites = Math.min(12, open);
  const style = {
    '--tint':
      state === 'unreachable' ? 'var(--muted-foreground)' : blobCss(base),
    '--glow':
      state === 'unreachable' ? 'var(--subtle-foreground)' : blobCss(glow),
    '--tilt': `${(base.hue % 35) - 17}deg`,
  } as CSSProperties;
  return (
    <button
      type="button"
      aria-pressed={selected}
      title={`${name} · ${status} · ${open} open ${open === 1 ? 'thread' : 'threads'}`}
      onClick={onSelect}
      style={style}
      className="home-agent pressable relative flex w-full min-w-0 cursor-pointer flex-col items-center rounded-2xl focus-visible:outline-2 focus-visible:outline-ring"
    >
      <span
        className="home-planet relative grid place-items-center"
        aria-hidden
      >
        <span className="home-orbit absolute inset-0">
          <span
            className="home-satellites absolute inset-0"
            data-working={working > 0}
          >
            {Array.from({ length: satellites }, (_, i) => (
              <span
                key={i}
                className="absolute inset-0"
                style={{
                  transform: `rotate(${base.hue + (i * 360) / satellites}deg)`,
                }}
              >
                <span className={cn('home-satellite', i < working && 'lit')} />
              </span>
            ))}
          </span>
        </span>
        <AgentAvatar
          name={name}
          active={working > 0}
          state={state}
          className="relative size-[70%]"
        />
      </span>
      <span className="mt-3 max-w-full truncate px-1 text-sm font-medium @2xl:text-base">
        {name}
      </span>
      <span
        className={cn(
          'mt-0.5 flex items-center gap-1 text-2xs text-muted-foreground @2xl:text-xs',
          state === 'error' && 'text-destructive',
          working > 0 && state === 'running' && 'text-success',
        )}
      >
        {state === 'sleeping' && <Moon className="size-3" aria-hidden />}
        {state === 'unreachable' && <Unplug className="size-3" aria-hidden />}
        {status}
      </span>
    </button>
  );
}
