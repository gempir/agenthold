import { Fragment } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, Outlet, useRouterState } from '@tanstack/react-router';
import {
  Bot,
  Boxes,
  FolderKanban,
  GitBranch,
  KeyRound,
  LayoutDashboard,
  Layers,
  MessagesSquare,
  Plug,
  ScrollText,
  Server,
  ShieldCheck,
  Sparkles,
  Terminal,
  UserRound,
  UserRoundCog,
  UsersRound,
  type LucideIcon,
} from 'lucide-react';
import {
  SettingsLayout,
  SettingsNavGroupLabel,
  SettingsNavItem,
} from '@/components/layout/SettingsLayout';
import { Crumb } from '@/components/layout/TopBar';
import { meQuery, versionQuery } from '@/api/queries';
import { can, type Permission } from '@/lib/roles';
import { formatVersion } from '@/lib/version';

type NavGroup = 'Account' | 'Workspace' | 'Access' | 'Administration';

/**
 * Account-level settings pages, each a child route of /settings. Add a page
 * by adding its route under settingsRoute in router.tsx and an entry here.
 */
export const ACCOUNT_SETTINGS_NAV: {
  to: string;
  label: string;
  icon: LucideIcon;
  group: NavGroup;
  /** Only shown to admins (the installation.manage permission). */
  admin?: boolean;
  /** Only shown to users with this permission. */
  permission?: Permission;
}[] = [
  {
    to: '/settings/profile',
    label: 'Profile',
    icon: UserRound,
    group: 'Account',
  },
  {
    to: '/settings/threads',
    label: 'Threads',
    icon: MessagesSquare,
    group: 'Account',
  },
  { to: '/settings/agents', label: 'Agents', icon: Bot, group: 'Workspace' },
  {
    to: '/settings/projects',
    label: 'Projects',
    icon: FolderKanban,
    group: 'Workspace',
  },
  {
    to: '/settings/git',
    label: 'Git',
    icon: GitBranch,
    group: 'Workspace',
  },
  {
    to: '/settings/providers',
    label: 'Provider logins',
    icon: Plug,
    group: 'Workspace',
  },
  {
    to: '/settings/clis',
    label: 'Tools',
    icon: Terminal,
    group: 'Workspace',
  },
  {
    to: '/settings/tokens',
    label: 'API tokens',
    icon: KeyRound,
    group: 'Workspace',
  },
  {
    to: '/settings/users',
    label: 'Users',
    icon: UserRoundCog,
    group: 'Access',
    permission: 'users.manage',
  },
  {
    to: '/settings/roles',
    label: 'Roles',
    icon: ShieldCheck,
    group: 'Access',
    permission: 'users.manage',
  },
  {
    to: '/settings/teams',
    label: 'Teams',
    icon: UsersRound,
    group: 'Access',
    permission: 'users.manage',
  },
  {
    to: '/settings/overview',
    label: 'Overview',
    icon: LayoutDashboard,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/logs',
    label: 'Logs',
    icon: ScrollText,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/images',
    label: 'Images',
    icon: Layers,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/cli-tools',
    label: 'Tools',
    icon: Terminal,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/skills',
    label: 'Skills',
    icon: Sparkles,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/harnesses',
    label: 'Harnesses',
    icon: Boxes,
    group: 'Administration',
    admin: true,
  },
  {
    to: '/settings/nodes',
    label: 'Nodes',
    icon: Server,
    group: 'Administration',
    admin: true,
  },
];

const NAV_GROUPS: NavGroup[] = [
  'Account',
  'Workspace',
  'Access',
  'Administration',
];

function isActive(to: string, path: string): boolean {
  return path.startsWith(to);
}

export function AccountSettings() {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const me = useQuery(meQuery).data;
  const admin = me?.admin ?? false;
  const version = useQuery(versionQuery);
  const versionLabel = formatVersion(version.data);
  const versionTitle = version.data
    ? [version.data.version, version.data.commit]
        .filter((s) => s && s !== 'unknown')
        .join(' · ')
    : undefined;
  const visible = ACCOUNT_SETTINGS_NAV.filter(
    (n) => (!n.admin || admin) && (!n.permission || can(me, n.permission)),
  );
  const groups = NAV_GROUPS.map((group) => ({
    group,
    items: visible.filter((n) => n.group === group),
  })).filter((g) => g.items.length > 0);

  return (
    <SettingsLayout
      navLabel="Account settings"
      wide={
        path.startsWith('/settings/overview') ||
        path.startsWith('/settings/users')
      }
      crumbs={
        <Crumb current>
          <span>Settings</span>
          {versionLabel && (
            <span
              data-testid="app-version"
              title={versionTitle}
              className="truncate rounded-sm border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs font-normal text-subtle-foreground"
            >
              {versionLabel}
            </span>
          )}
        </Crumb>
      }
      nav={groups.map(({ group, items }, gi) => (
        <Fragment key={group}>
          <SettingsNavGroupLabel label={group} first={gi === 0} />
          {items.map((n) => (
            <SettingsNavItem key={n.to} active={isActive(n.to, path)}>
              <Link to={n.to}>
                <n.icon className="size-4 shrink-0" aria-hidden />
                {n.label}
              </Link>
            </SettingsNavItem>
          ))}
        </Fragment>
      ))}
    >
      <Outlet />
    </SettingsLayout>
  );
}
