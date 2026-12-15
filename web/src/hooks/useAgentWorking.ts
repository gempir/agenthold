import { useQuery } from '@tanstack/react-query';
import { sessionsQuery, type Session } from '@/api/queries';

/** A thread is working while its turn runs, background tasks go on or
 * messages wait in its queue. */
export function isWorking(s: Session) {
  return (
    !s.settledAt &&
    (s.running || !!s.backgroundTasks?.length || !!s.queuedCount)
  );
}

/** Whether any thread of the agent is working right now. Reads the agent's
 * session list, which the sidebar keeps polled. */
export function useAgentWorking(agentId: string) {
  return (
    useQuery({
      ...sessionsQuery(agentId),
      staleTime: 10_000,
      select: (sessions) => sessions.some(isWorking),
    }).data ?? false
  );
}
