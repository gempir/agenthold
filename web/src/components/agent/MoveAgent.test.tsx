import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { expect, it } from 'bun:test';
import type { Agent, AgentMove } from '@/api/queries';
import { mockApi } from '@/test-utils';
import { MoveAgent } from './MoveAgent';

const user = { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' };
const agent: Agent = {
  id: 'a1',
  name: 'builder',
  owner: user,
  harness: 'claude-code',
  harnesses: ['claude-code'],
  model: '',
  modelOptions: {},
  permissionPolicy: 'ask',
  executorEnabled: true,
  executorApprovalMode: 'model',
  credentialsInSandbox: false,
  login: { source: 'sandbox', connected: false, mine: false },
  cpus: 2,
  memoryMb: 2048,
  idleMinutes: 15,
  state: 'sleeping',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  isTemplate: false,
  role: 'owner',
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  nodeId: 'local',
  nodeName: 'scarif',
  nodeArch: 'arm64',
  diskBytes: 3 * 1024 ** 3,
};
const nodes = [
  { id: 'local', name: 'scarif', online: true, local: true, agents: 1 },
  {
    id: 'node_k',
    name: 'korriban',
    online: true,
    local: false,
    agents: 0,
    arch: 'amd64',
    availableMemoryBytes: 40 * 1024 ** 3,
  },
  { id: 'node_o', name: 'offline-box', online: false, local: false, agents: 0 },
];
const move = (over: Partial<AgentMove> = {}): AgentMove => ({
  id: 'mv1',
  agentId: 'a1',
  fromNodeId: 'local',
  fromNodeName: 'scarif',
  toNodeId: 'node_k',
  toNodeName: 'korriban',
  state: 'copying',
  doneBytes: 1024 ** 3,
  totalBytes: 2 * 1024 ** 3,
  bytesPerSecond: 100 * 1024 ** 2,
  wasRunning: false,
  startedAt: '2030-01-01T00:00:00Z',
  ...over,
});

function renderCard() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MoveAgent agent={agent} />
    </QueryClientProvider>,
  );
}

it('is hidden from users who are not admins', async () => {
  const { calls } = mockApi({ 'GET /me': { user, admin: false } });
  renderCard();
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'GET /me')).toBe(true),
  );
  expect(screen.queryByText('Move to another node')).toBeNull();
});

it('moves the agent to the chosen node and follows the copy', async () => {
  let current: AgentMove | null = null;
  const { calls } = mockApi({
    'GET /me': { user, admin: true },
    'GET /nodes': nodes,
    'GET /agents/a1/move': () =>
      current
        ? { body: current }
        : { status: 404, body: { error: 'not found' } },
    'POST /agents/a1/move': () => {
      current = move();
      return { status: 202, body: current };
    },
    'DELETE /agents/a1/move': () => {
      current = move({ state: 'canceled', finishedAt: '2030-01-01T00:01:00Z' });
      return { status: 204 };
    },
  });
  renderCard();
  expect(await screen.findByText('Move to another node')).toBeVisible();
  expect(screen.getByText(/scarif · arm64 · 3\.0 GiB disk/)).toBeVisible();
  const select = screen.getByRole('combobox', { name: 'Target node' });
  expect(
    screen.getByRole('option', { name: /offline-box · offline/ }),
  ).toBeDisabled();
  // The node it is on is not offered.
  expect(screen.queryByRole('option', { name: /^scarif/ })).toBeNull();
  await userEvent.selectOptions(select, 'node_k');
  await userEvent.click(screen.getByRole('button', { name: 'Move' }));
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'POST /agents/a1/move')?.body).toEqual({
      nodeId: 'node_k',
    }),
  );
  expect(await screen.findByText(/Copying the home disk/)).toBeVisible();
  expect(screen.getByRole('progressbar')).toHaveAttribute(
    'aria-valuenow',
    '50',
  );
  expect(
    screen.getByText(/1\.0 GiB of 2\.0 GiB · 100 MiB\/s · ~10s left/),
  ).toBeVisible();
  await userEvent.click(screen.getByRole('button', { name: 'Cancel move' }));
  expect(await screen.findByText('Move cancelled')).toBeVisible();
  expect(screen.getByRole('button', { name: 'Move' })).toBeVisible();
});

it('shows why a move failed', async () => {
  mockApi({
    'GET /me': { user, admin: true },
    'GET /nodes': nodes,
    'GET /agents/a1/move': move({
      state: 'failed',
      error: 'node korriban is offline',
    }),
  });
  renderCard();
  expect(await screen.findByText('Move failed')).toBeVisible();
  expect(screen.getByText('node korriban is offline')).toBeVisible();
});
