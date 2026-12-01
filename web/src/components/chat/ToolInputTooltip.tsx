import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';

const OPEN_DELAY = 350;
const CLOSE_DELAY = 120;
const GAP = 6;
const MARGIN = 8;

/** A tool call's input as `key: value` lines; nested values as indented JSON. */
export function formatToolInput(
  input: unknown,
): { key: string; value: string }[] {
  if (input == null) return [];
  if (typeof input !== 'object' || Array.isArray(input))
    return [{ key: '', value: stringify(input) }];
  return Object.entries(input as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .map(([key, v]) => ({ key, value: stringify(v) }));
}

function stringify(v: unknown): string {
  if (typeof v === 'string') return v;
  try {
    return JSON.stringify(v, null, 2) ?? String(v);
  } catch {
    return String(v);
  }
}

/**
 * Hovering or focusing the children shows a floating card with what the tool
 * was called with. The card stays open while the pointer is on it, so long
 * inputs can be scrolled and selected.
 */
export function ToolInputTooltip({
  title,
  hint,
  input,
  children,
  className,
}: {
  title: string;
  hint?: string;
  input: unknown;
  children: ReactNode;
  className?: string;
}) {
  const fields = formatToolInput(input);
  const anchor = useRef<HTMLDivElement>(null);
  const card = useRef<HTMLDivElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const [open, setOpen] = useState(false);

  const schedule = (next: boolean) => {
    clearTimeout(timer.current);
    timer.current = setTimeout(
      () => setOpen(next),
      next ? OPEN_DELAY : CLOSE_DELAY,
    );
  };
  useEffect(() => () => clearTimeout(timer.current), []);

  useLayoutEffect(() => {
    if (!open) return;
    // Placed before the first paint, next to the row and inside the viewport.
    const place = () => {
      const a = anchor.current?.getBoundingClientRect();
      const c = card.current;
      if (!a || !c) return;
      const w = c.offsetWidth;
      const h = c.offsetHeight;
      const left = Math.max(
        MARGIN,
        Math.min(a.left, window.innerWidth - w - MARGIN),
      );
      const below = a.bottom + GAP;
      const above =
        below + h > window.innerHeight - MARGIN && a.top - GAP - h >= MARGIN;
      c.style.left = `${left}px`;
      c.style.top = `${above ? a.top - GAP - h : below}px`;
      c.style.transformOrigin = above ? 'bottom left' : 'top left';
    };
    place();
    const close = () => setOpen(false);
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') close();
    };
    // The page scrolling moves the row away; the card's own scrolling does not.
    const onScroll = (e: Event) => {
      if (!card.current?.contains(e.target as Node)) close();
    };
    window.addEventListener('scroll', onScroll, true);
    window.addEventListener('resize', close);
    document.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('scroll', onScroll, true);
      window.removeEventListener('resize', close);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  if (fields.length === 0 && !hint)
    return <div className={className}>{children}</div>;

  return (
    <div
      ref={anchor}
      className={className}
      onPointerEnter={(e) => e.pointerType === 'mouse' && schedule(true)}
      onPointerLeave={() => schedule(false)}
      onFocus={(e) => {
        if (e.target.matches(':focus-visible')) schedule(true);
      }}
      onBlur={() => schedule(false)}
    >
      {children}
      {open &&
        createPortal(
          <div
            ref={card}
            role="tooltip"
            data-testid="tool-input"
            onPointerEnter={() => clearTimeout(timer.current)}
            onPointerLeave={() => schedule(false)}
            className="material materialize fixed z-50 grid max-h-[min(24rem,60vh)] w-max max-w-[min(36rem,calc(100vw-1rem))] gap-1.5 overflow-auto overscroll-contain rounded-xl border border-border p-3 text-xs text-popover-foreground"
          >
            <div className="font-medium break-all">{title}</div>
            {hint && <div className="text-muted-foreground">{hint}</div>}
            {fields.length > 0 && (
              <dl className="grid grid-cols-[auto_auto] gap-x-3 gap-y-1 font-mono text-2xs leading-relaxed">
                {fields.map((f, i) => (
                  <div key={i} className="contents">
                    <dt className="text-subtle-foreground">{f.key}</dt>
                    <dd className="whitespace-pre-wrap break-words text-muted-foreground [overflow-wrap:anywhere]">
                      {f.value}
                    </dd>
                  </div>
                ))}
              </dl>
            )}
          </div>,
          document.body,
        )}
    </div>
  );
}
