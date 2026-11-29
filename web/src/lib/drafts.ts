import { useCallback, useSyncExternalStore } from 'react';
import { useDraftImages } from '@/lib/attachments';

const PREFIX = 'agenthold.draft.';
const listeners = new Set<() => void>();
const memory = new Map<string, string>();

/** Draft key of the unsent first message of a new thread with an agent. */
export const agentDraftKey = (agentId: string) => `agent:${agentId}`;
/** Draft key of the home page's new thread box. */
export const NEW_DRAFT_KEY = 'new';

/** The persisted unsent text of one composer, outside React. */
export function getDraft(key: string): string {
  try {
    return localStorage.getItem(PREFIX + key) ?? '';
  } catch {
    return memory.get(key) ?? '';
  }
}

export function setDraft(key: string, text: string) {
  try {
    if (text) localStorage.setItem(PREFIX + key, text);
    else localStorage.removeItem(PREFIX + key);
  } catch {
    if (text) memory.set(key, text);
    else memory.delete(key);
  }
  listeners.forEach((l) => l());
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  window.addEventListener('storage', l);
  return () => {
    listeners.delete(l);
    window.removeEventListener('storage', l);
  };
};

/** The persisted unsent text of one composer; survives switching threads and reloads. */
export function useDraft(key: string): [string, (v: string) => void] {
  const text = useSyncExternalStore(subscribe, () => getDraft(key));
  const set = useCallback((v: string) => setDraft(key, v), [key]);
  return [text, set];
}

/** Whether the thread with this draft key has unsent text or images. */
export function useHasDraft(key: string): boolean {
  const hasText = useSyncExternalStore(
    subscribe,
    () => getDraft(key).trim() !== '',
  );
  const images = useDraftImages(key);
  return hasText || images.length > 0;
}
