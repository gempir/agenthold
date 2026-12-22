import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import type { Agent, Memory, Project } from '@/api/queries';
import { mockApi, renderApp } from '@/test-utils';

const user = { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' };
const me = { user };

const project: Project = {
  id: 'p1',
  name: 'agenthold',
  slug: 'agenthold',
  description: '',
  instructions: '',
  sources: [
    {
      id: 's1',
      name: 'agenthold',
      kind: 'repo',
      url: 'https://github.com/gempir/agenthold.git',
    },
  ],
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
};

const makeAgent = (
  id: string,
  name: string,
  role: Agent['role'] = 'owner',
): Agent => ({
  id,
  name,
  owner: user,
  nodeId: 'local',
  nodeName: 'main',
  diskBytes: 0,
  harness: 'claude-code',
  harnesses: ['claude-code'],
  cpus: 2,
  memoryMb: 2048,
  idleMinutes: 15,
  state: 'running',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  model: '',
  modelOptions: {},
  permissionPolicy: 'ask',
  kind: 'personal',
  credentialsInSandbox: false,
  isTemplate: false,
  login: { source: 'account', connected: true, mine: true },
  role,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
});

const mem = (over: Partial<Memory>): Memory => ({
  id: 'mem_1',
  scope: 'project',
  projectId: 'p1',
  title: 'SQLite BIGINT rule',
  content: 'Use BIGINT in postgres migrations.',
  tags: ['sqlc'],
  pinned: true,
  shared: true,
  createdBy: 'u2',
  createdByName: 'Bob',
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});

it('lists and creates shared project memories', async () => {
  const list: Memory[] = [mem({})];
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents': [],
    'GET /projects': [project],
    'GET /projects/p1': project,
    'GET /projects/p1/memories': () => ({ body: list }),
    'POST /projects/p1/memories': (req: { body: unknown }) => {
      const b = req.body as {
        title: string;
        content: string;
        tags?: string[];
        pinned?: boolean;
        shared?: boolean;
      };
      const created = mem({
        id: 'mem_2',
        title: b.title,
        content: b.content,
        tags: b.tags ?? [],
        pinned: !!b.pinned,
        shared: b.shared !== false,
        createdByName: 'Alice',
      });
      list.unshift(created);
      return { status: 201, body: created };
    },
  });

  renderApp('/projects/p1?tab=memory');
  expect(await screen.findByText('SQLite BIGINT rule')).toBeVisible();
  expect(screen.getByText('Shared')).toBeVisible();

  const userEv = userEvent.setup();
  await userEv.click(screen.getByRole('button', { name: 'Add memory' }));
  const dialog = await screen.findByRole('dialog');
  await userEv.type(within(dialog).getByLabelText('Title'), 'KVM lock quirk');
  await userEv.type(
    within(dialog).getByLabelText('Details'),
    'Always flock /tmp/agenthold-kvm.lock.',
  );
  await userEv.type(within(dialog).getByLabelText('Tags'), 'kvm, build');
  await userEv.click(
    within(dialog).getByRole('button', { name: 'Save memory' }),
  );

  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'POST /projects/p1/memories')?.body,
    ).toEqual({
      title: 'KVM lock quirk',
      content: 'Always flock /tmp/agenthold-kvm.lock.',
      tags: ['kvm', 'build'],
      pinned: false,
      shared: true,
    }),
  );
  expect(await screen.findByText('KVM lock quirk')).toBeVisible();
});

it('imports memories from another agent in agent settings', async () => {
  const a1 = makeAgent('a1', 'taffy');
  const a2 = makeAgent('a2', 'reviewer', 'shared');
  const a1Mems: Memory[] = [
    mem({
      id: 'mem_a1',
      scope: 'agent',
      projectId: undefined,
      agentId: 'a1',
      title: 'Existing tip',
      shared: false,
    }),
  ];
  const a2Mems: Memory[] = [
    mem({
      id: 'mem_a2_1',
      scope: 'agent',
      projectId: undefined,
      agentId: 'a2',
      title: 'Check authz',
      content: 'Always verify non-owners get 404.',
      shared: false,
    }),
    mem({
      id: 'mem_a2_2',
      scope: 'agent',
      projectId: undefined,
      agentId: 'a2',
      title: 'Existing tip',
      content: 'Duplicate title.',
      shared: false,
    }),
  ];

  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents': [a1, a2],
    'GET /agents/a1': a1,
    'GET /agents/a1/memories': () => ({ body: a1Mems }),
    'GET /agents/a2/memories': () => ({ body: a2Mems }),
    'GET /projects': [],
    'POST /agents/a1/memories/import': () => {
      const copied = mem({
        id: 'mem_imported',
        scope: 'agent',
        projectId: undefined,
        agentId: 'a1',
        title: 'Check authz',
        content: 'Always verify non-owners get 404.',
        shared: false,
      });
      a1Mems.unshift(copied);
      return {
        body: { imported: 1, updated: 0, skipped: 1, memories: [copied] },
      };
    },
  });

  renderApp('/a/a1/settings?tab=memory');
  expect(await screen.findByText('Existing tip')).toBeVisible();

  const userEv = userEvent.setup();
  await userEv.click(screen.getByRole('button', { name: 'Import from agent' }));
  const dialog = await screen.findByRole('dialog');
  await userEv.click(within(dialog).getByLabelText('Source agent'));
  await userEv.click(
    await screen.findByRole('menuitemradio', { name: /reviewer/ }),
  );
  expect(await within(dialog).findByText('Check authz')).toBeVisible();
  expect(within(dialog).getByText('already exists')).toBeVisible();

  await userEv.click(
    within(dialog).getByRole('button', { name: 'Import 2 memories' }),
  );

  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'POST /agents/a1/memories/import')?.body,
    ).toEqual({
      sourceAgentId: 'a2',
      memoryIds: ['mem_a2_1', 'mem_a2_2'],
      mode: 'skip',
    }),
  );
  expect(
    await screen.findByText(
      /Imported 1 memory, skipped 1 existing from reviewer/,
    ),
  ).toBeVisible();
  expect(screen.getByText('Check authz')).toBeVisible();
});
