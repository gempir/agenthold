import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { sessionsQuery, type Session } from '@/api/queries';

/** Renames a thread; the agent's session list updates at once. */
export function useRename() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ session, title }: { session: Session; title: string }) =>
      unwrap(
        api.PATCH('/sessions/{sessionId}', {
          params: { path: { sessionId: session.id } },
          body: { title },
        }),
      ),
    onSuccess: async (updated) => {
      const key = sessionsQuery(updated.agentId).queryKey;
      qc.setQueryData<Session[]>(key, (list) =>
        list?.map((s) => (s.id === updated.id ? updated : s)),
      );
      await qc.invalidateQueries({ queryKey: key });
    },
  });
}
