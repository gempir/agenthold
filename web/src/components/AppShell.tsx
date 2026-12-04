import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Outlet, useParams, useRouterState } from '@tanstack/react-router';
import { meQuery } from '@/api/queries';
import { NewAgentDialog } from '@/components/AgentsSection';
import { NoAccess } from '@/components/NoAccess';
import { ErrorText, Loading } from '@/components/Spinner';
import { CommandPalette } from '@/components/layout/CommandPalette';
import { Sidebar } from '@/components/layout/Sidebar';
import {
  readPref,
  ShellContext,
  writePref,
  type ShellState,
  type SidebarView,
} from '@/components/layout/shell';
import { useDrawer } from '@/components/layout/swipe';
import { cn } from '@/lib/utils';

const DEFAULT_WIDTH = 288;
const clampWidth = (w: number) => Math.min(560, Math.max(220, Math.round(w)));

/**
 * Full-viewport frame: the threads sidebar on the left and the routed view in
 * the middle. Below the md breakpoint the sidebar becomes a drawer.
 */
export function AppShell() {
  const me = useQuery(meQuery);
  const href = useRouterState({ select: (s) => s.location.href });
  // The mobile drawer remembers the location it was opened at, so any
  // navigation closes it.
  const [drawerAt, setDrawerAt] = useState<string | null>(null);
  const drawerOpen = drawerAt === href;
  const {
    present: drawerPresent,
    panel: drawerPanel,
    scrim: drawerScrim,
  } = useDrawer(drawerOpen, (o) => setDrawerAt(o ? href : null));
  const [collapsed, setCollapsedState] = useState(
    () => readPref('sidebar', 'open') === 'collapsed',
  );
  const [width, setWidth] = useState(() => {
    const n = Number(readPref('sidebar.width', ''));
    return Number.isFinite(n) && n > 0 ? clampWidth(n) : DEFAULT_WIDTH;
  });
  const resize = (w: number) => {
    const c = clampWidth(w);
    setWidth(c);
    writePref('sidebar.width', String(c));
  };
  const startResize = (e: React.PointerEvent) => {
    e.preventDefault();
    const x0 = e.clientX;
    const w0 = width;
    const move = (ev: PointerEvent) =>
      setWidth(clampWidth(w0 + ev.clientX - x0));
    const up = (ev: PointerEvent) => {
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      resize(w0 + ev.clientX - x0);
    };
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
  };
  const [newAgent, setNewAgent] = useState(false);
  const { appId } = useParams({ strict: false }) as { appId?: string };
  // Shared by the desktop sidebar and the drawer, and settable from pages.
  const [sidebarView, setSidebarView] = useState<SidebarView>(() =>
    appId ? 'apps' : 'threads',
  );

  const shell = useMemo<ShellState>(
    () => ({
      drawerOpen,
      setDrawerOpen: (o) => setDrawerAt(o ? href : null),
      collapsed,
      setCollapsed: (c) => {
        setCollapsedState(c);
        writePref('sidebar', c ? 'collapsed' : 'open');
      },
      openNewAgent: () => setNewAgent(true),
      sidebarView,
      setSidebarView,
    }),
    [drawerOpen, href, collapsed, sidebarView],
  );

  if (me.isPending)
    return (
      <div className="fixed inset-x-0 top-(--vv-top,0px) flex h-(--vv-height,100dvh) items-center justify-center bg-background md:bg-sidebar">
        <Loading />
      </div>
    );
  if (me.error)
    return (
      <div className="fixed inset-x-0 top-(--vv-top,0px) flex h-(--vv-height,100dvh) items-center justify-center bg-background p-6 md:bg-sidebar">
        <ErrorText error={me.error} />
      </div>
    );

  if (me.data.role === 'disabled') return <NoAccess user={me.data.user} />;

  return (
    <ShellContext.Provider value={shell}>
      <div className="fixed inset-x-0 top-(--vv-top,0px) flex h-(--vv-height,100dvh) overflow-hidden bg-background md:bg-sidebar">
        {!collapsed && (
          <aside
            style={{ width }}
            className="relative hidden shrink-0 md:block"
          >
            <Sidebar />
            <div
              role="separator"
              aria-orientation="vertical"
              aria-label="Resize sidebar"
              tabIndex={0}
              onPointerDown={startResize}
              onKeyDown={(e) => {
                if (e.key === 'ArrowLeft') resize(width - 16);
                else if (e.key === 'ArrowRight') resize(width + 16);
                else return;
                e.preventDefault();
              }}
              className="group absolute inset-y-0 -right-1 z-30 flex w-2.5 cursor-col-resize justify-center focus-visible:outline-none"
            >
              <span
                aria-hidden
                className="my-5 w-0.5 rounded-full bg-border-strong opacity-0 transition-opacity delay-75 group-hover:opacity-100 group-focus-visible:opacity-100 group-active:opacity-100"
              />
            </div>
          </aside>
        )}
        {drawerPresent && (
          <div className="absolute inset-0 z-40 md:hidden">
            <div
              ref={drawerScrim}
              aria-hidden
              className="absolute inset-0 bg-black/50 motion-reduce:transition-opacity motion-reduce:duration-200 motion-reduce:starting:opacity-0"
              onClick={() => setDrawerAt(null)}
            />
            <aside
              ref={drawerPanel}
              className="absolute inset-y-0 left-0 w-[min(320px,86vw)] overflow-hidden rounded-r-2xl shadow-raised will-change-transform motion-reduce:transition-opacity motion-reduce:duration-200 motion-reduce:starting:opacity-0"
            >
              <Sidebar />
            </aside>
          </div>
        )}
        {/* On the desktop the content is one sheet lying on the graphite window. */}
        <main
          className={cn(
            'flex min-w-0 flex-1 flex-col overflow-clip bg-background md:my-2 md:mr-2 md:rounded-xl md:shadow-sheet',
            collapsed && 'md:ml-2',
          )}
        >
          <Outlet />
        </main>
      </div>
      <CommandPalette />
      {newAgent && <NewAgentDialog onClose={() => setNewAgent(false)} />}
    </ShellContext.Provider>
  );
}
