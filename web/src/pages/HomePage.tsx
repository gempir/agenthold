import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import { Check, ListFilter, Maximize2, Minimize2, Plus } from 'lucide-react';
import { meQuery, type Agent } from '@/api/queries';
import { useQuery } from '@tanstack/react-query';
import { can } from '@/lib/roles';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { PlanetView, type ThreadFilter } from '@/components/home/PlanetView';
import { SolarSystem, type Orbiter } from '@/components/home/SolarSystem';
import { isWorking } from '@/components/home/threadStatus';
import { TopBar } from '@/components/layout/TopBar';
import { useShell } from '@/components/layout/shell';
import { Button } from '@/components/ui/button';
import { Menu, MenuItem } from '@/components/ui/menu';
import { useChatIndex, type ChatEntry } from '@/hooks/useChatIndex';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';
import { cn } from '@/lib/utils';

/** Where the camera left from: the planet on screen and the system's centre. */
type Dive = { px: number; py: number; pw: number; cx: number; cy: number };

/** The camera's way into a planet when it did not fly there from the system. */
const FAR_ZOOM = 'scale(2.4)';

export function HomePage() {
  useDocumentTitle('Home');
  const { openNewAgent, fullscreen, setFullscreen } = useShell();
  const [controlsVisible, setControlsVisible] = useState(true);
  const idleTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const lastPointer = useRef({ x: NaN, y: NaN });
  const fullscreenRef = useRef(fullscreen);
  const mayCreate = can(useQuery(meQuery).data, 'agents.create');
  const { agents, chats, loading, error } = useChatIndex();
  const { search, change } = useHomeFilters();
  const navigate = useNavigate();
  const systemRef = useRef<HTMLDivElement>(null);
  const bigPlanetRef = useRef<HTMLSpanElement>(null);
  const [dive, setDive] = useState<Dive>();

  // Polling can reorder the chat index. Keep the planets on their orbits.
  const visible = agents
    .map(({ agent }) => agent)
    .filter(
      (a) =>
        !(search.hideOffline && a.state === 'unreachable') &&
        !(search.hideSleeping && a.state === 'sleeping'),
    )
    .sort((a, b) => a.name.localeCompare(b.name));
  const threadsOf = new Map<string, ChatEntry[]>(
    visible.map((a) => [a.id, []]),
  );
  for (const chat of chats) threadsOf.get(chat.agent.id)?.push(chat);
  const orbiters: Orbiter[] = visible.map((agent) => {
    const threads = threadsOf.get(agent.id)!;
    return {
      agent,
      open: threads.filter((c) => !c.session.settledAt).length,
      working: threads.filter((c) => isWorking(c.session)),
    };
  });
  const focusIndex = orbiters.findIndex((o) => o.agent.id === search.agent);
  const focused = focusIndex >= 0 ? orbiters[focusIndex] : undefined;
  const focusedId = focused?.agent.id;

  const onDive = (agent: Agent, planet: HTMLElement) => {
    const p = planet.getBoundingClientRect();
    const s = systemRef.current?.getBoundingClientRect();
    setDive(
      s
        ? {
            px: p.left + p.width / 2,
            py: p.top + p.height / 2,
            pw: p.width,
            cx: s.left + s.width / 2,
            cy: s.top + s.height / 2,
          }
        : undefined,
    );
    void navigate({
      to: '/',
      search: { ...search, agent: agent.id },
      resetScroll: false,
    });
  };

  // Fly the camera from the planet in the system to where the planet view
  // draws it, so one becomes the other.
  useLayoutEffect(() => {
    const system = systemRef.current;
    if (!system) return;
    if (!focusedId) {
      system.style.transform = '';
      return;
    }
    const big = bigPlanetRef.current?.querySelector<HTMLElement>('.planet');
    if (!dive || !big || !dive.pw) {
      system.style.transform = FAR_ZOOM;
      return;
    }
    const r = big.getBoundingClientRect();
    const s = Math.min(14, Math.max(1.5, big.offsetWidth / dive.pw));
    const x = r.left + r.width / 2 - dive.cx - s * (dive.px - dive.cx);
    const y = r.top + r.height / 2 - dive.cy - s * (dive.py - dive.cy);
    system.style.transform = `translate(${x.toFixed(1)}px, ${y.toFixed(1)}px) scale(${s.toFixed(3)})`;
  }, [focusedId, dive]);

  const close = () => {
    setDive(undefined);
    void navigate({
      to: '/',
      search: (s) => ({ ...s, agent: undefined }),
      resetScroll: false,
    });
  };
  const n = orbiters.length;
  const step = (dir: -1 | 1) => {
    if (focusIndex < 0 || n < 2) return;
    setDive(undefined);
    change({ agent: orbiters[(focusIndex + dir + n) % n].agent.id });
  };

  const enterFullscreen = useCallback(
    (e: ReactMouseEvent) => {
      lastPointer.current = e.detail
        ? { x: e.clientX, y: e.clientY }
        : { x: NaN, y: NaN };
      setFullscreen(true);
      setControlsVisible(true);
      const req = document.documentElement.requestFullscreen?.();
      if (req) void Promise.resolve(req).catch(() => {});
    },
    [setFullscreen],
  );

  const exitFullscreen = useCallback(() => {
    setFullscreen(false);
    if (document.fullscreenElement) {
      const exit = document.exitFullscreen?.();
      if (exit) void Promise.resolve(exit).catch(() => {});
    }
  }, [setFullscreen]);

  useEffect(() => {
    fullscreenRef.current = fullscreen;
  }, [fullscreen]);

  useEffect(
    () => () => {
      if (!fullscreenRef.current) return;
      setFullscreen(false);
      if (document.fullscreenElement) {
        const exit = document.exitFullscreen?.();
        if (exit) void Promise.resolve(exit).catch(() => {});
      }
    },
    [setFullscreen],
  );

  useEffect(() => {
    if (!fullscreen) return;
    const onFsChange = () => {
      if (!document.fullscreenElement) setFullscreen(false);
    };
    document.addEventListener('fullscreenchange', onFsChange);
    return () => document.removeEventListener('fullscreenchange', onFsChange);
  }, [fullscreen, setFullscreen]);

  useEffect(() => {
    if (!fullscreen || focusedId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
      const t = e.target as HTMLElement | null;
      if (
        t?.closest(
          'input, textarea, [contenteditable], [role="menu"], [role="dialog"]',
        )
      )
        return;
      if (e.key === 'Escape') {
        e.preventDefault();
        exitFullscreen();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [fullscreen, focusedId, exitFullscreen]);

  const scheduleHideControls = useCallback(() => {
    clearTimeout(idleTimer.current);
    idleTimer.current = setTimeout(() => setControlsVisible(false), 2500);
  }, []);

  useEffect(() => {
    if (!fullscreen) {
      clearTimeout(idleTimer.current);
      return;
    }
    scheduleHideControls();
    const reveal = () => {
      setControlsVisible(true);
      scheduleHideControls();
    };
    const onMove = (e: PointerEvent) => {
      // Toggling cursor: none can fire a synthetic pointermove at the same
      // coordinates; only reveal when the pointer actually moved.
      if (
        e.clientX === lastPointer.current.x &&
        e.clientY === lastPointer.current.y
      )
        return;
      lastPointer.current = { x: e.clientX, y: e.clientY };
      reveal();
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerdown', reveal);
    return () => {
      clearTimeout(idleTimer.current);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerdown', reveal);
    };
  }, [fullscreen, scheduleHideControls]);

  const working = orbiters.reduce((s, o) => s + o.working.length, 0);
  const open = orbiters.reduce((s, o) => s + o.open, 0);
  const idle = fullscreen && !controlsVisible;

  return (
    <div
      className={cn(
        'starfield starfield-sky relative flex min-h-0 flex-1 flex-col overflow-clip',
        idle && 'fullscreen-idle',
      )}
    >
      {!fullscreen ? (
        <TopBar
          className="[--edge-color:transparent]"
          actions={
            agents.length > 0 &&
            !focused && (
              <>
                <HomeFilters />
                {orbiters.length > 0 && (
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label="Full screen"
                    title="Full screen"
                    onClick={enterFullscreen}
                    className="text-subtle-foreground hover:text-foreground"
                  >
                    <Maximize2 className="size-4" />
                  </Button>
                )}
              </>
            )
          }
        />
      ) : (
        <div className="pointer-events-none absolute top-0 right-0 z-20 flex h-[calc(3rem+var(--safe-top))] items-center pt-(--safe-top) pr-[max(0.75rem,var(--safe-right))] md:h-[calc(2.75rem+var(--safe-top))] md:pr-[max(1rem,var(--safe-right))]">
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Exit full screen"
            title="Exit full screen (Esc)"
            onClick={exitFullscreen}
            className={cn(
              'pointer-events-auto text-subtle-foreground transition-opacity duration-300 hover:text-foreground focus-visible:opacity-100 motion-reduce:transition-none',
              controlsVisible ? 'opacity-70 hover:opacity-100' : 'opacity-0',
            )}
          >
            <Minimize2 className="size-4" />
          </Button>
        </div>
      )}
      {error && (
        <div className="px-5 py-2">
          <ErrorText error={error} />
        </div>
      )}
      {agents.length === 0 ? (
        loading ? (
          <Loading />
        ) : (
          !error && (
            <div className="relative flex flex-1 flex-col items-center justify-center gap-4 px-5 text-center">
              <AgentAvatar name="agenthold" className="size-24" />
              <h1 className="text-2xl font-medium tracking-tight">
                An empty sky
              </h1>
              {mayCreate ? (
                <>
                  <p className="max-w-sm text-sm text-muted-foreground">
                    Create your first agent to set a planet in orbit, then
                    follow its threads here.
                  </p>
                  <Button onClick={openNewAgent}>
                    <Plus className="size-4" />
                    New agent
                  </Button>
                </>
              ) : (
                <p>
                  Ask an admin to share an agent, add you to a team, or grant
                  agent creation.
                </p>
              )}
            </div>
          )
        )
      ) : (
        <div className="space relative min-h-0 flex-1">
          <span className="shooting-star" aria-hidden />
          {orbiters.length ? (
            <SolarSystem
              orbiters={orbiters}
              onDive={onDive}
              zoomed={!!focused}
              systemRef={systemRef}
            />
          ) : (
            <div className="grid h-full place-items-center text-sm text-muted-foreground">
              All agents are hidden by the filters.
            </div>
          )}
          {!fullscreen && !focused && orbiters.length > 0 && (
            <p
              aria-live="polite"
              className="pointer-events-none absolute bottom-[max(1rem,var(--safe-bottom))] left-5 font-mono text-2xs tracking-widest text-subtle-foreground uppercase"
            >
              {n} {n === 1 ? 'agent' : 'agents'}
              {working > 0 && (
                <>
                  {' · '}
                  <span className="text-success">{working} working</span>
                </>
              )}
              {' · '}
              {open} open {open === 1 ? 'thread' : 'threads'}
            </p>
          )}
          {focused && (
            <PlanetView
              key={focused.agent.id}
              orbiter={focused}
              threads={threadsOf.get(focused.agent.id) ?? []}
              filter={(search.threads ?? 'all') as ThreadFilter}
              onFilter={(f) => change({ threads: f === 'all' ? undefined : f })}
              onClose={close}
              onStep={n > 1 ? step : undefined}
              planetRef={bigPlanetRef}
            />
          )}
        </div>
      )}
    </div>
  );
}

function useHomeFilters() {
  const search = useSearch({ from: '/app/' });
  const navigate = useNavigate();
  const change = (patch: Partial<typeof search>) =>
    void navigate({
      to: '/',
      search: { ...search, ...patch },
      replace: true,
      resetScroll: false,
    });

  return { search, change };
}

/** One quiet menu for which planets to show. */
function HomeFilters() {
  const { search, change } = useHomeFilters();
  const active = Number(!!search.hideOffline) + Number(!!search.hideSleeping);
  return (
    <Menu
      align="end"
      trigger={({ open, toggle }) => (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label={active ? `Filters (${active})` : 'Filters'}
          title="Filters"
          onClick={toggle}
          className={cn(
            'text-subtle-foreground hover:text-foreground',
            active && 'text-foreground',
          )}
        >
          <ListFilter className="size-4" />
        </Button>
      )}
    >
      {() => (
        <>
          {(
            [
              ['hideSleeping', 'Hide sleeping'],
              ['hideOffline', 'Hide offline'],
            ] as const
          ).map(([key, label]) => (
            <MenuItem
              key={key}
              role="menuitemcheckbox"
              aria-checked={!!search[key]}
              onClick={() => change({ [key]: !search[key] || undefined })}
            >
              <Check
                aria-hidden
                className={cn('size-4', !search[key] && 'invisible')}
              />
              {label}
            </MenuItem>
          ))}
        </>
      )}
    </Menu>
  );
}
