import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { stubGlobal } from '@/test-setup';
import { mockApi, renderApp } from '@/test-utils';

const user = {
  admin: false,
  user: { id: 'u1', name: 'Alice', email: 'alice@example.com', avatarUrl: '' },
};

const gcxTokenCLI = {
  id: 'cli_gcx',
  scope: 'org' as const,
  slug: 'gcx',
  name: 'Grafana CLI (gcx)',
  description: 'Query Grafana dashboards and alerts.',
  enabled: true,
  hasMcp: false,
  authMode: 'token' as const,
  helpText: 'Paste a Grafana service account token.',
  fields: [
    {
      name: 'token',
      label: 'Service Account Token',
      secret: true,
      required: true,
    },
  ],
  connected: true,
  source: 'org_fallback' as const,
  label: 'bot@grafana.dev',
  inSandbox: false,
  hasOrgFallback: true,
  orgFallbackLabel: 'bot@grafana.dev',
  allowOrgFallback: true,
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

const mcpPreset = {
  id: 'mcp-http-token',
  name: 'Remote MCP Server (HTTP) — Token / API Key',
  description: 'HTTP MCP preset',
  category: 'MCP',
  slug: 'linear-mcp',
  toolName: 'Linear MCP',
  toolDescription: 'Manage Linear issues.',
  config: {
    mcp: {
      transport: 'http' as const,
      url: 'https://mcp.linear.app/mcp',
      headers: { Authorization: 'Bearer {{placeholder}}' },
    },
    auth: {
      mode: 'token' as const,
      fields: [
        { name: 'token', label: 'API Token', secret: true, required: true },
      ],
      egress: {
        hosts: ['mcp.linear.app'],
        header: 'Authorization',
        placeholderOnly: true,
      },
    },
  },
};

it('lists user tools with security badges and connects a token tool', async () => {
  const api = mockApi({
    'GET /me': user,
    'GET /me/clis': [gcxTokenCLI, cliLoginCLI],
    'PUT /me/clis/cli_gcx/token': () => ({
      ...gcxTokenCLI,
      source: 'user',
      label: 'alice@grafana.dev',
    }),
  });

  renderApp('/settings/clis');

  const gcxSection = await screen.findByRole('region', {
    name: 'Grafana CLI (gcx)',
  });
  expect(within(gcxSection).getByText('org default')).toBeVisible();
  expect(within(gcxSection).getByText('proxy-protected')).toBeVisible();

  await userEvent.click(
    within(gcxSection).getByRole('button', { name: 'Use my own' }),
  );
  await userEvent.type(
    within(gcxSection).getByLabelText(/Service Account Token/),
    'glsa_secret_123',
  );
  await userEvent.click(
    within(gcxSection).getByRole('button', { name: /Save & connect/ }),
  );

  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'PUT /me/clis/cli_gcx/token')).toBe(
      true,
    ),
  );
  expect(
    api.calls.find((c) => c.key === 'PUT /me/clis/cli_gcx/token')?.body,
  ).toEqual({
    fields: { token: 'glsa_secret_123' },
  });
});

it('lets a non-admin create a personal MCP tool from a preset', async () => {
  const api = mockApi({
    'GET /me': user,
    'GET /me/clis': [],
    'GET /cli-presets': [mcpPreset],
    'POST /me/clis': () => ({
      status: 201,
      body: {
        id: 'cli_linear',
        scope: 'personal',
        ownerId: 'u1',
        slug: 'linear-mcp',
        name: 'Linear MCP',
        description: 'Manage Linear issues.',
        config: mcpPreset.config,
        allowedRoles: ['admin', 'user'],
        enabled: true,
        hasMcp: true,
        hasClientSecret: false,
        hasOrgCredential: false,
        orgCredentialLabel: '',
        connectedUsers: 0,
        inSandbox: false,
        createdAt: '2030-01-01T00:00:00Z',
        updatedAt: '2030-01-01T00:00:00Z',
      },
    }),
  });

  renderApp('/settings/clis');

  await userEvent.click(await screen.findByRole('button', { name: 'Add MCP' }));
  await userEvent.click(
    await screen.findByText('Remote MCP Server (HTTP) — Token / API Key'),
  );
  await userEvent.click(screen.getByRole('button', { name: 'Add MCP server' }));

  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'POST /me/clis')).toBe(true),
  );
  expect(api.calls.find((c) => c.key === 'POST /me/clis')?.body).toMatchObject({
    slug: 'linear-mcp',
    name: 'Linear MCP',
    config: {
      mcp: {
        transport: 'http',
        url: 'https://mcp.linear.app/mcp',
      },
    },
  });
});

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
