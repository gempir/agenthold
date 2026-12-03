import { expect, it } from 'bun:test';
import { render } from '@testing-library/react';
import { AgentAvatar, blobFor, moodFor } from '@/components/AgentAvatar';

const names = [
  'web-dev',
  'builder',
  'ops',
  'docs',
  'research',
  'api',
  'ui',
  'qa',
  'maker',
  'creator',
];

it('draws the same blob for the same name, and different ones for others', () => {
  expect(blobFor('web-dev')).toEqual(blobFor('web-dev'));
  expect(new Set(names.map((n) => blobFor(n).path)).size).toBe(names.length);
  const hues = new Set(names.map((n) => blobFor(n).colors[0].hue));
  expect(hues.size).toBeGreaterThan(7);
});

it('keeps the blob inside its box and its colors in range', () => {
  for (const n of [...names, '', 'a', 'agent 42', '🦊']) {
    const b = blobFor(n);
    expect(b.path).toMatch(/^M.*Z$/);
    // Every anchor point lies within the 32×32 box.
    const nums = b.path.match(/-?\d+(\.\d+)?/g)!.map(Number);
    for (const v of nums) {
      expect(v).toBeGreaterThanOrEqual(-1);
      expect(v).toBeLessThanOrEqual(33);
    }
    for (const c of b.colors) {
      expect(c.hue).toBeGreaterThanOrEqual(0);
      expect(c.hue).toBeLessThan(360);
      expect(Math.abs(c.dl)).toBeLessThanOrEqual(0.07);
    }
  }
});

it('maps states to moods', () => {
  expect(moodFor('running')).toBe('awake');
  expect(moodFor('sleeping')).toBe('asleep');
  expect(moodFor('starting')).toBe('busy');
  expect(moodFor('error')).toBe('broken');
  expect(moodFor('unreachable')).toBe('offline');
});

it('labels the blob with the state, and hides it without one', () => {
  const { getByRole, container } = render(
    <>
      <AgentAvatar name="x" state="sleeping" />
      <AgentAvatar name="x" state="unreachable" />
      <AgentAvatar name="x" state="error" />
      <AgentAvatar name="x" />
    </>,
  );
  expect(getByRole('img', { name: 'Asleep' })).toHaveAttribute(
    'data-mood',
    'asleep',
  );
  const offline = getByRole('img', { name: 'Node offline' });
  expect(offline).toHaveAttribute('data-mood', 'offline');
  expect(offline.querySelector('.fill-destructive')).toBeNull();
  const broken = getByRole('img', { name: 'Error' });
  expect(broken).toHaveAttribute('data-mood', 'broken');
  expect(broken.querySelector('.fill-destructive')).not.toBeNull();
  const svgs = container.querySelectorAll('svg');
  const plain = svgs[svgs.length - 1];
  expect(plain).toHaveAttribute('aria-hidden', 'true');
  // Multiple avatars of one agent on a page do not share gradient ids.
  const ids = [...container.querySelectorAll('[id]')].map((e) => e.id);
  expect(new Set(ids).size).toBe(ids.length);
});
