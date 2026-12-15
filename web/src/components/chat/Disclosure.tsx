import { type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { cn } from '@/lib/utils';

/** A quiet expandable row: the shape every secondary chat element takes. */
export function Disclosure({
  label,
  icon,
  open,
  onToggle,
  children,
}: {
  label: ReactNode;
  icon?: ReactNode;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0 text-sm">
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="group -ml-1.5 flex max-w-[calc(100%+0.375rem)] items-center gap-1.5 rounded-lg px-1.5 py-0.5 text-left text-muted-foreground transition-colors hover:bg-hover hover:text-foreground"
      >
        {icon}
        <span className="min-w-0 truncate">{label}</span>
        <ChevronRight
          className={cn(
            'size-3.5 shrink-0 opacity-60 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100',
            open && 'rotate-90',
          )}
          aria-hidden
        />
      </button>
      {open && (
        <div className="relative mt-1 ml-1.5 min-w-0 pl-3 before:absolute before:inset-y-1 before:left-0 before:w-px before:bg-border">
          {children}
        </div>
      )}
    </div>
  );
}
