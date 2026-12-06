import { describe, expect, it } from 'bun:test';
import { mockApi } from '@/test-utils';
import type { SessionEvent } from './session';
import {
  clearSessionCache,
  fetchOlderSessionHistory,
  getCachedSession,
  invalidateSessionCache,
  prefetchSessionHistory,
  recordSessionBacklog,
  recordSessionEvent,
} from './sessionCache';

const ev = (
  seq: number,
  type: SessionEvent['type'],
  data: Record<string, unknown>,
): SessionEvent => ({
  seq,
  at: '2030-01-01T00:00:00Z',
  type,
  data,
});

const chunk = (seq: number, text: string) =>
  ev(seq, 'update', {
    sessionUpdate: 'agent_message_chunk',
    content: { type: 'text', text },
  });

describe('sessionCache', () => {
  it('records tail backlogs, compacts live chunks, and handles incremental catch-up', () => {
    clearSessionCache();
    const s1 = recordSessionBacklog('s1', {
      events: [
        ev(10, 'prompt', { text: 'hello' }),
        chunk(11, 'Hi '),
        chunk(12, 'there'),
      ],
      oldestSeq: 10,
      lastSeq: 12,
      hasMore: true,
      metaEvents: [
        ev(1, 'update', {
          sessionUpdate: 'available_commands_update',
          availableCommands: [{ name: 'compact', description: 'Compact' }],
        }),
      ],
      running: false,
    });
    expect(s1.hydrated).toBe(true);
    expect(s1.oldestSeq).toBe(10);
    expect(s1.lastSeq).toBe(12);
    expect(s1.hasMore).toBe(true);
    expect(s1.events).toHaveLength(2);
    expect(s1.state.commands?.list.map((c) => c.name)).toEqual(['compact']);
    expect(s1.state.items).toHaveLength(2);

    // Live chunk coalesces in events list and updates ChatState.
    const s2 = recordSessionEvent('s1', chunk(13, '!'));
    expect(s2.lastSeq).toBe(13);
    expect(s2.events).toHaveLength(2);
    expect(s2.state.items[1]).toMatchObject({ kind: 'agent', text: 'Hi there!' });

    // Incremental catch-up ignores duplicate seq <= 13 and applies seq > 13.
    const s3 = recordSessionBacklog('s1', {
      events: [chunk(13, '!'), ev(14, 'turn_end', { stopReason: 'end_turn' })],
      lastSeq: 14,
    });
    expect(s3.lastSeq).toBe(14);
    expect(s3.hasMore).toBe(true);
    expect(s3.oldestSeq).toBe(10);
    expect(s3.state.items).toHaveLength(3);
  });

  it('prefetches history once and does not overwrite newer live state', async () => {
    clearSessionCache();
    const { calls } = mockApi({
      'GET /sessions/s2/history?limit=80': {
        events: [ev(5, 'prompt', { text: 'from prefetch' })],
        oldestSeq: 5,
        lastSeq: 5,
        hasMore: false,
        running: false,
      },
    });
    const [a, b] = await Promise.all([
      prefetchSessionHistory('s2', { updatedAt: 't1' }),
      prefetchSessionHistory('s2', { updatedAt: 't1' }),
    ]);
    expect(calls).toHaveLength(1);
    expect(a?.lastSeq).toBe(5);
    expect(b?.lastSeq).toBe(5);

    // Already warm for the same updatedAt: no second network call.
    await prefetchSessionHistory('s2', { updatedAt: 't1' });
    expect(calls).toHaveLength(1);

    // Live event advances cache beyond prefetch snapshot.
    recordSessionEvent('s2', ev(6, 'prompt', { text: 'live newer' }));
    await prefetchSessionHistory('s2', { updatedAt: 't2' });
    expect(getCachedSession('s2')?.lastSeq).toBe(6);

    invalidateSessionCache('s2');
    expect(getCachedSession('s2')).toBeUndefined();
  });

  it('prepends older history pages while preserving concurrently arriving live events', async () => {
    clearSessionCache();
    recordSessionBacklog('s3', {
      events: [
        ev(10, 'prompt', { text: 'turn 2' }),
        chunk(11, 'answer 2'),
      ],
      oldestSeq: 10,
      lastSeq: 11,
      hasMore: true,
    });

    mockApi({
      'GET /sessions/s3/history?before=10&limit=80': () => {
        // Simulate a live event arriving while the HTTP page is in flight!
        recordSessionEvent('s3', chunk(12, ' (live)'));
        return {
          body: {
            events: [
              ev(1, 'prompt', { text: 'turn 1' }),
              chunk(2, 'answer 1'),
            ],
            oldestSeq: 1,
            lastSeq: 2,
            hasMore: false,
            running: false,
          },
        };
      },
    });

    const merged = await fetchOlderSessionHistory('s3');
    expect(merged).not.toBeNull();
    expect(merged!.oldestSeq).toBe(1);
    expect(merged!.lastSeq).toBe(12);
    expect(merged!.hasMore).toBe(false);
    expect(
      merged!.state.items.map((i) => ('text' in i ? i.text : i.kind)),
    ).toEqual(['turn 1', 'answer 1', 'turn 2', 'answer 2 (live)']);
  });
});
