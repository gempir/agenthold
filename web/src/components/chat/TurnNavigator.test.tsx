import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'bun:test';
import { useRef } from 'react';
import { navAttrs, TurnNavigator } from './TurnNavigator';

function Harness({ onScroll }: { onScroll: (top: number) => void }) {
  const scroller = useRef<HTMLDivElement | null>(null);
  const content = useRef<HTMLDivElement>(null);
  return (
    <>
      <TurnNavigator scroller={scroller} content={content} version={1} />
      <div
        ref={(el) => {
          scroller.current = el;
          if (!el) return;
          Object.defineProperty(el, 'scrollHeight', { value: 1000 });
          Object.defineProperty(el, 'clientHeight', { value: 250 });
          el.scrollTo = ((o: ScrollToOptions) => onScroll(o.top ?? 0)) as never;
        }}
      >
        <div ref={content}>
          <div
            {...navAttrs(
              'prompt',
              'Fix the sidebar',
              Date.UTC(2030, 0, 1, 9, 5),
            )}
          />
          <div {...navAttrs('work', 'Edited 2 files · Ran 3 commands')} />
          <div {...navAttrs('outcome', 'PR #144 merged')} />
          <div {...navAttrs('error', 'boom')} />
        </div>
      </div>
    </>
  );
}

it('marks prompts, work, results and errors, and scrolls to them', async () => {
  const onScroll = vi.fn();
  render(<Harness onScroll={onScroll} />);
  expect(
    await screen.findByRole('navigation', { name: 'Turns' }),
  ).toBeInTheDocument();
  for (const name of [
    'Fix the sidebar',
    'Edited 2 files · Ran 3 commands',
    'PR #144 merged',
    'boom',
  ])
    expect(screen.getByRole('button', { name })).toBeInTheDocument();

  const prompt = screen.getByRole('button', { name: 'Fix the sidebar' });
  fireEvent.mouseEnter(prompt);
  expect(screen.getByRole('tooltip')).toHaveTextContent('Fix the sidebar');
  fireEvent.click(prompt);
  expect(onScroll).toHaveBeenCalled();
});

it('stays away when there is no prompt to navigate', () => {
  function Empty() {
    const r = useRef<HTMLDivElement>(null);
    return <TurnNavigator scroller={r} content={r} version={0} />;
  }
  render(<Empty />);
  expect(screen.queryByRole('navigation')).toBeNull();
});
