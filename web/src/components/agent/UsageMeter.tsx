import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { agentUsageQuery } from '@/api/queries';
import { bytes } from '@/lib/overview';
import { cn } from '@/lib/utils';

const POINTS = 30;

/** Load at which a reading turns amber, then red. */
export const WARN_PCT = 80;
export const HOT_PCT = 95;

export type Load = 'calm' | 'warn' | 'hot';
export const loadOf = (pct: number): Load =>
  pct >= HOT_PCT ? 'hot' : pct >= WARN_PCT ? 'warn' : 'calm';

/** Colour of a reading by load: calm, then warning, then danger. */
export const toneVar = (pct: number) =>
  ({
    hot: 'var(--color-destructive)',
    warn: 'var(--color-warning)',
    calm: 'var(--color-muted-foreground)',
  })[loadOf(pct)];

export interface Reading {
  key: 'cpu' | 'mem' | 'disk';
  label: string;
  /** Short label for the pill. */
  short: string;
  pct: number;
  /** "3.2 / 8 GB" or "34%". */
  value: string;
  /** For screen readers and tooltips. */
  detail: string;
  history: number[];
}

/**
 * The machine's load over the last minutes: CPU, memory and disk as
 * percentages with a short history each (kept while the page is open).
 * Empty unless the machine runs and reports usage.
 */
export function useMachineUsage(agentId: string, running: boolean) {
  const q = useQuery({ ...agentUsageQuery(agentId), enabled: running });
  const [hist, setHist] = useState<Record<Reading['key'], number[]>>({
    cpu: [],
    mem: [],
    disk: [],
  });
  const last = useRef('');
  const u = running ? q.data?.usage : undefined;
  const pct = (used?: number, total?: number) =>
    total && used !== undefined ? (used / total) * 100 : undefined;
  const cpu = u?.cpuPercent;
  const mem = pct(u?.memUsedBytes, u?.memTotalBytes);
  const disk = pct(u?.homeUsedBytes, u?.homeTotalBytes);
  const at = u?.sampledAt ?? '';
  useEffect(() => {
    if (!at || at === last.current) return;
    last.current = at;
    const push = (h: number[], v?: number) =>
      v === undefined ? h : [...h, v].slice(-POINTS);
    setHist((h) => ({
      cpu: push(h.cpu, cpu),
      mem: push(h.mem, mem),
      disk: push(h.disk, disk),
    }));
  }, [at, cpu, mem, disk]);
  const readings: Reading[] = [];
  if (u && cpu !== undefined)
    readings.push({
      key: 'cpu',
      label: 'CPU',
      short: 'CPU',
      pct: cpu,
      value: `${Math.round(cpu)}%`,
      detail: `CPU ${Math.round(cpu)}%`,
      history: hist.cpu,
    });
  if (u && mem !== undefined)
    readings.push({
      key: 'mem',
      label: 'Memory',
      short: 'MEM',
      pct: mem,
      value: gbOf(u.memUsedBytes!, u.memTotalBytes!),
      detail: `Memory ${bytes(u.memUsedBytes!)} of ${bytes(u.memTotalBytes!)} (${Math.round(mem)}%)`,
      history: hist.mem,
    });
  if (u && disk !== undefined)
    readings.push({
      key: 'disk',
      label: 'Disk',
      short: 'DISK',
      pct: disk,
      value: gbOf(u.homeUsedBytes!, u.homeTotalBytes!),
      detail: `Disk ${bytes(u.homeUsedBytes!)} of ${bytes(u.homeTotalBytes!)} (${Math.round(disk)}%)`,
      history: hist.disk,
    });
  return readings;
}

/**
 * The reading the pill shows: the fullest resource when something is under
 * load, else the CPU (the one that moves).
 */
export function hottest(readings: Reading[]): Reading | undefined {
  const top = readings.reduce<Reading | undefined>(
    (m, r) => (!m || r.pct > m.pct ? r : m),
    undefined,
  );
  if (top && top.pct >= WARN_PCT) return top;
  return readings.find((r) => r.key === 'cpu') ?? top;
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

/**
 * A reading's history as a soft area with a 2px line, scaled 0–100%, with a
 * faint line where load turns amber. The last point carries a dot.
 */
export function Sparkline({
  values,
  width = 120,
  height = 28,
  className,
}: {
  values: number[];
  width?: number;
  height?: number;
  className?: string;
}) {
  const pad = 2;
  const h = height - pad * 2;
  const pts = values.length === 1 ? [values[0], values[0]] : values;
  const step = width / Math.max(1, POINTS - 1);
  const x0 = width - (pts.length - 1) * step;
  const y = (v: number) => pad + h - (Math.min(100, Math.max(0, v)) / 100) * h;
  const line = pts
    .map(
      (v, i) =>
        `${i ? 'L' : 'M'}${(x0 + i * step).toFixed(1)},${y(v).toFixed(1)}`,
    )
    .join(' ');
  const lastV = pts[pts.length - 1] ?? 0;
  const color = toneVar(lastV);
  return (
    <svg
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      className={cn('block overflow-visible', className)}
      aria-hidden
    >
      <line
        x1={0}
        x2={width}
        y1={y(WARN_PCT)}
        y2={y(WARN_PCT)}
        stroke="var(--color-warning)"
        strokeOpacity={0.35}
        strokeDasharray="2 3"
      />
      <line
        x1={0}
        x2={width}
        y1={height - pad}
        y2={height - pad}
        stroke="var(--color-border)"
      />
      {pts.length > 0 && (
        <>
          <path
            d={`${line} L${width},${height - pad} L${x0},${height - pad} Z`}
            fill={color}
            fillOpacity={0.14}
          />
          <path
            d={line}
            fill="none"
            stroke={color}
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
          />
          <circle
            cx={width}
            cy={y(lastV)}
            r={2.5}
            fill={color}
            stroke="var(--color-popover)"
            strokeWidth={1.5}
          />
        </>
      )}
    </svg>
  );
}

/** A thin fill bar, at least wide enough to read as present. */
export function LoadBar({
  pct,
  className,
}: {
  pct: number;
  className?: string;
}) {
  return (
    <span
      className={cn(
        'block h-1.5 w-full overflow-hidden rounded-full bg-selected',
        className,
      )}
    >
      <span
        className="block h-full rounded-full transition-[width] duration-500 ease-(--ease-spring)"
        style={{
          width: `${Math.max(4, Math.min(100, pct))}%`,
          background: toneVar(pct),
        }}
      />
    </span>
  );
}
