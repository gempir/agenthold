import { useQuery } from '@tanstack/react-query';
import { Outlet } from '@tanstack/react-router';
import { meQuery } from '@/api/queries';
import { Loading } from '@/components/Spinner';
import { can } from '@/lib/roles';

export function AccessSettings() {
  const me = useQuery(meQuery);
  if (me.isPending) return <Loading />;
  if (!can(me.data, 'users.manage'))
    return (
      <p className="text-sm text-muted-foreground">
        Managing users, roles and teams needs the users.manage permission.
      </p>
    );
  return <Outlet />;
}
