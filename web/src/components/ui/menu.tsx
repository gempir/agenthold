import { useEffect, useRef, useState, type ReactNode } from 'react';
import { cn } from '@/lib/utils';

/**
 * A small anchored menu: a trigger plus a panel that closes on outside click,
 * focus leaving the menu, Escape (restoring trigger focus), or after an item is
 * chosen. Supports ArrowUp/ArrowDown/Home/End keyboard navigation.
 */
export function Menu({
  trigger,
  children,
  align = 'start',
  side = 'bottom',
  className,
  onOpenChange,
}: {
  trigger: (p: { open: boolean; toggle: () => void }) => ReactNode;
  children: (close: () => void) => ReactNode;
  align?: 'start' | 'end';
  side?: 'top' | 'bottom';
  className?: string;
  onOpenChange?: (open: boolean) => void;
}) {
  const [open, setOpenState] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const triggerEl = useRef<HTMLElement | null>(null);
  const focusFirstOnOpen = useRef(false);

  const setOpen = (next: boolean) => {
    setOpenState(next);
    onOpenChange?.(next);
  };

  useEffect(() => {
    if (!open) return;
    const active = document.activeElement;
    triggerEl.current =
      active instanceof HTMLElement && root.current?.contains(active)
        ? active
        : (root.current?.querySelector<HTMLElement>(
            'button, [href], [tabindex]:not([tabindex="-1"])',
          ) ?? null);
    // In a scrolling list the menu may open past its end.
    panel.current?.scrollIntoView?.({ block: 'nearest' });
    if (focusFirstOnOpen.current) {
      focusFirstOnOpen.current = false;
      const first = panel.current?.querySelector<HTMLElement>(
        '[role^="menuitem"]:not(:disabled)',
      );
      first?.focus();
    }
    const close = () => {
      setOpenState(false);
      onOpenChange?.(false);
    };
    const onDown = (e: MouseEvent) => {
      if (!root.current?.contains(e.target as Node)) close();
    };
    const onFocusIn = (e: FocusEvent) => {
      if (!root.current?.contains(e.target as Node)) close();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        close();
        triggerEl.current?.focus();
        return;
      }
      if (e.key === 'Tab') {
        close();
        return;
      }
      if (!panel.current) return;
      if (
        e.key !== 'ArrowDown' &&
        e.key !== 'ArrowUp' &&
        e.key !== 'Home' &&
        e.key !== 'End'
      ) {
        return;
      }
      const items = Array.from(
        panel.current.querySelectorAll<HTMLElement>(
          '[role^="menuitem"]:not(:disabled)',
        ),
      );
      if (items.length === 0) return;
      e.preventDefault();
      const idx = items.indexOf(document.activeElement as HTMLElement);
      if (e.key === 'Home') {
        items[0]?.focus();
      } else if (e.key === 'End') {
        items[items.length - 1]?.focus();
      } else if (e.key === 'ArrowDown') {
        items[idx < 0 ? 0 : (idx + 1) % items.length]?.focus();
      } else if (e.key === 'ArrowUp') {
        items[
          idx < 0 ? items.length - 1 : (idx - 1 + items.length) % items.length
        ]?.focus();
      }
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('focusin', onFocusIn);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('focusin', onFocusIn);
      document.removeEventListener('keydown', onKey);
    };
  }, [open, onOpenChange]);

  return (
    <div
      ref={root}
      className="relative"
      onKeyDownCapture={(e) => {
        if (open) return;
        if (e.key === 'Enter' || e.key === ' ') {
          focusFirstOnOpen.current = true;
        } else if (e.key === 'ArrowDown') {
          e.preventDefault();
          focusFirstOnOpen.current = true;
          setOpen(true);
        }
      }}
    >
      {trigger({ open, toggle: () => setOpen(!open) })}
      {open && (
        <div
          ref={panel}
          role="menu"
          className={cn(
            'material materialize absolute z-40 grid min-w-48 rounded-xl border border-border p-1 text-popover-foreground',
            side === 'top' ? 'bottom-full mb-1.5' : 'top-full mt-1.5',
            align === 'end' ? 'right-0' : 'left-0',
            // Grows out of the trigger.
            side === 'top'
              ? align === 'end'
                ? 'origin-bottom-right'
                : 'origin-bottom-left'
              : align === 'end'
                ? 'origin-top-right'
                : 'origin-top-left',
            className,
          )}
        >
          {children(() => setOpen(false))}
        </div>
      )}
    </div>
  );
}

export function MenuItem({
  className,
  active,
  ...props
}: React.ComponentProps<'button'> & { active?: boolean }) {
  return (
    <button
      type="button"
      role="menuitem"
      className={cn(
        'flex w-full cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm hover:bg-selected active:bg-selected focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring',
        active && 'bg-selected font-medium',
        className,
      )}
      {...props}
    />
  );
}

export function MenuSeparator() {
  return <div role="separator" className="my-1 h-px bg-divider" />;
}
