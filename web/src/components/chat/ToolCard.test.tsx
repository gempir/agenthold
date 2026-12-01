import { act, fireEvent, render, screen } from '@testing-library/react';
import { expect, it } from 'bun:test';
import { ToolCard } from './ToolCard';
import { formatToolInput } from './ToolInputTooltip';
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

it('shows the tool input when hovering the row', async () => {
  render(<ToolCard tool={call} />);
  const row = screen.getByTestId('tool-call').firstElementChild!;
  fireEvent.pointerEnter(row, { pointerType: 'mouse' });
  await act(() => new Promise((r) => setTimeout(r, 400)));
  const tip = screen.getByRole('tooltip');
  expect(tip).toHaveTextContent('delay_seconds');
  expect(tip).toHaveTextContent('300');
  expect(tip).toHaveTextContent('Say hi again');
  expect(tip).toHaveTextContent('Wakes up in 5 min');
  fireEvent.pointerLeave(row);
  await act(() => new Promise((r) => setTimeout(r, 200)));
  expect(screen.queryByRole('tooltip')).toBeNull();
});

it('keeps the tool input open while it scrolls, and closes when the page does', async () => {
  render(<ToolCard tool={call} />);
  const row = screen.getByTestId('tool-call').firstElementChild!;
  fireEvent.pointerEnter(row, { pointerType: 'mouse' });
  await act(() => new Promise((r) => setTimeout(r, 400)));
  fireEvent.scroll(screen.getByRole('tooltip'));
  expect(screen.getByRole('tooltip')).toBeVisible();
  fireEvent.scroll(window);
  expect(screen.queryByRole('tooltip')).toBeNull();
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
