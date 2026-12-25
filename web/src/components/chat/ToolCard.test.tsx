import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it } from 'bun:test';
import { ToolCard } from './ToolCard';
import type { ToolCall } from '@/lib/session';

const call: ToolCall = {
  kind: 'tool',
  id: 't1',
  seq: 1,
  title: 'mcp__agenthold__schedule_wakeup',
  toolKind: 'other',
  status: 'completed',
  content: [],
  locations: [],
  rawInput: { delay_seconds: 300, reason: 'Say hi again', tags: ['a'] },
};

it('unwraps the Bash command in the summary while preserving the original input', () => {
  const command = String.raw`/bin/bash -lc "rg -n 'command\\.replace' src | head -10
printf '%s\\n' \"done\""`;
  render(
    <ToolCard
      tool={{
        ...call,
        title: command,
        toolKind: 'execute',
        rawInput: { command },
      }}
    />,
  );
  const row = screen.getByRole('button', { expanded: false });
  expect(row.textContent).toBe(
    String.raw`rg -n 'command\.replace' src | head -10 printf '%s\n' "done"`,
  );
  fireEvent.click(row);
  expect(
    screen.getByTestId('tool-input').querySelector('dd')?.textContent,
  ).toBe(command);
});

it.each([
  ["/bin/bash -lc 'git status'", 'git status'],
  ['/bin/bash -lc pwd', 'pwd'],
  ["/bin/bash -lc 'echo $1' bash value", "/bin/bash -lc 'echo $1' bash value"],
])('displays the Bash tool argument %s as %s', (command, summary) => {
  render(
    <ToolCard
      tool={{
        ...call,
        title: 'Bash',
        toolKind: 'execute',
        rawInput: { command },
      }}
    />,
  );
  expect(screen.getByRole('button', { expanded: false })).toHaveTextContent(
    `Bash${summary}`,
  );
});

it('opens diffs by default without duplicating diff fields as input', () => {
  render(
    <ToolCard
      tool={{
        ...call,
        title: 'Edit src/app.ts',
        toolKind: 'edit',
        rawInput: { file_path: 'src/app.ts', old_string: 'a', new_string: 'b' },
        content: [
          { type: 'diff', path: 'src/app.ts', oldText: 'a\n', newText: 'b\n' },
        ],
      }}
    />,
  );
  expect(screen.getByTestId('diff')).toBeInTheDocument();
  expect(screen.queryByTestId('tool-input')).toBeNull();
});
