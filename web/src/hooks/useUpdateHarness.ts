import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { harnessStateQuery, modelsQuery } from '@/api/queries';

/** Installs the selected harness version in the agent and restarts the harness on it. */
export function useUpdateHarness(agentId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/harness/update', {
          params: { path: { agentId } },
        }),
      ),
    onSuccess: async (res) => {
      qc.setQueryData(harnessStateQuery(agentId).queryKey, res.harness);
      await qc.invalidateQueries({ queryKey: modelsQuery(agentId).queryKey });
    },
  });
}
