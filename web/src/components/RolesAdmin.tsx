import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import {
  adminRolesQuery,
  adminTeamsQuery,
  adminUsersQuery,
  meQuery,
  type RoleInfo,
} from '@/api/queries';
import type { components } from '@/api/schema';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { SectionHeader } from '@/components/ui/section-header';
import { roleLabel, type Permission } from '@/lib/roles';

type PermissionInfo = components['schemas']['PermissionInfo'];

/** Invalidate everything a role change can affect, the own access included. */
function useRefresh() {
  const qc = useQueryClient();
  return async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: adminRolesQuery.queryKey }),
      qc.invalidateQueries({ queryKey: adminUsersQuery.queryKey }),
      qc.invalidateQueries({ queryKey: adminTeamsQuery.queryKey }),
      qc.invalidateQueries({ queryKey: meQuery.queryKey, exact: true }),
    ]);
  };
}

/**
 * Roles and the permissions they grant. admin and user are built in; admin
 * always has every permission.
 */
export function RolesAdmin() {
  const roles = useQuery(adminRolesQuery);
  const [creating, setCreating] = useState(false);
  return (
    <section aria-labelledby="roles-heading" className="grid gap-3">
      <SectionHeader
        id="roles-heading"
        title="Roles"
        description="A user has the permissions of all its roles. Identity providers can give roles by name (for example Keycloak client roles)."
        action={
          !creating && (
            <Button size="sm" onClick={() => setCreating(true)}>
              New role
            </Button>
          )
        }
      />
      {roles.isPending && <Loading />}
      <ErrorText error={roles.error} />
      {creating && roles.data && (
        <NewRole
          permissions={roles.data.permissions}
          onDone={() => setCreating(false)}
        />
      )}
      {roles.data && (
        <div className="grid gap-3">
          {roles.data.roles.map((r) => (
            <RoleCard
              key={`${r.name}-${r.permissions.join(',')}`}
              role={r}
              permissions={roles.data.permissions}
            />
          ))}
        </div>
      )}
    </section>
  );
}

function PermissionBoxes({
  permissions,
  value,
  onChange,
  disabled,
  label,
}: {
  permissions: PermissionInfo[];
  value: Permission[];
  onChange: (next: Permission[]) => void;
  disabled?: boolean;
  label: string;
}) {
  return (
    <fieldset className="grid gap-1.5" aria-label={label}>
      {permissions.map((p) => (
        <label key={p.id} className="flex items-start gap-2 text-sm">
          <Checkbox
            className="mt-0.5"
            checked={value.includes(p.id)}
            disabled={disabled}
            onChange={(e) =>
              onChange(
                e.target.checked
                  ? [...value, p.id]
                  : value.filter((x) => x !== p.id),
              )
            }
          />
          <span className="grid">
            <span>
              {p.name}{' '}
              <code className="text-2xs text-subtle-foreground">{p.id}</code>
            </span>
            <span className="text-xs text-muted-foreground">
              {p.description}
            </span>
          </span>
        </label>
      ))}
    </fieldset>
  );
}

function RoleCard({
  role,
  permissions,
}: {
  role: RoleInfo;
  permissions: PermissionInfo[];
}) {
  const refresh = useRefresh();
  const locked = role.name === 'admin';
  const [perms, setPerms] = useState<Permission[]>(role.permissions);
  const [description, setDescription] = useState(role.description);
  const dirty =
    description !== role.description ||
    perms.length !== role.permissions.length ||
    perms.some((p) => !role.permissions.includes(p));
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT('/admin/roles/{role}', {
          params: { path: { role: role.name } },
          body: { description, permissions: perms },
        }),
      ),
    onSuccess: refresh,
  });
  const remove = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/admin/roles/{role}', {
          params: { path: { role: role.name } },
        }),
      ),
    onSuccess: refresh,
  });
  return (
    <Card
      role="group"
      className="grid gap-3 p-4"
      aria-label={`Role ${role.name}`}
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-medium">{roleLabel(role.name)}</h3>
        <code className="text-xs text-subtle-foreground">{role.name}</code>
        {role.builtin && <Badge variant="outline">built in</Badge>}
        <span className="ml-auto text-xs text-muted-foreground tabular-nums">
          {role.users} user{role.users === 1 ? '' : 's'}
        </span>
      </div>
      <Input
        aria-label={`Description of ${role.name}`}
        value={description}
        maxLength={200}
        placeholder="Description"
        onChange={(e) => setDescription(e.target.value)}
      />
      <PermissionBoxes
        label={`Permissions of ${role.name}`}
        permissions={permissions}
        value={locked ? permissions.map((p) => p.id) : perms}
        onChange={setPerms}
        disabled={locked || save.isPending}
      />
      {locked && (
        <p className="text-xs text-muted-foreground">
          The admin role always has every permission.
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          disabled={!dirty || save.isPending}
          onClick={() => save.mutate()}
        >
          Save
        </Button>
        {!role.builtin && (
          <Button
            size="sm"
            variant="ghost"
            className="text-destructive"
            disabled={remove.isPending}
            onClick={() => {
              if (
                confirm(
                  `Delete the role ${role.name}? Users lose what it grants; configuration that names it grants nothing until it is defined again.`,
                )
              )
                remove.mutate();
            }}
          >
            Delete
          </Button>
        )}
      </div>
      <ErrorText error={save.error ?? remove.error} />
    </Card>
  );
}

function NewRole({
  permissions,
  onDone,
}: {
  permissions: PermissionInfo[];
  onDone: () => void;
}) {
  const refresh = useRefresh();
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [perms, setPerms] = useState<Permission[]>(['access']);
  const create = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/admin/roles', {
          body: {
            name: name.trim().toLowerCase(),
            description: description.trim(),
            permissions: perms,
          },
        }),
      ),
    onSuccess: async () => {
      await refresh();
      onDone();
    },
  });
  return (
    <Card className="p-4">
      <form
        aria-label="New role"
        className="grid gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          create.mutate();
        }}
      >
        <label className="grid gap-1 text-sm">
          Name
          <Input
            value={name}
            autoFocus
            placeholder="ops"
            onChange={(e) => setName(e.target.value)}
          />
          <span className="text-xs text-muted-foreground">
            Lowercase letters, digits and _ . : -, as your identity provider
            names it.
          </span>
        </label>
        <label className="grid gap-1 text-sm">
          Description
          <Input
            value={description}
            maxLength={200}
            onChange={(e) => setDescription(e.target.value)}
          />
        </label>
        <PermissionBoxes
          label="Permissions of the new role"
          permissions={permissions}
          value={perms}
          onChange={setPerms}
        />
        <ErrorText error={create.error} />
        <div className="flex gap-2">
          <Button
            type="submit"
            size="sm"
            disabled={!name.trim() || create.isPending}
          >
            Create role
          </Button>
          <Button type="button" size="sm" variant="outline" onClick={onDone}>
            Cancel
          </Button>
        </div>
      </form>
    </Card>
  );
}
