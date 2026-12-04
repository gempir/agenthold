import { useState } from 'react';
import {
  ArrowUpRight,
  ChevronRight,
  CircleCheck,
  CircleDashed,
  CircleX,
  FileDiff,
  FlaskConical,
  GitCommitHorizontal,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  GitPullRequestDraft,
} from 'lucide-react';
import { DiffView } from '@/components/chat/ToolCard';
import { baseName, dirName } from '@/lib/files';
import type {
  FileChange,
  PrState,
  PullRequestRef,
  TestTally,
  TurnOutcome,
} from '@/lib/transcript';
import { cn } from '@/lib/utils';

/* ---- Outcome card ---- */

const PR_LOOK: Record<
  PrState | 'unknown',
  { icon: typeof GitMerge; text: string; label?: string }
> = {
  merged: { icon: GitMerge, text: 'text-violet', label: 'Merged' },
  open: { icon: GitPullRequest, text: 'text-success', label: 'Open' },
  draft: {
    icon: GitPullRequestDraft,
    text: 'text-muted-foreground',
    label: 'Draft',
  },
  closed: {
    icon: GitPullRequestClosed,
    text: 'text-destructive',
    label: 'Closed',
  },
  unknown: { icon: GitPullRequest, text: 'text-muted-foreground' },
};

function PrRow({ pr }: { pr: PullRequestRef }) {
  const look = PR_LOOK[pr.state ?? 'unknown'];
  const Icon = look.icon;
  const name = `PR #${pr.number}`;
  return (
    <li className="flex min-w-0 items-center gap-2">
      <Icon className={cn('size-4 shrink-0', look.text)} aria-hidden />
      {pr.url ? (
        <a
          href={pr.url}
          target="_blank"
          rel="noreferrer"
          className="group inline-flex shrink-0 items-center gap-0.5 font-medium text-foreground hover:underline"
        >
          {name}
          <ArrowUpRight
            className="size-3.5 text-subtle-foreground group-hover:text-foreground"
            aria-hidden
          />
        </a>
      ) : (
        <span className="shrink-0 font-medium text-foreground">{name}</span>
      )}
      {pr.repo && (
        <span className="min-w-0 truncate text-xs text-subtle-foreground">
          {pr.repo}
        </span>
      )}
      {look.label && (
        <span
          className={cn(
            'ml-auto shrink-0 rounded-full px-2 py-px text-2xs font-medium',
            look.text,
            pr.state === 'merged'
              ? 'bg-violet-soft'
              : pr.state === 'open'
                ? 'bg-success-soft'
                : pr.state === 'closed'
                  ? 'bg-destructive-soft'
                  : 'bg-muted',
          )}
        >
          {look.label}
        </span>
      )}
    </li>
  );
}

function Tally({
  icon: Icon,
  label,
  tally,
  pending = 0,
}: {
  icon: typeof FlaskConical;
  label: string;
  tally: TestTally;
  pending?: number;
}) {
  const unit = tally.unit ? ` ${tally.unit}` : '';
  const bad = tally.failed > 0;
  return (
    <li className="flex min-w-0 items-center gap-2">
      <Icon
        className={cn(
          'size-4 shrink-0',
          bad ? 'text-destructive' : 'text-success',
        )}
        aria-hidden
      />
      <span className="text-muted-foreground">{label}</span>
      <span className="flex flex-wrap items-center gap-x-1.5 tabular-nums">
        <span className="text-foreground">
          {tally.passed}
          {unit} passed
        </span>
        {bad && (
          <span className="text-destructive">· {tally.failed} failed</span>
        )}
        {pending > 0 && (
          <span className="text-warning">· {pending} pending</span>
        )}
      </span>
    </li>
  );
}

/** What a turn produced, at its end: pull requests, commits, test and CI results. */
export function OutcomeCard({ outcome }: { outcome: TurnOutcome }) {
  const [allCommits, setAllCommits] = useState(false);
  const commits = allCommits ? outcome.commits : outcome.commits.slice(0, 3);
  const more = outcome.commits.length - commits.length;
  const checks = outcome.checks;
  return (
    <section
      aria-label="Turn outcome"
      data-testid="turn-outcome"
      className="materialize rounded-xl bg-card px-3.5 py-2.5 text-sm shadow-sheet"
    >
      <ul className="grid gap-2">
        {outcome.prs.map((pr) => (
          <PrRow key={pr.number} pr={pr} />
        ))}
        {outcome.commits.length > 0 && (
          <li className="grid min-w-0 gap-1">
            <span className="flex items-center gap-2">
              <GitCommitHorizontal
                className="size-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
              <span className="text-muted-foreground">
                {outcome.commits.length === 1
                  ? '1 commit'
                  : `${outcome.commits.length} commits`}
              </span>
            </span>
            <ul className="grid gap-0.5 pl-6">
              {commits.map((c, i) => (
                <li
                  key={c.sha ?? i}
                  className="flex min-w-0 items-baseline gap-2 text-xs"
                >
                  {c.sha && (
                    <code className="shrink-0 font-mono text-2xs text-subtle-foreground">
                      {c.sha.slice(0, 7)}
                    </code>
                  )}
                  <span className="min-w-0 truncate text-foreground">
                    {c.subject}
                  </span>
                </li>
              ))}
              {more > 0 && (
                <li>
                  <button
                    type="button"
                    onClick={() => setAllCommits(true)}
                    className="text-xs text-subtle-foreground hover:text-foreground"
                  >
                    {more} more
                  </button>
                </li>
              )}
            </ul>
          </li>
        )}
        {outcome.tests && (
          <Tally icon={FlaskConical} label="Tests" tally={outcome.tests} />
        )}
        {checks && (
          <Tally
            icon={
              checks.failed > 0
                ? CircleX
                : checks.pending > 0
                  ? CircleDashed
                  : CircleCheck
            }
            label="CI"
            tally={checks}
            pending={checks.pending}
          />
        )}
      </ul>
    </section>
  );
}

/** A label for the turn navigator: "PR #144 merged · 2 commits". */
export function outcomeLabel(o: TurnOutcome): string {
  const parts: string[] = [];
  for (const pr of o.prs)
    parts.push(`PR #${pr.number}${pr.state ? ` ${pr.state}` : ''}`);
  if (o.commits.length)
    parts.push(
      o.commits.length === 1 ? '1 commit' : `${o.commits.length} commits`,
    );
  if (o.tests)
    parts.push(
      o.tests.failed
        ? `${o.tests.failed} tests failed`
        : `${o.tests.passed} tests passed`,
    );
  if (o.checks) parts.push(o.checks.failed ? 'CI failing' : 'CI passed');
  return parts.join(' · ');
}

/* ---- Changed files ---- */

function Counts({ added, removed }: { added: number; removed: number }) {
  return (
    <span className="shrink-0 font-mono text-2xs tabular-nums">
      <span className="text-success">+{added}</span>{' '}
      <span className="text-destructive">−{removed}</span>
    </span>
  );
}

function FileRow({ change }: { change: FileChange }) {
  const [open, setOpen] = useState(false);
  const dir = dirName(change.path);
  return (
    <li className="min-w-0">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={change.path}
        className="group -ml-1.5 flex h-6 w-[calc(100%+0.375rem)] min-w-0 items-center gap-2 rounded-md px-1.5 text-left text-xs transition-colors hover:bg-hover"
      >
        <ChevronRight
          className={cn(
            'size-3 shrink-0 text-subtle-foreground opacity-60 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100',
            open && 'rotate-90',
          )}
          aria-hidden
        />
        <span className="min-w-0 truncate">
          <span className="text-foreground">{baseName(change.path)}</span>
          {dir && dir !== '.' && (
            <span className="ml-1.5 text-subtle-foreground">{dir}</span>
          )}
        </span>
        <span className="ml-auto pl-2">
          <Counts added={change.added} removed={change.removed} />
        </span>
      </button>
      {open && (
        <div className="materialize mt-1 mb-2 grid gap-1.5">
          {change.patches.map((p, i) => (
            <DiffView
              key={i}
              path={change.path}
              oldText={p.oldText}
              newText={p.newText}
            />
          ))}
        </div>
      )}
    </li>
  );
}

/** The files a turn changed, folded to one quiet line that opens to a list
 * with inline diffs. */
export function ChangesStrip({ changes }: { changes: FileChange[] }) {
  const [open, setOpen] = useState(false);
  const added = changes.reduce((n, c) => n + c.added, 0);
  const removed = changes.reduce((n, c) => n + c.removed, 0);
  const names = changes.slice(0, 2).map((c) => baseName(c.path));
  const rest = changes.length - names.length;
  return (
    <div data-testid="turn-changes" className="min-w-0 text-sm">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="group -ml-1.5 flex max-w-full min-w-0 items-center gap-1.5 rounded-lg px-1.5 py-0.5 text-left text-muted-foreground transition-colors hover:bg-hover hover:text-foreground"
      >
        <FileDiff className="size-3.5 shrink-0" aria-hidden />
        <span className="shrink-0">
          {changes.length === 1
            ? 'Changed 1 file'
            : `Changed ${changes.length} files`}
        </span>
        <span className="min-w-0 truncate font-mono text-2xs text-subtle-foreground">
          {names.join(', ')}
          {rest > 0 && ` +${rest}`}
        </span>
        <Counts added={added} removed={removed} />
        <ChevronRight
          className={cn(
            'size-3.5 shrink-0 opacity-60 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100',
            open && 'rotate-90',
          )}
          aria-hidden
        />
      </button>
      {open && (
        <ul
          aria-label="Changed files"
          className="relative mt-1 ml-1.5 grid min-w-0 gap-px pl-3 before:absolute before:inset-y-1 before:left-0 before:w-px before:bg-border"
        >
          {changes.map((c) => (
            <FileRow key={c.path} change={c} />
          ))}
        </ul>
      )}
    </div>
  );
}
