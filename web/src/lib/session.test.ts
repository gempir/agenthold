import { describe, expect, it } from 'bun:test';
import {
  applyEvent,
  applyEvents,
  applyMetaEvents,
  groupItems,
  type ChatItem,
  initialChatState,
  parseStreamMessage,
  sessionStreamUrl,
  type ChatState,
  type SessionEvent,
  type ToolCall,
} from './session';

let n = 0;
const ev = (
  type: SessionEvent['type'],
  data: Record<string, unknown>,
  seq = ++n,
): SessionEvent => ({ seq, at: '2030-01-01T00:00:00Z', type, data });
const upd = (u: Record<string, unknown>, seq?: number) => ev('update', u, seq);
const fold = (evs: SessionEvent[]): ChatState =>
  evs.reduce(applyEvent, initialChatState);
const chunk = (kind: string, text: string) =>
  upd({ sessionUpdate: kind, content: { type: 'text', text } });

it('concatenates consecutive chunks of the same kind', () => {
  n = 0;
  const s = fold([
    chunk('agent_message_chunk', 'Hel'),
    chunk('agent_message_chunk', 'lo'),
    chunk('agent_thought_chunk', 'hmm'),
    chunk('agent_message_chunk', 'again'),
  ]);
  expect(s.items.map((i) => [i.kind, 'text' in i && i.text])).toEqual([
    ['agent', 'Hello'],
    ['thought', 'hmm'],
    ['agent', 'again'],
  ]);
  expect(s.lastSeq).toBe(4);
});

it('keeps prompts separate from user chunks', () => {
  n = 0;
  const s = fold([
    ev('prompt', { text: 'a', user: { id: 'u', name: 'Al' } }),
    ev('prompt', { text: 'b', user: { id: 'u', name: 'Al' } }),
  ]);
  expect(s.items).toHaveLength(2);
});

it('merges tool_call_update into the tool call', () => {
  n = 0;
  const s = fold([
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't1',
      title: 'Edit a.go',
      kind: 'edit',
      status: 'pending',
    }),
    upd({
      sessionUpdate: 'tool_call_update',
      toolCallId: 't1',
      status: 'completed',
      content: [{ type: 'diff', path: 'a.go', oldText: 'x', newText: 'y' }],
    }),
  ]);
  expect(s.items).toHaveLength(1);
  const t = s.items[0] as ToolCall;
  expect(t).toMatchObject({
    title: 'Edit a.go',
    toolKind: 'edit',
    status: 'completed',
  });
  expect(t.content).toHaveLength(1);
});

it('tracks permission resolution', () => {
  n = 0;
  const perm = ev('permission', {
    requestId: 'r1',
    toolCall: { toolCallId: 't1', title: 'Run ls' },
    options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }],
    policy: 'ask',
  });
  const open = fold([perm]);
  expect(open.items[0]).toMatchObject({ kind: 'permission', title: 'Run ls' });
  expect(open.items[0]).not.toHaveProperty('resolved');
  const done = applyEvent(
    open,
    ev('permission_resolved', {
      requestId: 'r1',
      optionId: 'allow',
      by: 'auto',
    }),
  );
  expect(done.items[0]).toMatchObject({
    resolved: { optionId: 'allow', by: 'auto' },
  });
});

it('ignores duplicate or older seq', () => {
  n = 0;
  const a = chunk('agent_message_chunk', 'x');
  const s1 = fold([a]);
  const s2 = applyEvent(s1, a);
  expect(s2).toBe(s1);
  expect(applyEvent(s1, { ...a, seq: 0 })).toBe(s1);
});

it('keeps latest plan per turn and records turn_end/errors', () => {
  n = 0;
  const s = fold([
    upd({
      sessionUpdate: 'plan',
      entries: [{ content: 'a', status: 'pending' }],
    }),
    upd({
      sessionUpdate: 'plan',
      entries: [{ content: 'b', status: 'completed' }],
    }),
    upd({ sessionUpdate: 'available_commands_update' }),
    ev('turn_end', { stopReason: 'cancelled' }),
    ev('error', { message: 'boom' }),
  ]);
  expect(s.items.map((i) => i.kind)).toEqual(['plan', 'turn_end', 'error']);
  expect(s.items[0]).toMatchObject({
    kind: 'plan',
    seq: 1,
    entries: [{ content: 'b', status: 'completed' }],
  });
});

it('parses stream messages', () => {
  expect(parseStreamMessage('{"type":"status","running":true}')).toEqual({
    type: 'status',
    running: true,
  });
  expect(
    parseStreamMessage('{"seq":3,"at":"x","type":"notice","data":{}}'),
  ).toMatchObject({ type: 'event' });
  expect(parseStreamMessage('nope')).toBeNull();
  expect(
    parseStreamMessage(
      '{"type":"presence","viewers":[{"id":"u1","name":"A","avatarUrl":"","role":"admin"},{"name":"bad"}]}',
    ),
  ).toEqual({
    type: 'presence',
    viewers: [{ id: 'u1', name: 'A', avatarUrl: '', role: 'admin' }],
  });
});

describe('groupItems', () => {
  const tool = (seq: number): ChatItem => ({
    kind: 'tool',
    id: `t${seq}`,
    seq,
    title: 'Run',
    toolKind: 'execute',
    status: 'completed',
    content: [],
    locations: [],
  });
  it('folds runs of work and keeps single steps and messages apart', () => {
    const items: ChatItem[] = [
      { kind: 'user', seq: 1, text: 'hi', chunked: false },
      tool(2),
      { kind: 'agent', seq: 3, text: 'one' },
      { kind: 'thought', seq: 4, text: 'hmm' },
      tool(5),
      tool(6),
      { kind: 'agent', seq: 7, text: 'done' },
    ];
    const g = groupItems(items);
    expect(g.map((x) => x.kind)).toEqual([
      'item',
      'item',
      'item',
      'work',
      'item',
    ]);
    expect(g[3]).toMatchObject({ kind: 'work' });
    expect((g[3] as { items: ChatItem[] }).items).toHaveLength(3);
  });

  it('upserts subthread events in place and keeps them outside folded work groups', () => {
    let s = initialChatState;
    s = applyEvent(s, {
      seq: 1,
      at: '2030-01-01T00:00:00Z',
      type: 'subthread',
      data: {
        sessionId: 'ses_sub1',
        agentId: 'ag_1',
        title: 'Codex review',
        harness: 'codex',
        branch: 'feat/auth',
        status: 'running',
      },
    });
    expect(s.items).toHaveLength(1);
    expect(s.items[0]).toMatchObject({
      kind: 'subthread',
      sessionId: 'ses_sub1',
      harness: 'codex',
      status: 'running',
    });
    s = applyEvent(s, {
      seq: 2,
      at: '2030-01-01T00:00:10Z',
      type: 'subthread',
      data: {
        sessionId: 'ses_sub1',
        agentId: 'ag_1',
        title: 'Codex review',
        harness: 'codex',
        status: 'completed',
        summary: 'Fixed 2 edge cases and added tests.',
      },
    });
    expect(s.items).toHaveLength(1);
    expect(s.items[0]).toMatchObject({
      kind: 'subthread',
      status: 'completed',
      branch: 'feat/auth',
      summary: 'Fixed 2 edge cases and added tests.',
    });
    const g = groupItems([tool(1), s.items[0], tool(3)]);
    expect(g.map((x) => x.kind)).toEqual(['item', 'item', 'item']);
  });

  it('handles visual and mcp_app events and keeps them outside folded work groups', () => {
    n = 0;
    const s = fold([
      ev('visual', {
        title: 'Revenue Chart',
        html: '<div>chart</div>',
        height: 360,
      }),
      upd({
        sessionUpdate: 'tool_call',
        toolCallId: 'tc_1',
        title: 'Query Metrics',
        kind: 'fetch',
        status: 'completed',
      }),
      ev('mcp_app', {
        title: 'Metrics Explorer',
        html: '<div>interactive</div>',
        server: 'prometheus',
        toolCallId: 'tc_1',
        actions: [{ name: 'reload', readOnly: true }],
      }),
      ev('mcp_app', {
        title: 'Standalone Widget',
        html: '<p>widget</p>',
      }),
    ]);

    expect(s.items).toHaveLength(3);
    expect(s.items[0]).toMatchObject({
      kind: 'visual',
      title: 'Revenue Chart',
      html: '<div>chart</div>',
      height: 360,
    });
    expect(s.items[1]).toMatchObject({
      kind: 'tool',
      id: 'tc_1',
      mcpApp: {
        title: 'Metrics Explorer',
        server: 'prometheus',
        toolCallId: 'tc_1',
      },
    });
    expect(s.items[2]).toMatchObject({
      kind: 'mcp_app',
      title: 'Standalone Widget',
      html: '<p>widget</p>',
    });

    // Tools with MCP Apps and visual/mcp_app items are never buried inside folded work groups.
    const g = groupItems([
      tool(10),
      s.items[1],
      tool(11),
      s.items[0],
      tool(12),
    ]);
    expect(g.map((x) => x.kind)).toEqual([
      'item',
      'item',
      'item',
      'item',
      'item',
    ]);
  });

  it('detects MCP App UI payloads from tool_call_update _meta.ui, ui_resource, and ui:// resources', () => {
    n = 0;
    const s = fold([
      upd({
        sessionUpdate: 'tool_call',
        toolCallId: 't_meta',
        title: 'Dashboard',
        kind: 'other',
        status: 'completed',
        rawOutput: {
          _meta: {
            ui: {
              title: 'Live Dashboard',
              html: '<section>stats</section>',
              server: 'grafana',
            },
          },
        },
      }),
      upd({
        sessionUpdate: 'tool_call',
        toolCallId: 't_res',
        title: 'Inspect Form',
        kind: 'other',
        status: 'completed',
        rawOutput: {
          ui_resource: {
            uri: 'ui://forms/1',
            html: '<form>hello</form>',
          },
        },
      }),
      upd({
        sessionUpdate: 'tool_call',
        toolCallId: 't_uri',
        title: 'Chart Tool',
        kind: 'other',
        status: 'completed',
        content: [
          {
            type: 'content',
            content: {
              type: 'resource',
              resource: {
                uri: 'ui://charts/cpu',
                mimeType: 'text/html',
                text: '<div>cpu chart</div>',
              },
            },
          },
        ],
      }),
    ]);

    expect((s.items[0] as ToolCall).mcpApp).toMatchObject({
      title: 'Live Dashboard',
      html: '<section>stats</section>',
      server: 'grafana',
    });
    expect((s.items[1] as ToolCall).mcpApp).toMatchObject({
      title: 'Inspect Form',
      html: '<form>hello</form>',
      resourceUri: 'ui://forms/1',
    });
    expect((s.items[2] as ToolCall).mcpApp).toMatchObject({
      title: 'Chart Tool',
      html: '<div>cpu chart</div>',
      resourceUri: 'ui://charts/cpu',
    });
  });
});

// Secret and account connect requests were removed; older histories may still
// hold their events, which are skipped.
it('ignores removed secret and account connect request events', () => {
  n = 0;
  const legacy = (type: string, data: Record<string, unknown>) =>
    ({ ...ev('notice', data), type }) as unknown as SessionEvent;
  const s = fold([
    legacy('secret_request', { requestId: 'a', name: 'A', hosts: [] }),
    legacy('secret_request_resolved', { requestId: 'a', status: 'declined' }),
    legacy('account_connect_request', { requestId: 'b', toolId: 't' }),
  ]);
  expect(s.items).toEqual([]);
  expect(s.lastSeq).toBe(3);
});

it('records the commands the harness advertises', () => {
  n = 0;
  const s = fold([
    upd({
      sessionUpdate: 'available_commands_update',
      harness: 'claude-code',
      availableCommands: [
        { name: 'compact', description: 'Compact', input: { hint: 'focus' } },
        { name: '', description: 'nameless' },
        { name: 'context', description: 'Show context' },
      ],
    }),
  ]);
  expect(s.commands).toEqual({
    harness: 'claude-code',
    list: [
      { name: 'compact', description: 'Compact', hint: 'focus' },
      { name: 'context', description: 'Show context' },
    ],
  });
});

it('folds context compactions into one marker and resets the usage', () => {
  n = 0;
  const s = fold([
    upd({ sessionUpdate: 'usage_update', used: 150_000, size: 200_000 }),
    upd({ sessionUpdate: 'context_compaction', status: 'in_progress' }),
    upd({
      sessionUpdate: 'context_compaction',
      status: 'completed',
      trigger: 'manual',
      preTokens: 150_000,
      postTokens: 9_000,
    }),
    // A completion whose start was not reported still shows.
    upd({
      sessionUpdate: 'context_compaction',
      status: 'completed',
      trigger: 'auto',
    }),
    // One left open when its turn ends did not finish.
    upd({ sessionUpdate: 'context_compaction', status: 'in_progress' }),
    ev('turn_end', { stopReason: 'end_turn' }),
  ]);
  expect(s.usage).toEqual({ used: 9_000, size: 200_000 });
  expect(s.items.filter((i) => i.kind === 'compaction')).toEqual([
    {
      kind: 'compaction',
      seq: 2,
      status: 'completed',
      trigger: 'manual',
      preTokens: 150_000,
      postTokens: 9_000,
    },
    { kind: 'compaction', seq: 4, status: 'completed', trigger: 'auto' },
    { kind: 'compaction', seq: 5, status: 'failed' },
  ]);
});

it('folds retry transitions per attempt, settles open retries on turn_end, and keeps them outside work groups', () => {
  n = 0;
  const s = fold([
    ev('prompt', { text: 'deploy', user: { name: 'Dana' } }),
    upd({
      sessionUpdate: 'agent_thought_chunk',
      content: { text: 'checking' },
    }),
    ev('retry', {
      attempt: 1,
      maxAttempts: 3,
      status: 'waiting',
      reason: 'The server restarted during this turn',
      backoffMs: 2000,
      retryAt: '2030-01-01T00:00:02Z',
    }),
    ev('retry', {
      attempt: 1,
      maxAttempts: 3,
      status: 'retrying',
      reason: 'The server restarted during this turn',
    }),
    ev('retry', {
      attempt: 2,
      maxAttempts: 3,
      status: 'waiting',
      reason: 'Lost the connection',
      backoffMs: 5000,
      retryAt: '2030-01-01T00:00:07Z',
    }),
    ev('retry', {
      attempt: 2,
      maxAttempts: 3,
      status: 'retrying',
    }),
    ev('turn_end', { stopReason: 'end_turn' }),
  ]);
  const retries = s.items.filter((i) => i.kind === 'retry');
  expect(retries).toEqual([
    {
      kind: 'retry',
      seq: 3,
      attempt: 1,
      maxAttempts: 3,
      status: 'failed',
      reason: 'The server restarted during this turn',
      backoffMs: 2000,
      retryAt: undefined,
    },
    {
      kind: 'retry',
      seq: 5,
      attempt: 2,
      maxAttempts: 3,
      status: 'succeeded',
      reason: 'Lost the connection',
      backoffMs: 5000,
      retryAt: undefined,
    },
  ]);
  const groups = groupItems(s.items);
  expect(groups.some((g) => g.kind === 'item' && g.item.kind === 'retry')).toBe(
    true,
  );
});

it('marks an in-flight retrying card succeeded once real harness work arrives, but leaves waiting and metadata alone', () => {
  n = 0;
  const waiting = fold([
    ev('prompt', { text: 'check ci', user: { name: 'Dana' } }),
    ev('retry', {
      attempt: 1,
      maxAttempts: 3,
      status: 'waiting',
      reason: 'The server restarted during this turn',
      backoffMs: 2000,
    }),
    upd({ sessionUpdate: 'usage_update', used: 100, size: 200_000 }),
  ]);
  expect(waiting.items.find((i) => i.kind === 'retry')).toMatchObject({
    status: 'waiting',
  });

  const retryingMeta = fold([
    ev('prompt', { text: 'check ci', user: { name: 'Dana' } }),
    ev('retry', {
      attempt: 1,
      maxAttempts: 3,
      status: 'retrying',
      reason: 'The server restarted during this turn',
    }),
    upd({ sessionUpdate: 'usage_update', used: 100, size: 200_000 }),
  ]);
  expect(retryingMeta.items.find((i) => i.kind === 'retry')).toMatchObject({
    status: 'retrying',
  });

  const recovered = fold([
    ev('prompt', { text: 'check ci', user: { name: 'Dana' } }),
    ev('retry', {
      attempt: 1,
      maxAttempts: 3,
      status: 'retrying',
      reason: 'The server restarted during this turn',
    }),
    upd({
      sessionUpdate: 'agent_message_chunk',
      content: { text: 'Picking up where I left off.' },
    }),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't1',
      title: 'Bash',
      kind: 'execute',
      status: 'in_progress',
    }),
  ]);
  expect(recovered.items.find((i) => i.kind === 'retry')).toMatchObject({
    attempt: 1,
    status: 'succeeded',
  });
});

it('folds pause events and settles open pauses on resume, work, or turn_end', () => {
  n = 0;
  const paused = fold([
    ev('prompt', { text: 'go', user: { id: 'u1', name: 'Alice' } }),
    ev('pause', {
      status: 'paused',
      reason: 'host CPU at 95%',
      pausedAt: '2030-01-01T00:00:01Z',
    }),
    ev('pause', {
      status: 'paused',
      reason: 'host memory at 92% (320 MiB free)',
      pausedAt: '2030-01-01T00:00:01Z',
    }),
  ]);
  const items = paused.items.filter((i) => i.kind === 'pause');
  expect(items).toHaveLength(1);
  expect(items[0]).toMatchObject({
    kind: 'pause',
    status: 'paused',
    reason: 'host memory at 92% (320 MiB free)',
  });

  const resumed = applyEvent(paused, ev('pause', { status: 'resumed' }));
  expect(resumed.items.find((i) => i.kind === 'pause')).toMatchObject({
    status: 'resumed',
  });

  const cancelled = applyEvent(
    paused,
    ev('turn_end', { stopReason: 'cancelled' }),
  );
  expect(cancelled.items.find((i) => i.kind === 'pause')).toMatchObject({
    status: 'cancelled',
  });
});

it('applyEvents matches single-event folding identically', () => {
  n = 0;
  const evs: SessionEvent[] = [
    upd({
      sessionUpdate: 'available_commands_update',
      harness: 'claude-code',
      availableCommands: [{ name: 'compact', description: 'Compact' }],
    }),
    ev('prompt', { text: 'go', user: { id: 'u1', name: 'Alice' } }),
    chunk('agent_thought_chunk', 'step 1 '),
    chunk('agent_thought_chunk', 'step 2'),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't1',
      title: 'Run tests',
      kind: 'execute',
      status: 'in_progress',
    }),
    upd({
      sessionUpdate: 'tool_call_update',
      toolCallId: 't1',
      status: 'completed',
      rawOutput: 'ok',
    }),
    chunk('agent_message_chunk', 'Done '),
    chunk('agent_message_chunk', 'now!'),
    upd({ sessionUpdate: 'usage_update', used: 1200, size: 10000 }),
    ev('turn_end', { stopReason: 'end_turn' }),
  ];
  expect(applyEvents(initialChatState, evs)).toEqual(
    evs.reduce(applyEvent, initialChatState),
  );
});

it('applyMetaEvents fills missing commands without changing lastSeq or items', () => {
  n = 0;
  const base = applyEvents(initialChatState, [
    ev('prompt', { text: 'later turn' }, 50),
  ]);
  const meta = [
    upd(
      {
        sessionUpdate: 'available_commands_update',
        harness: 'claude-code',
        availableCommands: [{ name: 'compact', description: 'Compact' }],
      },
      1,
    ),
  ];
  const merged = applyMetaEvents(base, meta);
  expect(merged.lastSeq).toBe(50);
  expect(merged.items).toEqual(base.items);
  expect(merged.commands?.list).toEqual([
    { name: 'compact', description: 'Compact' },
  ]);
});

it('parses backlog frames and builds batched/tail stream URLs', () => {
  expect(
    parseStreamMessage(
      JSON.stringify({
        type: 'backlog',
        events: [{ seq: 10, at: 'x', type: 'notice', data: { message: 'hi' } }],
        oldestSeq: 10,
        lastSeq: 10,
        hasMore: true,
      }),
    ),
  ).toEqual({
    type: 'backlog',
    events: [{ seq: 10, at: 'x', type: 'notice', data: { message: 'hi' } }],
    oldestSeq: 10,
    lastSeq: 10,
    hasMore: true,
  });

  const loc = { protocol: 'https:', host: 'example.com' };
  expect(sessionStreamUrl(loc, 's1', 0, { batch: true, tail: 80 })).toBe(
    'wss://example.com/api/v1/sessions/s1/stream?batch=1&tail=80&after=0',
  );
  // Resuming from a cached cursor drops tail and only requests incremental catch-up.
  expect(sessionStreamUrl(loc, 's1', 42, { batch: true, tail: 80 })).toBe(
    'wss://example.com/api/v1/sessions/s1/stream?batch=1&after=42',
  );
});

it('tracks when the current turn started from event times', () => {
  const at = (type: SessionEvent['type'], t: string, data = {}) => ({
    ...ev(type, data),
    at: t,
  });
  n = 0;
  let s = fold([
    at('prompt', '2030-01-01T00:00:00Z', { text: 'hi' }),
    at('update', '2030-01-01T00:00:05Z', { sessionUpdate: 'x' }),
  ]);
  expect(s.turnStartedAt).toBe('2030-01-01T00:00:00Z');
  s = applyEvent(s, at('turn_end', '2030-01-01T00:01:00Z'));
  expect(s.turnStartedAt).toBeNull();
  s = applyEvent(s, at('notice', '2030-01-01T00:02:00Z', { message: 'm' }));
  expect(s.turnStartedAt).toBeNull();
  s = applyEvent(s, at('prompt', '2030-01-01T00:04:00Z', { text: 'more' }));
  expect(s.turnStartedAt).toBe('2030-01-01T00:04:00Z');
});

it('takes the turn start from the meta prompt of a page starting mid-turn', () => {
  n = 0;
  const prompt = {
    ...ev('prompt', { text: 'long task' }, 1),
    at: '2030-01-01T00:00:00Z',
  };
  const midTurn = fold([chunk('agent_message_chunk', 'still going')]);
  expect(midTurn.turnStartedAt).toBeNull();
  const seeded = applyMetaEvents(midTurn, [prompt]);
  expect(seeded.turnStartedAt).toBe('2030-01-01T00:00:00Z');
  // The prompt stays meta: it is not rendered as a message.
  expect(seeded.items.some((i) => i.kind === 'user')).toBe(false);
  // Once the page holds the turn's end, a stale meta prompt is ignored.
  const ended = applyEvent(midTurn, ev('turn_end', { stopReason: 'end_turn' }));
  expect(applyMetaEvents(ended, [prompt]).turnStartedAt).toBeNull();
});

it('anchors each plan at the end of its turn and creates a new plan for later turns', () => {
  n = 0;
  const s = fold([
    ev('prompt', { text: 'Implement feature A' }),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't1',
      title: 'Read file',
      kind: 'read',
      status: 'completed',
    }),
    upd({
      sessionUpdate: 'plan',
      entries: [
        { content: 'Read code', status: 'completed' },
        { content: 'Edit code', status: 'in_progress' },
      ],
    }),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't2',
      title: 'Edit file',
      kind: 'edit',
      status: 'completed',
    }),
    chunk('agent_message_chunk', 'Done '),
    upd({
      sessionUpdate: 'plan',
      entries: [
        { content: 'Read code', status: 'completed' },
        { content: 'Edit code', status: 'completed' },
      ],
    }),
    chunk('agent_message_chunk', 'with A.'),
    ev('turn_end', { stopReason: 'end_turn' }),
    // Follow-up turn without a plan: first plan must stay in turn 1.
    ev('prompt', { text: 'Explain how it works' }),
    chunk('agent_message_chunk', 'It works like this.'),
    ev('turn_end', { stopReason: 'end_turn' }),
    // Third turn with an update_steps tool call: gets its own plan element.
    ev('prompt', { text: 'Now build feature B' }),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't3',
      title: 'Run update_steps',
      kind: 'other',
      status: 'completed',
      rawInput: {
        steps: [{ title: 'Build B', status: 'in_progress' }],
      },
    }),
    chunk('agent_message_chunk', 'Built B.'),
    upd({
      sessionUpdate: 'tool_call',
      toolCallId: 't4',
      title: 'Run update_steps',
      kind: 'other',
      status: 'completed',
      rawInput: {
        steps: [{ title: 'Build B', status: 'done' }],
      },
    }),
    ev('turn_end', { stopReason: 'end_turn' }),
  ]);

  const groups = groupItems(s.items);
  // Consecutive tools around the first plan still fold into one work group,
  // consecutive agent chunks around the plan update still merge, and each
  // plan sits right after its turn's last agent output.
  expect(groups.map((g) => (g.kind === 'work' ? 'work' : g.item.kind))).toEqual(
    [
      'user',
      'work',
      'agent',
      'plan',
      'turn_end',
      'user',
      'agent',
      'turn_end',
      'user',
      'tool',
      'agent',
      'tool',
      'plan',
      'turn_end',
    ],
  );
  const agent1 = groups[2];
  expect(
    agent1.kind === 'item' && agent1.item.kind === 'agent' && agent1.item.text,
  ).toBe('Done with A.');
  const plan1 = groups[3];
  expect(plan1.kind === 'item' && plan1.item).toMatchObject({
    kind: 'plan',
    entries: [
      { content: 'Read code', status: 'completed' },
      { content: 'Edit code', status: 'completed' },
    ],
  });
  const plan2 = groups[12];
  expect(plan2.kind === 'item' && plan2.item).toMatchObject({
    kind: 'plan',
    entries: [{ content: 'Build B', status: 'completed' }],
  });
});

it('places a turn plan before trailing permission/error/pause items and removes it when cleared', () => {
  n = 0;
  const s = fold([
    ev('prompt', { text: 'Run deploy' }),
    upd({
      sessionUpdate: 'plan',
      entries: [{ content: 'Deploy', status: 'in_progress' }],
    }),
    ev('permission', {
      requestId: 'r1',
      toolCall: { toolCallId: 't1', title: 'Run deploy.sh' },
      options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }],
    }),
  ]);
  expect(
    groupItems(s.items).map((g) => (g.kind === 'work' ? 'work' : g.item.kind)),
  ).toEqual(['user', 'plan', 'permission']);

  const cleared = applyEvent(
    s,
    upd({ sessionUpdate: 'plan', entries: [] }, 99),
  );
  expect(cleared.items.some((i) => i.kind === 'plan')).toBe(false);
});
