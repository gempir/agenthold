import { useEffect, useState, type RefObject } from 'react';
import { cn } from '@/lib/utils';

/** What a navigator mark stands for. Chat elements carry it as
 * `data-nav-kind` (with `data-nav-label`, optionally `data-nav-time`). */
export type NavKind =
  'prompt' | 'work' | 'outcome' | 'error' | 'retry' | 'retry-ok';

/** Attributes that put a chat element on the turn navigator. */
export function navAttrs(kind: NavKind, label: string, time?: number) {
  return {
    'data-nav-kind': kind,
    'data-nav-label': label,
    ...(time !== undefined && { 'data-nav-time': String(time) }),
  };
}

interface Mark {
  kind: NavKind;
  label: string;
  time?: number;
  top: number;
  height: number;
  el: HTMLElement;
}

const clockTime = (ms: number) =>
  new Date(ms).toLocaleTimeString(undefined, {
    hour: '2-digit',
    minute: '2-digit',
  });

function readView(sc: HTMLElement) {
  const h = sc.scrollHeight || 1;
  return { top: sc.scrollTop / h, height: Math.min(1, sc.clientHeight / h) };
}

function readMarks(sc: HTMLElement, ct: HTMLElement): Mark[] {
  const h = sc.scrollHeight;
  if (!h) return [];
  return [...ct.querySelectorAll<HTMLElement>('[data-nav-kind]')].map((el) => {
    const time = Number(el.dataset.navTime);
    return {
      kind: el.dataset.navKind as NavKind,
      label: el.dataset.navLabel ?? '',
      ...(Number.isFinite(time) && time > 0 && { time }),
      top: el.offsetTop / h,
      height: el.offsetHeight / h,
      el,
    };
  });
}

const reduceMotion = () =>
  globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

/** A quiet minimap of the conversation for the empty gutter beside the chat
 * column: a tick per prompt, bars for long stretches of tool calls, dots for
 * results, errors and retries, and the part in view. Hover names a mark;
 * clicking scrolls to it. */
export function TurnNavigator({
  scroller,
  content,
  version,
  className,
}: {
  scroller: RefObject<HTMLDivElement | null>;
  content: RefObject<HTMLDivElement | null>;
  /** Changes whenever the marks may have moved, e.g. new items. */
  version: unknown;
  className?: string;
}) {
  const [marks, setMarks] = useState<Mark[]>([]);
  const [view, setView] = useState({ top: 0, height: 1 });
  const [hover, setHover] = useState<Mark | null>(null);

  useEffect(() => {
    const sc = scroller.current;
    const ct = content.current;
    if (!sc || !ct) return;
    let frame = 0;
    const onScroll = () => setView(readView(sc));
    // Measured a frame later, once layout has settled.
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        setMarks(readMarks(sc, ct));
        setView(readView(sc));
      });
    };
    schedule();
    sc.addEventListener('scroll', onScroll, { passive: true });
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(schedule);
      ro.observe(ct);
      ro.observe(sc);
    }
    return () => {
      cancelAnimationFrame(frame);
      sc.removeEventListener('scroll', onScroll);
      ro?.disconnect();
    };
  }, [scroller, content, version]);

  const scrollTo = (top: number) =>
    scroller.current?.scrollTo({
      top: Math.max(0, top),
      behavior: reduceMotion() ? 'auto' : 'smooth',
    });

  if (!marks.some((m) => m.kind === 'prompt')) return null;
  const inView = (m: Mark) =>
    m.top + m.height >= view.top && m.top <= view.top + view.height;

  return (
    <nav
      aria-label="Turns"
      data-testid="turn-navigator"
      className={cn('group/nav w-8 select-none', className)}
    >
      <div
        className="relative h-full cursor-pointer"
        onClick={(e) => {
          // A click beside the marks scrolls there.
          if (e.target !== e.currentTarget) return;
          const sc = scroller.current;
          if (!sc) return;
          const r = e.currentTarget.getBoundingClientRect();
          const f = (e.clientY - r.top) / r.height;
          scrollTo(f * sc.scrollHeight - sc.clientHeight / 2);
        }}
      >
        <div
          aria-hidden
          className="pointer-events-none absolute inset-x-0 rounded-md bg-foreground/[0.045] transition-[top,height] duration-150 ease-out group-hover/nav:bg-foreground/[0.07]"
          style={{
            top: `${view.top * 100}%`,
            height: `max(${view.height * 100}%, 0.75rem)`,
          }}
        />
        {marks.map((m, i) => {
          const visual = (
            <span
              aria-hidden
              className={cn(
                'block rounded-full transition-[background-color,width,opacity] duration-200',
                m.kind === 'prompt' &&
                  cn(
                    'h-0.5 w-3.5',
                    inView(m)
                      ? 'bg-foreground/70'
                      : 'bg-muted-foreground/45 group-hover/mark:bg-foreground/70',
                    'group-hover/mark:w-5',
                  ),
                m.kind === 'work' &&
                  'h-full min-h-1 w-[3px] bg-subtle-foreground/30 group-hover/mark:bg-muted-foreground/60',
                m.kind !== 'prompt' &&
                  m.kind !== 'work' &&
                  'size-1.5 group-hover/mark:scale-150',
                m.kind === 'outcome' && 'bg-violet',
                m.kind === 'error' && 'bg-destructive',
                m.kind === 'retry' && 'bg-warning',
                m.kind === 'retry-ok' && 'bg-warning/45',
              )}
            />
          );
          return (
            <button
              key={i}
              type="button"
              aria-label={m.label}
              onClick={() => scrollTo(m.el.offsetTop - 24)}
              onMouseEnter={() => setHover(m)}
              onMouseLeave={() => setHover((h) => (h === m ? null : h))}
              onFocus={() => setHover(m)}
              onBlur={() => setHover((h) => (h === m ? null : h))}
              className={cn(
                'group/mark absolute flex items-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring',
                m.kind === 'prompt'
                  ? 'right-0 left-1 -mt-1 h-2 justify-start'
                  : m.kind === 'work'
                    ? 'left-5 w-2 justify-center'
                    : 'left-5 -mt-1 size-2 justify-center',
              )}
              style={{
                top: `${m.top * 100}%`,
                ...(m.kind === 'work' && {
                  height: `max(${m.height * 100}%, 4px)`,
                }),
              }}
            >
              {visual}
            </button>
          );
        })}
        {hover && (
          <div
            role="tooltip"
            className="material materialize pointer-events-none absolute left-full z-20 ml-2 w-max max-w-64 -translate-y-1/2 rounded-lg px-2.5 py-1.5 text-xs shadow-raised"
            style={{
              top: `${(hover.top + (hover.kind === 'work' ? hover.height / 2 : 0)) * 100}%`,
            }}
          >
            <span className="line-clamp-2 text-foreground">{hover.label}</span>
            {hover.time !== undefined && (
              <span className="mt-0.5 block text-2xs text-subtle-foreground tabular-nums">
                {clockTime(hover.time)}
              </span>
            )}
          </div>
        )}
      </div>
    </nav>
  );
}
