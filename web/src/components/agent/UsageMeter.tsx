import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { agentUsageQuery } from '@/api/queries';
import { bytes } from '@/lib/overview';

const POINTS = 24;
const W = 36;
const H = 14;

/** Bar colour by load: calm, then warning, then danger. */
const tone = (pct: number) =>
  pct >= 90
    ? 'var(--color-destructive)'
    : pct >= 70
      ? 'var(--color-warning)'
      : 'var(--color-muted-foreground)';

/**
 * A tiny CPU history sparkline and memory bar for the thread bar: how full the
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
  const mem =
    u.memTotalBytes && u.memUsedBytes !== undefined
      ? (u.memUsedBytes / u.memTotalBytes) * 100
      : undefined;
  const bw = W / POINTS;
  const title = [
    cpu !== undefined ? `CPU ${Math.round(cpu)}%` : null,
    mem !== undefined && u.memUsedBytes !== undefined && u.memTotalBytes
      ? `Memory ${bytes(u.memUsedBytes)} of ${bytes(u.memTotalBytes)} (${Math.round(mem)}%)`
      : null,
  ]
    .filter(Boolean)
    .join(' · ');
  const label = 'text-[10px] leading-none font-medium text-subtle-foreground';
  return (
    <div
      data-testid="usage-meter"
      title={title}
      aria-label={title}
      role="img"
      className="mr-1 hidden shrink-0 items-center gap-2.5 @3xl/topbar:flex"
    >
      {cpu !== undefined && (
        <span className="flex items-center gap-1.5" aria-hidden>
          <span className={label}>CPU</span>
          <svg width={W} height={H} className="overflow-visible">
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
        </span>
      )}
      {mem !== undefined && (
        <span className="flex items-center gap-1.5" aria-hidden>
          <span className={label}>MEM</span>
          <span className="block h-1 w-7 overflow-hidden rounded-full bg-selected">
            <span
              className="block h-full rounded-full transition-[width] duration-500 ease-(--ease-spring)"
              style={{
                width: `${Math.max(6, Math.min(100, mem))}%`,
                background: tone(mem),
              }}
            />
          </span>
        </span>
      )}
    </div>
  );
}
