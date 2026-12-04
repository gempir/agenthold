/**
 * A backend for working on the UI without a server, VM or login: it serves the
 * fixtures over the real API paths and answers prompts with an echo. Nothing
 * is saved. `bun run dev:mock` starts it together with the UI.
 */
import type { ServerWebSocket } from 'bun';
import * as fx from './fixtures';
import { workConversation } from './workThread';

type Socket = ServerWebSocket<{ sessionId: string }>;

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
      sessionId === 's1'
        ? fx.conversation
        : sessionId === 's-retry'
          ? fx.retryConversation
          : sessionId === 's-work'
            ? workConversation
            : s
              ? fx.conversation.slice(0, 6)
              : [];
    // Spread the events over the time they say they took, ending now.
    const total = events.reduce((n, e) => n + (e.secs ?? 2), 0);
    let at = Date.now() - total * 1000;
    for (const e of events) {
      at += (e.secs ?? 2) * 1000;
      append(sessionId, e, at);
    }
  }
  return log;
}

function append(sessionId: string, e: fx.Event, atMs = Date.now()) {
  const log = logOf(sessionId);
  const rest = { ...e };
  delete rest.secs;
  const at = new Date(atMs).toISOString();
  const ev = { ...rest, seq: log.length + 1, at, createdAt: at };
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

/** The searchable text of an event, and whether it is a tool call's. */
function eventText(e: fx.Event): [string, boolean] {
  const d = e.data as Record<string, unknown>;
  if (e.type === 'prompt') return [String(d.text ?? ''), false];
  const content = d.content as { text?: string } | undefined;
  if (d.sessionUpdate === 'tool_call') {
    const input = (d.rawInput ?? {}) as Record<string, unknown>;
    const extra = ['file_path', 'command', 'path']
      .map((k) => input[k])
      .filter((v) => typeof v === 'string');
    return [[d.title, ...extra].join(' '), true];
  }
  return [content?.text ?? '', false];
}

/** Like the server: title and branch first, then the first matching event per thread. */
function searchSessions(q: string) {
  const needle = q.toLowerCase();
  const out: unknown[] = [];
  for (const s of fx.sessions) {
    const meta = [s.title, s.git?.branch, s.project?.branch]
      .join(' ')
      .toLowerCase();
    if (meta.includes(needle)) {
      out.push({ session: s, matchField: 'title', snippet: s.title });
      continue;
    }
    for (const e of logOf(s.id)) {
      const [text, tool] = eventText(e);
      const at = text.toLowerCase().indexOf(needle);
      if (at < 0) continue;
      const start = Math.max(0, at - 50);
      out.push({
        session: s,
        matchField: tool ? 'tool' : 'message',
        snippet: (start ? '…' : '') + text.slice(start, start + 160),
        matchSeq: e.seq,
      });
      break;
    }
  }
  return out.slice(0, 30);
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
      if (sub === 'exposures')
        return json(id === 'a1' ? fx.exposures : { exposures: [] });
      if (id === 'a1' && path.endsWith('/git/diff')) return json(fx.gitDiff());
      if (id === 'a1' && sub === 'scripts') return json(fx.scripts);
    }
    if (path === '/sessions/search')
      return json(searchSessions(url.searchParams.get('q') ?? ''));
    if (kind === 'projects' && !sub) {
      const project = fx.projects.find((p) => p.id === id);
      if (project) return json(project);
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
  const [, kind, id, action] = path.split('/');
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
    case 'settle':
      s.settledAt = at;
      break;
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
