import { act, fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'bun:test';
import { ToolCard, formatToolInput, formatToolOutput } from './ToolCard';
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

it('folds out the tool input on click and never shows a hover tooltip', async () => {
  vi.useFakeTimers();
  try {
    render(<ToolCard tool={call} />);
    const row = screen.getByTestId('tool-call').firstElementChild!;
    fireEvent.pointerEnter(row, { pointerType: 'mouse' });
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(screen.queryByRole('tooltip')).toBeNull();
    expect(screen.queryByTestId('tool-input')).toBeNull();
  } finally {
    vi.useRealTimers();
  }

  const toggle = screen.getByRole('button', {
    name: /mcp__agenthold__schedule_wakeup/,
  });
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  fireEvent.click(toggle);
  expect(toggle).toHaveAttribute('aria-expanded', 'true');

  const input = screen.getByTestId('tool-input');
  expect(input).toHaveTextContent('Input');
  expect(input).toHaveTextContent('delay_seconds');
  expect(input).toHaveTextContent('300');
  expect(input).toHaveTextContent('Say hi again');
  expect(input).toHaveTextContent('Wakes up in 5 min');

  fireEvent.click(toggle);
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  expect(screen.queryByTestId('tool-input')).toBeNull();
});

it('shows both input and output when folded out', () => {
  render(
    <ToolCard
      tool={{
        ...call,
        title: 'Bash',
        toolKind: 'execute',
        rawInput: { command: 'bun test' },
        content: [
          {
            type: 'content',
            content: { type: 'text', text: '12 pass' },
          },
        ],
      }}
    />,
  );
  fireEvent.click(screen.getByRole('button', { name: /Bash/ }));
  expect(screen.getByTestId('tool-input')).toHaveTextContent('bun test');
  expect(screen.getByTestId('tool-output')).toHaveTextContent('12 pass');
});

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

it('falls back to rawOutput when structured content is empty', () => {
  render(
    <ToolCard
      tool={{
        ...call,
        title: 'Bash',
        toolKind: 'execute',
        rawInput: { command: 'git status' },
        rawOutput: [{ type: 'text', text: 'nothing to commit' }],
      }}
    />,
  );
  fireEvent.click(screen.getByRole('button', { name: /Bash/ }));
  expect(screen.getByTestId('tool-input')).toHaveTextContent('git status');
  expect(screen.getByTestId('tool-output')).toHaveTextContent(
    'nothing to commit',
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

it('disables the toggle when there is no input or output', () => {
  render(
    <ToolCard
      tool={{
        ...call,
        rawInput: undefined,
      }}
    />,
  );
  const toggle = screen.getByRole('button');
  expect(toggle).toBeDisabled();
  expect(toggle).not.toHaveAttribute('aria-expanded');
});

it('formats input fields', () => {
  expect(formatToolInput({ a: 'x\ny', b: { c: 1 } })).toEqual([
    { key: 'a', value: 'x\ny' },
    { key: 'b', value: '{\n  "c": 1\n}' },
  ]);
  expect(formatToolInput('select:Foo')).toEqual([
    { key: '', value: 'select:Foo' },
  ]);
  expect(formatToolInput(undefined)).toEqual([]);
});

it('formats raw output', () => {
  expect(formatToolOutput('PASS')).toBe('PASS');
  expect(formatToolOutput('   ')).toBe('');
  expect(
    formatToolOutput([
      { type: 'text', text: 'line 1' },
      { type: 'text', text: 'line 2' },
    ]),
  ).toBe('line 1\nline 2');
  expect(formatToolOutput({ ok: true })).toBe('{\n  "ok": true\n}');
  expect(formatToolOutput({ _meta: { ui: { html: '<div/>' } } }, true)).toBe(
    '',
  );
  expect(formatToolOutput(undefined)).toBe('');
});
