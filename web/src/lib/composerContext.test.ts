import { beforeEach, expect, it } from 'bun:test';
import {
  clearComposerContext,
  serializeComposerContext,
} from './composerContext';

beforeEach(() => {
  clearComposerContext('s1');
  clearComposerContext('s2');
});

it('serializes review comments, files, quotes, and threads cleanly ahead of the prompt', () => {
  const out = serializeComposerContext(
    [
      {
        id: '1',
        kind: 'review_comment',
        path: 'internal/api/sessions.go',
        startLine: 42,
        endLine: 48,
        comment: 'Check error before dereferencing',
        snippet: 'x := *ptr',
      },
      {
        id: '2',
        kind: 'quote',
        text: 'Line A\nLine B',
        source: 'Assistant',
        comment: 'Expand on Line B',
      },
      {
        id: '3',
        kind: 'thread',
        sessionId: 's9',
        title: 'Auth refactor',
      },
    ],
    'Fix these issues',
  );
  expect(out).toContain('[Review comment on internal/api/sessions.go:42-48]');
  expect(out).toContain('Check error before dereferencing');
  expect(out).toContain('[Quoted from Assistant]');
  expect(out).toContain('> Line A\n> Line B');
  expect(out).toContain('Expand on Line B');
  expect(out).toContain('[Referenced thread: "Auth refactor" (session s9)]');
  expect(out.endsWith('Fix these issues')).toBe(true);
  expect(serializeComposerContext([], '  hello  ')).toBe('hello');
});
