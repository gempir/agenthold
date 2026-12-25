import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const user = { id: 'me', name: 'Alice', email: 'alice@example.com' };
const agent = (id: string, state: string) => ({
  id,
  name: id,
  state,
  owner: user,
  role: 'owner',
  createdAt: '2026-03-01',
});
const thread = (agentId: string, title: string, updatedAt: string) => ({
  agentId,
  title,
  id: title,
  createdBy: user,
  createdAt: updatedAt,
  updatedAt,
});

async function home() {
  mockApi({
    'GET /me': { user, role: 'user' },
    'GET /harnesses': [],
    'GET /agents': [
      agent('builder', 'running'),
      agent('review', 'sleeping'),
      agent('lab', 'unreachable'),
      agent('idle', 'running'),
    ],
    'GET /agents/builder/sessions': [
      thread('builder', 'Plan', '2026-03-01'),
      { ...thread('builder', 'Ship', '2026-03-03'), running: true },
    ],
    'GET /agents/review/sessions': [
      {
        ...thread('review', 'Check', '2026-03-04'),
        settledAt: '2026-03-04',
        origin: { agentId: 'builder', agentName: 'builder', sessionId: 'Plan' },
      },
    ],
    'GET /agents/lab/sessions': [thread('lab', 'Experiment', '2026-03-02')],
    'GET /agents/idle/sessions': [],
  });
  renderApp('/');
  const main = within(await screen.findByRole('main'));
  await main.findByRole('button', { name: /^review,/ });
  return main;
}

it('draws each agent as a planet, without titles or create buttons', async () => {
  const main = await home();
  expect(main.queryByRole('heading', { name: 'Agents' })).toBeNull();
  expect(main.queryByRole('link', { name: 'New thread' })).toBeNull();
  expect(main.queryByRole('button', { name: 'New agent' })).toBeNull();
  expect(
    main
      .getAllByRole('button', { name: /open threads?$/ })
      .map((b) => b.getAttribute('aria-label')),
  ).toEqual([
    'builder, 1 working, 2 open threads',
    'idle, Ready, 0 open threads',
    'lab, Offline, 1 open thread',
    'review, Asleep, 0 open threads',
  ]);
  // Working planets mark their globe active so it spins briskly; idle ones do not.
  const builderBtn = main.getByRole('button', { name: /^builder,/ });
  const idleBtn = main.getByRole('button', { name: /^idle,/ });
  expect(builderBtn.querySelector('.globe')).toHaveAttribute(
    'data-active',
    'true',
  );
  expect(builderBtn.querySelector('.globe-canvas')).not.toBeNull();
  expect(idleBtn.querySelector('.globe')).not.toHaveAttribute('data-active');

  // Threads only show inside a planet; hovering tells what is working.
  expect(main.queryByText('Ship')).toBeNull();
  await userEvent.hover(builderBtn);
  expect(await screen.findByRole('tooltip')).toHaveTextContent('Ship');
});

it('dives into a planet to list its threads, and filters them', async () => {
  const main = await home();
  await userEvent.click(main.getByRole('button', { name: /^builder,/ }));
  const view = within(
    await main.findByRole('region', { name: 'builder threads' }),
  );
  expect(view.getByRole('heading', { name: 'builder' })).toBeVisible();
  expect(
    main
      .getByRole('region', { name: 'builder threads' })
      .querySelector('.globe'),
  ).toHaveAttribute('data-active', 'true');
  const links = () =>
    within(view.getByRole('list', { name: 'Agent threads' }))
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'));
  expect(links()).toEqual(['/a/builder?s=Ship', '/a/builder?s=Plan']);
  const filters = within(view.getByRole('group', { name: 'Filter threads' }));
  await userEvent.click(filters.getByRole('button', { name: /^Working/ }));
  await waitFor(() => expect(links()).toEqual(['/a/builder?s=Ship']));
  await userEvent.click(view.getByRole('button', { name: 'Next agent' }));
  expect(
    await main.findByRole('region', { name: 'idle threads' }),
  ).toBeVisible();
  await userEvent.click(main.getByRole('button', { name: /All agents/ }));
  await waitFor(() =>
    expect(main.queryByRole('region', { name: /threads$/ })).toBeNull(),
  );
});

it('hides sleeping and offline planets from the filter menu', async () => {
  const main = await home();
  await userEvent.click(screen.getByRole('button', { name: 'Filters' }));
  await userEvent.click(
    screen.getByRole('menuitemcheckbox', { name: 'Hide sleeping' }),
  );
  await waitFor(() =>
    expect(main.queryByRole('button', { name: /^review,/ })).toBeNull(),
  );
  await userEvent.click(
    screen.getByRole('menuitemcheckbox', { name: 'Hide offline' }),
  );
  await waitFor(() =>
    expect(main.queryByRole('button', { name: /^lab,/ })).toBeNull(),
  );
  expect(main.getByRole('button', { name: /^builder,/ })).toBeVisible();
});

it('enters and exits full screen, hiding sidebar and home chrome', async () => {
  const main = await home();
  expect(screen.getByRole('complementary')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Filters' })).toBeVisible();
  expect(main.getByText(/4 agents/)).toBeVisible();

  await userEvent.click(screen.getByRole('button', { name: 'Full screen' }));

  expect(screen.queryByRole('complementary')).toBeNull();
  expect(screen.queryByRole('button', { name: 'Filters' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Open sidebar' })).toBeNull();
  expect(main.queryByText(/4 agents/)).toBeNull();
  expect(main.getByRole('button', { name: /^builder,/ })).toBeVisible();

  await userEvent.click(
    screen.getByRole('button', { name: 'Exit full screen' }),
  );

  expect(screen.getByRole('complementary')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Filters' })).toBeVisible();
  expect(main.getByText(/4 agents/)).toBeVisible();
});

it('exits full screen on Escape and on browser fullscreenchange', async () => {
  await home();
  await userEvent.click(screen.getByRole('button', { name: 'Full screen' }));
  expect(screen.queryByRole('complementary')).toBeNull();

  await userEvent.keyboard('{Escape}');
  expect(screen.getByRole('complementary')).toBeInTheDocument();

  await userEvent.click(screen.getByRole('button', { name: 'Full screen' }));
  expect(screen.queryByRole('complementary')).toBeNull();

  fireEvent(document, new Event('fullscreenchange'));
  expect(screen.getByRole('complementary')).toBeInTheDocument();
});

it('hides the cursor and exit button when idle in full screen and reveals on pointer move', async () => {
  await home();
  vi.useFakeTimers();
  try {
    fireEvent.click(screen.getByRole('button', { name: 'Full screen' }), {
      detail: 1,
      clientX: 400,
      clientY: 20,
    });
    expect(document.querySelector('.fullscreen-idle')).toBeNull();

    act(() => {
      vi.advanceTimersByTime(2500);
    });
    expect(document.querySelector('.fullscreen-idle')).not.toBeNull();

    // A synthetic pointermove at the same coordinates should not wake controls.
    fireEvent.pointerMove(window, { clientX: 400, clientY: 20 });
    expect(document.querySelector('.fullscreen-idle')).not.toBeNull();

    // Moving the pointer reveals the cursor and exit button again.
    fireEvent.pointerMove(window, { clientX: 420, clientY: 20 });
    expect(document.querySelector('.fullscreen-idle')).toBeNull();

    act(() => {
      vi.advanceTimersByTime(2500);
    });
    expect(document.querySelector('.fullscreen-idle')).not.toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Exit full screen' }));
    expect(document.querySelector('.fullscreen-idle')).toBeNull();
  } finally {
    // Work React scheduled on the fake timers would otherwise never run, and
    // block rendering in the test files that follow in this process.
    act(() => {
      vi.runOnlyPendingTimers();
    });
    vi.useRealTimers();
  }
});
