import {
  lazy,
  Suspense,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  ArrowUpLeft,
  ChevronRight,
  FileText,
  Loader2,
  Maximize2,
  MessagesSquare,
  Minimize2,
  Settings2,
  Share2,
  X,
} from 'lucide-react';
import { sessionsQuery, type Agent, type Session } from '@/api/queries';
import { FilesTab } from '@/components/FilesTab';
import { GitTab } from '@/components/GitTab';
import { ErrorText, Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { ThreadDetails } from '@/components/agent/ThreadDetails';
import { AgentControls, AgentDetails } from '@/components/agent/AgentControls';
import { AGENT_SECTIONS, type Access } from '@/components/agent/sections';
import {
  isBuiltinTab,
  openPanelTab,
  parseTab,
  usePanelTabs,
  type BuiltinTab,
  type DynamicTab,
  type PanelTab,
} from '@/components/agent/panelTabs';
import { BrowserPane } from '@/components/workspace/BrowserPane';
import { DiffPane } from '@/components/workspace/DiffPane';
import { FileViewer } from '@/components/workspace/FileViewer';
import { composerKey } from '@/lib/composerContext';
import { baseName, resolveFileRef } from '@/lib/files';
import { useAgentActions } from '@/hooks/useAgentActions';
import { cn } from '@/lib/utils';
import { readPref, writePref } from '@/components/layout/shell';

const MIN_PANEL_WIDTH = 320;

const TerminalTab = lazy(() =>
  import('@/components/TerminalTab').then((m) => ({ default: m.TerminalTab })),
);
const ChatView = lazy(() => import('@/components/chat/ChatView'));

export {
  isPanelTab,
  panelTabNeedsUse,
  type PanelTab,
} from '@/components/agent/panelTabs';

/** What the panel's tabs can open: files, other threads, the main view. */
export type PanelActions = {
  /** Opens a file (relative to the home) in a tab, at a line. */
  onOpenFile: (path: string, line?: number) => void;
  /** Opens a thread in a tab beside the open one. */
  onOpenThread: (sessionId: string) => void;
  /** Shows a thread in the main view instead of the panel. */
  onOpenInMain: (sessionId: string) => void;
  /** Closes a file or thread tab. */
  onCloseTab: (tab: DynamicTab) => void;
};

/**
 * The floating right-hand panel next to a thread: a tabbed workspace with the
 * changes, files and terminal of the agent, its status and settings, and tabs
 * for open files and threads beside this one.
 */
export function AgentPanel({
  agent,
  access,
  tab,
  sessionId,
  wide,
  onTab,
  onWide,
  onClose,
  actions,
  onShare,
  showUsage,
  onShowUsage,
}: {
  agent: Agent;
  access: Access;
  tab: PanelTab;
  sessionId?: string;
  wide: boolean;
  onTab: (t: PanelTab) => void;
  onWide: (w: boolean) => void;
  onClose: () => void;
  actions: PanelActions;
  /** Opens the open thread's share dialog. */
  onShare?: () => void;
  /** Whether the top bar shows the machine's CPU, memory and disk. */
  showUsage: boolean;
  onShowUsage: (show: boolean) => void;
}) {
  const panel = useRef<HTMLElement>(null);
  const drag = useRef<{ pointerId: number; x: number; width: number }>(null);
  const [width, setWidth] = useState(
    () => Number(readPref('panelWide.width', '')) || undefined,
  );
  const resize = (requested: number, save: boolean) => {
    const layout = panel.current?.parentElement;
    if (!layout) return;
    const next = Math.min(
      Math.max(MIN_PANEL_WIDTH, requested),
      layout.clientWidth - MIN_PANEL_WIDTH,
    );
    setWidth(next);
    if (save) writePref('panelWide.width', String(next));
  };

  const tabs: { id: BuiltinTab; label: string }[] = [
    { id: 'overview', label: 'Overview' },
    { id: 'diff', label: 'Diff' },
    { id: 'files', label: 'Files' },
    { id: 'git', label: 'Git' },
    { id: 'preview', label: 'Preview' },
    ...(access.canUse ? [{ id: 'terminal' as const, label: 'Terminal' }] : []),
  ];
  const open = usePanelTabs(agent.id, tab);
  // A link straight to a file or thread tab keeps it open like any other.
  useEffect(() => {
    if (!isBuiltinTab(tab)) openPanelTab(agent.id, tab);
  }, [agent.id, tab]);
  const sessions = useQuery(sessionsQuery(agent.id));
  const session = sessions.data?.find((s) => s.id === sessionId);
  const active = parseTab(tab);
  const fills =
    tab === 'diff' ||
    tab === 'preview' ||
    tab === 'terminal' ||
    active.kind !== 'builtin';
  const [terminalState, setTerminalState] = useState(() => ({
    agentId: agent.id,
    mounted: tab === 'terminal',
  }));
  if (terminalState.agentId !== agent.id) {
    setTerminalState({ agentId: agent.id, mounted: tab === 'terminal' });
  } else if (tab === 'terminal' && !terminalState.mounted) {
    setTerminalState({ agentId: agent.id, mounted: true });
  }
  const terminalMounted =
    terminalState.agentId === agent.id && terminalState.mounted;
  return (
    <>
      <div
        aria-hidden
        onClick={onClose}
        className="fixed inset-x-0 top-(--vv-top,0px) z-30 h-(--vv-height,100dvh) bg-black/45 transition-opacity duration-200 xl:hidden starting:opacity-0"
      />
      <aside
        ref={panel}
        aria-label="Agent panel"
        style={
          {
            '--panel-wide-width': width ? `${width}px` : 'min(720px, 50vw)',
            '--panel-min-width': `${MIN_PANEL_WIDTH}px`,
          } as CSSProperties
        }
        className={cn(
          'fixed top-(--vv-top,0px) right-0 z-30 flex h-(--vv-height,100dvh) w-[min(460px,100vw)] pt-[max(0.5rem,var(--safe-top))] pr-[max(0.5rem,var(--safe-right))] pb-[max(0.5rem,var(--safe-bottom-trim))] pl-[max(0.5rem,var(--safe-left))] transition-[translate,opacity] duration-300 ease-(--ease-spring) xl:static xl:top-auto xl:z-auto xl:h-auto xl:shrink-0 xl:p-0 motion-safe:starting:translate-x-8 starting:opacity-0',
          wide &&
            'w-[min(720px,100vw)] xl:relative xl:w-(--panel-wide-width) xl:max-w-[calc(100%-var(--panel-min-width))]',
        )}
      >
        {wide && (
          <div
            role="separator"
            aria-orientation="vertical"
            aria-label="Resize agent panel"
            tabIndex={0}
            onPointerDown={(e) => {
              if (e.button !== 0 || drag.current || !panel.current) return;
              drag.current = {
                pointerId: e.pointerId,
                x: e.clientX,
                width: panel.current.getBoundingClientRect().width,
              };
              e.currentTarget.setPointerCapture(e.pointerId);
            }}
            onPointerMove={(e) => {
              const start = drag.current;
              if (start?.pointerId === e.pointerId)
                resize(start.width + start.x - e.clientX, false);
            }}
            onPointerUp={(e) => {
              const start = drag.current;
              if (start?.pointerId === e.pointerId && start.x !== e.clientX)
                resize(start.width + start.x - e.clientX, true);
            }}
            onLostPointerCapture={(e) => {
              if (drag.current?.pointerId === e.pointerId) drag.current = null;
            }}
            onKeyDown={(e) => {
              if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
              if (!panel.current) return;
              e.preventDefault();
              const delta = e.key === 'ArrowLeft' ? 16 : -16;
              resize(panel.current.getBoundingClientRect().width + delta, true);
            }}
            className="group absolute inset-y-0 -left-1 z-10 hidden w-2.5 touch-none cursor-col-resize justify-center focus-visible:outline-none xl:flex"
          >
            <span
              aria-hidden
              className="my-5 w-0.5 rounded-full bg-border-strong opacity-0 transition-opacity delay-75 group-hover:opacity-100 group-focus-visible:opacity-100 group-active:opacity-100"
            />
          </div>
        )}
        <div className="flex min-h-0 w-full flex-col overflow-hidden rounded-xl border border-border bg-background shadow-raised xl:rounded-none xl:border-y-0 xl:border-r-0 xl:border-divider xl:shadow-none">
          <div className="flex h-11 shrink-0 items-center gap-1 px-2">
            <div
              role="tablist"
              aria-label="Workspace"
              className="flex min-w-0 flex-1 items-center overflow-x-auto [scrollbar-width:none]"
            >
              {tabs.map((t) => (
                <button
                  key={t.id}
                  role="tab"
                  type="button"
                  aria-selected={tab === t.id}
                  onClick={() => onTab(t.id)}
                  className={cn(
                    'pressable shrink-0 rounded-lg px-[7px] py-1 text-xs',
                    tab === t.id
                      ? 'bg-selected font-medium text-foreground'
                      : 'font-medium text-muted-foreground hover:bg-hover hover:text-foreground',
                  )}
                >
                  {t.label}
                </button>
              ))}
            </div>
            {onShare && (
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-muted-foreground"
                aria-label="Share thread"
                title="Share thread"
                onClick={onShare}
              >
                <Share2 className="size-4" />
              </Button>
            )}
            <Button
              variant="ghost"
              size="icon-sm"
              className="hidden text-muted-foreground sm:inline-flex"
              aria-label={wide ? 'Narrow panel' : 'Widen panel'}
              title={wide ? 'Narrow panel' : 'Widen panel'}
              onClick={() => onWide(!wide)}
            >
              {wide ? (
                <Minimize2 className="size-4" />
              ) : (
                <Maximize2 className="size-4" />
              )}
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              aria-label="Close panel"
              onClick={onClose}
            >
              <X className="size-4" />
            </Button>
          </div>
          {open.length > 0 && (
            <div
              role="tablist"
              aria-label="Open tabs"
              className="flex shrink-0 items-center gap-1 overflow-x-auto border-b px-2 py-1.5"
            >
              {open.map((t) => (
                <OpenTab
                  key={t}
                  tab={t}
                  active={t === tab}
                  title={tabTitle(t, sessions.data)}
                  onSelect={() => onTab(t)}
                  onClose={() => actions.onCloseTab(t)}
                />
              ))}
            </div>
          )}
          <div
            className={cn(
              'min-h-0 flex-1',
              // These scroll on their own and take the panel's height.
              fills ? 'flex flex-col overflow-hidden' : 'overflow-y-auto p-4',
            )}
          >
            {tab === 'overview' && (
              <Overview
                agent={agent}
                access={access}
                session={session}
                onOpenDiff={() => onTab('diff')}
                showUsage={showUsage}
                onShowUsage={onShowUsage}
              />
            )}
            {tab === 'diff' && (
              <PanelDiff
                agent={agent}
                access={access}
                repoPath={session?.git?.repoPath ?? session?.cwd}
                repoPathIsRoot={session?.git?.repoPath !== undefined}
                composer={composerKey(agent.id, sessionId)}
                onOpenFile={actions.onOpenFile}
              />
            )}
            {tab === 'git' && <PanelGit agent={agent} access={access} />}
            {tab === 'preview' && (
              <PanelPreview
                agent={agent}
                access={access}
                composer={composerKey(agent.id, sessionId)}
              />
            )}
            {tab === 'files' && (
              <PanelFiles
                agent={agent}
                access={access}
                onOpenFile={(p) => actions.onOpenFile(p)}
              />
            )}
            {active.kind === 'file' && (
              <FileViewer
                key={active.path}
                agentId={agent.id}
                path={active.path}
                line={active.line}
                canUse={access.canUse}
                composerKey={
                  access.canUse ? composerKey(agent.id, sessionId) : undefined
                }
                onOpenFile={actions.onOpenFile}
              />
            )}
            {active.kind === 'thread' && (
              <ThreadTab
                key={active.sessionId}
                agent={agent}
                access={access}
                sessionId={active.sessionId}
                sessions={sessions.data}
                actions={actions}
              />
            )}
            {terminalMounted && access.canUse && (
              <div
                className={cn(
                  'flex min-h-0 flex-1 flex-col',
                  tab !== 'terminal' && 'hidden',
                )}
              >
                {agent.state === 'sleeping' && (
                  <p className="shrink-0 px-3 pt-2 text-sm text-muted-foreground">
                    Opening the terminal wakes the agent
                  </p>
                )}
                <Suspense fallback={<Loading />}>
                  <TerminalTab
                    key={agent.id}
                    agentId={agent.id}
                    active={tab === 'terminal'}
                    fill
                  />
                </Suspense>
              </div>
            )}
          </div>
        </div>
      </aside>
    </>
  );
}

function tabTitle(t: DynamicTab, sessions: Session[] | undefined): string {
  const p = parseTab(t);
  if (p.kind === 'file')
    return `${baseName(p.path)}${p.line ? `:${p.line}` : ''}`;
  if (p.kind === 'thread')
    return sessions?.find((s) => s.id === p.sessionId)?.title || 'Thread';
  return t;
}

function OpenTab({
  tab,
  active,
  title,
  onSelect,
  onClose,
}: {
  tab: DynamicTab;
  active: boolean;
  title: string;
  onSelect: () => void;
  onClose: () => void;
}) {
  const p = parseTab(tab);
  const Icon = p.kind === 'thread' ? MessagesSquare : FileText;
  return (
    <span
      className={cn(
        'group flex max-w-52 shrink-0 items-center rounded-md border text-xs',
        active
          ? 'border-border bg-accent text-foreground'
          : 'border-transparent text-muted-foreground hover:text-foreground',
      )}
    >
      <button
        type="button"
        role="tab"
        aria-selected={active}
        title={p.kind === 'file' ? p.path : title}
        onClick={onSelect}
        onAuxClick={(e) => {
          if (e.button === 1) {
            e.preventDefault();
            onClose();
          }
        }}
        className="flex min-w-0 items-center gap-1.5 py-1 pr-1 pl-2"
      >
        <Icon className="size-3.5 shrink-0" aria-hidden />
        <span className="truncate">{title}</span>
      </button>
      <button
        type="button"
        aria-label={`Close ${title}`}
        title="Close tab"
        onClick={onClose}
        className="mr-0.5 rounded p-0.5 opacity-60 hover:bg-background hover:opacity-100"
      >
        <X className="size-3" aria-hidden />
      </button>
    </span>
  );
}

/** Another thread beside the open one: watch it and talk to it. */
function ThreadTab({
  agent,
  access,
  sessionId,
  sessions,
  actions,
}: {
  agent: Agent;
  access: Access;
  sessionId: string;
  sessions?: Session[];
  actions: PanelActions;
}) {
  const s = sessions?.find((x) => x.id === sessionId);
  const children = (sessions ?? []).filter(
    (x) => x.origin?.agentId === agent.id && x.origin.sessionId === sessionId,
  );
  return (
    <div data-testid="panel-thread" className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b px-3 py-1.5">
        {s?.running ? (
          <Loader2
            role="img"
            aria-label="running"
            className="size-3.5 shrink-0 animate-spin text-info"
          />
        ) : (
          <MessagesSquare
            className="size-3.5 shrink-0 text-muted-foreground"
            aria-hidden
          />
        )}
        <span className="min-w-0 flex-1 truncate text-sm font-medium">
          {s?.title || 'Thread'}
        </span>
        <Button
          variant="outline"
          size="sm"
          onClick={() => actions.onOpenInMain(sessionId)}
        >
          <ArrowUpLeft className="size-3.5" aria-hidden />
          Open in main view
        </Button>
      </div>
      <Suspense fallback={<Loading />}>
        <ChatView
          sessionId={sessionId}
          agentId={agent.id}
          session={s}
          subthreads={children}
          canUse={
            access.canUse &&
            s?.shareRole !== 'viewer' &&
            s?.parentKind !== 'claude_subagent'
          }
          agentState={agent.state}
          agentName={agent.name}
          initialRunning={s?.running}
          compact
          onOpenFile={(p, line) =>
            actions.onOpenFile(resolveFileRef(p, s?.cwd), line)
          }
          onOpenSubthread={actions.onOpenThread}
          onOpenSubthreadInMain={actions.onOpenInMain}
        />
      </Suspense>
    </div>
  );
}

function PanelDiff({
  agent,
  access,
  repoPath,
  repoPathIsRoot,
  composer,
  onOpenFile,
}: {
  agent: Agent;
  access: Access;
  repoPath?: string;
  repoPathIsRoot?: boolean;
  composer: string;
  onOpenFile: (path: string, line?: number) => void;
}) {
  const { action, busy } = useAgentActions(agent);
  return (
    <>
      <DiffPane
        agentId={agent.id}
        canUse={access.canUse}
        repoPath={repoPath}
        repoPathIsRoot={repoPathIsRoot}
        composerKey={access.canUse ? composer : undefined}
        onOpenFile={onOpenFile}
        starting={busy}
        onStart={() => action.mutate('start')}
      />
      <ErrorText error={action.error} />
    </>
  );
}

function PanelPreview({
  agent,
  access,
  composer,
}: {
  agent: Agent;
  access: Access;
  composer: string;
}) {
  const { action, busy } = useAgentActions(agent);
  return (
    <>
      <BrowserPane
        agentId={agent.id}
        canUse={access.canUse}
        composerKey={access.canUse ? composer : undefined}
        starting={busy}
        onStart={() => action.mutate('start')}
      />
      <ErrorText error={action.error} />
    </>
  );
}

function PanelGit({ agent, access }: { agent: Agent; access: Access }) {
  const { action, busy } = useAgentActions(agent);
  return (
    <>
      <GitTab
        agentId={agent.id}
        canUse={access.canUse}
        starting={busy}
        onStart={() => action.mutate('start')}
      />
      <ErrorText error={action.error} />
    </>
  );
}

function PanelFiles({
  agent,
  access,
  onOpenFile,
}: {
  agent: Agent;
  access: Access;
  onOpenFile: (path: string) => void;
}) {
  const { action, busy } = useAgentActions(agent);
  return (
    <>
      <FilesTab
        agentId={agent.id}
        canUse={access.canUse}
        starting={busy}
        onStart={() => action.mutate('start')}
        onOpenFile={onOpenFile}
      />
      <ErrorText error={action.error} />
    </>
  );
}

function Block({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="grid gap-2 border-t pt-4 first:border-t-0 first:pt-0">
      <h3 className="text-xs font-medium text-muted-foreground">{title}</h3>
      {children}
    </section>
  );
}

function Overview({
  agent: a,
  access,
  session,
  onOpenDiff,
  showUsage,
  onShowUsage,
}: {
  agent: Agent;
  access: Access;
  session?: Session;
  onOpenDiff: () => void;
  showUsage: boolean;
  onShowUsage: (show: boolean) => void;
}) {
  return (
    <div className="grid gap-4">
      <Block title="Status">
        <AgentControls agent={a} canUse={access.canUse} compact />
        <label
          title="CPU, memory and disk of the machine"
          className="flex w-fit cursor-pointer items-center gap-2 text-sm"
        >
          <Checkbox
            checked={showUsage}
            onChange={(e) => onShowUsage(e.target.checked)}
          />
          Show resources in the top bar
        </label>
      </Block>

      {session && (
        <ThreadDetails
          agent={a}
          session={session}
          canUse={access.canUse}
          onOpenDiff={onOpenDiff}
        />
      )}

      <Block title="Sandbox">
        <AgentDetails agent={a} />
      </Block>

      <section className="grid gap-2 border-t pt-4">
        <Link
          to="/a/$agentId/settings"
          params={{ agentId: a.id }}
          className="group -mx-2 flex w-fit items-center gap-1.5 rounded-lg px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-accent/60 hover:text-foreground"
        >
          <Settings2 className="size-3.5" aria-hidden />
          Settings
          <ChevronRight
            className="size-3 opacity-0 group-hover:opacity-100"
            aria-hidden
          />
        </Link>
        <ul className="-mx-2 grid grid-cols-1 gap-px">
          {AGENT_SECTIONS.filter((s) => s.show(access)).map((s) => (
            <li key={s.id}>
              <Link
                to="/a/$agentId/settings"
                params={{ agentId: a.id }}
                search={{ tab: s.id }}
                className="group flex items-center gap-3 rounded-lg px-2 py-1.5 text-sm hover:bg-accent/60"
              >
                <s.icon
                  className="size-4 shrink-0 text-muted-foreground"
                  aria-hidden
                />
                <span className="min-w-0 flex-1">
                  {s.label}
                  <span className="block truncate text-xs text-muted-foreground">
                    {s.hint}
                  </span>
                </span>
                <ChevronRight
                  className="size-3.5 text-muted-foreground opacity-0 group-hover:opacity-100"
                  aria-hidden
                />
              </Link>
            </li>
          ))}
        </ul>
      </section>
    </div>
  );
}
