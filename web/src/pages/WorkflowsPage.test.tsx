import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

function workflows(path = '/workflows') {
  const user = { id: 'u', name: 'Alice', email: 'alice@example.com' };
  const agent = {
    id: 'one',
    name: 'Writer',
    owner: user,
    role: 'owner',
    state: 'running',
    cpus: 4,
    memoryMb: 8192,
    diskGb: 32,
    createdAt: '2026-03-01T00:00:00Z',
  };
  const { calls } = mockApi({
    'GET /me': { user, role: 'user' },
    'GET /harnesses': [],
    'GET /agents': [
      agent,
      { ...agent, id: 'two', name: 'Reviewer', role: 'shared' },
    ],
    'GET /agents/one/sessions': [],
    'GET /agents/two/sessions': [],
    'GET /agents/one/schedules': [],
    'GET /agents/one/webhooks': [
      {
        agentId: 'one',
        id: 'hook',
        name: 'Incoming changes',
        sessionId: 's',
        enabled: true,
        promptTemplate: 'Read the diff',
        steps: ['Check style', 'Review'],
      },
    ],
    'GET /agents/two/schedules': [
      {
        agentId: 'two',
        id: 'daily',
        name: 'Daily report',
        sessionId: 't',
        enabled: false,
        cron: '@daily',
        timezone: 'UTC',
        prompt: 'Summarize',
      },
    ],
    'PUT /webhooks/hook': {},
    'POST /schedules/daily/run': {},
  });
  return { ...renderApp(path), calls };
}

it('links to all workflows from the sidebar and limits shared agents to running schedules', async () => {
  const { calls } = workflows();
  expect(
    await screen.findByRole('link', { name: 'Workflows' }),
  ).toHaveAttribute('href', '/workflows');
  const list = within(await screen.findByRole('list', { name: 'Workflows' }));
  await list.findByText('Incoming changes');
  await list.findByText('Daily report');
  expect(list.getAllByRole('button', { name: 'Edit' })).toHaveLength(1);
  expect(calls.some((c) => c.key === 'GET /agents/two/webhooks')).toBe(false);
  await userEvent.click(list.getByRole('button', { name: 'Run now' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'POST /schedules/daily/run')).toBe(true),
  );
});

it('redirects old settings links and keeps a response linked when a step moves', async () => {
  const { router, calls } = workflows('/a/one/settings?tab=triggers');
  await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
  expect(router.state.location.pathname).toBe('/workflows');
  expect(router.state.location.search).toMatchObject({ agent: 'one' });
  const prompt = screen.getByLabelText('Step 3 prompt') as HTMLTextAreaElement;
  prompt.setSelectionRange(6, 6);
  await userEvent.selectOptions(
    screen.getByLabelText('Insert response into step 3'),
    '1',
  );
  expect(prompt.value).toBe('Review{{steps.1.output}}');
  expect(screen.getByLabelText('Remove step 1')).toBeDisabled();
  await userEvent.click(screen.getByLabelText('Move step 1 down'));
  expect(prompt.value).toBe('Review{{steps.2.output}}');
  expect(screen.getByLabelText('Move step 3 up')).toBeDisabled();
  await userEvent.click(screen.getByRole('button', { name: 'Save workflow' }));
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /webhooks/hook')?.body,
    ).toMatchObject({
      promptTemplate: 'Check style',
      steps: ['Read the diff', 'Review{{steps.2.output}}'],
    }),
  );
});

it('shows the icon and the resource allocation in the agent menu and selected value', async () => {
  workflows();
  const filter = await screen.findByLabelText('Filter by agent');
  await screen.findByText('Daily report');
  await userEvent.click(filter);
  const item = await screen.findByRole('menuitemradio', { name: /Writer/ });
  function checkAgent(element: HTMLElement) {
    expect(
      within(element).getByRole('img', { name: 'Running' }),
    ).toBeInTheDocument();
    expect(within(element).getByTitle('CPUs')).toHaveTextContent('4 CPUs');
    expect(within(element).getByTitle('Memory')).toHaveTextContent('8 GiB');
    expect(within(element).getByTitle('Disk')).toHaveTextContent('32 GiB');
  }
  checkAgent(item);
  await userEvent.click(item);
  await waitFor(() => expect(filter).toHaveTextContent('Writer'));
  checkAgent(filter);
  await userEvent.click(screen.getByRole('button', { name: 'New workflow' }));
  const agent = screen.getByLabelText('Agent');
  checkAgent(agent);
  await userEvent.click(agent);
  expect(
    await screen.findByRole('menuitemradio', { name: /Writer/ }),
  ).toHaveAttribute('aria-checked', 'true');
  expect(screen.queryByRole('menuitemradio', { name: /Reviewer/ })).toBeNull();
});
