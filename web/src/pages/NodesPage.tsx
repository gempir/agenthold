import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Trash2, X } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { meQuery, nodesQuery } from '@/api/queries';
import type { components } from '@/api/schema';
import { ErrorText, Loading } from '@/components/Spinner';
import { diskTone } from '@/components/agent/StorageTab';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Notice } from '@/components/ui/notice';
import { SectionHeader } from '@/components/ui/section-header';
import { bytes as formatBytes } from '@/lib/overview';
import { cn } from '@/lib/utils';

type NodeInfo = components['schemas']['NodeInfo'];
type NodeCacheStats = components['schemas']['NodeCacheStats'];
type JoinToken = components['schemas']['NodeJoinToken'];
type CacheEcosystem = 'go' | 'docker' | 'python' | 'js';

const CACHE_ECOSYSTEMS: {
  id: CacheEcosystem;
  label: string;
  hint: string;
}[] = [
  { id: 'go', label: 'Go', hint: 'Go modules, toolchains & build cache' },
  { id: 'docker', label: 'Docker', hint: 'OCI registry layers & manifests' },
  {
    id: 'python',
    label: 'Python',
    hint: 'PyPI wheels, pip, uv & Python runtimes',
  },
  { id: 'js', label: 'JS', hint: 'bun, npm, pnpm & Node.js downloads' },
];

function bytes(value: number | undefined) {
  if (value === undefined) return 'Not reported';
  return formatBytes(value);
}

/** Machines that run agents. Only admins manage them. */
export function NodesPage() {
  const me = useQuery(meQuery);
  if (me.isPending) return <Loading />;
  if (!me.data?.admin)
    return (
      <>
        <SettingsHeader title="Nodes" />
        <p className="text-sm text-muted-foreground">
          Only admins manage nodes.
        </p>
      </>
    );
  return <NodesAdmin />;
}

function NodesAdmin() {
  const qc = useQueryClient();
  const nodes = useQuery(nodesQuery);
  const [name, setName] = useState('');
  const [created, setCreated] = useState<JoinToken>();
  const [clearedMsg, setClearedMsg] = useState<string>();

  const create = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/nodes/join-tokens', {
          body: name.trim() ? { name: name.trim() } : {},
        }),
      ),
    onSuccess: (t) => {
      setCreated(t);
      setName('');
    },
  });
  const remove = useMutation({
    mutationFn: ({ id, force }: { id: string; force: boolean }) =>
      unwrap(
        api.DELETE('/nodes/{nodeId}', {
          params: { path: { nodeId: id }, query: force ? { force } : {} },
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: nodesQuery.queryKey }),
  });
  const clearCache = useMutation({
    mutationFn: ({
      id,
      ecosystem,
    }: {
      id: string;
      nodeName: string;
      ecosystem?: CacheEcosystem;
    }) =>
      unwrap(
        api.DELETE('/nodes/{nodeId}/cache', {
          params: {
            path: { nodeId: id },
            query: ecosystem ? { ecosystem } : {},
          },
        }),
      ),
    onSuccess: (res, vars) => {
      const scope = vars.ecosystem
        ? `${CACHE_ECOSYSTEMS.find((e) => e.id === vars.ecosystem)?.label ?? vars.ecosystem} cache`
        : 'shared cache';
      setClearedMsg(
        `Cleared ${formatBytes(res.freedBytes)} (${res.removedEntries} ${res.removedEntries === 1 ? 'entry' : 'entries'}) from ${vars.nodeName}'s ${scope}.`,
      );
      void qc.invalidateQueries({ queryKey: nodesQuery.queryKey });
    },
  });

  return (
    <>
      <SettingsHeader
        title="Nodes"
        description="Machines that run agent sandboxes. New agents go to the connected node with the most free memory and stay there."
      />
      <section className="mb-8 grid gap-3" aria-label="Add a node">
        <SectionHeader title="Add an edge node" />
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <label className="grid gap-1 text-sm">
            Name (optional)
            <Input
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="its hostname"
            />
          </label>
          <Button type="submit" disabled={create.isPending}>
            Create join token
          </Button>
        </form>
        {created && (
          <Notice tone="warning" role="status" className="block">
            <p>
              Run this as root on a Linux host with KVM, with the same agenthold
              version. The token works once, until{' '}
              {new Date(created.expiresAt).toLocaleString()}, and is not shown
              again:
            </p>
            <code className="mt-2 block break-all rounded-md border border-border bg-background p-2 font-mono text-xs">
              {created.command}
            </code>
            <Button
              className="mt-2"
              size="sm"
              variant="outline"
              onClick={() =>
                void navigator.clipboard?.writeText(created.command)
              }
            >
              Copy
            </Button>
          </Notice>
        )}
      </section>
      <ErrorText
        error={create.error ?? remove.error ?? clearCache.error ?? nodes.error}
      />
      {clearedMsg && (
        <Notice tone="info" role="status" className="mb-4 flex items-center">
          <span className="flex-1">{clearedMsg}</span>
          <Button
            size="sm"
            variant="ghost"
            aria-label="Dismiss cache notice"
            onClick={() => setClearedMsg(undefined)}
          >
            <X className="size-3.5" />
          </Button>
        </Notice>
      )}
      {nodes.isPending && <Loading />}
      {nodes.data?.length === 0 && (
        <p className="text-sm text-muted-foreground">
          No nodes yet. Agents can only run once a node is connected.
        </p>
      )}
      {nodes.data && nodes.data.length > 0 && (
        <ul aria-label="Nodes" className="grid gap-3">
          {nodes.data.map((n) => (
            <NodeItem
              key={n.id}
              node={n}
              busy={remove.isPending}
              clearing={
                clearCache.isPending && clearCache.variables?.id === n.id
              }
              onRemove={(force) => remove.mutate({ id: n.id, force })}
              onClearCache={(ecosystem) =>
                clearCache.mutate({ id: n.id, nodeName: n.name, ecosystem })
              }
            />
          ))}
        </ul>
      )}
    </>
  );
}

function NodeItem({
  node,
  busy,
  clearing,
  onRemove,
  onClearCache,
}: {
  node: NodeInfo;
  busy: boolean;
  clearing: boolean;
  onRemove: (force: boolean) => void;
  onClearCache: (ecosystem?: CacheEcosystem) => void;
}) {
  const reported =
    node.cpus !== undefined ||
    node.availableMemoryBytes !== undefined ||
    node.freeDiskBytes !== undefined;
  const forget = node.agents > 0 && !node.online;
  return (
    <li className="rounded-lg bg-card p-4 shadow-control">
      <div className="flex flex-wrap items-center gap-2">
        <strong className="font-medium text-foreground">{node.name}</strong>
        {node.arch && (
          <Badge variant="outline" className="font-mono">
            {node.arch}
          </Badge>
        )}
        <span className="font-mono text-xs text-subtle-foreground">
          {node.local ? 'built-in' : node.id}
        </span>
        <Badge
          variant="soft"
          tone={node.online ? 'success' : 'danger'}
          className={
            node.online
              ? 'border border-success/25'
              : 'border border-destructive/25'
          }
        >
          {node.online ? 'Online' : 'Offline'}
        </Badge>
        {!node.local && (
          <Button
            className="ml-auto"
            size="sm"
            variant="ghost"
            disabled={busy || (node.agents > 0 && node.online)}
            title={
              node.agents > 0 && node.online
                ? 'Delete or move its agents first'
                : undefined
            }
            onClick={() => {
              const question = forget
                ? `${node.name} is offline and hosts ${node.agents} agent(s). Forget the node and delete those agents? Their disks stay on that machine.`
                : `Remove ${node.name}? It can only come back with a new join token.`;
              if (confirm(question)) onRemove(forget);
            }}
          >
            {forget ? 'Forget node and its agents' : 'Remove'}
          </Button>
        )}
      </div>
      {!node.online && reported && (
        <p className="mt-2 text-xs text-muted-foreground">
          Showing the last reported capacity.
        </p>
      )}
      <dl className="mt-3 grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-sm">
        <dt className="text-muted-foreground">Agents</dt>
        <dd>{node.agents}</dd>
        <dt className="text-muted-foreground">CPUs</dt>
        <dd>{node.cpus ?? 'Not reported'}</dd>
        <dt className="text-muted-foreground">Available memory</dt>
        <dd>{bytes(node.availableMemoryBytes)}</dd>
        <dt className="text-muted-foreground">Free disk</dt>
        <dd>{bytes(node.freeDiskBytes)}</dd>
        <dt className="text-muted-foreground">Last seen</dt>
        <dd>
          {node.lastSeen
            ? new Date(node.lastSeen).toLocaleString()
            : 'Not reported'}
        </dd>
      </dl>
      {node.cache && (
        <NodeCacheSection
          nodeName={node.name}
          online={node.online}
          cache={node.cache}
          clearing={clearing}
          onClear={onClearCache}
        />
      )}
    </li>
  );
}

function NodeCacheSection({
  nodeName,
  online,
  cache,
  clearing,
  onClear,
}: {
  nodeName: string;
  online: boolean;
  cache: NodeCacheStats;
  clearing: boolean;
  onClear: (ecosystem?: CacheEcosystem) => void;
}) {
  if (!cache.enabled || cache.budgetBytes <= 0) {
    return (
      <div className="mt-4 border-t border-border/60 pt-3 text-xs text-muted-foreground">
        Shared cache is disabled on this node (
        <code>sandbox.cache.budget_gb: 0</code>).
      </div>
    );
  }
  const pct = Math.min(100, (cache.usedBytes / cache.budgetBytes) * 100);
  const totalLookups = cache.hits + cache.misses;
  const hitRate =
    totalLookups > 0 ? Math.round((cache.hits / totalLookups) * 100) : null;
  const populated = CACHE_ECOSYSTEMS.map((eco) => ({
    ...eco,
    stats: cache.byEcosystem?.[eco.id],
  })).filter((e) => e.stats && e.stats.entryCount > 0);

  return (
    <div className="mt-4 grid gap-2.5 border-t border-border/60 pt-3">
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
            <span className="font-medium text-foreground">Shared cache</span>
            <span className="tabular-nums text-muted-foreground">
              {formatBytes(cache.usedBytes)} of {formatBytes(cache.budgetBytes)}
            </span>
            <span className="text-xs text-subtle-foreground tabular-nums">
              {cache.entryCount} {cache.entryCount === 1 ? 'entry' : 'entries'}
              {hitRate !== null && ` · ${hitRate}% hit rate`}
            </span>
          </div>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={!online || clearing || cache.entryCount === 0}
          title={
            !online
              ? 'Node is offline'
              : cache.entryCount === 0
                ? 'Cache is already empty'
                : 'Clear all shared caches on this node'
          }
          onClick={() => {
            if (
              confirm(
                `Clear the shared cache on ${nodeName} (${formatBytes(cache.usedBytes)})? Agents will re-download or rebuild cached artifacts on next use.`,
              )
            ) {
              onClear();
            }
          }}
        >
          <Trash2 className="size-3.5" />
          Clear cache
        </Button>
      </div>
      <span
        role="meter"
        aria-label={`Shared cache used on ${nodeName}`}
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
          style={{ width: cache.usedBytes > 0 ? `${Math.max(2, pct)}%` : '0%' }}
        />
      </span>
      {populated.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {populated.map((eco) => (
            <span
              key={eco.id}
              title={eco.hint}
              className="inline-flex items-center gap-1.5 rounded-md bg-muted/60 px-2 py-0.5 text-xs text-muted-foreground tabular-nums"
            >
              <span className="font-medium text-foreground">{eco.label}</span>
              <span>{formatBytes(eco.stats!.usedBytes)}</span>
              {online && (
                <button
                  type="button"
                  disabled={clearing}
                  aria-label={`Clear ${eco.label} cache on ${nodeName}`}
                  title={`Clear ${eco.label} cache`}
                  className="-mr-0.5 rounded p-0.5 text-subtle-foreground transition-colors hover:bg-selected hover:text-foreground disabled:opacity-40"
                  onClick={() => {
                    if (
                      confirm(
                        `Clear ${eco.label} cache on ${nodeName} (${formatBytes(eco.stats!.usedBytes)})?`,
                      )
                    ) {
                      onClear(eco.id);
                    }
                  }}
                >
                  <X className="size-3" />
                </button>
              )}
            </span>
          ))}
        </div>
      ) : (
        <p className="text-xs text-subtle-foreground">
          Caches Go, Docker, Python (pip, uv), and JS (bun, npm, pnpm) artifacts
          shared across agents on this node.
        </p>
      )}
    </div>
  );
}
