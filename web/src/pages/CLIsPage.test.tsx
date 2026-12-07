import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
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

it('runs an interactive CLI login flow with URL and code submission', async () => {
  const api = mockApi({
    'GET /me': user,
    'GET /me/clis': [cliLoginCLI],
    'POST /me/clis/cli_ops/cli-login/start': () => ({
      status: 200,
      body: {
        flowId: 'flow_1',
        status: 'waiting',
        authorizationUrl: 'https://auth.example.com/login',
        output: 'Open https://auth.example.com/login to sign in',
        callbackMode: 'auto',
      },
    }),
    'POST /me/clis/cli_ops/cli-login/submit': () => ({
      status: 200,
      body: {
        flowId: 'flow_1',
        status: 'completed',
        label: 'Signed in (1 file)',
      },
    }),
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

  expect(
    await within(section).findByRole('link', { name: /Open sign-in link/ }),
  ).toHaveAttribute('href', 'https://auth.example.com/login');

  await userEvent.type(
    within(section).getByPlaceholderText(/Paste code or http:\/\/localhost/),
    'http://localhost:8765/callback?code=ok',
  );
  await userEvent.click(within(section).getByRole('button', { name: 'Send' }));

  await waitFor(() =>
    expect(
      api.calls.some((c) => c.key === 'POST /me/clis/cli_ops/cli-login/submit'),
    ).toBe(true),
  );
});

it('lets the user answer a setup prompt before a browser URL appears', async () => {
  const api = mockApi({
    'GET /me': user,
    'GET /me/clis': [cliLoginCLI],
    'POST /me/clis/cli_ops/cli-login/start': () => ({
      status: 200,
      body: {
        flowId: 'flow_1',
        status: 'waiting',
        output: 'I agree and want to continue [y/N]',
        callbackMode: 'auto',
      },
    }),
    'POST /me/clis/cli_ops/cli-login/submit': () => ({
      status: 200,
      body: {
        flowId: 'flow_1',
        status: 'waiting',
        authorizationUrl: 'https://auth.example.com/login',
        callbackMode: 'auto',
      },
    }),
  });
  renderApp('/settings/clis');

  const section = within(
    await screen.findByRole('region', { name: 'Ops CLI' }),
  );
  await userEvent.click(section.getByRole('button', { name: 'Sign in' }));
  await userEvent.click(section.getByRole('button', { name: 'Start sign-in' }));
  expect(
    await section.findByText('I agree and want to continue [y/N]'),
  ).toBeVisible();

  await userEvent.type(
    await section.findByLabelText('Respond to the sign-in prompt'),
    'y',
  );
  await userEvent.click(section.getByRole('button', { name: 'Send' }));
  expect(
    await section.findByRole('link', { name: /Open sign-in link/ }),
  ).toBeVisible();
  expect(
    api.calls.find((c) => c.key === 'POST /me/clis/cli_ops/cli-login/submit')
      ?.body,
  ).toMatchObject({ flowId: 'flow_1', input: 'y' });
});

it('shows what the login command printed when it fails', async () => {
  mockApi({
    'GET /me': user,
    'GET /me/clis': [cliLoginCLI],
    'POST /me/clis/cli_ops/cli-login/start': () => ({
      status: 200,
      body: {
        flowId: 'flow_1',
        status: 'failed',
        message: 'CLI login exited with code 1',
        output:
          'The value of the GH_TOKEN environment variable is being used for authentication.',
        callbackMode: 'auto',
      },
    }),
  });

  renderApp('/settings/clis');

  const section = await screen.findByRole('region', { name: 'Ops CLI' });
  await userEvent.click(
    within(section).getByRole('button', { name: 'Sign in' }),
  );
  await userEvent.click(
    within(section).getByRole('button', { name: 'Start sign-in' }),
  );

  expect(
    await within(section).findByText('CLI login exited with code 1'),
  ).toBeVisible();
  expect(
    within(section).getByText(/GH_TOKEN environment variable is being used/),
  ).toBeVisible();
  expect(
    within(section).getByRole('button', { name: 'Start sign-in' }),
  ).toBeVisible();
});
