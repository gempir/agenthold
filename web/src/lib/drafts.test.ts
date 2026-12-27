import { stubGlobal } from '@/test-setup';
import { afterEach, describe, expect, test } from 'bun:test';
import { agentDraftKey, getDraft, moveDraft, setDraft } from '@/lib/drafts';

const a = agentDraftKey('a');
const b = agentDraftKey('b');

afterEach(() => {
  setDraft(a, '');
  setDraft(b, '');
});

describe('moveDraft', () => {
  test('keeps text already under the target', () => {
    setDraft(a, 'new');
    setDraft(b, 'old');
    moveDraft(a, b);
    expect(getDraft(b)).toBe('old\n\nnew');
  });
});

test('failed writes override stale storage until a write succeeds', () => {
  let stored = 'old';
  let full = true;
  stubGlobal('localStorage', {
    getItem: () => stored,
    setItem: (_key: string, text: string) => {
      if (full) throw new Error('quota');
      stored = text;
    },
    removeItem: () => {
      if (full) throw new Error('disabled');
      stored = '';
    },
  });
  setDraft(a, 'latest');
  expect(getDraft(a)).toBe('latest');
  setDraft(a, '');
  expect(getDraft(a)).toBe('');
  full = false;
  setDraft(a, 'saved');
  stored = 'another tab';
  expect(getDraft(a)).toBe('another tab');
});
