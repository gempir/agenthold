/**
 * Reading a transcript for people: what a tool call did in a few words, what
 * a run of tool calls amounted to, and what a turn produced (files changed,
 * pull requests, commits, test results). Everything here is derived from the
 * chat items alone; what can't be read reliably is left out.
 */
import { diffLines } from 'diff';
import { AGENT_HOME } from '@/lib/files';
import type { ChatItem, ToolCall, ToolKind } from '@/lib/session';

/* ---- Paths ---- */

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** The thread's working directories as absolute paths, longest first. Paths
 * the API gives relative to the agent's home are made absolute. */
export function workRoots(...paths: (string | undefined | null)[]): string[] {
  const out = new Set<string>();
  for (const p of paths) {
    const t = p?.trim().replace(/\/+$/, '');
    if (!t || t === '.' || t === '~') continue;
    const abs = t.startsWith('/')
      ? t
      : t.startsWith('~/')
        ? `${AGENT_HOME}/${t.slice(2)}`
        : `${AGENT_HOME}/${t}`;
    if (abs !== AGENT_HOME) out.add(abs);
  }
  return [...out].sort((a, b) => b.length - a.length);
}

/** A root and how it may be spelled in a command: absolute or via ~. */
function spellings(root: string): string[] {
  return root.startsWith(`${AGENT_HOME}/`)
    ? [root, `~${root.slice(AGENT_HOME.length)}`]
    : [root];
}

const unquote = (s: string) => s.replace(/^(['"])(.*)\1$/, '$2');
const expandHome = (s: string) =>
  s === '~' ? AGENT_HOME : s.startsWith('~/') ? AGENT_HOME + s.slice(1) : s;

/** A path relative to the first root it lies under; else unchanged. */
export function relativePath(path: string, roots: string[]): string {
  const p = expandHome(path);
  for (const r of roots) {
    if (p === r) return '.';
    if (p.startsWith(`${r}/`)) return p.slice(r.length + 1);
  }
  return path;
}

/** Rewrites absolute paths under `bases` in free text to relative ones. */
function relativize(text: string, bases: string[]): string {
  let out = text;
  for (const b of bases)
    for (const sp of spellings(b)) {
      const e = escapeRe(sp);
      out = out
        .replace(new RegExp(`(^|[\\s'"=:(])${e}/`, 'g'), '$1')
        .replace(new RegExp(`(^|[\\s'"=:(])${e}(?=$|[\\s'";|&)])`, 'g'), '$1.');
    }
  return out;
}

/** A shell command as it reads from the thread's working directory: a leading
 * `cd <workdir> && ` is dropped and absolute paths under it become relative. */
export function shortenCommand(command: string, roots: string[]): string {
  let c = command.trim();
  if (roots.length === 0) return c;
  let bases = roots;
  const m = /^cd\s+("[^"]+"|'[^']+'|[^\s;&|]+)\s*(?:&&|;)\s*/.exec(c);
  if (m) {
    const dir = expandHome(unquote(m[1])).replace(/\/+$/, '');
    if (roots.some((r) => dir === r || dir.startsWith(`${r}/`))) {
      c = c.slice(m[0].length);
      bases = [dir];
    }
  }
  return relativize(c, bases);
}

/* ---- One tool call ---- */

export type ActionKind = Exclude<ToolKind, 'think'> | 'write';

function inputObj(tool: ToolCall): Record<string, unknown> {
  const i = tool.rawInput;
  return i && typeof i === 'object' && !Array.isArray(i)
    ? (i as Record<string, unknown>)
    : {};
}

/** The shell command a tool call ran, unabridged. */
export function toolCommand(tool: ToolCall): string {
  const o = inputObj(tool);
  for (const k of ['command', 'cmd']) {
    const v = o[k];
    if (Array.isArray(v)) {
      // codex: ["bash", "-lc", "<script>"]
      const parts = v.map(String);
      if (parts.length === 3 && /sh$/.test(parts[0]) && /^-l?c$/.test(parts[1]))
        return parts[2];
      return parts.join(' ');
    }
    if (typeof v === 'string' && v.trim()) return v;
  }
  return '';
}

/** The file a tool call worked on, if it names one. */
export function toolPath(tool: ToolCall): string {
  const o = inputObj(tool);
  for (const k of ['file_path', 'filePath', 'path', 'notebook_path']) {
    const v = o[k];
    if (typeof v === 'string' && v.trim()) return v.trim();
  }
  const diff = tool.content.find((c) => c.type === 'diff');
  if (diff?.type === 'diff') return diff.path;
  return tool.locations[0]?.path ?? '';
}

const WRITE_TITLE = /^(write|create)\b/i;
const EDIT_TITLE =
  /^(edit|multiedit|multi_edit|apply_patch|str_replace|patch)\b/i;

/** What sort of action a tool call is, for counting and wording. */
export function actionKind(tool: ToolCall): ActionKind | null {
  if (WRITE_TITLE.test(tool.title)) return 'write';
  if (EDIT_TITLE.test(tool.title)) return 'edit';
  switch (tool.toolKind) {
    case 'think':
      return null;
    default:
      return tool.toolKind ?? 'other';
  }
}

const VERBS: Record<ActionKind, [past: string, present: string]> = {
  read: ['Read', 'Reading'],
  edit: ['Edited', 'Editing'],
  write: ['Wrote', 'Writing'],
  delete: ['Deleted', 'Deleting'],
  move: ['Moved', 'Moving'],
  search: ['Searched', 'Searching'],
  execute: ['Ran', 'Running'],
  fetch: ['Fetched', 'Fetching'],
  other: ['Used', 'Using'],
};

export interface ToolAction {
  kind: ActionKind;
  verb: string;
  /** The command, file, pattern or URL, short. */
  target: string;
  /** The full target, for a tooltip. */
  full: string;
}

function shortUrl(u: string): string {
  try {
    const url = new URL(u);
    const path = url.pathname === '/' ? '' : url.pathname;
    return url.host + path;
  } catch {
    return u;
  }
}

/** A tool call as a verb and a short target ("Ran git status", "Edited
 * src/app.ts"), or null when there is nothing better than its title. */
export function toolAction(tool: ToolCall, roots: string[]): ToolAction | null {
  const kind = actionKind(tool);
  if (!kind || kind === 'other') return null;
  const settled = tool.status === 'completed' || tool.status === 'failed';
  const verb = VERBS[kind][settled ? 0 : 1];
  const o = inputObj(tool);
  let full = '';
  let target: string;
  switch (kind) {
    case 'execute': {
      full = toolCommand(tool);
      target = shortenCommand(full, roots).replace(/\s+/g, ' ');
      break;
    }
    case 'search': {
      for (const k of ['pattern', 'query', 'regex', 'glob']) {
        const v = o[k];
        if (typeof v === 'string' && v.trim()) {
          full = v.trim();
          break;
        }
      }
      target = full;
      break;
    }
    case 'fetch': {
      const v = o.url ?? o.query;
      full = typeof v === 'string' ? v : '';
      target = shortUrl(full);
      break;
    }
    default: {
      full = toolPath(tool);
      target = full ? relativePath(full, roots) : '';
    }
  }
  if (!target) return null;
  return { kind, verb, target, full };
}

/* ---- A run of tool calls ---- */

export interface WorkSummary {
  /** "Edited 2 files", "Ran 3 commands", … */
  parts: string[];
  failed: number;
  /** From the first call's start to the last one's end, when known. */
  durationMs?: number;
}

const plural = (n: number, one: string, many = `${one}s`) =>
  `${n} ${n === 1 ? one : many}`;

export function summarizeWork(items: ChatItem[]): WorkSummary {
  const tools = items.filter((i): i is ToolCall => i.kind === 'tool');
  const files: Record<'edit' | 'read' | 'delete' | 'move', Set<string>> = {
    edit: new Set(),
    read: new Set(),
    delete: new Set(),
    move: new Set(),
  };
  const counts = { execute: 0, search: 0, fetch: 0, other: 0 };
  let failed = 0;
  let start = Infinity;
  let end = -Infinity;
  for (const t of tools) {
    if (t.status === 'failed') failed++;
    if (t.startedAt !== undefined) start = Math.min(start, t.startedAt);
    const e = t.endedAt ?? t.startedAt;
    if (e !== undefined) end = Math.max(end, e);
    const kind = actionKind(t) ?? 'other';
    const key = kind === 'write' ? 'edit' : kind;
    if (key in files) files[key as keyof typeof files].add(toolPath(t) || t.id);
    else counts[key as keyof typeof counts]++;
  }
  const parts: string[] = [];
  if (files.edit.size) parts.push(`Edited ${plural(files.edit.size, 'file')}`);
  if (counts.execute) parts.push(`Ran ${plural(counts.execute, 'command')}`);
  if (files.read.size) parts.push(`Read ${plural(files.read.size, 'file')}`);
  if (counts.search)
    parts.push(
      `Searched ${counts.search === 1 ? 'once' : `${counts.search} times`}`,
    );
  if (counts.fetch) parts.push(`Fetched ${plural(counts.fetch, 'page')}`);
  if (files.delete.size)
    parts.push(`Deleted ${plural(files.delete.size, 'file')}`);
  if (files.move.size) parts.push(`Moved ${plural(files.move.size, 'file')}`);
  if (counts.other) parts.push(`Used ${plural(counts.other, 'tool')}`);
  if (tools.length < items.length && parts.length === 0) parts.push('Thought');
  const durationMs =
    Number.isFinite(start) && end - start >= 1000 ? end - start : undefined;
  return { parts, failed, ...(durationMs !== undefined && { durationMs }) };
}

/* ---- Turns ---- */

/** The text a tool call printed. */
export function toolOutputText(tool: ToolCall): string {
  const texts: string[] = [];
  for (const c of tool.content)
    if (c.type === 'content' && c.content?.text) texts.push(c.content.text);
  const raw = tool.rawOutput;
  const collect = (v: unknown) => {
    if (typeof v === 'string') texts.push(v);
    else if (Array.isArray(v)) v.forEach(collect);
    else if (v && typeof v === 'object') {
      const o = v as Record<string, unknown>;
      if (typeof o.text === 'string') texts.push(o.text);
      for (const k of ['stdout', 'stderr', 'output', 'formatted_output'])
        if (typeof o[k] === 'string') texts.push(o[k]);
      if (Array.isArray(o.content)) o.content.forEach(collect);
    }
  };
  collect(raw);
  return texts.join('\n');
}

/* ---- Changed files ---- */

export interface FilePatch {
  oldText: string;
  newText: string;
}

export interface FileChange {
  path: string;
  added: number;
  removed: number;
  patches: FilePatch[];
}

function countLines(p: FilePatch): [number, number] {
  let added = 0;
  let removed = 0;
  for (const part of diffLines(p.oldText, p.newText)) {
    if (part.added) added += part.count ?? 0;
    else if (part.removed) removed += part.count ?? 0;
  }
  return [added, removed];
}

/** Patches from a codex-style `*** Begin Patch` body. */
function parseApplyPatch(text: string): { path: string; patch: FilePatch }[] {
  const out: { path: string; patch: FilePatch }[] = [];
  let cur: { path: string; old: string[]; neu: string[] } | null = null;
  const flush = () => {
    if (cur)
      out.push({
        path: cur.path,
        patch: {
          oldText: cur.old.length ? `${cur.old.join('\n')}\n` : '',
          newText: cur.neu.length ? `${cur.neu.join('\n')}\n` : '',
        },
      });
    cur = null;
  };
  for (const line of text.split('\n')) {
    const head = /^\*\*\* (Add|Update|Delete) File: (.+)$/.exec(line);
    if (head) {
      flush();
      cur = { path: head[2].trim(), old: [], neu: [] };
      continue;
    }
    if (!cur || line.startsWith('***') || line.startsWith('@@')) continue;
    if (line.startsWith('+')) cur.neu.push(line.slice(1));
    else if (line.startsWith('-')) cur.old.push(line.slice(1));
    else {
      const ctx = line.startsWith(' ') ? line.slice(1) : line;
      cur.old.push(ctx);
      cur.neu.push(ctx);
    }
  }
  flush();
  return out;
}

const str = (v: unknown) => (typeof v === 'string' ? v : undefined);

function toolPatches(tool: ToolCall): { path: string; patch: FilePatch }[] {
  const diffs = tool.content.flatMap((c) =>
    c.type === 'diff'
      ? [
          {
            path: c.path,
            patch: { oldText: c.oldText ?? '', newText: c.newText },
          },
        ]
      : [],
  );
  if (diffs.length) return diffs;
  const o = inputObj(tool);
  const path = toolPath(tool);
  const oldS = str(o.old_string) ?? str(o.oldText) ?? str(o.old_str);
  const newS = str(o.new_string) ?? str(o.newText) ?? str(o.new_str);
  if (path && newS !== undefined)
    return [{ path, patch: { oldText: oldS ?? '', newText: newS } }];
  if (path && Array.isArray(o.edits))
    return o.edits.flatMap((e) => {
      if (!e || typeof e !== 'object') return [];
      const r = e as Record<string, unknown>;
      const n = str(r.new_string) ?? str(r.newText);
      return n === undefined
        ? []
        : [{ path, patch: { oldText: str(r.old_string) ?? '', newText: n } }];
    });
  const content = str(o.content);
  if (path && content !== undefined && actionKind(tool) === 'write')
    return [{ path, patch: { oldText: '', newText: content } }];
  const body =
    str(o.patch) ??
    str(o.input) ??
    (Array.isArray(o.command) ? o.command.map(String).join('\n') : undefined);
  if (body?.includes('*** Begin Patch')) return parseApplyPatch(body);
  return [];
}

/** The files a run of chat items changed, with line counts, in first-touched order. */
export function fileChanges(items: ChatItem[], roots: string[]): FileChange[] {
  const byPath = new Map<string, FileChange>();
  for (const it of items) {
    if (it.kind !== 'tool' || it.status !== 'completed') continue;
    const kind = actionKind(it);
    if (kind !== 'edit' && kind !== 'write') continue;
    for (const { path, patch } of toolPatches(it)) {
      const rel = relativePath(path, roots);
      const fc = byPath.get(rel) ?? {
        path: rel,
        added: 0,
        removed: 0,
        patches: [],
      };
      const [a, r] = countLines(patch);
      fc.added += a;
      fc.removed += r;
      fc.patches.push(patch);
      byPath.set(rel, fc);
    }
  }
  return [...byPath.values()];
}

/* ---- What a turn produced ---- */

export type PrState = 'open' | 'draft' | 'merged' | 'closed';

export interface PullRequestRef {
  number: number;
  repo?: string;
  url?: string;
  state?: PrState;
}

export interface CommitRef {
  sha?: string;
  subject: string;
}

export interface TestTally {
  passed: number;
  failed: number;
  /** What was counted when not test cases, e.g. "packages". */
  unit?: string;
}

export interface TurnOutcome {
  prs: PullRequestRef[];
  commits: CommitRef[];
  tests?: TestTally;
  checks?: TestTally & { pending: number };
}

const PR_URL = /https?:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/pull\/(\d+)/g;
const PR_MENTION = /\b(?:PR|pull request)\s+#(\d+)\b/gi;
const TEST_CMD =
  /(\btest\b|\btests\b|pytest|vitest|jest|go test|cargo test|\bmake check\b|test-\w+)/;

/** Commit subjects and shas from `git commit` calls. */
function commitOf(command: string, output: string): CommitRef | null {
  const out = /^\[[^\]\s]+(?: \(root-commit\))? ([0-9a-f]{7,40})\] (.+)$/m.exec(
    output,
  );
  if (out) return { sha: out[1], subject: out[2].trim() };
  const heredoc = /<<-?\s*'?"?(\w+)'?"?\s*\n\s*(.+)/.exec(command);
  if (heredoc && /-\w*m\b|-F\s*-/.test(command))
    return { subject: heredoc[2].trim() };
  const msg = /(?:^|\s)-[a-zA-Z]*m\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')/.exec(
    command,
  );
  const text = msg?.[1] ?? msg?.[2];
  if (text && !text.startsWith('$(')) return { subject: text.split('\n')[0] };
  return null;
}

/** Test counts from the output of a test run, where the format is known. */
export function parseTestTally(output: string): TestTally | null {
  // bun test: " 348 pass\n 0 fail"
  const bunPass = /^\s*(\d+) pass\s*$/m.exec(output);
  const bunFail = /^\s*(\d+) fail\s*$/m.exec(output);
  if (bunPass || bunFail)
    return {
      passed: Number(bunPass?.[1] ?? 0),
      failed: Number(bunFail?.[1] ?? 0),
    };
  // jest: "Tests:       1 failed, 12 passed, 13 total"
  const jest = /^Tests:\s+(.*\btotal)\s*$/m.exec(output);
  // vitest: "      Tests  1 failed | 12 passed (13)"
  const vitest = /^\s*Tests\s+(.*passed.*)$/m.exec(output);
  // pytest: "==== 1 failed, 10 passed in 1.20s ===="
  const pytest = /^=+ (.*\b(?:passed|failed)\b.*) in [\d.]+m?s\b.*=+\s*$/m.exec(
    output,
  );
  const line = jest?.[1] ?? vitest?.[1] ?? pytest?.[1];
  if (line) {
    const n = (re: RegExp) => Number(re.exec(line)?.[1] ?? 0);
    return { passed: n(/(\d+) passed/), failed: n(/(\d+) failed/) };
  }
  // cargo: "test result: ok. 12 passed; 0 failed; …", once per target
  const cargo = [
    ...output.matchAll(/test result: \w+\. (\d+) passed; (\d+) failed/g),
  ];
  if (cargo.length)
    return cargo.reduce(
      (t, m) => ({
        passed: t.passed + Number(m[1]),
        failed: t.failed + Number(m[2]),
      }),
      { passed: 0, failed: 0 },
    );
  // go test: one "ok  pkg" / "FAIL pkg" line per package
  const goOk = output.match(/^ok\s+\S+/gm)?.length ?? 0;
  const goFail = output.match(/^FAIL\s+\S+\s/gm)?.length ?? 0;
  if (goOk || goFail) return { passed: goOk, failed: goFail, unit: 'packages' };
  return null;
}

/** CI check counts from `gh pr checks` (tab separated or its summary line). */
export function parseChecks(
  output: string,
): (TestTally & { pending: number }) | null {
  const summary =
    /(\d+) failing, (\d+) successful, (\d+) skipped, and (\d+) pending checks?/.exec(
      output,
    );
  if (summary)
    return {
      failed: Number(summary[1]),
      passed: Number(summary[2]),
      pending: Number(summary[4]),
    };
  const rows = [...output.matchAll(/^[^\t\n]+\t(pass|fail|pending)\t/gm)];
  if (!rows.length) return null;
  const count = (s: string) => rows.filter((r) => r[1] === s).length;
  return {
    passed: count('pass'),
    failed: count('fail'),
    pending: count('pending'),
  };
}

/** What a turn produced: pull requests, commits and test/CI results. Null
 * when nothing could be read. */
export function turnOutcome(items: ChatItem[]): TurnOutcome | null {
  const prs = new Map<number, PullRequestRef>();
  const commits: CommitRef[] = [];
  let tests: TestTally | undefined;
  let checks: TurnOutcome['checks'];
  let usedGhPr = false;
  const notePr = (n: number, patch: Partial<PullRequestRef>) => {
    const prev = prs.get(n) ?? { number: n };
    // A merge wins over anything read later; a closed PR may be reopened.
    const state =
      prev.state === 'merged' ? 'merged' : (patch.state ?? prev.state);
    prs.set(n, { ...prev, ...patch, ...(state && { state }) });
  };
  const scanUrls = (text: string, state?: PrState) => {
    for (const m of text.matchAll(PR_URL))
      notePr(Number(m[2]), {
        repo: m[1],
        url: `https://github.com/${m[1]}/pull/${m[2]}`,
        ...(state && { state }),
      });
  };
  const agentText: string[] = [];
  for (const it of items) {
    if (it.kind === 'agent') {
      agentText.push(it.text);
      scanUrls(it.text);
      continue;
    }
    if (it.kind !== 'tool') continue;
    const command = actionKind(it) === 'execute' ? toolCommand(it) : '';
    const output = toolOutputText(it);
    const done = it.status === 'completed';
    const ghPr = /\bgh\s+pr\s+(\w+)(?:\s+(\d+))?/.exec(command);
    if (ghPr) usedGhPr = true;
    if (ghPr && done) {
      const [, sub, num] = ghPr;
      const state: PrState | undefined =
        sub === 'merge'
          ? 'merged'
          : sub === 'create'
            ? /--draft\b/.test(command)
              ? 'draft'
              : 'open'
            : sub === 'close'
              ? 'closed'
              : sub === 'ready'
                ? 'open'
                : undefined;
      scanUrls(command);
      scanUrls(output, sub === 'create' ? state : undefined);
      const n = num ? Number(num) : prs.size === 1 ? [...prs.keys()][0] : 0;
      if (n && state && sub !== 'create') notePr(n, { state });
      const viewed = /"state"\s*:\s*"(OPEN|MERGED|CLOSED)"/.exec(output);
      if (viewed && n) notePr(n, { state: viewed[1].toLowerCase() as PrState });
      if (/\bchecks\b/.test(sub)) checks = parseChecks(output) ?? checks;
    } else {
      scanUrls(command);
      scanUrls(output);
    }
    if (done && /\bgh\s+run\s+(watch|view)\b/.test(command))
      checks = parseChecks(output) ?? checks;
    if (command && /\bgit\b[^|;&]*\bcommit\b/.test(command) && done) {
      const c = commitOf(command, output);
      if (c && !commits.some((x) => x.sha && x.sha === c.sha)) commits.push(c);
    }
    if (
      command &&
      TEST_CMD.test(command) &&
      (it.status === 'completed' || it.status === 'failed')
    )
      tests = parseTestTally(output) ?? tests;
  }
  if (usedGhPr)
    for (const m of agentText.join('\n').matchAll(PR_MENTION)) {
      const n = Number(m[1]);
      if (!prs.has(n)) notePr(n, {});
    }
  if (!prs.size && !commits.length && !tests && !checks) return null;
  return {
    prs: [...prs.values()],
    commits,
    ...(tests && { tests }),
    ...(checks && { checks }),
  };
}

/** The first words of a prompt, for a label. */
export function snippet(text: string, words = 8): string {
  const w = text.replace(/\s+/g, ' ').trim().split(' ');
  return w.length > words ? `${w.slice(0, words).join(' ')}…` : w.join(' ');
}
