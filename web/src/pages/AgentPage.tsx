import { lazy, Suspense, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import {
  ArrowLeft,
  ArrowUpRight,
  Bot,
  Check,
  Loader2,
  PanelRight,
  Settings2,
} from 'lucide-react';
import {
  agentQuery,
  harnessesQuery,
  sessionsQuery,
  type Agent,
  type PermissionMode,
  type Session,
} from '@/api/queries';
import type { DraftModelTarget } from '@/components/ModelPicker';
import { DEFAULT_COMPOSER_PLACEHOLDER } from '@/components/chat/Composer';
import { AgentAvatar } from '@/components/AgentAvatar';
import { HarnessIcon } from '@/components/HarnessIcon';
import { ErrorText, Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { AgentLoadError } from '@/components/agent/AgentLoadError';
import { AgentNotice } from '@/components/agent/AgentNotice';
import {
  AgentPanel,
  panelTabNeedsUse,
  type PanelActions,
  type PanelTab,
} from '@/components/agent/AgentPanel';
import {
  closePanelTab,
  fileTab,
  openPanelTab,
  parseTab,
  threadLinkHandlers,
  threadTab,
  type DynamicTab,
} from '@/components/agent/panelTabs';
import { EditableTitle } from '@/components/agent/EditableTitle';
import { ThreadDetailsCard } from '@/components/agent/ThreadDetailsCard';
import { resolveFileRef } from '@/lib/files';
import {
  DiffPill,
  DraftProjectPicker,
  SessionGitLine,
  gitStartArgs,
  useGitDraft,
} from '@/components/agent/GitMeta';
import { HarnessMeta } from '@/components/agent/HarnessMeta';
import { agentDraftKey } from '@/lib/drafts';
import { DraftChat } from '@/components/chat/DraftChat';
import { ThreadShareDialog } from '@/components/chat/ThreadShareDialog';
import { PanelRail } from '@/components/agent/PanelRail';
import { ThreadActions } from '@/components/agent/ThreadActions';
import { ThreadStatusChip } from '@/components/agent/ThreadStatus';
import { Crumb, TopBar } from '@/components/layout/TopBar';
import { readPref, writePref } from '@/components/layout/shell';
import { useSettle } from '@/hooks/useSettle';
import { useStartChat } from '@/hooks/useStartChat';
import { useDraftModel } from '@/hooks/useDraftModel';
import { cn } from '@/lib/utils';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';

const ChatView = lazy(() => import('@/components/chat/ChatView'));

/** Owners and shared users use an agent; only owners configure it. */
export const accessOf = (a: Agent) => ({
  canUse: a.role === 'owner' || a.role === 'shared',
  isOwner: a.role === 'owner',
});

/** A thread with one agent (a session in the API), or a fresh draft when
 * none is open. */
export function AgentPage({
  agentId,
  sessionId,
  panel,
  cwd,
  onPanel,
}: {
  agentId: string;
  sessionId?: string;
  panel?: PanelTab;
  /** Preselects this directory (a repository) in the draft composer. */
  cwd?: string;
  onPanel: (p: PanelTab | undefined) => void;
}) {
  const q = useQuery(agentQuery(agentId));
  const sessions = useQuery(sessionsQuery(agentId));
  const harnesses = useQuery(harnessesQuery);
  const [wide, setWideState] = useState(
    () => readPref('panelWide', '') === '1',
  );
  const navigate = useNavigate();
  const start = useStartChat();
  const settle = useSettle();
  const { draftHarness, draftModel, resolvingModel, pickDraftModel } =
    useDraftModel(q.data, !sessionId);
  const [gitDraft, setGitDraft, resolvingProject] = useGitDraft(cwd);
  const [draftMultiModels, setDraftMultiModels] = useState<DraftModelTarget[]>(
    [],
  );
  const [draftPermissionMode, setDraftPermissionMode] =
    useState<PermissionMode>('full-access');
  const [backgroundSessions, setBackgroundSessions] = useState<Session[]>([]);
  const [shareOpen, setShareOpen] = useState(false);
  // The tab shows the open chat's title, then the agent.
  const active = sessions.data?.find((s) => s.id === sessionId);
  useDocumentTitle(
    sessionId ? active?.title || 'New thread' : undefined,
    q.data?.name,
  );

  if (q.isPending)
    return (
      <>
        <TopBar />
        <Loading />
      </>
    );
  if (q.error)
    return (
      <>
        <TopBar />
        <AgentLoadError error={q.error} />
      </>
    );

  const a = q.data;
  const baseAccess = accessOf(a);
  const selected = active;
  const access =
    selected?.shareRole === 'viewer'
      ? { canUse: false, isOwner: false }
      : selected?.shareRole === 'collaborator'
        ? { canUse: true, isOwner: false }
        : baseAccess;

  // The panel's workspace: files and threads open in tabs beside the thread.
  const openTab = (t: DynamicTab) => onPanel(openPanelTab(agentId, t));
  const closeTab = (t: DynamicTab) => {
    const next = closePanelTab(
      agentId,
      t,
      parseTab(t).kind === 'file' ? 'files' : 'overview',
    );
    if (panel === t) onPanel(next);
  };
  const actions: PanelActions = {
    onOpenFile: (path, line) => openTab(fileTab(path, line)),
    onOpenThread: (id) => openTab(threadTab(id)),
    onOpenInMain: (id) => {
      const t = threadTab(id);
      const next = closePanelTab(agentId, t);
      void navigate({
        to: '/a/$agentId',
        params: { agentId },
        search: { s: id, panel: panel === t ? next : panel },
      });
    },
    onCloseTab: closeTab,
  };
  const notice = <AgentNotice agent={a} canUse={access.canUse} />;
  const isSubthread =
    !!selected?.origin &&
    selected.origin.agentId === a.id &&
    !!selected.origin.sessionId;
  const parentSession = selected?.origin?.sessionId
    ? sessions.data?.find((s) => s.id === selected.origin?.sessionId)
    : undefined;
  const parentTitle =
    parentSession?.title || selected?.origin?.sessionTitle || 'Parent thread';
  const childSessions = selected
    ? (sessions.data ?? [])
        .filter(
          (s) =>
            s.origin?.agentId === a.id && s.origin.sessionId === selected.id,
        )
        .slice()
        .sort((x, y) => x.createdAt.localeCompare(y.createdAt))
    : [];
  const harnessNameOf = (id: string) =>
    harnesses.data?.find((h) => h.id === id)?.name ?? id;
  const harnessIconOf = (id: string) =>
    harnesses.data?.find((h) => h.id === id)?.iconUrl;

  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex min-w-0 flex-1 flex-col">
        <TopBar
          actions={
            <>
              <ThreadDetailsCard
                agent={a}
                session={selected}
                canUse={access.canUse}
                onOpenDiff={() => onPanel('diff')}
              />
              {selected ? (
                <ThreadActions
                  agentId={agentId}
                  session={selected}
                  canUse={access.canUse}
                  settling={settle.isPending}
                  onSettle={() =>
                    settle.mutate({
                      session: selected,
                      settle: !selected.settledAt,
                    })
                  }
                  onShare={() => setShareOpen(true)}
                />
              ) : (
                <Button
                  asChild
                  variant="ghost"
                  size="icon-sm"
                  className="text-muted-foreground"
                >
                  <Link
                    to="/a/$agentId/settings"
                    params={{ agentId }}
                    aria-label="Agent settings"
                    title="Agent settings: open the agent's settings page"
                  >
                    <Settings2 className="size-4" />
                  </Link>
                </Button>
              )}
              <Button
                variant="ghost"
                size="icon-sm"
                // The rail at the right edge opens the panel on wider screens.
                className={cn(
                  'md:hidden',
                  panel
                    ? 'bg-selected text-foreground'
                    : 'text-muted-foreground',
                )}
                aria-label="Agent panel"
                aria-pressed={!!panel}
                title="Agent panel: changes, files, preview and terminal"
                onClick={() => onPanel(panel ? undefined : 'overview')}
              >
                <PanelRight className="size-4" />
              </Button>
            </>
          }
        >
          {selected ? (
            <div className="flex min-w-0 flex-1 items-center gap-2.5">
              <Link
                to="/a/$agentId"
                params={{ agentId }}
                aria-label={`Agent ${a.name}`}
                title={`${a.name}: start a new thread with this agent`}
                className="pressable shrink-0 rounded-full"
              >
                <AgentAvatar
                  name={a.name}
                  state={a.state}
                  active={selected.running}
                  className="size-6"
                />
              </Link>
              <div className="flex min-w-0 flex-1 flex-col justify-center">
                <div className="flex min-w-0 items-center gap-2 text-sm leading-5 font-medium text-foreground">
                  <span className="flex min-w-0 items-center">
                    <EditableTitle
                      session={selected}
                      canRename={access.canUse}
                    />
                  </span>
                  <ThreadStatusChip
                    session={selected}
                    agent={a}
                    className="hidden @lg/topbar:inline-flex"
                  />
                </div>
                <div className="flex min-w-0 items-center gap-1.5 text-2xs leading-4 text-subtle-foreground">
                  {/* A narrow bar is for the title: the status moves down here. */}
                  <ThreadStatusChip
                    session={selected}
                    agent={a}
                    narrow
                    className="@lg/topbar:hidden"
                  />
                  <Link
                    to="/a/$agentId"
                    params={{ agentId }}
                    className="shrink-0 truncate hover:text-foreground"
                  >
                    {a.name}
                  </Link>
                  {isSubthread && selected.origin && (
                    <>
                      <span aria-hidden>›</span>
                      <Link
                        to="/a/$agentId"
                        params={{ agentId }}
                        search={{ s: selected.origin.sessionId }}
                        className="truncate hover:text-foreground hover:underline"
                      >
                        {parentTitle}
                      </Link>
                    </>
                  )}
                  {!isSubthread && (selected.project || selected.git) && (
                    <>
                      <span aria-hidden className="hidden @lg/topbar:inline">
                        ·
                      </span>
                      <span className="hidden truncate @lg/topbar:inline">
                        {selected.project?.name || selected.git?.project}
                      </span>
                    </>
                  )}
                </div>
              </div>
            </div>
          ) : (
            <Crumb current className="min-w-0">
              <AgentAvatar name={a.name} state={a.state} className="size-5" />
              <Link
                to="/a/$agentId"
                params={{ agentId }}
                className="truncate hover:text-foreground"
              >
                {a.name}
              </Link>
            </Crumb>
          )}
        </TopBar>

        <ErrorText error={settle.error} />
        {isSubthread && selected?.origin && (
          <div
            role="note"
            data-testid="subthread-banner"
            data-subbar=""
            className="scroll-edge-t relative z-10 flex flex-wrap items-center gap-2 pr-[max(1rem,var(--safe-right))] pb-2 pl-[max(1rem,var(--safe-left))] text-xs md:px-4"
          >
            <Link
              to="/a/$agentId"
              params={{ agentId }}
              search={{ s: selected.origin.sessionId }}
              className="pressable inline-flex items-center gap-1.5 rounded-lg bg-hover px-2 py-1 font-medium text-foreground hover:bg-selected"
            >
              <ArrowLeft className="size-3.5" aria-hidden />
              <span className="max-w-52 truncate">Back to {parentTitle}</span>
            </Link>
            <span className="flex items-center gap-1.5 text-muted-foreground">
              <HarnessIcon
                harness={selected.harness || a.harness}
                iconUrl={harnessIconOf(selected.harness || a.harness)}
                className="size-3.5"
              />
              <span>
                {harnessNameOf(selected.harness || a.harness)} sub-thread
              </span>
              {(selected.cwd || selected.git?.branch) && (
                <>
                  <span aria-hidden>·</span>
                  <span>Shared worktree</span>
                </>
              )}
            </span>
          </div>
        )}
        {!isSubthread && selected?.origin && (
          <p
            role="note"
            className="mx-auto mt-1 flex max-w-3xl items-center gap-2 rounded-full border px-3 py-1 text-xs text-muted-foreground"
          >
            <Bot className="size-3.5" aria-hidden />
            Started by agent{' '}
            <strong className="font-medium text-foreground">
              {selected.origin.agentName}
            </strong>
            <Link
              to="/a/$agentId"
              params={{ agentId: selected.origin.agentId }}
              search={{ s: selected.origin.sessionId }}
              className="underline underline-offset-2 hover:text-foreground"
            >
              Open its thread
            </Link>
          </p>
        )}
        {!isSubthread && childSessions.length > 0 && (
          <div
            data-testid="subthreads-bar"
            data-subbar=""
            className="scroll-edge-t relative z-10 text-xs"
          >
            <div className="flex items-center gap-1 overflow-x-auto pr-[max(1rem,var(--safe-right))] pb-2 pl-[max(1rem,var(--safe-left))] [scrollbar-width:none] md:flex-wrap md:px-4">
              <span className="mr-1 shrink-0 text-2xs font-medium text-subtle-foreground">
                Sub-threads
              </span>
              {childSessions.map((sub) => {
                const h = sub.harness || a.harness;
                return (
                  <Link
                    key={sub.id}
                    to="/a/$agentId"
                    params={{ agentId }}
                    search={{ s: sub.id }}
                    title="Open beside this thread (⌘-click: open in the main view)"
                    {...threadLinkHandlers(
                      sub.id,
                      actions.onOpenThread,
                      actions.onOpenInMain,
                    )}
                    className="pressable group inline-flex h-6 max-w-60 shrink-0 items-center gap-1.5 rounded-lg bg-hover px-2 text-foreground hover:bg-selected"
                  >
                    <HarnessIcon
                      harness={h}
                      iconUrl={harnessIconOf(h)}
                      className="size-3 shrink-0"
                    />
                    {sub.running ? (
                      <Loader2
                        aria-label="running"
                        className="size-3 shrink-0 animate-spin text-info"
                      />
                    ) : (
                      <Check
                        className="size-3 shrink-0 text-success"
                        aria-hidden
                      />
                    )}
                    <span className="truncate">
                      {sub.title || 'Sub-thread'}
                    </span>
                    <ArrowUpRight
                      className="size-3 shrink-0 text-subtle-foreground group-hover:text-foreground"
                      aria-hidden
                    />
                  </Link>
                );
              })}
            </div>
          </div>
        )}

        {sessionId ? (
          <Suspense fallback={<Loading />}>
            <ChatView
              key={sessionId}
              sessionId={sessionId}
              agentId={agentId}
              session={selected}
              subthreads={childSessions}
              onOpenActivity={
                access.canUse ? () => onPanel('activity') : undefined
              }
              canUse={access.canUse}
              agentState={a.state}
              initialRunning={selected?.running}
              // Links in replies are relative to the thread's directory.
              onOpenFile={(path, line) =>
                actions.onOpenFile(resolveFileRef(path, selected?.cwd), line)
              }
              onOpenSubthread={actions.onOpenThread}
              onOpenSubthreadInMain={actions.onOpenInMain}
              composerMeta={
                <>
                  <HarnessMeta
                    agent={a}
                    session={selected}
                    canUse={access.canUse}
                  />
                  {selected && (
                    <SessionGitLine
                      agent={a}
                      session={selected}
                      canUse={access.canUse}
                    />
                  )}
                  {selected && (
                    <DiffPill
                      agent={a}
                      session={selected}
                      onOpenDiff={() => onPanel('diff')}
                    />
                  )}
                </>
              }
              notice={notice}
            />
          </Suspense>
        ) : (
          <DraftChat
            draftKey={agentDraftKey(a.id)}
            agentId={a.id}
            cwd={gitDraft.cwd || undefined}
            heading={
              <>
                Start a thread with{' '}
                <span className="text-muted-foreground">{a.name}</span>
              </>
            }
            sub={
              sessions.data && sessions.data.length > 0
                ? `${sessions.data.length} earlier ${sessions.data.length === 1 ? 'thread' : 'threads'} in the sidebar and the agent panel.`
                : 'Each thread is its own conversation with the agent; files persist across them.'
            }
            meta={
              <HarnessMeta
                agent={a}
                draftHarness={draftHarness}
                draft={draftModel}
                onDraft={pickDraftModel}
                multiModels={draftMultiModels}
                onMultiModels={setDraftMultiModels}
                permissionMode={draftPermissionMode}
                onPermissionMode={setDraftPermissionMode}
                canUse={access.canUse}
              />
            }
            notice={notice}
            readOnly={!access.canUse}
            disabled={
              a.state === 'unreachable' || resolvingProject || resolvingModel
            }
            placeholder={
              a.state === 'sleeping'
                ? 'Send a message to wake the agent…'
                : DEFAULT_COMPOSER_PLACEHOLDER
            }
            pending={start.isPending}
            pendingLabel={start.pendingLabel}
            error={start.error}
            backgroundSessions={backgroundSessions}
            onDismissBackground={() => setBackgroundSessions([])}
            onPermissionMode={setDraftPermissionMode}
            onSend={(text, images, opts) =>
              start.mutate(
                {
                  agentId,
                  text,
                  images,
                  model: draftModel,
                  harness: draftHarness || undefined,
                  models:
                    draftMultiModels.length > 1 ? draftMultiModels : undefined,
                  permissionMode: draftPermissionMode,
                  background: opts?.background,
                  ...gitStartArgs(gitDraft),
                },
                {
                  onSuccess: (res) => {
                    if (res.background) {
                      setBackgroundSessions(res.sessions);
                    }
                  },
                },
              )
            }
          >
            {access.canUse && (
              <DraftProjectPicker draft={gitDraft} onDraft={setGitDraft} />
            )}
          </DraftChat>
        )}
      </div>
      {panel && (
        <AgentPanel
          agent={a}
          access={access}
          tab={panelTabNeedsUse(panel) && !access.canUse ? 'overview' : panel}
          sessionId={sessionId}
          wide={wide}
          onTab={onPanel}
          onWide={(w) => {
            setWideState(w);
            writePref('panelWide', w ? '1' : '');
          }}
          onClose={() => onPanel(undefined)}
          actions={actions}
        />
      )}
      <PanelRail
        agent={a}
        session={selected}
        access={access}
        panel={panel}
        onPanel={onPanel}
      />
      {selected && (
        <ThreadShareDialog
          sessionId={selected.id}
          sessionTitle={selected.title}
          isOwner={access.isOwner}
          canPrompt={access.canUse}
          open={shareOpen}
          onOpenChange={setShareOpen}
        />
      )}
    </div>
  );
}
