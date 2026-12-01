import { useState } from 'react';
import { Loader2 } from 'lucide-react';
import { elapsed, useNow } from '@/lib/time';
import type { CompactionItem } from '@/lib/session';

export function ChatNotice({ children }: { children: string }) {
  return (
    <p className="flex items-center gap-3 text-2xs text-subtle-foreground before:h-px before:flex-1 before:bg-divider after:h-px after:flex-1 after:bg-divider">
      {children}
    </p>
  );
}

/** Token counts for people: 950, 12.3k, 1.2M. */
export function formatTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

/** A divider where the harness compacted the conversation's context. */
export function CompactionMarker({ item }: { item: CompactionItem }) {
  let label: string;
  switch (item.status) {
    case 'in_progress':
      label = 'Compacting context…';
      break;
    case 'failed':
      label = item.error
        ? `Context compaction failed: ${item.error}`
        : 'Context compaction did not finish';
      break;
    default: {
      label =
        item.trigger === 'auto'
          ? 'Context compacted automatically'
          : 'Context compacted';
      if (item.preTokens && item.postTokens)
        label += ` · ${formatTokens(item.preTokens)} → ${formatTokens(item.postTokens)} tokens`;
      else if (item.preTokens)
        label += ` · was ${formatTokens(item.preTokens)} tokens`;
    }
  }
  return (
    <p
      role={item.status === 'in_progress' ? 'status' : undefined}
      title="Earlier messages were summarized to free the model's context. The thread here keeps them in full."
      className="flex items-center gap-3 text-center text-2xs text-subtle-foreground before:h-px before:min-w-4 before:flex-1 before:bg-divider after:h-px after:min-w-4 after:flex-1 after:bg-divider"
    >
      {item.status === 'in_progress' && (
        <Loader2 className="size-3 animate-spin" aria-hidden />
      )}
      {label}
    </p>
  );
}

/** "Working 12s", counted from when this component mounted. */
export function WorkingStatus({ label = 'Working' }: { label?: string }) {
  const [start] = useState(() => Date.now());
  const now = useNow(1000);
  return (
    <p
      role="status"
      className="flex items-center gap-2 text-sm text-muted-foreground"
    >
      <Loader2 className="size-3.5 animate-spin text-info" aria-hidden />
      <span className="shimmer">{label}</span>{' '}
      <span className="text-subtle-foreground tabular-nums">
        {elapsed(now - start)}
      </span>
    </p>
  );
}
