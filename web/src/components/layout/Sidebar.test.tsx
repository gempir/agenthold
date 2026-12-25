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

it('keeps a pinned thread in the main sidebar after settling it', async () => {
  const { calls } = setup([session({ pinnedAt: '2030-01-01T00:00:00Z' })]);
  renderApp('/a/a1?s=s1');

  const threads = await screen.findByRole('list', { name: 'Threads' });
  expect(await screen.findByText('Pinned')).toBeVisible();

  await userEvent.click(
    await within(threads).findByRole('button', {
      name: 'Settle thread Fix the build',
    }),
  );

  expect(await screen.findByText('Settled')).toBeVisible();
  expect(screen.getByText('Pinned')).toBeVisible();
  expect(within(threads).getByText('Fix the build')).toBeVisible();
  expect(screen.queryByRole('button', { name: /^Settled/ })).toBeNull();
  expect(calls.some((c) => c.key === 'POST /sessions/s1/settle')).toBe(true);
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

it('the search looks into settled threads too', async () => {
  setup([session(), settled(0), settled(1)]);
  renderApp('/settings/threads');
  await screen.findByRole('button', { name: /Settled/ });
  await userEvent.type(
    screen.getByRole('searchbox', { name: 'Search threads and agents' }),
    'thread 1',
  );
  const list = screen.getByRole('list', { name: 'Settled threads' });
  expect(within(list).getAllByRole('link')).toHaveLength(1);
});

it('groups active threads under their project, without project or branch in the row', async () => {
  setup([
    session({ git: { project: 'web', branch: 'feat/login' } }),
    session({
      id: 's2',
      title: 'Tune the API',
      git: { project: 'api', branch: 'main' },
    }),
    { ...settled(0), git: { project: 'web', branch: 'fix/old-bug' } },
  ]);
  renderApp('/settings/threads');
  const threads = await screen.findByRole('list', { name: 'Threads' });
  await within(threads).findByRole('button', { name: /api/ });
  const header = await within(threads).findByRole('button', { name: /web/ });
  expect(header).toHaveAttribute('aria-expanded', 'true');
  expect(within(threads).queryByTestId('chat-git')).toBeNull();
  expect(screen.queryByText('feat/login')).toBeNull();
  const list = screen.getByRole('list', { name: 'Settled threads' });
  expect(within(list).queryByTestId('chat-branch')).toBeNull();
  await userEvent.click(header);
  expect(header).toHaveAttribute('aria-expanded', 'false');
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
