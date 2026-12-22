import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { agentsQuery, meQuery, type Agent } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';

/**
 * Whether the agent is personal or belongs to a team.
 * Team agents use API credentials only (never personal subscriptions).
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
  const convertingToTeam = agent.kind !== 'team' && pick !== '';
  const blockedBySandboxCreds = convertingToTeam && agent.credentialsInSandbox;
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/agents/{agentId}', {
          params: { path: { agentId: agent.id } },
          body: { kind: pick ? 'team' : 'personal', teamId: pick },
        }),
      ),
    onSuccess: async (a) => {
      onSaved(a);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
    },
  });
  // Nothing to choose: no teams and the agent is personal.
  if (teams.length === 0 && !agent.team) return null;
  const options = [...teams];
  if (agent.team && !teams.some((t) => t.id === agent.team?.id))
    options.push({ ...agent.team, description: '', access: 'member' });
  return (
    <section
      aria-labelledby="agent-team-heading"
      className="grid gap-2 rounded-xl border p-4"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h2 id="agent-team-heading" className="text-sm font-semibold">
          Agent kind &amp; team
        </h2>
        <Badge variant="outline">
          {agent.kind === 'team' ? 'Team agent' : 'Personal agent'}
        </Badge>
      </div>
      <p className="text-sm text-muted-foreground">
        {agent.kind === 'team'
          ? `Team agents are shared with their team's members (and controlled by maintainers) and only use team or organization API credentials — never personal subscriptions. ${agent.owner.name} stays its owner.`
          : `Personal agents can use your personal provider logins (subscriptions or API keys). Assigning a team converts this into a team agent that only uses API credentials.`}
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
          <option value="">Personal (no team)</option>
          {options.map((t) => (
            <option key={t.id} value={t.id}>
              Team: {t.name}
            </option>
          ))}
        </Select>
        <Button
          type="submit"
          size="sm"
          variant="outline"
          disabled={pick === current || blockedBySandboxCreds || save.isPending}
        >
          Save
        </Button>
      </form>
      {blockedBySandboxCreds && (
        <p role="alert" className="text-xs text-destructive">
          This personal agent has credentials stored inside its sandbox and
          cannot be converted to a team agent. Create a new team agent instead.
        </p>
      )}
      {convertingToTeam && !blockedBySandboxCreds && (
        <p className="text-xs text-muted-foreground">
          Converting to a team agent disconnects any personal login binding so
          only team or organization API credentials are used.
        </p>
      )}
      <ErrorText error={save.error} />
    </section>
  );
}
