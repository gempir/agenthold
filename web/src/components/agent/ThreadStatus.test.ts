import { describe, expect, test } from 'bun:test';
import type { Session } from '@/api/queries';
import { elapsed, threadStatus } from './ThreadStatus';

const s = (over: Partial<Session> = {}): Session => ({
  id: 's1',
  agentId: 'a1',
  title: 't',
  running: false,
  createdBy: { id: 'u1', name: 'A', email: '', avatarUrl: '' },
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});
const running = { state: 'running' as const };

describe('threadStatus', () => {
  test('names what the thread is doing', () => {
    expect(threadStatus(s({ running: true }), running)).toBe('thinking');
    expect(
      threadStatus(
        s({
          running: true,
          retry: { attempt: 1, maxAttempts: 3, status: 'waiting' },
        }),
        running,
      ),
    ).toBe('retrying');
    expect(
      threadStatus(s({ running: true, awaitingPermission: true }), running),
    ).toBe('approval');
    expect(
      threadStatus(
        s({
          backgroundTasks: [
            { description: 'gh pr checks', startedAt: '2030-01-01T00:00:00Z' },
          ],
        }),
        running,
      ),
    ).toBe('background');
    expect(threadStatus(s({ lastTurnFailed: true }), running)).toBe('failed');
    expect(
      threadStatus(s({ settledAt: '2030-01-01T00:00:00Z' }), running),
    ).toBe('settled');
    expect(threadStatus(s({ snoozed: true }), running)).toBe('snoozed');
    expect(threadStatus(s(), { state: 'sleeping' })).toBe('idle');
    expect(threadStatus(s(), running)).toBe('waiting');
  });
});

describe('elapsed', () => {
  const at = Date.parse('2030-01-01T00:00:00Z');
  test('reads like a stopwatch', () => {
    expect(elapsed('2030-01-01T00:00:00Z', at + 40_000)).toBe('40s');
    expect(elapsed('2030-01-01T00:00:00Z', at + 2 * 60_000)).toBe('2m');
    expect(elapsed('2030-01-01T00:00:00Z', at + 65 * 60_000)).toBe('1h 5m');
    expect(elapsed('2030-01-01T00:00:00Z', at + 2 * 3_600_000)).toBe('2h');
  });
});
