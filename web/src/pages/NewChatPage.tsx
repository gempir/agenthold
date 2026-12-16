import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useNavigate, useSearch } from '@tanstack/react-router';
import { Bot, ChevronDown, Plus } from 'lucide-react';
import { meQuery, type PermissionMode, type Session } from '@/api/queries';
import { AgentAvatar } from '@/components/AgentAvatar';
import type { DraftModelTarget } from '@/components/ModelPicker';
import { ErrorText, Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Menu, MenuItem, MenuSeparator } from '@/components/ui/menu';
import { AgentNotice } from '@/components/agent/AgentNotice';
import {
  EMPTY_GIT_DRAFT,
  DraftProjectPicker,
  gitStartArgs,
  rememberProject,
  useGitDraft,
} from '@/components/agent/GitMeta';
import { HarnessMeta } from '@/components/agent/HarnessMeta';
import { agentDraftKey } from '@/lib/drafts';
import { can } from '@/lib/roles';
import { DEFAULT_COMPOSER_PLACEHOLDER } from '@/components/chat/Composer';
import { DraftChat } from '@/components/chat/DraftChat';
import { Crumb, TopBar } from '@/components/layout/TopBar';
import { useShell } from '@/components/layout/shell';
import { useChatIndex } from '@/hooks/useChatIndex';
import { useStartChat } from '@/hooks/useStartChat';
import { useDraftModel } from '@/hooks/useDraftModel';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';
import { accessOf } from '@/pages/AgentPage';

function greeting(name?: string) {
  const h = new Date().getHours();
  const part =
    h < 5 ? 'evening' : h < 12 ? 'morning' : h < 18 ? 'afternoon' : 'evening';
  const first = name?.split(/\s+/)[0];
  return `Good ${part}${first ? `, ${first}` : ''}`;
}

/** A blank conversation with an agent picker in the composer. */
export function NewChatPage() {
  const shell = useShell();
  const me = useQuery(meQuery);
  const index = useChatIndex();
  const start = useStartChat();
  const { agent: picked } = useSearch({ from: '/app/new' });
  const navigate = useNavigate();
  const [gitDraft, setGitDraft, resolvingProject] = useGitDraft();
  const [draftMultiModels, setDraftMultiModels] = useState<DraftModelTarget[]>(
    [],
  );
  const [draftPermissionMode, setDraftPermissionMode] =
    useState<PermissionMode>('full-access');
  const [backgroundSessions, setBackgroundSessions] = useState<Session[]>([]);
  useDocumentTitle('New chat');

  const mayCreate = can(me.data, 'agents.create');
  const candidates = index.agents.filter((x) => accessOf(x.agent).canUse);
  const chosen = candidates.find((x) => x.agent.id === picked) ?? candidates[0];
  const { draftHarness, draftModel, resolvingModel, pickDraftModel } =
    useDraftModel(chosen?.agent);

  let body;
  if (index.loading) body = <Loading />;
  else if (index.agents.length === 0)
    body = (
      <div className="flex flex-1 flex-col items-center justify-center gap-4 px-6 text-center">
        <span className="flex size-12 items-center justify-center rounded-2xl border bg-card">
          <Bot className="size-6 text-muted-foreground" aria-hidden />
        </span>
        <div>
          <h1 className="text-2xl font-medium tracking-tight">
            {greeting(me.data?.user.name)}
          </h1>
          <p className="mt-2 max-w-sm text-sm text-muted-foreground">
            {mayCreate
              ? 'Agents are persistent assistants, each with its own computer. Create one to start a thread.'
              : 'No agents are available yet. Ask an admin to share one, add you to a team, or grant agent creation.'}
          </p>
        </div>
        {mayCreate && (
          <Button onClick={shell.openNewAgent}>
            <Plus className="size-4" />
            Create an agent
          </Button>
        )}
        <ErrorText error={index.error} />
      </div>
    );
  else if (!chosen)
    body = (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        You can view these agents but not start threads with them.
      </div>
    );
  else
    body = (
      <DraftChat
        draftKey={agentDraftKey(chosen.agent.id)}
        agentId={chosen.agent.id}
        cwd={gitDraft.cwd || undefined}
        heading={greeting(me.data?.user.name)}
        sub="What should we work on?"
        notice={<AgentNotice agent={chosen.agent} canUse />}
        placeholder={DEFAULT_COMPOSER_PLACEHOLDER}
        disabled={resolvingProject || resolvingModel}
        pending={start.isPending}
        pendingLabel={start.pendingLabel}
        error={start.error}
        backgroundSessions={backgroundSessions}
        onDismissBackground={() => setBackgroundSessions([])}
        onPermissionMode={setDraftPermissionMode}
        onSend={(text, images, opts) => {
          if (!gitDraft.cwd) rememberProject(gitDraft.projectId);
          start.mutate(
            {
              agentId: chosen.agent.id,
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
          );
        }}
        meta={
          <>
            <Menu
              trigger={({ open, toggle }) => (
                <button
                  type="button"
                  aria-label="Agent"
                  aria-haspopup="menu"
                  aria-expanded={open}
                  onClick={toggle}
                  className="flex items-center gap-1.5 rounded-md px-1.5 py-1 text-foreground hover:bg-accent"
                >
                  <AgentAvatar
                    name={chosen.agent.name}
                    state={chosen.agent.state}
                    className="size-4"
                  />
                  <span className="max-w-40 truncate">{chosen.agent.name}</span>
                  <ChevronDown className="size-3.5 text-muted-foreground" />
                </button>
              )}
              className="bottom-full top-auto mb-1"
            >
              {(close) => (
                <>
                  {candidates.map(({ agent }) => (
                    <MenuItem
                      key={agent.id}
                      active={agent.id === chosen.agent.id}
                      onClick={() => {
                        void navigate({
                          to: '/new',
                          search: { agent: agent.id },
                          replace: true,
                        });
                        setDraftMultiModels([]);
                        if (gitDraft.cwd) setGitDraft(EMPTY_GIT_DRAFT);
                        close();
                      }}
                    >
                      <AgentAvatar
                        name={agent.name}
                        state={agent.state}
                        className="size-4"
                      />
                      <span className="min-w-0 flex-1 truncate">
                        {agent.name}
                      </span>
                      {(agent.team || agent.role === 'shared') && (
                        <span className="text-xs text-muted-foreground">
                          {agent.team?.name ?? agent.owner.name}
                        </span>
                      )}
                    </MenuItem>
                  ))}
                  {mayCreate && (
                    <>
                      <MenuSeparator />
                      <MenuItem
                        onClick={() => {
                          close();
                          shell.openNewAgent();
                        }}
                      >
                        <Plus className="size-4 text-muted-foreground" />
                        New agent
                      </MenuItem>
                    </>
                  )}
                </>
              )}
            </Menu>
            <HarnessMeta
              agent={chosen.agent}
              draftHarness={draftHarness}
              draft={draftModel}
              onDraft={pickDraftModel}
              multiModels={draftMultiModels}
              onMultiModels={setDraftMultiModels}
              permissionMode={draftPermissionMode}
              onPermissionMode={setDraftPermissionMode}
            />
          </>
        }
      >
        <DraftProjectPicker draft={gitDraft} onDraft={setGitDraft} />
      </DraftChat>
    );

  return (
    <>
      <TopBar>
        <Crumb current>New thread</Crumb>
      </TopBar>
      {body}
    </>
  );
}
