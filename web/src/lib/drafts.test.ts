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
