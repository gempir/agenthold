import { AlarmClock, Check, CircleAlert, Hand, Moon } from 'lucide-react';
import type { Agent, Session } from '@/api/queries';
import { useNow } from '@/lib/time';
import { cn } from '@/lib/utils';

export type ThreadStatusKind =
  | 'thinking'
  | 'approval'
  | 'retrying'
  | 'background'
  | 'failed'
  | 'waiting'
  | 'snoozed'
  | 'scheduled'
  | 'settled'
  | 'idle';

/** "2m", "1h 5m", "40s": how long something has gone on. */
export function elapsed(fromIso: string, now: number): string {
  const t = new Date(fromIso).getTime();
  if (!Number.isFinite(t)) return '';
  const s = Math.max(0, Math.floor((now - t) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
  return `${Math.floor(h / 24)}d`;
}

/**
 * What a thread is doing, in a word: working on a turn (since the turn
 * started; the server stamps updatedAt when a turn starts), retrying,
 * failed, waiting for the user's next message, snoozed, scheduled, settled,
 * or idle while its machine sleeps.
 */
export function threadStatus(
  s: Session,
  agent: Pick<Agent, 'state'>,
): ThreadStatusKind {
  if (s.running) {
    if (s.awaitingPermission) return 'approval';
    return s.retry ? 'retrying' : 'thinking';
  }
  if (s.backgroundTasks?.length) return 'background';
  if (s.lastTurnFailed) return 'failed';
  if (s.settledAt) return 'settled';
  if (s.snoozed) return 'snoozed';
  if (s.wakesAt) return 'scheduled';
  if (agent.state === 'sleeping') return 'idle';
  return 'waiting';
}

const LABEL: Record<ThreadStatusKind, string> = {
  thinking: 'thinking',
  approval: 'needs approval',
  retrying: 'retrying',
  background: 'watching',
  failed: 'failed',
  waiting: 'waiting for you',
  snoozed: 'snoozed',
  scheduled: 'scheduled',
  settled: 'settled',
  idle: 'idle',
};

const HINT: Record<ThreadStatusKind, string> = {
  thinking: 'The agent is working on a turn',
  approval: 'The agent waits for you to approve a tool call',
  retrying: 'The turn was interrupted and is being retried',
  background:
    'The turn ended, but tasks it started (a monitor, a background shell, a subagent) still run and will wake the agent',
  failed: 'The last turn ended in an error',
  waiting: 'The agent finished its turn and waits for your reply',
  snoozed: 'Snoozed: out of the active list for now',
  scheduled: 'The agent scheduled a wake-up for this thread',
  settled: 'Settled: done and out of the active list',
  idle: 'Nothing running; the machine sleeps',
};

/**
 * A live chip beside the thread title: "thinking · 2m", "waiting for you",
 * "failed". The working states breathe; the others are quiet.
 */
export function ThreadStatusChip({
  session,
  agent,
  narrow,
  className,
}: {
  session: Session;
  agent: Pick<Agent, 'state'>;
  /** The small copy under the title of a narrow bar (the wide one speaks). */
  narrow?: boolean;
  className?: string;
}) {
  const kind = threadStatus(session, agent);
  const working =
    kind === 'thinking' || kind === 'retrying' || kind === 'background';
  const now = useNow(1000, working);
  const since =
    kind === 'background'
      ? session.backgroundTasks?.[0]?.startedAt
      : session.updatedAt;
  const time = working && since ? elapsed(since, now) : '';
  const tasks = session.backgroundTasks ?? [];
  const hint =
    kind === 'background'
      ? `${HINT.background}:\n${tasks.map((t) => t.description?.trim() || 'Background task').join('\n')}`
      : HINT[kind];
  const text = time ? `${LABEL[kind]} · ${time}` : LABEL[kind];
  return (
    <span
      role={narrow ? undefined : 'status'}
      aria-hidden={narrow || undefined}
      data-testid={narrow ? undefined : 'thread-status'}
      data-status={kind}
      title={hint}
      aria-label={`Thread ${text}`}
      className={cn(
        narrow ? 'h-4 px-1.5' : 'h-5 px-2',
        'inline-flex shrink-0 items-center gap-1 rounded-full text-2xs leading-none font-medium whitespace-nowrap tabular-nums transition-colors',
        working && 'bg-info-soft text-info',
        kind === 'failed' && 'bg-destructive/12 text-destructive',
        (kind === 'waiting' || kind === 'approval') &&
          'bg-warning-soft text-warning',
        (kind === 'settled' ||
          kind === 'idle' ||
          kind === 'snoozed' ||
          kind === 'scheduled') &&
          'bg-selected text-muted-foreground',
        className,
      )}
    >
      {working ? (
        <span aria-hidden className="relative flex size-1.5">
          <span className="absolute inset-0 rounded-full bg-current opacity-60 motion-safe:animate-ping" />
          <span className="relative size-1.5 rounded-full bg-current" />
        </span>
      ) : kind === 'failed' ? (
        <CircleAlert className="size-3" aria-hidden />
      ) : kind === 'waiting' || kind === 'approval' ? (
        <Hand className="size-3" aria-hidden />
      ) : kind === 'settled' ? (
        <Check className="size-3" aria-hidden />
      ) : kind === 'scheduled' ? (
        <AlarmClock className="size-3" aria-hidden />
      ) : (
        <Moon className="size-3" aria-hidden />
      )}
      {text}
    </span>
  );
}
