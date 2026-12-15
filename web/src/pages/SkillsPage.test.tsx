import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

const admin = {
  admin: true,
  user: { id: 'u1', name: 'Admin', email: 'admin@example.com', avatarUrl: '' },
};

it('renders installed global skills and tool-provided skills', async () => {
  mockApi({
    'GET /me': admin,
    'GET /skills': {
      skills: [
        {
          id: 'skl_1',
          slug: 'security-review',
          name: 'Security Review',
          description: 'Pre-merge security checklist',
          content: '# Security Review',
          files: [{ path: 'references/owasp.md', content: '# OWASP' }],
          sourceType: 'manual',
          enabled: true,
          createdAt: '2026-12-01T00:00:00Z',
          updatedAt: '2026-12-01T00:00:00Z',
        },
      ],
      toolSkills: [
        {
          toolId: 'cli_1',
          toolSlug: 'gcx',
          toolName: 'Grafana CLI',
          toolScope: 'org',
          slug: 'grafana-dashboards',
          name: 'Grafana Dashboards',
          description: 'Query Grafana alerts',
          fileCount: 2,
        },
      ],
    },
  });

  renderApp('/settings/skills');

  expect(await screen.findByText('Security Review')).toBeInTheDocument();
  expect(screen.getByText('+1 file')).toBeInTheDocument();
  expect(screen.getByText('Provided by tools')).toBeInTheDocument();
  expect(screen.getByText('Grafana Dashboards')).toBeInTheDocument();
});

it('browses skills.sh catalog and installs a global skill', async () => {
  let installed = false;
  let installPayload: unknown = null;

  mockApi({
    'GET /me': admin,
    'GET /skills': () => ({
      body: {
        skills: installed
          ? [
              {
                id: 'skl_find',
                slug: 'find-skills',
                name: 'find-skills',
                description: 'Discover agent skills',
                content: '# Find Skills',
                files: [],
                sourceType: 'skills_sh',
                sourceRepo: 'vercel-labs/skills',
                sourceSkillId: 'find-skills',
                enabled: true,
                createdAt: '2026-12-01T00:00:00Z',
                updatedAt: '2026-12-01T00:00:00Z',
              },
            ]
          : [],
        toolSkills: [],
      },
    }),
    'GET /skills/catalog': {
      tab: 'all-time',
      page: 0,
      total: 1,
      hasMore: false,
      skills: [
        {
          id: 'vercel-labs/skills/find-skills',
          source: 'vercel-labs/skills',
          skillId: 'find-skills',
          name: 'find-skills',
          installs: 4700000,
          isOfficial: true,
          url: 'https://skills.sh/vercel-labs/skills/find-skills',
        },
      ],
    },
    'POST /skills/install': (req: { body: unknown }) => {
      installPayload = req.body;
      installed = true;
      return {
        status: 201,
        body: {
          id: 'skl_find',
          slug: 'find-skills',
          name: 'find-skills',
          description: 'Discover agent skills',
          content: '# Find Skills',
          files: [],
          sourceType: 'skills_sh',
          sourceRepo: 'vercel-labs/skills',
          sourceSkillId: 'find-skills',
          enabled: true,
          createdAt: '2026-12-01T00:00:00Z',
          updatedAt: '2026-12-01T00:00:00Z',
        },
      };
    },
  });

  const user = userEvent.setup();
  renderApp('/settings/skills');

  await user.click(
    await screen.findByRole('tab', { name: /Browse skills\.sh/ }),
  );
  expect(await screen.findByText('find-skills')).toBeInTheDocument();
  expect(screen.getByText('4.7M installs')).toBeInTheDocument();

  await user.click(screen.getByRole('button', { name: /^Install$/ }));

  await waitFor(() => {
    expect(installPayload).toEqual({
      source: 'vercel-labs/skills',
      skillId: 'find-skills',
    });
  });
  expect(
    await screen.findByRole('tab', { name: /Installed \(1\)/ }),
  ).toBeInTheDocument();
});

it('inspects a public GitHub repository and installs a discovered skill', async () => {
  let installedBody: unknown = null;

  mockApi({
    'GET /me': admin,
    'GET /skills': { skills: [], toolSkills: [] },
    'POST /skills/inspect': {
      source: 'acme/skills',
      sourceType: 'github',
      repo: 'acme/skills',
      commit: '1234567890abcdef1234567890abcdef12345678',
      skills: [
        {
          slug: 'go-review',
          skillId: 'go-review',
          name: 'Go Review',
          description: 'Review Go PRs for concurrency bugs',
          path: 'skills/go-review',
          content: '# Go Review',
          files: [],
          sourceType: 'github',
          sourceRepo: 'acme/skills',
        },
      ],
    },
    'POST /skills/install': (req: { body: unknown }) => {
      installedBody = req.body;
      return {
        status: 201,
        body: {
          id: 'skl_go',
          slug: 'go-review',
          name: 'Go Review',
          description: 'Review Go PRs for concurrency bugs',
          content: '# Go Review',
          files: [],
          sourceType: 'github',
          sourceRepo: 'acme/skills',
          enabled: true,
          createdAt: '2026-12-01T00:00:00Z',
          updatedAt: '2026-12-01T00:00:00Z',
        },
      };
    },
  });

  const user = userEvent.setup();
  renderApp('/settings/skills');

  await user.click(await screen.findByRole('tab', { name: /From GitHub/ }));
  const input = screen.getByPlaceholderText(/vercel-labs\/agent-skills/);
  await user.type(input, 'acme/skills');
  await user.click(screen.getByRole('button', { name: /Inspect repository/ }));

  expect(await screen.findByText('Go Review')).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: /^Install$/ }));

  await waitFor(() => {
    expect(installedBody).toEqual({
      source: 'acme/skills',
      skillId: 'go-review',
      path: 'skills/go-review',
    });
  });
});

const regularUser = {
  admin: false,
  user: { id: 'u2', name: 'Alice', email: 'alice@example.com', avatarUrl: '' },
};

const ownedAgent = {
  id: 'ag_1',
  name: 'dev',
  harness: 'claude-code',
  model: 'default',
  state: 'running',
  role: 'owner',
  owner: { id: 'u2', name: 'Alice', email: 'alice@example.com' },
  cpus: 2,
  memoryMb: 2048,
  diskGb: 20,
  isTemplate: false,
  createdAt: '2026-12-01T00:00:00Z',
  updatedAt: '2026-12-01T00:00:00Z',
};

it('lets an agent owner browse skills.sh and install a skill onto their agent', async () => {
  let installed = false;
  let installBody: unknown = null;

  mockApi({
    'GET /me': regularUser,
    'GET /agents': [ownedAgent],
    'GET /agents/ag_1': ownedAgent,
    'GET /agents/ag_1/skills': () => ({
      body: {
        skills: installed
          ? [
              {
                id: 'askl_1',
                agentId: 'ag_1',
                slug: 'find-skills',
                name: 'find-skills',
                description: 'Discover agent skills',
                content: '# Find Skills',
                files: [],
                sourceType: 'skills_sh',
                sourceRepo: 'vercel-labs/skills',
                sourceSkillId: 'find-skills',
                enabled: true,
                createdAt: '2026-12-01T00:00:00Z',
                updatedAt: '2026-12-01T00:00:00Z',
              },
            ]
          : [],
        globalSkills: [
          {
            id: 'skl_org',
            slug: 'org-policy',
            name: 'Org Policy',
            description: 'Global organization policy',
            content: '# Org Policy',
            files: [],
            sourceType: 'manual',
            enabled: true,
            createdAt: '2026-12-01T00:00:00Z',
            updatedAt: '2026-12-01T00:00:00Z',
          },
        ],
        toolSkills: [],
      },
    }),
    'GET /skills/catalog': {
      tab: 'all-time',
      page: 0,
      total: 1,
      hasMore: false,
      skills: [
        {
          id: 'vercel-labs/skills/find-skills',
          source: 'vercel-labs/skills',
          skillId: 'find-skills',
          name: 'find-skills',
          installs: 4700000,
          isOfficial: true,
          url: 'https://skills.sh/vercel-labs/skills/find-skills',
        },
      ],
    },
    'POST /agents/ag_1/skills/install': (req: { body: unknown }) => {
      installBody = req.body;
      installed = true;
      return {
        status: 201,
        body: {
          id: 'askl_1',
          agentId: 'ag_1',
          slug: 'find-skills',
          name: 'find-skills',
          description: 'Discover agent skills',
          content: '# Find Skills',
          files: [],
          sourceType: 'skills_sh',
          sourceRepo: 'vercel-labs/skills',
          sourceSkillId: 'find-skills',
          enabled: true,
          createdAt: '2026-12-01T00:00:00Z',
          updatedAt: '2026-12-01T00:00:00Z',
        },
      };
    },
  });

  const user = userEvent.setup();
  renderApp('/a/ag_1/settings?tab=skills');

  expect(await screen.findByText('Org Policy')).toBeInTheDocument();
  expect(screen.getByText('Inherited from organization')).toBeInTheDocument();

  await user.click(screen.getByRole('tab', { name: /Browse skills\.sh/ }));
  expect(await screen.findByText('find-skills')).toBeInTheDocument();

  await user.click(screen.getByRole('button', { name: /^Install$/ }));

  await waitFor(() => {
    expect(installBody).toEqual({
      source: 'vercel-labs/skills',
      skillId: 'find-skills',
    });
  });
  expect(
    await screen.findByRole('tab', { name: /Installed \(1\)/ }),
  ).toBeInTheDocument();
});

it('renders agent skills read-only for shared non-owners', async () => {
  const sharedAgent = { ...ownedAgent, role: 'shared' };

  mockApi({
    'GET /me': regularUser,
    'GET /agents': [sharedAgent],
    'GET /agents/ag_1': sharedAgent,
    'GET /agents/ag_1/skills': {
      skills: [
        {
          id: 'askl_1',
          agentId: 'ag_1',
          slug: 'agent-browser',
          name: 'Agent Browser',
          description: 'Browser testing',
          content: '# Browser',
          files: [],
          sourceType: 'manual',
          enabled: true,
          createdAt: '2026-12-01T00:00:00Z',
          updatedAt: '2026-12-01T00:00:00Z',
        },
      ],
      globalSkills: [],
      toolSkills: [],
    },
  });

  renderApp('/a/ag_1/settings?tab=skills');

  expect(await screen.findByText('Agent Browser')).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: /New skill/ })).toBeNull();
  expect(screen.queryByRole('button', { name: /^Edit$/ })).toBeNull();
});
