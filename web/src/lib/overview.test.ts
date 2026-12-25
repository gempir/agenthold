import { describe, expect, it } from 'bun:test';
import { sortMachines, type OverviewMachine } from './overview';

const machine = (over: Partial<OverviewMachine>): OverviewMachine => ({
  id: 'm',
  name: 'm',
  isTemplate: false,
  owner: { id: 'u', name: 'Alice', email: 'alice@example.com', avatarUrl: '' },
  nodeId: 'local',
  nodeName: 'main',
  state: 'running',
  stateError: '',
  stateChangedAt: '2026-01-01T00:00:00Z',
  cpus: 2,
  memoryMb: 4096,
  createdAt: '2026-01-01T00:00:00Z',
  ...over,
});

describe('sortMachines', () => {
  const a = machine({
    id: 'a',
    name: 'alpha',
    usage: { sampledAt: 'x', cpuPercent: 10 },
  });
  const b = machine({
    id: 'b',
    name: 'Bravo',
    usage: { sampledAt: 'x', cpuPercent: 80 },
  });
  const c = machine({ id: 'c', name: 'charlie' });
  it('puts machines without a value last in both directions', () => {
    expect(sortMachines([c, a, b], 'cpu', 'asc').map((m) => m.id)).toEqual([
      'a',
      'b',
      'c',
    ]);
    expect(sortMachines([c, a, b], 'cpu', 'desc').map((m) => m.id)).toEqual([
      'b',
      'a',
      'c',
    ]);
  });
});
