import type { ReactNode } from 'react';
import { Slot } from '@radix-ui/react-slot';
import { TopBar } from '@/components/layout/TopBar';
import { cn } from '@/lib/utils';

/**
 * Frame for every settings surface (account, workspace, agent): breadcrumb
 * bar, a section list on the left (a scrolling strip on phones) and a
 * readable content column.
 */
export function SettingsLayout({
  crumbs,
  actions,
  nav,
  navLabel,
  children,
  wide,
}: {
  crumbs: ReactNode;
  actions?: ReactNode;
  nav: ReactNode;
  navLabel: string;
  children: ReactNode;
  /** Let the content use the full width (tables). */
  wide?: boolean;
}) {
  return (
    <>
      <TopBar actions={actions}>{crumbs}</TopBar>
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-y-contain md:flex-row md:overflow-hidden">
        <nav
          aria-label={navLabel}
          className="shrink-0 overflow-x-auto py-2 pr-[max(0.75rem,var(--safe-right))] pl-[max(0.75rem,var(--safe-left))] md:w-52 md:overflow-y-auto md:px-3 md:pt-4 md:pb-4"
        >
          <ul className="flex items-center gap-0.5 md:flex-col md:items-stretch">
            {nav}
          </ul>
        </nav>
        <div className="min-w-0 flex-1 md:overflow-y-auto">
          <div
            className={cn(
              'w-full pt-5 pr-[max(1rem,var(--safe-right))] pb-[max(1.25rem,var(--safe-bottom-trim))] pl-[max(1rem,var(--safe-left))] md:pt-4 md:pr-8 md:pb-10 md:pl-6',
              !wide && 'max-w-3xl',
            )}
          >
            {children}
          </div>
        </div>
      </div>
    </>
  );
}

/** Optional section label in a grouped settings nav (desktop rail). */
export function SettingsNavGroupLabel({
  label,
  first,
}: {
  label: string;
  first?: boolean;
}) {
  return (
    <li
      aria-hidden
      className={cn(
        'hidden px-2.5 pb-1 text-2xs font-medium text-subtle-foreground md:block',
        first ? 'pt-0.5' : 'mt-2 pt-3',
      )}
    >
      {label}
    </li>
  );
}

/** A section entry; wrap a Link or button. */
export function SettingsNavItem({
  active,
  children,
}: {
  active?: boolean;
  children: ReactNode;
}) {
  return (
    <li className="shrink-0">
      <Slot
        aria-current={active ? 'page' : undefined}
        className={cn(
          'flex h-8 items-center gap-2.5 rounded-lg px-2.5 text-sm whitespace-nowrap transition-colors focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
          active
            ? 'bg-selected font-medium text-foreground'
            : 'text-muted-foreground hover:bg-hover hover:text-foreground',
        )}
      >
        {children}
      </Slot>
    </li>
  );
}

export function SettingsHeader({
  title,
  description,
  children,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  children?: ReactNode;
  className?: string;
}) {
  return (
    <header
      className={cn(
        'mb-5 flex flex-wrap items-start justify-between gap-3',
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <h1 className="text-xl leading-7 font-semibold tracking-[-0.018em] text-foreground">
          {title}
        </h1>
        {description && (
          <p className="mt-0.5 text-sm text-muted-foreground">{description}</p>
        )}
      </div>
      {children && (
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          {children}
        </div>
      )}
    </header>
  );
}
