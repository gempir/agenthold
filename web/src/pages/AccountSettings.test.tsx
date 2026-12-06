import { screen, within } from '@testing-library/react';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
};

it('shows the server version and commit hash next to Settings', async () => {
  mockApi({
    'GET /me': me,
    'GET /version': { version: 'v0.4.2', commit: '9c481dea1234' },
    'GET /agents': [],
    'GET /apps': [],
    'GET /me/settings': { threadAutoSettleDays: 0 },
  });
  renderApp('/settings/threads');
  const badge = await screen.findByTestId('app-version');
  expect(badge).toHaveTextContent('v0.4.2 · 9c481de');
  expect(badge).toHaveAttribute('title', 'v0.4.2 · 9c481dea1234');
});

it('avoids duplicating the commit hash when the version already contains it', async () => {
  mockApi({
    'GET /me': me,
    'GET /version': { version: 'sha-9c481de', commit: '9c481dea1234' },
    'GET /agents': [],
    'GET /apps': [],
    'GET /me/settings': { threadAutoSettleDays: 0 },
  });
  renderApp('/settings/threads');
  const badge = await screen.findByTestId('app-version');
  expect(badge).toHaveTextContent('sha-9c481de');
});

it('shortens a full 40-char sha build version while preserving the full value in title', async () => {
  const full = 'sha-a858b85d113f744338099a22a25c904360a2935f';
  mockApi({
    'GET /me': me,
    'GET /version': { version: full, commit: '' },
    'GET /agents': [],
    'GET /apps': [],
    'GET /me/settings': { threadAutoSettleDays: 0 },
  });
  renderApp('/settings/threads');
  const badge = await screen.findByTestId('app-version');
  expect(badge).toHaveTextContent('sha-a858b85');
  expect(badge).toHaveAttribute('title', full);
});

it('lists git settings and no longer lists integrations or secrets', async () => {
  mockApi({
    'GET /me': me,
    'GET /version': { version: 'v0.4.2', commit: '' },
    'GET /agents': [],
    'GET /apps': [],
    'GET /me/settings': { threadAutoSettleDays: 0 },
  });
  renderApp('/settings/threads');
  const nav = await screen.findByRole('navigation', {
    name: 'Account settings',
  });
  expect(within(nav).getByRole('link', { name: 'Git' })).toHaveAttribute(
    'href',
    '/settings/git',
  );
  expect(within(nav).getByRole('link', { name: 'Tools' })).toHaveAttribute(
    'href',
    '/settings/clis',
  );
  for (const gone of ['Integrations', 'Accounts', 'Secrets'])
    expect(within(nav).queryByRole('link', { name: gone })).toBeNull();
  expect(
    within(nav).getByRole('link', { name: 'Provider logins' }),
  ).toBeVisible();
});
