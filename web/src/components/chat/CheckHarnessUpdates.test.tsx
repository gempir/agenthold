import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import type { Agent } from '@/api/queries';
import { CheckHarnessUpdates } from '@/components/chat/CheckHarnessUpdates';
import { mockApi } from '@/test-utils';

const agent = (role: Agent['role']) =>
  ({ id: 'a1', name: 'a', role, isTemplate: false }) as Agent;

function renderButton() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <CheckHarnessUpdates agentId="a1" />
    </QueryClientProvider>,
  );
}

const row = (over: object) => ({
  harness: 'claude-code',
  name: 'Claude Code',
  managed: true,
  running: true,
  version: '2.1.330',
  latest: '2.1.330',
  updateAvailable: false,
  ...over,
});

it('shows each harness with its new version, and Update all installs them', async () => {
  const { calls } = mockApi({
    'GET /agents/a1': agent('owner'),
    'GET /agents/a1/harnesses/update': {
      harnesses: [
        row({ latest: '2.1.355', updateAvailable: true }),
        row({
          harness: 'codex',
          name: 'Codex',
          version: '0.171.0',
          latest: '0.171.0',
        }),
      ],
    },
    'POST /agents/a1/harnesses/update': {
      harnesses: [
        {
          harness: 'claude-code',
          name: 'Claude Code',
          managed: true,
          before: '2.1.330',
          after: '2.1.355',
          restarted: true,
        },
      ],
    },
  });
  renderButton();
  await userEvent.click(
    await screen.findByRole('button', { name: 'Check for harness updates' }),
  );
  expect(await screen.findByText(/2\.1\.330 → 2\.1\.355/)).toBeTruthy();
  expect(screen.getByText(/up to date \(0\.171\.0\)/)).toBeTruthy();
  // Checking changed nothing.
  expect(calls.some((c) => c.key === 'POST /agents/a1/harnesses/update')).toBe(
    false,
  );
  await userEvent.click(screen.getByRole('button', { name: 'Update all' }));
  expect(await screen.findByText('Updated.')).toBeTruthy();
  expect(
    calls.filter((c) => c.key === 'POST /agents/a1/harnesses/update'),
  ).toHaveLength(1);
});

it('has nothing to update when every harness is current', async () => {
  mockApi({
    'GET /agents/a1': agent('owner'),
    'GET /agents/a1/harnesses/update': { harnesses: [row({})] },
  });
  renderButton();
  await userEvent.click(
    await screen.findByRole('button', { name: 'Check for harness updates' }),
  );
  expect(await screen.findByText(/up to date \(2\.1\.330\)/)).toBeTruthy();
  expect(
    (screen.getByRole('button', { name: 'Update all' }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
});

it('is only offered to the owner', async () => {
  mockApi({ 'GET /agents/a1': agent('shared') });
  renderButton();
  await new Promise((r) => setTimeout(r, 50));
  expect(
    screen.queryByRole('button', { name: 'Check for harness updates' }),
  ).toBeNull();
});
