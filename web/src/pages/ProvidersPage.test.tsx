import { stubGlobal } from '@/test-setup';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import type {
  Agent,
  ProviderLoginInfo,
  TeamProviderLogin,
} from '@/api/queries';
import { mockApi, renderApp } from '@/test-utils';

const me = {
  user: { id: 'u1', email: 'a@x.io', name: 'Alice', avatarUrl: '' },
};
const claude = (connected: boolean): ProviderLoginInfo => ({
  provider: 'claude-code',
  name: 'Claude Code',
  kinds: [
    {
      id: 'oauth-token',
      name: 'Claude subscription',
      description: 'A long-lived token.',
      command: 'claude setup-token',
      inputLabel: 'Token',
      multiline: false,
      signIn: false,
    },
    {
      id: 'api-key',
      name: 'Anthropic API key',
      description: 'Per use.',
      inputLabel: 'API key',
      multiline: false,
      signIn: false,
    },
  ],
  agents: connected ? [{ id: 'a1', name: 'builder' }] : [],
  ...(connected && {
    login: {
      kind: 'oauth-token',
      label: 'Token …abcd',
      status: 'ok',
      statusMessage: '',
      connectedAt: '2030-01-01T00:00:00Z',
    },
  }),
});

it('connects a provider login without echoing it', async () => {
  let connected = false;
  const { calls } = mockApi({
    'GET /me': me,
    'GET /me/provider-logins': () => ({ body: [claude(connected)] }),
    'GET /me/harnesses': [],
    'GET /org/providers': [],
    'PUT /me/provider-logins/claude-code': () => {
      connected = true;
      return { body: claude(true) };
    },
  });
  renderApp('/settings/providers');
  const section = await screen.findByRole('region', { name: 'Claude Code' });
  expect(within(section).getByText('not connected')).toBeInTheDocument();
  const user = userEvent.setup();
  await user.click(within(section).getByRole('button', { name: 'Connect' }));
  expect(within(section).getByText('claude setup-token')).toBeInTheDocument();
  await user.type(within(section).getByLabelText('Token'), 'sk-ant-oat01-x');
  await user.click(within(section).getByRole('button', { name: 'Save login' }));
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /me/provider-logins/claude-code')?.body,
    ).toEqual({ kind: 'oauth-token', credential: 'sk-ant-oat01-x' }),
  );
  expect(await within(section).findByText('connected')).toBeInTheDocument();
  expect(within(section).getByRole('link', { name: 'builder' })).toBeVisible();
  expect(section).not.toHaveTextContent('sk-ant-oat01-x');
});

const agent = (
  login: Agent['login'],
  role: Agent['role'],
  over: Partial<Agent> = {},
): Agent => ({
  id: 'a1',
  name: 'builder',
  kind: 'personal',
  owner: me.user,
  harness: 'claude-code',
  harnesses: ['claude-code'],
  model: '',
  modelOptions: {},
  permissionPolicy: 'ask',
  credentialsInSandbox: false,
  login,
  cpus: 2,
  memoryMb: 2048,
  idleMinutes: 15,
  state: 'sleeping',
  stateError: '',
  stateChangedAt: '2030-01-01T00:00:00Z',
  needsRebuild: false,
  isTemplate: false,
  role,
  createdAt: '2030-01-01T00:00:00Z',
  updatedAt: '2030-01-01T00:00:00Z',
  ...over,
});

const pool = (
  provider: string,
  configured: boolean,
  over: Record<string, unknown> = {},
) => ({
  provider,
  configured,
  enabled: configured,
  ...(configured && { kind: 'api_key', label: 'Team key' }),
  ...over,
});

it('lets admins configure, update and remove org provider logins', async () => {
  let pools = [pool('claude-code', false), pool('codex', true)];
  const { calls } = mockApi({
    'GET /me': { ...me, admin: true },
    'GET /me/provider-logins': [claude(false)],
    'GET /me/harnesses': [],
    'GET /org/providers': () => ({ body: pools }),
    'PUT /org/providers/claude-code': (r: { body: unknown }) => {
      pools = [pool('claude-code', true, { kind: 'gateway' }), pools[1]];
      return { body: { ...pools[0], ...(r.body as object) } };
    },
    'DELETE /org/providers/codex': () => {
      pools = [pools[0], pool('codex', false)];
      return { status: 204 };
    },
  });
  const user = userEvent.setup();
  stubGlobal('confirm', () => true);
  renderApp('/settings/providers');
  const region = await screen.findByRole('region', {
    name: 'Organization provider pools',
  });
  const claudeRow = within(region).getByRole('listitem', {
    name: 'Claude Code organization pool',
  });
  expect(claudeRow).toHaveTextContent('not provided');
  await user.click(
    within(claudeRow).getByRole('button', { name: 'Configure' }),
  );
  const form = within(claudeRow).getByRole('form', {
    name: 'Organization Claude Code login',
  });
  await user.selectOptions(within(form).getByLabelText('Credential type'), [
    'gateway',
  ]);
  await user.type(
    within(form).getByLabelText('Gateway URL'),
    'https://llm.example.com',
  );
  await user.type(within(form).getByLabelText('API key'), 'gw-secret');
  await user.type(within(form).getByLabelText('Label (optional)'), 'Gateway');
  await user.click(
    within(form).getByRole('button', { name: 'Save organization login' }),
  );
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /org/providers/claude-code')?.body,
    ).toEqual({
      kind: 'gateway',
      enabled: true,
      label: 'Gateway',
      credential: 'gw-secret',
      baseUrl: 'https://llm.example.com',
    }),
  );
  expect(
    await within(claudeRow).findByText('Provided by organization'),
  ).toBeVisible();
  expect(region).not.toHaveTextContent('gw-secret');

  const codexRow = within(region).getByRole('listitem', {
    name: 'Codex organization pool',
  });
  await user.click(within(codexRow).getByRole('button', { name: 'Remove' }));
  await waitFor(() =>
    expect(calls.some((c) => c.key === 'DELETE /org/providers/codex')).toBe(
      true,
    ),
  );
  expect(await within(codexRow).findByText('not provided')).toBeVisible();
});

it('connects a Google account to Antigravity with its browser sign-in', async () => {
  let connected = false;
  const antigravity = (): ProviderLoginInfo => ({
    provider: 'antigravity',
    name: 'Antigravity',
    kinds: [
      {
        id: 'google',
        name: 'Google account',
        description: 'Your Google AI plan.',
        inputLabel: '',
        multiline: false,
        signIn: true,
      },
      {
        id: 'api-key',
        name: 'Gemini API key',
        description: 'Billed per use.',
        inputLabel: 'API key (AIza…)',
        multiline: false,
        signIn: false,
      },
    ],
    agents: [],
    ...(connected && {
      login: {
        kind: 'google',
        label: 'Google account a@gmail.com',
        status: 'ok',
        statusMessage: '',
        connectedAt: '2030-01-01T00:00:00Z',
      },
    }),
  });
  const { calls } = mockApi({
    'GET /me': me,
    'GET /me/provider-logins': () => ({ body: [antigravity()] }),
    'GET /me/harnesses': [],
    'GET /org/providers': [],
    'POST /me/provider-logins/antigravity/sign-in': {
      flowId: 'af_2',
      status: 'waiting_for_code',
      authorizationUrl:
        'https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=s2',
    },
    'POST /me/provider-logins/antigravity/sign-in/submit': () => {
      connected = true;
      return {
        body: {
          flowId: 'af_2',
          status: 'completed',
          message: 'Connected Google account a@gmail.com.',
        },
      };
    },
  });
  renderApp('/settings/providers');
  const section = await screen.findByRole('region', { name: 'Antigravity' });
  const user = userEvent.setup();
  await user.click(within(section).getByRole('button', { name: 'Connect' }));
  // Nothing to paste: the sign-in kind is the default and has no field.
  expect(within(section).queryByLabelText(/API key/)).toBeNull();
  await user.click(
    within(section).getByRole('button', { name: 'Sign in with Google' }),
  );
  expect(
    await screen.findByRole('link', { name: /Open Google sign-in/i }),
  ).toHaveAttribute('href', expect.stringContaining('state=s2'));
  await user.type(
    screen.getByLabelText(/Paste authorization code or callback URL/i),
    '4/0Ab-code',
  );
  await user.click(screen.getByRole('button', { name: /Complete sign-in/i }));
  expect(
    await screen.findByText('Connected Google account a@gmail.com.'),
  ).toBeVisible();
  expect(
    calls.find(
      (c) => c.key === 'POST /me/provider-logins/antigravity/sign-in/submit',
    )?.body,
  ).toEqual({ flowId: 'af_2', code: '4/0Ab-code' });
  await user.click(screen.getByRole('button', { name: 'Done' }));
  expect(await within(section).findByText('connected')).toBeInTheDocument();
  expect(section).toHaveTextContent('Google account a@gmail.com');
});

it('team agent harness settings allow only API credentials and hide personal sign-ins', async () => {
  const teamAgent = agent(
    {
      source: 'team',
      connected: false,
      mine: false,
      reason: 'no API credentials configured for this team or organization',
    },
    'owner',
    {
      kind: 'team',
      team: { id: 'team_infra', name: 'Infra' },
    },
  );
  let teamPools: TeamProviderLogin[] = [
    { provider: 'claude-code', configured: false, enabled: false },
    { provider: 'codex', configured: false, enabled: false },
  ];
  const { calls } = mockApi({
    'GET /me': {
      ...me,
      teams: [
        {
          id: 'team_infra',
          name: 'Infra',
          description: '',
          access: 'maintainer',
        },
      ],
    },
    'GET /agents/a1': teamAgent,
    'GET /agents/a1/sessions': [],
    'GET /harnesses': [
      {
        id: 'claude-code',
        name: 'Claude Code',
        default: true,
        accountLogins: true,
      },
    ],
    'GET /org/providers': [],
    'GET /teams/team_infra/providers': () => ({ body: teamPools }),
    'PUT /teams/team_infra/providers/claude-code': (r: { body: unknown }) => {
      teamPools = [
        {
          provider: 'claude-code',
          configured: true,
          enabled: true,
          kind: 'api_key',
          label: 'Infra key',
        },
        teamPools[1],
      ];
      return { body: { ...teamPools[0], ...(r.body as object) } };
    },
  });
  renderApp('/a/a1/settings?tab=harness');
  expect(
    await screen.findByText('Team · API credentials only'),
  ).toBeInTheDocument();
  expect(screen.getByTestId('agent-login')).toHaveTextContent(
    /Team agents only use API credentials/,
  );
  // Personal login & sandbox sign-in options are never shown on team agents.
  expect(screen.queryByRole('button', { name: 'Use my logins' })).toBeNull();
  expect(screen.queryByText(/Sign in inside this sandbox instead/)).toBeNull();

  const user = userEvent.setup();
  const row = await screen.findByRole('listitem', {
    name: 'Claude Code team API credentials',
  });
  await user.click(within(row).getByRole('button', { name: 'Configure' }));
  const form = within(row).getByRole('form', {
    name: 'Team Claude Code API credential',
  });
  // Only api_key and gateway options exist (no oauth_token).
  const options = within(form)
    .getAllByRole('option')
    .map((o) => (o as HTMLOptionElement).value);
  expect(options).toEqual(['api_key', 'gateway']);
  await user.type(within(form).getByLabelText('Label (optional)'), 'Infra key');
  await user.type(
    within(form).getByLabelText('API key'),
    'sk-ant-api03-infra-key',
  );
  await user.click(
    within(form).getByRole('button', { name: 'Save API credential' }),
  );
  await waitFor(() =>
    expect(
      calls.find((c) => c.key === 'PUT /teams/team_infra/providers/claude-code')
        ?.body,
    ).toEqual({
      kind: 'api_key',
      enabled: true,
      label: 'Infra key',
      credential: 'sk-ant-api03-infra-key',
    }),
  );
});
