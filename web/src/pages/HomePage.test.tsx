import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const user = { id: 'me', name: 'Alice', email: 'alice@example.com' };
const agent = (id: string, state: string) => ({
  id,
  name: id,
  state,
  owner: user,
  role: 'owner',
  createdAt: '2026-03-01',
});
const thread = (agentId: string, title: string, updatedAt: string) => ({
  agentId,
  title,
  id: title,
  createdBy: user,
  createdAt: updatedAt,
  updatedAt,
});

async function home() {
  mockApi({
    'GET /me': { user, role: 'user' },
    'GET /harnesses': [],
    'GET /agents': [
      agent('builder', 'running'),
      agent('review', 'sleeping'),
      agent('lab', 'unreachable'),
      agent('idle', 'running'),
    ],
    'GET /agents/builder/sessions': [
      thread('builder', 'Plan', '2026-03-01'),
      { ...thread('builder', 'Ship', '2026-03-03'), running: true },
    ],
    'GET /agents/review/sessions': [
      {
        ...thread('review', 'Check', '2026-03-04'),
        settledAt: '2026-03-04',
        origin: { agentId: 'builder', agentName: 'builder', sessionId: 'Plan' },
      },
    ],
    'GET /agents/lab/sessions': [thread('lab', 'Experiment', '2026-03-02')],
    'GET /agents/idle/sessions': [],
  });
  renderApp('/');
  const main = within(await screen.findByRole('main'));
  await main.findByText('Check');
  return main;
}

it('groups cross-agent work by recent activity and keeps matching children when filtering', async () => {
  const main = await home();
  const filters = within(main.getByRole('group', { name: 'Filter threads' }));
  const links = () =>
    within(main.getByRole('list', { name: 'Agent threads' }))
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'));
  expect(links()).toEqual([
    '/a/builder?s=Plan',
    '/a/review?s=Check',
    '/a/builder?s=Ship',
    '/a/lab?s=Experiment',
  ]);
  await userEvent.click(filters.getByRole('button', { name: /^Settled/ }));
  await waitFor(() => expect(links()).toEqual(['/a/review?s=Check']));
  await userEvent.click(filters.getByRole('button', { name: /^Working/ }));
  await waitFor(() => expect(links()).toEqual(['/a/builder?s=Ship']));
  await userEvent.click(filters.getByRole('button', { name: /^Open/ }));
  await waitFor(() => expect(links()).toHaveLength(3));
  expect(main.queryByText('Check')).toBeNull();
});

it('selects an agent, including one without threads, and combines visibility filters', async () => {
  const main = await home();
  await userEvent.click(main.getByRole('button', { name: /idle/ }));
  expect(await main.findByText('No threads yet.')).toBeVisible();
  expect(main.getByRole('link', { name: 'New thread' })).toHaveAttribute(
    'href',
    '/new?agent=idle',
  );
  await userEvent.click(main.getByRole('button', { name: /review/ }));
  expect(await main.findByText('Check')).toBeVisible();
  expect(main.queryByText('Ship')).toBeNull();
  await userEvent.click(main.getByRole('button', { name: /Agent filters/ }));
  await userEvent.click(
    main.getByRole('menuitemcheckbox', { name: 'Hide sleeping' }),
  );
  expect(await main.findByText('Ship')).toBeVisible();
  expect(main.queryByText('Check')).toBeNull();
  expect(main.queryByRole('button', { name: /review/ })).toBeNull();
  await userEvent.click(
    main.getByRole('menuitemcheckbox', { name: 'Hide offline' }),
  );
  await waitFor(() => expect(main.queryByText('Experiment')).toBeNull());
  expect(main.queryByRole('button', { name: /lab/ })).toBeNull();
  expect(main.queryByText('Check')).toBeNull();
  await userEvent.click(
    main.getByRole('menuitemcheckbox', { name: 'Hide sleeping' }),
  );
  expect(await main.findByText('Check')).toBeVisible();
  expect(main.queryByText('Experiment')).toBeNull();
});
