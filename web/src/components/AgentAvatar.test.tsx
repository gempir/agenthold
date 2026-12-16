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

it('gives the same name the same colors, and different ones to others', () => {
  expect(blobFor('web-dev')).toEqual(blobFor('web-dev'));
  const hues = new Set(names.map((n) => blobFor(n).colors[0].hue));
  expect(hues.size).toBeGreaterThan(7);
  for (const n of [...names, '', 'a', 'agent 42', '🦊']) {
    for (const c of blobFor(n).colors) {
      expect(c.hue).toBeGreaterThanOrEqual(0);
      expect(c.hue).toBeLessThan(360);
      expect(Math.abs(c.dl)).toBeLessThanOrEqual(0.07);
    }
  }
});

it('keeps the colors agents always had', () => {
  // Changing these would recolor every existing agent.
  expect(blobFor('creator').colors.map((c) => c.hue)).toEqual([284, 324, 20]);
});

it('draws an agent as a planet globe', () => {
  const { container } = render(<AgentAvatar name="creator" />);
  const svg = container.querySelector('svg')!;
  expect(svg).toHaveClass('agent-avatar', 'globe');
  expect(svg).not.toHaveAttribute('data-active');
  expect(svg.querySelector('.globe-spin')).not.toBeNull();
});

it('marks the globe active only while working', () => {
  const { container } = render(<AgentAvatar name="creator" active />);
  const svg = container.querySelector('svg')!;
  expect(svg).toHaveAttribute('data-active', 'true');
});

it('maps states to moods', () => {
  expect(moodFor('running')).toBe('awake');
  expect(moodFor('sleeping')).toBe('asleep');
  expect(moodFor('starting')).toBe('busy');
  expect(moodFor('error')).toBe('broken');
  expect(moodFor('unreachable')).toBe('offline');
});

it('labels the planet with the state, and hides it without one', () => {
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
