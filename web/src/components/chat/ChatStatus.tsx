import { useState } from 'react';
import { Loader2 } from 'lucide-react';
import { elapsed, useNow } from '@/lib/time';

export function ChatNotice({ children }: { children: string }) {
  return (
    <p className="flex items-center gap-3 text-2xs text-subtle-foreground before:h-px before:flex-1 before:bg-divider after:h-px after:flex-1 after:bg-divider">
      {children}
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
