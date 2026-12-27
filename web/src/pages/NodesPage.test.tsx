import { stubGlobal } from '@/test-setup';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const admin = {
  admin: true,
  user: { id: 'u1', name: 'Alice', email: 'a@example.com', avatarUrl: '' },
};

it('creates a join token and shows the command once', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /nodes': [],
    'POST /nodes/join-tokens': () => ({
      status: 201,
      body: {
        token: 'ahnode1_abc',
        expiresAt: '2030-01-01T00:00:00Z',
        command: 'agenthold node --join ahnode1_abc',
      },
    }),
  });
  renderApp('/settings/nodes');
  await userEvent.type(
    await screen.findByLabelText('Name (optional)'),
    'edge-1',
  );
  await userEvent.click(
    screen.getByRole('button', { name: 'Create join token' }),
  );
  expect(
    await screen.findByText('agenthold node --join ahnode1_abc'),
  ).toBeVisible();
  expect(
    api.calls.find((c) => c.key === 'POST /nodes/join-tokens')?.body,
  ).toEqual({
    name: 'edge-1',
  });
});

it('forgets an offline node with agents only after confirmation', async () => {
  stubGlobal('confirm', () => true);
  const api = mockApi({
    'GET /me': admin,
    'GET /nodes': [
      { id: 'node_1', name: 'Gone', online: false, local: false, agents: 3 },
      { id: 'node_2', name: 'Busy', online: true, local: false, agents: 1 },
    ],
    'DELETE /nodes/node_1': () => ({ status: 204 }),
  });
  renderApp('/settings/nodes');
  const list = await screen.findByRole('list', { name: 'Nodes' });
  const [gone, busy] = within(list).getAllByRole('listitem');
  expect(within(busy).getByRole('button', { name: 'Remove' })).toBeDisabled();
  await userEvent.click(
    within(gone).getByRole('button', { name: 'Forget node and its agents' }),
  );
  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'DELETE /nodes/node_1')).toBe(true),
  );
});

it('shows shared node cache usage and clears full or single ecosystem cache', async () => {
  stubGlobal('confirm', () => true);
  const gib = 1024 ** 3;
  const api = mockApi({
    'GET /me': admin,
    'GET /nodes': [
      {
        id: 'local',
        name: 'main',
        online: true,
        local: true,
        agents: 2,
        cache: {
          enabled: true,
          budgetBytes: 20 * gib,
          usedBytes: 3 * gib,
          entryCount: 120,
          hits: 80,
          misses: 20,
          byEcosystem: {
            go: { usedBytes: 2 * gib, entryCount: 80 },
            python: { usedBytes: 1 * gib, entryCount: 40 },
          },
        },
      },
      {
        id: 'node_off',
        name: 'offline-box',
        online: false,
        local: false,
        agents: 0,
        cache: {
          enabled: true,
          budgetBytes: 20 * gib,
          usedBytes: 1 * gib,
          entryCount: 10,
          hits: 5,
          misses: 5,
        },
      },
    ],
    'DELETE /nodes/local/cache?ecosystem=go': () => ({
      status: 200,
      body: {
        freedBytes: 2 * gib,
        removedEntries: 80,
        cache: {
          enabled: true,
          budgetBytes: 20 * gib,
          usedBytes: 1 * gib,
          entryCount: 40,
          hits: 80,
          misses: 20,
          byEcosystem: {
            python: { usedBytes: 1 * gib, entryCount: 40 },
          },
        },
      },
    }),
    'DELETE /nodes/local/cache': () => ({
      status: 200,
      body: {
        freedBytes: 3 * gib,
        removedEntries: 120,
        cache: {
          enabled: true,
          budgetBytes: 20 * gib,
          usedBytes: 0,
          entryCount: 0,
          hits: 0,
          misses: 0,
        },
      },
    }),
  });

  renderApp('/settings/nodes');
  const list = await screen.findByRole('list', { name: 'Nodes' });
  const [mainItem, offlineItem] = within(list).getAllByRole('listitem');

  expect(within(mainItem).getByText(/3\.0 GiB of 20 GiB/)).toBeVisible();
  expect(within(mainItem).getByText(/80% hit rate/)).toBeVisible();
  expect(
    within(offlineItem).getByRole('button', { name: 'Clear cache' }),
  ).toBeDisabled();

  // Clear just Go cache.
  await userEvent.click(
    within(mainItem).getByRole('button', { name: 'Clear Go cache on main' }),
  );
  await waitFor(() =>
    expect(
      api.calls.some((c) => c.key === 'DELETE /nodes/local/cache?ecosystem=go'),
    ).toBe(true),
  );
  expect(
    await screen.findByText(
      /Cleared 2\.0 GiB \(80 entries\) from main's Go cache/,
    ),
  ).toBeVisible();

  // Clear entire node cache.
  await userEvent.click(
    within(mainItem).getByRole('button', { name: 'Clear cache' }),
  );
  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'DELETE /nodes/local/cache')).toBe(
      true,
    ),
  );
});
