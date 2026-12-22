import { queryOptions } from '@tanstack/react-query';
import { api, unwrap } from './client';
import type { components } from './schema';

export type User = components['schemas']['User'];
export type AuthProvider = components['schemas']['AuthProvider'];
export type Version = components['schemas']['Version'];

export const versionQuery = queryOptions({
  queryKey: ['version'],
  queryFn: () => unwrap(api.GET('/version')),
  staleTime: Infinity,
  retry: false,
});

export const meQuery = queryOptions({
  queryKey: ['me'],
  queryFn: () => unwrap(api.GET('/me')),
  retry: false,
});

export type UserSettings = components['schemas']['UserSettings'];

export const mySettingsQuery = queryOptions({
  queryKey: ['me', 'settings'],
  queryFn: () => unwrap(api.GET('/me/settings')),
  retry: false,
});

export const providersQuery = queryOptions({
  queryKey: ['providers'],
  queryFn: () => unwrap(api.GET('/auth/providers')),
  retry: false,
});

export type Agent = components['schemas']['Agent'];
export type AgentKind = components['schemas']['AgentKind'];
export type SandboxState = components['schemas']['SandboxState'];
export type AgentMove = components['schemas']['AgentMove'];
export type NodeInfo = components['schemas']['NodeInfo'];

/** Move states in progress (the others are final). */
export const isMoveActive = (m: { state: AgentMove['state'] } | undefined) =>
  !!m && ['stopping', 'preparing', 'copying', 'finishing'].includes(m.state);

const TRANSIENT: SandboxState[] = [
  'creating',
  'starting',
  'stopping',
  'rebuilding',
  'destroying',
];
export const isTransient = (s: SandboxState) => TRANSIENT.includes(s);

export const POLL_MS = 1000;

export const RUNNING_POLL_MS = 10_000;

/** refetchInterval for a single agent: fast while transient, slow while
 * running (to refresh sleepsAt and notice it falling asleep). */
export const agentPollInterval = (
  a: { state: SandboxState; move?: unknown } | undefined,
) =>
  a && (isTransient(a.state) || a.move) ? POLL_MS : a ? RUNNING_POLL_MS : false;

/** refetchInterval for an agent list: poll while any agent is transient. */
export const agentsPollInterval = (
  list: { state: SandboxState; move?: unknown }[] | undefined,
) =>
  list?.some((a) => isTransient(a.state) || a.move)
    ? POLL_MS
    : list?.length
      ? RUNNING_POLL_MS
      : false;

export const nodesQuery = queryOptions({
  queryKey: ['nodes'],
  queryFn: () => unwrap(api.GET('/nodes')),
  refetchInterval: RUNNING_POLL_MS,
  retry: false,
});

/** Everything running on this installation. Admins only. React Query's
 * interval polling pauses while the tab is hidden. */
export const OVERVIEW_POLL_MS = 5000;
export const overviewQuery = queryOptions({
  queryKey: ['admin', 'overview'],
  queryFn: () => unwrap(api.GET('/admin/overview')),
  refetchInterval: OVERVIEW_POLL_MS,
  refetchIntervalInBackground: false,
  retry: false,
});

export const sandboxLimitsQuery = queryOptions({
  queryKey: ['sandbox', 'limits'],
  queryFn: () => unwrap(api.GET('/sandbox/limits')),
  retry: false,
});

/** Agents you own and agents shared with you. */
export const agentsQuery = queryOptions({
  queryKey: ['agents'],
  queryFn: () => unwrap(api.GET('/agents')),
  refetchInterval: (q) => agentsPollInterval(q.state.data),
  retry: false,
});

/** Your templates: stopped machines to clone. The agents list leaves them out. */
export const templatesQuery = queryOptions({
  queryKey: ['agents', 'templates'],
  queryFn: () =>
    unwrap(api.GET('/agents', { params: { query: { template: 'true' } } })),
  refetchInterval: (q) => agentsPollInterval(q.state.data),
  retry: false,
});

export const agentQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId],
    queryFn: () =>
      unwrap(api.GET('/agents/{agentId}', { params: { path: { agentId } } })),
    refetchInterval: (q) => agentPollInterval(q.state.data),
    retry: false,
  });

export type Session = components['schemas']['Session'];
export type SessionGit = components['schemas']['SessionGit'];
export type PermissionMode = components['schemas']['PermissionMode'];
export type QueuedMessage = components['schemas']['QueuedMessage'];
export type SessionShareRole = components['schemas']['SessionShareRole'];
export type SessionAccessRole = components['schemas']['SessionAccessRole'];
export type SessionShare = components['schemas']['SessionShare'];
export type SessionAccessList = components['schemas']['SessionAccessList'];
export type SharedThread = components['schemas']['SharedThread'];
export type SessionReviewComment =
  components['schemas']['SessionReviewComment'];
export type ReviewCommentSide = components['schemas']['ReviewCommentSide'];
export type SessionHandoffResult =
  components['schemas']['SessionHandoffResult'];
export type FileSearchResult = components['schemas']['FileSearchResult'];
export type FileMatch = components['schemas']['FileMatch'];
export type HarnessType = components['schemas']['HarnessType'];
export type CustomHarness = components['schemas']['CustomHarness'];
export type CustomHarnessInput = components['schemas']['CustomHarnessInput'];
export type CustomHarnessPatch = components['schemas']['CustomHarnessPatch'];
export type AcpRegistryAgent = components['schemas']['AcpRegistryAgent'];
export type AcpRegistrySearchResponse =
  components['schemas']['AcpRegistrySearchResponse'];
export type HarnessAuthFlow = components['schemas']['HarnessAuthFlow'];

export const sessionQueueQuery = (sessionId: string) =>
  queryOptions({
    queryKey: ['sessions', sessionId, 'queue'],
    queryFn: () =>
      unwrap(
        api.GET('/sessions/{sessionId}/queue', {
          params: { path: { sessionId } },
        }),
      ),
    retry: false,
  });

export const sessionSharesQuery = (sessionId: string) =>
  queryOptions({
    queryKey: ['sessions', sessionId, 'shares'],
    queryFn: () =>
      unwrap(
        api.GET('/sessions/{sessionId}/shares', {
          params: { path: { sessionId } },
        }),
      ),
    retry: false,
  });

export const sessionReviewCommentsQuery = (sessionId: string) =>
  queryOptions({
    queryKey: ['sessions', sessionId, 'review-comments'],
    queryFn: () =>
      unwrap(
        api.GET('/sessions/{sessionId}/review-comments', {
          params: { path: { sessionId } },
        }),
      ),
    retry: false,
  });

export const fileSearchQuery = (
  agentId: string,
  q: string,
  path?: string,
  limit = 10,
) =>
  queryOptions({
    queryKey: ['agents', agentId, 'files', 'search', path ?? '', q, limit],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/files/search', {
          params: {
            path: { agentId },
            query: { ...(path ? { path } : {}), q, limit },
          },
        }),
      ),
    staleTime: 10_000,
    retry: false,
  });

export const sessionsQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'sessions'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/sessions', {
          params: { path: { agentId } },
        }),
      ),
    refetchInterval: 5000,
    retry: false,
  });

/**
 * The models of the agent's harness (what it last reported, or a fallback).
 * With harness, those it would have on that other harness (owners only).
 */
export const modelsQuery = (agentId: string, harness?: string) =>
  queryOptions({
    queryKey: harness
      ? ['agents', agentId, 'models', harness]
      : ['agents', agentId, 'models'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/models', {
          params: { path: { agentId }, query: harness ? { harness } : {} },
        }),
      ),
    retry: false,
  });

/**
 * The agent's harness as it runs now (does not wake the agent). Polled slowly:
 * `updatePending` appears once a newer harness version is installed.
 */
export const harnessStateQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'harness'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/harness', { params: { path: { agentId } } }),
      ),
    refetchInterval: 60_000,
    retry: false,
  });

export const harnessesQuery = queryOptions({
  queryKey: ['harnesses'],
  queryFn: () => unwrap(api.GET('/harnesses')),
  retry: false,
});

export const customHarnessesQuery = queryOptions({
  queryKey: ['me', 'harnesses'],
  queryFn: () => unwrap(api.GET('/me/harnesses')),
  retry: false,
});

export const acpRegistryQuery = (q: string, limit = 30) =>
  queryOptions({
    queryKey: ['acp-registry', q, limit],
    queryFn: () =>
      unwrap(
        api.GET('/acp-registry', {
          params: { query: { q: q || undefined, limit } },
        }),
      ),
    staleTime: 60_000,
    retry: false,
  });

export type AccessList = components['schemas']['AccessList'];
export type Share = components['schemas']['Share'];
export type AuditEntry = components['schemas']['AuditEntry'];
export type AgentRole = components['schemas']['AgentRole'];

/** Owners configure, share and delete; shared users only use the agent. */
export const isOwner = (a: { role: AgentRole } | undefined) =>
  a?.role === 'owner';

export const accessQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'shares'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/shares', { params: { path: { agentId } } }),
      ),
    retry: false,
  });

export type ProviderLoginInfo = components['schemas']['ProviderLoginInfo'];
export type AgentLogin = components['schemas']['AgentLogin'];

/** Your account-level harness logins (Claude Code, Codex). */
export const providerLoginsQuery = queryOptions({
  queryKey: ['me', 'provider-logins'],
  queryFn: () => unwrap(api.GET('/me/provider-logins')),
  retry: false,
});

export type Exposure = components['schemas']['Exposure'];
export type ExposureAccess = components['schemas']['ExposureAccess'];

/** Ports of the machine served at preview URLs. */
export const exposuresQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'exposures'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/exposures', {
          params: { path: { agentId } },
        }),
      ),
    retry: false,
  });

export type BrowserState = components['schemas']['BrowserState'];
export type BrowserElement = components['schemas']['BrowserElement'];
export type BrowserRect = components['schemas']['BrowserRect'];
export type BrowserInteractInput =
  components['schemas']['BrowserInteractInput'];

/** The machine's headless browser (never starts it). */
export const browserStatusQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'browser', 'status'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/browser/status', {
          params: { path: { agentId } },
        }),
      ),
    retry: false,
  });

export type Service = components['schemas']['Service'];
export type ServiceStatus = components['schemas']['ServiceStatus'];

/** Services supervised in a machine (agent or app). */
export const servicesQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'services'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/services', {
          params: { path: { agentId } },
        }),
      ),
    refetchInterval: 5000,
    retry: false,
  });

export type AgentStorage = components['schemas']['AgentStorage'];
export type StorageWorkspace = components['schemas']['StorageWorkspace'];
export type AgentDiskUsage = components['schemas']['AgentDiskUsage'];

/** What takes space in an agent's machine; measuring takes a moment. */
export const agentStorageQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'storage'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/storage', {
          params: { path: { agentId } },
        }),
      ),
    staleTime: 30_000,
    retry: false,
  });

export type AdminUser = components['schemas']['AdminUser'];

/** Every user with its roles. Needs users.manage. */
export const adminUsersQuery = queryOptions({
  queryKey: ['admin', 'users'],
  queryFn: () => unwrap(api.GET('/admin/users')),
  retry: false,
});

export type RoleInfo = components['schemas']['RoleInfo'];
export type RoleList = components['schemas']['RoleList'];
export type Team = components['schemas']['Team'];
export type TeamAccess = components['schemas']['TeamAccess'];
export type TeamMembership = components['schemas']['TeamMembership'];

/** Every role with its permissions, and the permission catalog. Needs users.manage. */
export const adminRolesQuery = queryOptions({
  queryKey: ['admin', 'roles'],
  queryFn: () => unwrap(api.GET('/admin/roles')),
  retry: false,
});

/** Every team with its role grants. Needs users.manage. */
export const adminTeamsQuery = queryOptions({
  queryKey: ['admin', 'teams'],
  queryFn: () => unwrap(api.GET('/admin/teams')),
  retry: false,
});

export type GitSettings = components['schemas']['GitSettings'];
export type GitCredential = components['schemas']['GitCredential'];
export type GitRepo = components['schemas']['GitRepo'];
export type GitRepoList = components['schemas']['GitRepoList'];
export type GitRepoStatus = components['schemas']['GitRepoStatus'];

/** Your git author identity and connected HTTPS credentials. */
export const gitSettingsQuery = queryOptions({
  queryKey: ['me', 'git'],
  queryFn: () => unwrap(api.GET('/me/git')),
  retry: false,
});

/** Git repositories and worktrees found in a running agent's home. */
export const agentGitReposQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'git', 'repos'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/git/repos', {
          params: { path: { agentId } },
        }),
      ),
    refetchInterval: 15_000,
    retry: false,
  });

/** Status and branches of one repository (path relative to home). */
export const agentGitStatusQuery = (agentId: string, path: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'git', 'status', path],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/git/status', {
          params: { path: { agentId }, query: { path } },
        }),
      ),
    retry: false,
  });

export type BuiltinBaseImage = components['schemas']['BuiltinBaseImage'];
export type CustomImage = components['schemas']['CustomImage'];
export type CustomImageDetail = components['schemas']['CustomImageDetail'];
export type ImageBuild = components['schemas']['ImageBuild'];
export type ImageBuildDetail = components['schemas']['ImageBuildDetail'];
export type ImageInput = components['schemas']['ImageInput'];
export type ImageList = components['schemas']['ImageList'];

/** Built-in base image and organization custom images. */
export const imagesQuery = queryOptions({
  queryKey: ['images'],
  queryFn: () => unwrap(api.GET('/images')),
  refetchInterval: (q) =>
    q.state.data?.images.some((i) => i.building) ? 3000 : false,
  retry: false,
});

export const imageQuery = (imageId: string) =>
  queryOptions({
    queryKey: ['images', imageId],
    queryFn: () =>
      unwrap(api.GET('/images/{imageId}', { params: { path: { imageId } } })),
    refetchInterval: (q) => (q.state.data?.building ? 2000 : false),
    retry: false,
  });

export const imageBuildQuery = (imageId: string, buildId: string) =>
  queryOptions({
    queryKey: ['images', imageId, 'builds', buildId],
    queryFn: () =>
      unwrap(
        api.GET('/images/{imageId}/builds/{buildId}', {
          params: { path: { imageId, buildId } },
        }),
      ),
    refetchInterval: (q) =>
      q.state.data?.status === 'queued' || q.state.data?.status === 'building'
        ? 1500
        : false,
    retry: false,
  });

export type Project = components['schemas']['Project'];
export type ProjectInput = components['schemas']['ProjectInput'];
export type ProjectSourceInput = components['schemas']['ProjectSourceInput'];
export type ProjectStatus = components['schemas']['ProjectStatus'];
export type ProjectThread = components['schemas']['ProjectThread'];
export type ProjectSourceResult = components['schemas']['ProjectSourceResult'];

export const projectsQuery = queryOptions({
  queryKey: ['projects'],
  queryFn: () => unwrap(api.GET('/projects')),
  retry: false,
});

export const projectQuery = (projectId: string) =>
  queryOptions({
    queryKey: ['projects', projectId],
    queryFn: () =>
      unwrap(
        api.GET('/projects/{projectId}', { params: { path: { projectId } } }),
      ),
    retry: false,
  });

/** Threads and what they changed; polled while the page is open. */
export const projectStatusQuery = (projectId: string, includeSettled = false) =>
  queryOptions({
    queryKey: ['projects', projectId, 'status', includeSettled],
    queryFn: () =>
      unwrap(
        api.GET('/projects/{projectId}/status', {
          params: { path: { projectId }, query: { includeSettled } },
        }),
      ),
    refetchInterval: RUNNING_POLL_MS,
    retry: false,
  });
export type GitDiff = components['schemas']['GitDiff'];
export type GitDiffFile = components['schemas']['GitDiffFile'];
export type GitCommit = components['schemas']['GitCommit'];
export type GitDiffMode = GitDiff['mode'];

/** A structured diff of the repository a directory (relative to home) is in. */
export const gitDiffQuery = (
  agentId: string,
  path: string,
  mode: GitDiffMode,
  ref?: string,
) =>
  queryOptions({
    queryKey: ['agents', agentId, 'git', 'diff', path, mode, ref ?? ''],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/git/diff', {
          params: {
            path: { agentId },
            query: {
              ...(path && { path }),
              mode,
              ...(ref && { ref }),
            },
          },
        }),
      ),
    // The working tree changes while the agent works.
    refetchInterval: mode === 'commit' ? false : RUNNING_POLL_MS,
    retry: false,
  });

/** The latest commits of a repository's branch. */
export const gitCommitsQuery = (agentId: string, path: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'git', 'commits', path],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/git/commits', {
          params: {
            path: { agentId },
            query: { ...(path && { path }), limit: 100 },
          },
        }),
      ),
    retry: false,
  });

export type TextFile = components['schemas']['TextFile'];

/** A workspace file as text (path relative to the home). */
export const fileTextQuery = (agentId: string, path: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'files', 'read', path],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/files/read', {
          params: { path: { agentId }, query: { path } },
        }),
      ),
    retry: false,
  });

export type ProjectScript = components['schemas']['ProjectScript'];
export type ProjectScripts = components['schemas']['ProjectScripts'];
export type ProjectScriptRun = components['schemas']['ProjectScriptRun'];

/** The scripts of agenthold.json (or t3.json) in a directory. */
export const projectScriptsQuery = (agentId: string, path: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'scripts', path],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/scripts', {
          params: { path: { agentId }, query: { ...(path && { path }) } },
        }),
      ),
    refetchInterval: RUNNING_POLL_MS,
    retry: false,
  });

export type OrgProviderLogin = components['schemas']['OrgProviderLogin'];
export type OrgProviderLoginInput =
  components['schemas']['OrgProviderLoginInput'];

/** Provider logins the organization shares with every user. */
export const orgProvidersQuery = queryOptions({
  queryKey: ['org', 'providers'],
  queryFn: () => unwrap(api.GET('/org/providers')),
  retry: false,
});

export type TeamProviderLogin = components['schemas']['TeamProviderLogin'];
export type TeamProviderLoginInput =
  components['schemas']['TeamProviderLoginInput'];

/** API credentials configured for a team (API key or gateway only). */
export const teamProvidersQuery = (teamId: string) =>
  queryOptions({
    queryKey: ['teams', teamId, 'providers'],
    queryFn: () =>
      unwrap(
        api.GET('/teams/{teamId}/providers', {
          params: { path: { teamId } },
        }),
      ),
    retry: false,
  });

/** Live CPU and memory of a running agent's machine, for the thread bar. */
export const AGENT_USAGE_POLL_MS = 5000;
export const agentUsageQuery = (id: string) =>
  queryOptions({
    queryKey: ['agents', id, 'usage'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/usage', {
          params: { path: { agentId: id } },
        }),
      ),
    refetchInterval: AGENT_USAGE_POLL_MS,
    refetchIntervalInBackground: false,
    retry: false,
  });

export type CLITool = components['schemas']['CLITool'];
export type CLIToolInput = components['schemas']['CLIToolInput'];
export type CLIToolConfig = components['schemas']['CLIToolConfig'];
export type CLIToolsList = components['schemas']['CLIToolsList'];
export type CLILayerStatus = components['schemas']['CLILayerStatus'];
export type CLIPreset = components['schemas']['CLIPreset'];
export type CLIFieldSpec = components['schemas']['CLIFieldSpec'];
export type UserCLIStatus = components['schemas']['UserCLIStatus'];
export type CLIOAuthStart = components['schemas']['CLIOAuthStart'];
export type CLIOAuthDevicePoll = components['schemas']['CLIOAuthDevicePoll'];
export type CLILoginFlow = components['schemas']['CLILoginFlow'];

export const cliPresetsQuery = queryOptions({
  queryKey: ['cli-presets'],
  queryFn: () => unwrap(api.GET('/cli-presets')),
  staleTime: Infinity,
  retry: false,
});

export const cliToolsQuery = queryOptions({
  queryKey: ['cli-tools'],
  queryFn: () => unwrap(api.GET('/cli-tools')),
  refetchInterval: (q) => (q.state.data?.layer.building ? 2000 : false),
  retry: false,
});

export const cliLayerBuildQuery = (buildId: string) =>
  queryOptions({
    queryKey: ['cli-tools', 'layer', 'builds', buildId],
    queryFn: () =>
      unwrap(
        api.GET('/cli-tools/layer/builds/{buildId}', {
          params: { path: { buildId } },
        }),
      ),
    refetchInterval: (q) => {
      const s = q.state.data?.status;
      return s === 'queued' || s === 'building' ? 1500 : false;
    },
    retry: false,
  });

export const myCLIsQuery = queryOptions({
  queryKey: ['me', 'clis'],
  queryFn: () => unwrap(api.GET('/me/clis')),
  retry: false,
});

export type Memory = components['schemas']['Memory'];
export type MemoryInput = components['schemas']['MemoryInput'];
export type MemoryPatch = components['schemas']['MemoryPatch'];
export type MemoryImportMode = components['schemas']['MemoryImportMode'];
export type MemoryImportInput = components['schemas']['MemoryImportInput'];
export type MemoryImportResult = components['schemas']['MemoryImportResult'];

export const projectMemoriesQuery = (projectId: string) =>
  queryOptions({
    queryKey: ['projects', projectId, 'memories'],
    queryFn: () =>
      unwrap(
        api.GET('/projects/{projectId}/memories', {
          params: { path: { projectId } },
        }),
      ),
    retry: false,
  });

export const agentMemoriesQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'memories'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/memories', {
          params: { path: { agentId } },
        }),
      ),
    retry: false,
  });

export type HarnessVersionState = components['schemas']['HarnessVersionState'];

/** The built-in harnesses' versions and update settings. Admins only. */
export const harnessVersionsQuery = queryOptions({
  queryKey: ['harness-versions'],
  queryFn: () => unwrap(api.GET('/admin/harness-versions')),
  retry: false,
});

export type SkillFile = components['schemas']['SkillFile'];
export type CLIToolSkillConfig = components['schemas']['CLIToolSkillConfig'];
export type Skill = components['schemas']['Skill'];
export type ToolProvidedSkill = components['schemas']['ToolProvidedSkill'];
export type SkillsList = components['schemas']['SkillsList'];
export type AgentSkillsList = components['schemas']['AgentSkillsList'];
export type SkillInput = components['schemas']['SkillInput'];
export type SkillCatalogEntry = components['schemas']['SkillCatalogEntry'];
export type SkillCatalogPage = components['schemas']['SkillCatalogPage'];
export type RemoteSkill = components['schemas']['RemoteSkill'];
export type SkillInspectResult = components['schemas']['SkillInspectResult'];
export type SkillInstallInput = components['schemas']['SkillInstallInput'];

export const skillsQuery = queryOptions({
  queryKey: ['skills'],
  queryFn: () => unwrap(api.GET('/skills')),
  retry: false,
});

export const agentSkillsQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'skills'],
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/skills', {
          params: { path: { agentId } },
        }),
      ),
    retry: false,
  });

export const skillCatalogQuery = (params: {
  q?: string;
  tab?: 'all-time' | 'trending' | 'hot';
  page?: number;
  limit?: number;
}) =>
  queryOptions({
    queryKey: [
      'skills',
      'catalog',
      params.q ?? '',
      params.tab ?? 'all-time',
      params.page ?? 0,
      params.limit ?? 30,
    ],
    queryFn: () =>
      unwrap(
        api.GET('/skills/catalog', {
          params: {
            query: {
              ...(params.q ? { q: params.q } : {}),
              ...(params.tab ? { tab: params.tab } : {}),
              ...(params.page != null ? { page: params.page } : {}),
              ...(params.limit != null ? { limit: params.limit } : {}),
            },
          },
        }),
      ),
    staleTime: 60_000,
    retry: false,
  });
