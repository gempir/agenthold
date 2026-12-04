import { stubGlobal } from '@/test-setup';
import { fireEvent, waitFor, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it } from 'bun:test';
import type { Agent, Session } from '@/api/queries';
import { SETTLED_OPEN_PREF } from '@/components/layout/Sidebar';
import { mockApi, renderApp } from '@/test-utils';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
};
const agent = (over: Partial<Agent> = {}): Agent => ({
  id: 'a1',
  name: 'web-dev',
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
  state: 'running',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  isTemplate: false,
  role: 'owner',
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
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
const settled = (i: number) =>
  session({
    id: `old${i}`,
    title: `Old thread ${i}`,
    updatedAt: `2029-12-${String(30 - i).padStart(2, '0')}T00:00:00Z`,
    settledAt: '2030-01-01T00:00:00Z',
    settledBy: 'auto',
  });

class FakeSocket {
  onopen?: () => void;
  onmessage?: (e: { data: string }) => void;
  onclose?: () => void;
  constructor(public url: string) {}
  close() {}
}

beforeEach(() => {
  localStorage.clear();
  stubGlobal('WebSocket', FakeSocket);
});

function setup(sessions: Session[]) {
  let list = sessions;
  const replace = (id: string, over: Partial<Session>) => {
    list = list.map((s) => (s.id === id ? { ...s, ...over } : s));
    return list.find((s) => s.id === id);
  };
  const { calls } = mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /apps': [],
    'GET /agents': [agent()],
    'GET /agents/a1': agent(),
    'GET /agents/a1/sessions': () => ({ body: list }),
    'POST /sessions/s1/pin': () => ({
      body: replace('s1', { pinnedAt: '2030-01-01T00:00:00Z' }),
    }),
    'POST /sessions/s1/unpin': () => ({
      body: replace('s1', { pinnedAt: undefined }),
    }),
    'POST /sessions/s1/snooze': () => ({
      body: replace('s1', { snoozed: true }),
    }),
    'POST /sessions/s1/unsnooze': () => ({
      body: replace('s1', { snoozed: false }),
    }),
    'POST /sessions/s1/settle': () => ({
      body: replace('s1', {
        settledAt: '2030-01-02T00:00:00Z',
        settledBy: 'user',
      }),
    }),
    'POST /sessions/old0/unsettle': () => ({
      body: replace('old0', { settledAt: undefined, settledBy: undefined }),
    }),
  });
  return { calls };
}

it('shows an unsent new chat in the sidebar and reopens its composer', async () => {
  const { calls } = setup([session()]);
  const { router } = renderApp('/new');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const composer = await screen.findByRole('textbox', { name: 'Message' });
  expect(within(threads).queryByRole('link', { name: /Draft/ })).toBeNull();

  await userEvent.type(composer, '   ');
  expect(within(threads).queryByRole('link', { name: /Draft/ })).toBeNull();
  await userEvent.type(composer, 'Finish the write-up');
  const draft = within(threads).getByRole('link', {
    name: 'Finish the write-up Draft',
  });
  expect(draft).toHaveAttribute('href', '/new?agent=a1');
  expect(calls.some((call) => call.key.startsWith('POST '))).toBe(false);

  await userEvent.click(
    within(threads).getByRole('link', { name: /Fix the build/ }),
  );
  await waitFor(() => expect(router.state.location.pathname).toBe('/a/a1'));
  await userEvent.click(draft);
  const reopened = await screen.findByDisplayValue(/Finish the write-up/);
  expect(reopened).toHaveValue('   Finish the write-up');
  await userEvent.clear(reopened);
  expect(within(threads).queryByRole('link', { name: /Draft/ })).toBeNull();
});

it('lists an image-only draft and restores the image after switching chats', async () => {
  const { calls } = setup([session()]);
  renderApp('/new');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const picker = await screen.findByLabelText('Choose files to attach');
  fireEvent.change(picker, {
    target: {
      files: [new File(['image'], 'draft.png', { type: 'image/png' })],
    },
  });
  const draft = await within(threads).findByRole('link', {
    name: 'draft.png Draft',
  });

  await userEvent.click(
    within(threads).getByRole('link', { name: /Fix the build/ }),
  );
  await waitFor(() => expect(screen.queryByAltText('draft.png')).toBeNull());
  await userEvent.click(draft);
  expect(await screen.findByAltText('draft.png')).toBeVisible();
  expect(calls.some((call) => call.key.startsWith('POST '))).toBe(false);

  await userEvent.click(screen.getByLabelText('Remove draft.png'));
  expect(
    within(threads).queryByRole('link', { name: 'draft.png Draft' }),
  ).toBeNull();
});

it('shows active threads as cards and settles one from its actions menu', async () => {
  const { calls } = setup([session(), settled(0)]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const card = (await within(threads).findByText('Fix the build')).closest(
    'li',
  )!;
  expect(within(card).queryByText('web-dev')).toBeNull();
  // Every row wears its agent's blob, and the time stays in the row.
  expect(card.querySelector('svg.agent-avatar')).toBeInTheDocument();
  expect(card.querySelector('time')).toHaveAttribute(
    'dateTime',
    '2030-01-01T00:00:00Z',
  );
  expect(within(card).getByRole('link')).toHaveAttribute(
    'title',
    expect.stringContaining('Fix the build'),
  );
  // Pin and Settle live in the menu, not as row buttons.
  expect(within(card).queryByRole('button', { name: /Settle|Pin/ })).toBeNull();
  await userEvent.click(
    within(card).getByRole('button', { name: 'Actions for Fix the build' }),
  );
  await userEvent.click(screen.getByRole('menuitem', { name: 'Settle' }));
  // The row collapses before the list drops it.
  expect(card).toHaveAttribute('data-leaving');
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/s1/settle')).toBe(true),
  );
  await waitFor(() =>
    expect(within(threads).queryByText('Fix the build')).toBeNull(),
  );
  expect(within(threads).getByText(/No active threads/)).toBeVisible();
  // It moved into the Settled section, and can be undone.
  const header = screen.getByRole('button', { name: /Settled/ });
  expect(header).toHaveTextContent('2');
  expect(screen.getByRole('status')).toHaveTextContent('Thread settled');
});

it('shows each row with its own agent blob', async () => {
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /apps': [],
    'GET /agents': [agent(), agent({ id: 'a2', name: 'reviewer' })],
    'GET /agents/a1/sessions': [session()],
    'GET /agents/a2/sessions': [
      session({ id: 's2', agentId: 'a2', title: 'Review it' }),
    ],
  });
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const card = (await within(threads).findByText('Review it')).closest('li')!;
  expect(card.querySelector('svg.agent-avatar')).toBeInTheDocument();
  expect(card.querySelector('.avatar-monogram')).toBeNull();
});

it('shows a thread whose agent left a background task running as watching', async () => {
  setup([
    session({
      id: 's1',
      title: 'Merge the PR',
      backgroundTasks: [
        {
          description: 'gh pr checks 146 --watch',
          startedAt: '2030-01-01T00:00:00Z',
        },
      ],
    }),
  ]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const row = (await within(threads).findByText('Merge the PR')).closest('li')!;
  expect(row).toHaveTextContent('Watching· gh pr checks 146 --watch');
  expect(
    within(row).getByRole('img', { name: 'watching in the background' }),
  ).toBeInTheDocument();
});

it('lists threads waiting for an approval or after a failed turn under Needs you', async () => {
  setup([
    session({
      id: 's1',
      title: 'Fix the build',
      running: true,
      awaitingPermission: true,
    }),
    session({ id: 's2', title: 'Broken turn', lastTurnFailed: true }),
    session({ id: 's3', title: 'Quiet thread' }),
  ]);
  renderApp('/settings/threads');
  const list = await screen.findByRole('list', {
    name: 'Threads that need you',
  });
  const rows = within(list).getAllByRole('link');
  expect(rows.map((r) => r.textContent)).toEqual([
    expect.stringContaining('Approve'),
    expect.stringContaining('Failed'),
  ]);
  expect(rows[0]).toHaveTextContent('Fix the build');
  expect(rows[0]).toHaveAttribute('href', '/a/a1?s=s1');
  const threads = screen.getByRole('list', { name: 'Threads' });
  const card = within(threads).getByText('Fix the build').closest('li')!;
  expect(
    within(card).getByRole('img', { name: 'waiting for you' }),
  ).toBeVisible();
  expect(within(card).getByText('Waiting for your approval')).toBeVisible();
});

it('hides Needs you when nothing waits', async () => {
  setup([session()]);
  renderApp('/settings/threads');
  await screen.findByText('Fix the build');
  expect(screen.queryByRole('region', { name: 'Needs you' })).toBeNull();
});

it('folds and unfolds the Settled section, remembering it, with Show more', async () => {
  setup([session(), ...Array.from({ length: 13 }, (_, i) => settled(i))]);
  renderApp('/settings/threads');
  const header = await screen.findByRole('button', { name: /Settled/ });
  await waitFor(() => expect(header).toHaveTextContent('13'));
  // Open by default.
  expect(header).toHaveAttribute('aria-expanded', 'true');
  const list = screen.getByRole('list', { name: 'Settled threads' });
  expect(within(list).getAllByRole('link')).toHaveLength(10);
  await userEvent.click(
    within(list).getByRole('button', { name: 'Show 3 more' }),
  );
  expect(within(list).getAllByRole('link')).toHaveLength(13);
  // Relative time of the last activity, right-aligned in the row.
  const row = within(list).getByText('Old thread 0').closest('a')!;
  expect(row).toHaveAttribute('href', '/a/a1?s=old0');

  await userEvent.click(header);
  expect(header).toHaveAttribute('aria-expanded', 'false');
  expect(localStorage.getItem(`agenthold.${SETTLED_OPEN_PREF}`)).toBe('0');
  expect(screen.queryByRole('list', { name: 'Settled threads' })).toBeNull();
});

it('unsettles a settled thread from its row', async () => {
  localStorage.setItem(`agenthold.${SETTLED_OPEN_PREF}`, '1');
  const { calls } = setup([settled(0)]);
  renderApp('/settings/threads');
  const list = await screen.findByRole('list', { name: 'Settled threads' });
  await userEvent.click(
    await within(list).findByRole('button', {
      name: 'Unsettle thread Old thread 0',
    }),
  );
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/old0/unsettle')).toBe(
      true,
    ),
  );
  const threads = screen.getByRole('list', { name: 'Threads' });
  expect(await within(threads).findByText('Old thread 0')).toBeVisible();
});

it('the search looks into settled threads too', async () => {
  setup([session(), settled(0), settled(1)]);
  renderApp('/settings/threads');
  await screen.findByRole('button', { name: /Settled/ });
  await userEvent.type(
    screen.getByRole('searchbox', { name: 'Search threads, agents and apps' }),
    'thread 1',
  );
  const list = screen.getByRole('list', { name: 'Settled threads' });
  expect(within(list).getAllByRole('link')).toHaveLength(1);
});

it('settles and unsettles from the thread view header', async () => {
  const { calls } = setup([session()]);
  renderApp('/a/a1?s=s1');
  await userEvent.click(
    await screen.findByRole('button', { name: 'Settle thread' }),
  );
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/s1/settle')).toBe(true),
  );
  expect(
    await screen.findByRole('button', { name: 'Unsettle thread' }),
  ).toBeInTheDocument();
  // The status chip beside the title says it is settled.
  expect(screen.getByTestId('thread-status')).toHaveAttribute(
    'data-status',
    'settled',
  );
});

it('groups active threads under their project, without project or branch in the row', async () => {
  setup([
    session({ git: { project: 'web', branch: 'feat/login' } }),
    { ...settled(0), git: { project: 'web', branch: 'fix/old-bug' } },
  ]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const header = await within(threads).findByRole('button', { name: /web/ });
  expect(header).toHaveAttribute('aria-expanded', 'true');
  expect(within(threads).queryByTestId('chat-git')).toBeNull();
  expect(screen.queryByText('feat/login')).toBeNull();
  const list = screen.getByRole('list', { name: 'Settled threads' });
  expect(within(list).queryByTestId('chat-branch')).toBeNull();
  await userEvent.click(header);
  expect(header).toHaveAttribute('aria-expanded', 'false');
});

it('switches the sidebar between threads, agents and apps from the footer bar', async () => {
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /agents': [
      agent({
        id: 'a1',
        name: 'web-dev',
        state: 'running',
        nodeName: 'korriban',
        diskBytes: 3.5 * 1024 ** 3,
      }),
      agent({
        id: 'a2',
        name: 'worker',
        state: 'stopping',
        move: {
          id: 'mv1',
          agentId: 'a2',
          fromNodeId: 'local',
          fromNodeName: 'scarif',
          toNodeId: 'node_k',
          toNodeName: 'korriban',
          state: 'copying',
          doneBytes: 1,
          totalBytes: 4,
          wasRunning: false,
          startedAt: '2030-01-01T00:00:00Z',
        },
      }),
    ],
    'GET /agents/a1/sessions': [session()],
    'GET /agents/a2/sessions': [],
    'GET /apps': [
      {
        id: 'ap1',
        name: 'demo-app',
        owner: me.user,
        cpus: 1,
        memoryMb: 1024,
        idleMinutes: 0,
        state: 'running',
        stateError: '',
        stateChangedAt: '2030-01-01T00:00:00Z',
        needsRebuild: false,
        isTemplate: false,
        role: 'owner',
        url: 'https://demo.apps.example.com/',
        links: {},
        createdAt: '2030-01-01T00:00:00Z',
        updatedAt: '2030-01-01T00:00:00Z',
      },
    ],
  });
  renderApp('/settings/threads');
  const nav = await screen.findByRole('navigation', { name: 'Sidebar' });

  expect(within(nav).queryByRole('link', { name: 'Projects' })).toBeNull();
  expect(within(nav).queryByRole('link', { name: 'Pull requests' })).toBeNull();
  expect(within(nav).getByRole('link', { name: 'Settings' })).toHaveAttribute(
    'href',
    '/settings',
  );
  expect(
    within(nav).getByRole('button', { name: 'Account menu' }),
  ).toBeVisible();

  const agentsBtn = await within(nav).findByRole('button', {
    name: 'Agents (2, 1 running)',
  });
  expect(agentsBtn).toHaveAttribute('title', 'Agents · 1 of 2 running');
  expect(agentsBtn).toHaveTextContent('1/2');
  const appsBtn = within(nav).getByRole('button', {
    name: 'Apps (1, 1 running)',
  });
  expect(within(nav).getByRole('list', { name: 'Threads' })).toBeVisible();

  // Clicking Agents switches the sidebar to list all agents.
  await userEvent.click(agentsBtn);
  expect(agentsBtn).toHaveAttribute('aria-pressed', 'true');
  expect(within(nav).queryByRole('list', { name: 'Threads' })).toBeNull();
  const agentsList = within(nav).getByRole('list', { name: 'Agents' });
  expect(within(agentsList).getByText('web-dev')).toBeVisible();
  expect(within(agentsList).getByText('worker')).toBeVisible();
  // A row opens the agent's settings and shows its size and node; its
  // hover button starts a new thread.
  const row = within(agentsList).getByText('web-dev').closest('a')!;
  expect(row).toHaveAttribute('href', '/a/a1/settings');
  expect(
    within(row).getByText('2 vCPU · 2.0 GiB · 3.5 GiB disk · korriban'),
  ).toBeVisible();
  expect(
    within(agentsList).getByRole('link', { name: 'New thread with web-dev' }),
  ).toHaveAttribute('href', '/a/a1');
  const moving = within(agentsList).getByText('worker').closest('a')!;
  expect(within(moving).getByText('Moving to korriban · 25%')).toBeVisible();
  expect(within(moving).getByRole('progressbar')).toHaveAttribute(
    'aria-valuenow',
    '25',
  );

  // Clicking Apps switches the sidebar to list apps.
  await userEvent.click(appsBtn);
  expect(appsBtn).toHaveAttribute('aria-pressed', 'true');
  expect(agentsBtn).toHaveAttribute('aria-pressed', 'false');
  const appsList = within(nav).getByRole('list', { name: 'Apps' });
  expect(within(appsList).getByText('demo-app')).toBeVisible();
  expect(within(appsList).getByText('demo.apps.example.com')).toBeVisible();

  // Clicking Apps again toggles back to Threads.
  await userEvent.click(appsBtn);
  expect(appsBtn).toHaveAttribute('aria-pressed', 'false');
  expect(within(nav).getByRole('list', { name: 'Threads' })).toBeVisible();
});

it('nests active sub-threads under their parent thread in the sidebar', async () => {
  setup([
    session({ id: 's1', title: 'Parent task' }),
    session({
      id: 's2',
      title: 'Codex helper',
      harness: 'codex',
      running: true,
      origin: {
        agentId: 'a1',
        agentName: 'web-dev',
        sessionId: 's1',
        sessionTitle: 'Parent task',
      },
    }),
  ]);
  renderApp('/settings/threads');
  const subList = await screen.findByRole('list', {
    name: 'Sub-threads of Parent task',
  });
  const link = within(subList).getByRole('link', { name: /Codex helper/ });
  expect(link).toHaveAttribute('href', '/a/a1?s=s2');
  expect(within(link).getByRole('img', { name: 'running' })).toBeVisible();
});

it('shows a static waiting icon and animates the agent for an idle thread with queued messages', async () => {
  setup([session({ queuedCount: 2 })]);
  renderApp('/settings/threads');
  const link = await screen.findByRole('link', { name: /Fix the build/ });
  expect(within(link).getByRole('img', { name: 'waiting' })).toBeVisible();
  expect(within(link).getByText('2 follow-ups queued')).toBeVisible();
});

it('puts pinned threads first and shows Snoozed above Settled', async () => {
  setup([
    session({ id: 'run', title: 'Running work', running: true }),
    session({ id: 'idle', title: 'Scratch work' }),
    session({
      id: 'pin',
      title: 'Pinned work',
      pinnedAt: '2030-01-01T00:00:00Z',
      updatedAt: '2029-01-01T00:00:00Z',
    }),
    session({ id: 'sleep', title: 'Sleeping work', snoozed: true }),
    settled(0),
  ]);
  renderApp('/settings/threads');
  const nav = await screen.findByRole('navigation', { name: 'Sidebar' });
  const threads = within(nav).getByRole('list', { name: 'Threads' });
  await within(threads).findByText('Pinned work');
  const rows = within(threads).getAllByRole('link');
  expect(rows.map((row) => row.textContent)).toEqual([
    expect.stringContaining('Pinned work'),
    expect.stringContaining('Running work'),
    expect.stringContaining('Scratch work'),
  ]);
  expect(within(rows[0]).getByRole('img', { name: 'Pinned' })).toBeVisible();
  expect(within(nav).queryByRole('heading', { name: 'Pinned' })).toBeNull();
  expect(within(nav).queryByRole('checkbox')).toBeNull();

  const snoozed = within(nav).getByRole('button', { name: /^Snoozed/ });
  const settledHeader = within(nav).getByRole('button', { name: /^Settled/ });
  expect(snoozed.compareDocumentPosition(settledHeader)).toBe(
    Node.DOCUMENT_POSITION_FOLLOWING,
  );
  expect(snoozed).toHaveAttribute('aria-expanded', 'true');
  expect(
    within(nav).getByRole('list', { name: 'Snoozed threads' }),
  ).toHaveTextContent('Sleeping work');
  await userEvent.click(snoozed);
  expect(snoozed).toHaveAttribute('aria-expanded', 'false');
  expect(
    within(nav).queryByRole('list', { name: 'Snoozed threads' }),
  ).toBeNull();
});

it('opens the command palette and navigates quick actions by keyboard', async () => {
  setup([session()]);
  renderApp('/settings/threads');
  await screen.findByRole('list', { name: 'Threads' });
  await userEvent.keyboard('{Control>}k{/Control}');
  const input = await screen.findByRole('combobox', {
    name: 'Search commands and threads',
  });
  await userEvent.type(input, 'Toggle theme');
  expect(
    screen.getByRole('option', { name: 'Toggle theme' }),
  ).toBeInTheDocument();
  await userEvent.keyboard('{ArrowDown}{Enter}');
  expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull();
});

it('pins a thread and restores it with Undo', async () => {
  const { calls } = setup([session()]);
  renderApp('/settings/threads');
  await screen.findByText('Fix the build');
  const active = screen.getByRole('list', { name: 'Threads' });
  await userEvent.click(
    within(active).getByRole('button', { name: 'Actions for Fix the build' }),
  );
  await userEvent.click(screen.getByRole('menuitem', { name: 'Pin' }));
  expect(
    await within(active).findByRole('img', { name: 'Pinned' }),
  ).toBeVisible();
  await userEvent.click(screen.getByRole('button', { name: 'Undo' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/s1/unpin')).toBe(true),
  );
});

it('snoozes from the actions menu and wakes a thread', async () => {
  const { calls } = setup([session()]);
  renderApp('/settings/threads');
  await screen.findByText('Fix the build');
  await userEvent.click(
    screen.getByRole('button', { name: 'Actions for Fix the build' }),
  );
  await userEvent.click(screen.getByRole('menuitem', { name: '1 hour' }));
  await waitFor(() =>
    expect(
      screen.getByRole('list', { name: 'Snoozed threads' }),
    ).toHaveTextContent('Fix the build'),
  );
  const list = screen.getByRole('list', { name: 'Snoozed threads' });
  await userEvent.click(within(list).getByRole('button', { name: 'Wake' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /sessions/s1/unsnooze')).toBe(
      true,
    ),
  );
});

it('marks a thread whose last turn errored as Failed, not Done', async () => {
  setup([session({ lastTurnFailed: true })]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const card = (await within(threads).findByText('Fix the build')).closest(
    'li',
  )!;
  expect(within(card).getByText('Failed')).toBeVisible();
  expect(within(card).queryByText('Done')).toBeNull();
});

it('shows an amber Retry attempt badge in the sidebar while a thread is automatically retrying', async () => {
  setup([
    session({
      running: true,
      retry: {
        attempt: 2,
        maxAttempts: 3,
        status: 'waiting',
        reason: 'The server restarted during this turn',
      },
    }),
  ]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const card = (await within(threads).findByText('Fix the build')).closest(
    'li',
  )!;
  expect(within(card).getByText('Retry 2/3')).toBeVisible();
});

it('lists threads with a scheduled wake-up in an open Scheduled section above Settled', async () => {
  const soon = new Date(Date.now() + 12 * 60_000).toISOString();
  const later = new Date(Date.now() + 3 * 3600_000).toISOString();
  const past = new Date(Date.now() - 60_000).toISOString();
  setup([
    session({ id: 'idle', title: 'Scratch work' }),
    session({ id: 'late', title: 'Nightly check', wakesAt: later }),
    session({ id: 'ci', title: 'Watch CI', wakesAt: soon }),
    session({ id: 'due', title: 'Due now', wakesAt: past }),
    session({
      id: 'busy',
      title: 'Still working',
      running: true,
      wakesAt: later,
    }),
    settled(0),
  ]);
  renderApp('/settings/threads');
  const nav = await screen.findByRole('navigation', { name: 'Sidebar' });
  const scheduledHeader = await within(nav).findByRole('button', {
    name: /^Scheduled/,
  });
  const settledHeader = within(nav).getByRole('button', { name: /^Settled/ });
  expect(scheduledHeader.compareDocumentPosition(settledHeader)).toBe(
    Node.DOCUMENT_POSITION_FOLLOWING,
  );
  expect(scheduledHeader).toHaveAttribute('aria-expanded', 'true');
  const list = within(nav).getByRole('list', { name: 'Scheduled threads' });
  const rows = within(list).getAllByRole('link');
  expect(rows.map((r) => r.textContent)).toEqual([
    expect.stringContaining('Due now'),
    expect.stringContaining('Watch CI'),
    expect.stringContaining('Nightly check'),
  ]);
  expect(rows[0]).toHaveTextContent('soon');
  expect(rows[1]).toHaveTextContent(/in 1[12]m/);
  expect(rows[2]).toHaveTextContent(/in [23]h/);

  // Not among the active threads; a thread still running its turn stays there.
  const threads = within(nav).getByRole('list', { name: 'Threads' });
  expect(within(threads).queryByText('Watch CI')).toBeNull();
  expect(within(threads).getByText('Still working')).toBeVisible();

  // Folding is remembered.
  await userEvent.click(scheduledHeader);
  expect(scheduledHeader).toHaveAttribute('aria-expanded', 'false');
  expect(localStorage.getItem('agenthold.sidebar.scheduledOpen')).toBe('0');
});

it('reflects offline and sleeping agent states on sidebar thread avatars', async () => {
  localStorage.setItem(`agenthold.${SETTLED_OPEN_PREF}`, '1');
  const sleeping = agent({ id: 'a1', name: 'web-dev', state: 'sleeping' });
  const offline = agent({
    id: 'a2',
    name: 'lab-runner',
    state: 'unreachable',
  });
  mockApi({
    'GET /me': me,
    'GET /harnesses': [],
    'GET /apps': [],
    'GET /agents': [sleeping, offline],
    'GET /agents/a1': sleeping,
    'GET /agents/a2': offline,
    'GET /agents/a1/sessions': [
      session({ id: 's1', agentId: 'a1', title: 'Asleep active thread' }),
      settled(0),
    ],
    'GET /agents/a2/sessions': [
      session({ id: 's2', agentId: 'a2', title: 'Offline active thread' }),
      session({
        id: 'old1',
        agentId: 'a2',
        title: 'Offline settled thread',
        updatedAt: '2029-12-29T00:00:00Z',
        settledAt: '2030-01-01T00:00:00Z',
        settledBy: 'user',
      }),
    ],
  });
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  const asleepCard = (
    await within(threads).findByText('Asleep active thread')
  ).closest('li')!;
  expect(asleepCard.querySelector('svg.agent-avatar')).toHaveAttribute(
    'data-mood',
    'asleep',
  );
  const offlineCard = within(threads)
    .getByText('Offline active thread')
    .closest('li')!;
  expect(offlineCard.querySelector('svg.agent-avatar')).toHaveAttribute(
    'data-mood',
    'offline',
  );

  const settledList = screen.getByRole('list', { name: 'Settled threads' });
  const asleepSettled = within(settledList)
    .getByText('Old thread 0')
    .closest('li')!;
  expect(asleepSettled.querySelector('svg.agent-avatar')).toHaveAttribute(
    'data-mood',
    'asleep',
  );
  const offlineSettled = within(settledList)
    .getByText('Offline settled thread')
    .closest('li')!;
  expect(offlineSettled.querySelector('svg.agent-avatar')).toHaveAttribute(
    'data-mood',
    'offline',
  );
});
