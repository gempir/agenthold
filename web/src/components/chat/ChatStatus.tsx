import { useState } from 'react';
import {
  Radar,
  Check,
  ChevronRight,
  CircleAlert,
  Loader2,
  RotateCw,
} from 'lucide-react';
import { elapsed, useNow } from '@/lib/time';
import type { CompactionItem, RetryItem } from '@/lib/session';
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

/** A retry's cause in a few words: "server restart", "lost connection". */
export function retryCause(reason?: string): string {
  const r = reason?.toLowerCase() ?? '';
  if (/server restart|restarted/.test(r)) return 'server restart';
  if (/connection|disconnect|tunnel|sandbox/.test(r)) return 'lost connection';
  if (/rate.?limit|\b429\b/.test(r)) return 'rate limit';
  if (/overload|\b529\b|\b503\b/.test(r)) return 'overloaded API';
  if (/time(d)? ?out/.test(r)) return 'timeout';
  return 'an interruption';
}

/** A settled retry as a quiet divider line, like a compaction: it worked (or
 * was cancelled), so it only needs to be findable. The cause folds out. */
function RetryMarker({ item }: { item: RetryItem }) {
  const [open, setOpen] = useState(false);
  const ok = item.status === 'succeeded';
  const label = ok
    ? `Recovered after ${retryCause(item.reason)}`
    : `Retry cancelled after ${retryCause(item.reason)}`;
  return (
    <div
      data-testid="retry-banner"
      data-retry-status={item.status}
      className="grid gap-1 text-2xs text-subtle-foreground"
    >
      <p className="flex items-center gap-3 before:h-px before:min-w-4 before:flex-1 before:bg-divider after:h-px after:min-w-4 after:flex-1 after:bg-divider">
        <button
          type="button"
          aria-expanded={item.reason ? open : undefined}
          disabled={!item.reason}
          onClick={() => setOpen((o) => !o)}
          title={`Automatic retry ${item.attempt} of ${item.maxAttempts}`}
          className="group pressable flex items-center gap-1.5 rounded-md px-1.5 py-0.5 enabled:hover:bg-hover enabled:hover:text-foreground"
        >
          {ok ? (
            <Check className="size-3 text-success/80" aria-hidden />
          ) : (
            <RotateCw className="size-3" aria-hidden />
          )}
          <span>{label}</span>
          <span className="tabular-nums opacity-70">
            · {item.attempt}/{item.maxAttempts}
          </span>
          {item.reason && (
            <ChevronRight
              className={cn(
                'size-3 opacity-50 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100',
                open && 'rotate-90',
              )}
              aria-hidden
            />
          )}
        </button>
      </p>
      {open && item.reason && (
        <p className="materialize mx-auto max-w-md text-center text-xs leading-relaxed text-muted-foreground">
          {item.reason}
        </p>
      )}
    </div>
  );
}

/** An automatic retry: an obvious card while it waits, runs or has failed;
 * a quiet marker once it recovered or was cancelled. */
export function RetryBanner({ item }: { item: RetryItem }) {
  if (item.status === 'succeeded' || item.status === 'cancelled')
    return <RetryMarker item={item} />;
  return <RetryCard item={item} />;
}

function RetryCard({ item }: { item: RetryItem }) {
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

/** "Working 12s", counted from when this component mounted. */
export function WorkingStatus({
  label = 'Working',
  tone = 'info',
}: {
  label?: string;
  tone?: 'info' | 'warning';
}) {
  const [start] = useState(() => Date.now());
  const now = useNow(1000);
  return (
    <p
      role="status"
      className="flex items-center gap-2 text-sm text-muted-foreground"
    >
      <Loader2
        className={cn(
          'size-3.5 animate-spin',
          tone === 'warning' ? 'text-warning' : 'text-info',
        )}
        aria-hidden
      />
      <span className="shimmer">{label}</span>{' '}
      <span className="text-subtle-foreground tabular-nums">
        {elapsed(now - start)}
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
