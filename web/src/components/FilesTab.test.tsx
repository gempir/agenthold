import { screen, within } from '@testing-library/react';
import { expect, it } from 'bun:test';
import type { Agent } from '@/api/queries';
import { mockApi, renderApp } from '@/test-utils';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
};
const agent = (role: Agent['role']): Agent => ({
  id: 'a1',
  name: 'builder',
  owner: me.user,
  harness: 'claude-code',
  harnesses: ['claude-code'],
  model: '',
  modelOptions: {},
  permissionPolicy: 'ask',
  kind: 'personal',
  credentialsInSandbox: false,
  login: { source: 'sandbox', connected: false, mine: false },
  cpus: 2,
  memoryMb: 2048,
  idleMinutes: 15,
  state: 'running',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  isTemplate: false,
  role,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
});
const entry = (name: string, isDir: boolean) => ({
  name,
  size: 2048,
  mode: '0644',
  isDir,
  isLink: false,
  modTime: '2030-01-01T00:00:00Z',
});

function setup(role: Agent['role']) {
  return mockApi({
    'GET /me': me,
    'GET /agents/a1': agent(role),
    'GET /agents/a1/files': () => ({
      body: {
        path: '/home/agent',
        entries: [entry('notes.txt', false), entry('src', true)],
      },
    }),
  });
}

it('shows write controls and the terminal to shared users', async () => {
  setup('shared');
  renderApp('/a/a1?panel=files');
  await screen.findByText('notes.txt');
  expect(screen.getByRole('button', { name: 'Upload' })).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Delete notes.txt' }),
  ).toBeVisible();
  const nav = screen.getByRole('tablist');
  expect(within(nav).getByRole('tab', { name: 'Terminal' })).toBeVisible();
  expect(within(nav).queryByRole('tab', { name: 'Audit log' })).toBeNull();
});
