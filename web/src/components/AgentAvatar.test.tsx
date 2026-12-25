import { expect, it } from 'bun:test';
import { blobFor } from '@/components/AgentAvatar';
import { kindFor, texture, TW, TH } from '@/lib/planet';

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

it('makes the same planet from the same name, and every kind from some name', () => {
  const a = texture('creator');
  expect(texture('creator')).toBe(a);
  expect(a.rgb.length).toBe(TW * TH * 3);
  const kinds = new Set(
    Array.from({ length: 400 }, (_, i) => kindFor(`agent-${i}`)),
  );
  expect(kinds.size).toBe(8);
});

it('keeps terrain, weather and emission specific to the kind of world', () => {
  const rocky = texture('creator');
  expect(rocky.kind).toBe('desert');
  expect(rocky.slopes?.length).toBe(TW * TH * 2);
  expect(rocky.slopes?.some((s) => s !== 0)).toBe(true);
  expect(rocky.cloud.some((v) => v > 0)).toBe(true);
  expect(rocky.glow).toBeNull();

  const giant = texture('web-dev');
  expect(giant.kind).toBe('gas');
  expect(giant.slopes).toBeNull();
  expect(giant.cloud.some((v) => v > 0)).toBe(true);
  expect(giant.atmo).not.toBeNull();

  const moon = texture('sun');
  expect(moon.kind).toBe('moon');
  expect(moon.atmo).toBeNull();
  expect(moon.cloud.every((v) => v === 0)).toBe(true);

  const lava = texture('agent-26');
  expect(lava.kind).toBe('lava');
  expect(lava.glow?.some((v) => v > 0)).toBe(true);
});
