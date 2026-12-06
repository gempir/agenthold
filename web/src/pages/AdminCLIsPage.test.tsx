import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const admin = {
  admin: true,
  user: { id: 'u1', name: 'Admin', email: 'admin@example.com', avatarUrl: '' },
};

const gcxPreset = {
  id: 'gcx',
  name: 'Grafana CLI (gcx) — Service Account Token',
  description: 'Grafana CLI preset',
  category: 'Observability',
  slug: 'gcx',
  toolName: 'Grafana CLI (gcx)',
  toolDescription: 'Query Grafana.',
  config: {
    install: { script: 'echo install gcx' },
    env: { GRAFANA_TOKEN: '{{placeholder}}' },
    auth: {
      mode: 'token' as const,
      allowOrgFallback: true,
      fields: [{ name: 'token', label: 'Token', secret: true, required: true }],
      egress: {
        hosts: ['myorg.grafana.net'],
        header: 'Authorization',
        placeholderOnly: true,
      },
    },
  },
};

const sampleTool = {
  id: 'cli_gcx',
  scope: 'org' as const,
  slug: 'gcx',
  name: 'Grafana CLI (gcx)',
  description: 'Query Grafana.',
  config: gcxPreset.config,
  allowedRoles: ['admin', 'user'],
  enabled: true,
  hasMcp: false,
  hasClientSecret: false,
  hasOrgCredential: false,
  orgCredentialLabel: '',
  connectedUsers: 2,
  inSandbox: false,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
};

const personalTool = {
  id: 'cli_linear',
  scope: 'personal' as const,
  ownerId: 'u2',
  ownerName: 'Alice',
  ownerEmail: 'alice@example.com',
  slug: 'linear-mcp',
  name: 'Linear MCP',
  description: 'Manage Linear issues.',
  config: {
    mcp: {
      transport: 'http' as const,
      url: 'https://mcp.linear.app/mcp',
      headers: { Authorization: 'Bearer {{placeholder}}' },
    },
    auth: {
      mode: 'token' as const,
      egress: {
        hosts: ['mcp.linear.app'],
        header: 'Authorization',
        placeholderOnly: true,
      },
    },
  },
  allowedRoles: ['admin', 'user'],
  enabled: true,
  hasMcp: true,
  hasClientSecret: false,
  hasOrgCredential: false,
  orgCredentialLabel: '',
  connectedUsers: 1,
  inSandbox: false,
  createdAt: '2030-01-02T00:00:00Z',
  updatedAt: '2030-01-02T00:00:00Z',
};

it('shows the shared CLI layer status and creates a tool from a preset', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /cli-presets': [gcxPreset],
    'GET /cli-tools': {
      layer: {
        hasInstall: false,
        latestRevision: 0,
        readyArches: [],
        building: false,
        builds: [],
      },
      tools: [],
    },
    'POST /cli-tools': () => ({ status: 201, body: sampleTool }),
  });

  renderApp('/settings/cli-tools');

  expect(await screen.findByText('Shared CLI layer')).toBeVisible();
  await userEvent.click(screen.getByRole('button', { name: /Add tool/ }));
  await userEvent.click(
    await screen.findByText('Grafana CLI (gcx) — Service Account Token'),
  );
  await userEvent.click(screen.getByRole('button', { name: 'Create tool' }));

  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'POST /cli-tools')).toBe(true),
  );
  expect(
    api.calls.find((c) => c.key === 'POST /cli-tools')?.body,
  ).toMatchObject({
    slug: 'gcx',
    name: 'Grafana CLI (gcx)',
  });
});

it('shows users personal tools and promotes one to organization-wide', async () => {
  const origConfirm = window.confirm;
  window.confirm = () => true;
  try {
    const api = mockApi({
      'GET /me': admin,
      'GET /cli-tools': {
        layer: {
          hasInstall: false,
          latestRevision: 0,
          readyArches: [],
          building: false,
          builds: [],
        },
        tools: [sampleTool, personalTool],
      },
      'POST /cli-tools/cli_linear/promote': () => ({
        status: 200,
        body: { ...personalTool, scope: 'org', ownerId: undefined },
      }),
    });

    renderApp('/settings/cli-tools');

    const linearSection = await screen.findByRole('region', {
      name: 'Linear MCP',
    });
    expect(within(linearSection).getByText('Alice')).toBeVisible();
    expect(within(linearSection).getByText(/MCP · http/)).toBeVisible();

    await userEvent.click(
      within(linearSection).getByRole('button', { name: /Promote to org/ }),
    );

    await waitFor(() =>
      expect(
        api.calls.some((c) => c.key === 'POST /cli-tools/cli_linear/promote'),
      ).toBe(true),
    );
  } finally {
    window.confirm = origConfirm;
  }
});
