import { screen, waitFor } from '@testing-library/react';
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
  slug: 'gcx',
  name: 'Grafana CLI (gcx)',
  description: 'Query Grafana.',
  config: gcxPreset.config,
  allowedRoles: ['admin', 'user'],
  enabled: true,
  hasClientSecret: false,
  hasOrgCredential: false,
  orgCredentialLabel: '',
  connectedUsers: 2,
  inSandbox: false,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
};

it('shows the shared CLI layer status and creates a CLI from a preset', async () => {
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
  await userEvent.click(screen.getByRole('button', { name: /Add CLI/ }));
  await userEvent.click(
    await screen.findByText('Grafana CLI (gcx) — Service Account Token'),
  );
  await userEvent.click(
    screen.getByRole('button', { name: 'Create CLI tool' }),
  );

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
