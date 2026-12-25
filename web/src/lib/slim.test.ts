import { describe, expect, it } from 'bun:test';
import { eventImageUrl, missingFields } from './fullEvent';
import {
  applyEvents,
  initialChatState,
  sessionStreamUrl,
  type SessionEvent,
  type ToolCall,
} from './session';

const at = (seq: number) => `2030-01-01T00:00:0${seq}Z`;
const update = (
  seq: number,
  data: Record<string, unknown>,
  truncated?: string[],
): SessionEvent => ({
  seq,
  at: at(seq),
  type: 'update',
  data: { toolCallId: 't1', sessionUpdate: 'tool_call_update', ...data },
  ...(truncated && { truncated }),
});
const tool = (...events: SessionEvent[]) =>
  applyEvents(initialChatState, events).items.find(
    (i) => i.kind === 'tool',
  ) as ToolCall;

describe('slim events', () => {
  it('asks for slim pages only when told to', () => {
    const loc = { protocol: 'https:', host: 'x' };
    expect(sessionStreamUrl(loc, 's', 4)).not.toContain('slim');
    expect(sessionStreamUrl(loc, 's', 4, { slim: true })).toEndWith(
      '/sessions/s/stream?after=4&slim=1',
    );
  });

  it('remembers which event holds the whole of each cut field', () => {
    const t = tool(
      update(1, { rawInput: { stdin: 'aa' } }, ['rawInput']),
      update(2, { status: 'in_progress' }),
      update(3, { rawOutput: 'bb' }, ['rawOutput']),
    );
    expect(t.truncated).toEqual({
      rawInput: { seq: 1, at: at(1) },
      rawOutput: { seq: 3, at: at(3) },
    });
  });

  it('lets a whole live value replace a cut one, and the other way round', () => {
    const cut = update(1, { rawInput: { stdin: 'a' }, rawOutput: 'b' }, [
      'rawInput',
      'rawOutput',
    ]);
    const t = tool(cut, update(2, { rawOutput: 'whole' }));
    expect(t.rawOutput).toBe('whole');
    expect(t.truncated).toEqual({ rawInput: { seq: 1, at: at(1) } });
    const whole = tool(cut, update(2, { rawInput: {}, rawOutput: 'whole' }));
    expect(whole.truncated).toBeUndefined();
    const again = tool(
      cut,
      update(2, { rawOutput: 'whole' }),
      update(3, { rawOutput: 'c' }, ['rawOutput']),
    );
    expect(again.truncated?.rawOutput).toEqual({ seq: 3, at: at(3) });
  });

  it('does not need raw output that content stands in for', () => {
    const t = tool(
      update(
        1,
        {
          content: [{ type: 'content', content: { type: 'text', text: 'x' } }],
          rawOutput: 'b',
        },
        ['rawOutput'],
      ),
    );
    expect(missingFields(t)).toEqual([]);
  });

  it('points images without data at their stored position', () => {
    const [item] = applyEvents(initialChatState, [
      {
        seq: 5,
        at: at(5),
        type: 'prompt',
        data: {
          text: 'look',
          images: [null, { mimeType: 'image/png' }, { data: 'AAAA' }],
        },
        truncated: ['images'],
      },
    ]).items;
    const images = item.kind === 'user' ? item.images! : [];
    expect(images).toHaveLength(2);
    expect(images[0].ref).toEqual({ seq: 5, at: at(5), index: 1 });
    expect(images[1].ref).toBeUndefined();
    expect(eventImageUrl('s/1', images[0].ref!)).toBe(
      `/api/v1/sessions/s%2F1/events/5/images/1?at=${Date.parse(at(5))}`,
    );
  });
});
