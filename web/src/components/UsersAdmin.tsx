import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { adminUsersQuery, meQuery, type AdminUser } from '@/api/queries';
import { Avatar } from '@/components/Avatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { SectionHeader } from '@/components/ui/section-header';
import { Select } from '@/components/ui/select';
import { ROLE_LABEL, type Role } from '@/lib/roles';
import { relTime, useNow } from '@/lib/time';

/**
 * The users of this agenthold and their roles. An admin can override the
 * role configuration gives a user; the override wins until it is cleared.
 */
export function UsersAdmin() {
  const users = useQuery(adminUsersQuery);
  const myId = useQuery(meQuery).data?.user.id;
  const now = useNow(60_000);
  return (
    <section aria-labelledby="users-heading" className="grid gap-3">
      <SectionHeader
        id="users-heading"
        title="Users"
        description="Roles come from the sign-in configuration. An override here wins over it and applies at the user's next request."
      />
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
                  Role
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
                />
              ))}
            </tbody>
          </table>
        </Card>
      )}
    </section>
  );
}

function UserRow({
  u,
  self,
  now,
}: {
  u: AdminUser;
  self: boolean;
  now: number;
}) {
  const qc = useQueryClient();
  const set = useMutation({
    mutationFn: (override: Role | null) =>
      unwrap(
        api.PUT('/admin/users/{userId}/role', {
          params: { path: { userId: u.user.id } },
          body: { override },
        }),
      ),
    onSuccess: () =>
      qc.invalidateQueries({ queryKey: adminUsersQuery.queryKey }),
  });
  const locked = u.local || self;
  return (
    <tr className="transition-colors hover:bg-hover">
      <td className="px-3.5 py-3">
        <div className="flex items-center gap-2.5">
          <Avatar name={u.user.name} url={u.user.avatarUrl} size="sm" />
          <div className="grid min-w-0">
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
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={u.role === 'disabled' ? 'outline' : 'secondary'}>
            {ROLE_LABEL[u.role]}
          </Badge>
          <Select
            aria-label={`Role of ${u.user.name}`}
            className="w-auto"
            value={u.override ?? ''}
            disabled={locked || set.isPending}
            title={
              u.local
                ? 'The local admin is always an admin'
                : self
                  ? 'Another admin can change your role'
                  : undefined
            }
            onChange={(e) =>
              set.mutate(e.target.value ? (e.target.value as Role) : null)
            }
          >
            <option value="">
              From configuration ({ROLE_LABEL[u.configRole]})
            </option>
            <option value="admin">Override: Admin</option>
            <option value="user">Override: User</option>
            <option value="disabled">Override: Disabled</option>
          </Select>
        </div>
        <ErrorText error={set.error} />
      </td>
    </tr>
  );
}
