import { memo, useState } from 'react';
import { Check, Circle, ListTodo, Loader2 } from 'lucide-react';
import { type PlanEntry } from '@/lib/session';
import { Disclosure } from './Disclosure';

export const Plan = memo(function Plan({ entries }: { entries: PlanEntry[] }) {
  const [open, setOpen] = useState(true);
  const done = entries.filter((e) => e.status === 'completed').length;
  return (
    <Disclosure
      label={`Plan · ${done}/${entries.length} done`}
      icon={<ListTodo className="size-3.5" aria-hidden />}
      open={open}
      onToggle={() => setOpen((o) => !o)}
    >
      <ul aria-label="Plan" className="grid gap-1 py-1 text-sm">
        {entries.map((e, i) => (
          <li key={i} className="flex items-start gap-2">
            {e.status === 'completed' ? (
              <Check
                className="mt-0.5 size-4 shrink-0 text-success"
                aria-hidden
              />
            ) : e.status === 'in_progress' ? (
              <Loader2
                className="mt-0.5 size-4 shrink-0 animate-spin text-info"
                aria-hidden
              />
            ) : (
              <Circle
                className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
            )}
            <span
              className={
                e.status === 'completed'
                  ? 'text-muted-foreground line-through'
                  : ''
              }
            >
              {e.content}
            </span>
          </li>
        ))}
      </ul>
    </Disclosure>
  );
});
