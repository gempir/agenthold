import { describe, expect, it } from 'bun:test';
import {
  dragIntent,
  project,
  restsOpen,
  rubberband,
  velocityOf,
} from '@/components/layout/swipe';

describe('dragIntent', () => {
  it('opens on a rightward drag from the left edge', () => {
    expect(dragIntent({ startX: 10, dx: 14, dy: 2 }, false)).toBe('yes');
  });

  it('ignores a drag that starts away from the edge while closed', () => {
    expect(dragIntent({ startX: 200, dx: 40, dy: 0 }, false)).toBe('no');
  });

  it('closes on a leftward drag anywhere', () => {
    expect(dragIntent({ startX: 250, dx: -14, dy: 0 }, true)).toBe('yes');
  });

  it('ignores drags in the direction the drawer already rests', () => {
    expect(dragIntent({ startX: 10, dx: 40, dy: 0 }, true)).toBe('no');
    expect(dragIntent({ startX: 10, dx: -40, dy: 0 }, false)).toBe('no');
  });

  it('waits until the touch has moved enough to tell', () => {
    expect(dragIntent({ startX: 10, dx: 5, dy: 3 }, false)).toBe('wait');
  });

  it('leaves mostly vertical touches to scrolling', () => {
    expect(dragIntent({ startX: 10, dx: 20, dy: 60 }, false)).toBe('no');
    expect(dragIntent({ startX: 250, dx: -20, dy: 60 }, true)).toBe('no');
  });
});

describe('restsOpen', () => {
  it('goes to the nearer side when let go without speed', () => {
    expect(restsOpen(-100, 0, 320)).toBe(true);
    expect(restsOpen(-220, 0, 320)).toBe(false);
  });

  it('follows a flick over position', () => {
    expect(restsOpen(-280, 1500, 320)).toBe(true);
    expect(restsOpen(-20, -1800, 320)).toBe(false);
  });
});

it('projects further for faster flicks', () => {
  expect(project(1000)).toBeCloseTo(199);
  expect(project(-500)).toBeLessThan(0);
});

it('resists more the further it is pulled', () => {
  expect(rubberband(40, 320)).toBeLessThan(40);
  expect(rubberband(80, 320) - rubberband(40, 320)).toBeLessThan(
    rubberband(40, 320),
  );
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
