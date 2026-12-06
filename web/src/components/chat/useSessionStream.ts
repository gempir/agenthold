import { useCallback, useEffect, useRef, useState } from 'react';
import type { GuestRequest, SessionReviewComment } from '@/api/queries';
import {
  backoffMs,
  parseStreamMessage,
  sessionStreamUrl,
  type QueuedMessage,
  type Viewer,
  type ViewerActivity,
} from '@/lib/session';
import {
  createEmptyCachedSession,
  fetchOlderSessionHistory,
  getCachedSession,
  invalidateSessionCache,
  recordSessionBacklog,
  recordSessionEvent,
  recordSessionStatus,
  SESSION_HISTORY_PAGE_SIZE,
  subscribeSessionCache,
  type CachedSession,
} from '@/lib/sessionCache';

export type SessionStreamCallbacks = {
  onTurnEnd?: () => void;
  onRetry?: () => void;
  onGuestRequest?: (req: GuestRequest) => void;
  onReviewCommentsUpdated?: (comments: SessionReviewComment[]) => void;
};

/**
 * Streams a session's events over a WebSocket, initializing synchronously from
 * the in-memory session cache when available, requesting a compacted tail on
 * cold opens, and reconnecting with backoff from the last seq seen.
 */
export function useSessionStream(
  sessionId: string,
  initialRunning: boolean,
  onQueueUpdated?: (messages: QueuedMessage[]) => void,
  callbacks?: SessionStreamCallbacks,
) {
  const [snap, setSnap] = useState<CachedSession>(
    () =>
      getCachedSession(sessionId) ?? createEmptyCachedSession(initialRunning),
  );
  const [connected, setConnected] = useState(false);
  const [viewers, setViewers] = useState<Viewer[]>([]);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);
  const wsRef = useRef<WebSocket | null>(null);
  const loadingOlderRef = useRef(false);
  const initialRunningRef = useRef(initialRunning);
  const queueHandler = useRef(onQueueUpdated);
  const turnEndHandler = useRef(callbacks?.onTurnEnd);
  const retryHandler = useRef(callbacks?.onRetry);
  const guestHandler = useRef(callbacks?.onGuestRequest);
  const reviewHandler = useRef(callbacks?.onReviewCommentsUpdated);
  useEffect(() => {
    initialRunningRef.current = initialRunning;
    queueHandler.current = onQueueUpdated;
    turnEndHandler.current = callbacks?.onTurnEnd;
    retryHandler.current = callbacks?.onRetry;
    guestHandler.current = callbacks?.onGuestRequest;
    reviewHandler.current = callbacks?.onReviewCommentsUpdated;
  }, [
    initialRunning,
    onQueueUpdated,
    callbacks?.onTurnEnd,
    callbacks?.onRetry,
    callbacks?.onGuestRequest,
    callbacks?.onReviewCommentsUpdated,
  ]);

  const reload = useCallback(() => {
    invalidateSessionCache(sessionId);
    setReloadNonce((n) => n + 1);
  }, [sessionId]);

  const loadOlder = useCallback(
    async (onBeforePrepend?: () => void): Promise<boolean> => {
      if (loadingOlderRef.current) return false;
      const current = getCachedSession(sessionId);
      if (!current || !current.hasMore || current.oldestSeq <= 1) return false;
      loadingOlderRef.current = true;
      setLoadingOlder(true);
      try {
        const next = await fetchOlderSessionHistory(
          sessionId,
          SESSION_HISTORY_PAGE_SIZE,
        );
        if (next) {
          onBeforePrepend?.();
          setSnap(next);
          return true;
        }
        return false;
      } finally {
        loadingOlderRef.current = false;
        setLoadingOlder(false);
      }
    },
    [sessionId],
  );

  const sendPresence = useCallback((activity: ViewerActivity) => {
    const sock = wsRef.current;
    if (sock && typeof sock.send === 'function') {
      try {
        if (sock.readyState === undefined || sock.readyState === 1) {
          sock.send(JSON.stringify({ type: 'presence_update', activity }));
        }
      } catch {
        // ignore if socket is closing
      }
    }
  }, []);

  useEffect(() => {
    const cached = getCachedSession(sessionId);
    const initial =
      cached ?? createEmptyCachedSession(initialRunningRef.current);
    setSnap(initial);
    setLoadingOlder(false);
    loadingOlderRef.current = false;

    let cancelled = false;
    let ws: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;
    let lastSeq = initial.lastSeq;

    // If a hover/background prefetch completes while the WS is still handshaking,
    // display the prefetched tail immediately.
    const unsubCache = subscribeSessionCache(sessionId, (next) => {
      if (cancelled) return;
      if (next.lastSeq > lastSeq) lastSeq = next.lastSeq;
      setSnap(next);
    });

    const connect = () => {
      if (cancelled) return;
      const requestedAfter = lastSeq;
      const sock = new WebSocket(
        sessionStreamUrl(globalThis.location, sessionId, requestedAfter, {
          batch: true,
          tail: SESSION_HISTORY_PAGE_SIZE,
        }),
      );
      ws = sock;
      wsRef.current = sock;
      sock.onopen = () => {
        attempt = 0;
        setConnected(true);
      };
      sock.onmessage = (e: MessageEvent) => {
        if (cancelled || ws !== sock || typeof e.data !== 'string') return;
        const m = parseStreamMessage(e.data);
        if (!m) return;
        if (m.type === 'status') {
          const next = recordSessionStatus(sessionId, m.running);
          setSnap(next);
        } else if (m.type === 'presence') {
          setViewers(m.viewers);
        } else if (m.type === 'queue_updated') {
          queueHandler.current?.(m.messages);
        } else if (m.type === 'guest_request') {
          guestHandler.current?.(m.request);
        } else if (m.type === 'review_comments_updated') {
          reviewHandler.current?.(m.comments);
        } else if (m.type === 'backlog') {
          // A prefetch can land during a cold handshake. Resume from its cursor
          // so an overlapping compacted chunk is never appended twice.
          if (requestedAfter === 0 && lastSeq > 0) {
            sock.onclose = null;
            sock.close();
            connect();
            return;
          }
          const next = recordSessionBacklog(
            sessionId,
            m,
            initialRunningRef.current,
          );
          if (next.lastSeq > lastSeq) lastSeq = next.lastSeq;
          setSnap(next);
        } else {
          if (m.event.seq > lastSeq) lastSeq = m.event.seq;
          const next = recordSessionEvent(
            sessionId,
            m.event,
            initialRunningRef.current,
          );
          setSnap(next);
          if (m.event.type === 'turn_end') turnEndHandler.current?.();
          if (m.event.type === 'retry') retryHandler.current?.();
        }
      };
      sock.onclose = () => {
        if (cancelled) return;
        if (wsRef.current === sock) wsRef.current = null;
        setConnected(false);
        setViewers([]);
        timer = setTimeout(connect, backoffMs(attempt++));
      };
    };
    connect();

    return () => {
      cancelled = true;
      unsubCache();
      clearTimeout(timer);
      if (wsRef.current === ws) wsRef.current = null;
      ws?.close();
      setViewers([]);
    };
  }, [sessionId, reloadNonce]);

  return {
    state: snap.state,
    running: snap.running,
    connected,
    hydrated: snap.hydrated,
    hasMore: snap.hasMore,
    loadingOlder,
    loadOlder,
    viewers,
    reload,
    sendPresence,
  };
}
