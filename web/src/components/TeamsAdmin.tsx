import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  adminRolesQuery,
  adminTeamsQuery,
  agentsQuery,
  meQuery,
  type Team,
  type TeamAccess,
} from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { TeamProvidersSection } from '@/components/TeamProvidersSection';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { roleLabel } from '@/lib/roles';

type Grant = { role: string; access: TeamAccess };

/**
 * Teams. Users are in a team through their roles: members use the team's
 * agents, maintainers control them like their owner.
 */
export function TeamsAdmin() {
  const teams = useQuery(adminTeamsQuery);
  const roles = useQuery(adminRolesQuery).data?.roles.map((r) => r.name) ?? [];
  const [creating, setCreating] = useState(false);
  return (
    <>
      <SettingsHeader
        title="Teams"
        description="Assign roles to a team. Members can use the team's agents and maintainers can also manage them."
      >
        {!creating && (
          <Button size="sm" onClick={() => setCreating(true)}>
            New team
          </Button>
        )}
      </SettingsHeader>
      <div className="grid gap-3">
        {teams.isPending && <Loading />}
        <ErrorText error={teams.error} />
        {creating && (
          <TeamForm roles={roles} onDone={() => setCreating(false)} />
        )}
        {teams.data?.length === 0 && !creating && (
          <p className="text-sm text-muted-foreground">No teams yet.</p>
        )}
        {teams.data?.map((t) => (
          <TeamForm key={`${t.id}-${t.name}`} team={t} roles={roles} />
        ))}
      </div>
    </>
  );
}

function TeamForm({
  team,
  roles,
  onDone,
}: {
  team?: Team;
  roles: string[];
  onDone?: () => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState(team?.name ?? '');
  const [description, setDescription] = useState(team?.description ?? '');
  const [grants, setGrants] = useState<Grant[]>(team?.roles ?? []);
  const refresh = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: adminTeamsQuery.queryKey }),
      qc.invalidateQueries({ queryKey: meQuery.queryKey, exact: true }),
      qc.invalidateQueries({ queryKey: agentsQuery.queryKey }),
    ]);
  };
  const body = () => ({
    name: name.trim(),
    description: description.trim(),
    roles: grants,
  });
  const save = useMutation({
    mutationFn: () =>
      team
        ? unwrap(
            api.PUT('/admin/teams/{teamId}', {
              params: { path: { teamId: team.id } },
              body: body(),
            }),
          )
        : unwrap(api.POST('/admin/teams', { body: body() })),
    onSuccess: async () => {
      await refresh();
      onDone?.();
    },
  });
  const remove = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/admin/teams/{teamId}', {
          params: { path: { teamId: team?.id ?? '' } },
        }),
      ),
    onSuccess: refresh,
  });
  const me = useQuery(meQuery).data;
  const canEditProviders =
    !!me?.admin ||
    (!!team &&
      (me?.teams ?? []).some(
        (t) => t.id === team.id && t.access === 'maintainer',
      ));
  const addable = roles.filter((r) => !grants.some((g) => g.role === r));
  const label = team ? `Team ${team.name}` : 'New team';
  return (
    <Card className="grid gap-4 p-4">
      <form
        aria-label={label}
        className="grid gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="grid gap-1 text-sm">
            Name
            <Input
              value={name}
              maxLength={100}
              autoFocus={!team}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="grid gap-1 text-sm">
            Description
            <Input
              value={description}
              maxLength={200}
              onChange={(e) => setDescription(e.target.value)}
            />
          </label>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span>Roles</span>
          {grants.length === 0 && (
            <p className="text-xs text-muted-foreground">
              Nobody is in this team until it has a role.
            </p>
          )}
          <ul className="grid gap-1.5">
            {grants.map((g) => (
              <li key={g.role} className="flex flex-wrap items-center gap-2">
                <span className="min-w-24 font-medium">
                  {roleLabel(g.role)}
                </span>
                <Select
                  aria-label={`Access of ${g.role}`}
                  className="h-7 w-auto py-0 text-xs"
                  value={g.access}
                  onChange={(e) =>
                    setGrants(
                      grants.map((x) =>
                        x.role === g.role
                          ? { ...x, access: e.target.value as TeamAccess }
                          : x,
                      ),
                    )
                  }
                >
                  <option value="member">Member: uses its agents</option>
                  <option value="maintainer">
                    Maintainer: controls its agents
                  </option>
                </Select>
                <Button
                  type="button"
                  size="icon-xs"
                  variant="ghost"
                  aria-label={`Remove role ${g.role}`}
                  onClick={() =>
                    setGrants(grants.filter((x) => x.role !== g.role))
                  }
                >
                  <X className="size-3.5" />
                </Button>
              </li>
            ))}
          </ul>
          {addable.length > 0 && (
            <Select
              aria-label={`Add a role to ${team?.name ?? 'the new team'}`}
              className="h-7 w-auto py-0 text-xs"
              value=""
              onChange={(e) => {
                if (e.target.value)
                  setGrants([
                    ...grants,
                    { role: e.target.value, access: 'member' },
                  ]);
              }}
            >
              <option value="">Add role…</option>
              {addable.map((r) => (
                <option key={r} value={r}>
                  {roleLabel(r)}
                </option>
              ))}
            </Select>
          )}
        </div>
        {team && (
          <p className="text-xs text-muted-foreground tabular-nums">
            {team.agents} agent{team.agents === 1 ? '' : 's'}
          </p>
        )}
        <ErrorText error={save.error ?? remove.error} />
        <div className="flex flex-wrap gap-2">
          <Button
            type="submit"
            size="sm"
            disabled={!name.trim() || save.isPending}
          >
            {team ? 'Save' : 'Create team'}
          </Button>
          {onDone && (
            <Button type="button" size="sm" variant="outline" onClick={onDone}>
              Cancel
            </Button>
          )}
          {team && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="text-destructive"
              disabled={remove.isPending}
              onClick={() => {
                if (
                  confirm(
                    `Delete the team ${team.name}? Its agents stay with their owners.`,
                  )
                )
                  remove.mutate();
              }}
            >
              Delete
            </Button>
          )}
        </div>
      </form>
      {team && (
        <details className="border-t pt-3">
          <summary className="cursor-pointer text-sm font-medium">
            API credentials
          </summary>
          <div className="mt-3">
            <TeamProvidersSection
              teamId={team.id}
              teamName={team.name}
              canEdit={canEditProviders}
            />
          </div>
        </details>
      )}
    </Card>
  );
}
