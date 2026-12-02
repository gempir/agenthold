import { expect, it } from 'bun:test';
import { render } from '@testing-library/react';
import { AgentSprite, moodFor, spriteFor } from '@/components/AgentSprite';

it('draws the same critter for the same name, and different ones for others', () => {
  expect(spriteFor('web-dev')).toEqual(spriteFor('web-dev'));
  const shapes = new Set(
    ['web-dev', 'builder', 'ops', 'docs', 'research', 'api', 'ui', 'qa'].map(
      (n) => JSON.stringify(spriteFor(n).body),
    ),
  );
  expect(shapes.size).toBeGreaterThan(6);
});

it('is left-right symmetric and keeps the face area filled', () => {
  for (const n of ['a', 'b', 'web-dev', 'zzz', 'agent 42']) {
    const cells = new Set(spriteFor(n).body.map(([x, y]) => `${x},${y}`));
    for (const key of cells) {
      const [x, y] = key.split(',').map(Number);
      expect(cells.has(`${11 - x},${y}`)).toBe(true);
    }
    for (let y = 4; y <= 8; y++)
      for (const x of [2, 3, 4, 7, 8, 9])
        expect(cells.has(`${x},${y}`)).toBe(true);
  }
});

it('maps states to moods', () => {
  expect(moodFor('running')).toBe('awake');
  expect(moodFor('sleeping')).toBe('asleep');
  expect(moodFor('starting')).toBe('busy');
  expect(moodFor('error')).toBe('broken');
  expect(moodFor('unreachable')).toBe('broken');
});

it('labels the sprite with the state', () => {
  const { getByRole } = render(<AgentSprite name="x" state="sleeping" />);
  expect(getByRole('img', { name: 'Asleep' })).toHaveAttribute(
    'data-mood',
    'asleep',
  );
});
