import { expect, it } from 'bun:test';
import { appendLog } from './services';

it('caps the log at a line start', () => {
  expect(appendLog('aaa\nbbb\n', 'ccc\n', 8)).toBe('ccc\n');
  expect(appendLog('a\n', 'b\n')).toBe('a\nb\n');
});
