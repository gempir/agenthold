import { type BrowserElement, type BrowserInteractInput } from '@/api/queries';
import { type PageRect } from '@/lib/composerContext';

/** Viewport presets; "fill" takes the panel's size (live app frame only). */
export type ViewportId = 'fill' | 'desktop' | 'tablet' | 'mobile';

export const VIEWPORTS: {
  id: ViewportId;
  label: string;
  width?: number;
  height?: number;
}[] = [
  { id: 'fill', label: 'Fill' },
  { id: 'desktop', label: 'Desktop', width: 1280, height: 800 },
  { id: 'tablet', label: 'Tablet', width: 768, height: 1024 },
  { id: 'mobile', label: 'Mobile', width: 390, height: 844 },
];

/** The size of a preset, swapped when rotated (null for "fill"). */
export function viewportSize(
  id: ViewportId,
  rotated = false,
): { width: number; height: number } | null {
  const v = VIEWPORTS.find((x) => x.id === id);
  if (!v?.width || !v.height) return null;
  return rotated
    ? { width: v.height, height: v.width }
    : { width: v.width, height: v.height };
}

type Box = { left: number; top: number; width: number; height: number };

/** A point on the shown screenshot in the page's viewport pixels. */
export function toViewport(
  clientX: number,
  clientY: number,
  box: Box,
  viewport: { width: number; height: number },
): { x: number; y: number } {
  const sx = box.width > 0 ? viewport.width / box.width : 1;
  const sy = box.height > 0 ? viewport.height / box.height : 1;
  const clamp = (v: number, max: number) => Math.min(Math.max(v, 0), max);
  return {
    x: Math.round(clamp((clientX - box.left) * sx, viewport.width)),
    y: Math.round(clamp((clientY - box.top) * sy, viewport.height)),
  };
}

/** The smallest element whose box holds the point. */
export function elementAt(
  elements: BrowserElement[],
  x: number,
  y: number,
): BrowserElement | undefined {
  let best: BrowserElement | undefined;
  for (const e of elements) {
    const r = e.rect;
    if (x < r.x || y < r.y || x > r.x + r.width || y > r.y + r.height) continue;
    if (!best || r.width * r.height < best.rect.width * best.rect.height)
      best = e;
  }
  return best;
}

/** The rectangle two corners span. */
export function spanRect(
  a: { x: number; y: number },
  b: { x: number; y: number },
): PageRect {
  return {
    x: Math.min(a.x, b.x),
    y: Math.min(a.y, b.y),
    width: Math.abs(a.x - b.x),
    height: Math.abs(a.y - b.y),
  };
}

/** Keys the page gets as key presses (the rest of single characters is typed). */
const PRESS_KEYS = new Set([
  'Enter',
  'Tab',
  'Backspace',
  'Delete',
  'Escape',
  'ArrowLeft',
  'ArrowRight',
  'ArrowUp',
  'ArrowDown',
  'Home',
  'End',
  'PageUp',
  'PageDown',
]);

/** How a key event goes to the page: typed text, a key press, or nothing. */
export function keyAction(e: {
  key: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
}): BrowserInteractInput | null {
  const mod = e.ctrlKey ? 'Control+' : e.metaKey ? 'Meta+' : '';
  if (mod && e.key.length === 1) return { action: 'press', key: mod + e.key };
  if (PRESS_KEYS.has(e.key)) return { action: 'press', key: mod + e.key };
  if (e.key.length === 1 && !e.altKey) return { action: 'type', text: e.key };
  return null;
}

const pct = (v: number, of: number) => `${(v / of) * 100}%`;

export function boxStyle(r: PageRect, vp: { width: number; height: number }) {
  return {
    left: pct(r.x, vp.width),
    top: pct(r.y, vp.height),
    width: pct(r.width, vp.width),
    height: pct(r.height, vp.height),
  };
}
