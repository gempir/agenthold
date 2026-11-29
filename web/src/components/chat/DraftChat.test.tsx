import { useState } from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { DraftChat } from './DraftChat';

function WorktreeDraft({ draftKey }: { draftKey: string }) {
  const [pending, setPending] = useState(false);
  return (
    <DraftChat
      draftKey={draftKey}
      heading="New chat"
      pending={pending}
      pendingLabel="Creating worktree…"
      onSend={() => setPending(true)}
    />
  );
}

it('shows the sent message, worktree notice, and working timer while starting', async () => {
  render(<WorktreeDraft draftKey="worktree-text" />);
  const prompt = 'Fix the failing tests on main';
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Message' }),
    prompt,
  );
  await userEvent.click(screen.getByRole('button', { name: 'Send' }));

  const message = screen.getByTestId('pending-message');
  const notice = screen.getByText('Creating worktree…');
  const working = screen.getByRole('status');
  expect(message).toHaveTextContent(prompt);
  expect(message.nextElementSibling).toBe(notice);
  expect(notice.nextElementSibling).toBe(working);
  expect(working).toHaveTextContent(/Working\s*\d+s/);
});

it('shows the submitted image while starting a worktree from an image-only message', async () => {
  render(<WorktreeDraft draftKey="worktree-image" />);
  await userEvent.upload(
    screen.getByLabelText('Choose files to attach'),
    new File(['image data'], 'image.png', { type: 'image/png' }),
  );
  await screen.findByRole('button', { name: 'Remove image.png' });
  await userEvent.click(screen.getByRole('button', { name: 'Send' }));

  expect(screen.getByAltText('Attached image')).toBeInTheDocument();
  expect(screen.getByText('Creating worktree…')).toBeInTheDocument();
});
