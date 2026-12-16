import { afterEach, describe, expect, test } from 'bun:test';
import { agentDraftKey, getDraft, moveDraft, setDraft } from '@/lib/drafts';

const a = agentDraftKey('a');
const b = agentDraftKey('b');

afterEach(() => {
  setDraft(a, '');
  setDraft(b, '');
});

describe('moveDraft', () => {
  test('carries the text to the new key', () => {
    setDraft(a, 'hello');
    moveDraft(a, b);
    expect(getDraft(b)).toBe('hello');
    expect(getDraft(a)).toBe('');
  });

  test('keeps text already under the target', () => {
    setDraft(a, 'new');
    setDraft(b, 'old');
    moveDraft(a, b);
    expect(getDraft(b)).toBe('old\n\nnew');
  });

  test('leaves the target alone when there is nothing to move', () => {
    setDraft(b, 'old');
    moveDraft(a, b);
    expect(getDraft(b)).toBe('old');
  });
});
