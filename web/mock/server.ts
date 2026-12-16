/**
 * A backend for working on the UI without a server, VM or login: it serves the
 * fixtures over the real API paths and answers prompts with an echo. Nothing
 * is saved. `bun run dev:mock` starts it together with the UI.
 */
import type { ServerWebSocket } from 'bun';
import type { components } from '../src/api/schema';
import * as fx from './fixtures';

type S = components['schemas'];

type Socket = ServerWebSocket<{ sessionId: string }>;

const sockets = new Map<string, Set<Socket>>();
const logs = new Map<
  string,
  (fx.Event & { seq: number; createdAt: string })[]
>();

function logOf(sessionId: string) {
  let log = logs.get(sessionId);
  if (!log) {
    log = [];
    logs.set(sessionId, log);
    const s = fx.sessions.find((x) => x.id === sessionId);
    const events =
      sessionId === 's1'
        ? fx.conversation
        : sessionId === 's-retry'
          ? fx.retryConversation
          : s
            ? fx.conversation.slice(0, 6)
            : [];
    for (const e of events) append(sessionId, e);
  }
  return log;
}

function append(sessionId: string, e: fx.Event) {
  const log = logOf(sessionId);
  const ev = { ...e, seq: log.length + 1, createdAt: new Date().toISOString() };
  log.push(ev);
  send(sessionId, ev);
}

const send = (sessionId: string, m: unknown) =>
  sockets.get(sessionId)?.forEach((ws) => ws.send(JSON.stringify(m)));

function setRunning(sessionId: string, running: boolean) {
  const s = fx.sessions.find((x) => x.id === sessionId);
  if (s) Object.assign(s, { running, updatedAt: new Date().toISOString() });
  send(sessionId, { type: 'status', running });
}

/** A turn: the prompt, then a reply streamed word by word. */
async function runTurn(sessionId: string, text: string) {
  append(sessionId, fx.prompt(text));
  setRunning(sessionId, true);
  for (const word of `You said: ${text}`.split(/(?<=\s)/)) {
    await Bun.sleep(60);
    append(sessionId, fx.say(word));
  }
  append(sessionId, fx.turnEnd);
  setRunning(sessionId, false);
}

const fixed: Record<string, () => unknown> = {
  '/version': () => ({ version: 'v0.0.0-mock', commit: 'mock' }),
  '/me': () => fx.me,
  '/me/settings': () => ({}),
  '/me/provider-logins': () => fx.providerLogins,
  '/me/clis': () => fx.myCLIs,
  '/cli-presets': () => fx.cliPresets,
  '/cli-tools': () => fx.cliToolsList,
  '/agents': () => fx.agents,
  '/apps': () => fx.apps,
  '/harnesses': () => fx.harnesses,
  '/projects': () => fx.projects,
  '/nodes': () => fx.nodes,
  '/images': () => fx.images,
  '/admin/harness-versions': () => fx.harnessVersions,
  '/admin/overview': fx.overview,
  '/admin/logs': () => ({
    entries: [
      {
        seq: 1,
        at: '2026-01-01T10:00:00Z',
        level: 'info',
        type: 'server',
        message: 'listening addr=:8080',
      },
      {
        seq: 2,
        at: '2026-01-01T10:00:02Z',
        level: 'warn',
        type: 'egress',
        message: 'denied host=example.com',
      },
      {
        seq: 3,
        at: '2026-01-01T10:00:03Z',
        level: 'error',
        type: 'audit',
        message: 'write audit failed err="disk full"',
      },
    ],
    types: { server: 12, egress: 5, audit: 1 },
  }),
  '/admin/users': () => fx.adminUsers,
  '/admin/roles': () => ({
    roles: fx.roles,
    permissions: fx.permissionCatalog,
  }),
  '/admin/teams': () => fx.teams,
  '/teams': () => fx.me.teams,
  '/auth/providers': () => [
    { id: 'local', type: 'local', name: 'Local' },
    { id: 'github', type: 'github', name: 'GitHub' },
  ],
};

const json = (body: unknown, status = 200) => Response.json(body, { status });

/** Lists whose fixtures are simply empty. */
const EMPTY =
  /\/(queue|guest-requests|review-comments|guest-links|schedules|webhooks|audit|providers|harnesses|shared-threads|repos|tokens|workflows|workflow-runs|search|commits)$/;

async function handle(req: Request): Promise<Response> {
  const url = new URL(req.url);
  const path = url.pathname.replace(/^\/api\/v1/, '');
  if (req.method === 'GET') {
    if (path === '/agents' && url.searchParams.has('template')) return json([]);
    if (path in fixed) return json(fixed[path]());
    const [, kind, id, sub] = path.split('/');
    if (kind === 'agents' || kind === 'apps') {
      const list = kind === 'agents' ? fx.agents : fx.apps;
      const machine = list.find((x) => x.id === id);
      if (machine && !sub) return json(machine);
      if (sub === 'sessions')
        return json(fx.sessions.filter((s) => s.agentId === id));
      if (sub === 'models') {
        const own = fx.agents.find((a) => a.id === id)?.harness ?? '';
        return json(fx.catalog(url.searchParams.get('harness') ?? own));
      }
      if (sub === 'usage') return json({ usage: fx.usage() });
      if (sub === 'services') return json({ services: [] });
      if (sub === 'exposures') return json({ exposures: [] });
      if (sub === 'memories')
        return json(
          fx.memories.filter((m) => m.scope === 'agent' && m.agentId === id),
        );
    }
    if (kind === 'projects') {
      const project = fx.projects.find((p) => p.id === id);
      if (project && !sub) return json(project);
      if (project && sub === 'memories')
        return json(
          fx.memories.filter(
            (m) => m.scope === 'project' && m.projectId === id,
          ),
        );
      if (project && sub === 'status')
        return json({ threads: [], overlaps: [] });
    }
    if (path.endsWith('/shares')) return json({ owner: fx.user, shares: [] });
    if (EMPTY.test(path)) return json([]);
    return json({ error: `not mocked: ${path}` }, 404);
  }

  const body = (await req.json().catch(() => ({}))) as Record<string, unknown>;
  if (path.endsWith('/sign-in'))
    return json({
      flowId: 'af_mock',
      status: 'waiting_for_code',
      authorizationUrl:
        'https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=mock',
    });
  if (path === '/admin/harness-versions/check') return json(fx.harnessVersions);
  const rbac = handleRbac(req.method, path, body);
  if (rbac) return rbac;
  const hv =
    /^\/admin\/harness-versions\/([^/]+)(?:\/(update|use-image))?$/.exec(path);
  const h = hv && fx.harnessVersions.find((x) => x.harnessId === hv[1]);
  if (h) {
    if (hv[2] === 'update' && h.latestVersion)
      Object.assign(h, { version: h.latestVersion, fromImage: false });
    if (hv[2] === 'use-image')
      Object.assign(h, {
        version: h.imageVersion,
        fromImage: true,
        autoUpdate: false,
      });
    if (!hv[2] && typeof body.autoUpdate === 'boolean')
      h.autoUpdate = body.autoUpdate;
    h.updateAvailable = !!h.latestVersion && h.latestVersion !== h.version;
    return json(h);
  }
  const [, kind, id, action, itemId] = path.split('/');
  if ((kind === 'projects' || kind === 'agents') && action === 'memories') {
    const scope = kind === 'projects' ? 'project' : 'agent';
    const nowIso = new Date().toISOString();
    if (req.method === 'POST' && itemId === 'import' && kind === 'agents') {
      const srcId = String(body.sourceAgentId ?? '');
      const ids = Array.isArray(body.memoryIds)
        ? (body.memoryIds as string[])
        : [];
      const mode = String(body.mode ?? 'skip');
      const src = fx.memories.filter(
        (m) =>
          m.scope === 'agent' &&
          m.agentId === srcId &&
          (ids.length === 0 || ids.includes(m.id)),
      );
      let imported = 0;
      let updated = 0;
      let skipped = 0;
      const out: typeof fx.memories = [];
      for (const m of src) {
        const cur = fx.memories.find(
          (x) =>
            x.scope === 'agent' &&
            x.agentId === id &&
            x.title.toLowerCase() === m.title.toLowerCase(),
        );
        if (cur && mode === 'skip') {
          skipped++;
          continue;
        }
        if (cur && mode === 'overwrite') {
          cur.content = m.content;
          cur.tags = [...m.tags];
          cur.pinned = m.pinned;
          cur.updatedAt = nowIso;
          updated++;
          out.push(cur);
          continue;
        }
        const copy: (typeof fx.memories)[number] = {
          ...m,
          id: `mem_${Date.now()}_${imported}`,
          agentId: id,
          createdAt: nowIso,
          updatedAt: nowIso,
        };
        fx.memories.unshift(copy);
        imported++;
        out.push(copy);
      }
      return json({ imported, updated, skipped, memories: out });
    }
    if (req.method === 'POST' && !itemId) {
      const created: (typeof fx.memories)[number] = {
        id: `mem_${Date.now()}`,
        scope,
        ...(scope === 'project' ? { projectId: id } : { agentId: id }),
        title: String(body.title ?? ''),
        content: String(body.content ?? ''),
        tags: Array.isArray(body.tags) ? (body.tags as string[]) : [],
        pinned: Boolean(body.pinned),
        shared: scope === 'project' ? body.shared !== false : false,
        createdBy: fx.user.id,
        createdByName: fx.user.name,
        createdAt: nowIso,
        updatedAt: nowIso,
      };
      fx.memories.unshift(created);
      return json(created, 201);
    }
    if (req.method === 'PATCH' && itemId) {
      const mem = fx.memories.find((m) => m.id === itemId);
      if (!mem) return json({ error: 'not found' }, 404);
      if (typeof body.title === 'string') mem.title = body.title;
      if (typeof body.content === 'string') mem.content = body.content;
      if (Array.isArray(body.tags)) mem.tags = body.tags as string[];
      if (typeof body.pinned === 'boolean') mem.pinned = body.pinned;
      if (typeof body.shared === 'boolean' && scope === 'project')
        mem.shared = body.shared;
      mem.updatedAt = nowIso;
      return json(mem);
    }
    if (req.method === 'DELETE' && itemId) {
      const i = fx.memories.findIndex((m) => m.id === itemId);
      if (i >= 0) fx.memories.splice(i, 1);
      return new Response(null, { status: 204 });
    }
  }
  const s = kind === 'sessions' && fx.sessions.find((x) => x.id === id);
  if (kind === 'agents' && action === 'sessions') {
    const created: (typeof fx.sessions)[number] = {
      ...fx.sessions[0],
      id: `n${Date.now()}`,
      agentId: id,
      title: String(body.text ?? body.title ?? '').slice(0, 60),
      project: undefined,
      running: false,
    };
    fx.sessions.unshift(created);
    logs.set(created.id, []);
    return json(created, 201);
  }
  if (!s) return json({});
  const at = new Date().toISOString();
  switch (action) {
    case 'prompt':
      void runTurn(s.id, String(body.text ?? ''));
      break;
    case 'cancel':
      append(s.id, { type: 'turn_end', data: { stopReason: 'cancelled' } });
      setRunning(s.id, false);
      break;
    case 'settle': {
      // Subthreads and side chats settle with their parent, as on the server.
      const settle = (id: string) => {
        for (const c of fx.sessions) {
          if (
            c.origin?.sessionId !== id ||
            (c.parentKind !== 'subthread' && c.parentKind !== 'side_chat')
          )
            continue;
          c.settledAt ??= at;
          settle(c.id);
        }
      };
      s.settledAt = at;
      settle(s.id);
      break;
    }
    case 'unsettle':
      delete s.settledAt;
      break;
    case 'pin':
      s.pinnedAt = at;
      break;
    case 'unpin':
      delete s.pinnedAt;
      break;
    case 'snooze':
      s.snoozed = true;
      break;
    case 'unsnooze':
      s.snoozed = false;
      break;
    case undefined:
      if (typeof body.title === 'string') s.title = body.title;
      break;
  }
  return json(s);
}

export function serveMock(port: number) {
  return Bun.serve<{ sessionId: string }>({
    port,
    hostname: '127.0.0.1',
    fetch(req, server) {
      const m = /\/sessions\/([^/]+)\/stream$/.exec(new URL(req.url).pathname);
      if (m && server.upgrade(req, { data: { sessionId: m[1] } }))
        return undefined;
      return handle(req);
    },
    websocket: {
      open(ws) {
        const { sessionId } = ws.data;
        for (const e of logOf(sessionId)) ws.send(JSON.stringify(e));
        const running = fx.sessions.find((s) => s.id === sessionId)?.running;
        ws.send(JSON.stringify({ type: 'status', running: !!running }));
        const set = sockets.get(sessionId) ?? new Set();
        sockets.set(sessionId, set.add(ws));
      },
      message() {},
      close(ws) {
        sockets.get(ws.data.sessionId)?.delete(ws);
      },
    },
  });
}

/** Users, roles and teams: enough to click through the admin page. */
function handleRbac(
  method: string,
  path: string,
  body: Record<string, unknown>,
): Response | undefined {
  const strs = (v: unknown) => (Array.isArray(v) ? (v as string[]) : []);
  let m = /^\/admin\/users\/([^/]+)\/roles$/.exec(path);
  if (m && method === 'PUT') {
    const u = fx.adminUsers.find((x) => x.user.id === m?.[1]);
    if (!u) return json({ error: 'not found' }, 404);
    u.manualRoles = strs(body.roles);
    u.disabled = Boolean(body.disabled);
    u.roles = [...new Set([...u.configRoles, ...u.manualRoles])].sort();
    u.active = !u.disabled && u.roles.length > 0;
    return json(u);
  }
  if (path === '/admin/roles' && method === 'POST') {
    const role = {
      name: String(body.name ?? ''),
      description: String(body.description ?? ''),
      builtin: false,
      permissions: strs(body.permissions) as S['Permission'][],
      users: 0,
    };
    fx.roles.push(role);
    return json(role, 201);
  }
  m = /^\/admin\/roles\/([^/]+)$/.exec(path);
  if (m) {
    const i = fx.roles.findIndex((r) => r.name === m?.[1]);
    if (i < 0) return json({ error: 'not found' }, 404);
    if (method === 'DELETE') {
      fx.roles.splice(i, 1);
      return new Response(null, { status: 204 });
    }
    if (typeof body.description === 'string')
      fx.roles[i].description = body.description;
    if (fx.roles[i].name !== 'admin')
      fx.roles[i].permissions = strs(body.permissions) as S['Permission'][];
    return json(fx.roles[i]);
  }
  if (path === '/admin/teams' && method === 'POST') {
    const team: S['Team'] = {
      id: `team_${Date.now()}`,
      name: String(body.name ?? ''),
      description: String(body.description ?? ''),
      roles: (body.roles as S['TeamRoleGrant'][]) ?? [],
      agents: 0,
      createdAt: new Date().toISOString(),
    };
    fx.teams.push(team);
    return json(team, 201);
  }
  m = /^\/admin\/teams\/([^/]+)$/.exec(path);
  if (m) {
    const i = fx.teams.findIndex((t) => t.id === m?.[1]);
    if (i < 0) return json({ error: 'not found' }, 404);
    if (method === 'DELETE') {
      fx.teams.splice(i, 1);
      return new Response(null, { status: 204 });
    }
    Object.assign(fx.teams[i], {
      name: String(body.name ?? fx.teams[i].name),
      description: String(body.description ?? ''),
      roles: (body.roles as S['TeamRoleGrant'][]) ?? [],
    });
    return json(fx.teams[i]);
  }
  return undefined;
}
