/** Minimum viewport height drop (px) that signals an on-screen keyboard. */
export const KEYBOARD_THRESHOLD_PX = 120;

/** Touch-primary devices (phones, tablets), where focusing an input opens a virtual keyboard. */
export const isCoarsePointer = () =>
  globalThis.matchMedia?.('(pointer: coarse)').matches ?? false;

function isScrollableOverflow(value: string): boolean {
  return value === 'auto' || value === 'scroll';
}

/**
 * Whether `target` sits inside an element that actually has room to scroll.
 * Used while the virtual keyboard is open to stop iOS WebKit from panning the
 * visual viewport when the user drags on non-scrollable chrome or short views.
 */
export function hasScrollableAncestor(target: EventTarget | null): boolean {
  let node: HTMLElement | null =
    target instanceof HTMLElement
      ? target
      : target instanceof Node
        ? target.parentElement
        : null;
  while (node && node !== document.body && node !== document.documentElement) {
    const style = globalThis.getComputedStyle?.(node);
    if (style) {
      if (
        isScrollableOverflow(style.overflowY) &&
        node.scrollHeight > node.clientHeight + 1
      ) {
        return true;
      }
      if (
        isScrollableOverflow(style.overflowX) &&
        node.scrollWidth > node.clientWidth + 1
      ) {
        return true;
      }
    }
    node = node.parentElement;
  }
  return false;
}

/**
 * Keeps the fixed app shell pinned to the visual viewport on mobile browsers
 * (especially iOS Safari and standalone PWAs) when the virtual keyboard opens
 * and closes:
 * - Mirrors `visualViewport.height` and `visualViewport.offsetTop` into
 *   `--vv-height` and `--vv-top` on `<html>` (skipping while pinch-zoomed so
 *   zooming never collapses the layout).
 * - Marks `<html data-keyboard-open="true">` while the keyboard is up so
 *   bottom safe-area insets collapse cleanly above the keyboard.
 * - Blocks stray document scroll and non-scrollable `touchmove` drags while
 *   the keyboard is up so the top bar cannot be scrolled out of view.
 */
export function installViewportLock(): () => void {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return () => {};
  }

  const root = document.documentElement;
  const vv = window.visualViewport;
  let keyboardOpen = false;
  let touchGuardAttached = false;
  const timers = new Set<ReturnType<typeof setTimeout>>();

  const onTouchMove = (e: TouchEvent) => {
    if (e.touches.length > 1 || !e.cancelable) return;
    if (window.getSelection?.()?.toString()) return;
    if (!hasScrollableAncestor(e.target)) {
      e.preventDefault();
    }
  };

  const setTouchGuard = (active: boolean) => {
    if (active === touchGuardAttached) return;
    touchGuardAttached = active;
    if (active) {
      document.addEventListener('touchmove', onTouchMove, { passive: false });
    } else {
      document.removeEventListener('touchmove', onTouchMove);
    }
  };

  const resetWindowScroll = () => {
    if (window.scrollY !== 0 || window.scrollX !== 0) {
      window.scrollTo?.(0, 0);
    }
  };

  const clearProps = () => {
    root.style.removeProperty('--vv-height');
    root.style.removeProperty('--vv-top');
    delete root.dataset.keyboardOpen;
    keyboardOpen = false;
    setTouchGuard(false);
  };

  const sync = () => {
    if (!vv) {
      clearProps();
      return;
    }
    const scale = vv.scale || 1;
    if (scale > 1.02) {
      clearProps();
      return;
    }
    const height = Math.round(vv.height);
    const top = Math.max(0, Math.round(vv.offsetTop));
    if (height > 0) {
      root.style.setProperty('--vv-height', `${height}px`);
      root.style.setProperty('--vv-top', `${top}px`);
    }
    const nextKeyboardOpen =
      window.innerHeight - vv.height > KEYBOARD_THRESHOLD_PX;
    if (nextKeyboardOpen !== keyboardOpen) {
      keyboardOpen = nextKeyboardOpen;
      if (keyboardOpen) root.dataset.keyboardOpen = 'true';
      else delete root.dataset.keyboardOpen;
      setTouchGuard(keyboardOpen);
    }
    resetWindowScroll();
  };

  const onWindowScroll = () => {
    if ((vv?.scale ?? 1) > 1.02) return;
    resetWindowScroll();
    sync();
  };

  const onFocusOut = () => {
    for (const ms of [120, 300]) {
      const id = setTimeout(() => {
        timers.delete(id);
        sync();
      }, ms);
      timers.add(id);
    }
  };

  sync();
  vv?.addEventListener('resize', sync);
  vv?.addEventListener('scroll', sync);
  window.addEventListener('resize', sync);
  window.addEventListener('scroll', onWindowScroll, { passive: true });
  document.addEventListener('focusout', onFocusOut);

  return () => {
    for (const id of timers) clearTimeout(id);
    timers.clear();
    vv?.removeEventListener('resize', sync);
    vv?.removeEventListener('scroll', sync);
    window.removeEventListener('resize', sync);
    window.removeEventListener('scroll', onWindowScroll);
    document.removeEventListener('focusout', onFocusOut);
    clearProps();
  };
}
