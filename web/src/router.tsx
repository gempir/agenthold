import { WorkflowsPage } from '@/pages/WorkflowsPage';
import { TokensPage } from '@/pages/TokensPage';
import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query';
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  redirect,
  useNavigate,
  type RouterHistory,
} from '@tanstack/react-router';
import { ApiError } from '@/api/client';
import { AppShell } from '@/components/AppShell';
import { isPanelTab, type PanelTab } from '@/components/agent/AgentPanel';
import { isAgentSection, type AgentSection } from '@/components/agent/sections';
import { RolesAdmin } from '@/components/RolesAdmin';
import { TeamsAdmin } from '@/components/TeamsAdmin';
import { UsersAdmin } from '@/components/UsersAdmin';
import { AccessSettings } from '@/pages/AccessSettings';
import { AccountSettings } from '@/pages/AccountSettings';
import { AdminCLIsPage } from '@/pages/AdminCLIsPage';
import { HarnessVersionsPage } from '@/pages/HarnessVersionsPage';
import { AgentPage } from '@/pages/AgentPage';
import { CLIsPage } from '@/pages/CLIsPage';
import { AgentSettingsPage } from '@/pages/AgentSettingsPage';
import { HomePage } from '@/pages/HomePage';
import { GitSettingsPage } from '@/pages/GitSettingsPage';
import { ImagesPage } from '@/pages/ImagesPage';
import { LoginPage } from '@/pages/LoginPage';
import { NewChatPage } from '@/pages/NewChatPage';
import { NodesPage } from '@/pages/NodesPage';
import { LogsPage } from '@/pages/LogsPage';
import { OverviewPage } from '@/pages/OverviewPage';
import { ProfilePage } from '@/pages/ProfilePage';
import {
  isProjectSection,
  ProjectPage,
  type ProjectSection,
} from '@/pages/ProjectPage';
import { ProjectsPage } from '@/pages/ProjectsPage';
import { ProvidersPage } from '@/pages/ProvidersPage';
import { SkillsPage } from '@/pages/SkillsPage';
import { ThreadsSettingsPage } from '@/pages/ThreadsSettingsPage';
import { AgentsSettingsPage } from '@/pages/AgentsSettingsPage';

const str = (v: unknown) => (v == null || v === '' ? undefined : String(v));

const rootRoute = createRootRoute({ component: Outlet });

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  validateSearch: (
    s: Record<string, unknown>,
  ): { redirect?: string; error?: string } => ({
    ...(str(s.redirect) && { redirect: str(s.redirect) }),
    ...(str(s.error) && { error: str(s.error) }),
  }),
  component: function Login() {
    const { redirect, error } = loginRoute.useSearch();
    return <LoginPage redirect={redirect} error={error} />;
  },
});

const appRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'app',
  component: AppShell,
});

const indexRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/',
  validateSearch: (
    s: Record<string, unknown>,
  ): {
    agent?: string;
    threads?: 'open' | 'working' | 'settled';
    hideSleeping?: boolean;
    hideOffline?: boolean;
  } => ({
    agent: str(s.agent),
    threads:
      s.threads === 'open' || s.threads === 'working' || s.threads === 'settled'
        ? s.threads
        : undefined,
    hideSleeping: s.hideSleeping === true || undefined,
    hideOffline: s.hideOffline === true || undefined,
  }),
  component: HomePage,
});

const workflowsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/workflows',
  validateSearch: (s: Record<string, unknown>): { agent?: string } => ({
    agent: str(s.agent),
  }),
  component: function Workflows() {
    const { agent } = workflowsRoute.useSearch();
    return <WorkflowsPage agentId={agent} />;
  },
});

const newChatRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/new',
  validateSearch: (s: Record<string, unknown>): { agent?: string } => ({
    agent: str(s.agent),
  }),
  component: NewChatPage,
});

const agentRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/a/$agentId',
  validateSearch: (
    s: Record<string, unknown>,
  ): { s?: string; panel?: PanelTab; cwd?: string } => ({
    ...(str(s.s) && { s: str(s.s) }),
    ...(isPanelTab(s.panel) && { panel: s.panel }),
    ...(str(s.cwd) && { cwd: str(s.cwd) }),
  }),
  component: function Agent() {
    const { agentId } = agentRoute.useParams();
    const { s, panel, cwd } = agentRoute.useSearch();
    const navigate = useNavigate();
    return (
      <AgentPage
        key={agentId}
        agentId={agentId}
        sessionId={s}
        panel={panel}
        cwd={cwd}
        onPanel={(p) =>
          void navigate({
            to: '/a/$agentId',
            params: { agentId },
            search: { s, panel: p, cwd },
            replace: true,
          })
        }
      />
    );
  },
});

const agentSettingsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/a/$agentId/settings',
  validateSearch: (s: Record<string, unknown>): { tab?: AgentSection } => ({
    ...(isAgentSection(s.tab) && { tab: s.tab }),
  }),
  beforeLoad: ({ location, params }) => {
    if (new URLSearchParams(location.searchStr).get('tab') === 'triggers') {
      throw redirect({
        to: '/workflows',
        search: { agent: params.agentId },
        replace: true,
      });
    }
  },
  component: function AgentSettings() {
    const { agentId } = agentSettingsRoute.useParams();
    const { tab } = agentSettingsRoute.useSearch();
    return <AgentSettingsPage key={agentId} agentId={agentId} tab={tab} />;
  },
});

// The overview moved into the settings; old links still land there.
const overviewRedirectRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/overview',
  beforeLoad: () => {
    throw redirect({ to: '/settings/overview', replace: true });
  },
});

const parseProjectsSearch = (
  s: Record<string, unknown>,
): { new?: boolean } => ({
  ...((s.new === true || s.new === 'true') && { new: true }),
});

const projectsRedirectRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/projects',
  validateSearch: parseProjectsSearch,
  beforeLoad: ({ search }) => {
    throw redirect({ to: '/settings/projects', search, replace: true });
  },
});

const projectRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/projects/$projectId',
  validateSearch: (s: Record<string, unknown>): { tab?: ProjectSection } => ({
    ...(isProjectSection(s.tab) && { tab: s.tab }),
  }),
  component: function ProjectRoute() {
    const { projectId } = projectRoute.useParams();
    const { tab } = projectRoute.useSearch();
    return <ProjectPage key={projectId} projectId={projectId} tab={tab} />;
  },
});

const pullsRedirectRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/pulls',
  beforeLoad: () => {
    throw redirect({ to: '/', replace: true });
  },
});

// Account settings: /settings/<page>, framed by AccountSettings' nav.
const settingsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: '/settings',
  component: AccountSettings,
});

const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/settings/profile', replace: true });
  },
});

const profileRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/profile',
  component: ProfilePage,
});

const overviewRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/overview',
  component: OverviewPage,
});

const accessRoute = createRoute({
  getParentRoute: () => settingsRoute,
  id: 'access',
  component: AccessSettings,
});

const usersRoute = createRoute({
  getParentRoute: () => accessRoute,
  path: '/users',
  component: UsersAdmin,
});

const rolesRoute = createRoute({
  getParentRoute: () => accessRoute,
  path: '/roles',
  component: RolesAdmin,
});

const teamsRoute = createRoute({
  getParentRoute: () => accessRoute,
  path: '/teams',
  component: TeamsAdmin,
});

const logsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/logs',
  component: LogsPage,
});

const tokensRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/tokens',
  component: TokensPage,
});

const nodesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/nodes',
  component: NodesPage,
});

const imagesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/images',
  component: ImagesPage,
});

const cliToolsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/cli-tools',
  component: AdminCLIsPage,
});

const skillsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/skills',
  component: SkillsPage,
});

const harnessVersionsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/harnesses',
  component: HarnessVersionsPage,
});

const clisRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/clis',
  validateSearch: (
    s: Record<string, unknown>,
  ): { connected?: string; error?: string } => ({
    ...(str(s.connected) && { connected: str(s.connected) }),
    ...(str(s.error) && { error: str(s.error) }),
  }),
  component: function CLIs() {
    const { connected, error } = clisRoute.useSearch();
    return <CLIsPage connectedId={connected} oauthError={error} />;
  },
});

const providersRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/providers',
  component: ProvidersPage,
});

const agentsSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/agents',
  component: AgentsSettingsPage,
});

// The Integrations page was removed; its old URL leads to the git settings.
const integrationsRedirectRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/integrations',
  beforeLoad: () => {
    throw redirect({ to: '/settings/git', replace: true });
  },
});

const threadsSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/threads',
  component: ThreadsSettingsPage,
});

const projectsSettingsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/projects',
  validateSearch: parseProjectsSearch,
  component: () => (
    <ProjectsPage create={projectsSettingsRoute.useSearch().new} />
  ),
});

const gitRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: '/git',
  component: GitSettingsPage,
});

const routeTree = rootRoute.addChildren([
  loginRoute,
  appRoute.addChildren([
    indexRoute,
    workflowsRoute,
    newChatRoute,
    agentRoute,
    agentSettingsRoute,
    projectsRedirectRoute,
    projectRoute,
    pullsRedirectRoute,
    overviewRedirectRoute,
    settingsRoute.addChildren([
      settingsIndexRoute,
      profileRoute,
      overviewRoute,
      accessRoute.addChildren([usersRoute, rolesRoute, teamsRoute]),
      logsRoute,
      threadsSettingsRoute,
      projectsSettingsRoute,
      agentsSettingsRoute,
      integrationsRedirectRoute,
      tokensRoute,
      gitRoute,
      providersRoute,
      clisRoute,
      imagesRoute,
      cliToolsRoute,
      skillsRoute,
      harnessVersionsRoute,
      nodesRoute,
    ]),
  ]),
]);

export function createAppRouter(
  opts: { history?: RouterHistory; initialPath?: string } = {},
) {
  const history =
    opts.history ??
    (opts.initialPath
      ? createMemoryHistory({ initialEntries: [opts.initialPath] })
      : undefined);

  // Any 401 from the API sends the user to the login page and back.
  const onError = (e: unknown) => {
    if (!(e instanceof ApiError) || e.status !== 401) return;
    const loc = router.state.location;
    if (loc.pathname === '/login') return;
    void router.navigate({ to: '/login', search: { redirect: loc.href } });
  };
  const queryClient = new QueryClient({
    queryCache: new QueryCache({ onError }),
    mutationCache: new MutationCache({ onError }),
  });
  const router = createRouter({ routeTree, history, context: {} });
  return { router, queryClient };
}

declare module '@tanstack/react-router' {
  interface Register {
    router: ReturnType<typeof createAppRouter>['router'];
  }
}
