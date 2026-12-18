import {
  AlarmClock,
  AlertCircle,
  Check,
  Clock,
  PauseCircle,
  Radar,
  RotateCw,
} from 'lucide-react';
import type { Session } from '@/api/queries';
import { scheduledWake } from '@/components/layout/ThreadCard';
import { isWorking } from '@/hooks/useAgentWorking';
import { untilTime } from '@/lib/time';

export { isWorking };

export function ThreadStatus({
  session: s,
  now,
}: {
  session: Session;
  now: number;
}) {
  if (s.settledAt)
    return (
      <span>
        <Check /> Settled
      </span>
    );
  if (s.running && s.paused)
    return (
      <span className="text-warning" title={`Paused: ${s.paused.reason}`}>
        <PauseCircle /> Paused
      </span>
    );
  if (s.running && s.retry)
    return (
      <span className="text-warning">
        <RotateCw /> Retrying
      </span>
    );
  if (s.running)
    return (
      <span className="text-success">
        <i className="size-1.5 rounded-full bg-current" />
        Working
      </span>
    );
  if (s.backgroundTasks?.length)
    return (
      <span className="text-info">
        <Radar /> Watching
      </span>
    );
  if (s.queuedCount)
    return (
      <span className="text-info">
        <Clock /> Queued
      </span>
    );
  if (s.lastTurnFailed)
    return (
      <span className="text-destructive">
        <AlertCircle /> Failed
      </span>
    );
  if (s.snoozed)
    return (
      <span>
        <Clock /> Snoozed
      </span>
    );
  if (scheduledWake(s) !== undefined)
    return (
      <span className="text-info">
        <AlarmClock /> {untilTime(s.wakesAt!, now)}
      </span>
    );
  return <span>Open</span>;
}
