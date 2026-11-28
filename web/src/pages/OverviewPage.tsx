import { useMemo, useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react';
import { meQuery, overviewQuery } from '@/api/queries';
import type { components } from '@/api/schema';
import {
  AgentStateBadge,
  AgentStateDot,
  stateLabel,
} from '@/components/AgentStateBadge';
import { ErrorText, Loading } from '@/components/Spinner';
import { UsersAdmin } from '@/components/UsersAdmin';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Badge } from '@/components/ui/badge';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { SectionHeader } from '@/components/ui/section-header';
import { Select } from '@/components/ui/select';
import {
  bytes,
  filterMachines,
  mib,
  noFilter,
  percent,
  sortMachines,
  usageReasonText,
  vcpus,
  type MachineFilter,
  type OverviewMachine,
  type OverviewNode,
  type SortDir,
  type SortKey,
} from '@/lib/overview';
import { relTime, useNow } from '@/lib/time';
import { shortVersion } from '@/lib/version';
import { cn } from '@/lib/utils';

/** Everything running on this agenthold: nodes and machines. Admins only. */
export function OverviewPage() {
  const me = useQuery(meQuery);
  return (
    <>
      <SettingsHeader
        title="Overview"
        description="Nodes, machines and users of this agenthold"
      />
      <div className="@container grid gap-8">
        {me.isPending ? (
          <Loading />
        ) : me.data?.admin ? (
          <>
            <OverviewContent />
            <UsersAdmin />
          </>
        ) : (
          <p className="text-sm text-muted-foreground">
            Only admins can see the overview.
          </p>
        )}
      </div>
    </>
  );
}

function OverviewContent() {
  const overview = useQuery(overviewQuery);
  const now = useNow(15_000);
  const data = overview.data;
  if (overview.isPending) return <Loading />;
  if (!data)
    return (
      <>
        <ErrorText error={overview.error} />
      </>
    );
  return (
    <>
      {overview.error && <ErrorText error={overview.error} />}
      <Tiles overview={data} />
      <NodesTable nodes={data.nodes} now={now} />
      <MachinesTable
        machines={data.machines}
        nodes={data.nodes}
        now={now}
        stale={!!overview.error}
      />
    </>
  );
}

type Overview = components['schemas']['AdminOverview'];

/* ------------------------------------------------------------------ tiles */

function Tile({
  label,
  children,
  bar,
  detail,
}: {
  label: string;
  children: ReactNode;
  bar?: ReactNode;
  detail?: ReactNode;
}) {
  return (
    <Card className="flex flex-col gap-2 p-4">
      <div className="text-xs font-medium text-muted-foreground">{label}</div>
      <div className="text-2xl leading-none font-semibold tracking-tight tabular-nums">
        {children}
      </div>
      {bar}
      {detail && (
        <div className="mt-auto text-xs text-subtle-foreground">{detail}</div>
      )}
    </Card>
  );
}

function Tiles({ overview }: { overview: Overview }) {
  const { nodes, totals } = overview;
  const online = nodes.filter((n) => n.online);
  const cpuCapacity = online.reduce((s, n) => s + (n.cpus ?? 0), 0);
  const memCapacity = online.reduce((s, n) => s + (n.memoryTotalBytes ?? 0), 0);
  const by = totals.byState;
  const running = by.running ?? 0;
  const sleeping = by.sleeping ?? 0;
  const failing = (by.error ?? 0) + (by.unreachable ?? 0);
  const memRunning = totals.running.memoryMb * 1024 ** 2;
  const offlineCount = nodes.length - online.length;
  return (
    <section
      aria-label="Totals"
      className="grid grid-cols-1 gap-3 @sm:grid-cols-2 @3xl:grid-cols-4"
    >
      <Tile
        label="Nodes online"
        detail={
          offlineCount > 0 ? (
            <span className="font-medium text-destructive">
              {offlineCount} {offlineCount === 1 ? 'node' : 'nodes'} offline
            </span>
          ) : (
            'All nodes reachable'
          )
        }
      >
        {online.length}
        <span className="text-base font-normal text-subtle-foreground">
          {' '}
          / {nodes.length}
        </span>
      </Tile>
      <Tile
        label="Machines"
        detail={
          <>
            <span>{running} running</span> · <span>{sleeping} asleep</span> ·{' '}
            <span className={cn(failing > 0 && 'font-medium text-destructive')}>
              {failing} failing
            </span>
          </>
        }
      >
        {totals.machines}
      </Tile>
      <Tile
        label="vCPUs running"
        bar={
          <Bar
            value={percent(totals.running.cpus, cpuCapacity)}
            label="vCPU allocation"
          />
        }
        detail={`${vcpus(totals.allocated.cpus)} configured in total`}
      >
        {vcpus(totals.running.cpus)}
        {cpuCapacity > 0 && (
          <span className="text-base font-normal text-subtle-foreground">
            {' '}
            / {cpuCapacity}
          </span>
        )}
      </Tile>
      <Tile
        label="Memory running"
        bar={
          <Bar
            value={percent(memRunning, memCapacity)}
            label="Memory allocation"
          />
        }
        detail={`${mib(totals.allocated.memoryMb)} configured in total`}
      >
        {mib(totals.running.memoryMb)}
        {memCapacity > 0 && (
          <span className="text-base font-normal text-subtle-foreground">
            {' '}
            / {bytes(memCapacity)}
          </span>
        )}
      </Tile>
    </section>
  );
}

/* ------------------------------------------------------------------- bars */

/** A thin meter. Past 80 % it turns amber, past 100 % red. Zero stays empty. */
function Bar({
  value,
  label,
  className,
}: {
  value: number | undefined;
  label: string;
  className?: string;
}) {
  if (value === undefined) return null;
  const fillWidth = value <= 0 ? 0 : Math.min(100, Math.max(value, 2));
  const rounded = Math.round(value);
  const clamped = Math.min(100, Math.max(0, rounded));
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={clamped}
      aria-valuetext={rounded > 100 ? `${rounded}%` : undefined}
      className={cn(
        'mt-1.5 h-1.5 w-full min-w-20 overflow-hidden rounded-full bg-muted',
        className,
      )}
    >
      {fillWidth > 0 && (
        <div
          className={cn(
            'h-full rounded-full transition-all',
            value > 100
              ? 'bg-destructive'
              : value > 80
                ? 'bg-warning'
                : 'bg-success',
          )}
          style={{ width: `${fillWidth}%` }}
        />
      )}
    </div>
  );
}

/* ------------------------------------------------------------------ tables */

const th =
  'px-3.5 py-2.5 text-left text-xs font-medium whitespace-nowrap text-muted-foreground';
const td = 'px-3.5 py-3 align-top';
const mth =
  'px-1.5 py-2.5 text-left text-xs font-medium whitespace-nowrap text-muted-foreground first:pl-3 last:pr-3';
const mtd = 'px-1.5 py-2.5 align-top first:pl-3 last:pr-3';

function NodesTable({ nodes, now }: { nodes: OverviewNode[]; now: number }) {
  return (
    <section aria-label="Nodes" className="grid gap-3">
      <SectionHeader
        title="Nodes"
        action={
          <span className="text-xs text-subtle-foreground tabular-nums">
            {nodes.length} {nodes.length === 1 ? 'node' : 'nodes'}
          </span>
        }
      />
      <Card className="overflow-x-auto">
        {nodes.length === 0 ? (
          <p className="p-4 text-sm text-muted-foreground">
            No nodes yet. Machines can only run once a node is connected.
          </p>
        ) : (
          <table className="w-full min-w-[46rem] border-collapse text-sm">
            <thead className="border-b border-divider bg-muted/40">
              <tr>
                <th className={th}>Node</th>
                <th className={th}>Version</th>
                <th className={th}>Machines</th>
                <th className={th}>vCPU</th>
                <th className={th}>Memory</th>
                <th className={th}>Disk</th>
                <th className={th}>Last seen</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-divider">
              {nodes.map((n) => (
                <NodeRow key={n.id} node={n} now={now} />
              ))}
            </tbody>
          </table>
        )}
      </Card>
    </section>
  );
}

function NodeRow({ node: n, now }: { node: OverviewNode; now: number }) {
  const memRunning = n.running.memoryMb * 1024 ** 2;
  const displayVersion = shortVersion(n.version) || '—';
  return (
    <tr className="transition-colors hover:bg-hover">
      <td className={cn(td, 'whitespace-nowrap')}>
        <div className="flex items-center gap-2">
          <span
            role="img"
            aria-label={n.online ? 'Online' : 'Offline'}
            className={cn(
              'size-2 shrink-0 rounded-full',
              n.online ? 'bg-success' : 'bg-destructive',
            )}
          />
          <span className="font-medium text-foreground">{n.name}</span>
          {n.local && <Badge variant="outline">built-in</Badge>}
        </div>
        {!n.online && (
          <div className="mt-1 pl-4 text-xs text-destructive">Offline</div>
        )}
      </td>
      <td
        className={cn(
          td,
          'font-mono text-xs whitespace-nowrap text-muted-foreground',
        )}
        title={n.version}
      >
        {displayVersion}
      </td>
      <td className={cn(td, 'whitespace-nowrap tabular-nums')}>
        <div>
          {n.running.machines} / {n.allocated.machines}
        </div>
        <div className="mt-0.5 text-2xs text-subtle-foreground">
          running / total
        </div>
      </td>
      <td className={cn(td, 'whitespace-nowrap tabular-nums')}>
        <div>
          {vcpus(n.running.cpus)}
          {n.cpus !== undefined && (
            <span className="text-muted-foreground"> / {n.cpus}</span>
          )}
        </div>
        {n.allocated.cpus !== n.running.cpus && (
          <div className="mt-0.5 text-2xs text-subtle-foreground">
            {vcpus(n.allocated.cpus)} configured
          </div>
        )}
        <Bar
          value={percent(n.running.cpus, n.cpus)}
          label={`${n.name} vCPU allocation`}
          className="max-w-32"
        />
      </td>
      <td className={cn(td, 'whitespace-nowrap tabular-nums')}>
        <div>
          {mib(n.running.memoryMb)}
          {n.memoryTotalBytes !== undefined && (
            <span className="text-muted-foreground">
              {' '}
              / {bytes(n.memoryTotalBytes)}
            </span>
          )}
        </div>
        {n.allocated.memoryMb !== n.running.memoryMb && (
          <div className="mt-0.5 text-2xs text-subtle-foreground">
            {mib(n.allocated.memoryMb)} configured
          </div>
        )}
        <Bar
          value={percent(memRunning, n.memoryTotalBytes)}
          label={`${n.name} memory allocation`}
          className="max-w-36"
        />
      </td>
      <td className={cn(td, 'whitespace-nowrap tabular-nums')}>
        <div>
          {n.diskAllocatedBytes !== undefined
            ? `${bytes(n.diskAllocatedBytes)} used`
            : '—'}
        </div>
        {n.freeDiskBytes !== undefined && (
          <div className="mt-0.5 text-2xs text-subtle-foreground">
            {bytes(n.freeDiskBytes)} free
          </div>
        )}
      </td>
      <td
        className={cn(
          td,
          'whitespace-nowrap text-xs text-muted-foreground tabular-nums',
        )}
        title={n.lastSeen ? new Date(n.lastSeen).toLocaleString() : undefined}
      >
        {n.online
          ? 'now'
          : n.lastSeen
            ? `${relTime(n.lastSeen, now)} ago`
            : '—'}
      </td>
    </tr>
  );
}

const COLUMNS: { key: SortKey; label: string }[] = [
  { key: 'name', label: 'Machine' },
  { key: 'kind', label: 'Kind' },
  { key: 'owner', label: 'Owner' },
  { key: 'node', label: 'Node' },
  { key: 'state', label: 'State' },
  { key: 'size', label: 'Size' },
  { key: 'cpu', label: 'CPU' },
  { key: 'memory', label: 'Memory' },
  { key: 'active', label: 'Last active' },
];

function MachinesTable({
  machines,
  nodes,
  now,
  stale,
}: {
  machines: OverviewMachine[];
  nodes: OverviewNode[];
  now: number;
  stale: boolean;
}) {
  const [filter, setFilter] = useState<MachineFilter>(noFilter);
  const [sort, setSort] = useState<{ key: SortKey; dir: SortDir }>({
    key: 'name',
    dir: 'asc',
  });
  const rows = useMemo(
    () => sortMachines(filterMachines(machines, filter), sort.key, sort.dir),
    [machines, filter, sort],
  );
  const states = useMemo(
    () => [...new Set(machines.map((m) => m.state))].sort(),
    [machines],
  );
  const set = (patch: Partial<MachineFilter>) =>
    setFilter((f) => ({ ...f, ...patch }));
  const toggle = (key: SortKey) =>
    setSort((s) =>
      s.key === key
        ? { key, dir: s.dir === 'asc' ? 'desc' : 'asc' }
        : {
            key,
            dir:
              key === 'cpu' || key === 'memory' || key === 'active'
                ? 'desc'
                : 'asc',
          },
    );

  return (
    <section aria-label="Machines" className="grid gap-3">
      <SectionHeader
        title="Machines"
        action={
          <span
            className="text-xs text-subtle-foreground tabular-nums"
            aria-live="polite"
          >
            {rows.length === machines.length
              ? `${machines.length} ${machines.length === 1 ? 'machine' : 'machines'}`
              : `${rows.length} of ${machines.length} machines`}
            {stale && ' · showing the last result'}
          </span>
        }
      />
      <div className="flex flex-wrap items-center gap-2">
        <Input
          type="search"
          aria-label="Filter by name or owner"
          placeholder="Filter by name or owner"
          value={filter.text}
          onChange={(e) => set({ text: e.target.value })}
          className="w-full @sm:w-56"
        />
        <Select
          aria-label="Node"
          value={filter.node}
          onChange={(e) => set({ node: e.target.value })}
        >
          <option value="">All nodes</option>
          {nodes.map((n) => (
            <option key={n.id} value={n.id}>
              {n.name}
            </option>
          ))}
        </Select>
        <Select
          aria-label="State"
          value={filter.state}
          onChange={(e) => set({ state: e.target.value })}
        >
          <option value="">All states</option>
          {states.map((s) => (
            <option key={s} value={s}>
              {stateLabel(s)}
            </option>
          ))}
        </Select>
        <Select
          aria-label="Kind"
          value={filter.kind}
          onChange={(e) => set({ kind: e.target.value })}
        >
          <option value="">Agents and apps</option>
          <option value="agent">Agents</option>
          <option value="app">Apps</option>
        </Select>
      </div>
      <Card className="overflow-x-auto">
        {machines.length === 0 ? (
          <p className="p-4 text-sm text-muted-foreground">No machines yet.</p>
        ) : rows.length === 0 ? (
          <p className="p-4 text-sm text-muted-foreground">
            No machines match the filter.
          </p>
        ) : (
          <table className="w-full min-w-[46rem] border-collapse text-xs">
            <thead className="border-b border-divider bg-muted/40">
              <tr>
                {COLUMNS.map((c) => (
                  <th
                    key={c.key}
                    scope="col"
                    className={mth}
                    aria-sort={
                      sort.key === c.key
                        ? sort.dir === 'asc'
                          ? 'ascending'
                          : 'descending'
                        : 'none'
                    }
                  >
                    <button
                      type="button"
                      onClick={() => toggle(c.key)}
                      className="inline-flex cursor-pointer items-center gap-1 transition-colors hover:text-foreground"
                    >
                      {c.label}
                      {sort.key !== c.key ? (
                        <ChevronsUpDown
                          className="size-3 opacity-50"
                          aria-hidden
                        />
                      ) : sort.dir === 'asc' ? (
                        <ArrowUp className="size-3" aria-hidden />
                      ) : (
                        <ArrowDown className="size-3" aria-hidden />
                      )}
                    </button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-divider">
              {rows.map((m) => (
                <MachineRow key={m.id} machine={m} now={now} />
              ))}
            </tbody>
          </table>
        )}
      </Card>
    </section>
  );
}

function MachineLink({ m }: { m: OverviewMachine }) {
  const cls = 'font-medium text-foreground hover:underline';
  return m.kind === 'app' ? (
    <Link to="/apps/$appId" params={{ appId: m.id }} className={cls}>
      {m.name}
    </Link>
  ) : (
    <Link to="/a/$agentId" params={{ agentId: m.id }} className={cls}>
      {m.name}
    </Link>
  );
}

function MachineRow({
  machine: m,
  now,
}: {
  machine: OverviewMachine;
  now: number;
}) {
  const u = m.usage;
  const reason = m.usageReason ? usageReasonText[m.usageReason] : undefined;
  const memPct = u?.memTotalBytes
    ? percent(u.memUsedBytes ?? 0, u.memTotalBytes)
    : undefined;
  const active = m.lastActivityAt ?? m.stateChangedAt;
  return (
    <tr className="transition-colors hover:bg-hover">
      <td className={mtd}>
        <div className="flex items-center gap-1.5 text-sm whitespace-nowrap">
          <AgentStateDot state={m.state} />
          <MachineLink m={m} />
          {m.isTemplate && <Badge variant="outline">template</Badge>}
        </div>
        {(m.harness || m.model) && (
          <div className="mt-0.5 max-w-36 truncate pl-4.5 text-2xs text-subtle-foreground">
            {[m.harness, m.model].filter(Boolean).join(' · ')}
          </div>
        )}
      </td>
      <td className={cn(mtd, 'whitespace-nowrap')}>
        <Badge variant={m.kind === 'app' ? 'outline' : 'secondary'}>
          {m.kind}
        </Badge>
      </td>
      <td className={mtd}>
        <div
          className="max-w-28 truncate text-sm whitespace-nowrap"
          title={m.owner.name || m.owner.email}
        >
          {m.owner.name || m.owner.email}
        </div>
        {m.owner.name && (
          <div
            className="mt-0.5 max-w-28 truncate text-2xs text-subtle-foreground"
            title={m.owner.email}
          >
            {m.owner.email}
          </div>
        )}
      </td>
      <td
        className={cn(
          mtd,
          'max-w-24 truncate whitespace-nowrap text-muted-foreground',
        )}
        title={m.nodeName ?? undefined}
      >
        {m.nodeName ?? '—'}
      </td>
      <td className={cn(mtd, 'whitespace-nowrap')}>
        <div className="flex items-center gap-1.5">
          <AgentStateBadge state={m.state} />
        </div>
        {m.state === 'error' && m.stateError && (
          <div className="mt-1 max-w-44 text-xs whitespace-normal break-words text-destructive">
            {m.stateError}
          </div>
        )}
      </td>
      <td className={cn(mtd, 'whitespace-nowrap tabular-nums')}>
        <div>
          {vcpus(m.cpus)} vCPU · {mib(m.memoryMb)}
        </div>
        <div className="mt-0.5 text-2xs text-subtle-foreground">
          {u?.homeTotalBytes !== undefined
            ? `disk ${bytes(u.homeUsedBytes ?? 0)} / ${bytes(u.homeTotalBytes)}`
            : 'disk —'}
        </div>
      </td>
      <td className={cn(mtd, 'whitespace-nowrap tabular-nums')}>
        {u?.cpuPercent !== undefined ? (
          <>
            {Math.round(u.cpuPercent)}%
            <Bar
              value={u.cpuPercent}
              label={`${m.name} CPU`}
              className="min-w-12 max-w-14"
            />
          </>
        ) : (
          <span className="text-subtle-foreground" title={reason}>
            —
          </span>
        )}
      </td>
      <td className={cn(mtd, 'whitespace-nowrap tabular-nums')}>
        {u?.memTotalBytes !== undefined ? (
          <>
            {bytes(u.memUsedBytes ?? 0)} / {bytes(u.memTotalBytes)}
            <Bar
              value={memPct}
              label={`${m.name} memory`}
              className="min-w-16 max-w-24"
            />
          </>
        ) : (
          <span className="text-xs text-subtle-foreground">
            {reason ?? '—'}
          </span>
        )}
      </td>
      <td
        className={cn(
          mtd,
          'whitespace-nowrap text-xs text-muted-foreground tabular-nums',
        )}
        title={new Date(active).toLocaleString()}
      >
        <div>{relTime(active, now)}</div>
        {!m.lastActivityAt && m.state === 'sleeping' && (
          <div className="mt-0.5 text-2xs text-subtle-foreground">
            asleep since
          </div>
        )}
      </td>
    </tr>
  );
}
