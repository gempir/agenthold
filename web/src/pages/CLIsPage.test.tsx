import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { stubGlobal } from '@/test-setup';
import { mockApi, renderApp } from '@/test-utils';

const user = {
  admin: false,
  user: { id: 'u1', name: 'Alice', email: 'alice@example.com', avatarUrl: '' },
};

const cliLoginCLI = {
  id: 'cli_ops',
  scope: 'org' as const,
  slug: 'ops-cli',
  name: 'Ops CLI',
  description: 'Interactive login CLI.',
  enabled: true,
  hasMcp: false,
  authMode: 'cli_login' as const,
  callbackMode: 'auto' as const,
  connected: false,
  source: 'none' as const,
  label: '',
  inSandbox: true,
  hasOrgFallback: false,
  orgFallbackLabel: '',
  allowOrgFallback: false,
};

class MockWebSocket {
  static OPEN = 1;
  static CLOSED = 3;
  static instances: MockWebSocket[] = [];

  url: string;
  binaryType = 'blob';
  readyState = MockWebSocket.OPEN;
  sent: (string | Uint8Array)[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: (() => void) | null = null;

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
    queueMicrotask(() => this.onopen?.());
  }

  send(data: string | Uint8Array) {
    this.sent.push(data);
  }

  close() {
    this.readyState = MockWebSocket.CLOSED;
    this.onclose?.();
  }

  emit(data: string | ArrayBuffer) {
    this.onmessage?.({ data } as MessageEvent);
  }
}

it('opens an interactive terminal dialog for CLI login, surfaces links, replays localhost callbacks, and completes', async () => {
  MockWebSocket.instances = [];
  stubGlobal('WebSocket', MockWebSocket);

  mockApi({
    'GET /me': user,
    'GET /me/clis': [cliLoginCLI],
  });

  renderApp('/settings/clis');

  const section = await screen.findByRole('region', { name: 'Ops CLI' });
  expect(within(section).getByText('stored in sandbox')).toBeVisible();
  await userEvent.click(
    within(section).getByRole('button', { name: 'Sign in' }),
  );
  await userEvent.click(
    within(section).getByRole('button', { name: 'Start sign-in' }),
  );

  const dialog = await screen.findByRole('dialog', {
    name: 'Sign in to Ops CLI',
  });
  await waitFor(() => expect(MockWebSocket.instances.length).toBe(1));
  const ws = MockWebSocket.instances[0];
  expect(ws.url).toContain('/api/v1/me/clis/cli_ops/cli-login/terminal?');

  // Localhost callback input stays hidden until requested or needed.
  expect(
    within(dialog).queryByLabelText('Deliver localhost callback URL'),
  ).toBeNull();

  // Server emits first sign-in URL, then updates to a second URL (e.g. Bitbucket token page).
  act(() => {
    ws.emit(
      JSON.stringify({
        type: 'url',
        url: 'https://auth.atlassian.com/oauth/activate?user_code=ABCD-1234',
      }),
    );
  });
  expect(
    await within(dialog).findByRole('link', { name: /Open sign-in link/ }),
  ).toHaveAttribute(
    'href',
    'https://auth.atlassian.com/oauth/activate?user_code=ABCD-1234',
  );

  act(() => {
    ws.emit(
      JSON.stringify({
        type: 'url',
        url: 'https://id.atlassian.com/manage-profile/security/api-tokens?appId=bitbucket',
      }),
    );
  });
  await waitFor(() =>
    expect(
      within(dialog).getByRole('link', { name: /Open sign-in link/ }),
    ).toHaveAttribute(
      'href',
      'https://id.atlassian.com/manage-profile/security/api-tokens?appId=bitbucket',
    ),
  );

  // Server requests localhost callback helper; verify Bitwarden ignore attribute and delivery.
  act(() => {
    ws.emit(JSON.stringify({ type: 'needs_callback', needed: true }));
  });
  const cbInput = await within(dialog).findByLabelText(
    'Deliver localhost callback URL',
  );
  expect(cbInput).toHaveAttribute('data-bwignore', 'true');
  expect(cbInput).toHaveAttribute('autocomplete', 'off');

  await userEvent.type(cbInput, 'http://localhost:8765/callback?code=ok');
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Deliver' }),
  );
  expect(ws.sent).toContain(
    JSON.stringify({
      type: 'callback',
      url: 'http://localhost:8765/callback?code=ok',
    }),
  );

  act(() => {
    ws.emit(
      JSON.stringify({
        type: 'callback_result',
        ok: true,
        message: 'Callback delivered to the sign-in process.',
      }),
    );
  });
  expect(
    await within(dialog).findByText(
      'Callback delivered to the sign-in process.',
    ),
  ).toBeVisible();

  // Completing the flow shows confirmation and Done button.
  act(() => {
    ws.emit(
      JSON.stringify({
        type: 'completed',
        label: 'Signed in (2 files)',
        message: 'Connected Signed in (2 files).',
      }),
    );
  });
  expect(
    await within(dialog).findByText(/Connected Signed in \(2 files\)\./),
  ).toBeVisible();
  expect(within(dialog).getByRole('button', { name: 'Done' })).toBeVisible();
});

it('shows an error alert and retry button when the CLI login terminal exits with an error', async () => {
  MockWebSocket.instances = [];
  stubGlobal('WebSocket', MockWebSocket);

  mockApi({
    'GET /me': user,
    'GET /me/clis': [cliLoginCLI],
  });

  renderApp('/settings/clis');

  const section = await screen.findByRole('region', { name: 'Ops CLI' });
  await userEvent.click(
    within(section).getByRole('button', { name: 'Sign in' }),
  );
  await userEvent.click(
    within(section).getByRole('button', { name: 'Start sign-in' }),
  );

  const dialog = await screen.findByRole('dialog', {
    name: 'Sign in to Ops CLI',
  });
  await waitFor(() => expect(MockWebSocket.instances.length).toBe(1));

  act(() => {
    MockWebSocket.instances[0].emit(
      JSON.stringify({
        type: 'exit',
        code: 1,
        message: 'CLI login exited with code 1',
      }),
    );
  });

  expect(await within(dialog).findByRole('alert')).toHaveTextContent(
    'CLI login exited with code 1',
  );
  await userEvent.click(
    within(dialog).getByRole('button', { name: /Try again/ }),
  );
  await waitFor(() => expect(MockWebSocket.instances.length).toBe(2));
});

it('allows a new device sign-in after the server forgets the flow', async () => {
  const { calls } = mockApi({
    'GET /me': user,
    'GET /me/clis': [
      { ...cliLoginCLI, authMode: 'oauth2', oauthFlow: 'device' },
    ],
    'POST /me/clis/cli_ops/oauth/start': {
      flowId: 'flow',
      userCode: 'ABC',
      interval: 2,
      verificationUri: 'https://example.org',
    },
    'POST /me/clis/cli_ops/oauth/poll': () => ({
      status: 404,
      body: { error: 'Sign-in expired' },
    }),
  });
  renderApp('/settings/clis');
  const section = await screen.findByRole('region', { name: 'Ops CLI' });
  await userEvent.click(
    within(section).getByRole('button', { name: 'Sign in' }),
  );
  await userEvent.click(
    within(section).getByRole('button', { name: 'Start device sign-in' }),
  );
  expect(await screen.findByText('ABC')).toBeVisible();
  expect(
    await screen.findByRole(
      'button',
      { name: 'Start device sign-in' },
      { timeout: 10000 },
    ),
  ).toBeVisible();
  expect(calls.filter((c) => c.key.endsWith('/oauth/poll'))).toHaveLength(1);
});
