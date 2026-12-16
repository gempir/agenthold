import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { agentsQuery, meQuery, type Agent } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';

/**
 * Which team the agent belongs to: its members use it, its maintainers
 * control it. Only teams the user is in can be picked.
 */
export function AgentTeam({
  agent,
  onSaved,
}: {
  agent: Agent;
  onSaved: (a: Agent) => void;
}) {
  const qc = useQueryClient();
  const teams = useQuery(meQuery).data?.teams ?? [];
  const current = agent.team?.id ?? '';
  const [pick, setPick] = useState(current);
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/agents/{agentId}', {
          params: { path: { agentId: agent.id } },
          body: { teamId: pick },
        }),
      ),
    onSuccess: async (a) => {
      onSaved(a);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
    },
  });
  // Nothing to choose: no teams and the agent is in none.
  if (teams.length === 0 && !agent.team) return null;
  const options = [...teams];
  if (agent.team && !teams.some((t) => t.id === agent.team?.id))
    options.push({ ...agent.team, description: '', access: 'member' });
  return (
    <section
      aria-labelledby="agent-team-heading"
      className="grid gap-2 rounded-xl border p-4"
    >
      <h2 id="agent-team-heading" className="text-sm font-semibold">
        Team
      </h2>
      <p className="text-sm text-muted-foreground">
        A team&apos;s members can use this agent; its maintainers control it
        like you. {agent.owner.name} stays its owner.
      </p>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <Select
          aria-label="Team"
          className="w-auto"
          value={pick}
          onChange={(e) => setPick(e.target.value)}
        >
          <option value="">No team (the owner&apos;s only)</option>
          {options.map((t) => (
            <option key={t.id} value={t.id}>
              {t.name}
            </option>
          ))}
        </Select>
        <Button
          type="submit"
          size="sm"
          variant="outline"
          disabled={pick === current || save.isPending}
        >
          Save
        </Button>
      </form>
      <ErrorText error={save.error} />
    </section>
  );
}
