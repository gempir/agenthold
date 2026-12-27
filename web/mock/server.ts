/**
 * A backend for working on the UI without a server, VM or login: it serves the
 * fixtures over the real API paths and answers prompts with an echo. Nothing
 * is saved. `bun run dev:mock` starts it together with the UI.
 */
import type { ServerWebSocket } from 'bun';
import type { components } from '../src/api/schema';
import * as fx from './fixtures';

type S = components['schemas'];
type SessionSocketData = {
  kind: 'session';
  sessionId: string;
  after: number;
  tail: number;
  batch: boolean;
  slim: boolean;
};

type CLILoginSocketData = {
  kind: 'cli-login';
  toolId: string;
  step: number;
  tokenBuf: string;
};

type AgentTerminalSocketData = {
  kind: 'agent-terminal';
  agentId: string;
};

type SocketData =
  SessionSocketData | CLILoginSocketData | AgentTerminalSocketData;
type Socket = ServerWebSocket<SocketData>;

const sockets = new Map<string, Set<Socket>>();
const logs = new Map<
  string,
  (fx.Event & { seq: number; at: string; createdAt: string })[]
>();

function logOf(sessionId: string) {
  let log = logs.get(sessionId);
  if (!log) {
    log = [];
    logs.set(sessionId, log);
    const s = fx.sessions.find((x) => x.id === sessionId);
    const events =
      sessionId === 's1c'
        ? fx.claudeSubagentConversation
        : sessionId === 's1'
          ? fx.conversation
          : sessionId === 's2'
            ? fx.longConversation
            : sessionId === 's-retry'
              ? fx.retryConversation
              : sessionId === 's-slim'
                ? fx.slimConversation
                : s
                  ? fx.conversation.slice(0, 6)
                  : [];
    for (const e of events) append(sessionId, e);
  }
  return log;
}

/** Like session.SlimEvents on the server, for the shapes the fixtures use. */
function slimEvent<T extends fx.Event>(ev: T): T & { truncated?: string[] } {
  const data = { ...(ev.data as Record<string, unknown>) };
  const truncated: string[] = [];
  const clip = (v: unknown): unknown =>
    typeof v === 'string'
      ? v.slice(0, 256)
      : Array.isArray(v)
        ? v.map(clip)
        : v && typeof v === 'object'
          ? Object.fromEntries(Object.entries(v).map(([k, x]) => [k, clip(x)]))
          : v;
  const long = (v: unknown) => (JSON.stringify(v)?.length ?? 0) > 1024;
  if (ev.type === 'prompt' && long(data.images)) {
    data.images = (data.images as { mimeType: string }[]).map((im) => ({
      mimeType: im.mimeType,
    }));
    truncated.push('images');
  }
  if (String(data.sessionUpdate).startsWith('tool_call'))
    for (const f of ['content', 'rawOutput'])
      if (long(data[f])) {
        data[f] = clip(data[f]);
        truncated.push(f);
      }
  return truncated.length ? { ...ev, data, truncated } : ev;
}

function historyPageOf(
  sessionId: string,
  before: number,
  limit: number,
  slim: boolean,
) {
  const log = logOf(sessionId);
  const running = !!fx.sessions.find((s) => s.id === sessionId)?.running;
  const filtered = before > 0 ? log.filter((e) => e.seq < before) : log;
  const clamped = Math.min(Math.max(limit || 80, 1), 500);
  const start = Math.max(0, filtered.length - clamped);
  const slice = filtered.slice(start).map((e) => (slim ? slimEvent(e) : e));
  return {
    events: slice,
    oldestSeq: slice[0]?.seq ?? 0,
    lastSeq: slice[slice.length - 1]?.seq ?? 0,
    hasMore: start > 0,
    running,
  };
}

function append(sessionId: string, e: fx.Event) {
  const log = logOf(sessionId);
  const at = new Date().toISOString();
  const ev = { ...e, seq: log.length + 1, at, createdAt: at };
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
  '/harnesses': () => fx.harnesses,
  '/sandbox/limits': () => fx.sandboxLimits,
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
  /\/(queue|review-comments|schedules|webhooks|audit|providers|harnesses|shared-threads|repos|tokens|search|commits)$/;

async function handle(req: Request): Promise<Response> {
  const url = new URL(req.url);
  const path = url.pathname.replace(/^\/api\/v1/, '');
  if (req.method === 'GET') {
    if (path === '/agents' && url.searchParams.has('template'))
      return json(fx.templates);
    const tp = /^\/teams\/([^/]+)\/providers$/.exec(path);
    if (tp) {
      return json(
        fx.teamProviders[tp[1]] ?? [
          { provider: 'claude-code', configured: false, enabled: false },
          { provider: 'codex', configured: false, enabled: false },
          { provider: 'antigravity', configured: false, enabled: false },
          { provider: 'opencode', configured: false, enabled: false },
        ],
      );
    }
    if (path in fixed) return json(fixed[path]());
    const [, kind, id, sub] = path.split('/');
    if (kind === 'agents') {
      const machine = [...fx.agents, ...fx.templates].find((x) => x.id === id);
      if (machine && !sub) return json(machine);
      if (sub === 'sessions')
        return json(fx.sessions.filter((s) => s.agentId === id));
      if (sub === 'webhooks' && id === 'a3')
        return json([
          {
            id: 'hook-review',
            agentId: id,
            sessionId: fx.sessions.find((s) => s.agentId === id)?.id,
            name: 'Review incoming issues',
            enabled: true,
            signed: true,
            promptTemplate: 'Read this issue. {{payload}}',
            steps: ['Summarize {{steps.1.output}}'],
          },
        ]);
      if (sub === 'schedules' && id === 'a1')
        return json([
          {
            id: 'daily',
            agentId: id,
            sessionId: fx.sessions[0]?.id,
            name: 'Morning review',
            cron: '0 9 * * 1-5',
            timezone: 'UTC',
            enabled: true,
            nextRunAt: new Date(Date.now() + 3600000).toISOString(),
            prompt: 'Collect open issues.',
            steps: [
              'Rank by impact. {{steps.1.output}}',
              'Write a short briefing. {{steps.2.output}}',
            ],
          },
        ]);
      if (sub === 'models') {
        const own = fx.agents.find((a) => a.id === id)?.harness ?? '';
        return json(fx.catalog(url.searchParams.get('harness') ?? own));
      }
      if (sub === 'usage') return json({ usage: fx.usage() });
      if (sub === 'services') return json({ services: [] });
      if (sub === 'storage') return json(fx.storage(id));
      if (sub === 'exposures') return json({ exposures: [] });
      if (sub === 'memories')
        return json(
          fx.memories.filter((m) => m.scope === 'agent' && m.agentId === id),
        );
      if (sub === 'skills')
        return json({
          skills: fx.agentSkills.filter((s) => s.agentId === id),
          globalSkills: fx.skills.filter((s) => s.enabled),
          toolSkills: fx.toolProvidedSkills,
        });
    }
    if (kind === 'sessions' && sub === 'history') {
      const before = Number(url.searchParams.get('before') ?? 0) || 0;
      const limit = Number(url.searchParams.get('limit') ?? 80) || 80;
      const slim = url.searchParams.get('slim') === 'true';
      return json(historyPageOf(id, before, limit, slim));
    }
    if (kind === 'sessions' && sub === 'events') {
      const [, , , , seq, , index] = path.split('/');
      const ev = logOf(id).find((e) => e.seq === Number(seq));
      if (!ev) return json({ error: 'not found' }, 404);
      const text = JSON.stringify(ev.data);
      if (text.includes(fx.STALLS)) await new Promise(() => {});
      if (text.includes(fx.NEVER_LOADS))
        return json({ error: 'The server is restarting.' }, 503);
      if (index === undefined) return json(ev);
      const { images } = ev.data as {
        images: { mimeType: string; data: string }[];
      };
      const im = images[Number(index)];
      return new Response(Buffer.from(im.data, 'base64'), {
        headers: { 'Content-Type': im.mimeType },
      });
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
    if (path === '/skills') {
      return json({ skills: fx.skills, toolSkills: fx.toolProvidedSkills });
    }
    if (path === '/skills/catalog') {
      const q = (url.searchParams.get('q') ?? '').trim().toLowerCase();
      const tab = url.searchParams.get('tab') ?? 'all-time';
      const filtered = q
        ? fx.skillCatalog.filter(
            (s) =>
              s.name.toLowerCase().includes(q) ||
              s.source.toLowerCase().includes(q),
          )
        : fx.skillCatalog;
      return json({
        tab: q ? 'search' : tab,
        ...(q ? { query: q } : {}),
        page: Number(url.searchParams.get('page') ?? 0) || 0,
        total: filtered.length,
        hasMore: false,
        skills: filtered,
      });
    }
    if (kind === 'skills' && id && !sub) {
      const sk = fx.skills.find((s) => s.id === id);
      if (!sk) return json({ error: 'not found' }, 404);
      return json(sk);
    }
    if (path.endsWith('/shares')) return json({ owner: fx.user, shares: [] });
    if (EMPTY.test(path)) return json([]);
    return json({ error: `not mocked: ${path}` }, 404);
  }

  const body = (await req.json().catch(() => ({}))) as Record<string, unknown>;
  const clearCacheMatch = /^\/nodes\/([^/]+)\/cache$/.exec(path);
  if (req.method === 'DELETE' && clearCacheMatch) {
    const node = fx.nodes.find((n) => n.id === clearCacheMatch[1]);
    if (!node) return json({ error: 'not found' }, 404);
    if (!node.online)
      return json({ error: `node ${node.name} is offline` }, 503);
    const cache = node.cache ?? {
      enabled: true,
      budgetBytes: 20 * 1024 ** 3,
      usedBytes: 0,
      entryCount: 0,
      hits: 0,
      misses: 0,
    };
    const eco = url.searchParams.get('ecosystem');
    let freedBytes = 0;
    let removedEntries = 0;
    if (eco && cache.byEcosystem?.[eco]) {
      freedBytes = cache.byEcosystem[eco].usedBytes;
      removedEntries = cache.byEcosystem[eco].entryCount;
      delete cache.byEcosystem[eco];
      cache.usedBytes = Math.max(0, cache.usedBytes - freedBytes);
      cache.entryCount = Math.max(0, cache.entryCount - removedEntries);
    } else if (!eco) {
      freedBytes = cache.usedBytes;
      removedEntries = cache.entryCount;
      cache.usedBytes = 0;
      cache.entryCount = 0;
      cache.hits = 0;
      cache.misses = 0;
      delete cache.byEcosystem;
    }
    node.cache = cache;
    return json({ freedBytes, removedEntries, cache });
  }
  const refreshMatch = path.match(/^\/agents\/([^/]+)\/models\/refresh$/);
  if (req.method === 'POST' && refreshMatch) {
    const own = fx.agents.find((a) => a.id === refreshMatch[1])?.harness ?? '';
    return json(fx.catalog(url.searchParams.get('harness') ?? own));
  }
  if (path.endsWith('/sign-in'))
    return json({
      flowId: 'af_mock',
      status: 'waiting_for_code',
      authorizationUrl:
        'https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=mock',
    });
  if (/^\/me\/clis\/[^/]+\/cli-login\/start$/.test(path))
    return json(fx.failedCLILogin);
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

  if (path === '/skills' && req.method === 'POST') {
    const nowIso = new Date().toISOString();
    const slug = String(body.slug ?? 'custom-skill');
    const created: (typeof fx.skills)[number] = {
      id: `skl_${Date.now()}`,
      slug,
      name: String(body.name ?? slug),
      description: String(body.description ?? ''),
      content: String(body.content ?? ''),
      files: Array.isArray(body.files)
        ? (body.files as (typeof fx.skills)[number]['files'])
        : [],
      sourceType: 'manual',
      enabled: body.enabled !== false,
      createdBy: fx.user.id,
      createdAt: nowIso,
      updatedAt: nowIso,
    };
    fx.skills.unshift(created);
    return json(created, 201);
  }
  if (path === '/skills/inspect' && req.method === 'POST') {
    const source = String(body.source ?? 'vercel-labs/agent-skills');
    return json({
      source,
      sourceType: 'github',
      repo: source.replace(/^https?:\/\/github\.com\//, ''),
      ref: 'HEAD',
      commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
      sourceUrl: `https://github.com/${source.replace(/^https?:\/\/github\.com\//, '')}`,
      skills: [
        {
          slug: 'find-skills',
          skillId: 'find-skills',
          name: 'find-skills',
          description: 'Helps users discover and install agent skills.',
          path: 'skills/find-skills',
          content:
            '---\nname: find-skills\ndescription: Helps users discover and install agent skills.\n---\n\n# Find Skills\n',
          files: [],
          sourceType: 'github',
          sourceRepo: source.replace(/^https?:\/\/github\.com\//, ''),
          sourceRef: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
          sourceUrl: `https://github.com/${source.replace(/^https?:\/\/github\.com\//, '')}/tree/main/skills/find-skills`,
        },
      ],
    });
  }
  if (path === '/skills/install' && req.method === 'POST') {
    const nowIso = new Date().toISOString();
    const source = String(body.source ?? 'vercel-labs/skills');
    const skillId = String(body.skillId ?? 'find-skills');
    const created: (typeof fx.skills)[number] = {
      id: `skl_${Date.now()}`,
      slug: skillId,
      name: skillId,
      description: `Installed from ${source}`,
      content: `---\nname: ${skillId}\ndescription: Installed from ${source}\n---\n\n# ${skillId}\n`,
      files: [],
      sourceType: 'skills_sh',
      sourceRepo: source,
      sourceRef: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
      sourcePath: `skills/${skillId}`,
      sourceSkillId: skillId,
      sourceUrl: `https://github.com/${source}`,
      enabled: true,
      createdBy: fx.user.id,
      createdAt: nowIso,
      updatedAt: nowIso,
    };
    const idx = fx.skills.findIndex((s) => s.slug === created.slug);
    if (idx >= 0) fx.skills[idx] = created;
    else fx.skills.unshift(created);
    return json(created, 201);
  }
  const skillRefresh = /^\/skills\/([^/]+)\/refresh$/.exec(path);
  if (skillRefresh && req.method === 'POST') {
    const sk = fx.skills.find((s) => s.id === skillRefresh[1]);
    if (!sk) return json({ error: 'not found' }, 404);
    sk.updatedAt = new Date().toISOString();
    return json(sk);
  }
  const skillItem = /^\/skills\/([^/]+)$/.exec(path);
  if (skillItem) {
    const idx = fx.skills.findIndex((s) => s.id === skillItem[1]);
    if (idx < 0) return json({ error: 'not found' }, 404);
    if (req.method === 'PUT') {
      const cur = fx.skills[idx];
      fx.skills[idx] = {
        ...cur,
        slug: String(body.slug ?? cur.slug),
        name: String(body.name ?? cur.name),
        description: String(body.description ?? cur.description),
        content: String(body.content ?? cur.content),
        enabled: typeof body.enabled === 'boolean' ? body.enabled : cur.enabled,
        updatedAt: new Date().toISOString(),
      };
      return json(fx.skills[idx]);
    }
    if (req.method === 'DELETE') {
      fx.skills.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }
  const agentSkillInstall = /^\/agents\/([^/]+)\/skills\/install$/.exec(path);
  if (agentSkillInstall && req.method === 'POST') {
    const agentId = agentSkillInstall[1];
    const nowIso = new Date().toISOString();
    const source = String(body.source ?? 'vercel-labs/skills');
    const skillId = String(body.skillId ?? 'find-skills');
    const created: (typeof fx.agentSkills)[number] = {
      id: `askl_${Date.now()}`,
      agentId,
      slug: skillId,
      name: skillId,
      description: `Installed from ${source}`,
      content: `---\nname: ${skillId}\ndescription: Installed from ${source}\n---\n\n# ${skillId}\n`,
      files: [],
      sourceType: 'skills_sh',
      sourceRepo: source,
      sourceRef: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
      sourcePath: `skills/${skillId}`,
      sourceSkillId: skillId,
      sourceUrl: `https://github.com/${source}`,
      enabled: true,
      createdBy: fx.user.id,
      createdAt: nowIso,
      updatedAt: nowIso,
    };
    const idx = fx.agentSkills.findIndex(
      (s) => s.agentId === agentId && s.slug === created.slug,
    );
    if (idx >= 0) fx.agentSkills[idx] = created;
    else fx.agentSkills.unshift(created);
    return json(created, 201);
  }
  const agentSkillCreate = /^\/agents\/([^/]+)\/skills$/.exec(path);
  if (agentSkillCreate && req.method === 'POST') {
    const agentId = agentSkillCreate[1];
    const nowIso = new Date().toISOString();
    const slug = String(body.slug ?? 'custom-skill');
    const created: (typeof fx.agentSkills)[number] = {
      id: `askl_${Date.now()}`,
      agentId,
      slug,
      name: String(body.name ?? slug),
      description: String(body.description ?? ''),
      content: String(body.content ?? ''),
      files: Array.isArray(body.files)
        ? (body.files as (typeof fx.agentSkills)[number]['files'])
        : [],
      sourceType: 'manual',
      enabled: body.enabled !== false,
      createdBy: fx.user.id,
      createdAt: nowIso,
      updatedAt: nowIso,
    };
    fx.agentSkills.unshift(created);
    return json(created, 201);
  }
  const agentSkillRefresh =
    /^\/agents\/([^/]+)\/skills\/([^/]+)\/refresh$/.exec(path);
  if (agentSkillRefresh && req.method === 'POST') {
    const sk = fx.agentSkills.find(
      (s) =>
        s.agentId === agentSkillRefresh[1] && s.id === agentSkillRefresh[2],
    );
    if (!sk) return json({ error: 'not found' }, 404);
    sk.updatedAt = new Date().toISOString();
    return json(sk);
  }
  const agentSkillItem = /^\/agents\/([^/]+)\/skills\/([^/]+)$/.exec(path);
  if (agentSkillItem) {
    const idx = fx.agentSkills.findIndex(
      (s) => s.agentId === agentSkillItem[1] && s.id === agentSkillItem[2],
    );
    if (idx < 0) return json({ error: 'not found' }, 404);
    if (req.method === 'PUT') {
      const cur = fx.agentSkills[idx];
      fx.agentSkills[idx] = {
        ...cur,
        slug: String(body.slug ?? cur.slug),
        name: String(body.name ?? cur.name),
        description: String(body.description ?? cur.description),
        content: String(body.content ?? cur.content),
        enabled: typeof body.enabled === 'boolean' ? body.enabled : cur.enabled,
        updatedAt: new Date().toISOString(),
      };
      return json(fx.agentSkills[idx]);
    }
    if (req.method === 'DELETE') {
      fx.agentSkills.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }
  if (kind === 'agents' && action === 'storage') return json({ removed: [] });
  const s = kind === 'sessions' && fx.sessions.find((x) => x.id === id);
  if (kind === 'agents' && action === 'sessions') {
    const created: (typeof fx.sessions)[number] = {
      ...fx.sessions[0],
      id: `n${Date.now()}`,
      agentId: id,
      title: String(body.text ?? body.title ?? '').slice(0, 200),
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
  const enc = new TextEncoder();
  return Bun.serve<SocketData>({
    port,
    hostname: '127.0.0.1',
    fetch(req, server) {
      const url = new URL(req.url);
      const agentTerm = /\/agents\/([^/]+)\/terminal$/.exec(url.pathname);
      if (
        agentTerm &&
        server.upgrade(req, {
          data: { kind: 'agent-terminal', agentId: agentTerm[1] },
        })
      )
        return undefined;
      const cliTerm = /\/me\/clis\/([^/]+)\/cli-login\/terminal$/.exec(
        url.pathname,
      );
      if (
        cliTerm &&
        server.upgrade(req, {
          data: {
            kind: 'cli-login',
            toolId: cliTerm[1],
            step: 0,
            tokenBuf: '',
          },
        })
      )
        return undefined;
      const m = /\/sessions\/([^/]+)\/stream$/.exec(url.pathname);
      if (
        m &&
        server.upgrade(req, {
          data: {
            kind: 'session',
            sessionId: m[1],
            after: Number(url.searchParams.get('after') ?? 0) || 0,
            tail: Number(url.searchParams.get('tail') ?? 0) || 0,
            batch:
              url.searchParams.get('batch') === '1' ||
              url.searchParams.get('batch') === 'true',
            slim: url.searchParams.get('slim') === '1',
          },
        })
      )
        return undefined;
      return handle(req);
    },
    websocket: {
      open(ws) {
        if (ws.data.kind === 'agent-terminal') {
          const { agentId } = ws.data;
          const ag = fx.agents.find((a) => a.id === agentId);
          const host = ag?.name ?? agentId;
          ws.send(
            enc.encode(
              `\x1b[32magent@${host}\x1b[39m:\x1b[34m~/repo\x1b[39m$ git status -sb\r\n` +
                '## main...origin/main\r\n' +
                ' \x1b[32mM\x1b[39m web/src/components/TerminalTab.tsx\r\n' +
                `\x1b[32magent@${host}\x1b[39m:\x1b[34m~/repo\x1b[39m$ `,
            ),
          );
          return;
        }
        if (ws.data.kind === 'cli-login') {
          const authUrl =
            'https://auth.atlassian.com/oauth/activate?user_code=403B-48D6';
          ws.send(
            enc.encode(
              '\r\n  TWG Login (OAuth)\r\n  ─────────────────\r\n\r\n' +
                `  Visit: \x1b[38;5;74m${authUrl}\x1b[39m\r\n` +
                '  Code:  403B-48D6\r\n\r\n' +
                '  \x1b[36m◆\x1b[39m  Open in browser?\r\n' +
                '  \x1b[36m│\x1b[39m  \x1b[32m●\x1b[39m Y / ○ n\r\n',
            ),
          );
          ws.send(JSON.stringify({ type: 'url', url: authUrl }));
          return;
        }
        const { sessionId, after, tail, batch, slim } = ws.data;
        const running = !!fx.sessions.find((s) => s.id === sessionId)?.running;
        ws.send(JSON.stringify({ type: 'status', running }));
        if (after === 0 && tail > 0) {
          const page = historyPageOf(sessionId, 0, tail, slim);
          ws.send(
            JSON.stringify({
              type: 'backlog',
              events: page.events,
              oldestSeq: page.oldestSeq,
              lastSeq: page.lastSeq,
              hasMore: page.hasMore,
            }),
          );
        } else {
          const backlog = logOf(sessionId)
            .filter((e) => e.seq > after)
            .map((e) => (slim ? slimEvent(e) : e));
          if (batch) {
            ws.send(
              JSON.stringify({
                type: 'backlog',
                events: backlog,
                lastSeq: backlog[backlog.length - 1]?.seq ?? after,
              }),
            );
          } else {
            for (const e of backlog) ws.send(JSON.stringify(e));
          }
        }
        const set = sockets.get(sessionId) ?? new Set();
        sockets.set(sessionId, set.add(ws));
      },
      message(ws, raw) {
        if (ws.data.kind === 'agent-terminal') {
          if (typeof raw !== 'string') {
            ws.send(raw);
          }
          return;
        }
        if (ws.data.kind !== 'cli-login') return;
        if (typeof raw === 'string') {
          try {
            const msg = JSON.parse(raw) as { type?: string; url?: string };
            if (msg.type === 'callback' && msg.url) {
              ws.send(
                JSON.stringify({
                  type: 'callback_result',
                  ok: true,
                  message: 'Callback delivered to the sign-in process.',
                }),
              );
            }
          } catch {
            // ignore
          }
          return;
        }
        const text = new TextDecoder().decode(
          raw instanceof Uint8Array ? raw : new Uint8Array(raw),
        );
        if (ws.data.step === 0) {
          ws.data.step = 1;
          const bbUrl =
            'https://id.atlassian.com/manage-profile/security/api-tokens?appId=bitbucket';
          ws.send(
            enc.encode(
              `\r\n  \x1b[32m✓\x1b[39m OAuth login verified.\r\n\r\n` +
                '  🔑 Bitbucket Token Setup\r\n  ────────────────────────\r\n' +
                `  Visit: \x1b[38;5;74m${bbUrl}\x1b[39m\r\n\r\n` +
                '  \x1b[36m◆\x1b[39m  Read Bitbucket token from clipboard?\r\n' +
                '  \x1b[36m│\x1b[39m  \x1b[32m●\x1b[39m Y / ○ n\r\n',
            ),
          );
          ws.send(JSON.stringify({ type: 'url', url: bbUrl }));
          return;
        }
        if (ws.data.step === 1) {
          ws.data.step = 2;
          ws.send(enc.encode('\r\n  Paste Bitbucket token (Enter = skip): '));
          return;
        }
        if (ws.data.step === 2) {
          for (const ch of text) {
            if (ch === '\r' || ch === '\n') {
              ws.data.step = 3;
              ws.send(
                enc.encode(
                  '\r\n\r\n  \x1b[32m✓\x1b[39m Bitbucket token saved.\r\n',
                ),
              );
              ws.send(
                JSON.stringify({
                  type: 'completed',
                  label: 'Signed in (2 files)',
                  message: 'Signed in (2 files).',
                }),
              );
              ws.close();
              return;
            }
            ws.data.tokenBuf += ch;
            ws.send(enc.encode('*'));
          }
        }
      },
      close(ws) {
        if (ws.data.kind === 'session') {
          sockets.get(ws.data.sessionId)?.delete(ws);
        }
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
  m = /^\/teams\/([^/]+)\/providers\/([^/]+)$/.exec(path);
  if (m) {
    const [, teamId, provider] = m;
    const list =
      fx.teamProviders[teamId] ??
      (fx.teamProviders[teamId] = [
        { provider: 'claude-code', configured: false, enabled: false },
        { provider: 'codex', configured: false, enabled: false },
        { provider: 'antigravity', configured: false, enabled: false },
        { provider: 'opencode', configured: false, enabled: false },
      ]);
    const i = list.findIndex((p) => p.provider === provider);
    if (i < 0) return json({ error: 'not found' }, 404);
    if (method === 'DELETE') {
      list[i] = { provider, configured: false, enabled: false };
      return new Response(null, { status: 204 });
    }
    list[i] = {
      provider,
      configured: true,
      kind: (body.kind as S['TeamProviderLogin']['kind']) ?? 'api_key',
      label: String(body.label ?? 'Team key'),
      enabled: body.enabled !== false,
      updatedAt: new Date().toISOString(),
    };
    return json(list[i]);
  }
  return undefined;
}
