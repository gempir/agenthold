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

it('lists threads under their agent, with no page titles or create buttons', async () => {
  const main = await home();
  expect(main.queryByRole('heading', { name: 'Agents' })).toBeNull();
  expect(main.queryByRole('heading', { name: 'Threads' })).toBeNull();
  expect(main.queryByRole('link', { name: 'New thread' })).toBeNull();
  expect(main.queryByRole('button', { name: 'New agent' })).toBeNull();
  const links = () =>
    main
      .getAllByRole('list', { name: 'Agent threads' })
      .flatMap((l) => within(l).getAllByRole('link'))
      .map((a) => a.getAttribute('href'));
  expect(links()).toEqual([
    '/a/builder?s=Ship',
    '/a/builder?s=Plan',
    '/a/lab?s=Experiment',
    '/a/review?s=Check',
  ]);
});

it('filters threads and agents from one menu', async () => {
  const main = await home();
  await userEvent.click(main.getByRole('button', { name: 'Filters' }));
  await userEvent.click(
    main.getByRole('menuitemradio', { name: 'Settled threads' }),
  );
  await waitFor(() => expect(main.queryByText('Ship')).toBeNull());
  expect(main.getByText('Check')).toBeVisible();
  await userEvent.click(main.getByRole('button', { name: /^Filters/ }));
  await userEvent.click(
    main.getByRole('menuitemradio', { name: 'All threads' }),
  );
  await userEvent.click(main.getByRole('button', { name: /^Filters/ }));
  await userEvent.click(
    main.getByRole('menuitemcheckbox', { name: 'Hide sleeping' }),
  );
  await waitFor(() => expect(main.queryByText('Check')).toBeNull());
  expect(main.getByText('Ship')).toBeVisible();
});
