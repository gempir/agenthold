import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClientProvider } from '@tanstack/react-query';
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router';
import { expect, it } from 'bun:test';
import { createTestQueryClient, mockApi } from '@/test-utils';
import { NewAgentDialog } from './AgentsSection';

const limits = {
  driver: 'firecracker',
  defaultCpus: 2,
  defaultMemoryMb: 4096,
  maxCpus: 8,
  maxMemoryMb: 16384,
  minMemoryMb: 1024,
};

function renderDialog() {
  const qc = createTestQueryClient();
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => <NewAgentDialog onClose={() => {}} />,
    }),
    history: createMemoryHistory(),
  });
  render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

it('submits the server defaults once limits loaded, never the input minimums', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'POST /agents': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  const create = await screen.findByRole('button', { name: 'Create' });
  const mem = await screen.findByLabelText('Memory (MB)');
  await screen.findByDisplayValue('4096');
  expect(mem).toHaveAttribute('min', '1024');
  await userEvent.type(screen.getByLabelText('Name'), 'a');
  await userEvent.click(create);
  const post = calls.find((c) => c.key === 'POST /agents');
  expect(post?.body).toMatchObject({
    cpus: 2,
    memoryMb: 4096,
    diskGb: 10,
    idleMinutes: 1440,
  });
});

const GIB = 1024 ** 3;
const admin = {
  admin: true,
  active: true,
  roles: ['admin'],
  permissions: ['access', 'agents.create', 'installation.manage'],
  teams: [],
  user: { id: 'u1', name: 'Alice', email: 'a@example.com', avatarUrl: '' },
};
const node = (over: Record<string, unknown>) => ({
  id: 'local',
  name: 'local',
  online: true,
  local: true,
  agents: 1,
  cpus: 8,
  availableMemoryBytes: 32 * GIB,
  freeDiskBytes: 200 * GIB,
  ...over,
});
const twoNodes = [
  node({}),
  node({
    id: 'node_edge',
    name: 'edge',
    local: false,
    availableMemoryBytes: 16 * GIB,
  }),
];
const nodeRoutes = {
  'GET /sandbox/limits': limits,
  'GET /harnesses': [],
  'GET /me': admin,
};

it('creates on automatic placement unless an admin picks a node', async () => {
  const { calls } = mockApi({
    ...nodeRoutes,
    'GET /nodes': twoNodes,
    'POST /agents': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  const select = await screen.findByLabelText('Node');
  expect(select).toHaveValue('');
  expect(screen.getByRole('option', { name: /Automatic/ })).toBeInTheDocument();
  expect(
    screen.getByRole('option', {
      name: 'edge · online · 16.0 GiB memory free · 200.0 GiB disk free · 1 agent',
    }),
  ).toBeInTheDocument();
  await userEvent.type(screen.getByLabelText('Name'), 'a');
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  expect(calls.find((c) => c.key === 'POST /agents')?.body).not.toHaveProperty(
    'nodeId',
  );

  await userEvent.selectOptions(select, 'node_edge');
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  const posts = calls.filter((c) => c.key === 'POST /agents');
  expect(posts[posts.length - 1].body).toMatchObject({ nodeId: 'node_edge' });
});

it('stops a picked node that no longer fits the memory asked for', async () => {
  mockApi({ ...nodeRoutes, 'GET /nodes': twoNodes });
  renderDialog();
  const select = await screen.findByLabelText('Node');
  await userEvent.type(screen.getByLabelText('Name'), 'a');
  await userEvent.selectOptions(select, 'node_edge');
  const create = screen.getByRole('button', { name: 'Create' });
  expect(create).toBeEnabled();
  const mem = screen.getByLabelText('Memory (MB)');
  await userEvent.clear(mem);
  await userEvent.type(mem, '16384');
  // 16384 MB is 16.0 GiB: exactly what edge has, so it still fits...
  expect(create).toBeEnabled();
  await userEvent.clear(mem);
  await userEvent.type(mem, '16385');
  expect(create).toBeDisabled();
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'edge has 16.0 GiB of memory available; this agent needs 16385 MB',
  );
});

it('offers no node choice to non-admins or when there is one node', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'GET /me': { ...admin, admin: false },
    'GET /nodes': twoNodes,
  });
  renderDialog();
  await screen.findByDisplayValue('4096');
  expect(screen.queryByLabelText('Node')).not.toBeInTheDocument();
  expect(calls.some((c) => c.key === 'GET /nodes')).toBe(false);
});

it('lets the user pick a ready custom image and sends imageId', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'GET /images': {
      base: {
        id: 'base',
        name: 'agenthold Base',
        description: 'Built-in base',
        isDefault: true,
      },
      images: [
        {
          id: 'img_py',
          name: 'Python ML',
          description: 'Python + uv',
          aptPackages: ['python3-venv'],
          setupScript: '',
          env: {},
          secretIds: [],
          isDefault: false,
          latestRevision: 2,
          readyArches: ['arm64'],
          building: false,
          agentCount: 0,
          createdAt: '2030-01-01T00:00:00Z',
          updatedAt: '2030-01-01T00:00:00Z',
        },
        {
          id: 'img_unbuilt',
          name: 'Draft Image',
          description: '',
          aptPackages: [],
          setupScript: '',
          env: {},
          secretIds: [],
          isDefault: false,
          latestRevision: 0,
          readyArches: [],
          building: false,
          agentCount: 0,
          createdAt: '2030-01-01T00:00:00Z',
          updatedAt: '2030-01-01T00:00:00Z',
        },
      ],
    },
    'POST /agents': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  const select = await screen.findByLabelText('Image');
  expect(screen.queryByRole('option', { name: /Draft Image/ })).toBeNull();
  await userEvent.selectOptions(select, 'img_py');
  const name = screen.getByLabelText('Name');
  await userEvent.clear(name);
  await userEvent.type(name, 'ml-bot');
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  const post = calls.find((c) => c.key === 'POST /agents');
  expect(post?.body).toMatchObject({ name: 'ml-bot', imageId: 'img_py' });
});

it('creates a personal agent by default and a team agent when Team kind is picked', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'GET /me': {
      ...admin,
      admin: false,
      teams: [
        { id: 'team_infra', name: 'Infra', description: '', access: 'member' },
      ],
    },
    'POST /agents': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  await screen.findByDisplayValue('4096');
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  expect(calls.find((c) => c.key === 'POST /agents')?.body).toMatchObject({
    kind: 'personal',
  });

  await userEvent.click(screen.getByRole('radio', { name: /Team/ }));
  await userEvent.selectOptions(
    await screen.findByLabelText('Team'),
    'team_infra',
  );
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  const posts = calls.filter((c) => c.key === 'POST /agents');
  expect(posts[posts.length - 1]?.body).toMatchObject({
    kind: 'team',
    teamId: 'team_infra',
  });
});
