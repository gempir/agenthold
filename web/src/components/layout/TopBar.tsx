import type { ReactNode } from 'react';
import { PanelLeft } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useShell } from '@/components/layout/shell';
import { cn } from '@/lib/utils';

/**
 * The thin bar above every main view: sidebar toggle, breadcrumb and actions.
 * 3rem tall everywhere; the sidebar's header lines up with it.
 */
export function TopBar({
  children,
  actions,
  className,
}: {
  children?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  const { collapsed, setCollapsed, setDrawerOpen } = useShell();
  return (
    <div
      className={cn(
        '@container/topbar scroll-edge-t relative z-20 flex h-[calc(3rem+var(--safe-top))] shrink-0 touch-none items-center gap-2 pt-(--safe-top) pr-[max(0.75rem,var(--safe-right))] pl-[max(0.75rem,var(--safe-left))] has-[+[data-subbar]]:after:hidden md:pr-[max(1rem,var(--safe-right))] md:pl-[max(1rem,var(--safe-left))]',
        className,
      )}
    >
      <Button
        variant="ghost"
        size="icon-sm"
        className="text-muted-foreground md:hidden"
        aria-label="Open sidebar"
        onClick={() => setDrawerOpen(true)}
      >
        <PanelLeft className="size-4" />
      </Button>
      {collapsed && (
        <Button
          variant="ghost"
          size="icon-sm"
          className="hidden text-muted-foreground md:inline-flex"
          aria-label="Show sidebar"
          title="Show sidebar"
          onClick={() => setCollapsed(false)}
        >
          <PanelLeft className="size-4" />
        </Button>
      )}
      <div className="flex min-w-0 flex-1 items-center gap-2 text-sm">
        {children}
      </div>
      {actions && (
        <div className="flex shrink-0 items-center gap-0.5">{actions}</div>
      )}
    </div>
  );
}

export function Crumb({
  children,
  current,
  className,
}: {
  children: ReactNode;
  current?: boolean;
  className?: string;
}) {
  return (
    <span
      className={cn(
        'flex min-w-0 items-center gap-1.5',
        current ? 'font-medium text-foreground' : 'text-muted-foreground',
        className,
      )}
    >
      {children}
    </span>
  );
}

export function CrumbSep({ className }: { className?: string }) {
  return (
    <span aria-hidden className={cn('text-subtle-foreground', className)}>
      /
    </span>
  );
}
