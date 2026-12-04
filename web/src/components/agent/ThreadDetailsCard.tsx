import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Bug,
  ChevronDown,
  ExternalLink,
  FolderGit2,
  GitBranch,
  Hammer,
  Loader2,
  Moon,
  Play,
  Radio,
  Settings2,
  SquareCheck,
  TestTube,
  type LucideIcon,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  exposuresQuery,
  gitDiffQuery,
  isTransient,
  projectScriptsQuery,
  servicesQuery,
  type Agent,
  type ProjectScript,
  type ProjectScriptRun,
  type Session,
} from '@/api/queries';
import { AgentAvatar } from '@/components/AgentAvatar';
import { stateLabel } from '@/components/AgentStateBadge';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import {
  hottest,
  loadOf,
  LoadBar,
  Sparkline,
  toneVar,
  useMachineUsage,
  type Reading,
} from '@/components/agent/UsageMeter';
import { DiffStat } from '@/components/workspace/DiffPane';
import { useAgentActions } from '@/hooks/useAgentActions';
import { cn } from '@/lib/utils';

const SCRIPT_ICON: Record<ProjectScript['icon'], LucideIcon> = {
  play: Play,
  test: TestTube,
  lint: SquareCheck,
  configure: Settings2,
  build: Hammer,
  debug: Bug,
};

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="grid gap-1.5 px-3.5 py-2.5">
      <h3 className="text-2xs font-medium text-subtle-foreground">{title}</h3>
      {children}
    </section>
  );
}

/**
 * The machine pill of the thread bar and the popover it opens: the agent's
 * machine at a glance (state and its fullest resource, amber and then red
 * under load), and in the popover the load history of CPU, memory and disk,
 * then the thread's environment: project and branch with what changed, the
 * project's scripts and what the agent serves.
 */
export function ThreadDetailsCard({
  agent,
  session,
  canUse,
  onOpenDiff,
  defaultOpen = false,
}: {
  agent: Agent;
  session?: Session;
  canUse: boolean;
  /** Opens the diff pane (the stats badge is a link to it). */
  onOpenDiff?: () => void;
  defaultOpen?: boolean;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const ref = useRef<HTMLDivElement>(null);
  const readings = useMachineUsage(agent.id, agent.state === 'running');
  useEffect(() => {
    if (!open) return;
    const down = (e: MouseEvent) => {
      if (!ref.current?.contains(e.target as Node)) setOpen(false);
    };
    const key = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', down);
    document.addEventListener('keydown', key);
    return () => {
      document.removeEventListener('mousedown', down);
      document.removeEventListener('keydown', key);
    };
  }, [open]);
  const top = hottest(readings);
  const summary = [
    `${agent.name}: ${stateLabel(agent.state)}`,
    ...readings.map((r) => r.detail),
  ].join(' · ');
  return (
    <div ref={ref} className="relative">
      <MachinePill
        agent={agent}
        top={top}
        cpu={readings.find((r) => r.key === 'cpu')}
        open={open}
        summary={summary}
        onClick={() => setOpen((o) => !o)}
      />
      {open && (
        <div
          role="dialog"
          aria-label="Thread details"
          className="material materialize absolute top-full right-0 z-40 mt-2 max-h-[calc(var(--vv-height,100dvh)-5rem)] w-[min(23rem,calc(100vw-1.5rem))] origin-top-right overflow-y-auto overscroll-contain rounded-2xl border border-border py-1 text-sm text-popover-foreground"
        >
          <ThreadDetails
            agent={agent}
            session={session}
            canUse={canUse}
            readings={readings}
            onOpenDiff={
              onOpenDiff &&
              (() => {
                setOpen(false);
                onOpenDiff();
              })
            }
          />
        </div>
      )}
    </div>
  );
}

/** The pill itself: a state dot, the most telling reading, a CPU trace. */
function MachinePill({
  agent,
  top,
  cpu,
  open,
  summary,
  onClick,
}: {
  agent: Agent;
  top?: Reading;
  cpu?: Reading;
  open: boolean;
  summary: string;
  onClick: () => void;
}) {
  const load = top ? loadOf(top.pct) : 'calm';
  const transient = isTransient(agent.state);
  const down = agent.state === 'error' || agent.state === 'unreachable';
  return (
    <button
      type="button"
      data-testid="machine-pill"
      data-load={load}
      aria-label="Machine and thread details"
      aria-expanded={open}
      aria-haspopup="dialog"
      title={summary}
      onClick={onClick}
      className={cn(
        'pressable flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-xs font-medium tabular-nums transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        open
          ? 'bg-selected text-foreground'
          : 'bg-hover text-muted-foreground hover:bg-selected hover:text-foreground',
        load === 'warn' && 'text-warning hover:text-warning',
        load === 'hot' && 'text-destructive hover:text-destructive',
      )}
    >
      {agent.state === 'sleeping' ? (
        <Moon className="size-3 shrink-0 text-subtle-foreground" aria-hidden />
      ) : transient ? (
        <Loader2
          className="size-3 shrink-0 animate-spin text-info"
          aria-hidden
        />
      ) : (
        <span
          aria-hidden
          className={cn(
            'size-2 shrink-0 rounded-full',
            down
              ? 'bg-destructive'
              : load === 'hot'
                ? 'bg-destructive'
                : load === 'warn'
                  ? 'bg-warning'
                  : 'bg-success',
            load !== 'calm' && 'motion-safe:animate-pulse',
          )}
        />
      )}
      {top ? (
        <>
          {cpu && top.key === 'cpu' && cpu.history.length >= 3 && (
            <MiniTrace values={cpu.history} />
          )}
          <span className="hidden text-2xs font-semibold tracking-wide text-subtle-foreground @2xl/topbar:inline">
            {top.short}
          </span>
          <span>{Math.round(top.pct)}%</span>
        </>
      ) : (
        <span className="hidden @md/topbar:inline">
          {stateLabel(agent.state)}
        </span>
      )}
      <ChevronDown
        className={cn(
          'hidden size-3 shrink-0 opacity-60 transition-transform duration-200 @2xl/topbar:block',
          open && 'rotate-180',
        )}
        aria-hidden
      />
    </button>
  );
}

/** The last minutes of CPU as tiny bars inside the pill. */
function MiniTrace({ values }: { values: number[] }) {
  const n = 12;
  const v = values.slice(-n);
  const W = 26;
  const H = 12;
  const bw = W / n;
  return (
    <svg
      width={W}
      height={H}
      className="hidden shrink-0 @3xl/topbar:block"
      aria-hidden
    >
      {v.map((x, i) => {
        const h = Math.max(1.5, (Math.min(100, x) / 100) * H);
        return (
          <rect
            key={i}
            x={(n - v.length + i) * bw}
            y={H - h}
            width={bw - 0.75}
            height={h}
            rx={0.75}
            fill={toneVar(x)}
            fillOpacity={i === v.length - 1 ? 1 : 0.55}
          />
        );
      })}
    </svg>
  );
}

/** One resource: name and value over its history (or its fill for disk). */
function ResourceRow({ r }: { r: Reading }) {
  return (
    <li
      data-testid={`usage-${r.key}`}
      title={r.detail}
      className="grid grid-cols-[3.25rem_1fr_auto] items-center gap-3"
    >
      <span className="text-xs text-muted-foreground">{r.label}</span>
      {r.key === 'disk' || r.history.length < 2 ? (
        <LoadBar pct={r.pct} />
      ) : (
        <Sparkline
          values={r.history}
          width={150}
          height={24}
          className="w-full"
        />
      )}
      <span
        className={cn(
          'min-w-[5.5rem] text-right text-xs font-medium tabular-nums',
          loadOf(r.pct) === 'warn' && 'text-warning',
          loadOf(r.pct) === 'hot' && 'text-destructive',
        )}
      >
        {r.key === 'cpu' ? (
          r.value
        ) : (
          <>
            {r.value}{' '}
            <span className="font-normal text-subtle-foreground">
              {Math.round(r.pct)}%
            </span>
          </>
        )}
      </span>
    </li>
  );
}

export function ThreadDetails({
  agent: a,
  session,
  canUse,
  readings = [],
  onOpenDiff,
}: {
  agent: Agent;
  session?: Session;
  canUse: boolean;
  /** The machine's load, shown under its name. */
  readings?: Reading[];
  onOpenDiff?: () => void;
}) {
  const { action, busy } = useAgentActions(a);
  const live = a.state === 'running';
  const dir = session?.git?.repoPath ?? session?.cwd ?? '';
  const git = session?.git;
  const diff = useQuery({
    ...gitDiffQuery(a.id, dir, 'uncommitted'),
    enabled: live && !!git,
  });
  const scripts = useQuery({
    ...projectScriptsQuery(a.id, session?.cwd ?? dir),
    enabled: live && !!(session?.cwd || dir),
  });
  const exposures = useQuery({ ...exposuresQuery(a.id), enabled: live });
  const services = useQuery({ ...servicesQuery(a.id), enabled: live });
  const runningServices = (services.data?.services ?? []).filter(
    (s) => s.status?.state === 'running',
  );
  const urls = exposures.data?.exposures ?? [];

  return (
    <div data-testid="thread-details">
      <Section title="Machine">
        <div className="flex items-center gap-2">
          <AgentAvatar name={a.name} state={a.state} className="size-5" />
          <span className="min-w-0 flex-1 truncate">
            <span className="font-medium">{a.name}</span>
            <span className="ml-1.5 text-xs text-muted-foreground">
              {stateLabel(a.state)}
              {a.nodeName && ` · ${a.nodeName}`}
              {` · ${a.cpus} CPU`}
            </span>
          </span>
          {canUse && (a.state === 'sleeping' || a.state === 'error') && (
            <Button
              size="sm"
              variant="outline"
              className="h-6 px-2 text-xs"
              disabled={busy}
              onClick={() => action.mutate('start')}
            >
              Wake
            </Button>
          )}
          {canUse && a.state === 'running' && (
            <Button
              size="sm"
              variant="outline"
              className="h-6 px-2 text-xs"
              disabled={busy}
              onClick={() => action.mutate('stop')}
            >
              Sleep
            </Button>
          )}
        </div>
        {readings.length > 0 && (
          <ul aria-label="Machine load" className="mt-1 grid gap-2">
            {readings.map((r) => (
              <ResourceRow key={r.key} r={r} />
            ))}
          </ul>
        )}
        <ErrorText error={action.error} />
      </Section>

      {(git || session?.project) && (
        <Section title="Project">
          <div className="flex min-w-0 items-center gap-2 text-xs">
            <FolderGit2
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden
            />
            <span className="truncate">
              {session?.project?.name || git?.project}
            </span>
            {(git?.branch || session?.project?.branch) && (
              <span className="flex min-w-0 items-center gap-1 font-mono text-muted-foreground">
                <GitBranch className="size-3 shrink-0" aria-hidden />
                <span className="truncate">
                  {git?.branch || session?.project?.branch}
                </span>
              </span>
            )}
            {diff.data && (
              <button
                type="button"
                aria-label="Open diff"
                title="Uncommitted changes: open the diff"
                disabled={!onOpenDiff}
                onClick={onOpenDiff}
                className="pressable ml-auto shrink-0 rounded-md bg-hover px-1.5 py-0.5 hover:bg-selected"
              >
                {diff.data.files.length === 0 ? (
                  <span className="text-muted-foreground">clean</span>
                ) : (
                  <DiffStat
                    additions={diff.data.additions}
                    deletions={diff.data.deletions}
                  />
                )}
              </button>
            )}
          </div>
        </Section>
      )}

      {live && scripts.data && scripts.data.scripts.length > 0 && (
        <Section title="Scripts">
          <Scripts
            agentId={a.id}
            path={scripts.data.path}
            scripts={scripts.data.scripts}
            canUse={canUse}
          />
        </Section>
      )}
      {scripts.data?.error && (
        <Section title="Scripts">
          <p className="text-xs text-destructive">{scripts.data.error}</p>
        </Section>
      )}

      {live && (urls.length > 0 || runningServices.length > 0) && (
        <Section title="Running">
          <ul className="grid gap-1 text-xs">
            {urls.map((x) => (
              <li key={x.id}>
                <a
                  href={x.url}
                  target="_blank"
                  rel="noreferrer"
                  className="flex items-center gap-2 rounded-md px-1 py-0.5 hover:bg-hover"
                >
                  <ExternalLink
                    className="size-3.5 shrink-0 text-muted-foreground"
                    aria-hidden
                  />
                  <span className="truncate">{x.name}</span>
                  <span className="ml-auto shrink-0 font-mono text-muted-foreground">
                    :{x.port}
                  </span>
                </a>
              </li>
            ))}
            {runningServices.map((s) => (
              <li
                key={s.name}
                className="flex items-center gap-2 px-1 py-0.5 text-muted-foreground"
              >
                <Radio className="size-3.5 shrink-0 text-success" aria-hidden />
                <span className="truncate text-foreground">{s.name}</span>
                <span className="ml-auto min-w-0 truncate font-mono">
                  {s.command}
                </span>
              </li>
            ))}
          </ul>
        </Section>
      )}

      {!live && (
        <p className="px-3.5 py-2.5 text-xs text-muted-foreground">
          Wake the agent to see its load, scripts, changes and servers.
        </p>
      )}
    </div>
  );
}

function Scripts({
  agentId,
  path,
  scripts,
  canUse,
}: {
  agentId: string;
  path: string;
  scripts: ProjectScript[];
  canUse: boolean;
}) {
  const qc = useQueryClient();
  const [last, setLast] = useState<ProjectScriptRun | null>(null);
  const run = useMutation({
    mutationFn: (name: string) =>
      unwrap(
        api.POST('/agents/{agentId}/scripts/run', {
          params: { path: { agentId } },
          body: { ...(path && { path }), name },
        }),
      ),
    onSuccess: async (r) => {
      setLast(r);
      if (r.script.previewUrl && r.script.autoOpenPreview)
        window.open(r.script.previewUrl, '_blank', 'noreferrer');
      await qc.invalidateQueries({ queryKey: ['agents', agentId, 'scripts'] });
      await qc.invalidateQueries({ queryKey: ['agents', agentId, 'services'] });
    },
  });
  return (
    <div className="grid gap-1.5">
      <ul className="grid gap-0.5">
        {scripts.map((s) => {
          const Icon = SCRIPT_ICON[s.icon] ?? Play;
          const running = s.status?.state === 'running';
          const pending = run.isPending && run.variables === s.id;
          return (
            <li key={s.id} className="flex items-center gap-2 text-xs">
              <Icon
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden
              />
              <span className="min-w-0 flex-1 truncate" title={s.command}>
                {s.name}
              </span>
              {running && (
                <span className="flex shrink-0 items-center gap-1 text-success">
                  <Radio className="size-3" aria-hidden />
                  running
                </span>
              )}
              {s.previewUrl && (
                <a
                  href={s.previewUrl}
                  target="_blank"
                  rel="noreferrer"
                  aria-label={`Open ${s.name} preview`}
                  title={s.previewUrl}
                  className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <ExternalLink className="size-3.5" aria-hidden />
                </a>
              )}
              {canUse && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-6 text-muted-foreground"
                  aria-label={`Run ${s.name}`}
                  title={`Run: ${s.command}`}
                  disabled={run.isPending}
                  onClick={() => run.mutate(s.id)}
                >
                  {pending ? (
                    <Loader2 className="size-3.5 animate-spin" />
                  ) : (
                    <Play className="size-3.5" />
                  )}
                </Button>
              )}
            </li>
          );
        })}
      </ul>
      <ErrorText error={run.error} />
      {last && (
        <div
          role="status"
          aria-label="Script result"
          className="grid gap-1 rounded-lg border bg-background p-2 text-xs"
        >
          <span className="flex items-center gap-2">
            <span className="font-medium">{last.script.name}</span>
            <span
              className={cn(
                'text-muted-foreground',
                last.exitCode !== undefined &&
                  last.exitCode !== 0 &&
                  'text-destructive',
              )}
            >
              {last.mode === 'service'
                ? `started as ${last.service ?? 'a service'}`
                : last.timedOut
                  ? 'timed out'
                  : `exited ${last.exitCode ?? 0}`}
            </span>
            {last.script.previewUrl && (
              <a
                href={last.script.previewUrl}
                target="_blank"
                rel="noreferrer"
                className="ml-auto underline underline-offset-2"
              >
                Open preview
              </a>
            )}
          </span>
          {last.output && (
            <pre className="max-h-40 overflow-auto font-mono text-2xs whitespace-pre-wrap text-muted-foreground">
              {last.output}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}
