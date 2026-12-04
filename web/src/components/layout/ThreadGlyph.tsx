import { useState } from 'react';
import { AlarmClock, AlertCircle, Moon, RotateCw } from 'lucide-react';
import type { Session } from '@/api/queries';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { cn } from '@/lib/utils';

/** When the server continues an idle thread with its agent's scheduled
 * wake-up (a due one runs within seconds). */
export function scheduledWake(session: Session) {
  if (session.snoozed || session.running || !session.wakesAt) return undefined;
  const at = new Date(session.wakesAt).getTime();
  return Number.isFinite(at) ? at : undefined;
}

/** What a thread is up to, as far as the session list tells:
 * - permission: its turn waits for the user to answer a permission request
 * - retrying: its turn retries after an interruption
 * - working: its turn runs
 * - background: no turn runs, but tasks it left running (a monitor, a
 *   background shell, a subagent) work on and will wake it
 * - queued: idle, but follow-ups are queued or its sub-threads work
 * - snoozed, scheduled: put away by the user, or waiting for its wake-up
 * - failed: its last turn ended in an error
 * - done: its turn finished while this view was open, and it was not opened since
 * - idle: nothing going on */
export type ThreadState =
  | 'permission'
  | 'retrying'
  | 'working'
  | 'background'
  | 'queued'
  | 'snoozed'
  | 'scheduled'
  | 'failed'
  | 'done'
  | 'idle';

export function threadState(
  s: Session,
  o: { done?: boolean; subthreadsWorking?: boolean } = {},
): ThreadState {
  if (s.awaitingPermission) return 'permission';
  if (s.running && s.retry) return 'retrying';
  if (s.running) return 'working';
  if (s.backgroundTasks?.length) return 'background';
  if ((s.queuedCount ?? 0) > 0 || o.subthreadsWorking) return 'queued';
  if (s.snoozed) return 'snoozed';
  if (scheduledWake(s) !== undefined) return 'scheduled';
  if (s.lastTurnFailed) return 'failed';
  if (o.done) return 'done';
  return 'idle';
}

/** Why a thread waits on the user, for the "Needs you" list; undefined when it does not. */
export function needsYou(s: Session): 'permission' | 'failed' | undefined {
  if (s.settledAt || s.snoozed) return undefined;
  if (s.awaitingPermission) return 'permission';
  if (!s.running && s.lastTurnFailed) return 'failed';
  return undefined;
}

/** Spoken names of the states; idle threads say nothing. */
export const STATE_LABEL: Record<ThreadState, string | undefined> = {
  permission: 'waiting for you',
  retrying: 'retrying',
  working: 'running',
  background: 'watching in the background',
  queued: 'waiting',
  snoozed: 'snoozed',
  scheduled: 'scheduled',
  failed: 'failed',
  done: 'done',
  idle: undefined,
};

/** The agent's own color, so a working glyph matches its blob. */
export const agentTint = (name: string) => blobCss(blobFor(name).colors[0]);

/**
 * A thread row's leading mark: the agent's blob with a status badge (or,
 * with showAgent off, a bare status glyph). Working breathes inside a turning ring in the agent's color, a turn
 * that just finished bounces once, and a thread that waits for the user pings.
 */
export function ThreadGlyph({
  chat: { agent },
  state,
  showAgent,
  className,
}: {
  chat: ChatEntry;
  state: ThreadState;
  showAgent?: boolean;
  className?: string;
}) {
  const working = state === 'working' || state === 'retrying';
  // A bounce once when a turn ends: derived from the previous render.
  const [prev, setPrev] = useState(working);
  const [bounce, setBounce] = useState(0);
  if (prev !== working) {
    setPrev(working);
    if (!working) setBounce((b) => b + 1);
  }
  const tint = agentTint(agent.name);
  const label = STATE_LABEL[state];
  const badge =
    state === 'permission'
      ? 'bg-warning'
      : state === 'failed'
        ? 'bg-destructive'
        : state === 'done'
          ? 'bg-success'
          : undefined;

  return (
    <span
      className={cn(
        'thread-glyph relative flex size-5 shrink-0 items-center justify-center',
        className,
      )}
      data-working={working || undefined}
      data-bounce={(!working && bounce > 0) || undefined}
      {...(label
        ? { role: 'img', 'aria-label': label }
        : { 'aria-hidden': true })}
      title={showAgent ? agent.name : undefined}
    >
      {(working || state === 'queued' || state === 'background') && (
        <svg
          aria-hidden
          viewBox="0 0 20 20"
          className={cn(
            'absolute inset-0 size-5',
            state === 'working' && 'thread-glyph-ring',
            state === 'background' && 'thread-glyph-ring-slow',
          )}
          style={{
            color: state === 'retrying' ? 'var(--warning)' : tint,
          }}
        >
          <circle
            cx="10"
            cy="10"
            r="8.75"
            fill="none"
            stroke="currentColor"
            strokeOpacity={0.18}
            strokeWidth="1.5"
          />
          {state !== 'queued' && state !== 'background' && (
            <circle
              cx="10"
              cy="10"
              r="8.75"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeDasharray="14 41"
            />
          )}
          {state === 'background' && (
            <circle
              cx="10"
              cy="10"
              r="8.75"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeDasharray="5 3.2"
            />
          )}
          {state === 'queued' && (
            <circle
              cx="10"
              cy="10"
              r="8.75"
              fill="none"
              stroke="currentColor"
              strokeOpacity={0.7}
              strokeWidth="1.5"
              strokeDasharray="2 3.5"
            />
          )}
        </svg>
      )}
      <span key={bounce} className="thread-glyph-core flex">
        {showAgent ? (
          <AgentAvatar
            name={agent.name}
            state={agent.state}
            active={working}
            className={
              working || state === 'queued' || state === 'background'
                ? 'size-3.5'
                : 'size-5'
            }
          />
        ) : (
          <CoreMark state={state} tint={tint} />
        )}
      </span>
      {showAgent && badge && (
        <span
          aria-hidden
          className={cn(
            'absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-sidebar',
            badge,
          )}
        >
          {state === 'permission' && (
            <span
              className={cn(
                'thread-glyph-ping absolute inset-0 rounded-full',
                badge,
              )}
            />
          )}
        </span>
      )}
      {showAgent && state === 'retrying' && (
        <RotateCw
          aria-hidden
          className="absolute -right-1 -bottom-1 size-2.5 rounded-full bg-sidebar text-warning"
        />
      )}
    </span>
  );
}

function CoreMark({ state, tint }: { state: ThreadState; tint: string }) {
  switch (state) {
    case 'working':
    case 'background':
    case 'queued':
      return (
        <span className="size-2 rounded-full" style={{ background: tint }} />
      );
    case 'retrying':
      return <RotateCw className="size-2.5 text-warning" aria-hidden />;
    case 'permission':
      return (
        <span className="relative flex size-2.5">
          <span className="thread-glyph-ping absolute inset-0 rounded-full bg-warning" />
          <span className="relative size-2.5 rounded-full bg-warning" />
        </span>
      );
    case 'failed':
      return <AlertCircle className="size-3.5 text-destructive" aria-hidden />;
    case 'done':
      return <span className="size-2 rounded-full bg-success" />;
    case 'scheduled':
      return <AlarmClock className="size-3.5 text-info" aria-hidden />;
    case 'snoozed':
      return <Moon className="size-3 text-subtle-foreground" aria-hidden />;
    default:
      return <span className="size-1.5 rounded-full bg-subtle-foreground/40" />;
  }
}
