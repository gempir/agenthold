import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';

/** Px from the left edge where a swipe may start to open the drawer. */
export const EDGE_WIDTH = 24;
/** Px a touch must travel horizontally before it drags the drawer. */
export const DRAG_SLOP = 10;
/** Below the md breakpoint (768px) the sidebar is a drawer. */
export const MOBILE_MAX_WIDTH = 767;

/**
 * Whether a touch that moved by (dx, dy) drags the drawer: 'yes', 'no' (it
 * scrolls, or goes the wrong way), or 'wait' until it has moved enough to tell.
 * It must be mostly horizontal, so vertical scrolling never moves the drawer.
 * Opening starts at the left edge; closing is a leftward drag anywhere.
 */
export function dragIntent(
  g: { startX: number; dx: number; dy: number },
  drawerOpen: boolean,
): 'yes' | 'no' | 'wait' {
  if (!drawerOpen && g.startX > EDGE_WIDTH) return 'no';
  if (Math.hypot(g.dx, g.dy) < DRAG_SLOP) return 'wait';
  if (Math.abs(g.dx) < Math.abs(g.dy) * 1.5) return 'no';
  return g.dx > 0 === !drawerOpen ? 'yes' : 'no';
}

/** How far a flick at v px/s would coast (scroll deceleration). */
export const project = (v: number, rate = 0.995) =>
  ((v / 1000) * rate) / (1 - rate);

/** Whether a drawer let go at x (0 open, -width closed) comes to rest open:
 * where the flick would carry it decides, not where it was let go. */
export const restsOpen = (x: number, v: number, width: number) =>
  x + project(v) > -width / 2;

/** Past its open position the drawer gives way less and less. */
export const rubberband = (over: number, width: number) =>
  (over * width * 0.55) / (width + 0.55 * over);

/** The velocity (px/s) at the end of a touch, over its last 50 ms or more:
 * with few samples, back to the one before, or to touch-down. */
export function velocityOf(trail: { x: number; t: number }[]): number {
  const b = trail.at(-1);
  const a = b && (trail.filter((p) => p.t <= b.t - 50).at(-1) ?? trail[0]);
  return a && b.t > a.t ? ((b.x - a.x) / (b.t - a.t)) * 1000 : 0;
}

/** Response of the settling spring, in seconds (critically damped). */
const RESPONSE = 0.32;

const reducedMotion = () =>
  globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

/**
 * The mobile drawer's motion: it follows the finger, and on release springs to
 * rest with the finger's velocity. It can be grabbed again at any moment, also
 * on its way out. Inert at the desktop breakpoint, where the sidebar is always
 * visible. Returns whether to render the drawer, and refs for its parts.
 */
export function useDrawer(open: boolean, setOpen: (open: boolean) => void) {
  const panel = useRef<HTMLElement>(null);
  const scrim = useRef<HTMLDivElement>(null);
  // It stays rendered while it is on its way out, and while dragged open.
  const [present, setPresent] = useState(open);
  if (open && !present) setPresent(true);

  // The drawer's offset (0 open, -width closed), velocity (px/s) and frame.
  const m = useRef({ x: NaN, v: 0, frame: 0, dragging: false });
  const latest = useRef({ open, setOpen });
  useEffect(() => {
    latest.current = { open, setOpen };
  });

  const width = () => panel.current?.offsetWidth || 320;

  const paint = useCallback(() => {
    if (!panel.current) return;
    const w = width();
    if (Number.isNaN(m.current.x)) m.current.x = -w;
    const { x } = m.current;
    panel.current.style.transform = `translate3d(${x.toFixed(1)}px,0,0)`;
    if (scrim.current)
      scrim.current.style.opacity = String(Math.min(1, Math.max(0, 1 + x / w)));
  }, []);

  const springTo = useCallback(
    (target: 'open' | 'closed') => {
      const s = m.current;
      cancelAnimationFrame(s.frame);
      const end = () => {
        s.v = 0;
        s.x = target === 'open' ? 0 : NaN;
        if (target === 'closed') setPresent(false);
        else paint();
      };
      if (reducedMotion() || !panel.current) return end();
      const to = target === 'open' ? 0 : -width();
      const w = (2 * Math.PI) / RESPONSE;
      let last = performance.now();
      const step = (now: number) => {
        // The exact solution over the elapsed time, whatever the frame rate.
        const t = Math.min(0.05, Math.max(0, (now - last) / 1000));
        last = now;
        const d = s.x - to;
        const c = s.v + w * d;
        const e = Math.exp(-w * t);
        s.x = to + (d + c * t) * e;
        s.v = (s.v - w * c * t) * e;
        if (Math.abs(s.x - to) < 0.5 && Math.abs(s.v) < 20) return end();
        paint();
        s.frame = requestAnimationFrame(step);
      };
      paint();
      s.frame = requestAnimationFrame(step);
    },
    [paint],
  );

  useLayoutEffect(() => {
    if (!present || m.current.dragging) {
      paint();
      return;
    }
    springTo(open ? 'open' : 'closed');
  }, [open, present, paint, springTo]);

  useEffect(() => {
    const s = m.current;
    let start: { x: number; y: number; id: number; from: number } | null = null;
    let trail: { x: number; t: number }[] = [];

    const onMove = (e: TouchEvent) => {
      const t = [...e.touches].find((x) => x.identifier === start?.id);
      if (!start || !t) return;
      const dx = t.clientX - start.x;
      if (!s.dragging) {
        const intent = dragIntent(
          { startX: start.x, dx, dy: t.clientY - start.y },
          latest.current.open,
        );
        if (intent === 'wait') return;
        if (intent === 'no') return stop();
        s.dragging = true;
        cancelAnimationFrame(s.frame);
        // From where it is on screen, mid-flight included; no jump by the slop.
        start.from = Number.isNaN(s.x) ? -width() : s.x;
        start.x = t.clientX;
        setPresent(true);
      }
      if (e.cancelable) e.preventDefault();
      trail.push({ x: t.clientX, t: e.timeStamp });
      const x = start.from + t.clientX - start.x;
      s.x = x > 0 ? rubberband(x, width()) : Math.max(x, -width());
      paint();
    };
    const stop = () => {
      start = null;
      window.removeEventListener('touchmove', onMove);
      window.removeEventListener('touchend', onEnd);
      window.removeEventListener('touchcancel', onEnd);
    };
    const onEnd = (e: TouchEvent) => {
      const dragged = s.dragging;
      s.dragging = false;
      stop();
      if (!dragged) return;
      // A finger that rested before letting go throws nothing.
      const still = e.timeStamp - (trail.at(-1)?.t ?? 0) > 80;
      s.v = still ? 0 : velocityOf(trail);
      const next =
        e.type === 'touchcancel'
          ? latest.current.open
          : restsOpen(s.x, s.v, width());
      springTo(next ? 'open' : 'closed');
      if (next !== latest.current.open) latest.current.setOpen(next);
    };
    const onStart = (e: TouchEvent) => {
      const t = e.touches[0];
      if (e.touches.length !== 1 || !t || window.innerWidth > MOBILE_MAX_WIDTH)
        return;
      if (!latest.current.open && t.clientX > EDGE_WIDTH) return;
      start = { x: t.clientX, y: t.clientY, id: t.identifier, from: 0 };
      trail = [{ x: t.clientX, t: e.timeStamp }];
      // Only while a drag is possible, so ordinary scrolling stays passive.
      window.addEventListener('touchmove', onMove, { passive: false });
      window.addEventListener('touchend', onEnd);
      window.addEventListener('touchcancel', onEnd);
    };
    window.addEventListener('touchstart', onStart, { passive: true });
    return () => {
      window.removeEventListener('touchstart', onStart);
      stop();
      cancelAnimationFrame(s.frame);
    };
  }, [paint, springTo]);

  return { present, panel, scrim };
}
