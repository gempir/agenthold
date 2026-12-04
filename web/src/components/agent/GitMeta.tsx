import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  Check,
  Copy,
  FileDiff,
  FolderGit2,
  FolderKanban,
  GitBranch,
  RefreshCw,
  Settings,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  gitDiffQuery,
  projectsQuery,
  type Agent,
  type Session,
} from '@/api/queries';
import { readPref, writePref } from '@/components/layout/shell';
import { DiffStat } from '@/components/workspace/DiffPane';
import { cn } from '@/lib/utils';

/** Where a draft thread starts: a configured project, home, or an explicit
 * directory passed from the agent's Git tab. */
export interface GitDraft {
  /** Selected project id; empty when not bound to a project. */
  projectId: string;
  /** Work directly in the project's main checkouts instead of a new branch. */
  direct: boolean;
  /** Directory relative to home (from ?cwd=); empty for home. */
  cwd: string;
}

export const EMPTY_GIT_DRAFT: GitDraft = {
  projectId: '',
  direct: false,
  cwd: '',
};

const RECENT_PROJECTS = 'thread.recentProjects';

function readRecentProjects(): string[] {
  try {
    const stored: unknown = JSON.parse(readPref(RECENT_PROJECTS, '[]'));
    return Array.isArray(stored)
      ? stored.filter((id): id is string => typeof id === 'string')
      : [];
  } catch {
    return [];
  }
}

/** Remember the project a thread was started with; new threads default to it. */
export function rememberProject(projectId: string) {
  const next = [
    projectId,
    ...readRecentProjects().filter((id) => id && id !== projectId),
  ];
  writePref(RECENT_PROJECTS, JSON.stringify(next));
}

/** An explicit directory takes precedence over the last selected project. */
export function useGitDraft(
  initialCwd?: string,
): [GitDraft, (d: GitDraft) => void, boolean] {
  const [picked, setPicked] = useState<{ from?: string; draft: GitDraft }>();
  const [lastProject] = useState(() => readRecentProjects()[0] ?? '');
  const projects = useQuery({
    ...projectsQuery,
    enabled: !initialCwd && !!lastProject,
  });
  const projectId =
    !initialCwd && projects.data?.some((p) => p.id === lastProject)
      ? lastProject
      : '';
  const draft =
    picked && picked.from === initialCwd
      ? picked.draft
      : { ...EMPTY_GIT_DRAFT, projectId, cwd: initialCwd ?? '' };
  const resolving =
    !picked && !initialCwd && !!lastProject && projects.isPending;
  return [draft, (d) => setPicked({ from: initialCwd, draft: d }), resolving];
}

/** The startChat fields of a draft workspace choice. */
export function gitStartArgs(d: GitDraft) {
  if (d.projectId) {
    return {
      projectId: d.projectId,
      ...(d.direct && { direct: true }),
    };
  }
  return {
    ...(d.cwd && { cwd: d.cwd }),
  };
}

const basename = (p: string) => p.split('/').filter(Boolean).pop() ?? p;

/** The thread's repository directory, relative to home ('' when unknown). */
export const threadRepoDir = (session?: Session) =>
  session?.git?.repoPath ?? session?.cwd ?? '';

/**
 * The uncommitted changes of the thread's repository, while the machine runs
 * (the same query the diff pane and the details popover use, so it is
 * fetched once).
 */
export function useThreadDiff(agent: Agent, session?: Session) {
  return useQuery({
    ...gitDiffQuery(agent.id, threadRepoDir(session), 'uncommitted'),
    enabled: agent.state === 'running' && !!session?.git,
  });
}

/**
 * A live "+42 −8" of the thread's uncommitted changes in the composer's
 * toolbar; it opens the diff. Nothing while there is nothing to show.
 */
export function DiffPill({
  agent,
  session,
  onOpenDiff,
}: {
  agent: Agent;
  session: Session;
  onOpenDiff: () => void;
}) {
  const diff = useThreadDiff(agent, session);
  const d = diff.data;
  if (!d || d.files.length === 0) return null;
  const files = `${d.files.length} ${d.files.length === 1 ? 'file' : 'files'}`;
  return (
    <button
      type="button"
      data-testid="diff-pill"
      aria-label={`Uncommitted changes: ${files}, ${d.additions} added and ${d.deletions} removed lines. Open the diff`}
      title={`${files} changed: open the diff`}
      onClick={onOpenDiff}
      className="pressable flex h-7 shrink-0 items-center gap-1.5 rounded-full bg-hover px-2 text-2xs font-medium hover:bg-selected focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
    >
      <FileDiff className="size-3 text-muted-foreground" aria-hidden />
      <DiffStat additions={d.additions} deletions={d.deletions} />
    </button>
  );
}

/** "whnwq4j373" for "agenthold/whnwq4j373" in project agenthold. */
export const shortBranch = (branch: string, project?: string) =>
  project && branch.startsWith(`${project}/`)
    ? branch.slice(project.length + 1)
    : branch;

/**
 * The project and branch a started thread is on, as one quiet chip in the
 * composer's toolbar: `agenthold ⎇ whnwq4j373`. The project links to its
 * page, the branch can be copied, and outside projects re-detected. Nothing
 * when the thread is not known to be in a project or repository.
 */
export function SessionGitLine({
  agent,
  session,
  canUse,
}: {
  agent: Agent;
  session: Session;
  canUse: boolean;
}) {
  const qc = useQueryClient();
  const [copied, setCopied] = useState(false);
  const refresh = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/sessions/{sessionId}/git', {
          params: { path: { sessionId: session.id } },
          body: { refresh: true },
        }),
      ),
    onSuccess: () =>
      qc.invalidateQueries({ queryKey: ['agents', agent.id, 'sessions'] }),
  });
  const proj = session.project;
  const git = session.git;
  if (!proj && (!git || !(git.project || git.branch))) return null;

  const branch = proj ? (proj.branch ?? '') : (git?.branch ?? '');
  const projectName = proj?.name ?? git?.project ?? '';
  const copy = async () => {
    if (!branch) return;
    try {
      await navigator.clipboard.writeText(branch);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // No clipboard (an insecure context): nothing to show.
    }
  };
  const iconButton =
    'flex size-5 shrink-0 items-center justify-center rounded-full text-subtle-foreground hover:bg-selected hover:text-foreground disabled:opacity-50';
  return (
    <div
      data-testid="session-git"
      // On a phone the details popover holds it; the toolbar is for the model.
      className="hidden h-7 max-w-full min-w-0 shrink items-center gap-1 rounded-full bg-hover pr-1 pl-2 text-2xs text-muted-foreground sm:flex"
    >
      {proj ? (
        <Link
          to="/projects/$projectId"
          params={{ projectId: proj.id }}
          title={`Project ${proj.name}: open its page`}
          className="flex min-w-0 shrink items-center gap-1 font-medium hover:text-foreground"
        >
          <FolderKanban className="size-3 shrink-0" aria-hidden />
          <span className="max-w-32 truncate">{proj.name}</span>
        </Link>
      ) : (
        git?.project && (
          <span
            title={git.repoPath ? `~/${git.repoPath}` : git.project}
            className="flex min-w-0 shrink items-center gap-1 font-medium"
          >
            <FolderGit2 className="size-3 shrink-0" aria-hidden />
            <span className="max-w-32 truncate">{git.project}</span>
          </span>
        )
      )}
      {proj?.direct && !branch && (
        <span className="ml-1 truncate font-mono">main checkouts</span>
      )}
      {branch && (
        <span
          title={branch}
          className="ml-1 flex min-w-0 shrink items-center gap-0.5"
        >
          <GitBranch className="size-3 shrink-0" aria-hidden />
          <span className="min-w-0 truncate font-mono">
            {shortBranch(branch, projectName)}
          </span>
        </span>
      )}
      {branch && (
        <button
          type="button"
          aria-label={copied ? 'Branch name copied' : 'Copy branch name'}
          title={copied ? 'Copied' : `Copy branch name ${branch}`}
          onClick={() => void copy()}
          className={iconButton}
        >
          {copied ? (
            <Check className="size-3 text-success" />
          ) : (
            <Copy className="size-3" />
          )}
        </button>
      )}
      {canUse && !proj && (
        <button
          type="button"
          aria-label="Refresh git branch"
          title="Refresh git branch"
          disabled={refresh.isPending}
          onClick={() => refresh.mutate()}
          className={iconButton}
        >
          <RefreshCw
            className={cn('size-3', refresh.isPending && 'animate-spin')}
            aria-hidden
          />
        </button>
      )}
    </div>
  );
}

export function DraftProjectPicker({
  draft,
  onDraft,
}: {
  draft: GitDraft;
  onDraft: (d: GitDraft) => void;
}) {
  const projects = useQuery(projectsQuery);
  // Order is fixed while the picker is open; it only changes once a thread starts.
  const [recent] = useState(readRecentProjects);
  const ranks = new Map(recent.map((id, index) => [id, index]));
  const list = [...(projects.data ?? [])].sort(
    (a, b) =>
      (ranks.get(a.id) ?? recent.length) - (ranks.get(b.id) ?? recent.length) ||
      a.name.localeCompare(b.name),
  );

  const pickProject = (projectId: string) => {
    if (draft.cwd || draft.projectId !== projectId) {
      onDraft({ projectId, direct: false, cwd: '' });
    }
  };

  const option = (id: string, name: string) => {
    const selected = !draft.cwd && draft.projectId === id;
    return (
      <button
        key={id}
        type="button"
        aria-pressed={selected}
        title={name}
        onClick={() => pickProject(id)}
        className={cn(
          'pressable inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-xs font-medium focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
          selected
            ? 'bg-selected text-foreground'
            : 'text-muted-foreground hover:bg-hover hover:text-foreground',
        )}
      >
        {id ? (
          <FolderKanban className="size-3.5 shrink-0" aria-hidden />
        ) : (
          <FolderGit2 className="size-3.5 shrink-0" aria-hidden />
        )}
        <span className="max-w-52 truncate">{name}</span>
      </button>
    );
  };

  return (
    <div className="mb-2 min-w-0 space-y-1.5">
      <div className="flex min-w-0 items-center gap-2">
        <div
          role="group"
          aria-label="Project"
          className="flex min-w-0 flex-1 gap-0.5 overflow-x-auto py-0.5 [scrollbar-width:none]"
        >
          {option('', 'No project')}
          {list.map((p) => option(p.id, p.name))}
          {draft.cwd && (
            <span className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-selected px-2.5 text-xs font-medium">
              <FolderGit2 className="size-3.5 shrink-0" aria-hidden />
              <span title={`~/${draft.cwd}`}>{basename(draft.cwd)}</span>
            </span>
          )}
        </div>
        <Link
          to="/settings/projects"
          aria-label="Manage projects"
          title="Manage projects"
          className="pressable grid size-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          <Settings className="size-4" aria-hidden />
        </Link>
      </div>
      {draft.projectId && (
        <div
          role="radiogroup"
          aria-label="Workspace"
          className="inline-flex w-fit gap-0.5 rounded-lg border border-border bg-card p-0.5"
        >
          {(
            [
              [
                false,
                GitBranch,
                'New worktree',
                'Works on a branch of its own',
              ],
              [
                true,
                FolderGit2,
                'Main checkout',
                'Edits the main checkouts directly',
              ],
            ] as const
          ).map(([direct, Icon, label, hint]) => (
            <button
              key={label}
              type="button"
              role="radio"
              aria-checked={draft.direct === direct}
              title={hint}
              onClick={() => onDraft({ ...draft, direct })}
              className={cn(
                'inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
                draft.direct === direct
                  ? 'bg-selected text-foreground'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              <Icon className="size-3.5" aria-hidden />
              {label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
