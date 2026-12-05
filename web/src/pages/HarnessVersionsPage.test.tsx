import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const admin = {
  admin: true,
  user: { id: 'u1', name: 'Alice', email: 'a@example.com', avatarUrl: '' },
};

const codex = {
  harnessId: 'codex',
  name: 'Codex',
  updatable: true,
  imageVersion: '0.171.0',
  version: '0.171.0',
  fromImage: true,
  latestVersion: '0.174.0',
  autoUpdate: false,
  updateAvailable: true,
  checkedAt: '2030-01-01T00:00:00Z',
  checkError: '',
};
const claude = {
  harnessId: 'claude-code',
  name: 'Claude Code',
  updatable: true,
  imageVersion: '2.1.330',
  version: '2.1.337',
  fromImage: false,
  latestVersion: '2.1.337',
  autoUpdate: true,
  updateAvailable: false,
  checkError: '',
};

it('shows installed, image and latest versions and updates a harness', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /admin/harness-versions': [claude, codex],
    'POST /admin/harness-versions/codex/update': {
      ...codex,
      version: '0.174.0',
      fromImage: false,
      updateAvailable: false,
    },
  });
  renderApp('/settings/harnesses');
  const list = await screen.findByRole('list', { name: 'Harness versions' });
  const [c, x] = within(list).getAllByRole('listitem');
  expect(within(c).getByText('Up to date')).toBeVisible();
  expect(within(c).getByTestId('version-claude-code').textContent).toBe(
    '2.1.337',
  );
  expect(
    within(c).getByRole('button', { name: 'Use image version' }),
  ).toBeVisible();
  expect(within(c).getByRole('checkbox')).toBeChecked();

  expect(within(x).getByText('0.174.0 available')).toBeVisible();
  expect(within(x).getByTestId('version-codex').textContent).toBe(
    '0.171.0(image)',
  );
  expect(
    within(x).queryByRole('button', { name: 'Use image version' }),
  ).toBeNull();
  await userEvent.click(
    within(x).getByRole('button', { name: 'Update to 0.174.0' }),
  );
  await waitFor(() =>
    expect(within(x).getByTestId('version-codex').textContent).toBe('0.174.0'),
  );
  expect(
    api.calls.some(
      (c) => c.key === 'POST /admin/harness-versions/codex/update',
    ),
  ).toBe(true);
});

it('checks versions and toggles auto-update', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /admin/harness-versions': [codex],
    'POST /admin/harness-versions/check': [
      { ...codex, checkError: 'npm is down' },
    ],
    'PATCH /admin/harness-versions/codex': { ...codex, autoUpdate: true },
  });
  renderApp('/settings/harnesses');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Check for updates' }),
  );
  expect(await screen.findByText('npm is down')).toBeVisible();
  await userEvent.click(screen.getByRole('checkbox'));
  await waitFor(() => expect(screen.getByRole('checkbox')).toBeChecked());
  expect(
    api.calls.find((c) => c.key === 'PATCH /admin/harness-versions/codex')
      ?.body,
  ).toEqual({ autoUpdate: true });
});

it('tells non-admins that only admins manage harness versions', async () => {
  mockApi({ 'GET /me': { ...admin, admin: false } });
  renderApp('/settings/harnesses');
  expect(
    await screen.findByText('Only admins manage harness versions.'),
  ).toBeVisible();
});
