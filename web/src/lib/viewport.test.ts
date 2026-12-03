import { afterEach, beforeEach, expect, it, vi } from 'bun:test';
import { stubGlobal } from '@/test-setup';
import { hasScrollableAncestor, installViewportLock } from './viewport';

class FakeVisualViewport extends EventTarget {
  height: number;
  width: number;
  offsetTop: number;
  offsetLeft = 0;
  scale: number;
  constructor(init: { height: number; offsetTop?: number; scale?: number }) {
    super();
    this.width = 390;
    this.height = init.height;
    this.offsetTop = init.offsetTop ?? 0;
    this.scale = init.scale ?? 1;
  }
  emit(type: 'resize' | 'scroll') {
    this.dispatchEvent(new Event(type));
  }
}

let cleanup: (() => void) | undefined;

beforeEach(() => {
  Object.defineProperty(window, 'innerHeight', {
    value: 844,
    configurable: true,
  });
  Object.defineProperty(window, 'scrollY', { value: 0, configurable: true });
  Object.defineProperty(window, 'scrollX', { value: 0, configurable: true });
});

afterEach(() => {
  cleanup?.();
  cleanup = undefined;
  document.documentElement.style.removeProperty('--vv-height');
  document.documentElement.style.removeProperty('--vv-top');
  delete document.documentElement.dataset.keyboardOpen;
});

it('syncs --vv-height, --vv-top and data-keyboard-open when the keyboard opens and closes', () => {
  const vv = new FakeVisualViewport({ height: 844, offsetTop: 0 });
  stubGlobal('visualViewport', vv);
  const scrollTo = vi.fn();
  stubGlobal('scrollTo', scrollTo);

  cleanup = installViewportLock();
  const root = document.documentElement;
  expect(root.style.getPropertyValue('--vv-height')).toBe('844px');
  expect(root.style.getPropertyValue('--vv-top')).toBe('0px');
  expect(root.dataset.keyboardOpen).toBeUndefined();

  // iOS opens the virtual keyboard and shifts visualViewport.offsetTop.
  vv.height = 508;
  vv.offsetTop = 336;
  Object.defineProperty(window, 'scrollY', { value: 48, configurable: true });
  vv.emit('resize');

  expect(root.style.getPropertyValue('--vv-height')).toBe('508px');
  expect(root.style.getPropertyValue('--vv-top')).toBe('336px');
  expect(root.dataset.keyboardOpen).toBe('true');
  expect(scrollTo).toHaveBeenCalledWith(0, 0);

  // Keyboard closes.
  vv.height = 844;
  vv.offsetTop = 0;
  Object.defineProperty(window, 'scrollY', { value: 0, configurable: true });
  vv.emit('resize');

  expect(root.style.getPropertyValue('--vv-height')).toBe('844px');
  expect(root.style.getPropertyValue('--vv-top')).toBe('0px');
  expect(root.dataset.keyboardOpen).toBeUndefined();
});

it('does not collapse the viewport when pinch-zoomed', () => {
  const vv = new FakeVisualViewport({ height: 844, scale: 1 });
  stubGlobal('visualViewport', vv);

  cleanup = installViewportLock();
  const root = document.documentElement;
  expect(root.style.getPropertyValue('--vv-height')).toBe('844px');

  vv.scale = 1.5;
  vv.height = 562;
  vv.emit('resize');

  expect(root.style.getPropertyValue('--vv-height')).toBe('');
  expect(root.style.getPropertyValue('--vv-top')).toBe('');
  expect(root.dataset.keyboardOpen).toBeUndefined();
});

it('prevents stray touchmove drags on non-scrollable chrome while the keyboard is open', () => {
  const vv = new FakeVisualViewport({ height: 508, offsetTop: 0 });
  stubGlobal('visualViewport', vv);

  cleanup = installViewportLock();

  const header = document.createElement('div');
  const scroller = document.createElement('div');
  scroller.style.overflowY = 'auto';
  Object.defineProperty(scroller, 'scrollHeight', { value: 600 });
  Object.defineProperty(scroller, 'clientHeight', { value: 300 });
  const child = document.createElement('p');
  scroller.appendChild(child);
  document.body.append(header, scroller);

  expect(hasScrollableAncestor(header)).toBe(false);
  expect(hasScrollableAncestor(child)).toBe(true);

  const dragOnHeader = new Event('touchmove', {
    bubbles: true,
    cancelable: true,
  });
  Object.defineProperty(dragOnHeader, 'touches', { value: [{}] });
  header.dispatchEvent(dragOnHeader);
  expect(dragOnHeader.defaultPrevented).toBe(true);

  const dragInScroller = new Event('touchmove', {
    bubbles: true,
    cancelable: true,
  });
  Object.defineProperty(dragInScroller, 'touches', { value: [{}] });
  child.dispatchEvent(dragInScroller);
  expect(dragInScroller.defaultPrevented).toBe(false);

  header.remove();
  scroller.remove();
});

it('clears CSS properties and listeners on cleanup', () => {
  const vv = new FakeVisualViewport({ height: 500, offsetTop: 100 });
  stubGlobal('visualViewport', vv);

  const stop = installViewportLock();
  const root = document.documentElement;
  expect(root.style.getPropertyValue('--vv-height')).toBe('500px');
  expect(root.dataset.keyboardOpen).toBe('true');

  stop();
  expect(root.style.getPropertyValue('--vv-height')).toBe('');
  expect(root.style.getPropertyValue('--vv-top')).toBe('');
  expect(root.dataset.keyboardOpen).toBeUndefined();

  // Subsequent events are ignored after cleanup.
  vv.height = 400;
  vv.emit('resize');
  expect(root.style.getPropertyValue('--vv-height')).toBe('');
});
