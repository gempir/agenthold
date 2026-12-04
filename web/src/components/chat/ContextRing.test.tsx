import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'bun:test';
import { ContextRing } from '@/components/chat/ContextRing';

it('shows the numbers and compacts from the ring', async () => {
  const onCompact = vi.fn();
  render(
    <ContextRing
      usage={{ used: 54_300, size: 1_000_000 }}
      native
      onCompact={onCompact}
    />,
  );
  const ring = screen.getByRole('button', {
    name: /^Context window: .* \(5%\)$/,
  });
  await userEvent.click(ring);
  const card = screen.getByRole('dialog', { name: 'Context window' });
  expect(card).toHaveTextContent('54,300 of 1,000,000 tokens');
  await userEvent.click(screen.getByRole('button', { name: 'Compact now' }));
  expect(onCompact).toHaveBeenCalled();
  expect(screen.queryByRole('dialog', { name: 'Context window' })).toBeNull();
});

it('warns when nearly full and offers a summary without /compact', async () => {
  render(
    <ContextRing
      usage={{ used: 180_000, size: 200_000 }}
      native={false}
      onCompact={() => {}}
    />,
  );
  const ring = screen.getByRole('button', { name: /Context window/ });
  expect(ring).toHaveTextContent('90%');
  await userEvent.click(ring);
  expect(
    screen.getByRole('button', { name: 'Summarize to free context' }),
  ).toBeVisible();
});

it('renders nothing without usage', () => {
  const { container } = render(
    <ContextRing usage={null} native onCompact={() => {}} />,
  );
  expect(container).toBeEmptyDOMElement();
});
