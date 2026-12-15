import { FitAddon } from '@xterm/addon-fit';
import { WebglAddon } from '@xterm/addon-webgl';
import { Terminal } from '@xterm/xterm';

export interface XTermInstance {
  term: Terminal;
  fit: FitAddon;
  fitIfVisible: () => void;
  scheduleFit: () => void;
  focus: () => void;
  dispose: () => void;
}

/**
 * Mounts an xterm.js instance into `el` with GPU-accelerated WebGL2 rendering
 * (gracefully falling back to the DOM renderer when WebGL2 is unavailable or
 * loses context), rAF-coalesced resize fitting, and native copy/paste shortcuts.
 */
export function createXTerm(
  el: HTMLElement,
  opts?: { fallbackBg?: string },
): XTermInstance {
  const bg = getComputedStyle(el.parentElement ?? el).backgroundColor;
  const term = new Terminal({
    cursorBlink: true,
    fontSize: 13,
    scrollback: 5000,
    smoothScrollDuration: 0,
    fontFamily:
      'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
    theme: {
      background:
        bg && bg !== 'transparent' && bg !== 'rgba(0, 0, 0, 0)'
          ? bg
          : (opts?.fallbackBg ?? '#080808'),
    },
  });

  const fit = new FitAddon();
  term.loadAddon(fit);
  term.open(el);

  let webgl: WebglAddon | null = null;
  let dpGuard: ResizeObserver | undefined;
  try {
    const addon = new WebglAddon();
    addon.onContextLoss(() => {
      if (webgl === addon) webgl = null;
      try {
        addon.dispose();
      } catch {
        // already disposed
      }
    });
    term.loadAddon(addon);
    webgl = addon;
  } catch {
    // WebGL2 unavailable (software/headless/test environment); stay on DOM renderer.
  }

  // Guard against Chromium DPR emulation (DevTools device mode / headless
  // screenshots) where devicePixelContentBoxSize reports CSS pixels instead of
  // device pixels, causing addon-webgl to shrink the canvas backing store
  // without updating gl.viewport (blanking the upper rows).
  if (webgl && typeof ResizeObserver !== 'undefined') {
    const activeWebgl = webgl;
    try {
      dpGuard = new ResizeObserver((entries) => {
        const entry = entries[0];
        const dp = entry?.devicePixelContentBoxSize?.[0];
        const cssW = entry?.contentRect.width ?? 0;
        const dpr = globalThis.devicePixelRatio || 1;
        if (
          dp &&
          cssW > 0 &&
          dpr > 1 &&
          Math.abs(dp.inlineSize / cssW - dpr) > 0.25
        ) {
          dpGuard?.disconnect();
          dpGuard = undefined;
          if (webgl === activeWebgl) {
            webgl = null;
            try {
              activeWebgl.dispose();
            } catch {
              // ignore
            }
          }
        }
      });
      dpGuard.observe(el, { box: 'device-pixel-content-box' });
    } catch {
      dpGuard?.disconnect();
      dpGuard = undefined;
    }
  }

  const isMac =
    typeof navigator !== 'undefined' &&
    /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent);
  term.attachCustomKeyEventHandler((ev) => {
    if (ev.type !== 'keydown') return true;
    const key = ev.key.toLowerCase();
    // Let Ctrl+V paste natively on Linux/Windows instead of sending ^V.
    if (!isMac && ev.ctrlKey && !ev.shiftKey && !ev.altKey && key === 'v') {
      return false;
    }
    // Copy when text is selected; otherwise forward Ctrl+C (SIGINT).
    if (
      !isMac &&
      ev.ctrlKey &&
      !ev.shiftKey &&
      !ev.altKey &&
      key === 'c' &&
      term.hasSelection()
    ) {
      void navigator.clipboard?.writeText(term.getSelection());
      term.clearSelection();
      return false;
    }
    return true;
  });

  let disposed = false;
  let rafId: number | null = null;

  const fitIfVisible = () => {
    if (disposed || el.clientWidth === 0 || el.clientHeight === 0) return;
    try {
      fit.fit();
    } catch {
      // element hidden or non-layout container
    }
  };

  const scheduleFit = () => {
    if (disposed || rafId !== null) return;
    rafId = requestAnimationFrame(() => {
      rafId = null;
      fitIfVisible();
    });
  };

  fitIfVisible();
  scheduleFit();
  void document.fonts?.ready?.then(() => {
    scheduleFit();
  });

  let ro: ResizeObserver | undefined;
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(scheduleFit);
    ro.observe(el);
  }

  return {
    term,
    fit,
    fitIfVisible,
    scheduleFit,
    focus: () => {
      if (!disposed) term.focus();
    },
    dispose: () => {
      disposed = true;
      if (rafId !== null) {
        cancelAnimationFrame(rafId);
        rafId = null;
      }
      ro?.disconnect();
      dpGuard?.disconnect();
      dpGuard = undefined;
      if (webgl) {
        const addon = webgl;
        webgl = null;
        try {
          addon.dispose();
        } catch {
          // ignore
        }
      }
      term.dispose();
    },
  };
}
