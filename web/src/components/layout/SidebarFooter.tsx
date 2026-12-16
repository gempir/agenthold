import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useNavigate, useRouterState } from '@tanstack/react-router';
import {
  Bot,
  LogOut,
  Moon,
  Settings,
  SquarePen,
  Sun,
  UserRound,
  Workflow,
} from 'lucide-react';
import { meQuery } from '@/api/queries';
import { can, rolesText } from '@/lib/roles';
import { Avatar } from '@/components/Avatar';
import { Menu, MenuItem, MenuSeparator } from '@/components/ui/menu';
import { useShell, type SidebarView } from '@/components/layout/shell';
import { useLogout } from '@/hooks/useLogout';
import { getTheme, setTheme, type Theme } from '@/lib/theme';
import { cn } from '@/lib/utils';

/** Bottom menu bar: profile icon, settings button and Agents switcher. */
export function Footer({
  view,
  onView,
  agentsCount,
}: {
  view: SidebarView;
  onView: (v: SidebarView) => void;
  agentsCount: number;
}) {
  const shell = useShell();
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const me = useQuery(meQuery);
  const logout = useLogout();
  const [theme, setThemeState] = useState<Theme>(getTheme);
  const user = me.data?.user;
  const inSettings = pathname.startsWith('/settings');

  const iconNavCls = (active: boolean) =>
    cn(
      'pressable flex size-8 shrink-0 items-center justify-center rounded-lg focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
      active
        ? 'bg-selected text-foreground'
        : 'text-muted-foreground hover:bg-hover hover:text-foreground',
    );

  const countNavCls = (active: boolean) =>
    cn(
      'pressable flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2 text-xs font-medium focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
      active
        ? 'bg-selected text-foreground'
        : 'text-muted-foreground hover:bg-hover hover:text-foreground',
    );

  return (
    <div className="@container relative z-10 shrink-0 border-t border-divider bg-sidebar pb-(--safe-bottom-trim)">
      <div className="flex items-center gap-1 px-2 py-1.5">
        <Menu
          side="top"
          align="start"
          trigger={({ open, toggle }) => (
            <button
              type="button"
              aria-haspopup="menu"
              aria-expanded={open}
              aria-label="Account menu"
              title={user?.name ?? 'Account'}
              onClick={toggle}
              className={iconNavCls(open)}
            >
              {user ? (
                <Avatar name={user.name} url={user.avatarUrl} size="sm" />
              ) : (
                <UserRound className="size-4" aria-hidden />
              )}
            </button>
          )}
        >
          {(close) => (
            <>
              {user && (
                <>
                  <div className="flex items-center gap-2 px-2 py-1.5">
                    <Avatar name={user.name} url={user.avatarUrl} size="sm" />
                    <div className="grid min-w-0 leading-tight">
                      <span className="truncate text-sm font-medium">
                        {user.name}
                      </span>
                      {rolesText(me.data) && (
                        <span className="text-xs text-muted-foreground">
                          {rolesText(me.data)}
                        </span>
                      )}
                    </div>
                  </div>
                  <MenuSeparator />
                </>
              )}
              {can(me.data, 'agents.create') && (
                <MenuItem
                  onClick={() => {
                    close();
                    shell.openNewAgent();
                  }}
                >
                  <Bot className="size-4 text-muted-foreground" aria-hidden />
                  New agent
                </MenuItem>
              )}
              <MenuItem
                onClick={() => {
                  close();
                  void navigate({ to: '/settings/profile' });
                }}
              >
                <UserRound
                  className="size-4 text-muted-foreground"
                  aria-hidden
                />
                Profile
              </MenuItem>
              <MenuItem
                onClick={() => {
                  const next = theme === 'dark' ? 'light' : 'dark';
                  setTheme(next);
                  setThemeState(next);
                }}
              >
                {theme === 'dark' ? (
                  <Sun className="size-4 text-muted-foreground" aria-hidden />
                ) : (
                  <Moon className="size-4 text-muted-foreground" aria-hidden />
                )}
                {theme === 'dark' ? 'Light theme' : 'Dark theme'}
              </MenuItem>
              <MenuSeparator />
              <MenuItem
                onClick={() => {
                  close();
                  logout.mutate();
                }}
              >
                <LogOut className="size-4 text-muted-foreground" aria-hidden />
                Sign out
              </MenuItem>
            </>
          )}
        </Menu>

        <Link
          to="/settings"
          aria-label="Settings"
          title="Settings"
          aria-current={inSettings ? 'page' : undefined}
          className={iconNavCls(inSettings)}
        >
          <Settings className="size-4" aria-hidden />
        </Link>

        <Link
          to="/workflows"
          title="Workflows"
          aria-label="Workflows"
          aria-current={pathname === '/workflows' ? 'page' : undefined}
          className={countNavCls(pathname === '/workflows')}
        >
          <Workflow className="size-4" aria-hidden />
          <span className="hidden @min-[261px]:inline">Workflows</span>
        </Link>
        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            aria-pressed={view === 'agents'}
            aria-label={`Agents (${agentsCount})`}
            title="Agents"
            onClick={() => onView(view === 'agents' ? 'threads' : 'agents')}
            className={countNavCls(view === 'agents')}
          >
            <Bot className="size-4 shrink-0" aria-hidden />
            <span className="text-2xs tabular-nums">{agentsCount}</span>
          </button>
        </div>
      </div>
    </div>
  );
}

/** New thread: opens the new-thread page, where agent, model and project are picked. */
export function NewThreadLink() {
  return (
    <Link
      to="/new"
      aria-label="New thread"
      aria-keyshortcuts="Alt+N"
      title="New thread (Option + N)"
      className="pressable inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
    >
      <SquarePen className="size-4" />
    </Link>
  );
}
