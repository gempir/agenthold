import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const admin = {
  admin: true,
  user: { id: 'u1', name: 'Admin', email: 'admin@example.com', avatarUrl: '' },
};

const ghPreset = {
  id: 'gh',
  name: 'GitHub CLI (gh)',
  description:
    "Installs the official GitHub CLI (gh) and injects users' GitHub tokens via the egress proxy.",
  category: 'Developer Tools',
  slug: 'gh',
  toolName: 'GitHub CLI (gh)',
  toolDescription:
    'Work with GitHub repositories, pull requests, issues, releases, and Actions from the terminal.',
  config: {
    install: {
      script: 'echo install gh',
    },
    env: {
      GH_TOKEN: '{{placeholder}}',
      GH_PROMPT_DISABLED: '1',
      GH_NO_UPDATE_NOTIFIER: '1',
      GH_NO_EXTENSION_UPDATE_NOTIFIER: '1',
    },
    auth: {
      mode: 'token' as const,
      allowOrgFallback: true,
      fields: [
        {
          name: 'token',
          label: 'Personal Access Token',
          placeholder: 'ghp_... or github_pat_...',
          secret: true,
          required: true,
        },
      ],
      egress: {
        hosts: ['api.github.com', 'uploads.github.com'],
        header: 'Authorization',
        placeholderOnly: true,
      },
      verify: {
        url: 'https://api.github.com/user',
        method: 'GET',
        labelJsonPath: 'login',
      },
    },
  },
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

it('one-click installs GitHub CLI (gh) from the CLI picker with API token auth', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /cli-presets': [ghPreset, gcxPreset],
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
    'POST /cli-tools': () => ({
      status: 201,
      body: {
        ...sampleTool,
        id: 'cli_gh',
        slug: 'gh',
        name: 'GitHub CLI (gh)',
        config: ghPreset.config,
      },
    }),
  });

  renderApp('/settings/cli-tools');

  expect(await screen.findByText('Shared CLI layer')).toBeVisible();
  await userEvent.click(screen.getByRole('button', { name: 'Add CLI' }));

  expect(await screen.findByText('GitHub CLI (gh)')).toBeVisible();
  expect(screen.getAllByText('API token').length).toBeGreaterThan(0);

  await userEvent.click(screen.getByRole('button', { name: 'Install' }));

  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'POST /cli-tools')).toBe(true),
  );
  expect(
    api.calls.find((c) => c.key === 'POST /cli-tools')?.body,
  ).toMatchObject({
    slug: 'gh',
    name: 'GitHub CLI (gh)',
    config: {
      env: { GH_TOKEN: '{{placeholder}}' },
      auth: {
        mode: 'token',
        egress: { hosts: ['api.github.com', 'uploads.github.com'] },
      },
    },
  });
});

it('preselects API token auth when customizing gh and hides MCP fields for CLIs', async () => {
  mockApi({
    'GET /me': admin,
    'GET /cli-presets': [ghPreset, gcxPreset],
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
  });

  renderApp('/settings/cli-tools');
  await userEvent.click(await screen.findByRole('button', { name: 'Add CLI' }));
  await userEvent.click(
    await screen.findByRole('button', { name: 'Customize' }),
  );

  const authSelect = screen.getByLabelText(
    'Authentication method',
  ) as HTMLSelectElement;
  expect(authSelect.value).toBe('token');
  expect(screen.getByLabelText(/API host\(s\)/)).toHaveValue(
    'api.github.com, uploads.github.com',
  );
  expect(screen.getByLabelText('Token env variable')).toHaveValue('GH_TOKEN');
  expect(screen.queryByText('Server connection')).toBeNull();
});

it('adds a custom remote MCP server with minimal inputs and auto-derived host/header', async () => {
  const api = mockApi({
    'GET /me': admin,
    'GET /cli-presets': [ghPreset],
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
    'POST /cli-tools': () => ({ status: 201, body: personalTool }),
  });

  renderApp('/settings/cli-tools');
  await userEvent.click(await screen.findByRole('button', { name: 'Add MCP' }));
  await userEvent.click(
    await screen.findByRole('button', { name: 'Custom MCP server' }),
  );

  // CLI-only installation controls are hidden in the MCP editor.
  expect(screen.queryByText('Installation')).toBeNull();

  await userEvent.type(screen.getByLabelText(/Name \*/), 'Linear');
  await userEvent.type(
    screen.getByLabelText(/Server URL \*/),
    'https://mcp.linear.app/mcp',
  );
  await userEvent.click(screen.getByRole('button', { name: 'Add MCP server' }));

  await waitFor(() =>
    expect(api.calls.some((c) => c.key === 'POST /cli-tools')).toBe(true),
  );
  expect(
    api.calls.find((c) => c.key === 'POST /cli-tools')?.body,
  ).toMatchObject({
    slug: 'linear',
    name: 'Linear',
    config: {
      mcp: {
        transport: 'http',
        url: 'https://mcp.linear.app/mcp',
        headers: { Authorization: 'Bearer {{placeholder}}' },
      },
      auth: {
        mode: 'token',
        egress: {
          hosts: ['mcp.linear.app'],
        },
      },
    },
  });
});

it('creates a CLI tool from a preset requiring customization', async () => {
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
  await userEvent.click(screen.getByRole('button', { name: 'Add CLI' }));
  await userEvent.click(
    await screen.findByText('Grafana CLI (gcx) — Service Account Token'),
  );
  await userEvent.click(screen.getByRole('button', { name: 'Add CLI tool' }));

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
