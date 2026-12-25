import { stubGlobal } from '@/test-setup';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import { expect, it, vi } from 'bun:test';
import { ToolCard } from './ToolCard';
import { UserMessage } from './UserMessage';
import type { ToolCall } from '@/lib/session';
import { createTestQueryClient } from '@/test-utils';

const at = '2030-01-01T00:00:00Z';
const PREVIEW = 'the first bytes';
const cut: ToolCall = {
  kind: 'tool',
  id: 't1',
  seq: 1,
  title: 'Bash',
  toolKind: 'execute',
  status: 'completed',
  content: [],
  locations: [],
  rawInput: { command: 'bun test' },
  rawOutput: PREVIEW,
  truncated: { rawOutput: { seq: 2, at } },
};

/** Answers event requests one by one, when the test says so. */
function deferredFetch() {
  const requests: {
    url: string;
    ok: (data: unknown, eventAt?: string) => void;
    fail: () => void;
  }[] = [];
  stubGlobal(
    'fetch',
    vi.fn(
      (req: Request) =>
        new Promise<Response>((resolve, reject) =>
          requests.push({
            url: req.url,
            ok: (data, eventAt = at) =>
              resolve(
                Response.json({ seq: 2, at: eventAt, type: 'update', data }),
              ),
            fail: () => reject(new TypeError('Failed to fetch')),
          }),
        ),
    ),
  );
  return requests;
}

function card(tool: ToolCall) {
  const client = createTestQueryClient();
  const ui = (t: ToolCall) => (
    <QueryClientProvider client={client}>
      <ToolCard tool={t} sessionId="s1" />
    </QueryClientProvider>
  );
  const view = render(ui(tool));
  return {
    update: (t: ToolCall) => view.rerender(ui(t)),
    toggle: () =>
      fireEvent.click(
        screen.getByTestId('tool-call').querySelector('button[aria-expanded]')!,
      ),
  };
}

it('loads a cut output when the card opens and never shows the preview', async () => {
  const requests = deferredFetch();
  const { toggle } = card(cut);
  expect(requests).toHaveLength(0);
  toggle();
  expect(screen.getByRole('status')).toHaveTextContent('Loading details');
  expect(screen.getByTestId('tool-input')).toHaveTextContent('bun test');
  expect(screen.queryByText(PREVIEW)).toBeNull();
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0].url).toEndWith('/api/v1/sessions/s1/events/2');
  requests[0].ok({ rawOutput: `${PREVIEW} and all the rest` });
  expect(await screen.findByTestId('tool-output')).toHaveTextContent(
    'and all the rest',
  );
  expect(screen.queryByRole('status')).toBeNull();
  // Opening it again needs no second request.
  toggle();
  toggle();
  expect(screen.getByTestId('tool-output')).toHaveTextContent('all the rest');
  expect(requests).toHaveLength(1);
});

it('says so when loading fails, without the preview, and retries', async () => {
  const requests = deferredFetch();
  const { toggle } = card(cut);
  toggle();
  await waitFor(() => expect(requests).toHaveLength(1));
  requests[0].fail();
  // One automatic retry comes first.
  await waitFor(() => expect(requests).toHaveLength(2), { timeout: 4000 });
  expect(screen.getByRole('status')).toBeInTheDocument();
  requests[1].fail();
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Couldn’t load the full details',
  );
  expect(screen.queryByText(PREVIEW)).toBeNull();
  expect(screen.queryByTestId('tool-output')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(await screen.findByRole('status')).toBeInTheDocument();
  await waitFor(() => expect(requests).toHaveLength(3));
  requests[2].ok({ rawOutput: 'whole output' });
  expect(await screen.findByTestId('tool-output')).toHaveTextContent(
    'whole output',
  );
});

it('refuses an event that a rewind replaced', async () => {
  const requests = deferredFetch();
  const { toggle } = card(cut);
  toggle();
  await waitFor(() => expect(requests).toHaveLength(1));
  requests[0].ok({ rawOutput: 'someone else' }, '2031-01-01T00:00:00Z');
  await waitFor(() => expect(requests).toHaveLength(2), { timeout: 4000 });
  requests[1].ok({ rawOutput: 'someone else' }, '2031-01-01T00:00:00Z');
  expect(await screen.findByRole('alert')).toHaveTextContent('rewound');
  expect(screen.queryByText('someone else')).toBeNull();
});

it('loads a cut diff that opens by itself', async () => {
  const requests = deferredFetch();
  const diff = (newText: string) => [
    { type: 'diff' as const, path: 'a.go', oldText: '', newText },
  ];
  card({
    ...cut,
    toolKind: 'edit',
    rawInput: undefined,
    content: diff('cut'),
    truncated: {
      content: { seq: 2, at },
      rawOutput: { seq: 2, at },
    },
  });
  expect(screen.getByRole('status')).toBeInTheDocument();
  expect(screen.queryByTestId('diff')).toBeNull();
  expect(screen.queryByText(PREVIEW)).toBeNull();
  await waitFor(() => expect(requests).toHaveLength(1));
  requests[0].ok({ content: diff('line one\nline two\n'), rawOutput: 'x' });
  expect(await screen.findByTestId('diff')).toHaveTextContent('+line two');
});

it('shows a whole live output that replaces the cut one while loading', async () => {
  const requests = deferredFetch();
  const { toggle, update } = card(cut);
  toggle();
  await waitFor(() => expect(requests).toHaveLength(1));
  update({ ...cut, rawOutput: 'live and whole', truncated: undefined });
  expect(screen.getByTestId('tool-output')).toHaveTextContent('live and whole');
  expect(screen.queryByRole('status')).toBeNull();
});

it('loads a referenced image by URL, and offers a retry when that fails', () => {
  render(
    <UserMessage
      text="look"
      sessionId="s1"
      images={[
        { mimeType: 'image/png', data: '', ref: { seq: 4, at, index: 0 } },
      ]}
    />,
  );
  const img = screen.getByAltText('Attached image');
  expect(img).toHaveAttribute(
    'src',
    `/api/v1/sessions/s1/events/4/images/0?at=${Date.parse(at)}`,
  );
  const view = screen.getByRole('button', { name: 'View attached image' });
  expect(view).toBeDisabled();
  expect(view).toHaveAttribute('aria-busy', 'true');
  fireEvent.error(img);
  expect(screen.getByRole('alert')).toHaveTextContent('Couldn’t load');
  fireEvent.click(screen.getByRole('button', { name: /Retry/ }));
  fireEvent.load(screen.getByAltText('Attached image'));
  expect(
    screen.getByRole('button', { name: 'View attached image' }),
  ).toBeEnabled();
});
