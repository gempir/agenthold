import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

it('shows debounced message snippets and closes with Escape', async () => {
  mockApi({
    'GET /me': {
      user: { id: 'u1', name: 'Alice', email: 'a@x.io' },
      role: 'user',
    },
    'GET /agents': [],
    'GET /apps': [],
    'GET /projects': [],
    'GET /sessions/search': [
      {
        session: { id: 's1', agentId: 'a1', title: 'Found thread' },
        matchField: 'message',
        snippet: 'The hidden message needle',
      },
    ],
  });
  renderApp('/projects');
  await screen.findByRole('heading', { name: 'Projects' });
  await userEvent.keyboard('{Control>}k{/Control}');
  const dialog = await screen.findByRole('dialog', { name: 'Command palette' });
  await userEvent.type(within(dialog).getByRole('combobox'), 'needle');
  const hit = await within(dialog).findByRole('option', {
    name: /The hidden message needle/,
  });
  // The match is marked.
  expect(within(hit).getByText('needle', { selector: 'mark' })).toBeVisible();
  await userEvent.keyboard('{Escape}');
  expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull();
});

it('opens a content hit at its event and labels tool calls', async () => {
  mockApi({
    'GET /me': {
      user: { id: 'u1', name: 'Alice', email: 'a@x.io' },
      role: 'user',
    },
    'GET /agents': [],
    'GET /apps': [],
    'GET /projects': [],
    'GET /sessions/search': [
      {
        session: {
          id: 's1',
          agentId: 'a1',
          title: 'Login work',
          updatedAt: '2030-01-01T00:00:00Z',
        },
        matchField: 'tool',
        snippet: 'Edit web/src/login.ts',
        matchSeq: 42,
      },
    ],
  });
  const { router } = renderApp('/projects');
  await screen.findByRole('heading', { name: 'Projects' });
  await userEvent.keyboard('{Control>}k{/Control}');
  const dialog = await screen.findByRole('dialog', { name: 'Command palette' });
  await userEvent.type(within(dialog).getByRole('combobox'), 'login.ts');
  const hit = await within(dialog).findByRole('option', {
    name: /Login work/,
  });
  expect(hit).toHaveTextContent('tool call');
  expect(within(dialog).getByText('In conversations')).toBeVisible();
  await userEvent.keyboard('{Enter}');
  await waitFor(() => expect(router.state.location.pathname).toBe('/a/a1'));
  expect(router.state.location.search).toEqual({ s: 's1' });
  expect(router.state.location.hash).toBe('seq-42');
});

it('opens a new thread with the macOS Option+N dead key', async () => {
  mockApi({
    'GET /me': { user: { id: 'u1', name: 'Alice' }, role: 'user' },
    'GET /agents': [],
    'GET /apps': [],
    'GET /projects': [],
  });
  const { router } = renderApp('/projects');
  const link = await screen.findByRole('link', { name: 'New thread' });
  expect(link).toHaveAttribute('title', 'New thread (Option + N)');
  fireEvent.keyDown(window, { altKey: true, key: 'Dead', code: 'KeyN' });
  await waitFor(() => expect(router.state.location.pathname).toBe('/new'));
});
