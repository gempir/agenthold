import { useState } from 'react';
import {
  Check,
  CircleAlert,
  Loader2,
  PauseCircle,
  Radar,
  RotateCw,
} from 'lucide-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { elapsed, useNow } from '@/lib/time';
import type { CompactionItem, PauseItem, RetryItem } from '@/lib/session';
import type { Session } from '@/api/queries';
import { cn } from '@/lib/utils';

export function ChatNotice({ children }: { children: string }) {
  return (
    <p className="flex items-center gap-3 text-2xs text-subtle-foreground before:h-px before:flex-1 before:bg-divider after:h-px after:flex-1 after:bg-divider">
      {children}
    </p>
  );
}

/** Token counts for people: 950, 12.3k, 1.2M. */
export function formatTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

/** A divider where the harness compacted the conversation's context. */
export function CompactionMarker({ item }: { item: CompactionItem }) {
  let label: string;
  switch (item.status) {
    case 'in_progress':
      label = 'Compacting context…';
      break;
    case 'failed':
      label = item.error
        ? `Context compaction failed: ${item.error}`
        : 'Context compaction did not finish';
      break;
    default: {
      label =
        item.trigger === 'auto'
          ? 'Context compacted automatically'
          : 'Context compacted';
      if (item.preTokens && item.postTokens)
        label += ` · ${formatTokens(item.preTokens)} → ${formatTokens(item.postTokens)} tokens`;
      else if (item.preTokens)
        label += ` · was ${formatTokens(item.preTokens)} tokens`;
    }
  }
  return (
    <p
      role={item.status === 'in_progress' ? 'status' : undefined}
      title="Earlier messages were summarized to free the model's context. The thread here keeps them in full."
      className="flex items-center gap-3 text-center text-2xs text-subtle-foreground before:h-px before:min-w-4 before:flex-1 before:bg-divider after:h-px after:min-w-4 after:flex-1 after:bg-divider"
    >
      {item.status === 'in_progress' && (
        <Loader2 className="size-3 animate-spin" aria-hidden />
      )}
      {label}
    </p>
  );
}

function formatBackoff(ms: number): string {
  if (ms < 1000) return `${ms}ms`;
  const secs = Math.round(ms / 100) / 10;
  return `${Number.isInteger(secs) ? secs.toFixed(0) : secs.toFixed(1)}s`;
}

/** Obvious inline card for an automatic retry (backoff countdown, active retry, or outcome). */
export function RetryBanner({ item }: { item: RetryItem }) {
  const isWaiting = item.status === 'waiting';
  const isRetrying = item.status === 'retrying';
  const isActive = isWaiting || isRetrying;
  const now = useNow(isWaiting ? 250 : 60_000);

  let countdownLabel = '';
  if (isWaiting) {
    const targetMs = item.retryAt ? Date.parse(item.retryAt) : Number.NaN;
    if (Number.isFinite(targetMs)) {
      const remMs = Math.max(0, targetMs - now);
      countdownLabel =
        remMs > 0
          ? `Retrying in ${Math.ceil(remMs / 1000)}s`
          : 'Starting retry…';
    } else if (item.backoffMs) {
      countdownLabel = `Retrying in ${formatBackoff(item.backoffMs)}`;
    } else {
      countdownLabel = 'Waiting to retry…';
    }
  }

  const cardClass = isActive
    ? 'border-warning/35 bg-warning-soft'
    : item.status === 'succeeded'
      ? 'border-success/30 bg-success-soft'
      : item.status === 'failed'
        ? 'border-destructive/30 bg-destructive-soft'
        : 'border-border bg-card/70';

  const title = isWaiting
    ? `Automatic retry · Attempt ${item.attempt} of ${item.maxAttempts}`
    : isRetrying
      ? `Retrying turn · Attempt ${item.attempt} of ${item.maxAttempts}`
      : item.status === 'succeeded'
        ? `Recovered on retry ${item.attempt} of ${item.maxAttempts}`
        : item.status === 'failed'
          ? `Retry ${item.attempt} of ${item.maxAttempts} failed`
          : `Retry ${item.attempt} of ${item.maxAttempts} cancelled`;

  const badge = isWaiting ? (
    <span className="shrink-0 rounded-md border border-warning/30 bg-background/60 px-2 py-0.5 text-2xs font-medium text-warning tabular-nums">
      {countdownLabel}
    </span>
  ) : isRetrying ? (
    <span className="shrink-0 rounded-md border border-warning/30 bg-background/60 px-2 py-0.5 text-2xs font-medium text-warning">
      <span className="shimmer">Running</span>
    </span>
  ) : item.status === 'succeeded' ? (
    <span className="shrink-0 rounded-md border border-success/25 bg-background/50 px-2 py-0.5 text-2xs font-medium text-success">
      Recovered
    </span>
  ) : item.status === 'failed' ? (
    <span className="shrink-0 rounded-md border border-destructive/25 bg-background/50 px-2 py-0.5 text-2xs font-medium text-destructive">
      Failed
    </span>
  ) : null;

  return (
    <div
      role={isActive ? 'status' : undefined}
      data-testid="retry-banner"
      data-retry-status={item.status}
      className={cn(
        'materialize grid gap-2 rounded-xl border px-3.5 py-2.5 text-sm shadow-xs',
        cardClass,
      )}
    >
      <div className="flex flex-wrap items-center gap-2">
        {item.status === 'succeeded' ? (
          <Check className="size-4 shrink-0 text-success" aria-hidden />
        ) : item.status === 'failed' ? (
          <CircleAlert
            className="size-4 shrink-0 text-destructive"
            aria-hidden
          />
        ) : (
          <RotateCw
            className={cn(
              'size-4 shrink-0',
              isActive ? 'text-warning' : 'text-muted-foreground',
              isRetrying && 'animate-spin',
            )}
            aria-hidden
          />
        )}
        <span
          className={cn(
            'min-w-0 flex-1 font-medium',
            item.status === 'failed'
              ? 'text-destructive'
              : item.status === 'cancelled'
                ? 'text-muted-foreground'
                : 'text-foreground',
          )}
        >
          {title}
        </span>
        {badge}
      </div>

      {isActive && item.maxAttempts > 1 && (
        <div
          aria-hidden
          className="flex items-center gap-1.5"
          title={`Attempt ${item.attempt} of ${item.maxAttempts}`}
        >
          {Array.from({ length: item.maxAttempts }, (_, i) => {
            const step = i + 1;
            return (
              <span
                key={step}
                className={cn(
                  'h-1 flex-1 rounded-full transition-colors',
                  step < item.attempt
                    ? 'bg-warning/50'
                    : step === item.attempt
                      ? 'bg-warning'
                      : 'bg-warning/15',
                )}
              />
            );
          })}
        </div>
      )}

      {(item.reason || (isWaiting && item.backoffMs)) && (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {item.reason && (
            <span>
              {item.status === 'succeeded'
                ? `After: ${item.reason}`
                : item.reason}
            </span>
          )}
          {isWaiting && item.backoffMs ? (
            <span className="tabular-nums">
              {item.reason ? ' · ' : ''}
              {formatBackoff(item.backoffMs)} backoff
            </span>
          ) : null}
        </p>
      )}
    </div>
  );
}

/** Inline card shown while a turn is paused waiting for host resources to recover. */
export function PauseBanner({ item }: { item: PauseItem }) {
  const isPaused = item.status === 'paused';
  const now = useNow(isPaused ? 1000 : 60_000, isPaused);
  const parsed = item.pausedAt ? Date.parse(item.pausedAt) : Number.NaN;
  const elapsedLabel =
    isPaused && Number.isFinite(parsed)
      ? elapsed(Math.max(0, now - parsed))
      : '';

  const cardClass = isPaused
    ? 'border-warning/35 bg-warning-soft'
    : item.status === 'resumed'
      ? 'border-success/30 bg-success-soft'
      : 'border-border bg-card/70';

  const title = isPaused
    ? 'Paused · Waiting for host resources'
    : item.status === 'resumed'
      ? 'Resumed after host resources recovered'
      : 'Paused turn cancelled';

  return (
    <div
      role={isPaused ? 'status' : undefined}
      data-testid="pause-banner"
      data-pause-status={item.status}
      className={cn(
        'materialize grid gap-1.5 rounded-xl border px-3.5 py-2.5 text-sm shadow-xs',
        cardClass,
      )}
    >
      <div className="flex flex-wrap items-center gap-2">
        {item.status === 'resumed' ? (
          <Check className="size-4 shrink-0 text-success" aria-hidden />
        ) : (
          <PauseCircle
            className={cn(
              'size-4 shrink-0',
              isPaused ? 'text-warning' : 'text-muted-foreground',
            )}
            aria-hidden
          />
        )}
        <span
          className={cn(
            'min-w-0 flex-1 font-medium',
            item.status === 'cancelled'
              ? 'text-muted-foreground'
              : 'text-foreground',
          )}
        >
          {title}
        </span>
        {isPaused && elapsedLabel && (
          <span className="shrink-0 rounded-md border border-warning/30 bg-background/60 px-2 py-0.5 text-2xs font-medium text-warning tabular-nums">
            {elapsedLabel}
          </span>
        )}
        {item.status === 'resumed' && (
          <span className="shrink-0 rounded-md border border-success/25 bg-background/50 px-2 py-0.5 text-2xs font-medium text-success">
            Resumed
          </span>
        )}
      </div>
      {item.reason && (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {isPaused
            ? `${item.reason} — this turn will resume automatically once load drops.`
            : item.reason}
        </p>
      )}
    </div>
  );
}

/** "Working 12s", counted from `since` (the turn's start) when known, else
 * from when this component mounted. With the agent's name, its blob churns in
 * place of the spinner. */
export function WorkingStatus({
  label = 'Working',
  tone = 'info',
  since,
  agentName,
  paused = false,
}: {
  label?: string;
  tone?: 'info' | 'warning';
  since?: string | null;
  agentName?: string;
  paused?: boolean;
}) {
  const [mounted] = useState(() => Date.now());
  const now = useNow(1000);
  const parsed = since ? Date.parse(since) : NaN;
  const start = Number.isNaN(parsed) ? mounted : parsed;
  return (
    <p
      role="status"
      className="flex items-center gap-2 text-sm text-muted-foreground"
    >
      {agentName ? (
        <AgentAvatar
          name={agentName}
          active={!paused}
          className="size-[26px] drop-shadow-[0_0_8px_#ffffff1f]"
        />
      ) : paused ? (
        <PauseCircle className="size-3.5 text-warning" aria-hidden />
      ) : (
        <Loader2
          className={cn(
            'size-3.5 animate-spin',
            tone === 'warning' ? 'text-warning' : 'text-info',
          )}
          aria-hidden
        />
      )}
      <span
        className={cn(
          'shimmer',
          agentName && tone === 'warning' && 'text-warning',
        )}
      >
        {label}
      </span>{' '}
      <span className="text-subtle-foreground tabular-nums">
        {elapsed(Math.max(0, now - start))}
      </span>
    </p>
  );
}

type BackgroundTask = NonNullable<Session['backgroundTasks']>[number];

/** What a task is called, or a fallback when the harness gave no name. */
export const taskName = (t: BackgroundTask) =>
  t.description?.trim() || 'a background task';

/**
 * The tasks (monitors, background shells, subagents) the agent left running
 * after its turn: the thread is not done, it watches something and will
 * pick up when that reports.
 */
export function BackgroundTasksStatus({ tasks }: { tasks: BackgroundTask[] }) {
  const now = useNow(1000, tasks.length > 0);
  if (tasks.length === 0) return null;
  return (
    <div
      role="status"
      aria-label={`${tasks.length} background task${tasks.length === 1 ? '' : 's'} running`}
      className="grid gap-1 text-sm text-muted-foreground"
    >
      {tasks.slice(0, 3).map((t, i) => (
        <p key={i} className="flex min-w-0 items-center gap-2">
          <Radar
            className="size-3.5 shrink-0 text-info motion-safe:animate-[spin_3s_linear_infinite]"
            aria-hidden
          />
          <span className="shrink-0">Watching</span>
          <span
            className="min-w-0 truncate font-mono text-xs text-foreground/80"
            title={taskName(t)}
          >
            {taskName(t)}
          </span>
          <span className="shrink-0 text-subtle-foreground tabular-nums">
            {elapsed(now - new Date(t.startedAt).getTime())}
          </span>
        </p>
      ))}
      {tasks.length > 3 && (
        <p className="pl-5.5 text-xs text-subtle-foreground">
          and {tasks.length - 3} more
        </p>
      )}
    </div>
  );
}
