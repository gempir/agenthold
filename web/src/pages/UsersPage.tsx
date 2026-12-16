import { useQuery } from '@tanstack/react-query';
import { meQuery } from '@/api/queries';
import { RolesAdmin } from '@/components/RolesAdmin';
import { Loading } from '@/components/Spinner';
import { TeamsAdmin } from '@/components/TeamsAdmin';
import { UsersAdmin } from '@/components/UsersAdmin';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { can } from '@/lib/roles';

/** Users, roles and teams. Needs the users.manage permission. */
export function UsersPage() {
  const me = useQuery(meQuery);
  return (
    <>
      <SettingsHeader
        title="Users & roles"
        description="Who may do what: users, the roles that grant permissions, and the teams roles put users in"
      />
      <div className="@container grid gap-10">
        {me.isPending ? (
          <Loading />
        ) : can(me.data, 'users.manage') ? (
          <>
            <UsersAdmin />
            <RolesAdmin />
            <TeamsAdmin />
          </>
        ) : (
          <p className="text-sm text-muted-foreground">
            Managing users needs the users.manage permission.
          </p>
        )}
      </div>
    </>
  );
}
