import { describe, expect, it } from 'bun:test';
import { dragIntent, restsOpen, velocityOf } from '@/components/layout/swipe';

describe('dragIntent', () => {
  it('opens on a rightward drag from the left edge', () => {
    expect(dragIntent({ startX: 10, dx: 14, dy: 2 }, false)).toBe('yes');
  });

  it('leaves mostly vertical touches to scrolling', () => {
    expect(dragIntent({ startX: 10, dx: 20, dy: 60 }, false)).toBe('no');
    expect(dragIntent({ startX: 250, dx: -20, dy: 60 }, true)).toBe('no');
  });
});

describe('restsOpen', () => {
  it('follows a flick over position', () => {
    expect(restsOpen(-280, 1500, 320)).toBe(true);
    expect(restsOpen(-20, -1800, 320)).toBe(false);
  });
});

it('measures velocity at the end of a touch, also with few samples', () => {
  const dense = Array.from({ length: 20 }, (_, i) => ({
    x: i < 10 ? 0 : (i - 10) * 8,
    t: i * 8,
  }));
  expect(velocityOf(dense)).toBeCloseTo(1000);
  expect(
    velocityOf([
      { x: 250, t: 0 },
      { x: 130, t: 100 },
    ]),
  ).toBeCloseTo(-1200);
  expect(velocityOf([{ x: 5, t: 0 }])).toBe(0);
});
