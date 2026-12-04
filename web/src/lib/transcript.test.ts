import { describe, expect, it } from 'bun:test';
import type { ChatItem, ToolCall } from '@/lib/session';
import {
  fileChanges,
  parseChecks,
  parseTestTally,
  relativePath,
  shortenCommand,
  summarizeWork,
  toolAction,
  turnOutcome,
  workRoots,
} from '@/lib/transcript';

const WT = '/home/agent/projects/p/.threads/abc';
const roots = workRoots('projects/p/.threads/abc');

let n = 0;
const tool = (over: Partial<ToolCall>): ToolCall => ({
  kind: 'tool',
  id: `t${++n}`,
  seq: n,
  title: 'Bash',
  toolKind: 'execute',
  status: 'completed',
  content: [],
  locations: [],
  ...over,
});
const sh = (
  command: string,
  output = '',
  status: ToolCall['status'] = 'completed',
) =>
  tool({
    rawInput: { command },
    status,
    content: output
      ? [{ type: 'content', content: { type: 'text', text: output } }]
      : [],
  });

describe('paths', () => {
  it('makes home-relative roots absolute', () => {
    expect(roots).toEqual([WT]);
    expect(
      workRoots(undefined, '', `${WT}/repo`, 'projects/p/.threads/abc'),
    ).toEqual([`${WT}/repo`, WT]);
  });

  it('strips a cd into the workdir and relativizes paths', () => {
    expect(
      shortenCommand(`cd ${WT}/repo && git status -sb | head`, roots),
    ).toBe('git status -sb | head');
    expect(
      shortenCommand(
        `cd ${WT}/repo && cat ${WT}/repo/src/a.ts ${WT}/other`,
        roots,
      ),
    ).toBe(`cat src/a.ts ${WT}/other`);
    expect(shortenCommand(`ls ${WT}/repo/src`, roots)).toBe('ls repo/src');
    expect(shortenCommand(`ls ~/projects/p/.threads/abc/x`, roots)).toBe(
      'ls x',
    );
    expect(shortenCommand(`cd ${WT}; make`, roots)).toBe('make');
    expect(shortenCommand('cd /tmp && make', roots)).toBe('cd /tmp && make');
    expect(shortenCommand(`cd ${WT}/repo && make`, [])).toBe(
      `cd ${WT}/repo && make`,
    );
    expect(relativePath(`${WT}/repo/a.ts`, roots)).toBe('repo/a.ts');
    expect(relativePath('/etc/hosts', roots)).toBe('/etc/hosts');
  });
});

describe('tool actions', () => {
  it('words a call as verb and short target', () => {
    expect(toolAction(sh(`cd ${WT} && ls`), roots)).toMatchObject({
      verb: 'Ran',
      target: 'ls',
    });
    expect(toolAction(sh('make', '', 'in_progress'), roots)?.verb).toBe(
      'Running',
    );
    expect(
      toolAction(
        tool({
          title: 'Read',
          toolKind: 'read',
          rawInput: { file_path: `${WT}/a.ts` },
        }),
        roots,
      ),
    ).toMatchObject({ verb: 'Read', target: 'a.ts' });
    expect(
      toolAction(
        tool({
          title: 'Write',
          toolKind: 'edit',
          rawInput: { file_path: '/x/b.ts' },
        }),
        roots,
      )?.verb,
    ).toBe('Wrote');
    expect(
      toolAction(tool({ title: 'Run ls', toolKind: 'execute' }), roots),
    ).toBeNull();
    expect(
      toolAction(tool({ title: 'mcp__x__y', toolKind: 'other' }), roots),
    ).toBeNull();
  });

  it('summarizes a run of calls by action', () => {
    const items: ChatItem[] = [
      tool({
        toolKind: 'edit',
        title: 'Edit',
        rawInput: { file_path: 'a' },
        startedAt: 1000,
        endedAt: 2000,
      }),
      tool({ toolKind: 'edit', title: 'Edit', rawInput: { file_path: 'a' } }),
      tool({ toolKind: 'edit', title: 'Edit', rawInput: { file_path: 'b' } }),
      sh('ls'),
      sh('make', '', 'failed'),
      tool({
        toolKind: 'read',
        title: 'Read',
        rawInput: { file_path: 'c' },
        startedAt: 3000,
        endedAt: 15_000,
      }),
      tool({ toolKind: 'search', title: 'Grep', rawInput: { pattern: 'x' } }),
      tool({ toolKind: 'other', title: 'mcp__x' }),
      { kind: 'thought', seq: 99, text: 'hm' },
    ];
    expect(summarizeWork(items)).toEqual({
      parts: [
        'Edited 2 files',
        'Ran 2 commands',
        'Read 1 file',
        'Searched once',
        'Used 1 tool',
      ],
      failed: 1,
      durationMs: 14_000,
    });
    expect(
      summarizeWork([{ kind: 'thought', seq: 1, text: '' }]).parts,
    ).toEqual(['Thought']);
  });
});

describe('file changes', () => {
  it('counts lines per file across edits, writes and patches', () => {
    const changes = fileChanges(
      [
        tool({
          toolKind: 'edit',
          title: 'Edit',
          content: [
            {
              type: 'diff',
              path: `${WT}/a.ts`,
              oldText: 'a\nb\n',
              newText: 'a\nc\nd\n',
            },
          ],
        }),
        tool({
          toolKind: 'edit',
          title: 'Edit',
          rawInput: {
            file_path: `${WT}/a.ts`,
            old_string: 'x\n',
            new_string: '',
          },
        }),
        tool({
          toolKind: 'edit',
          title: 'Write',
          rawInput: { file_path: `${WT}/new.ts`, content: '1\n2\n' },
        }),
        tool({
          toolKind: 'edit',
          title: 'apply_patch',
          rawInput: {
            patch:
              '*** Begin Patch\n*** Update File: z.go\n@@\n ctx\n-old\n+new\n+more\n*** End Patch',
          },
        }),
        tool({
          toolKind: 'edit',
          title: 'Edit',
          status: 'failed',
          rawInput: { file_path: 'f', old_string: 'a', new_string: 'b' },
        }),
      ],
      roots,
    );
    expect(
      changes.map(({ path, added, removed }) => [path, added, removed]),
    ).toEqual([
      ['a.ts', 2, 2],
      ['new.ts', 2, 0],
      ['z.go', 2, 1],
    ]);
    expect(changes[0].patches).toHaveLength(2);
  });
});

describe('turn outcome', () => {
  it('reads PRs, commits, tests and checks', () => {
    const o = turnOutcome([
      sh('bun test', ' 12 pass\n 1 fail\n', 'failed'),
      sh('bun test', ' 13 pass\n 0 fail\n'),
      sh('git commit -qm "Fix the thing"'),
      sh(
        'git commit -am "x"',
        '[main 3f2a9c1] Do the other thing\n 1 file changed',
      ),
      sh('gh pr create --title t', 'https://github.com/o/r/pull/7'),
      sh(
        'gh pr checks 7 --watch',
        'All checks were successful\n0 cancelled, 0 failing, 5 successful, 0 skipped, and 0 pending checks',
      ),
      sh('gh pr merge 7 --squash'),
      {
        kind: 'agent',
        seq: 1,
        text: 'Merged PR #7, see https://github.com/o/r/pull/7',
      },
    ]);
    expect(o).toEqual({
      prs: [
        {
          number: 7,
          repo: 'o/r',
          url: 'https://github.com/o/r/pull/7',
          state: 'merged',
        },
      ],
      commits: [
        { subject: 'Fix the thing' },
        { sha: '3f2a9c1', subject: 'Do the other thing' },
      ],
      tests: { passed: 13, failed: 0 },
      checks: { passed: 5, failed: 0, pending: 0 },
    });
  });

  it('only trusts a bare "PR #N" when the turn used gh pr', () => {
    const say: ChatItem = {
      kind: 'agent',
      seq: 1,
      text: 'As discussed in PR #12…',
    };
    expect(turnOutcome([sh('ls'), say])).toBeNull();
    expect(turnOutcome([sh('gh pr view 12'), say])?.prs).toEqual([
      { number: 12 },
    ]);
  });

  it('ignores failed commits and unknown test output', () => {
    expect(
      turnOutcome([
        sh('git commit -m "x"', 'nothing to commit', 'failed'),
        sh('make test', 'ok'),
      ]),
    ).toBeNull();
  });

  it('parses common test and check formats', () => {
    expect(
      parseTestTally('Tests:       1 failed, 12 passed, 13 total'),
    ).toEqual({
      passed: 12,
      failed: 1,
    });
    expect(parseTestTally('      Tests  2 failed | 10 passed (12)')).toEqual({
      passed: 10,
      failed: 2,
    });
    expect(parseTestTally('===== 3 passed in 0.12s =====')).toEqual({
      passed: 3,
      failed: 0,
    });
    expect(
      parseTestTally(
        'test result: ok. 4 passed; 0 failed; 0 ignored\ntest result: ok. 1 passed; 1 failed;',
      ),
    ).toEqual({ passed: 5, failed: 1 });
    expect(
      parseTestTally(
        'ok  \tgithub.com/x/a\t0.1s\nFAIL\tgithub.com/x/b 0.2s\nFAIL\n',
      ),
    ).toEqual({ passed: 1, failed: 1, unit: 'packages' });
    expect(parseTestTally('all good')).toBeNull();
    expect(
      parseChecks('go\tpass\t1m\thttps://x\nweb\tfail\t2m\thttps://y\n'),
    ).toEqual({
      passed: 1,
      failed: 1,
      pending: 0,
    });
  });
});
