import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClientProvider } from '@tanstack/react-query';
import { expect, it, vi } from 'bun:test';
import type { TextFile } from '@/api/queries';
import { FileViewer, parseDelimited } from '@/components/workspace/FileViewer';
import { createTestQueryClient, mockApi } from '@/test-utils';

const file = (path: string, content: string, over: Partial<TextFile> = {}) => ({
  path,
  size: content.length,
  modTime: '2030-01-01T00:00:00Z',
  mimeType: 'text/plain',
  isBinary: false,
  truncated: false,
  content,
  ...over,
});

const enc = encodeURIComponent;

function renderViewer(
  path: string,
  routes: Record<string, unknown>,
  props: Partial<Parameters<typeof FileViewer>[0]> = {},
) {
  const api = mockApi(routes);
  const onOpenFile = vi.fn();
  render(
    <QueryClientProvider client={createTestQueryClient()}>
      <FileViewer
        agentId="a1"
        path={path}
        canUse
        composerKey="s1"
        onOpenFile={onOpenFile}
        {...props}
      />
    </QueryClientProvider>,
  );
  return { ...api, onOpenFile };
}

const GO = 'package main\n\nfunc main() {\n\tprintln("hi")\n}\n';

it('edits and saves with Cmd+S, showing unsaved changes', async () => {
  const { calls } = renderViewer('web/main.go', {
    [`GET /agents/a1/files/read?path=${enc('web/main.go')}`]: file(
      'web/main.go',
      GO,
    ),
    'PUT /agents/a1/files/write': file('web/main.go', '', { size: 60 }),
  });
  await userEvent.click(await screen.findByRole('button', { name: 'Edit' }));
  const editor = screen.getByRole('textbox', { name: 'Edit main.go' });
  expect(editor).toHaveValue(GO);
  expect(screen.queryByRole('img', { name: 'Unsaved changes' })).toBeNull();
  await userEvent.type(editor, '// end');
  expect(screen.getByRole('img', { name: 'Unsaved changes' })).toBeVisible();
  await userEvent.keyboard('{Meta>}s{/Meta}');
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /agents/a1/files/write')?.body,
    ).toEqual({
      path: 'web/main.go',
      content: `${GO}// end`,
    }),
  );
  expect(await screen.findByText('Saved')).toBeVisible();
  expect(screen.queryByRole('img', { name: 'Unsaved changes' })).toBeNull();
  await userEvent.click(screen.getByRole('button', { name: 'Done' }));
  expect(await screen.findByText('// end')).toBeVisible();
});

it('renders Markdown with a raw toggle and opens linked files', async () => {
  const { onOpenFile } = renderViewer('docs/guide.md', {
    [`GET /agents/a1/files/read?path=${enc('docs/guide.md')}`]: file(
      'docs/guide.md',
      '# Guide\n\nSee [setup](setup.md:4).\n',
    ),
  });
  expect(await screen.findByRole('heading', { name: 'Guide' })).toBeVisible();
  await userEvent.click(screen.getByRole('link', { name: 'setup' }));
  // Relative to the document's directory.
  expect(onOpenFile).toHaveBeenCalledWith('docs/setup.md', 4);
  await userEvent.click(screen.getByRole('radio', { name: 'raw' }));
  expect(screen.queryByRole('heading', { name: 'Guide' })).toBeNull();
  expect(screen.getByText('# Guide')).toBeVisible();
});

it('renders CSV as a table and HTML in a sandboxed frame', async () => {
  renderViewer('data.csv', {
    'GET /agents/a1/files/read?path=data.csv': file(
      'data.csv',
      'name,note\nada,"likes, commas"\n',
    ),
  });
  expect(
    await screen.findByRole('columnheader', { name: 'note' }),
  ).toBeVisible();
  expect(screen.getByRole('cell', { name: 'likes, commas' })).toBeVisible();
  expect(parseDelimited('a\tb\n1\t"x\ny"', '\t')).toEqual([
    ['a', 'b'],
    ['1', 'x\ny'],
  ]);
});

it('previews HTML without scripts', async () => {
  renderViewer('site/index.html', {
    [`GET /agents/a1/files/read?path=${enc('site/index.html')}`]: file(
      'site/index.html',
      '<h1>Hi</h1>',
    ),
  });
  const frame = await screen.findByTitle('index.html preview');
  expect(frame).toHaveAttribute('sandbox', '');
  expect(frame).toHaveAttribute('srcdoc', '<h1>Hi</h1>');
});
