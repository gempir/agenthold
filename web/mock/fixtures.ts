/**
 * The world the mock backend serves: agents, threads and one conversation that
 * shows most of what a thread can hold. Typed against the API schema, so a
 * change of the API that breaks it fails `bun check`.
 */
import { crc32, deflateSync } from 'node:zlib';
import type { components } from '../src/api/schema';

type S = components['schemas'];

const GIB = 1024 ** 3;
const started = Date.now();
export const ago = (minutes: number) =>
  new Date(started - minutes * 60_000).toISOString();

export const user: S['User'] = {
  id: 'u1',
  email: 'dana@example.com',
  name: 'Dana',
  avatarUrl: '',
};

export const me: S['Me'] = {
  user,
  active: true,
  admin: true,
  roles: ['admin'],
  permissions: [
    'access',
    'agents.create',
    'agents.unlimited',
    'users.manage',
    'installation.manage',
  ],
  teams: [
    {
      id: 'team_infra',
      name: 'Infra',
      description: 'Runs the platform',
      access: 'maintainer',
    },
  ],
  agents: { used: 5 },
};

export const sandboxLimits: S['SandboxLimits'] = {
  driver: 'mock',
  defaultCpus: 2,
  defaultMemoryMb: 4096,
  maxCpus: 8,
  maxMemoryMb: 16384,
  minMemoryMb: 1024,
};

const agent = (
  id: string,
  name: string,
  over: Partial<S['Agent']> = {},
): S['Agent'] => ({
  id,
  name,
  kind: 'personal',
  owner: user,
  nodeId: 'local',
  nodeName: 'main',
  diskBytes: 3.1 * GIB,
  diskUsage: {
    homeUsedBytes: 3.4 * GIB,
    homeTotalBytes: 10 * GIB,
    rootUsedBytes: 1.2 * GIB,
    rootTotalBytes: 8 * GIB,
    sampledAt: ago(1),
    low: false,
  },
  harness: 'claude-code',
  harnesses: ['claude-code', 'codex'],
  cpus: 4,
  memoryMb: 8192,
  diskGb: 18,
  idleMinutes: 15,
  state: 'running',
  stateError: '',
  stateChangedAt: ago(60),
  needsRebuild: false,
  model: '',
  modelOptions: {},
  permissionPolicy: 'ask',
  credentialsInSandbox: false,
  isTemplate: false,
  login: { source: 'account', connected: true, mine: true },
  sleepsAt: ago(-12),
  role: 'owner',
  createdAt: ago(9000),
  updatedAt: ago(5),
  ...over,
});

export const agents: S['Agent'][] = [
  agent('a1', 'creator', {
    nodeName: 'edge',
    diskGb: 18,
    diskUsage: {
      homeUsedBytes: 9.3 * GIB,
      homeTotalBytes: 10 * GIB,
      rootUsedBytes: 2.1 * GIB,
      rootTotalBytes: 8 * GIB,
      sampledAt: ago(1),
      low: true,
    },
  }),
  agent('a2', 'web-dev', {
    state: 'sleeping',
    cpus: 2,
    memoryMb: 4096,
    diskGb: 10,
  }),
  agent('a3', 'reviewer', {
    harness: 'codex',
    instructions:
      '# Code review\n\nLead with findings and include file references.',
  }),
  agent('a4', 'infra', {
    kind: 'team',
    team: { id: 'team_infra', name: 'Infra' },
    login: {
      source: 'team',
      connected: true,
      mine: false,
      kind: 'api_key',
      label: 'Team key …9999',
      status: 'ok',
    },
    state: 'starting',
  }),
  agent('a5', 'home-bot', { state: 'error', stateError: 'boot failed' }),
  agent('a6', 'lab-runner', {
    state: 'unreachable',
    nodeId: 'n3',
    nodeName: 'lab',
  }),
];

export const templates: S['Agent'][] = [
  agent('t1', 'review template', {
    isTemplate: true,
    state: 'sleeping',
    instructions: '# Code review\n\nFocus on regressions and missing coverage.',
  }),
];

const session = (
  id: string,
  agentId: string,
  title: string,
  minutes: number,
  over: Partial<S['Session']> = {},
): S['Session'] => ({
  id,
  agentId,
  title,
  createdBy: user,
  createdAt: ago(minutes + 30),
  updatedAt: ago(minutes),
  running: false,
  harness: 'claude-code',
  model: { model: 'opus', options: { effort: 'high' } },
  permissionMode: 'full-access',
  ...over,
});

const project = (name: string, branch: string): S['SessionProject'] => ({
  id: `p-${name}`,
  name,
  branch,
  direct: branch === '',
});

const childOf = (parent: string): Partial<S['Session']> => ({
  origin: { agentId: 'a1', agentName: 'creator', sessionId: parent },
});

export const sessions: S['Session'][] = [
  session('s1', 'a1', 'Project order jumps when picking the second one', 1, {
    running: true,
    project: project('agenthold', 'agenthold/4hhq5rrynn'),
  }),
  session('s1a', 'a1', 'Review cursor audit', 1, {
    ...childOf('s1'),
    running: true,
    harness: 'codex',
  }),
  session('s1b', 'a1', 'Check mobile layout', 2, childOf('s1')),
  session('s1c', 'a1', 'Trace project sorting', 1, {
    ...childOf('s1'),
    parentKind: 'claude_subagent',
    shareRole: 'viewer',
  }),
  session(
    's2',
    'a1',
    'We need RBAC with custom roles beyond admin and user so teams can scope access cleanly',
    5,
    {
      project: project('agenthold', 'agenthold/rj9m1605bf'),
    },
  ),
  session('s-retry', 'a1', 'Recover after controller deploy restart', 0, {
    running: true,
    retry: {
      attempt: 2,
      maxAttempts: 3,
      status: 'waiting',
      reason: 'The server restarted during this turn',
      retryAt: new Date(Date.now() + 45_000).toISOString(),
    },
    project: project('agenthold', 'agenthold/retry-demo'),
  }),
  session('s-slim', 'a1', 'Long outputs and screenshots', 1, {
    project: project('agenthold', 'agenthold/slim-demo'),
  }),
  session('s3', 'a3', 'What is this project?', 10, {
    project: project('pullrequest.review', ''),
    lastTurnFailed: true,
  }),
  session('s4', 'a1', 'Polish how tool calls are shown', 17, {
    pinnedAt: ago(100),
    project: project('agenthold', 'agenthold/c5xg2ef97e'),
  }),
  session('s5', 'a2', 'Migrate the docs and fix their sidebar', 64, {
    git: { project: 'docs', branch: 'new-sidebar' },
  }),
  session('s6', 'a4', 'Rotate TLS certs on the edge nodes', 180),
  session('s6a', 'a1', 'Merge the PR once CI is green', 4, {
    wakesAt: ago(-14),
    project: project('agenthold', 'agenthold/yrts1h6nmm'),
  }),
  session('s7', 'a5', 'Why does the boiler restart at night?', 700, {
    snoozed: true,
    snoozedUntil: ago(-60),
  }),
  session('s8', 'a1', 'Sketch the delegate flow', 900, {
    git: { project: 'agenthold', branch: 'delegates' },
    // The turn ended; a monitor it started still watches CI.
    backgroundTasks: [
      {
        description: 'gh pr checks 146 --watch',
        startedAt: ago(4),
      },
    ],
  }),
  session('s9', 'a6', 'Benchmark GPU inference on lab node', 240, {
    git: { project: 'homelab', branch: 'bench' },
  }),
  ...Array.from({ length: 24 }, (_, i) =>
    session(
      `z${i}`,
      i % 3 ? 'a1' : 'a3',
      [
        'Fix Slack socket reconfigure test',
        'Compact model picker',
        'Rename threads from the top bar title',
        'Remember each harness’s model list',
        'Speed up the test suite and CI',
        'Push notifications on iOS',
      ][i % 6],
      1500 + i * 400,
      {
        settledAt: ago(1400 + i * 400),
        settledBy: 'user',
        git: { project: 'agenthold', branch: `fix/${i}` },
      },
    ),
  ),
];

const effort: S['ModelOption'] = {
  id: 'effort',
  name: 'Effort',
  kind: 'effort',
  defaultValue: 'high',
  values: ['low', 'medium', 'high', 'max'].map((value) => ({
    value,
    name: value[0].toUpperCase() + value.slice(1),
  })),
};

export const catalog = (harness: string): S['ModelCatalog'] => ({
  harness,
  source: 'harness',
  seenAt: ago(10),
  switchable: true,
  customModels: false,
  defaultModel: harness === 'codex' ? 'gpt' : 'opus',
  models:
    harness === 'codex'
      ? [{ id: 'gpt', name: 'GPT-5.5 Codex', options: [effort] }]
      : [
          {
            id: 'opus',
            name: 'Opus 5.5',
            description: 'Most capable, for complex work',
            options: [effort],
          },
          {
            id: 'sonnet',
            name: 'Sonnet 5.5',
            description: 'Everyday work',
            options: [effort],
          },
          { id: 'haiku', name: 'Haiku 5.5', description: 'Fastest' },
        ],
});

export const harnesses: S['HarnessType'][] = [
  {
    id: 'claude-code',
    name: 'Claude Code',
    accountLogins: true,
    default: true,
    source: 'builtin',
    protocol: 'claude',
  },
  {
    id: 'codex',
    name: 'Codex',
    accountLogins: true,
    default: false,
    source: 'builtin',
    protocol: 'codex',
  },
  {
    id: 'antigravity',
    name: 'Antigravity',
    accountLogins: true,
    default: false,
    source: 'builtin',
    protocol: 'acp',
  },
  {
    id: 'opencode',
    name: 'OpenCode',
    accountLogins: true,
    default: false,
    source: 'builtin',
    protocol: 'acp',
  },
  {
    id: 'cursor',
    name: 'Cursor',
    accountLogins: false,
    default: false,
    source: 'registry',
    protocol: 'acp',
  },
];

const kind = (
  id: string,
  name: string,
  description: string,
  over: Partial<S['ProviderLoginKind']> = {},
): S['ProviderLoginKind'] => ({
  id,
  name,
  description,
  inputLabel: 'API key',
  multiline: false,
  signIn: false,
  ...over,
});

export const providerLogins: S['ProviderLoginInfo'][] = [
  {
    provider: 'claude-code',
    name: 'Claude Code',
    kinds: [
      kind('oauth-token', 'Claude subscription', 'A long-lived token.', {
        command: 'claude setup-token',
        inputLabel: 'Token (sk-ant-oat…)',
      }),
    ],
    agents: [{ id: 'a1', name: 'creator' }],
    login: {
      kind: 'oauth-token',
      label: 'Token …a1b2',
      status: 'ok',
      statusMessage: '',
      connectedAt: ago(4000),
      lastUsedAt: ago(5),
    },
  },
  {
    provider: 'antigravity',
    name: 'Antigravity',
    kinds: [
      kind(
        'google',
        'Google account',
        "Your Google AI plan (or the free tier). Sign in with Google in your browser through Antigravity's own login, then paste the code Google shows. Agents that use it get the sign-in inside their sandbox.",
        { signIn: true, inputLabel: '' },
      ),
      kind('api-key', 'Gemini API key', 'An API key from Google AI Studio.', {
        inputLabel: 'API key (AIza…)',
      }),
    ],
    agents: [],
  },
];

export const projects: S['Project'][] = [
  'agenthold',
  'pullrequest.review',
  'docs',
  'homelab',
].map((name) => ({
  id: `p-${name}`,
  name,
  slug: name,
  description: '',
  instructions: '',
  sources: [],
  createdAt: ago(9999),
  updatedAt: ago(99),
}));

export const nodes: S['NodeInfo'][] = [
  {
    id: 'local',
    name: 'main',
    online: true,
    local: true,
    arch: 'arm64',
    agents: 3,
    cpus: 8,
    availableMemoryBytes: 9 * GIB,
    freeDiskBytes: 100 * GIB,
    cache: {
      enabled: true,
      budgetBytes: 20 * GIB,
      usedBytes: 5.4 * GIB,
      entryCount: 418,
      hits: 312,
      misses: 68,
      byEcosystem: {
        go: { usedBytes: 2.6 * GIB, entryCount: 194 },
        docker: { usedBytes: 1.7 * GIB, entryCount: 28 },
        python: { usedBytes: 640 * 1024 ** 2, entryCount: 89 },
        js: { usedBytes: 480 * 1024 ** 2, entryCount: 107 },
      },
    },
  },
  {
    id: 'n2',
    name: 'edge',
    online: true,
    local: false,
    arch: 'amd64',
    agents: 2,
    cpus: 16,
    availableMemoryBytes: 42 * GIB,
    freeDiskBytes: 800 * GIB,
    lastSeen: ago(0),
    cache: {
      enabled: true,
      budgetBytes: 20 * GIB,
      usedBytes: 0,
      entryCount: 0,
      hits: 0,
      misses: 0,
    },
  },
  {
    id: 'n3',
    name: 'lab',
    online: false,
    local: false,
    arch: 'amd64',
    agents: 1,
    cpus: 8,
    availableMemoryBytes: 12 * GIB,
    freeDiskBytes: 200 * GIB,
    lastSeen: ago(45),
    cache: {
      enabled: true,
      budgetBytes: 20 * GIB,
      usedBytes: 3.1 * GIB,
      entryCount: 142,
      hits: 90,
      misses: 22,
      byEcosystem: {
        docker: { usedBytes: 2.4 * GIB, entryCount: 19 },
        python: { usedBytes: 720 * 1024 ** 2, entryCount: 123 },
      },
    },
  },
];

export const images: S['ImageList'] = {
  base: { id: 'base', name: 'Base', description: '', isDefault: true },
  images: [],
};

/** A machine's load; changes with every request, so meters move. */
export const usage = (): S['OverviewUsage'] => ({
  sampledAt: new Date().toISOString(),
  cpuPercent: 10 + Math.random() * 75,
  memUsedBytes: 3.2 * GIB,
  memTotalBytes: 8 * GIB,
  homeUsedBytes: 3.4 * GIB,
  homeTotalBytes: 10 * GIB,
  rootUsedBytes: 1.2 * GIB,
  rootTotalBytes: 8 * GIB,
});

/** What takes space in a machine: the storage settings section. */
export const storage = (agentId: string): S['AgentStorage'] => {
  const a = agents.find((x) => x.id === agentId);
  const running = a?.state === 'running';
  return {
    running,
    disks: a?.diskUsage,
    nodeBytes: a?.diskBytes,
    workspaces: running
      ? [
          {
            path: 'projects/web-shop/.threads/k3j9x0aa2b',
            kind: 'thread',
            branch: 'agenthold/k3j9x0aa2b',
            sizeBytes: 2.4 * GIB,
            projectId: 'p1',
            projectName: 'Web Shop',
            threads: [{ id: 's1', title: 'Fix the checkout', settled: true }],
            problems: [],
            removable: true,
          },
          {
            path: 'projects/web-shop/.threads/q81mmc02zz',
            kind: 'thread',
            branch: 'agenthold/q81mmc02zz',
            sizeBytes: 1.1 * GIB,
            projectId: 'p1',
            projectName: 'Web Shop',
            threads: [],
            problems: ['demo has 2 commits that are not merged or pushed'],
            removable: false,
          },
          {
            path: 'projects/web-shop/.threads/zz02ab77cd',
            kind: 'thread',
            branch: 'agenthold/zz02ab77cd',
            sizeBytes: 640 * 1024 * 1024,
            projectId: 'p1',
            projectName: 'Web Shop',
            threads: [{ id: 's2', title: 'Add dark mode', settled: false }],
            inUse: 'its thread is active',
            problems: ['demo has uncommitted changes'],
            removable: false,
          },
          {
            path: '.worktrees/demo/agenthold-sub-7hx2k',
            kind: 'subthread',
            branch: 'agenthold/sub-7hx2k',
            sizeBytes: 210 * 1024 * 1024,
            threads: [{ id: 's3', title: 'Write tests', settled: true }],
            problems: [],
            removable: true,
          },
        ]
      : [],
    caches: running
      ? [
          {
            id: 'go-build',
            name: 'Go build cache',
            path: '.cache/go-build',
            sizeBytes: 1.8 * GIB,
          },
          {
            id: 'go-mod',
            name: 'Go modules',
            path: 'go/pkg/mod',
            sizeBytes: 740 * 1024 * 1024,
          },
          {
            id: 'bun',
            name: 'Bun',
            path: '.bun/install/cache',
            sizeBytes: 320 * 1024 * 1024,
          },
        ]
      : [],
  };
};

const size = (machines: number, cpus: number, gib: number) => ({
  machines,
  cpus,
  memoryMb: gib * 1024,
});

export const overview = (): S['AdminOverview'] => ({
  generatedAt: new Date().toISOString(),
  nodes: [
    {
      id: 'local',
      name: 'main',
      online: true,
      local: true,
      version: 'v0.0.0-mock',
      cpus: 8,
      memoryTotalBytes: 16 * GIB,
      diskAllocatedBytes: 3 * GIB,
      freeDiskBytes: 100 * GIB,
      allocated: size(3, 5, 10),
      running: size(2, 3, 6),
    },
    {
      id: 'n2',
      name: 'edge',
      online: true,
      local: false,
      version: 'v0.0.0-mock',
      cpus: 16,
      memoryTotalBytes: 60 * GIB,
      diskAllocatedBytes: 40 * GIB,
      freeDiskBytes: 800 * GIB,
      allocated: size(2, 8, 16),
      running: size(2, 8, 16),
    },
  ],
  machines: agents.map((a) => ({
    id: a.id,
    name: a.name,
    isTemplate: false,
    owner: user,
    nodeId: a.nodeId,
    nodeName: a.nodeName,
    state: a.state,
    stateError: a.stateError,
    stateChangedAt: a.stateChangedAt,
    harness: a.harness,
    cpus: a.cpus,
    memoryMb: a.memoryMb,
    createdAt: a.createdAt,
    ...(a.state === 'running' && { usage: usage() }),
  })),
  totals: {
    machines: 6,
    byState: { running: 2, sleeping: 1, starting: 1, error: 1, unreachable: 1 },
    allocated: size(6, 15, 30),
    running: size(4, 11, 22),
  },
});

export const adminUsers: S['AdminUser'][] = [
  {
    user,
    roles: ['admin'],
    configRoles: ['admin'],
    manualRoles: [],
    disabled: false,
    active: true,
    provider: 'local',
    username: 'dana',
    agents: 5,
    local: true,
    createdAt: ago(99_999),
    lastLoginAt: ago(60),
  },
  {
    user: {
      id: 'u2',
      email: 'sam@example.com',
      name: 'Sam',
      avatarUrl: '',
    },
    roles: ['offline_access', 'ops', 'user'],
    configRoles: ['offline_access', 'user'],
    manualRoles: ['ops'],
    disabled: false,
    active: true,
    provider: 'keycloak',
    username: 'sam',
    agents: 1,
    local: false,
    createdAt: ago(9_999),
    lastLoginAt: ago(600),
  },
  {
    user: {
      id: 'u3',
      email: 'kim@example.com',
      name: 'Kim',
      avatarUrl: '',
    },
    roles: [],
    configRoles: [],
    manualRoles: [],
    disabled: false,
    active: false,
    provider: 'github',
    username: 'kim',
    agents: 0,
    local: false,
    createdAt: ago(300),
  },
];

export const permissionCatalog: S['PermissionInfo'][] = [
  {
    id: 'access',
    name: 'Use agenthold',
    description:
      'Sign in and use own, shared and team agents. Without it the user is disabled.',
  },
  {
    id: 'agents.create',
    name: 'Create agents',
    description: 'Create and clone agents, up to auth.user_max_agents.',
  },
  {
    id: 'agents.unlimited',
    name: 'No agent limit',
    description:
      'Own any number of agents (auth.user_max_agents does not apply).',
  },
  {
    id: 'users.manage',
    name: 'Manage users',
    description:
      'Assign roles, disable users, and define roles, permissions and teams.',
  },
  {
    id: 'installation.manage',
    name: 'Manage the installation',
    description:
      'Overview, full control of all agents, nodes, images, CLI tools, skills, providers, harness versions and the server log.',
  },
];

export const roles: S['RoleInfo'][] = [
  {
    name: 'admin',
    description: 'Manages the installation. Always has every permission.',
    builtin: true,
    permissions: permissionCatalog.map((p) => p.id),
    users: 1,
  },
  {
    name: 'user',
    description: 'Uses its own, shared and team agents.',
    builtin: true,
    permissions: ['access'],
    users: 1,
  },
  {
    name: 'ops',
    description: 'Platform team',
    builtin: false,
    permissions: ['access', 'agents.create'],
    users: 1,
  },
];

export const teams: S['Team'][] = [
  {
    id: 'team_infra',
    name: 'Infra',
    description: 'Runs the platform',
    roles: [
      { role: 'ops', access: 'maintainer' },
      { role: 'user', access: 'member' },
    ],
    agents: 1,
    createdAt: ago(5_000),
  },
];

export const teamProviders: Record<string, S['TeamProviderLogin'][]> = {
  team_infra: [
    {
      provider: 'claude-code',
      configured: true,
      kind: 'api_key',
      label: 'Team key …9999',
      enabled: true,
      updatedAt: ago(200),
    },
    { provider: 'codex', configured: false, enabled: false },
    { provider: 'antigravity', configured: false, enabled: false },
    { provider: 'opencode', configured: false, enabled: false },
  ],
};

/* ---- The conversation of the open thread ---- */

export type Event = { type: string; data: Record<string, unknown> };

const update = (data: Record<string, unknown>): Event => ({
  type: 'update',
  data,
});
export const prompt = (text: string): Event => ({
  type: 'prompt',
  data: { user, text },
});
export const say = (text: string): Event =>
  update({
    sessionUpdate: 'agent_message_chunk',
    content: { type: 'text', text },
  });
const think = (text: string): Event =>
  update({
    sessionUpdate: 'agent_thought_chunk',
    content: { type: 'text', text },
  });
export const turnEnd: Event = {
  type: 'turn_end',
  data: { stopReason: 'end_turn' },
};

let calls = 0;
const tool = (
  title: string,
  kind: string,
  status: string,
  rawInput: Record<string, unknown>,
  content: unknown[] = [],
  rawOutput?: unknown,
): Event =>
  update({
    sessionUpdate: 'tool_call',
    toolCallId: `t${++calls}`,
    title,
    kind,
    status,
    rawInput,
    content,
    ...(rawOutput !== undefined ? { rawOutput } : {}),
    locations: [],
  });
const bash = (command: string, status = 'completed', output = ''): Event =>
  tool(
    'Bash',
    'execute',
    status,
    { command },
    output
      ? [{ type: 'content', content: { type: 'text', text: output } }]
      : [],
  );

export const claudeSubagentConversation: Event[] = [
  update({
    sessionUpdate: 'user_message_chunk',
    content: { type: 'text', text: 'Trace how the sidebar orders projects.' },
  }),
  tool('Grep', 'search', 'completed', { pattern: 'sortProjects' }),
  say('Project order is recomputed when the active draft changes.'),
  turnEnd,
];

const codexGitStatus =
  "/bin/bash -lc 'cd /home/agent/projects/agenthold && git status --short && git diff'";

export const conversation: Event[] = [
  update({
    sessionUpdate: 'available_commands_update',
    availableCommands: [
      {
        name: 'compact',
        description: 'Clear conversation history but keep a summary in context',
        input: { hint: '<optional focus>' },
      },
      { name: 'context', description: 'Show current context usage' },
      { name: 'review', description: 'Review a pull request' },
      {
        name: 'security-review',
        description: 'Complete a security review of the pending changes',
      },
    ],
  }),
  prompt('What is the state of the sidebar right now?'),
  tool('Run update_steps', 'other', 'completed', {
    steps: [
      { title: 'Inspect the sidebar', status: 'done' },
      { title: 'Trace project sorting', status: 'in_progress' },
      { title: 'Summarize findings', status: 'pending' },
    ],
  }),
  think('Let me look at the code.'),
  tool('Read', 'read', 'completed', { file_path: 'src/Sidebar.tsx' }),
  tool('Grep', 'search', 'completed', { pattern: 'cursor-pointer' }),
  say(
    [
      'The sidebar renders **three groups**: active threads, snoozed and settled. Rows use `ThreadCard`, which is where the alignment is off:',
      '1. The badge sits on the text baseline rather than the cap height.\n2. The git line adds `mt-0.5` on top of the grid gap.',
      '```tsx\n<span className="flex min-w-0 items-center gap-1.5">\n  <AgentBadge name={agent.name} />\n  <span className="truncate">{title}</span>\n</span>\n```',
      '> The row height is fixed by its content, so a thread without git is shorter.',
      '| Row | Height | Lines |\n| --- | --- | --- |\n| Thread | 52px | 2 |\n| Settled | 28px | 1 |',
      'See [Sidebar.tsx:612](src/Sidebar.tsx:612).',
    ].join('\n\n'),
  ),
  turnEnd,
  prompt(
    'When selecting the second project it jumps straight to the second spot. It should only move once we actually started a thread with it.\n\nAlso check that everything clickable has cursor: pointer.',
  ),
  ...[
    'grep -rn rememberProject src',
    'sed -n 1,80p src/GitMeta.tsx',
    'git log --oneline -5',
    'bun test GitMeta',
    'git status',
  ].map((c) => bash(c, 'completed', 'ok')),
  tool('ToolSearch', 'other', 'completed', {
    query: 'select:mcp__agenthold__schedule_wakeup',
    max_results: 1,
  }),
  tool(
    'mcp__agenthold__schedule_wakeup',
    'other',
    'completed',
    {
      delay_seconds: 300,
      reason: 'Say hi again',
      prompt: 'Wake up and say hi to the user again.',
    },
    [],
    { scheduled: true, fire_at: '2026-12-01T17:47:21Z' },
  ),
  tool('ScheduleWakeup', 'other', 'completed', {
    delaySeconds: 480,
    reason: 'watching the CI run',
    prompt: 'check CI',
  }),
  say(
    'Moving the "recent project" update from selection to thread start, then fixing alignment and the cursor.',
  ),
  tool(
    'Edit src/GitMeta.tsx',
    'edit',
    'completed',
    { file_path: 'src/GitMeta.tsx' },
    [
      {
        type: 'diff',
        path: 'src/GitMeta.tsx',
        oldText:
          'const pick = (id) => {\n  remember(id);\n  onDraft(id);\n};\n',
        newText: 'const pick = (id) => {\n  onDraft(id);\n};\n',
      },
    ],
  ),
  bash('bun test', 'failed', '1 failed: reorders on click'),
  bash('bun test GitMeta', 'completed', '12 pass'),
  update({
    sessionUpdate: 'context_compaction',
    status: 'completed',
    trigger: 'auto',
    preTokens: 171_402,
    postTokens: 18_960,
  }),
  say(
    'Fixing the one failing test, which asserted the old reorder-on-click behavior, and making "No project" be remembered when a thread starts.',
  ),
  update({ sessionUpdate: 'usage_update', used: 42_210, size: 200_000 }),
  bash("python3 - <<'E'\np='src/GitMeta.tsx'\ns=open(p).read()\nE"),
  bash('sed -i "20i import { remember } from \'./GitMeta\';" src/NewChat.tsx'),
  tool(codexGitStatus, 'execute', 'completed', { command: codexGitStatus }),
  bash(
    'git commit -qm "Remember projects when a thread starts"',
    'in_progress',
  ),
  {
    type: 'subthread',
    data: {
      sessionId: 's1c',
      agentId: 'a1',
      title: 'Trace project sorting',
      harness: 'claude-code',
      status: 'completed',
      parentKind: 'claude_subagent',
    },
  },
];

export const retryConversation: Event[] = [
  prompt('Run the deploy verification suite and summarize the results.'),
  bash('go test ./internal/session/...', 'completed', 'ok'),
  {
    type: 'retry',
    data: {
      attempt: 1,
      maxAttempts: 3,
      status: 'succeeded',
      reason:
        'Lost the connection to the agent’s sandbox while Claude Code was running',
      backoffMs: 2000,
    },
  },
  say(
    'All session tests passed on the first automatic retry after the tunnel reconnected.',
  ),
  turnEnd,
  prompt('Now run the full integration suite and deploy the release.'),
  bash('make test-go', 'in_progress'),
  {
    type: 'retry',
    data: {
      attempt: 1,
      maxAttempts: 3,
      status: 'failed',
      reason: 'The server restarted during this turn',
      backoffMs: 2000,
    },
  },
  {
    type: 'retry',
    data: {
      attempt: 2,
      maxAttempts: 3,
      status: 'waiting',
      reason:
        'Lost the connection to the agent’s sandbox while Claude Code was running',
      backoffMs: 5000,
      retryAt: new Date(Date.now() + 45_000).toISOString(),
    },
  },
];

/** A thread with a long multi-turn history for verifying instant tail loading. */
export const longConversation: Event[] = Array.from({ length: 50 }, (_, i) => {
  const n = i + 1;
  return [
    prompt(`Turn ${n}: check build step ${n} and summarize the changes`),
    think(`Reviewing step ${n} logs and diff output.`),
    bash(`go test ./internal/pkg${n}`, 'completed', `ok pkg${n} 0.12s`),
    say(
      `Completed turn **${n}**.\n\n\`\`\`ts\nexport const step${n} = ${n};\n\`\`\`\n\nAll assertions passed for step ${n}.`,
    ),
    turnEnd,
  ];
}).flat();

/** A colour gradient, too large to come with a slim page. */
function gradientPng(width: number, height: number): string {
  const chunk = (type: string, data: Buffer) => {
    const body = Buffer.concat([Buffer.from(type), data]);
    const out = Buffer.alloc(body.length + 8);
    out.writeUInt32BE(data.length);
    body.copy(out, 4);
    out.writeUInt32BE(crc32(body), body.length + 4);
    return out;
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(width);
  head.writeUInt32BE(height, 4);
  head.set([8, 2], 8);
  const rows = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++)
    for (let x = 0; x < width; x++)
      rows.set(
        [40 + (x * 90) / width, 60 + (y * 120) / height, 150],
        y * (width * 3 + 1) + 1 + x * 3,
      );
  return Buffer.concat([
    Buffer.from('\x89PNG\r\n\x1a\n', 'latin1'),
    chunk('IHDR', head),
    chunk('IDAT', deflateSync(rows)),
    chunk('IEND', Buffer.alloc(0)),
  ]).toString('base64');
}

/** In an output, makes the mock refuse to load the event. */
export const NEVER_LOADS = 'mock: never loads';
/** In an output, makes the mock never answer the request for the event. */
export const STALLS = 'mock: stalls';

const manyLines = (what: string) =>
  Array.from({ length: 120 }, (_, i) => `${what} ${i + 1}: ok`).join('\n');

/** A thread whose page leaves out long outputs and image data. */
export const slimConversation: Event[] = [
  {
    type: 'prompt',
    data: {
      text: 'The badge is off in this screenshot. Can you fix it?',
      images: [{ mimeType: 'image/png', data: gradientPng(720, 420) }],
    },
  },
  bash('bun test --verbose', 'completed', manyLines('test')),
  say('The tests pass. This one shows its output once it is loaded.'),
  bash('make e2e', 'completed', `${NEVER_LOADS}\n${manyLines('step')}`),
  say('This one cannot be loaded right now.'),
  bash('git log --stat', 'completed', `${STALLS}\n${manyLines('commit')}`),
  say('And this one is still on its way. The change itself:'),
  tool(
    'Edit src/Badge.tsx',
    'edit',
    'completed',
    { file_path: 'src/Badge.tsx' },
    [
      {
        type: 'diff',
        path: 'src/Badge.tsx',
        oldText: `${manyLines('// line')}\nconst top = 2;\n`,
        newText: `${manyLines('// line')}\nconst top = 0;\n`,
      },
    ],
  ),
  say('Done: the badge now sits on the cap height.'),
  turnEnd,
];

export const cliPresets: components['schemas']['CLIPreset'][] = [
  {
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
        script:
          'arch=$(dpkg --print-architecture)\nversion=$(curl -fsSI -o /dev/null -w \'%{redirect_url}\' https://github.com/cli/cli/releases/latest | sed \'s#.*/tag/v##\')\ndest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")\nmkdir -p "$dest"\ncurl -fsSL "https://github.com/cli/cli/releases/download/v${version}/gh_${version}_linux_${arch}.tar.gz" | tar -xz --strip-components=2 -C "$dest" "gh_${version}_linux_${arch}/bin/gh"\nchmod +x "$dest/gh"',
      },
      instructions:
        '`gh` is installed and authenticated for GitHub. Use `gh pr`, `gh issue`, `gh repo`, and `gh run`. Run `gh auth status` to check the sign-in.',
      env: {
        GH_NO_EXTENSION_UPDATE_NOTIFIER: '1',
        GH_NO_UPDATE_NOTIFIER: '1',
        GH_PROMPT_DISABLED: '1',
      },
      auth: {
        mode: 'cli_login',
        label: 'Sign in with browser',
        allowOrgFallback: true,
        helpText:
          'Runs `gh auth login` for GitHub.com over HTTPS. Copy the one-time code shown below, open github.com/login/device, and paste the code to authorize GitHub CLI.',
        helpUrl: 'https://github.com/login/device',
        cliLogin: {
          command:
            'gh auth login --hostname github.com --git-protocol https --web --insecure-storage',
          credentialPaths: ['.config/gh/hosts.yml'],
          urlPattern: 'https://github\\.com/login/device\\S*',
          callbackMode: 'poll',
        },
        alternatives: [
          {
            mode: 'token',
            label: 'Personal access token',
            helpText:
              'Create a token (the link pre-fills the name "agenthold" and the repo, read:org, workflow, and gist scopes) and paste it below. The token stays in the egress proxy and never enters sandboxes.',
            helpUrl:
              'https://github.com/settings/tokens/new?description=agenthold&scopes=repo,read:org,workflow,gist',
            env: {
              GH_TOKEN: '{{placeholder}}',
            },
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
          {
            mode: 'file',
            label: 'Credentials file',
            helpText:
              'Paste ~/.config/gh/hosts.yml from a machine where you are signed in to gh. It only holds the token if you signed in with `gh auth login --insecure-storage` (otherwise the token lives in your OS keychain).',
            file: {
              paths: ['.config/gh/hosts.yml'],
            },
          },
        ],
      },
    },
  },
  {
    id: 'twg',
    name: 'Atlassian CLI (twg) — Jira & Bitbucket Cloud',
    description:
      'Installs the Atlassian Teamwork Graph CLI (twg) for Jira, Bitbucket Cloud, Confluence, and Atlassian Cloud with interactive browser sign-in.',
    category: 'Developer Tools',
    slug: 'twg',
    toolName: 'Atlassian CLI (twg)',
    toolDescription:
      'Work with Jira issues, sprints, boards, Bitbucket Cloud repos, PRs, pipelines, and Confluence from the terminal.',
    config: {
      install: {
        script:
          'dest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")\nmkdir -p "$dest"\ncurl -fsSL --retry 2 https://teamwork-graph.atlassian.com/cli/install | bash -s -- --install-dir "$dest" --skip-login --skip-skills --yes',
      },
      instructions:
        '`twg` (Atlassian Teamwork Graph CLI) is installed for Jira and Bitbucket Cloud. Use `twg jira ...` for work items, sprints, and boards, and `twg bb ...` for Bitbucket Cloud repos, pull requests, and pipelines. Prefer `-o json` for structured output and run `twg help <terms>` or `twg help describe <command>` to inspect flags. Run `twg doctor` to check auth status.',
      env: {
        TWG_AGENT_DEFAULTS: '1',
        TWG_SECRET_STORE: 'file',
        TWG_BACKGROUND_UPDATE_CHECK: '0',
      },
      auth: {
        mode: 'cli_login',
        inSandbox: true,
        helpText:
          'Click Start sign-in to run `twg setup` in an interactive terminal for Atlassian OAuth (Jira & Cloud) and optional Bitbucket Cloud token setup. Open detected links in your browser, answer prompts directly in the terminal, and paste tokens with Cmd/Ctrl+V.',
        helpUrl: 'https://developer.atlassian.com/cloud/twg-cli/',
        cliLogin: {
          command: 'twg setup --force-auth',
          credentialPaths: [
            '.config/twg/auth.conf',
            '.config/twg/consent.json',
            '.config/twg/auth-profiles.json',
          ],
          env: {
            TWG_SECRET_STORE: 'file',
            TWG_BACKGROUND_UPDATE_CHECK: '0',
          },
          urlPattern: 'https://(?:auth|id)\\.atlassian\\.com/\\S+',
          callbackMode: 'auto',
        },
      },
    },
  },
  {
    id: 'gcx',
    name: 'Grafana CLI (gcx) — Service Account Token',
    description:
      'Pre-configures gcx with your Grafana server and injects users’ service account tokens through the egress proxy.',
    category: 'Observability',
    slug: 'gcx',
    toolName: 'Grafana CLI (gcx)',
    toolDescription:
      'Query Grafana dashboards, alerts, logs, and manage resources as code.',
    config: {
      install: {
        script:
          'arch=$(dpkg --print-architecture)\nversion=$(curl -fsSI -o /dev/null -w \'%{redirect_url}\' https://github.com/grafana/gcx/releases/latest | sed \'s#.*/tag/v##\')\ndest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")\nmkdir -p "$dest"\ncurl -fsSL "https://github.com/grafana/gcx/releases/download/v${version}/gcx_${version}_linux_${arch}.tar.gz" | tar -xz -C "$dest" gcx\nchmod +x "$dest/gcx"',
      },
      instructions:
        '`gcx` is installed and pre-configured for the `default` Grafana context.',
      env: { GCX_KEYCHAIN: 'off', GRAFANA_TOKEN: '{{placeholder}}' },
      files: {
        '.config/gcx/config.yaml':
          'credentials:\n  keychain: off\nstacks:\n  default:\n    grafana:\n      server: https://myorg.grafana.net\ncontexts:\n  default:\n    stack: default\ncurrent-context: default\n',
      },
      auth: {
        mode: 'token',
        allowOrgFallback: true,
        helpText:
          'Create a Grafana Service Account token and paste it below. The token stays in the egress proxy.',
        helpUrl: 'https://myorg.grafana.net/org/serviceaccounts',
        fields: [
          {
            name: 'token',
            label: 'Service Account Token',
            placeholder: 'glsa_...',
            secret: true,
            required: true,
          },
        ],
        egress: {
          hosts: ['myorg.grafana.net'],
          header: 'Authorization',
          placeholderOnly: true,
        },
      },
    },
  },
  {
    id: 'custom-oauth2',
    name: 'Custom CLI — OAuth2 / OIDC Browser Sign-in',
    description:
      'Standard OAuth2/OIDC with centralized token refresh and proxy injection.',
    category: 'Custom',
    slug: 'work-cli',
    toolName: 'Work CLI',
    toolDescription: 'Internal company CLI authenticated via OIDC.',
    config: {
      auth: {
        mode: 'oauth2',
        oauth: {
          flow: 'authorization_code',
          issuer: 'https://auth.example.com',
          clientId: 'work-cli',
          scopes: ['openid', 'profile', 'email', 'offline_access'],
        },
        egress: {
          hosts: ['api.example.com'],
          header: 'Authorization',
          placeholderOnly: true,
        },
      },
    },
  },
  {
    id: 'mcp-http-token',
    name: 'Remote MCP Server (HTTP) — Token / API Key',
    description:
      'Connects a Streamable HTTP MCP server with a proxy-injected bearer token so credentials never enter sandboxes.',
    category: 'MCP',
    slug: 'my-mcp',
    toolName: 'My MCP Server',
    toolDescription:
      'Remote HTTP MCP server authenticated via proxy-protected API token.',
    config: {
      mcp: {
        transport: 'http',
        url: 'https://mcp.example.com/mcp',
        headers: { Authorization: 'Bearer {{placeholder}}' },
      },
      auth: {
        mode: 'token',
        fields: [
          { name: 'token', label: 'API Token', secret: true, required: true },
        ],
        egress: {
          hosts: ['mcp.example.com'],
          header: 'Authorization',
          placeholderOnly: true,
        },
      },
    },
  },
  {
    id: 'mcp-stdio',
    name: 'Local MCP Server (stdio) — Token / No Auth',
    description:
      'Runs a local stdio MCP server inside each sandbox (via npx, uvx, or an installed binary).',
    category: 'MCP',
    slug: 'local-mcp',
    toolName: 'Local MCP Server',
    toolDescription:
      'Local stdio MCP server launched automatically for agent sessions.',
    config: {
      mcp: {
        transport: 'stdio',
        command: 'npx',
        args: ['-y', '@modelcontextprotocol/server-everything'],
      },
      auth: {
        mode: 'none',
      },
    },
  },
];

export const cliToolsList: components['schemas']['CLIToolsList'] = {
  layer: {
    hasInstall: true,
    latestRevision: 3,
    readyArches: ['amd64', 'arm64'],
    building: false,
    latestBuildStatus: 'ready',
    builds: [
      {
        id: 'bld_cli_3',
        imageId: 'sys_cli_tools',
        revision: 3,
        arch: 'arm64',
        nodeId: 'local',
        status: 'ready',
        error: '',
        layerSha256: 'abc123',
        layerSize: 42_000_000,
        zstdSize: 15_000_000,
        createdAt: '2026-06-01T09:00:00Z',
        finishedAt: '2026-06-01T09:00:42Z',
      },
    ],
  },
  tools: [
    {
      id: 'cli_gcx',
      scope: 'org',
      slug: 'gcx',
      name: 'Grafana CLI (gcx)',
      description:
        'Query Grafana dashboards, alerts, logs, and manage resources as code.',
      config: cliPresets[2].config,
      allowedRoles: ['admin', 'user'],
      enabled: true,
      hasMcp: false,
      hasClientSecret: false,
      hasOrgCredential: true,
      orgCredentialLabel: 'readonly-bot@myorg.grafana.net',
      connectedUsers: 6,
      inSandbox: false,
      createdAt: '2026-05-20T10:00:00Z',
      updatedAt: '2026-06-01T09:00:00Z',
    },
    {
      id: 'cli_work',
      scope: 'org',
      slug: 'work-cli',
      name: 'Work CLI',
      description: 'Internal deployment and service inspection CLI.',
      config: cliPresets[3].config,
      allowedRoles: ['admin', 'user'],
      enabled: true,
      hasMcp: false,
      hasClientSecret: true,
      hasOrgCredential: false,
      orgCredentialLabel: '',
      connectedUsers: 4,
      inSandbox: false,
      createdAt: '2026-05-22T12:00:00Z',
      updatedAt: '2026-05-28T15:00:00Z',
    },
    {
      id: 'cli_ops',
      scope: 'org',
      slug: 'ops-login',
      name: 'Grafana Cloud (gcx login)',
      description: 'Interactive browser login for Grafana Cloud.',
      config: {
        auth: {
          mode: 'cli_login',
          inSandbox: true,
          helpText:
            'Click Sign in to run gcx login in a clean session and sync your config.',
          cliLogin: {
            command: 'gcx login',
            credentialPaths: ['.config/gcx/config.yaml'],
            callbackMode: 'auto',
          },
        },
      },
      allowedRoles: ['admin'],
      enabled: true,
      hasMcp: false,
      hasClientSecret: false,
      hasOrgCredential: false,
      orgCredentialLabel: '',
      connectedUsers: 1,
      inSandbox: true,
      createdAt: '2026-05-25T10:00:00Z',
      updatedAt: '2026-05-25T10:00:00Z',
    },
    {
      id: 'cli_linear_personal',
      scope: 'personal',
      ownerId: 'u-ada',
      ownerName: 'Ada Lovelace',
      ownerEmail: 'ada@example.com',
      slug: 'linear-mcp',
      name: 'Linear MCP',
      description: 'Query and update Linear issues via remote HTTP MCP.',
      config: {
        mcp: {
          transport: 'http',
          url: 'https://mcp.linear.app/mcp',
          headers: { Authorization: 'Bearer {{placeholder}}' },
        },
        auth: {
          mode: 'token',
          fields: [
            {
              name: 'token',
              label: 'Linear API Key',
              placeholder: 'lin_api_...',
              secret: true,
              required: true,
            },
          ],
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
      createdAt: '2026-06-02T11:00:00Z',
      updatedAt: '2026-06-02T11:00:00Z',
    },
  ],
};

// A browser sign-in whose command failed right away: the UI shows its output.
export const failedCLILogin: components['schemas']['CLILoginFlow'] = {
  flowId: 'cliflow_mock',
  status: 'failed',
  callbackMode: 'poll',
  message: 'CLI login exited with code 1',
  output:
    'The value of the GH_TOKEN environment variable is being used for authentication.\nTo have GitHub CLI store credentials instead, first clear the value from the environment.',
};

export const myCLIs: components['schemas']['UserCLIStatus'][] = [
  {
    id: 'cli_linear_personal',
    scope: 'personal',
    ownerId: 'u-ada',
    slug: 'linear-mcp',
    name: 'Linear MCP',
    description: 'Query and update Linear issues via remote HTTP MCP.',
    enabled: true,
    hasMcp: true,
    mcpTransport: 'http',
    config: {
      mcp: {
        transport: 'http',
        url: 'https://mcp.linear.app/mcp',
        headers: { Authorization: 'Bearer {{placeholder}}' },
      },
      auth: {
        mode: 'token',
        fields: [
          {
            name: 'token',
            label: 'Linear API Key',
            placeholder: 'lin_api_...',
            secret: true,
            required: true,
          },
        ],
        egress: {
          hosts: ['mcp.linear.app'],
          header: 'Authorization',
          placeholderOnly: true,
        },
      },
    },
    authMode: 'token',
    helpText:
      'Paste your Linear API key. It stays in the egress proxy and never enters sandboxes.',
    fields: [
      {
        name: 'token',
        label: 'Linear API Key',
        placeholder: 'lin_api_...',
        secret: true,
        required: true,
      },
    ],
    connected: true,
    source: 'user',
    label: 'lin_…9f2a',
    inSandbox: false,
    hasOrgFallback: false,
    orgFallbackLabel: '',
    allowOrgFallback: false,
  },
  {
    id: 'cli_twg',
    scope: 'org',
    slug: 'twg',
    name: 'Atlassian CLI (twg)',
    description:
      'Work with Jira issues, sprints, boards, Bitbucket Cloud repos, PRs, pipelines, and Confluence from the terminal.',
    enabled: true,
    hasMcp: false,
    authMode: 'cli_login',
    callbackMode: 'auto',
    helpText:
      'Click Start sign-in to run `twg setup` in an interactive terminal for Atlassian OAuth (Jira & Cloud) and optional Bitbucket Cloud token setup. Open detected links in your browser, answer prompts directly in the terminal, and paste tokens with Cmd/Ctrl+V.',
    helpUrl: 'https://developer.atlassian.com/cloud/twg-cli/',
    connected: false,
    source: 'none',
    label: '',
    inSandbox: true,
    hasOrgFallback: false,
    orgFallbackLabel: '',
    allowOrgFallback: false,
  },
  {
    id: 'cli_gh',
    scope: 'org',
    slug: 'gh',
    name: 'GitHub CLI (gh)',
    description:
      'Work with GitHub repositories, pull requests, issues, releases, and Actions from the terminal.',
    enabled: true,
    hasMcp: false,
    authMode: 'cli_login',
    callbackMode: 'poll',
    helpText:
      'Runs `gh auth login` for GitHub.com over HTTPS. Copy the one-time code shown below, open github.com/login/device, and paste the code to authorize GitHub CLI.',
    helpUrl: 'https://github.com/login/device',
    methods: [
      {
        mode: 'cli_login',
        label: 'Sign in with browser',
        helpText:
          'Runs `gh auth login` for GitHub.com over HTTPS. Copy the one-time code shown below, open github.com/login/device, and paste the code to authorize GitHub CLI.',
        helpUrl: 'https://github.com/login/device',
        callbackMode: 'poll',
      },
      {
        mode: 'token',
        label: 'Personal access token',
        helpText:
          'Create a token (the link pre-fills the name "agenthold" and the repo, read:org, workflow, and gist scopes) and paste it below. The token stays in the egress proxy and never enters sandboxes.',
        helpUrl:
          'https://github.com/settings/tokens/new?description=agenthold&scopes=repo,read:org,workflow,gist',
        fields: [
          {
            name: 'token',
            label: 'Personal Access Token',
            placeholder: 'ghp_... or github_pat_...',
            secret: true,
            required: true,
          },
        ],
      },
      {
        mode: 'file',
        label: 'Credentials file',
        helpText:
          'Paste ~/.config/gh/hosts.yml from a machine where you are signed in to gh. It only holds the token if you signed in with `gh auth login --insecure-storage` (otherwise the token lives in your OS keychain).',
        filePaths: ['.config/gh/hosts.yml'],
      },
    ],
    connected: false,
    source: 'none',
    label: '',
    inSandbox: true,
    hasOrgFallback: false,
    orgFallbackLabel: '',
    allowOrgFallback: true,
  },
  {
    id: 'cli_gcx',
    scope: 'org',
    slug: 'gcx',
    name: 'Grafana CLI (gcx)',
    description:
      'Query Grafana dashboards, alerts, logs, and manage resources as code.',
    enabled: true,
    hasMcp: false,
    authMode: 'token',
    helpText:
      'Create a Grafana Service Account token and paste it below. The token stays in the egress proxy.',
    helpUrl: 'https://myorg.grafana.net/org/serviceaccounts',
    fields: [
      {
        name: 'token',
        label: 'Service Account Token',
        placeholder: 'glsa_...',
        secret: true,
        required: true,
      },
    ],
    connected: true,
    source: 'org_fallback',
    label: 'readonly-bot@myorg.grafana.net',
    inSandbox: false,
    hasOrgFallback: true,
    orgFallbackLabel: 'readonly-bot@myorg.grafana.net',
    allowOrgFallback: true,
  },
  {
    id: 'cli_work',
    scope: 'org',
    slug: 'work-cli',
    name: 'Work CLI',
    description: 'Internal deployment and service inspection CLI.',
    enabled: true,
    hasMcp: false,
    authMode: 'oauth2',
    oauthFlow: 'authorization_code',
    helpText: 'Sign in with your corporate OIDC account.',
    connected: true,
    source: 'user',
    label: 'ada@example.com',
    inSandbox: false,
    expiresAt: '2026-12-03T20:00:00Z',
    hasOrgFallback: false,
    orgFallbackLabel: '',
    allowOrgFallback: false,
  },
  {
    id: 'cli_ops',
    scope: 'org',
    slug: 'ops-login',
    name: 'Grafana Cloud (gcx login)',
    description: 'Interactive browser login for Grafana Cloud.',
    enabled: true,
    hasMcp: false,
    authMode: 'cli_login',
    callbackMode: 'auto',
    helpText:
      'Click Sign in to run gcx login in a clean session and sync your config.',
    connected: false,
    source: 'none',
    label: '',
    inSandbox: true,
    hasOrgFallback: false,
    orgFallbackLabel: '',
    allowOrgFallback: false,
  },
];

export const memories: S['Memory'][] = [
  {
    id: 'mem_sqlc_bigint',
    scope: 'project',
    projectId: 'p-agenthold',
    title: 'Use BIGINT in Postgres migrations to match SQLite INTEGER',
    content:
      'sqlc maps SQLite INTEGER and Postgres BIGINT both to int64 in Go. Using INTEGER in Postgres produces int32 and breaks adaptergen.',
    tags: ['sqlc', 'migrations', 'postgres'],
    pinned: true,
    shared: true,
    createdBy: 'agent:a1',
    createdByName: 'creator',
    createdAt: ago(1400),
    updatedAt: ago(45),
  },
  {
    id: 'mem_kvm_lock',
    scope: 'project',
    projectId: 'p-agenthold',
    title: 'Wrap KVM experiments on korriban with flock',
    content:
      'The background builder shares /dev/kvm on korriban. Run experiments under `flock /tmp/agenthold-kvm.lock` so Firecracker boots do not race the builder.',
    tags: ['kvm', 'korriban', 'firecracker'],
    pinned: false,
    shared: true,
    createdBy: 'u2',
    createdByName: 'Alex',
    createdAt: ago(2800),
    updatedAt: ago(320),
  },
  {
    id: 'mem_ui_shots',
    scope: 'project',
    projectId: 'p-agenthold',
    title: 'Verify light, dark, and mobile screenshots on mock backend',
    content:
      'Run `cd web && bun run shot <path>` and `--size 390x844` before opening UI PRs. Add new fixture data in web/mock/fixtures.ts.',
    tags: ['ui', 'testing'],
    pinned: false,
    shared: false,
    createdBy: 'u1',
    createdByName: 'Dana',
    createdAt: ago(900),
    updatedAt: ago(180),
  },
  {
    id: 'mem_ag_commits',
    scope: 'agent',
    agentId: 'a1',
    title: 'Keep commit subjects under 70 characters',
    content:
      'Use concise imperative commit titles matching recent git log style, without ticket prefixes.',
    tags: ['git', 'style'],
    pinned: true,
    shared: false,
    createdBy: 'u1',
    createdByName: 'Dana',
    createdAt: ago(4200),
    updatedAt: ago(90),
  },
  {
    id: 'mem_ag_tests',
    scope: 'agent',
    agentId: 'a1',
    title: 'Run race detector on Go packages before pushing',
    content:
      'Use `CGO_ENABLED=1 go test -race ./...` locally so race conditions are caught before GitHub CI.',
    tags: ['go', 'ci'],
    pinned: false,
    shared: false,
    createdBy: 'agent:a1',
    createdByName: 'creator',
    createdAt: ago(1600),
    updatedAt: ago(200),
  },
  {
    id: 'mem_ag_rev_1',
    scope: 'agent',
    agentId: 'a3',
    title: 'Check authz boundaries on every new HTTP endpoint',
    content:
      'Verify non-owners get 404 (not 403) when they cannot read a resource, and shared users only get read/prompt actions.',
    tags: ['security', 'authz'],
    pinned: true,
    shared: false,
    createdBy: 'agent:a3',
    createdByName: 'reviewer',
    createdAt: ago(3000),
    updatedAt: ago(60),
  },
  {
    id: 'mem_ag_rev_2',
    scope: 'agent',
    agentId: 'a3',
    title: 'Keep commit subjects under 70 characters',
    content: 'Already configured on reviewer too.',
    tags: ['git'],
    pinned: false,
    shared: false,
    createdBy: 'u1',
    createdByName: 'Dana',
    createdAt: ago(2000),
    updatedAt: ago(120),
  },
];

export const harnessVersions: S['HarnessVersionState'][] = [
  {
    harnessId: 'antigravity',
    name: 'Antigravity',
    updatable: true,
    imageVersion: '1.5.21',
    version: '1.5.21',
    fromImage: true,
    latestVersion: '1.5.25',
    autoUpdate: false,
    updateAvailable: true,
    checkedAt: ago(12),
    checkError: '',
  },
  {
    harnessId: 'claude-code',
    name: 'Claude Code',
    updatable: true,
    imageVersion: '2.1.330',
    version: '2.1.337',
    fromImage: false,
    latestVersion: '2.1.337',
    autoUpdate: true,
    updateAvailable: false,
    checkedAt: ago(12),
    checkError: '',
  },
  {
    harnessId: 'codex',
    name: 'Codex',
    updatable: true,
    imageVersion: '0.171.0',
    version: '0.174.0',
    fromImage: false,
    latestVersion: '0.174.0',
    autoUpdate: true,
    updateAvailable: false,
    checkedAt: ago(12),
    checkError: '',
  },
  {
    harnessId: 'opencode',
    name: 'OpenCode',
    updatable: true,
    imageVersion: '1.19.5',
    version: '1.19.5',
    fromImage: true,
    latestVersion: '',
    autoUpdate: true,
    updateAvailable: false,
    checkError:
      'GET https://registry.npmjs.org/opencode-ai/latest: 503 Service Unavailable',
  },
];

export const skills: S['Skill'][] = [
  {
    id: 'skl_react_bp',
    slug: 'vercel-react-best-practices',
    name: 'vercel-react-best-practices',
    description:
      'React and Next.js performance optimization guidelines from Vercel Engineering.',
    content: `---
name: vercel-react-best-practices
description: React and Next.js performance optimization guidelines from Vercel Engineering.
---

# Vercel React Best Practices

Prefer server components where possible, eliminate request waterfalls, and keep client bundles small.
`,
    files: [
      {
        path: 'rules/async-parallel.md',
        content:
          '# Eliminate Waterfalls\nUse Promise.all for independent async work.\n',
      },
      {
        path: 'rules/bundle-dynamic-imports.md',
        content:
          '# Dynamic Imports\nLazy load heavy visual editors and charts.\n',
      },
    ],
    sourceType: 'skills_sh',
    sourceRepo: 'vercel-labs/agent-skills',
    sourceRef: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
    sourcePath: 'skills/react-best-practices',
    sourceSkillId: 'vercel-react-best-practices',
    sourceUrl:
      'https://github.com/vercel-labs/agent-skills/tree/main/skills/react-best-practices',
    enabled: true,
    createdBy: 'u1',
    createdAt: ago(2400),
    updatedAt: ago(120),
  },
  {
    id: 'skl_org_security',
    slug: 'security-review',
    name: 'Organization Security Review',
    description:
      'Pre-merge security checklist for authz checks, SQL injection, and SSRF protection.',
    content: `---
name: security-review
description: Pre-merge security checklist for authz checks, SQL injection, and SSRF protection.
---

# Organization Security Review

1. Verify every new HTTP handler checks authentication and authorization.
2. Validate outbound URLs against private/loopback IP ranges.
3. Ensure secrets never enter sandbox environment variables unless explicitly marked inSandbox.
`,
    files: [],
    sourceType: 'manual',
    enabled: true,
    createdBy: 'u1',
    createdAt: ago(1200),
    updatedAt: ago(60),
  },
];

export const toolProvidedSkills: S['ToolProvidedSkill'][] = [
  {
    toolId: 'cli_gcx',
    toolSlug: 'gcx',
    toolName: 'Grafana CLI (gcx)',
    toolScope: 'org',
    slug: 'grafana-dashboards',
    name: 'Grafana Dashboards',
    description:
      'Query alerts, dashboards, and Prometheus metrics cleanly with gcx.',
    fileCount: 1,
    source: 'grafana/agent-skills',
    sourceUrl: 'https://github.com/grafana/agent-skills',
  },
];

export const agentSkills: S['Skill'][] = [
  {
    id: 'askl_browser',
    agentId: 'a1',
    slug: 'agent-browser',
    name: 'agent-browser',
    description:
      'Browser automation workflows for testing interactive frontend flows.',
    content: `---
name: agent-browser
description: Browser automation workflows for testing interactive frontend flows.
---

# Agent Browser

Inspect rendered layouts, take screenshots across themes, and verify interactive states.
`,
    files: [],
    sourceType: 'skills_sh',
    sourceRepo: 'vercel-labs/agent-browser',
    sourceRef: 'f0e1d2c3b4a5968778695a4b3c2d1e0f9a8b7c6d',
    sourcePath: 'skills/agent-browser',
    sourceSkillId: 'agent-browser',
    sourceUrl: 'https://github.com/vercel-labs/agent-browser',
    enabled: true,
    createdBy: 'u1',
    createdAt: ago(480),
    updatedAt: ago(30),
  },
];

export const skillCatalog: S['SkillCatalogEntry'][] = [
  {
    id: 'vercel-labs/skills/find-skills',
    source: 'vercel-labs/skills',
    skillId: 'find-skills',
    name: 'find-skills',
    installs: 4716204,
    isOfficial: true,
    url: 'https://skills.sh/vercel-labs/skills/find-skills',
  },
  {
    id: 'vercel-labs/agent-browser/agent-browser',
    source: 'vercel-labs/agent-browser',
    skillId: 'agent-browser',
    name: 'agent-browser',
    installs: 1907497,
    isOfficial: true,
    url: 'https://skills.sh/vercel-labs/agent-browser/agent-browser',
  },
  {
    id: 'vercel-labs/agent-skills/vercel-react-best-practices',
    source: 'vercel-labs/agent-skills',
    skillId: 'vercel-react-best-practices',
    name: 'vercel-react-best-practices',
    installs: 966885,
    isOfficial: true,
    url: 'https://skills.sh/vercel-labs/agent-skills/vercel-react-best-practices',
  },
  {
    id: 'anthropics/skills/frontend-design',
    source: 'anthropics/skills',
    skillId: 'frontend-design',
    name: 'frontend-design',
    installs: 642100,
    isOfficial: true,
    url: 'https://skills.sh/anthropics/skills/frontend-design',
  },
];
