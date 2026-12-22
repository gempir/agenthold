import { waitFor, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClientProvider } from '@tanstack/react-query';
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router';
import { expect, it } from 'bun:test';
import type { Agent } from '@/api/queries';
import { CUTE_AGENT_NAMES } from '@/lib/agentNames';
import { createTestQueryClient, mockApi, renderApp } from '@/test-utils';
import { NewAgentDialog } from './AgentsSection';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
  active: true,
  permissions: ['access', 'agents.create'],
  teams: [],
};
const agent = (over: Partial<Agent> = {}): Agent => ({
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
  state: 'sleeping',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  isTemplate: false,
  role: 'owner',
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});
const template = (over: Partial<Agent> = {}) =>
  agent({ id: 't1', name: 'toolchain', isTemplate: true, ...over });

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

it('offers templates in the new-agent dialog and clones the chosen one', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'GET /agents?template=true': [
      template({ instructions: 'Review changes.' }),
    ],
    'POST /agents/t1/clone': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  const from = await screen.findByLabelText('Start from');
  expect(from).toHaveTextContent('Blank agent');
  await userEvent.click(from);
  expect(screen.queryByRole('menuitemradio', { name: /builder/ })).toBeNull();
  await userEvent.click(
    await screen.findByRole('menuitemradio', { name: /toolchain/ }),
  );
  const instructions = screen.getByRole('textbox', { name: 'AGENTS.md' });
  expect(instructions).toHaveValue('Review changes.');
  await userEvent.clear(instructions);
  // The copy brings its own resources: no fields to fill in.
  expect(screen.queryByLabelText('Memory (MB)')).toBeNull();
  expect(screen.getByText(/A copy of toolchain/)).toBeVisible();
  const name = screen.getByLabelText('Name');
  await userEvent.clear(name);
  await userEvent.type(name, 'fresh');
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /agents/t1/clone')).toBe(true),
  );
  expect(calls.find((c) => c.key === 'POST /agents/t1/clone')?.body).toEqual({
    name: 'fresh',
    kind: 'personal',
    instructions: '',
  });
  expect(calls.some((c) => c.key === 'POST /agents')).toBe(false);
});

it('creates an agent with its own instructions and the chosen default harness', async () => {
  const { calls } = mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [
      { id: 'claude-code', name: 'Claude Code', default: true },
      { id: 'codex', name: 'Codex', default: false },
    ],
    'GET /agents?template=true': [],
    'POST /agents': { status: 500, body: { error: 'stop' } },
  });
  renderDialog();
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'AGENTS.md' }),
    'Review changes.',
  );
  await userEvent.click(await screen.findByRole('checkbox', { name: 'Codex' }));
  await userEvent.selectOptions(
    screen.getByLabelText('Default harness'),
    'codex',
  );
  await userEvent.click(screen.getByRole('button', { name: 'Create' }));
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'POST /agents')?.body).toMatchObject({
      instructions: 'Review changes.',
      harnesses: ['claude-code', 'codex'],
      harness: 'codex',
    }),
  );
});

for (const fromTemplate of [false, true]) {
  it(`imports memories when creating from ${fromTemplate ? 'a template' : 'scratch'}`, async () => {
    const path = fromTemplate ? '/agents/t1/clone' : '/agents';
    const { calls } = mockApi({
      'GET /sandbox/limits': limits,
      'GET /harnesses': [],
      'GET /agents': [
        agent({ role: 'shared', owner: { ...me.user, id: 'u2', name: 'Bob' } }),
      ],
      'GET /agents?template=true': [template()],
      [`POST ${path}`]: { status: 500, body: { error: 'stop' } },
    });
    renderDialog();
    if (fromTemplate) {
      await userEvent.click(await screen.findByLabelText('Start from'));
      await userEvent.click(
        await screen.findByRole('menuitemradio', { name: /toolchain/ }),
      );
    } else await screen.findByDisplayValue('4096');
    const source = await screen.findByLabelText('Import memories from');
    expect(source).toHaveTextContent(
      fromTemplate ? 'Template only' : 'No import',
    );
    await userEvent.click(source);
    if (fromTemplate)
      expect(
        screen.queryByRole('menuitemradio', { name: /toolchain/ }),
      ).toBeNull();
    await userEvent.click(
      await screen.findByRole('menuitemradio', {
        name: /builder.*Shared by Bob/,
      }),
    );
    await userEvent.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() =>
      expect(calls.find((c) => c.key === `POST ${path}`)?.body).toMatchObject({
        memorySourceAgentId: 'a1',
      }),
    );
  });
}

it('has no template choice without templates, or for templates shared by others', async () => {
  mockApi({
    'GET /sandbox/limits': limits,
    'GET /harnesses': [],
    'GET /agents?template=true': [
      template({
        role: 'shared',
        owner: { ...me.user, id: 'u2', name: 'Bob' },
      }),
    ],
  });
  renderDialog();
  await screen.findByLabelText('Memory (MB)');
  await screen.findByDisplayValue('4096');
  expect(screen.queryByLabelText('Start from')).toBeNull();
});

it('clones an agent from its settings', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents': [agent()],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
    'POST /agents/a1/clone': agent({
      id: 'a2',
      name: 'builder copy',
      state: 'creating',
    }),
    'GET /agents/a2': agent({
      id: 'a2',
      name: 'builder copy',
      state: 'creating',
    }),
    'GET /agents/a2/sessions': [],
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByText(/stopped while it is copied/)).toBeVisible();
  await userEvent.click(await screen.findByRole('button', { name: 'Clone' }));
  const dialog = await screen.findByRole('dialog');
  const name = within(dialog).getByLabelText('Name');
  expect(name).toHaveValue('builder copy');
  await userEvent.clear(name);
  await userEvent.type(name, 'second');
  await userEvent.click(within(dialog).getByLabelText(/as a template/));
  await userEvent.click(within(dialog).getByRole('button', { name: 'Clone' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /agents/a1/clone')).toBe(true),
  );
  expect(calls.find((c) => c.key === 'POST /agents/a1/clone')?.body).toEqual({
    name: 'second',
    asTemplate: true,
  });
});

it('warns that a clone carries a login held inside the sandbox', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ credentialsInSandbox: true }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByText(/the copy carries it/)).toBeVisible();
});

it('saves a machine as a template and converts it back', async () => {
  let current = agent();
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents': [],
    'GET /agents/a1': () => ({ body: current }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
    'PATCH /agents/a1': ({ body }: { body: unknown }) => {
      current = agent({
        isTemplate: (body as { isTemplate: boolean }).isTemplate,
      });
      return { body: current };
    },
  });
  renderApp('/a/a1/settings');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Save as template' }),
  );
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'PATCH /agents/a1')?.body).toEqual({
      isTemplate: true,
    }),
  );
  // The page now shows a template: no lifecycle buttons, a way back, and cloning is "new from template".
  await userEvent.click(
    await screen.findByRole('button', { name: 'Convert to agent' }),
  );
  await waitFor(() =>
    expect(
      calls.filter((c) => c.key === 'PATCH /agents/a1').map((c) => c.body),
    ).toEqual([{ isTemplate: true }, { isTemplate: false }]),
  );
});

it('shows a template without lifecycle controls', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/t1': template(),
    'GET /agents/t1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/t1/settings');
  expect(await screen.findByText(/This machine is a template/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Reset system' })).toBeNull();
  expect(
    screen.getByRole('button', { name: 'New agent from template' }),
  ).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Convert to agent' }),
  ).toBeVisible();
});

it('lists templates apart from agents', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents': [agent({ name: 'plain' })],
    'GET /agents?template=true': [template()],
    'GET /agents/a1/sessions': [],
    'GET /agents/t1/sessions': [],
  });
  renderApp('/settings/agents');
  const main = await screen.findByRole('main');
  const templates = await within(main).findByRole('list', {
    name: 'Templates',
  });
  expect(within(templates).getByText('toolchain')).toBeVisible();
  expect(within(templates).queryByText('plain')).toBeNull();
  // The agent list holds only the ordinary agent.
  const agents = within(main).getByRole('list', { name: 'Agents' });
  expect(within(agents).getByText('plain')).toBeVisible();
  expect(within(agents).queryByText('toolchain')).toBeNull();
  // The sidebar does not list the template among agents either.
  // The settings page switches the sidebar to its Agents view.
  const sidebar = screen.getByRole('navigation', { name: 'Sidebar' });
  expect(
    await within(sidebar).findByRole('button', { name: /Agents/ }),
  ).toHaveAttribute('aria-pressed', 'true');
  const sideAgents = await within(sidebar).findByRole('list', {
    name: 'Agents',
  });
  expect(within(sideAgents).getByText('plain')).toBeVisible();
  expect(within(sideAgents).queryByText('toolchain')).toBeNull();
});

it('asks for a system reset before a clone when changes are pending', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ needsRebuild: true }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByText(/Reset the system first/)).toBeVisible();
  expect(screen.getByRole('button', { name: 'Clone' })).toBeDisabled();
});

it('pre-fills a cute lowercase name when creating from a template and supports reroll', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents': [agent()],
    'GET /agents/t1': template(),
    'GET /agents/t1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/t1/settings');
  await userEvent.click(
    await screen.findByRole('button', { name: 'New agent from template' }),
  );
  const dialog = await screen.findByRole('dialog');
  const input = within(dialog).getByLabelText('Name') as HTMLInputElement;
  const first = input.value;
  expect(CUTE_AGENT_NAMES).toContain(first);
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Generate random name' }),
  );
  expect(CUTE_AGENT_NAMES).toContain(input.value);
  expect(input.value).not.toBe(first);
});
