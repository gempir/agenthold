import { useCallback, useSyncExternalStore } from 'react';

/** How this browser shows threads. Applies to every thread, new ones too. */
export interface ThreadViewPrefs {
  /** Show tool calls and thinking expanded instead of folded into one row. */
  expandWork: boolean;
}

export const DEFAULT_THREAD_VIEW_PREFS: ThreadViewPrefs = {
  expandWork: false,
};

const KEY = 'agenthold.threadView';
const listeners = new Set<() => void>();
let memory: string | null = null;
let cache: { raw: string | null; prefs: ThreadViewPrefs } = {
  raw: null,
  prefs: DEFAULT_THREAD_VIEW_PREFS,
};

function readRaw(): string | null {
  try {
    return localStorage.getItem(KEY);
  } catch {
    return memory;
  }
}

function parse(raw: string | null): ThreadViewPrefs {
  if (!raw) return DEFAULT_THREAD_VIEW_PREFS;
  try {
    const v: unknown = JSON.parse(raw);
    if (!v || typeof v !== 'object') return DEFAULT_THREAD_VIEW_PREFS;
    const o = v as Record<string, unknown>;
    return {
      expandWork:
        typeof o.expandWork === 'boolean'
          ? o.expandWork
          : DEFAULT_THREAD_VIEW_PREFS.expandWork,
    };
  } catch {
    return DEFAULT_THREAD_VIEW_PREFS;
  }
}

function read(): ThreadViewPrefs {
  const raw = readRaw();
  if (raw !== cache.raw) cache = { raw, prefs: parse(raw) };
  return cache.prefs;
}

export function setThreadViewPrefs(patch: Partial<ThreadViewPrefs>) {
  const raw = JSON.stringify({ ...read(), ...patch });
  memory = raw;
  try {
    localStorage.setItem(KEY, raw);
  } catch {
    // ignore storage errors
  }
  for (const l of listeners) l();
}

function subscribe(l: () => void) {
  listeners.add(l);
  window.addEventListener('storage', l);
  return () => {
    listeners.delete(l);
    window.removeEventListener('storage', l);
  };
}

/** Per-browser thread view preferences; other tabs follow through the storage event. */
export function useThreadViewPrefs(): [
  ThreadViewPrefs,
  (patch: Partial<ThreadViewPrefs>) => void,
] {
  const prefs = useSyncExternalStore(subscribe, read);
  const set = useCallback(
    (patch: Partial<ThreadViewPrefs>) => setThreadViewPrefs(patch),
    [],
  );
  return [prefs, set];
}
