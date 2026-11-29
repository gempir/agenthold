import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  Check,
  Copy,
  FolderGit2,
  FolderKanban,
  GitBranch,
  RefreshCw,
  Settings,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { projectsQuery, type Agent, type Session } from '@/api/queries';
import { readPref, writePref } from '@/components/layout/shell';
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

/**
 * The project and branch a started thread is on, as a quiet line under its
 * composer: the branch can be copied, and re-detected with refresh. Nothing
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
  return (
    <div
      data-testid="session-git"
      className="flex min-w-0 items-center gap-1 px-3 text-xs text-muted-foreground/80"
    >
      {proj ? (
        <Link
          to="/projects/$projectId"
          params={{ projectId: proj.id }}
          className="flex min-w-0 shrink items-center gap-1 hover:text-foreground"
        >
          <FolderKanban className="size-3 shrink-0" aria-hidden />
          <span className="truncate">{proj.name}</span>
        </Link>
      ) : (
        git?.project && (
          <span
            title={git.repoPath ? `~/${git.repoPath}` : git.project}
            className="flex min-w-0 shrink items-center gap-1"
          >
            <FolderGit2 className="size-3 shrink-0" aria-hidden />
            <span className="truncate">{git.project}</span>
          </span>
        )
      )}
      {proj?.direct && !branch && (
        <span className="ml-1.5 truncate font-mono text-2xs">
          main checkouts
        </span>
      )}
      {branch && (
        <>
          <GitBranch className="ml-1.5 size-3 shrink-0" aria-hidden />
          <span title={branch} className="min-w-0 truncate font-mono text-2xs">
            {branch}
          </span>
          <button
            type="button"
            aria-label={copied ? 'Branch name copied' : 'Copy branch name'}
            title={copied ? 'Copied' : 'Copy branch name'}
            onClick={() => void copy()}
            className="flex size-5 shrink-0 items-center justify-center rounded hover:bg-accent hover:text-foreground"
          >
            {copied ? (
              <Check className="size-3 text-success" />
            ) : (
              <Copy className="size-3" />
            )}
          </button>
        </>
      )}
      {canUse && !proj && (
        <button
          type="button"
          aria-label="Refresh git branch"
          title="Refresh git branch"
          disabled={refresh.isPending}
          onClick={() => refresh.mutate()}
          className="flex size-5 shrink-0 items-center justify-center rounded hover:bg-accent hover:text-foreground disabled:opacity-50"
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
          'inline-flex min-h-11 shrink-0 items-center gap-2 rounded-xl border px-4 text-sm font-medium transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
          selected
            ? 'border-primary/50 bg-primary/10 text-foreground'
            : 'border-border bg-card text-muted-foreground hover:bg-accent hover:text-foreground',
        )}
      >
        {id ? (
          <FolderKanban className="size-4 shrink-0" aria-hidden />
        ) : (
          <FolderGit2 className="size-4 shrink-0" aria-hidden />
        )}
        <span className="max-w-52 truncate">{name}</span>
      </button>
    );
  };

  return (
    <div className="mb-3 min-w-0 space-y-2">
      <div className="flex min-w-0 items-center gap-2">
        <div
          role="group"
          aria-label="Project"
          className="-ml-1 flex min-w-0 flex-1 gap-2 overflow-x-auto p-1"
        >
          {option('', 'No project')}
          {list.map((p) => option(p.id, p.name))}
          {draft.cwd && (
            <span className="inline-flex min-h-11 shrink-0 items-center gap-2 rounded-xl border border-primary/50 bg-primary/10 px-4 text-sm font-medium">
              <FolderGit2 className="size-4 shrink-0" aria-hidden />
              <span title={`~/${draft.cwd}`}>{basename(draft.cwd)}</span>
            </span>
          )}
        </div>
        <Link
          to="/settings/projects"
          aria-label="Manage projects"
          title="Manage projects"
          className="grid size-9 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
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
