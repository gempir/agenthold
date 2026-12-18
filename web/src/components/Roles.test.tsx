import { screen, waitFor, within } from '@testing-library/react';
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
const PERMS: Record<string, string[]> = {
  admin: [
    'access',
    'agents.create',
    'agents.unlimited',
    'users.manage',
    'installation.manage',
  ],
  manager: ['access', 'users.manage'],
  creator: ['access', 'agents.create'],
  user: ['access'],
  disabled: [],
};
const me = (role: string, agents: Record<string, number> = { used: 0 }) => ({
  user: alice,
  active: role !== 'disabled',
  admin: role === 'admin',
  roles: role === 'disabled' ? [] : [role],
  permissions: PERMS[role],
  teams: [],
  agents,
});

it('shows a Disabled user only the no-access page', async () => {
  const { calls } = mockApi({
    'GET /me': me('disabled', { used: 0, max: 2 }),
    'POST /auth/logout': () => ({ status: 204 }),
    'GET /auth/providers': [],
  });
  renderApp('/');
  expect(
    await screen.findByRole('heading', { name: 'No access' }),
  ).toBeVisible();
  expect(screen.getByText(/ask an admin/i)).toBeVisible();
  expect(screen.queryByRole('link', { name: /Overview/ })).toBeNull();
  // Nothing but /me is asked for: everything else would be refused.
  expect(calls.map((c) => c.key)).toEqual(['GET /me']);
  await userEvent.click(screen.getByRole('button', { name: 'Sign out' }));
  await waitFor(() =>
    expect(calls.map((c) => c.key)).toContain('POST /auth/logout'),
  );
});

it('shows the role in the user menu and hides admin links from users', async () => {
  mockApi({
    'GET /me': me('user', { used: 1, max: 2 }),
    'GET /agents': [],
  });
  renderApp('/');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Account menu' }),
  );
  expect(await screen.findByText('User')).toBeVisible();
  expect(screen.queryByRole('link', { name: /Overview/ })).toBeNull();
});

it('hides agent creation from users without agents.create', async () => {
  mockApi({
    'GET /me': me('user', { used: 0, max: 2 }),
    'GET /agents': [],
    'GET /apps': [],
  });
  renderApp('/new');
  expect(await screen.findByText(/No agents are available yet/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Create an agent' })).toBeNull();
  await userEvent.click(
    await screen.findByRole('button', { name: 'Account menu' }),
  );
  expect(screen.queryByRole('menuitem', { name: 'New agent' })).toBeNull();
});

it('says how many agents are left and blocks creating past the quota', async () => {
  mockApi({
    'GET /me': me('creator', { used: 2, max: 2 }),
    'GET /agents': [],
    'GET /agents?template=true': [],
    'GET /harnesses': [],
    'GET /sandbox/limits': {
      driver: 'fake',
      defaultCpus: 1,
      defaultMemoryMb: 1024,
      maxCpus: 2,
      maxMemoryMb: 2048,
      minMemoryMb: 512,
    },
  });
  renderApp('/');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Account menu' }),
  );
  await userEvent.click(screen.getByRole('menuitem', { name: 'New agent' }));
  const dialog = await screen.findByRole('dialog');
  expect(within(dialog).getByText(/2 of 2 agents used/)).toBeVisible();
  await userEvent.type(within(dialog).getByLabelText('Name'), 'x');
  expect(within(dialog).getByRole('button', { name: 'Create' })).toBeDisabled();
});

const permissionCatalog = [
  { id: 'access', name: 'Use agenthold', description: '' },
  { id: 'agents.create', name: 'Create agents', description: '' },
  { id: 'agents.unlimited', name: 'No agent limit', description: '' },
  { id: 'users.manage', name: 'Manage users', description: '' },
  {
    id: 'installation.manage',
    name: 'Manage the installation',
    description: '',
  },
];
const roleList = {
  roles: [
    {
      name: 'admin',
      description: '',
      builtin: true,
      permissions: PERMS.admin,
      users: 1,
    },
    {
      name: 'user',
      description: '',
      builtin: true,
      permissions: ['access'],
      users: 1,
    },
    {
      name: 'ops',
      description: '',
      builtin: false,
      permissions: ['access'],
      users: 0,
    },
  ],
  permissions: permissionCatalog,
};
const bobRow = {
  user: bob,
  roles: ['user'],
  configRoles: ['user'],
  manualRoles: [],
  disabled: false,
  active: true,
  provider: 'github',
  username: 'bobby',
  agents: 1,
  local: false,
  createdAt: '2026-01-01T00:00:00Z',
};
const accessSettingsApi = (extra: Record<string, unknown> = {}) => ({
  'GET /me': me('admin'),
  'GET /agents': [],
  'GET /apps': [],
  'GET /admin/roles': roleList,
  'GET /admin/teams': [],
  'GET /admin/users': [
    {
      ...bobRow,
      user: alice,
      roles: ['admin'],
      configRoles: ['admin'],
      provider: 'local',
      username: 'root',
      local: true,
    },
    bobRow,
  ],
  ...extra,
});

it('lets an admin give a user roles and disable it', async () => {
  const { calls } = mockApi(
    accessSettingsApi({
      'PUT /admin/users/u2/roles': ({ body }: { body: unknown }) => ({
        body: { ...bobRow, ...(body as object) },
      }),
    }),
  );
  renderApp('/settings/users');
  const add = await screen.findByRole('combobox', {
    name: 'Add a role to Bob',
  });
  // Your own roles are for another admin to change.
  expect(
    screen.getByRole('combobox', { name: 'Add a role to Alice' }),
  ).toBeDisabled();
  await userEvent.selectOptions(add, 'ops');
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /admin/users/u2/roles')?.body,
    ).toEqual({ roles: ['ops'], disabled: false }),
  );
  await userEvent.click(screen.getByRole('checkbox', { name: 'Disable Bob' }));
  await waitFor(() =>
    expect(
      calls.filter((c) => c.key === 'PUT /admin/users/u2/roles').at(-1)?.body,
    ).toEqual({ roles: [], disabled: true }),
  );
});

it('shows roles from sign-in that are not defined', async () => {
  mockApi(
    accessSettingsApi({
      'GET /admin/users': [
        { ...bobRow, roles: ['ghost'], configRoles: ['ghost'], active: false },
      ],
    }),
  );
  renderApp('/settings/users');
  const roles = await screen.findByLabelText('Roles of Bob');
  expect(within(roles).getByText('(undefined)')).toBeVisible();
  expect(within(roles).getByText('No access')).toBeVisible();
});

it('edits the permissions of a role and keeps admin locked', async () => {
  const { calls } = mockApi(
    accessSettingsApi({
      'PUT /admin/roles/ops': ({ body }: { body: unknown }) => ({
        body: { ...roleList.roles[2], ...(body as object) },
      }),
    }),
  );
  renderApp('/settings/roles');
  const admin = await screen.findByRole('group', { name: 'Role admin' });
  for (const box of within(admin).getAllByRole('checkbox'))
    expect(box).toBeDisabled();
  const ops = screen.getByRole('group', { name: 'Role ops' });
  await userEvent.click(
    within(ops).getByRole('checkbox', { name: /Create agents/ }),
  );
  await userEvent.click(within(ops).getByRole('button', { name: 'Save' }));
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'PUT /admin/roles/ops')?.body).toEqual({
      description: '',
      permissions: ['access', 'agents.create'],
    }),
  );
});

it('lets a user manager switch between separate access settings pages', async () => {
  mockApi(accessSettingsApi({ 'GET /me': me('manager') }));
  renderApp('/settings/users');
  expect(await screen.findByLabelText('Roles of Bob')).toBeVisible();
  expect(screen.queryByRole('button', { name: 'New role' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'New team' })).toBeNull();

  await userEvent.click(screen.getByRole('link', { name: 'Roles' }));
  expect(await screen.findByRole('group', { name: 'Role ops' })).toBeVisible();
  expect(screen.queryByLabelText('Roles of Bob')).toBeNull();

  await userEvent.click(screen.getByRole('link', { name: 'Teams' }));
  expect(await screen.findByText('No teams yet.')).toBeVisible();
  expect(screen.queryByRole('group', { name: 'Role ops' })).toBeNull();

  await userEvent.click(screen.getByRole('link', { name: 'Users' }));
  expect(await screen.findByLabelText('Roles of Bob')).toBeVisible();
  expect(screen.queryByText('No teams yet.')).toBeNull();
});

it.each(['users', 'roles', 'teams'])(
  'blocks %s without users.manage',
  async (page) => {
    const { calls } = mockApi({
      'GET /me': me('user'),
      'GET /agents': [],
      'GET /apps': [],
    });
    renderApp(`/settings/${page}`);
    expect(
      await screen.findByText(/needs the users.manage permission/),
    ).toBeVisible();
    expect(
      screen.queryByRole('link', { name: /^(Users|Roles|Teams)$/ }),
    ).toBeNull();
    expect(calls.some((c) => c.key.startsWith('GET /admin/'))).toBe(false);
  },
);
