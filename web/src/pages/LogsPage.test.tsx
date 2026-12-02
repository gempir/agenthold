import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const alice = {
  id: 'u1',
  name: 'Alice',
  email: 'a@example.com',
  avatarUrl: '',
};
const logs = {
  entries: [
    {
      seq: 1,
      at: '2026-01-01T10:00:00Z',
      level: 'warn',
      type: 'egress',
      message: 'denied host=x',
    },
    {
      seq: 2,
      at: '2026-01-01T10:00:01Z',
      level: 'info',
      type: 'server',
      message: 'listening',
    },
  ],
  types: { egress: 1, server: 1 },
};

it('shows logs to admins and groups by type', async () => {
  mockApi({ 'GET /me': { admin: true, user: alice }, 'GET /admin/logs': logs });
  renderApp('/settings/logs');
  expect(await screen.findByText('denied host=x')).toBeTruthy();
  await userEvent.click(screen.getByLabelText('Group by type'));
  expect(await screen.findByRole('region', { name: 'egress' })).toBeTruthy();
});

it('hides logs from non-admins', async () => {
  mockApi({ 'GET /me': { admin: false, user: alice } });
  renderApp('/settings/logs');
  expect(await screen.findByText('Only admins can see the logs.')).toBeTruthy();
});
