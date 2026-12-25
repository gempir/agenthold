import { api } from '@/api/client';
import {
  applyEvent,
  applyEvents,
  applyMetaEvents,
  initialChatState,
  type ChatState,
  type SessionEvent,
} from '@/lib/session';

/** Number of compacted events loaded per history page (initial tail & scroll-up). */
export const SESSION_HISTORY_PAGE_SIZE = 80;

/** Maximum number of threads kept warm in memory. */
const MAX_CACHED_SESSIONS = 40;

export interface SessionHistoryPage {
  events: SessionEvent[];
  oldestSeq: number;
  lastSeq: number;
  hasMore: boolean;
  running: boolean;
  metaEvents?: SessionEvent[];
}

export interface CachedSession {
  /** Compacted events currently loaded in ascending seq order. */
  events: SessionEvent[];
  /** Metadata-only events from earlier in a truncated log (e.g. slash commands). */
  metaEvents: SessionEvent[];
  /** Derived chat UI state. */
  state: ChatState;
  /** Smallest raw seq covered by `events` (0 if empty). */
  oldestSeq: number;
  /** Largest raw seq covered by `events` (0 if empty). */
  lastSeq: number;
  /** Whether older events exist before `oldestSeq`. */
  hasMore: boolean;
  /** Last known running status of the session. */
  running: boolean;
  /** True once initial history/backlog or an event has been synced. */
  hydrated: boolean;
  /** Optional session.updatedAt snapshot when last prefetched. */
  prefetchedAt?: string;
}

const cache = new Map<string, CachedSession>();
const inFlightPrefetch = new Map<string, Promise<CachedSession | null>>();
const inFlightOlder = new Map<string, Promise<CachedSession | null>>();
const listeners = new Map<string, Set<(snap: CachedSession) => void>>();

export function createEmptyCachedSession(running = false): CachedSession {
  return {
    events: [],
    metaEvents: [],
    state: initialChatState,
    oldestSeq: 0,
    lastSeq: 0,
    hasMore: false,
    running,
    hydrated: false,
  };
}

function touch(sessionId: string, entry: CachedSession): CachedSession {
  cache.delete(sessionId);
  cache.set(sessionId, entry);
  while (cache.size > MAX_CACHED_SESSIONS) {
    const oldest = [...cache.keys()].find((id) => !listeners.has(id));
    if (oldest === undefined) break;
    cache.delete(oldest);
  }
  return entry;
}

function notify(sessionId: string, entry: CachedSession) {
  const subs = listeners.get(sessionId);
  if (!subs) return;
  for (const fn of subs) fn(entry);
}

/** Subscribe to out-of-band cache updates (e.g. in-flight prefetch finishing). */
export function subscribeSessionCache(
  sessionId: string,
  fn: (snap: CachedSession) => void,
): () => void {
  let subs = listeners.get(sessionId);
  if (!subs) {
    subs = new Set();
    listeners.set(sessionId, subs);
  }
  subs.add(fn);
  return () => {
    subs.delete(fn);
    if (subs.size === 0) listeners.delete(sessionId);
  };
}

export function getCachedSession(sessionId: string): CachedSession | undefined {
  const entry = cache.get(sessionId);
  if (!entry) return undefined;
  return touch(sessionId, entry);
}

export function invalidateSessionCache(sessionId: string): void {
  cache.delete(sessionId);
  inFlightPrefetch.delete(sessionId);
  inFlightOlder.delete(sessionId);
}

export function clearSessionCache(): void {
  cache.clear();
  inFlightPrefetch.clear();
  inFlightOlder.clear();
  listeners.clear();
}

function textChunkInfo(
  ev: SessionEvent,
): { kind: string; text: string } | null {
  if (ev.type !== 'update' || !ev.data || typeof ev.data !== 'object') {
    return null;
  }
  const d = ev.data as Record<string, unknown>;
  const kind = d.sessionUpdate;
  if (
    kind !== 'agent_message_chunk' &&
    kind !== 'agent_thought_chunk' &&
    kind !== 'user_message_chunk'
  ) {
    return null;
  }
  const c = d.content;
  if (!c || typeof c !== 'object') return null;
  const content = c as Record<string, unknown>;
  if (content.type && content.type !== 'text') return null;
  if (typeof content.text !== 'string') return null;
  return { kind, text: content.text };
}

/** Appends one event to a compacted event list, coalescing adjacent text chunks. */
function appendCompactedEvent(
  events: SessionEvent[],
  ev: SessionEvent,
): SessionEvent[] {
  const nextChunk = textChunkInfo(ev);
  if (nextChunk && events.length > 0) {
    const prev = events[events.length - 1];
    const prevChunk = textChunkInfo(prev);
    if (prevChunk && prevChunk.kind === nextChunk.kind) {
      const merged: SessionEvent = {
        ...ev,
        data: {
          sessionUpdate: nextChunk.kind,
          content: { type: 'text', text: prevChunk.text + nextChunk.text },
        },
      };
      return [...events.slice(0, -1), merged];
    }
  }
  return [...events, ev];
}

function appendCompactedEvents(
  base: SessionEvent[],
  incoming: readonly SessionEvent[],
): SessionEvent[] {
  if (incoming.length === 0) return base;
  const out = base.slice();
  for (const ev of incoming) {
    const nextChunk = textChunkInfo(ev);
    if (nextChunk && out.length > 0) {
      const prev = out[out.length - 1];
      const prevChunk = textChunkInfo(prev);
      if (prevChunk && prevChunk.kind === nextChunk.kind) {
        out[out.length - 1] = {
          ...ev,
          data: {
            sessionUpdate: nextChunk.kind,
            content: { type: 'text', text: prevChunk.text + nextChunk.text },
          },
        };
        continue;
      }
    }
    out.push(ev);
  }
  return out;
}

export function recordSessionStatus(
  sessionId: string,
  running: boolean,
): CachedSession {
  const prev = cache.get(sessionId) ?? createEmptyCachedSession(running);
  if (prev.running === running && cache.has(sessionId)) return prev;
  const next: CachedSession = { ...prev, running };
  touch(sessionId, next);
  return next;
}

export function recordSessionEvent(
  sessionId: string,
  ev: SessionEvent,
  fallbackRunning = false,
): CachedSession {
  const prev =
    cache.get(sessionId) ?? createEmptyCachedSession(fallbackRunning);
  if (ev.seq <= prev.lastSeq) return prev;
  const state = applyEvent(prev.state, ev);
  const events = appendCompactedEvent(prev.events, ev);
  const next: CachedSession = {
    ...prev,
    events,
    state,
    oldestSeq: prev.oldestSeq > 0 ? prev.oldestSeq : ev.seq,
    lastSeq: Math.max(prev.lastSeq, ev.seq),
    hydrated: true,
  };
  touch(sessionId, next);
  return next;
}

export function recordSessionBacklog(
  sessionId: string,
  backlog: {
    events: SessionEvent[];
    oldestSeq?: number;
    lastSeq?: number;
    hasMore?: boolean;
    metaEvents?: SessionEvent[];
    running?: boolean;
    prefetchedAt?: string;
  },
  fallbackRunning = false,
): CachedSession {
  const prev =
    cache.get(sessionId) ??
    createEmptyCachedSession(backlog.running ?? fallbackRunning);
  const incomingLastSeq =
    backlog.lastSeq ??
    (backlog.events.length > 0
      ? backlog.events[backlog.events.length - 1].seq
      : 0);

  // If this is a fresh / tail load into an unpopulated cache entry.
  if (prev.lastSeq === 0) {
    const metaEvents = backlog.metaEvents ?? prev.metaEvents;
    let state = applyEvents(initialChatState, backlog.events);
    state = applyMetaEvents(state, metaEvents);
    const lastSeq = Math.max(state.lastSeq, incomingLastSeq);
    if (lastSeq > state.lastSeq) state = { ...state, lastSeq };
    const oldestSeq =
      backlog.oldestSeq ??
      (backlog.events.length > 0 ? backlog.events[0].seq : 0);
    const next: CachedSession = {
      events: appendCompactedEvents([], backlog.events),
      metaEvents,
      state,
      oldestSeq,
      lastSeq,
      hasMore: backlog.hasMore ?? false,
      running: backlog.running ?? prev.running,
      hydrated: true,
      prefetchedAt: backlog.prefetchedAt ?? prev.prefetchedAt,
    };
    touch(sessionId, next);
    return next;
  }

  // Incremental catch-up on top of an already-cached session.
  const fresh = backlog.events.filter((e) => e.seq > prev.lastSeq);
  const metaEvents =
    backlog.metaEvents && backlog.metaEvents.length > 0
      ? backlog.metaEvents
      : prev.metaEvents;
  let state = fresh.length > 0 ? applyEvents(prev.state, fresh) : prev.state;
  if (metaEvents !== prev.metaEvents) {
    state = applyMetaEvents(state, metaEvents);
  }
  const lastSeq = Math.max(prev.lastSeq, state.lastSeq, incomingLastSeq);
  if (lastSeq > state.lastSeq) state = { ...state, lastSeq };
  const events =
    fresh.length > 0 ? appendCompactedEvents(prev.events, fresh) : prev.events;
  const oldestSeq =
    prev.oldestSeq > 0
      ? prev.oldestSeq
      : (backlog.oldestSeq ?? (events.length > 0 ? events[0].seq : 0));
  const next: CachedSession = {
    ...prev,
    events,
    metaEvents,
    state,
    oldestSeq,
    lastSeq,
    running: backlog.running ?? prev.running,
    hydrated: true,
    prefetchedAt: backlog.prefetchedAt ?? prev.prefetchedAt,
  };
  touch(sessionId, next);
  return next;
}

/**
 * Prefetches the tail history of a session over HTTP so clicking it renders
 * immediately with zero loading delay. Deduplicated and silently swallows errors.
 */
export function prefetchSessionHistory(
  sessionId: string,
  opts?: { updatedAt?: string; limit?: number },
): Promise<CachedSession | null> {
  if (!sessionId) return Promise.resolve(null);
  const existing = cache.get(sessionId);
  if (
    existing?.hydrated &&
    (!opts?.updatedAt || existing.prefetchedAt === opts.updatedAt)
  ) {
    return Promise.resolve(existing);
  }
  const active = inFlightPrefetch.get(sessionId);
  if (active) return active;

  const limit = opts?.limit ?? SESSION_HISTORY_PAGE_SIZE;
  const req: Promise<CachedSession | null> = Promise.resolve().then(
    async () => {
      try {
        const { data, response } = await api.GET(
          '/sessions/{sessionId}/history',
          {
            params: { path: { sessionId }, query: { limit, slim: true } },
          },
        );
        if (!response.ok || !data || inFlightPrefetch.get(sessionId) !== req)
          return null;
        const page = data as SessionHistoryPage;
        const latest = cache.get(sessionId);
        // A tail snapshot may overlap an existing compacted chunk or leave a gap.
        // The WebSocket catches up from the existing cursor instead.
        if (latest?.hydrated) {
          const updated = {
            ...latest,
            prefetchedAt: opts?.updatedAt ?? latest.prefetchedAt,
          };
          touch(sessionId, updated);
          return updated;
        }
        const next = recordSessionBacklog(sessionId, {
          events: page.events,
          oldestSeq: page.oldestSeq,
          lastSeq: page.lastSeq,
          hasMore: page.hasMore,
          metaEvents: page.metaEvents,
          running: page.running,
          prefetchedAt: opts?.updatedAt,
        });
        notify(sessionId, next);
        return next;
      } catch {
        return null;
      } finally {
        if (inFlightPrefetch.get(sessionId) === req)
          inFlightPrefetch.delete(sessionId);
      }
    },
  );

  inFlightPrefetch.set(sessionId, req);
  return req;
}

/**
 * Loads the next older page of compacted history before `oldestSeq` and merges
 * it seamlessly with any live events that arrived concurrently.
 */
export function fetchOlderSessionHistory(
  sessionId: string,
  limit = SESSION_HISTORY_PAGE_SIZE,
): Promise<CachedSession | null> {
  const current = cache.get(sessionId);
  if (!current || !current.hasMore || current.oldestSeq <= 1) {
    return Promise.resolve(null);
  }
  const active = inFlightOlder.get(sessionId);
  if (active) return active;

  const before = current.oldestSeq;
  const req: Promise<CachedSession | null> = Promise.resolve().then(
    async () => {
      try {
        const { data, response } = await api.GET(
          '/sessions/{sessionId}/history',
          {
            params: {
              path: { sessionId },
              query: { before, limit, slim: true },
            },
          },
        );
        if (!response.ok || !data || inFlightOlder.get(sessionId) !== req)
          return null;
        const page = data as SessionHistoryPage;
        // Re-read cache in case live WS events arrived while fetching.
        const latest = cache.get(sessionId);
        if (!latest) return null;
        const older = page.events.filter((e) => e.seq < latest.oldestSeq);
        const mergedEvents = appendCompactedEvents(older, latest.events);
        let state = applyEvents(initialChatState, mergedEvents);
        state = applyMetaEvents(state, latest.metaEvents);
        const lastSeq = Math.max(state.lastSeq, latest.lastSeq);
        if (lastSeq > state.lastSeq) state = { ...state, lastSeq };
        const oldestSeq =
          page.oldestSeq > 0
            ? Math.min(page.oldestSeq, latest.oldestSeq)
            : latest.oldestSeq;
        const next: CachedSession = {
          ...latest,
          events: mergedEvents,
          state,
          oldestSeq,
          lastSeq,
          hasMore: page.hasMore,
        };
        touch(sessionId, next);
        notify(sessionId, next);
        return next;
      } catch {
        return null;
      } finally {
        if (inFlightOlder.get(sessionId) === req)
          inFlightOlder.delete(sessionId);
      }
    },
  );

  inFlightOlder.set(sessionId, req);
  return req;
}
