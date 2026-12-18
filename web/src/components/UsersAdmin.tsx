import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  adminRolesQuery,
  adminUsersQuery,
  meQuery,
  type AdminUser,
} from '@/api/queries';
import { Avatar } from '@/components/Avatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Select } from '@/components/ui/select';
import { roleLabel } from '@/lib/roles';
import { relTime, useNow } from '@/lib/time';

/**
 * The users of this agenthold and their roles: the ones sign-in
 * configuration gives them (read-only here) and the ones an admin gives
 * them. Disabling a user wins over every role.
 */
export function UsersAdmin() {
  const users = useQuery(adminUsersQuery);
  const roles = useQuery(adminRolesQuery);
  const myId = useQuery(meQuery).data?.user.id;
  const now = useNow(60_000);
  const defined = roles.data?.roles.map((r) => r.name) ?? [];
  return (
    <>
      <SettingsHeader
        title="Users"
        description="Assign roles or disable accounts. Roles you assign here add to those granted at sign-in and take effect on the user's next request."
      />
      <div className="grid gap-3">
        {users.isPending && <Loading />}
        <ErrorText error={users.error} />
        {users.data && (
          <Card className="overflow-x-auto p-0">
            <table className="w-full border-collapse text-sm">
              <thead className="border-b border-divider bg-muted/40 text-left text-xs text-muted-foreground">
                <tr>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    User
                  </th>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    Signs in with
                  </th>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    Agents
                  </th>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    Last sign-in
                  </th>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    Roles
                  </th>
                  <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">
                    Disabled
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-divider">
                {users.data.map((u) => (
                  <UserRow
                    key={u.user.id}
                    u={u}
                    self={u.user.id === myId}
                    now={now}
                    defined={defined}
                  />
                ))}
              </tbody>
            </table>
          </Card>
        )}
      </div>
    </>
  );
}

function RoleChip({
  name,
  defined,
  source,
  onRemove,
  disabled,
}: {
  name: string;
  defined: boolean;
  source: 'config' | 'manual';
  onRemove?: () => void;
  disabled?: boolean;
}) {
  const title = [
    source === 'config' ? 'From sign-in configuration' : 'Given by an admin',
    !defined && 'not defined: grants nothing until a role of this name exists',
  ]
    .filter(Boolean)
    .join('; ');
  return (
    <Badge
      variant={
        defined ? (source === 'manual' ? 'secondary' : 'outline') : 'soft'
      }
      tone={defined ? undefined : 'warning'}
      title={title}
      className="gap-1"
    >
      {roleLabel(name)}
      {source === 'config' && (
        <span className="font-normal opacity-70">from sign-in</span>
      )}
      {!defined && <span className="font-normal">(undefined)</span>}
      {onRemove && (
        <button
          type="button"
          aria-label={`Remove role ${name}`}
          disabled={disabled}
          onClick={onRemove}
          className="-mr-0.5 rounded-sm hover:text-foreground disabled:opacity-50"
        >
          <X className="size-3" aria-hidden />
        </button>
      )}
    </Badge>
  );
}

function UserRow({
  u,
  self,
  now,
  defined,
}: {
  u: AdminUser;
  self: boolean;
  now: number;
  defined: string[];
}) {
  const qc = useQueryClient();
  const set = useMutation({
    mutationFn: (body: { roles: string[]; disabled: boolean }) =>
      unwrap(
        api.PUT('/admin/users/{userId}/roles', {
          params: { path: { userId: u.user.id } },
          body,
        }),
      ),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: adminUsersQuery.queryKey });
      await qc.invalidateQueries({ queryKey: adminRolesQuery.queryKey });
    },
  });
  const locked = self || set.isPending;
  const lockedTitle = self ? 'Another admin can change your roles' : undefined;
  const addable = defined.filter((r) => !u.manualRoles.includes(r));
  const update = (roles: string[], disabled = u.disabled) =>
    set.mutate({ roles, disabled });
  return (
    <tr className="transition-colors hover:bg-hover">
      <td className="px-3.5 py-3">
        <div className="flex items-center gap-2.5">
          <Avatar name={u.user.name} url={u.user.avatarUrl} size="sm" />
          <div className="grid min-w-28">
            <span className="truncate font-medium">
              {u.user.name}
              {self && (
                <span className="font-normal text-subtle-foreground">
                  {' '}
                  (you)
                </span>
              )}
            </span>
            <span className="truncate text-xs text-subtle-foreground">
              {u.user.email}
            </span>
          </div>
        </div>
      </td>
      <td className="px-3.5 py-3 whitespace-nowrap text-muted-foreground">
        {u.provider}
        {u.username && ` (${u.username})`}
      </td>
      <td className="px-3.5 py-3 whitespace-nowrap tabular-nums">{u.agents}</td>
      <td className="px-3.5 py-3 text-xs whitespace-nowrap text-muted-foreground tabular-nums">
        {u.lastLoginAt ? relTime(u.lastLoginAt, now) : 'never'}
      </td>
      <td className="px-3.5 py-3">
        <div
          className="flex flex-wrap items-center gap-1.5"
          aria-label={`Roles of ${u.user.name}`}
        >
          {!u.active && (
            <Badge variant="soft" tone="danger">
              No access
            </Badge>
          )}
          {u.configRoles.map((r) => (
            <RoleChip
              key={`config-${r}`}
              name={r}
              source="config"
              defined={defined.includes(r)}
            />
          ))}
          {u.manualRoles.map((r) => (
            <RoleChip
              key={`manual-${r}`}
              name={r}
              source="manual"
              defined={defined.includes(r)}
              disabled={locked}
              onRemove={
                self
                  ? undefined
                  : () =>
                      update(
                        u.manualRoles.filter((x) => x !== r),
                        u.disabled,
                      )
              }
            />
          ))}
          {addable.length > 0 && (
            <Select
              aria-label={`Add a role to ${u.user.name}`}
              className="h-6 w-auto py-0 text-xs"
              value=""
              disabled={locked}
              title={lockedTitle}
              onChange={(e) => {
                if (e.target.value)
                  update([...u.manualRoles, e.target.value], u.disabled);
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
        <ErrorText error={set.error} />
      </td>
      <td className="px-3.5 py-3">
        <Checkbox
          aria-label={`Disable ${u.user.name}`}
          checked={u.disabled}
          disabled={locked || u.local}
          title={u.local ? 'The local admin cannot be disabled' : lockedTitle}
          onChange={(e) => update(u.manualRoles, e.target.checked)}
        />
      </td>
    </tr>
  );
}
