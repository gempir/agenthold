import { type ReactNode, useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { agentUsageQuery } from '@/api/queries';
import { bytes } from '@/lib/overview';

const POINTS = 24;
const W = 52;
const H = 10;

/** Bar colour by load: calm, then warning, then danger. */
const tone = (pct: number) =>
  pct >= 90
    ? 'var(--color-destructive)'
    : pct >= 70
      ? 'var(--color-warning)'
      : 'var(--color-muted-foreground)';

/**
 * A tiny CPU history sparkline and memory and disk bars for the thread bar: how full the
 * agent's machine is right now. Renders nothing unless the machine is running
 * and reports usage.
 */
export function UsageMeter({
  agentId,
  running,
}: {
  agentId: string;
  running: boolean;
}) {
  const q = useQuery({ ...agentUsageQuery(agentId), enabled: running });
  const [hist, setHist] = useState<number[]>([]);
  const last = useRef('');
  const u = running ? q.data?.usage : undefined;
  const cpu = u?.cpuPercent;
  const at = u?.sampledAt ?? '';
  useEffect(() => {
    if (cpu === undefined || at === last.current) return;
    last.current = at;
    setHist((h) => [...h, cpu].slice(-POINTS));
  }, [cpu, at]);
  if (!u) return null;
  const pct = (used?: number, total?: number) =>
    total && used !== undefined ? (used / total) * 100 : undefined;
  const mem = pct(u.memUsedBytes, u.memTotalBytes);
  const homePct = pct(u.homeUsedBytes, u.homeTotalBytes);
  const rootPct = pct(u.rootUsedBytes, u.rootTotalBytes);
  const disk =
    homePct === undefined && rootPct === undefined
      ? undefined
      : Math.max(homePct ?? 0, rootPct ?? 0);
  const bw = W / POINTS;
  const title = [
    cpu !== undefined ? `CPU ${Math.round(cpu)}%` : null,
    mem !== undefined
      ? `Memory ${bytes(u.memUsedBytes!)} of ${bytes(u.memTotalBytes!)} (${Math.round(mem)}%)`
      : null,
    homePct !== undefined && u.homeUsedBytes !== undefined && u.homeTotalBytes
      ? `Home disk ${bytes(u.homeUsedBytes)} of ${bytes(u.homeTotalBytes)} (${Math.round(homePct)}%)`
      : null,
    rootPct !== undefined && u.rootUsedBytes !== undefined && u.rootTotalBytes
      ? `System disk ${bytes(u.rootUsedBytes)} of ${bytes(u.rootTotalBytes)} (${Math.round(rootPct)}%)`
      : null,
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <div
      data-testid="usage-meter"
      title={title}
      aria-label={title}
      role="img"
      className="mr-1 hidden shrink-0 items-center gap-2.5 @3xl/topbar:flex"
    >
      {cpu !== undefined && (
        <Metric label="CPU" value={`${Math.round(cpu)}%`}>
          <svg width={W} height={H} className="block overflow-visible">
            <line
              x1={0}
              x2={W}
              y1={H - 0.5}
              y2={H - 0.5}
              stroke="var(--color-border)"
            />
            {hist.map((v, i) => {
              const h = Math.max(1, (v / 100) * H);
              return (
                <rect
                  key={i}
                  x={(POINTS - hist.length + i) * bw}
                  y={H - h}
                  width={Math.max(1, bw - 0.5)}
                  height={h}
                  rx={0.5}
                  fill={tone(v)}
                />
              );
            })}
          </svg>
        </Metric>
      )}
      {mem !== undefined && (
        <Metric
          label="MEM"
          value={gbOf(u.memUsedBytes!, u.memTotalBytes!)}
          testId="usage-mem"
        >
          <Bar pct={mem} />
        </Metric>
      )}
      {disk !== undefined && (
        <Metric
          label="DISK"
          value={
            u.homeUsedBytes !== undefined && u.homeTotalBytes
              ? gbOf(u.homeUsedBytes, u.homeTotalBytes)
              : `${Math.round(disk)}%`
          }
          testId="usage-disk"
        >
          <Bar pct={disk} />
        </Metric>
      )}
    </div>
  );
}

const GB = 1024 ** 3;

/** "3.2 / 8 GB": used and total in GiB, compact enough for the thread bar. */
export function gbOf(used: number, total: number): string {
  const f = (n: number) => {
    const g = n / GB;
    if (g >= 100) return String(Math.round(g));
    return g.toFixed(1).replace(/\.0$/, '');
  };
  return `${f(used)} / ${f(total)} GB`;
}

/** A value over its graphic over a tiny label; every column has the same width and rows so they align. */
function Metric({
  label,
  value,
  testId,
  children,
}: {
  label: string;
  value: string;
  testId?: string;
  children: ReactNode;
}) {
  return (
    <span
      className="flex w-[52px] flex-col items-stretch gap-[3px]"
      aria-hidden
      data-testid={testId}
    >
      <span className="text-center text-[9px] leading-none font-medium whitespace-nowrap text-muted-foreground tabular-nums">
        {value}
      </span>
      <span className="flex h-[10px] items-end">{children}</span>
      <span className="text-center text-[7px] leading-none font-semibold tracking-wider text-subtle-foreground">
        {label}
      </span>
    </span>
  );
}

/** A thin fill bar, at least wide enough to read as present. */
function Bar({ pct }: { pct: number }) {
  return (
    <span className="mb-[3px] block h-1 w-full overflow-hidden rounded-full bg-selected">
      <span
        className="block h-full rounded-full transition-[width] duration-500 ease-(--ease-spring)"
        style={{
          width: `${Math.max(6, Math.min(100, pct))}%`,
          background: tone(pct),
        }}
      />
    </span>
  );
}
