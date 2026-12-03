import { useState } from 'react';
import { Pencil } from 'lucide-react';
import type { Session } from '@/api/queries';
import { useRename } from '@/hooks/useRename';

/**
 * The thread title in the top bar. Whoever may use the agent can click it
 * (or double-click) to rename the thread: Enter saves, Escape cancels.
 */
export function EditableTitle({
  session,
  canRename,
}: {
  session: Session;
  canRename: boolean;
}) {
  const rename = useRename();
  const [draft, setDraft] = useState<string | null>(null);
  const title = session.title || 'New thread';
  if (!canRename) return <span className="truncate">{title}</span>;

  const save = () => {
    const next = (draft ?? '').trim();
    setDraft(null);
    if (next && next !== session.title)
      rename.mutate({ session, title: next.slice(0, 200) });
  };

  if (draft !== null)
    return (
      <input
        autoFocus
        aria-label="Thread title"
        value={draft}
        maxLength={200}
        onFocus={(e) => e.currentTarget.select()}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={save}
        onKeyDown={(e) => {
          if (e.key === 'Enter') save();
          if (e.key === 'Escape') setDraft(null);
        }}
        className="min-w-0 flex-1 rounded-md border border-border bg-background px-1.5 py-0.5 text-base font-medium text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring md:text-sm"
      />
    );
  return (
    <button
      type="button"
      title="Rename thread"
      aria-label={`Rename thread: ${title}`}
      onClick={() => setDraft(session.title)}
      className="group flex min-w-0 items-center gap-1.5 rounded-md hover:text-foreground"
    >
      <span className="truncate">{title}</span>
      <Pencil
        className="size-3 shrink-0 text-muted-foreground opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100"
        aria-hidden
      />
    </button>
  );
}
