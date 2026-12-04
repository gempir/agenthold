/**
 * A long thread (`s-work`): many tool calls, edits, a recovered retry, tests,
 * commits and a merged PR, then a small follow-up and a failed one.
 */
import {
  bash,
  prompt,
  say,
  think,
  tool,
  turnEnd,
  type Event,
} from './fixtures';

const WT = '/home/agent/projects/agenthold/.threads/whnwq4j373/agenthold';
const took = (secs: number, e: Event): Event => ({ ...e, secs });
const read = (path: string): Event =>
  tool('Read', 'read', 'completed', { file_path: `${WT}/${path}` });
const grep = (pattern: string): Event =>
  tool('Grep', 'search', 'completed', { pattern, path: `${WT}/web/src` });
const edit = (path: string, oldText: string, newText: string): Event =>
  tool(
    'Edit',
    'edit',
    'completed',
    { file_path: `${WT}/${path}`, old_string: oldText, new_string: newText },
    [{ type: 'diff', path: `${WT}/${path}`, oldText, newText }],
  );
const sh = (command: string, output = '', status = 'completed'): Event =>
  bash(`cd ${WT} && ${command}`, status, output);

export const workConversation: Event[] = [
  prompt(
    'lets rework the sidebar. instead of having the name of the project on each row, group active threads under a header per project. remove the branch from the rows too.',
  ),
  think('First the current sidebar and its tests.'),
  read('web/src/components/layout/Sidebar.tsx'),
  read('web/src/components/layout/Sidebar.test.tsx'),
  grep('projectName'),
  read('web/src/components/AppShell.tsx'),
  took(
    6,
    say(
      'Rows carry the project and branch inline today. I will group active threads by project and keep the rows to avatar, title and status.',
    ),
  ),
  took(
    9,
    edit(
      'web/src/components/layout/Sidebar.tsx',
      [
        'function ThreadRow({ thread }: Props) {',
        '  return (',
        '    <Row>',
        '      <Avatar agent={thread.agent} />',
        '      <Title>{thread.title}</Title>',
        '      <ProjectName project={thread.project} />',
        '      <Branch name={thread.branch} />',
        '      <Time at={thread.updatedAt} />',
        '    </Row>',
        '  );',
        '}',
        '',
      ].join('\n'),
      [
        'function ThreadRow({ thread }: Props) {',
        '  return (',
        '    <Row>',
        '      <Avatar agent={thread.agent} />',
        '      <Title>{thread.title}</Title>',
        '      <Time at={thread.updatedAt} className="opacity-60" />',
        '    </Row>',
        '  );',
        '}',
        '',
      ].join('\n'),
    ),
  ),
  took(
    7,
    edit(
      'web/src/components/layout/Sidebar.tsx',
      '  {active.map((t) => <ThreadRow key={t.id} thread={t} />)}\n',
      [
        '  {byProject(active).map(([project, threads]) => (',
        '    <ProjectGroup key={project} name={project} count={threads.length}>',
        '      {threads.map((t) => <ThreadRow key={t.id} thread={t} />)}',
        '    </ProjectGroup>',
        '  ))}',
        '',
      ].join('\n'),
    ),
  ),
  took(
    12,
    tool(
      'Write',
      'edit',
      'completed',
      { file_path: `${WT}/web/src/components/layout/ProjectGroup.tsx` },
      [
        {
          type: 'diff',
          path: `${WT}/web/src/components/layout/ProjectGroup.tsx`,
          oldText: null,
          newText: [
            "import { useState, type ReactNode } from 'react';",
            '',
            '/** A foldable header over the active threads of one project. */',
            'export function ProjectGroup({ name, count, children }: Props) {',
            '  const [open, setOpen] = useState(true);',
            '  return (',
            '    <section>',
            '      <Header open={open} onToggle={() => setOpen(!open)}>',
            '        {name} <Count>{count}</Count>',
            '      </Header>',
            '      {open && children}',
            '    </section>',
            '  );',
            '}',
            '',
          ].join('\n'),
        },
      ],
    ),
  ),
  edit(
    'web/src/components/layout/Sidebar.test.tsx',
    "  expect(row).toHaveTextContent('agenthold/4hhq5rrynn');\n",
    "  expect(screen.getByRole('button', { name: /agenthold 2/ })).toBeVisible();\n  expect(row).not.toHaveTextContent('agenthold/4hhq5rrynn');\n",
  ),
  took(
    14,
    bash(
      `cd ${WT}/web && bun test src/components/layout`,
      'completed',
      'bun test v1.4.5\n\n 41 pass\n 0 fail\n 96 expect() calls\nRan 41 tests across 3 files. [2.31s]',
    ),
  ),
  took(
    8,
    sh(
      'make lint-web',
      "web/src/components/layout/Sidebar.tsx\n  12:10  error  'ProjectName' is defined but never used",
      'failed',
    ),
  ),
  edit(
    'web/src/components/layout/Sidebar.tsx',
    "import { ProjectName } from './ProjectName';\nimport { Branch } from './Branch';\n",
    '',
  ),
  took(5, think('Lint is clean now; full suite next.')),
  took(
    38,
    sh(
      'make lint-web test-web web',
      ' 348 pass\n 0 fail\n 1210 expect() calls\nRan 348 tests across 61 files. [12.40s]',
    ),
  ),
  took(20, {
    type: 'retry',
    data: {
      attempt: 1,
      maxAttempts: 3,
      status: 'succeeded',
      reason: 'The server restarted during this turn',
      backoffMs: 2000,
    },
  }),
  sh(
    'git status -sb | head',
    '## agenthold/whnwq4j373\n M web/src/components/layout/Sidebar.tsx',
  ),
  sh(
    'git add -A && git commit -m "Sidebar: group active threads by project"',
    '[agenthold/whnwq4j373 3f2a9c1] Sidebar: group active threads by project\n 4 files changed, 61 insertions(+), 23 deletions(-)',
  ),
  sh(
    'git commit -am "Sidebar: open Settled by default, dim time"',
    '[agenthold/whnwq4j373 8b41d07] Sidebar: open Settled by default, dim time\n 1 file changed, 3 insertions(+), 2 deletions(-)',
  ),
  took(4, sh('git push -u origin agenthold/whnwq4j373')),
  took(
    3,
    sh(
      'gh pr create --title "Sidebar: group active threads by project" --body "…"',
      'https://github.com/gempir/agenthold/pull/144',
    ),
  ),
  took(
    95,
    sh(
      'gh pr checks 144 --watch',
      'All checks were successful\n0 cancelled, 0 failing, 5 successful, 0 skipped, and 0 pending checks\n\n✓  go      2m01s\n✓  web     1m12s',
    ),
  ),
  took(
    4,
    sh(
      'gh pr merge 144 --squash --delete-branch',
      '✓ Squashed and merged pull request gempir/agenthold#144 (Sidebar: group active threads by project)',
    ),
  ),
  say(
    [
      'The sidebar rework is merged into `main` as PR #144, and all CI checks passed.',
      '- **Project headers:** active threads sit under a header per project, with a count; you can fold it.\n- **Thread rows:** the project name and branch are gone; a row keeps the avatar, title and status.\n- **Time since last activity:** dimmer (60% opacity), still visible.',
    ].join('\n\n'),
  ),
  turnEnd,
  took(
    240,
    prompt('the project header is a bit loud in light mode, tone it down'),
  ),
  read('web/src/components/layout/ProjectGroup.tsx'),
  took(
    6,
    edit(
      'web/src/components/layout/ProjectGroup.tsx',
      '      <Header open={open} onToggle={() => setOpen(!open)}>\n',
      '      <Header\n        open={open}\n        onToggle={() => setOpen(!open)}\n        className="text-subtle-foreground"\n      >\n',
    ),
  ),
  say('Toned the header down to the subtle foreground in both themes.'),
  turnEnd,
  took(300, prompt('also check how this looks with the codex adapter')),
  sh('ls ~/.codex', 'config.toml\nsessions'),
  sh('codex --version', 'codex: command not found', 'failed'),
  {
    type: 'error',
    data: { message: 'The codex harness is not installed in this sandbox.' },
  },
  turnEnd,
];
