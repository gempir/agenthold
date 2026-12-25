import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const alice = {
  id: 'u1',
  name: 'Alice',
  email: 'a@example.com',
  avatarUrl: '',
};
const bob = { id: 'u2', name: 'Bob', email: 'bob@example.com', avatarUrl: '' };
const admin = { admin: true, user: alice };

const machine = (over: Record<string, unknown>) => ({
  id: 'm',
  name: 'm',
  isTemplate: false,
  owner: alice,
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

const overview = {
  generatedAt: '2026-01-01T00:00:00Z',
  nodes: [
    {
      id: 'local',
      name: 'main',
      online: true,
      local: true,
      version: 'v1.2.3',
      cpus: 8,
      memoryTotalBytes: 16 * 1024 ** 3,
      diskAllocatedBytes: 3 * 1024 ** 3,
      freeDiskBytes: 100 * 1024 ** 3,
      allocated: { machines: 3, cpus: 5, memoryMb: 10240 },
      running: { machines: 2, cpus: 3, memoryMb: 6144 },
    },
    {
      id: 'n2',
      name: 'edge',
      online: false,
      local: false,
      cpus: 4,
      lastSeen: '2025-12-31T00:00:00Z',
      allocated: { machines: 1, cpus: 2, memoryMb: 2048 },
      running: { machines: 0, cpus: 0, memoryMb: 0 },
    },
  ],
  machines: [
    machine({
      id: 'a1',
      name: 'builder',
      harness: 'claude-code',
      model: 'opus',
      usage: {
        sampledAt: '2026-01-01T00:00:00Z',
        cpuPercent: 42,
        memUsedBytes: 1024 ** 3,
        memTotalBytes: 4 * 1024 ** 3,
        homeUsedBytes: 2 * 1024 ** 3,
        homeTotalBytes: 10 * 1024 ** 3,
      },
    }),
    machine({
      id: 'p1',
      name: 'site',
      owner: bob,
      memoryMb: 1024,
      cpus: 1,
      state: 'running',
      usageReason: 'timeout',
    }),
    machine({
      id: 'z1',
      name: 'napper',
      owner: bob,
      state: 'sleeping',
      memoryMb: 2048,
    }),
    machine({
      id: 'e1',
      name: 'remote-one',
      nodeId: 'n2',
      nodeName: 'edge',
      state: 'unreachable',
      usageReason: 'node_offline',
    }),
  ],
  totals: {
    machines: 4,
    byState: { running: 2, sleeping: 1, unreachable: 1 },
    allocated: { machines: 4, cpus: 7, memoryMb: 12288 },
    running: { machines: 2, cpus: 3, memoryMb: 6144 },
  },
};

const names = () =>
  within(screen.getByRole('region', { name: 'Machines' }))
    .getAllByRole('row')
    .slice(1)
    .map((r) => within(r).getAllByRole('cell')[0].textContent ?? '');

it('sorts and filters machines', async () => {
  mockApi({
    'GET /me': admin,
    'GET /admin/overview': overview,
    'GET /agents': [],
  });
  renderApp('/overview');
  await screen.findByRole('region', { name: 'Machines' });
  expect(names().map((n) => n.split(/claude/)[0])).toEqual([
    'builder',
    'napper',
    'remote-one',
    'site',
  ]);

  await userEvent.click(screen.getByRole('button', { name: /^Machine/ }));
  expect(names()[0]).toMatch(/^site/);
  await userEvent.click(screen.getByRole('button', { name: /^CPU/ }));
  expect(names()[0]).toMatch(/^builder/);

  await userEvent.type(screen.getByLabelText('Filter by name or owner'), 'bob');
  expect(names()).toHaveLength(2);
  await userEvent.selectOptions(screen.getByLabelText('State'), 'sleeping');
  expect(names()).toEqual(['napper']);
});

it('tells non-admins they cannot see it, without asking for data', async () => {
  const api = mockApi({
    'GET /me': { ...admin, admin: false },
    'GET /agents': [],
  });
  renderApp('/overview');
  expect(
    await screen.findByText('Only admins can see the overview.'),
  ).toBeVisible();
  expect(api.calls.some((c) => c.key === 'GET /admin/overview')).toBe(false);
  expect(screen.queryByRole('link', { name: 'Overview' })).toBeNull();
});
