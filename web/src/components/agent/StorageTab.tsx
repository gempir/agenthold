import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { RotateCw } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentStorageQuery,
  type AgentDiskUsage,
  type StorageWorkspace,
} from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { bytes } from '@/lib/overview';
import { cn } from '@/lib/utils';

/** Bar colour by fill: calm, then warning, then danger. */
export const diskTone = (pct: number) =>
  pct >= 90 ? 'bg-destructive' : pct >= 75 ? 'bg-warning' : 'bg-primary';

/** The fuller of an agent's two disks, in percent. */
export function diskPercent(d: AgentDiskUsage): number {
  const f = (used: number, total: number) => (total > 0 ? used / total : 0);
  return (
    Math.max(
      f(d.homeUsedBytes, d.homeTotalBytes),
      f(d.rootUsedBytes, d.rootTotalBytes),
    ) * 100
  );
}

function DiskBar({
  label,
  hint,
  used,
  total,
}: {
  label: string;
  hint: string;
  used: number;
  total: number;
}) {
  if (total <= 0) return null;
  const pct = Math.min(100, (used / total) * 100);
  return (
    <div className="grid min-w-0 gap-1.5">
      <div className="flex min-w-0 items-baseline gap-2 text-sm">
        <span className="font-medium">{label}</span>
        <span className="min-w-0 truncate text-xs text-subtle-foreground">
          {hint}
        </span>
        <span className="ml-auto shrink-0 whitespace-nowrap tabular-nums text-muted-foreground">
          {bytes(used)} of {bytes(total)}
        </span>
      </div>
      <span
        role="meter"
        aria-label={`${label} used`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(pct)}
        className="block h-1.5 overflow-hidden rounded-full bg-selected"
      >
        <span
          className={cn(
            'block h-full rounded-full transition-[width] duration-500 ease-(--ease-spring)',
            diskTone(pct),
          )}
          style={{ width: `${Math.max(2, pct)}%` }}
        />
      </span>
    </div>
  );
}

const kindLabel: Record<StorageWorkspace['kind'], string> = {
  thread: 'thread workspace',
  subthread: 'sub-thread worktree',
  worktree: 'worktree',
};

/**
 * What takes space in an agent's machine: its disks, thread workspaces (git
 * worktrees) and caches, with ways to free it.
 */
export function StorageTab({
  agentId,
  canWrite,
}: {
  agentId: string;
  canWrite: boolean;
}) {
  const qc = useQueryClient();
  const q = useQuery(agentStorageQuery(agentId));
  const refresh = () =>
    qc.invalidateQueries({ queryKey: agentStorageQuery(agentId).queryKey });
  const remove = useMutation({
    mutationFn: (v: { path: string; force?: boolean }) =>
      unwrap(
        api.POST('/agents/{agentId}/storage/workspaces/remove', {
          params: { path: { agentId } },
          body: v,
        }),
      ),
    onSettled: refresh,
  });
  const cleanup = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/storage/workspaces/cleanup', {
          params: { path: { agentId } },
        }),
      ),
    onSettled: refresh,
  });
  const clear = useMutation({
    mutationFn: (ids: string[]) =>
      unwrap(
        api.POST('/agents/{agentId}/storage/caches/clear', {
          params: { path: { agentId } },
          body: { ids },
        }),
      ),
    onSettled: refresh,
  });

  if (q.isPending) return <Loading />;
  if (q.error) return <ErrorText error={q.error} />;
  const s = q.data;
  const removable = s.workspaces.filter((w) => w.removable);
  const removableBytes = removable.reduce((n, w) => n + (w.sizeBytes ?? 0), 0);
  const cacheBytes = s.caches.reduce((n, c) => n + c.sizeBytes, 0);
  const busy = remove.isPending || cleanup.isPending || clear.isPending;

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] gap-8">
      <section
        className="grid grid-cols-[minmax(0,1fr)] gap-3"
        aria-label="Disks"
      >
        <div className="flex items-center gap-2">
          <h3 className="text-sm font-semibold">Disks</h3>
          <span className="flex-1" />
          <Button
            variant="ghost"
            size="sm"
            className="text-muted-foreground"
            disabled={q.isFetching}
            onClick={() => void refresh()}
          >
            <RotateCw
              className={cn('size-3.5', q.isFetching && 'animate-spin')}
            />
            Measure again
          </Button>
        </div>
        {s.disks ? (
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 rounded-lg bg-card p-4 shadow-control">
            <DiskBar
              label="Home"
              hint="/home/agent: projects, caches, harness data; kept on reset"
              used={s.disks.homeUsedBytes}
              total={s.disks.homeTotalBytes}
            />
            <DiskBar
              label="System"
              hint="/ with installed packages and Docker; reset by Reset system"
              used={s.disks.rootUsedBytes}
              total={s.disks.rootTotalBytes}
            />
            {!s.running && (
              <p className="text-xs text-subtle-foreground">
                Last measured {new Date(s.disks.sampledAt).toLocaleString()}.
              </p>
            )}
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">
            Not measured yet: the machine reports its disks while it runs.
          </p>
        )}
        {s.nodeBytes != null && (
          <p className="text-xs text-subtle-foreground">
            Its disk files take {bytes(s.nodeBytes)} on its node. They grow as
            the machine writes and do not shrink when it deletes.
          </p>
        )}
      </section>

      {!s.running ? (
        <p className="text-sm text-muted-foreground">
          Start the machine to see what takes the space and to free it.
        </p>
      ) : (
        <>
          {s.error && (
            <p role="alert" className="text-sm text-destructive">
              {s.error}
            </p>
          )}
          <section
            className="grid grid-cols-[minmax(0,1fr)] gap-3"
            aria-label="Workspaces"
          >
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">Workspaces</h3>
              <span className="flex-1" />
              {canWrite && removable.length > 0 && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => cleanup.mutate()}
                >
                  Remove {removable.length} finished
                  {removableBytes > 0 && ` · ${bytes(removableBytes)}`}
                </Button>
              )}
            </div>
            <p className="text-xs text-subtle-foreground">
              Each project thread works in git worktrees of its own. When a
              thread has been settled for half an hour and all of its work is
              merged or pushed, its workspace is removed automatically. Anything
              else stays until you remove it.
            </p>
            <ErrorText error={remove.error ?? cleanup.error} />
            {s.workspaces.length === 0 ? (
              <p className="text-sm text-muted-foreground">No workspaces.</p>
            ) : (
              <ul
                aria-label="Workspaces"
                className="grid grid-cols-[minmax(0,1fr)] divide-y divide-border/60 rounded-lg bg-card shadow-control"
              >
                {s.workspaces.map((w) => (
                  <WorkspaceRow
                    key={w.path}
                    agentId={agentId}
                    w={w}
                    canWrite={canWrite}
                    busy={busy}
                    onRemove={(force) => remove.mutate({ path: w.path, force })}
                  />
                ))}
              </ul>
            )}
          </section>

          <section
            className="grid grid-cols-[minmax(0,1fr)] gap-3"
            aria-label="Caches"
          >
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">Caches</h3>
              <span className="flex-1" />
              {canWrite && s.caches.length > 1 && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => clear.mutate(s.caches.map((c) => c.id))}
                >
                  Clear all · {bytes(cacheBytes)}
                </Button>
              )}
            </div>
            <p className="text-xs text-subtle-foreground">
              Downloads and build output that tools make again when needed:
              clearing one frees its space and costs a slower next build.
            </p>
            <ErrorText error={clear.error} />
            {s.caches.length === 0 ? (
              <p className="text-sm text-muted-foreground">No caches.</p>
            ) : (
              <ul
                aria-label="Caches"
                className="grid grid-cols-[minmax(0,1fr)] divide-y divide-border/60 rounded-lg bg-card shadow-control"
              >
                {s.caches.map((c) => (
                  <li key={c.id} className="flex items-center gap-3 px-3 py-2">
                    <span className="grid min-w-0 flex-1">
                      <span className="text-sm font-medium">{c.name}</span>
                      <span className="truncate font-mono text-2xs text-subtle-foreground">
                        ~/{c.path}
                      </span>
                    </span>
                    <span className="text-sm tabular-nums text-muted-foreground">
                      {bytes(c.sizeBytes)}
                    </span>
                    {canWrite && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        aria-label={`Clear ${c.name}`}
                        onClick={() => clear.mutate([c.id])}
                      >
                        Clear
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </section>
        </>
      )}
    </div>
  );
}

function WorkspaceRow({
  agentId,
  w,
  canWrite,
  busy,
  onRemove,
}: {
  agentId: string;
  w: StorageWorkspace;
  canWrite: boolean;
  busy: boolean;
  onRemove: (force: boolean) => void;
}) {
  return (
    <li className="grid min-w-0 gap-1.5 px-3 py-2.5">
      <div className="flex min-w-0 items-center gap-2">
        <span className="min-w-0 flex-1 truncate font-mono text-xs">
          ~/{w.path}
        </span>
        {w.sizeBytes != null && (
          <span className="text-sm tabular-nums text-muted-foreground">
            {bytes(w.sizeBytes)}
          </span>
        )}
        {canWrite && !w.inUse && (
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            className={cn(!w.removable && 'text-destructive')}
            aria-label={`${w.removable ? 'Remove' : 'Discard'} ${w.path}`}
            onClick={() => {
              if (
                w.removable ||
                confirm(
                  `Discard ~/${w.path}? This loses: ${w.problems.join('; ')}.`,
                )
              )
                onRemove(!w.removable);
            }}
          >
            {w.removable ? 'Remove' : 'Discard'}
          </Button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
        <Badge variant="outline">{kindLabel[w.kind]}</Badge>
        {w.projectName && <span>{w.projectName}</span>}
        {w.branch && <span className="font-mono">{w.branch}</span>}
        {w.threads.map((t) => (
          <Link
            key={t.id}
            to="/a/$agentId"
            params={{ agentId }}
            search={{ s: t.id }}
            className="truncate underline-offset-2 hover:text-foreground hover:underline"
          >
            {t.title || 'Untitled thread'}
            {t.settled ? ' (settled)' : ''}
          </Link>
        ))}
        {w.threads.length === 0 && w.kind !== 'worktree' && (
          <span>thread deleted</span>
        )}
      </div>
      <p
        className={cn(
          'text-xs',
          w.inUse
            ? 'text-subtle-foreground'
            : w.removable
              ? 'text-success'
              : 'text-warning',
        )}
      >
        {w.inUse
          ? `In use: ${w.inUse}.`
          : w.removable
            ? 'Its work is merged or pushed: safe to remove.'
            : `Holds work: ${w.problems.join('; ')}.`}
      </p>
    </li>
  );
}
