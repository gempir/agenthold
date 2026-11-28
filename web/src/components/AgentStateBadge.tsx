import { Loader2, Moon } from 'lucide-react';
import { isTransient, type SandboxState } from '@/api/queries';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { useNow } from '@/lib/time';

const tones: Partial<
  Record<SandboxState, 'success' | 'neutral' | 'danger' | 'warning' | 'info'>
> = {
  running: 'success',
  sleeping: 'neutral',
  error: 'danger',
  unreachable: 'danger',
};

const labels: Partial<Record<SandboxState, string>> = {
  running: 'Running',
  sleeping: 'Asleep',
  creating: 'Creating…',
  starting: 'Waking…',
  stopping: 'Stopping…',
  rebuilding: 'Resetting system…',
  destroying: 'Deleting…',
  error: 'Error',
  unreachable: 'Node offline',
};

export const stateLabel = (s: SandboxState) => labels[s] ?? s;

/** Compact status glyph for list rows: a dot, a moon or a spinner. */
export function AgentStateDot({
  state,
  className,
}: {
  state: SandboxState;
  className?: string;
}) {
  const label = stateLabel(state);
  if (isTransient(state))
    return (
      <Loader2
        role="img"
        aria-label={label}
        className={cn('size-3 shrink-0 animate-spin text-info', className)}
      />
    );
  if (state === 'sleeping')
    return (
      <Moon
        role="img"
        aria-label={label}
        className={cn('size-3 shrink-0 text-subtle-foreground', className)}
      />
    );
  return (
    <span
      role="img"
      aria-label={label}
      className={cn(
        'inline-flex size-3 shrink-0 items-center justify-center',
        className,
      )}
    >
      <span
        className={cn(
          'size-2 rounded-full',
          state === 'running'
            ? 'bg-success'
            : state === 'error' || state === 'unreachable'
              ? 'bg-destructive'
              : 'bg-subtle-foreground',
        )}
      />
    </span>
  );
}

export function sleepsInText(sleepsAt: string, now: number): string {
  const ms = new Date(sleepsAt).getTime() - now;
  if (!Number.isFinite(ms) || ms < 60_000) return 'sleeps soon';
  return `sleeps in ${Math.floor(ms / 60_000)} min`;
}

export function AgentStateBadge({
  state,
  sleepsAt,
}: {
  state: SandboxState;
  sleepsAt?: string;
}) {
  const transient = isTransient(state);
  const now = useNow(30_000);
  const tone = transient ? 'info' : (tones[state] ?? 'warning');
  return (
    <>
      <Badge
        data-state={state}
        variant="soft"
        tone={tone}
        className="gap-1.5 px-2 py-1"
      >
        {transient ? (
          <Loader2 className="size-3 animate-spin" aria-hidden />
        ) : state === 'sleeping' ? (
          <Moon className="size-3" aria-hidden />
        ) : (
          <span
            aria-hidden
            className={cn(
              'size-1.5 rounded-full',
              state === 'running'
                ? 'bg-success'
                : state === 'error' || state === 'unreachable'
                  ? 'bg-destructive'
                  : 'bg-warning',
            )}
          />
        )}
        {labels[state] ?? state}
      </Badge>
      {state === 'running' && sleepsAt && (
        <span className="text-xs whitespace-nowrap text-subtle-foreground tabular-nums">
          {sleepsInText(sleepsAt, now)}
        </span>
      )}
    </>
  );
}
