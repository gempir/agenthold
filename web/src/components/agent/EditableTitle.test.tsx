import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClientProvider } from '@tanstack/react-query';
import { expect, it } from 'bun:test';
import type { Session } from '@/api/queries';
import { EditableTitle } from '@/components/agent/EditableTitle';
import { createTestQueryClient, mockApi } from '@/test-utils';

const me = { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' };
const session: Session = {
  id: 's1',
  agentId: 'a1',
  title: 'Fix login',
  running: false,
  createdBy: me,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
};

const setup = (canRename = true) => {
  const api = mockApi({
    'PATCH /sessions/s1': { ...session, title: 'Better name' },
    'GET /agents/a1/sessions': [],
  });
  render(
    <QueryClientProvider client={createTestQueryClient()}>
      <EditableTitle session={session} canRename={canRename} />
    </QueryClientProvider>,
  );
  return api;
};

it('renames the thread on Enter', async () => {
  const api = setup();
  await userEvent.click(screen.getByRole('button', { name: /Rename thread/ }));
  const input = screen.getByRole('textbox', { name: 'Thread title' });
  await userEvent.clear(input);
  await userEvent.type(input, 'Better name{Enter}');
  await waitFor(() =>
    expect(api.calls.find((c) => c.key === 'PATCH /sessions/s1')?.body).toEqual(
      { title: 'Better name' },
    ),
  );
});
