import { stubGlobal } from '@/test-setup';
import {
  act,
  cleanup,
  fireEvent,
  waitFor,
  render,
  screen,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, setSystemTime, vi } from 'bun:test';
import {
  agentPollInterval,
  agentsPollInterval,
  type Agent,
  type Project,
  type Session,
} from '@/api/queries';
import { rememberProject } from '@/components/agent/GitMeta';
import { AgentStateBadge } from '@/components/AgentStateBadge';
import { mockApi, renderApp } from '@/test-utils';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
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
  role: 'shared',
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});

it('renders agent list with state badges', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents': [
      agent({ id: 'a1', name: 'one', state: 'running' }),
      agent({ id: 'a2', name: 'two', state: 'error', needsRebuild: true }),
    ],
    'GET /agents?template=true': [],
  });
  renderApp('/settings/agents');
  const main = await screen.findByRole('main');
  const one = (await within(main).findByText('one')).closest('a')!;
  expect(within(one).getByText('Running')).toHaveAttribute(
    'data-state',
    'running',
  );
  const two = within(main).getByText('two').closest('a')!;
  expect(within(two).getByText('Error')).toBeInTheDocument();
  expect(within(two).getByText('Reset pending')).toBeInTheDocument();
});

it('shows Start for a sleeping agent and hides owner controls from a shared user', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent(),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByRole('button', { name: 'Start' })).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Reset system' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
});

it('lets an owner reset the system without an image setting', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ role: 'owner', needsRebuild: true }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
    'POST /agents/a1/rebuild': agent({ role: 'owner', state: 'rebuilding' }),
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByText(/Reset the system to apply/)).toBeVisible();
  expect(screen.queryByLabelText('Image')).toBeNull();
  await userEvent.click(screen.getByRole('button', { name: 'Reset system' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /agents/a1/rebuild')).toBe(true),
  );
});

it('shows an offline node and disables sandbox controls', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({
      role: 'owner',
      state: 'unreachable',
      nodeId: 'edge-1',
      nodeName: 'Remote host',
    }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/a1/settings');
  expect(await screen.findByText('Node offline')).toBeVisible();
  expect(screen.getByText(/Remote host is offline/)).toBeVisible();
  expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();
  expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled();
});

it('disables the chat composer while the assigned node is offline', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({
      state: 'unreachable',
      nodeId: 'edge-1',
      nodeName: 'Remote host',
    }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
  });
  renderApp('/a/a1');
  expect(await screen.findByText(/Remote host is offline/)).toBeVisible();
  expect(screen.getByRole('textbox', { name: 'Message' })).toBeDisabled();
});

it('polls fast while transient and slowly while running', () => {
  expect(agentPollInterval(agent({ state: 'starting' }))).toBe(1000);
  expect(agentPollInterval(agent({ state: 'destroying' }))).toBe(1000);
  expect(agentPollInterval(agent({ state: 'running' }))).toBe(10_000);
  expect(agentPollInterval(agent({ state: 'sleeping' }))).toBe(10_000);
  expect(agentPollInterval(undefined)).toBe(false);
  expect(
    agentsPollInterval([
      agent({ state: 'running' }),
      agent({ state: 'creating' }),
    ]),
  ).toBe(1000);
  expect(agentsPollInterval([agent({ state: 'sleeping' })])).toBe(10_000);
});

it('badge shows Asleep and sleeps-in text', () => {
  setSystemTime(new Date('2030-01-01T00:00:00Z'));
  try {
    const { unmount } = render(<AgentStateBadge state="sleeping" />);
    expect(screen.getByText('Asleep')).toBeInTheDocument();
    unmount();
    render(<AgentStateBadge state="running" sleepsAt="2030-01-01T00:05:00Z" />);
    expect(screen.getByText('sleeps in 5 min')).toBeInTheDocument();
  } finally {
    setSystemTime();
  }
});

it('sleeping banner Wake now posts start', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents/a1': agent(),
    'GET /agents/a1/sessions': [],
    'POST /agents/a1/start': agent({ state: 'starting' }),
  });
  renderApp('/a/a1');
  expect(await screen.findByText(/This agent is asleep\./)).toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: 'Wake now' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /agents/a1/start')).toBe(true),
  );
});

const bob = { id: 'u2', email: 'b@x.io', name: 'Bob', avatarUrl: '' };
const carol = { id: 'u3', email: 'c@x.io', name: 'Carol', avatarUrl: '' };

it('sharing tab lists access and shares by email', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ role: 'owner' }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
    'GET /agents/a1/shares': {
      owner: me.user,
      shares: [{ user: bob, createdAt: '2030-01-01T00:00:00Z' }],
    },
    'POST /agents/a1/shares': {
      user: carol,
      createdAt: '2030-01-01T00:00:00Z',
    },
  });
  renderApp('/a/a1/settings?tab=sharing');
  const people = await screen.findByRole('list', {
    name: 'People with access',
  });
  expect(within(people).getByText('Alice')).toBeInTheDocument();
  expect(within(people).getByText('Bob')).toBeInTheDocument();
  expect(
    within(people).getByRole('button', { name: 'Remove Bob' }),
  ).toBeVisible();
  await userEvent.type(screen.getByLabelText('Email'), 'c@x.io');
  await userEvent.click(screen.getByRole('button', { name: 'Share' }));
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'POST /agents/a1/shares')?.body).toEqual(
      { email: 'c@x.io' },
    ),
  );
});

it('shared user chats but sees no activity, owner settings or share form', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': { user: bob },
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'shared', state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /agents/a1/shares': {
      owner: me.user,
      shares: [{ user: bob, createdAt: '2030-01-01T00:00:00Z' }],
    },
  });
  renderApp('/a/a1');
  expect(
    await screen.findByRole('textbox', { name: 'Message' }),
  ).toBeInTheDocument();

  await userEvent.click(screen.getByRole('link', { name: 'Agent settings' }));
  const nav = await screen.findByRole('navigation', { name: 'Agent settings' });
  expect(within(nav).queryByRole('link', { name: 'Terminal' })).toBeNull();
  expect(within(nav).queryByRole('link', { name: 'Audit log' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
  await userEvent.click(within(nav).getByRole('link', { name: 'Sharing' }));
  await screen.findByText('People with access', { selector: 'h2' });
  expect(screen.queryByRole('button', { name: 'Share' })).toBeNull();
  expect(screen.getByRole('button', { name: 'Leave' })).toBeVisible();
});

const session = (over: Partial<Session> = {}): Session => ({
  id: 's1',
  agentId: 'a1',
  title: 'Fix the build',
  running: false,
  createdBy: me.user,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});

class FakeSocket {
  onopen?: () => void;
  onmessage?: (e: { data: string }) => void;
  onclose?: () => void;
  constructor(public url: string) {}
  close() {}
}

it('lands in the most recent thread across agents', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents': [
      agent({ id: 'a1', name: 'one', state: 'running' }),
      agent({ id: 'a2', name: 'two' }),
    ],
    'GET /agents/a1/sessions': [
      session({ id: 's1', title: 'Older', updatedAt: '2030-01-01T00:00:00Z' }),
    ],
    'GET /agents/a2/sessions': [
      session({
        id: 's2',
        agentId: 'a2',
        title: 'Newest',
        running: true,
        updatedAt: '2030-01-02T00:00:00Z',
      }),
    ],
    'GET /agents/a2': agent({ id: 'a2', name: 'two', state: 'running' }),
  });
  const { router } = renderApp('/');
  await waitFor(() => expect(router.state.location.href).toBe('/a/a2?s=s2'));
  const chats = await screen.findByRole('list', { name: 'Threads' });
  const rows = within(chats).getAllByRole('link');
  expect(rows.map((r) => r.textContent)).toEqual([
    expect.stringContaining('Newest'),
    expect.stringContaining('Older'),
  ]);
  expect(rows[0]).toHaveAttribute('aria-current', 'page');
  expect(rows[0].querySelector('.agent-avatar[data-active]')).not.toBeNull();
  // The sidebar search filters threads.
  await userEvent.type(
    screen.getByRole('searchbox', { name: 'Search threads, agents and apps' }),
    'old',
  );
  expect(within(chats).getAllByRole('link')).toHaveLength(1);
});

it('does not land in an agent that is being deleted', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents': [
      agent({ id: 'a1', name: 'one', state: 'running' }),
      agent({ id: 'a2', name: 'two', state: 'destroying' }),
    ],
    'GET /agents/a1/sessions': [
      session({ id: 's1', title: 'Older', updatedAt: '2030-01-01T00:00:00Z' }),
    ],
    'GET /agents/a2/sessions': [
      session({
        id: 's2',
        agentId: 'a2',
        title: 'Newest',
        updatedAt: '2030-01-02T00:00:00Z',
      }),
    ],
    'GET /agents/a1': agent({ id: 'a1', name: 'one', state: 'running' }),
  });
  const { router } = renderApp('/');
  await waitFor(() => expect(router.state.location.href).toBe('/a/a1?s=s1'));
  const chats = await screen.findByRole('list', { name: 'Threads' });
  expect(within(chats).queryByText('Newest')).not.toBeInTheDocument();
});

it('starts a thread from the draft composer', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [
      { id: 'claude-code', name: 'Claude Code', default: true },
    ],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [],
    'POST /agents/a1/sessions': () => ({
      status: 201,
      body: session({ id: 's9' }),
    }),
    'POST /sessions/s9/prompt': { status: 202 },
  });
  const { router } = renderApp('/a/a1');
  expect(
    await screen.findByRole('heading', { name: /Start a thread with builder/ }),
  ).toBeVisible();
  // The composer shows the harness (its logo, named in the title) and model.
  const picker = await screen.findByRole('button', {
    name: /Model for this conversation/,
  });
  await waitFor(() => expect(picker).toHaveAttribute('title', 'Claude Code'));
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Message' }),
    'build it{Enter}',
  );
  await waitFor(() => expect(router.state.location.href).toBe('/a/a1?s=s9'));
  expect(calls.find((c) => c.key === 'POST /sessions/s9/prompt')?.body).toEqual(
    { text: 'build it' },
  );
});

it('toggles the agent panel with its threads and manage links', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [session()],
  });
  const { router } = renderApp('/a/a1?s=s1');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Agent panel' }),
  );
  const panel = await screen.findByRole('complementary', {
    name: 'Agent panel',
  });
  expect(router.state.location.search).toEqual({ s: 's1', panel: 'overview' });
  const list = within(panel).getByRole('list', { name: 'Threads' });
  expect(within(list).getByText('Fix the build')).toBeVisible();
  expect(within(panel).getByRole('link', { name: /Triggers/ })).toHaveAttribute(
    'href',
    '/a/a1/settings?tab=triggers',
  );
  await userEvent.click(
    within(panel).getByRole('button', { name: 'Close panel' }),
  );
  expect(
    screen.queryByRole('complementary', { name: 'Agent panel' }),
  ).toBeNull();
});

it('a new thread starts with the model picked in the composer', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [],
    'GET /agents/a1/models': {
      harness: 'claude-code',
      source: 'harness',
      seenAt: '2030-01-01T00:00:00Z',
      switchable: true,
      customModels: false,
      models: [
        {
          id: 'opus',
          name: 'Opus 5.5',
          group: 'Anthropic',
          options: [
            {
              id: 'effort',
              name: 'Effort',
              kind: 'effort',
              values: [
                { value: 'low', name: 'Low' },
                { value: 'high', name: 'High' },
              ],
            },
          ],
        },
      ],
    },
    'POST /agents/a1/sessions': {
      id: 's1',
      agentId: 'a1',
      title: 'New session',
      running: false,
      createdBy: me.user,
      createdAt: '2030-01-01T00:00:00Z',
      updatedAt: '2030-01-01T00:00:00Z',
    },
    'PUT /sessions/s1/model': {},
    'POST /sessions/s1/prompt': { status: 202 },
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  const trigger = await screen.findByRole('button', {
    name: /Model for this conversation:/,
  });
  await user.click(trigger);
  await user.click(await screen.findByRole('option', { name: /Opus 5.5/ }));
  // The picker stays open: reasoning is set right after the model.
  await user.click(screen.getByRole('radio', { name: 'High' }));
  expect(trigger).toHaveTextContent('Opus 5.5 High');
  await user.type(
    screen.getByRole('textbox', { name: 'Message' }),
    'hi{Enter}',
  );
  await waitFor(() =>
    expect(calls.map((c) => c.key)).toContain('POST /sessions/s1/prompt'),
  );
  const keys = calls.map((c) => c.key);
  expect(keys.indexOf('PUT /sessions/s1/model')).toBeLessThan(
    keys.indexOf('POST /sessions/s1/prompt'),
  );
  expect(calls.find((c) => c.key === 'PUT /sessions/s1/model')?.body).toEqual({
    model: 'opus',
    options: { effort: 'high' },
  });
});

const logLines = [
  {
    seq: 1,
    at: '2030-01-01T00:00:00Z',
    level: 'info',
    source: 'machine',
    message: 'wake: machine started, waiting for sandboxd took=420ms',
  },
  {
    seq: 2,
    at: '2030-01-01T00:00:01Z',
    level: 'warn',
    source: 'tunnel',
    message: 'tunnel: rejected err="invalid boot token"',
  },
];

it('streams the activity log in its own panel tab', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [session()],
    'GET /agents/a1/activity': logLines,
  });
  const { router } = renderApp('/a/a1?s=s1&panel=activity');
  const panel = await screen.findByRole('complementary', {
    name: 'Agent panel',
  });
  const tab = within(panel).getByRole('tab', { name: 'Activity' });
  expect(tab).toHaveAttribute('aria-selected', 'true');
  expect(await within(panel).findByText(/invalid boot token/)).toBeVisible();
  expect(within(panel).getByTestId('live-log')).toHaveTextContent(
    'waiting for sandboxd',
  );
  expect(calls.some((c) => c.key === 'GET /agents/a1/activity')).toBe(true);
  // The workspace tabs: Overview, Diff, Files, Git, Preview, Terminal, Activity.
  expect(
    within(panel)
      .getAllByRole('tab')
      .map((t) => t.textContent),
  ).toEqual([
    'Overview',
    'Diff',
    'Files',
    'Git',
    'Preview',
    'Terminal',
    'Activity',
  ]);
  await userEvent.click(within(panel).getByRole('tab', { name: 'Overview' }));
  expect(router.state.location.search).toEqual({ s: 's1', panel: 'overview' });
  expect(screen.queryByTestId('live-log')).toBeNull();
});

it('shows the Activity tab of the panel while the chat waits', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'owner', state: 'sleeping' }),
    'GET /agents/a1/sessions': [session({ running: true })],
    'GET /agents/a1/activity': logLines,
  });
  const { router } = renderApp('/a/a1?s=s1');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Agent panel' }),
  );
  expect(screen.queryByRole('button', { name: /happening/ })).toBeNull();
  await userEvent.click(await screen.findByRole('tab', { name: 'Activity' }));
  expect(router.state.location.search).toEqual({ s: 's1', panel: 'activity' });
  const panel = await screen.findByRole('complementary', {
    name: 'Agent panel',
  });
  expect(await within(panel).findByText(/invalid boot token/)).toBeVisible();
});

const harnessTypes = [
  { id: 'claude-code', name: 'Claude Code', default: true },
  { id: 'codex', name: 'Codex', default: false },
  { id: 'opencode', name: 'OpenCode', default: false },
];
const claudeModels = {
  harness: 'claude-code',
  source: 'harness',
  seenAt: '2030-01-01T00:00:00Z',
  switchable: true,
  customModels: false,
  models: [{ id: 'opus', name: 'Opus 5.5', group: 'Anthropic' }],
  login: { source: 'account', connected: true, mine: true },
};
const codexModels = {
  harness: 'codex',
  source: 'fallback',
  switchable: true,
  customModels: false,
  models: [{ id: '', name: 'Default', group: 'OpenAI' }],
  login: { source: 'account', connected: true, mine: true },
};
const opencodeModels = {
  harness: 'opencode',
  source: 'harness',
  seenAt: '2030-01-01T00:00:00Z',
  switchable: true,
  customModels: true,
  models: [
    { id: 'anthropic/sonnet', name: 'Sonnet', group: 'anthropic' },
    { id: 'openai/gpt-5', name: 'GPT-5', group: 'openai' },
  ],
  login: { source: 'sandbox', connected: false, mine: true },
};

it('shows the reported Codex models in an open picker after the first turn', async () => {
  const streams: FakeSocket[] = [];
  stubGlobal(
    'WebSocket',
    class extends FakeSocket {
      constructor(url: string) {
        super(url);
        if (url.includes('/sessions/s1/')) streams.push(this);
      }
    },
  );
  let completed = false;
  mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({
      role: 'owner',
      state: 'running',
      harnesses: ['claude-code', 'codex'],
    }),
    'GET /agents/a1/sessions': [session({ harness: 'codex' })],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': () => ({
      body: completed
        ? {
            ...codexModels,
            source: 'harness',
            defaultModel: 'gpt-test',
            models: [
              { id: 'gpt-test', name: 'GPT Test' },
              { id: 'gpt-test-mini', name: 'GPT Test Mini' },
            ],
          }
        : codexModels,
    }),
    'GET /agents/a1/models?harness=opencode': opencodeModels,
    'GET /sessions/s1/queue': [],
  });
  renderApp('/a/a1?s=s1');
  await userEvent.click(
    await screen.findByRole('button', {
      name: 'Model for this conversation: Default',
    }),
  );
  expect(await screen.findByRole('option', { name: 'Default' })).toBeVisible();
  await waitFor(() => expect(streams[0]?.onmessage).toBeDefined());

  completed = true;
  act(() => {
    streams[0]?.onmessage?.({
      data: JSON.stringify({
        seq: 1,
        type: 'turn_end',
        data: { stopReason: 'end_turn' },
      }),
    });
  });

  expect(await screen.findByRole('option', { name: 'GPT Test' })).toBeVisible();
  expect(screen.getByRole('option', { name: 'GPT Test Mini' })).toBeVisible();
  expect(
    screen.getByRole('button', {
      name: 'Model for this conversation: GPT Test',
    }),
  ).toBeVisible();
});

it('a draft picks another installed harness without touching the agent', async () => {
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({
      role: 'owner',
      state: 'running',
      name: 'demo2',
      harnesses: ['claude-code', 'codex'],
    }),
    'GET /agents/a1/sessions': [],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  const trigger = await screen.findByRole('button', {
    name: /Model for this conversation:/,
  });
  expect(trigger).toHaveAttribute('title', 'Claude Code');
  await user.click(trigger);
  const list = await screen.findByRole('listbox', { name: 'Models' });
  await user.click(await screen.findByRole('tab', { name: 'Codex' }));
  const fallback = await within(list).findByRole('option', { name: 'Default' });
  expect(within(list).getAllByRole('option')).toEqual([fallback]);
  await user.click(fallback);
  // No question, no change to the agent: the new thread uses Codex.
  expect(screen.getByRole('dialog')).toBeVisible();
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: /Model for this conversation/ }),
    ).toHaveAttribute('title', 'Codex'),
  );
  expect(calls.some((c) => c.key === 'PATCH /agents/a1')).toBe(false);
});

it('restores the last picked harness, model, and effort on the global new-thread page', async () => {
  const builder = agent({
    role: 'owner',
    state: 'running',
    harnesses: ['claude-code', 'codex'],
  });
  mockApi({
    'GET /me': me,
    'GET /agents': [builder],
    'GET /agents/a1': builder,
    'GET /agents/a1/sessions': [],
    'GET /harnesses': harnessTypes,
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': {
      ...codexModels,
      source: 'harness',
      defaultModel: 'gpt-5',
      models: [
        {
          id: 'gpt-5',
          name: 'GPT-5',
          options: [
            {
              id: 'effort',
              name: 'Effort',
              kind: 'effort',
              values: [{ value: 'high', name: 'High' }],
            },
          ],
        },
      ],
    },
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  await user.click(await screen.findByRole('tab', { name: 'Codex' }));
  await user.click(await screen.findByRole('option', { name: 'GPT-5' }));
  await user.click(await screen.findByRole('radio', { name: 'High' }));
  cleanup();

  renderApp('/new');
  const restored = await screen.findByRole('button', {
    name: 'Model for this conversation: GPT-5 · High',
  });
  expect(restored).toHaveAttribute('title', 'Codex');
  await user.click(restored);
  expect(
    await screen.findByRole('radio', { name: 'High', checked: true }),
  ).toBeVisible();
});

it('installs a harness the agent lacks, then uses it for the draft', async () => {
  let installed = false;
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': () => ({
      status: 200,
      body: agent({
        role: 'owner',
        state: 'running',
        harnesses: installed ? ['claude-code', 'opencode'] : ['claude-code'],
      }),
    }),
    'GET /agents/a1/sessions': [],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
    'POST /agents/a1/harnesses': () => {
      installed = true;
      return {
        status: 200,
        body: agent({
          role: 'owner',
          state: 'running',
          harnesses: ['claude-code', 'opencode'],
        }),
      };
    },
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  const list = await screen.findByRole('listbox', { name: 'Models' });
  await user.click(await screen.findByRole('tab', { name: 'OpenCode' }));
  // Not installed: no models, one install button.
  expect(within(list).queryAllByRole('option')).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'Install OpenCode' }));
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'POST /agents/a1/harnesses')?.body,
    ).toEqual({ harness: 'opencode' }),
  );
  // Installed: all its models show.
  await user.click(await within(list).findByRole('option', { name: 'GPT-5' }));
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: /Model for this conversation/ }),
    ).toHaveAttribute('title', 'OpenCode'),
  );
  expect(calls.some((c) => c.key === 'PATCH /agents/a1')).toBe(false);
});

it('shows the server error of a refused install', async () => {
  mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
    'POST /agents/a1/harnesses': () => ({
      status: 400,
      body: { error: 'unknown harness codex' },
    }),
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  await user.click(await screen.findByRole('tab', { name: 'Codex' }));
  const confirm = screen.getByRole('group', { name: 'Install Codex' });
  await user.click(
    within(confirm).getByRole('button', { name: 'Install Codex' }),
  );
  expect(await within(confirm).findByRole('alert')).toHaveTextContent(
    'unknown harness',
  );
  expect(screen.getByRole('dialog')).toBeVisible();
});

it('shared users see only the current harness in the model picker', async () => {
  const { calls } = mockApi({
    'GET /me': { user: bob },
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({ role: 'shared', state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /agents/a1/models': claudeModels,
  });
  renderApp('/a/a1');
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  const list = await screen.findByRole('listbox', { name: 'Models' });
  expect(within(list).getByRole('option', { name: /Opus/ })).toBeVisible();
  expect(within(list).queryByRole('option', { name: /Codex/ })).toBeNull();
  expect(screen.queryByRole('tab', { name: 'Codex' })).toBeNull();
  expect(screen.queryByText(/switches/)).toBeNull();
  expect(screen.queryByRole('link', { name: 'Harness settings' })).toBeNull();
  // Not even asked: other harnesses are the owner's to see.
  expect(calls.some((c) => c.key.includes('models?harness'))).toBe(false);
});

const project = (over: Partial<Project> = {}): Project => ({
  id: 'p1',
  name: 'agenthold',
  slug: 'agenthold',
  description: '',
  instructions: '',
  sources: [
    { id: 'src1', name: 'agenthold', kind: 'repo', url: 'https://x/repo.git' },
  ],
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});

it('the sidebar groups threads under their project header', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /apps': [],
    'GET /agents': [agent({ id: 'a1', state: 'running' })],
    'GET /agents/a1': agent({ id: 'a1', state: 'running' }),
    'GET /agents/a1/sessions': [
      session({
        id: 's1',
        title: 'On a branch',
        updatedAt: '2030-01-02T00:00:00Z',
        git: { project: 'web', branch: 'feat/login' },
      }),
      session({ id: 's2', title: 'Plain', updatedAt: '2030-01-01T00:00:00Z' }),
    ],
  });
  renderApp('/a/a1?s=s2');
  const chats = await screen.findByRole('list', { name: 'Threads' });
  const [withGit, plain] = await waitFor(() => {
    const rows = within(chats).getAllByRole('link');
    expect(rows).toHaveLength(2);
    return rows;
  });
  expect(within(withGit).queryByTestId('chat-git')).toBeNull();
  expect(within(chats).getByRole('button', { name: /web/ })).toBeVisible();
  expect(
    within(chats).getByRole('button', { name: /No project/ }),
  ).toBeVisible();
  expect(within(plain).queryByTestId('chat-git')).toBeNull();
});

it('the sidebar search matches threads by project and branch', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /apps': [],
    'GET /agents': [agent({ id: 'a1', state: 'running' })],
    'GET /agents/a1': agent({ id: 'a1', state: 'running' }),
    'GET /agents/a1/sessions': [
      session({
        id: 's1',
        title: 'First',
        updatedAt: '2030-01-02T00:00:00Z',
        git: { project: 'storefront', branch: 'feat/login' },
      }),
      session({
        id: 's2',
        title: 'Second',
        updatedAt: '2030-01-01T00:00:00Z',
        git: { project: 'backend', branch: 'main' },
      }),
    ],
  });
  renderApp('/a/a1?s=s1');
  const chats = await screen.findByRole('list', { name: 'Threads' });
  await waitFor(() =>
    expect(within(chats).getAllByRole('link')).toHaveLength(2),
  );
  const search = screen.getByRole('searchbox', {
    name: 'Search threads, agents and apps',
  });
  await userEvent.type(search, 'storefr');
  expect(within(chats).getAllByRole('link')).toHaveLength(1);
  expect(within(chats).getByText('First')).toBeVisible();
  await userEvent.clear(search);
  await userEvent.type(search, 'feat/log');
  expect(within(chats).getAllByRole('link')).toHaveLength(1);
  expect(within(chats).getByText('First')).toBeVisible();
  await userEvent.clear(search);
  await userEvent.type(search, 'backend');
  expect(within(chats).getAllByRole('link')).toHaveLength(1);
  expect(within(chats).getByText('Second')).toBeVisible();
});

it('starting a chat with a selected project creates a project thread', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [
      { id: 'claude-code', name: 'Claude Code', default: true },
    ],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /projects': [project()],
    'POST /projects/p1/threads': () => ({
      status: 201,
      body: session({
        id: 's9',
        project: {
          id: 'p1',
          name: 'agenthold',
          direct: false,
          branch: 'agenthold/s9',
        },
      }),
    }),
    'POST /sessions/s9/prompt': { status: 202 },
  });
  const { router } = renderApp('/a/a1');
  const projects = await screen.findByRole('group', { name: 'Project' });
  await userEvent.click(
    await within(projects).findByRole('button', { name: 'agenthold' }),
  );
  expect(
    within(projects).getByRole('button', { name: 'agenthold' }),
  ).toHaveAttribute('aria-pressed', 'true');
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Message' }),
    'go{Enter}',
  );
  await waitFor(() => expect(router.state.location.href).toBe('/a/a1?s=s9'));
  expect(
    calls.find((c) => c.key === 'POST /projects/p1/threads')?.body,
  ).toEqual({ agentId: 'a1' });
  expect(calls.some((c) => c.key === 'GET /agents/a1/git/repos')).toBe(false);
});

it('lists projects by recency and restores the last explicit selection in a new draft', async () => {
  mockApi({
    'GET /me': me,
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /projects': [
      project({ id: 'p2', name: 'Backend' }),
      project({ id: 'p3', name: 'Docs' }),
      project({ id: 'p1', name: 'Agenthold' }),
    ],
  });
  renderApp('/a/a1');
  const projects = within(
    await screen.findByRole('group', { name: 'Project' }),
  );
  await userEvent.click(
    await projects.findByRole('button', { name: 'Backend' }),
  );
  await userEvent.click(projects.getByRole('button', { name: 'Docs' }));
  // Picking does not reorder; only starting a thread does.
  expect(projects.getAllByRole('button').map((b) => b.textContent)).toEqual([
    'No project',
    'Agenthold',
    'Backend',
    'Docs',
  ]);
  rememberProject('p3');
  rememberProject('p2');
  rememberProject('p3');
  await userEvent.click(screen.getByRole('radio', { name: 'Main checkout' }));
  cleanup();
  renderApp('/a/a1');
  expect(
    within(await screen.findByRole('group', { name: 'Project' }))
      .getAllByRole('button')
      .map((b) => b.textContent),
  ).toEqual(['No project', 'Docs', 'Backend', 'Agenthold']);
  cleanup();

  renderApp('/a/a1');
  const restored = within(
    await screen.findByRole('group', { name: 'Project' }),
  );
  expect(
    await restored.findByRole('button', { name: 'Docs', pressed: true }),
  ).toBeVisible();
  expect(screen.getByRole('radio', { name: 'New worktree' })).toBeChecked();
  await userEvent.click(restored.getByRole('button', { name: 'No project' }));
  rememberProject('');
  cleanup();

  renderApp('/a/a1');
  const cleared = within(await screen.findByRole('group', { name: 'Project' }));
  expect(
    await cleared.findByRole('button', { name: 'No project', pressed: true }),
  ).toBeVisible();
  expect(
    await cleared.findByRole('button', { name: 'Docs', pressed: false }),
  ).toBeVisible();
});

it('a ?cwd= preselects the repository of the draft', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /projects': [],
    'POST /agents/a1/sessions': () => ({
      status: 201,
      body: session({ id: 's9' }),
    }),
    'POST /sessions/s9/prompt': { status: 202 },
  });
  renderApp('/a/a1?cwd=projects/web');
  const projects = await screen.findByRole('group', { name: 'Project' });
  expect(within(projects).getByText('web')).toBeVisible();
  expect(
    within(projects).getByRole('button', { name: 'No project' }),
  ).toHaveAttribute('aria-pressed', 'false');
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Message' }),
    'hi{Enter}',
  );
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /agents/a1/sessions')).toBe(true),
  );
  expect(calls.find((c) => c.key === 'POST /agents/a1/sessions')?.body).toEqual(
    { cwd: 'projects/web' },
  );
});

it('a session on a branch shows it in the composer toolbar, copies and refreshes it', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [
      session({ git: { project: 'web', branch: 'feat/login' } }),
    ],
    'PATCH /sessions/s1/git': session({
      git: { project: 'web', branch: 'feat/login' },
    }),
  });
  renderApp('/a/a1?s=s1');
  const badge = await screen.findByTestId('session-git');
  expect(badge).toHaveTextContent('web');
  expect(badge).toHaveTextContent('feat/login');
  // One chip in the composer's toolbar, the branch without its project.
  expect(
    screen.getByRole('textbox', { name: 'Message' }).closest('form'),
  ).toContainElement(badge);
  const writeText = vi.fn(() => Promise.resolve());
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText },
    configurable: true,
  });
  await userEvent.click(
    within(badge).getByRole('button', { name: 'Copy branch name' }),
  );
  expect(writeText).toHaveBeenCalledWith('feat/login');
  expect(
    await within(badge).findByRole('button', { name: 'Branch name copied' }),
  ).toBeInTheDocument();
  await userEvent.click(
    within(badge).getByRole('button', { name: 'Refresh git branch' }),
  );
  await waitFor(() =>
    expect(calls.find((c) => c.key === 'PATCH /sessions/s1/git')?.body).toEqual(
      {
        refresh: true,
      },
    ),
  );
});

const diffOf = (additions: number, deletions: number) => ({
  mode: 'uncommitted',
  repo: {
    path: 'web',
    project: 'web',
    branch: 'feat/login',
    detached: false,
    dirty: true,
    ahead: 0,
    behind: 0,
    isWorktree: false,
  },
  files: [
    {
      path: 'a.ts',
      status: 'M',
      additions,
      deletions,
      binary: false,
      truncated: false,
    },
  ],
  additions,
  deletions,
  truncated: false,
});

it('shows a live status chip, the diff pill and the panel rail', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [
      session({
        running: true,
        git: { project: 'web', branch: 'feat/login', repoPath: 'web' },
      }),
    ],
    'GET /agents/a1/git/diff?path=web&mode=uncommitted': diffOf(42, 8),
  });
  const { router } = renderApp('/a/a1?s=s1');
  const status = await screen.findByTestId('thread-status');
  expect(status).toHaveAttribute('data-status', 'thinking');
  expect(status).toHaveTextContent(/^thinking · /);

  const pill = await screen.findByTestId('diff-pill');
  expect(pill).toHaveTextContent('+42 −8');
  await userEvent.click(pill);
  await waitFor(() =>
    expect(router.state.location.search).toEqual({ s: 's1', panel: 'diff' }),
  );

  const rail = screen.getByRole('navigation', { name: 'Panel tabs' });
  const diffTab = within(rail).getByRole('button', {
    name: 'Diff, 42 added and 8 removed lines',
  });
  expect(diffTab).toHaveAttribute('aria-pressed', 'true');
  await userEvent.click(within(rail).getByRole('button', { name: 'Files' }));
  await waitFor(() =>
    expect(router.state.location.search).toEqual({ s: 's1', panel: 'files' }),
  );
  // The open tab's button closes the panel.
  await userEvent.click(within(rail).getByRole('button', { name: 'Files' }));
  await waitFor(() =>
    expect(router.state.location.search).toEqual({ s: 's1' }),
  );
});

it('settles from the split button and shares from its menu', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents/a1': agent({ role: 'owner', state: 'sleeping' }),
    'GET /agents/a1/sessions': [session()],
    'POST /sessions/s1/settle': session({ settledAt: '2030-01-01T00:00:00Z' }),
  });
  renderApp('/a/a1?s=s1');
  expect(await screen.findByTestId('thread-status')).toHaveAttribute(
    'data-status',
    'idle',
  );
  const group = screen.getByRole('group', { name: 'Thread actions' });
  await userEvent.click(
    within(group).getByRole('button', { name: 'More thread actions' }),
  );
  const menu = within(group).getByRole('menu');
  expect(
    within(menu).getByRole('menuitem', { name: 'Agent settings' }),
  ).toBeVisible();
  await userEvent.click(
    within(menu).getByRole('menuitem', { name: 'Share thread…' }),
  );
  expect(await screen.findByRole('dialog')).toBeVisible();
  await userEvent.keyboard('{Escape}');
  await userEvent.click(
    within(group).getByRole('button', { name: 'Settle thread' }),
  );
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/s1/settle')).toBe(true),
  );
});

it('titles the browser tab after the open thread and its agent', async () => {
  stubGlobal('WebSocket', FakeSocket);
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents': [agent({ state: 'running' })],
    'GET /agents/a1': agent({ state: 'running' }),
    'GET /agents/a1/sessions': [session({ title: 'Fix the build' })],
  });
  const { router } = renderApp('/a/a1?s=s1');
  await waitFor(() => expect(document.title).toBe('Fix the build · builder'));
  await router.navigate({ to: '/a/$agentId', params: { agentId: 'a1' } });
  await waitFor(() => expect(document.title).toBe('builder'));
});

it('visualizes sub-threads and lets you jump into a codex sub-thread and back out to the parent', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const parent = session({
    id: 's1',
    title: 'Implement auth',
    git: { project: 'agenthold', branch: 'feat/auth' },
  });
  const sub = session({
    id: 's2',
    title: 'Review auth diff',
    harness: 'codex',
    running: true,
    cwd: 'projects/agenthold/.threads/abc',
    git: { project: 'agenthold', branch: 'feat/auth' },
    origin: {
      agentId: 'a1',
      agentName: 'builder',
      sessionId: 's1',
      sessionTitle: 'Implement auth',
    },
  });
  mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents': [agent({ role: 'owner', state: 'running' })],
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [parent, sub],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
  });

  const { router } = renderApp('/a/a1?s=s1');
  // Parent thread shows the active sub-thread strip so you can jump in.
  const bar = await screen.findByTestId('subthreads-bar');
  const jumpIn = within(bar).getByRole('link', { name: /Review auth diff/ });
  expect(jumpIn).toHaveAttribute('href', '/a/a1?s=s2');

  // A click opens it beside the parent, in a panel tab.
  await userEvent.click(jumpIn);
  await waitFor(() =>
    expect(router.state.location.search).toEqual({
      s: 's1',
      panel: 'thread:s2',
    }),
  );
  const panel = screen.getByRole('complementary', { name: 'Agent panel' });
  expect(
    within(panel).getByRole('tab', { name: 'Review auth diff' }),
  ).toHaveAttribute('aria-selected', 'true');
  expect(within(panel).getByTestId('panel-thread')).toBeVisible();

  // From there it moves to the main view, and the tab closes.
  await userEvent.click(
    within(panel).getByRole('button', { name: 'Open in main view' }),
  );
  await waitFor(() =>
    expect(router.state.location.search).toEqual({
      s: 's2',
      panel: 'overview',
    }),
  );
  expect(screen.queryByTestId('panel-thread')).toBeNull();

  // Sub-thread shows a Back to parent jump-out bar, Codex label, and shared worktree.
  const banner = await screen.findByTestId('subthread-banner');
  expect(banner).toHaveTextContent('Codex sub-thread');
  expect(banner).toHaveTextContent('Shared worktree');
  const backLink = within(banner).getByRole('link', {
    name: /Back to Implement auth/,
  });
  expect(backLink).toHaveAttribute('href', '/a/a1?s=s1');

  // Composer reflects the sub-thread's pinned Codex harness.
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: /Model for this conversation/ }),
    ).toHaveAttribute('title', 'Codex'),
  );

  // Jump right back out to the parent thread.
  await userEvent.click(backLink);
  await waitFor(() => expect(router.state.location.href).toBe('/a/a1?s=s1'));
});

it('switches harness and permission mode per thread without mutating the agent', async () => {
  stubGlobal('WebSocket', FakeSocket);
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({
      role: 'owner',
      state: 'running',
      harnesses: ['claude-code', 'codex'],
    }),
    'GET /agents/a1/sessions': [session({ id: 's1', harness: 'claude-code' })],
    'GET /agents/a1/models': claudeModels,
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
    'GET /sessions/s1/queue': [],
    'PATCH /sessions/s1/harness': session({ id: 's1', harness: 'codex' }),
    'PATCH /sessions/s1/settings': session({
      id: 's1',
      permissionMode: 'plan',
    }),
  });
  renderApp('/a/a1?s=s1');
  const user = userEvent.setup();

  // Switch harness inside thread -> PATCH /sessions/s1/harness (NEVER PATCH /agents/a1)
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  await user.click(await screen.findByRole('tab', { name: 'Codex' }));
  await user.click(screen.getByRole('option', { name: 'Default' }));
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PATCH /sessions/s1/harness')?.body,
    ).toEqual({ harness: 'codex', modelOptions: {} }),
  );
  expect(calls.some((c) => c.key === 'PATCH /agents/a1')).toBe(false);

  // The picker stays open after switching harnesses.
  expect(
    screen.getByRole('dialog', { name: /Choose model for this conversation/i }),
  ).toBeVisible();

  // Switch permission mode (in the model picker footer) -> PATCH /sessions/s1/settings
  await user.click(
    screen.getByRole('button', { name: 'Permission mode: Full access' }),
  );
  await user.click(screen.getByRole('menuitem', { name: /Plan/ }));
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PATCH /sessions/s1/settings')?.body,
    ).toEqual({ permissionMode: 'plan' }),
  );
});

it('launches parallel project worktree threads for Shift-clicked multi-models and supports Cmd+Enter background start', async () => {
  stubGlobal('WebSocket', FakeSocket);
  let seq = 0;
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': harnessTypes,
    'GET /agents/a1': agent({ role: 'owner', state: 'running' }),
    'GET /agents/a1/sessions': [],
    'GET /projects': [project()],
    'GET /agents/a1/models': {
      ...claudeModels,
      models: [
        { id: 'opus', name: 'Opus 5.5', group: 'Anthropic' },
        { id: 'sonnet', name: 'Sonnet 5.5', group: 'Anthropic' },
      ],
    },
    'GET /agents/a1/models?harness=codex': codexModels,
    'GET /agents/a1/models?harness=opencode': opencodeModels,
    'POST /projects/p1/threads': () => ({
      status: 201,
      body: session({ id: `s${++seq}`, title: `Run ${seq}` }),
    }),
    'PATCH /sessions/s1/settings': session({ id: 's1' }),
    'PATCH /sessions/s2/settings': session({ id: 's2' }),
    'POST /sessions/s1/prompt': { status: 202 },
    'POST /sessions/s2/prompt': { status: 202 },
  });
  const { router } = renderApp('/a/a1');
  const user = userEvent.setup();

  // Select project
  const projects = await screen.findByRole('group', { name: 'Project' });
  await user.click(
    await within(projects).findByRole('button', { name: 'agenthold' }),
  );

  // Shift-click two models
  await user.click(
    await screen.findByRole('button', { name: /Model for this conversation/ }),
  );
  await user.click(screen.getByRole('option', { name: 'Opus 5.5' }));
  fireEvent.click(screen.getByRole('option', { name: 'Sonnet 5.5' }), {
    shiftKey: true,
  });
  await user.keyboard('{Escape}');

  // Background start via Cmd+Enter -> stays on /a/a1, creates 2 separate worktree threads
  const box = screen.getByRole('textbox', { name: 'Message' });
  await user.type(box, 'Compare solutions');
  fireEvent.keyDown(box, { key: 'Enter', metaKey: true });

  expect(await screen.findByTestId('background-started')).toHaveTextContent(
    'Started 2 threads in background',
  );
  expect(router.state.location.href).toBe('/a/a1');
  expect(
    calls.filter((c) => c.key === 'POST /projects/p1/threads'),
  ).toHaveLength(2);
  expect(calls.some((c) => c.key === 'POST /sessions/s1/prompt')).toBe(true);
  expect(calls.some((c) => c.key === 'POST /sessions/s2/prompt')).toBe(true);
});
