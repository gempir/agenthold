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
      <div className="starfield starfield-reading relative flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-y-contain md:flex-row md:overflow-hidden">
        <nav
          aria-label={navLabel}
          className="shrink-0 overflow-x-auto py-2 pr-[max(0.75rem,var(--safe-right))] pl-[max(0.75rem,var(--safe-left))] md:w-56 md:overflow-y-auto md:px-3 md:pt-5 md:pb-4"
        >
          <ul className="flex items-center gap-1 md:flex-col md:items-stretch md:gap-px">
            {nav}
          </ul>
        </nav>
        <div className="min-w-0 flex-1 md:overflow-y-auto">
          <div
            className={cn(
              'mx-auto w-full pt-5 pr-[max(1rem,var(--safe-right))] pb-[max(1.25rem,var(--safe-bottom-trim))] pl-[max(1rem,var(--safe-left))] md:px-10 md:pt-8 md:pb-16',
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
        'hidden px-2.5 pb-1 text-xs font-medium text-subtle-foreground md:block',
        first ? 'pt-0.5' : 'mt-3 pt-3',
      )}
    >
      {label}
    </li>
  );
}

// Keep deep links visible in the horizontal settings strip on phones.
function revealActiveItem(item: HTMLLIElement | null) {
  item?.scrollIntoView?.({ block: 'nearest', inline: 'center' });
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
    <li ref={active ? revealActiveItem : undefined} className="shrink-0">
      <Slot
        aria-current={active ? 'page' : undefined}
        className={cn(
          'pressable flex h-8 items-center gap-2.5 rounded-lg px-2.5 text-sm whitespace-nowrap focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none max-md:h-8 max-md:rounded-full max-md:px-3 [&_svg]:size-4 [&_svg]:opacity-80',
          active
            ? 'bg-selected font-medium text-foreground [&_svg]:opacity-100'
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
        'mb-6 flex flex-wrap items-end justify-between gap-3 border-b border-divider pb-5 md:mb-8 md:pb-6',
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <h1 className="text-[1.625rem] leading-8 font-semibold tracking-[-0.025em] text-foreground">
          {title}
        </h1>
        {description && (
          <p className="mt-1.5 max-w-2xl text-sm leading-relaxed text-muted-foreground">
            {description}
          </p>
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
