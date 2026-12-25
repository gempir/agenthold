import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'bun:test';
import Markdown from '@/components/chat/Markdown';

it('opens workspace file links in the viewer', async () => {
  const onOpenFile = vi.fn();
  render(
    <Markdown
      onOpenFile={onOpenFile}
      text={[
        'Changed [main.go:42](file:///home/agent/web/main.go)',
        'and [app.ts](src/app.ts#L7) and [docs](https://example.com/x.md).',
      ].join(' ')}
    />,
  );
  await userEvent.click(screen.getByRole('link', { name: 'main.go:42' }));
  // The line comes from the link text when the href has none.
  expect(onOpenFile).toHaveBeenCalledWith('/home/agent/web/main.go', 42);
  await userEvent.click(screen.getByRole('link', { name: 'app.ts' }));
  expect(onOpenFile).toHaveBeenLastCalledWith('src/app.ts', 7);
  const web = screen.getByRole('link', { name: 'docs' });
  expect(web).toHaveAttribute('target', '_blank');
  expect(web).not.toHaveAttribute('data-file-link');
  expect(onOpenFile).toHaveBeenCalledTimes(2);
});
