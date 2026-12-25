import { afterEach, beforeEach, expect, it, spyOn } from 'bun:test';
import { stubGlobal } from '@/test-setup';
import {
  ambientNow,
  type AmbientTask,
  IDLE_MS,
  onAmbient,
  UNFOCUSED_MS,
} from './ambient';
import { driveAmbientCss } from './ambientCss';
import { mountPlanet } from './planet';

// A hand-turned clock: timers and 60 Hz frames run only inside advance().
let now = 0;
let id = 0;
let jobs = new Map<number, { at: number; fn: () => void }>();
let focused = true;
let hidden = false;
let reduce = false;
let motionListeners = new Set<() => void>();
let stops: (() => void)[] = [];
const spies: { mockRestore(): void }[] = [];

function advance(ms: number) {
  const end = now + ms;
  for (;;) {
    let first: number | undefined;
    for (const [k, j] of jobs)
      if (j.at <= end && (first === undefined || j.at < jobs.get(first)!.at))
        first = k;
    if (first === undefined) break;
    const job = jobs.get(first)!;
    jobs.delete(first);
    now = Math.max(now, job.at);
    job.fn();
  }
  now = end;
}

beforeEach(() => {
  now = 1000;
  jobs = new Map();
  focused = true;
  hidden = false;
  reduce = false;
  motionListeners = new Set();
  stops = [];
  const add = (fn: () => void, at: number) => {
    jobs.set(++id, { at, fn });
    return id;
  };
  const drop = (k: number) => void jobs.delete(k);
  stubGlobal('setTimeout', (fn: () => void, ms = 0) => add(fn, now + ms));
  stubGlobal('clearTimeout', drop);
  stubGlobal('requestAnimationFrame', (fn: (t: number) => void) => {
    const at = (Math.floor(now / (1000 / 60)) + 1) * (1000 / 60);
    return add(() => fn(at), at);
  });
  stubGlobal('cancelAnimationFrame', drop);
  stubGlobal('matchMedia', () => ({
    get matches() {
      return reduce;
    },
    addEventListener: (_: string, fn: () => void) => motionListeners.add(fn),
    removeEventListener: (_: string, fn: () => void) =>
      motionListeners.delete(fn),
  }));
  spies.push(
    spyOn(performance, 'now').mockImplementation(() => now),
    spyOn(document, 'hasFocus').mockImplementation(() => focused),
  );
  Object.defineProperty(document, 'hidden', {
    configurable: true,
    get: () => hidden,
  });
});

afterEach(() => {
  for (const stop of stops) stop();
  for (const s of spies.splice(0)) s.mockRestore();
  Reflect.deleteProperty(document, 'hidden');
});

function task(every: number, more: Partial<AmbientTask> = {}) {
  const t = { runs: 0, ms: 0 };
  const stop = onAmbient({
    every: () => every,
    run(ms) {
      t.runs++;
      t.ms += ms;
    },
    ...more,
  });
  stops.push(stop);
  return Object.assign(t, { stop });
}
const blur = () => {
  focused = false;
  window.dispatchEvent(new Event('blur'));
};
const focus = () => {
  focused = true;
  window.dispatchEvent(new Event('focus'));
};
const hide = (h: boolean) => {
  hidden = h;
  document.dispatchEvent(new Event('visibilitychange'));
};
const move = (x: number) =>
  window.dispatchEvent(new MouseEvent('pointermove', { screenX: x }));

it('gives each task the frames it asks for, not every refresh', () => {
  const orbit = task(1000 / 30);
  const twinkle = task(100);
  advance(10_000);
  expect(orbit.runs).toBeGreaterThan(270);
  expect(orbit.runs).toBeLessThan(310);
  expect(twinkle.runs).toBeGreaterThan(90);
  expect(twinkle.runs).toBeLessThan(105);
  // Only the ease-in at the start is missing.
  expect(orbit.ms).toBeGreaterThan(9_700);
});

it('comes to rest on blur and goes on from there on focus', () => {
  const t = task(33.4);
  advance(5_000);
  blur();
  const before = ambientNow();
  advance(2_000);
  // It eases out rather than stopping dead.
  const rested = ambientNow();
  expect(rested - before).toBeGreaterThan(200);
  expect(rested - before).toBeLessThan(900);
  expect(jobs.size).toBe(0);
  const runs = t.runs;
  advance(600_000);
  expect(t.runs).toBe(runs);
  focus();
  advance(100);
  expect(t.runs).toBeGreaterThan(runs);
  expect(ambientNow() - rested).toBeLessThan(100);
});

it('rests after a minute without input, and any real input wakes it', () => {
  task(33.4);
  move(1);
  advance(IDLE_MS - 1_000);
  document.body.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true }));
  advance(IDLE_MS - 1_000);
  expect(jobs.size).toBeGreaterThan(0);
  advance(5_000);
  expect(jobs.size).toBe(0);
  // The page moving under a still pointer is not input.
  move(1);
  expect(jobs.size).toBe(0);
  const rested = ambientNow();
  move(2);
  advance(1_000);
  expect(ambientNow()).toBeGreaterThan(rested + 700);
});

it('wakes only briefly for input in a window without focus', () => {
  focused = false;
  task(33.4);
  expect(jobs.size).toBe(0);
  move(10);
  advance(1_000);
  expect(jobs.size).toBeGreaterThan(0);
  advance(UNFOCUSED_MS + 1_000);
  expect(jobs.size).toBe(0);
});

it('keeps going when focus only moves into an embedded frame', () => {
  task(33.4);
  advance(500);
  window.dispatchEvent(new Event('blur'));
  advance(5_000);
  expect(jobs.size).toBeGreaterThan(0);
});

it('stops everything at once while hidden, and shows up without a jump', () => {
  const t = task(33.4);
  const work = task(33.4, { always: () => true });
  advance(3_000);
  hide(true);
  expect(jobs.size).toBe(0);
  const at = ambientNow();
  const worked = work.ms;
  advance(100_000);
  hide(false);
  advance(200);
  expect(ambientNow() - at).toBeLessThan(200);
  expect(work.ms - worked).toBeLessThan(250);
  expect(t.runs).toBeGreaterThan(0);
});

it('never rests work in progress while the page is visible', () => {
  const idle = task(33.4);
  const work = task(33.4, { always: () => true });
  blur();
  advance(IDLE_MS * 2);
  const { runs, ms } = work;
  const rested = idle.runs;
  advance(10_000);
  expect(work.runs - runs).toBeGreaterThan(270);
  expect(work.ms - ms).toBeGreaterThan(9_900);
  expect(idle.runs).toBe(rested);
});

it('follows prefers-reduced-motion, also when it changes', () => {
  reduce = true;
  const t = task(33.4, { always: () => true });
  advance(5_000);
  expect(t.runs).toBe(0);
  reduce = false;
  for (const fn of motionListeners) fn();
  advance(1_000);
  expect(t.runs).toBeGreaterThan(20);
  reduce = true;
  for (const fn of motionListeners) fn();
  const { runs } = t;
  advance(5_000);
  expect(t.runs).toBe(runs);
});

it('leaves no listener, timer or frame behind', () => {
  const live = new Map<string, number>();
  const count = (target: EventTarget) => {
    const add = target.addEventListener.bind(target);
    const remove = target.removeEventListener.bind(target);
    const bump = (type: string, by: number) =>
      live.set(type, (live.get(type) ?? 0) + by);
    spies.push(
      spyOn(target, 'addEventListener').mockImplementation(((
        ...a: Parameters<typeof add>
      ) => {
        bump(a[0], 1);
        add(...a);
      }) as typeof add),
      spyOn(target, 'removeEventListener').mockImplementation(((
        ...a: Parameters<typeof remove>
      ) => {
        bump(a[0], -1);
        remove(...a);
      }) as typeof remove),
    );
  };
  count(window);
  count(document);
  for (let i = 0; i < 3; i++) {
    const a = task(33.4);
    const b = task(100);
    advance(300);
    a.stop();
    a.stop();
    b.stop();
  }
  expect(live.size).toBeGreaterThan(5);
  expect([...live.values()].every((n) => n === 0)).toBe(true);
  expect(motionListeners.size).toBe(0);
  expect(jobs.size).toBe(0);
});

function canvas() {
  const el = document.createElement('canvas');
  let drawn = 0;
  el.getContext = (() => ({
    createImageData: (w: number, h: number) => ({
      data: new Uint8ClampedArray(w * h * 4),
    }),
    putImageData: () => void drawn++,
  })) as unknown as typeof el.getContext;
  document.body.append(el);
  return { el, drawn: () => drawn };
}

it('draws a planet mounted while motion rests, and turns a working one', () => {
  // Everything counts as on screen at once.
  stubGlobal('IntersectionObserver', undefined);
  focused = false;
  const quiet = canvas();
  const p = mountPlanet(quiet.el, { name: 'creator' });
  stops.push(p.unmount);
  advance(1_000);
  expect(quiet.el.dataset.ready).toBe('');
  const first = quiet.drawn();
  expect(first).toBeGreaterThan(0);
  advance(60_000);
  expect(quiet.drawn()).toBe(first);
  // A change is still drawn, once.
  p.update({ name: 'creator', still: true });
  advance(1_000);
  expect(quiet.drawn()).toBe(first + 1);

  const busy = canvas();
  const w = mountPlanet(busy.el, { name: 'creator', active: true });
  advance(10_000);
  expect(busy.drawn()).toBeGreaterThan(20);
  w.unmount();
  const last = busy.drawn();
  advance(10_000);
  expect(busy.drawn()).toBe(last);
});

it('steps ambient CSS animations and leaves all others alone', () => {
  stops.push(driveAmbientCss());
  const el = document.createElement('div');
  document.body.append(el);
  const make = (animationName: string) => ({
    animationName,
    currentTime: 500,
    playState: 'running',
    pause() {
      this.playState = 'paused';
    },
    effect: {
      target: el,
      pseudoElement: null,
      getComputedTiming: () => ({ duration: 9000 }),
    },
  });
  const twinkle = make('twinkle');
  const spin = make('spin');
  el.getAnimations = () => [twinkle, spin] as unknown as Animation[];
  for (const a of [twinkle, spin]) {
    const e = new Event('animationstart', { bubbles: true });
    Object.assign(e, { animationName: a.animationName, pseudoElement: '' });
    el.dispatchEvent(e);
  }
  advance(5_000);
  expect(spin).toMatchObject({ playState: 'running', currentTime: 500 });
  expect(twinkle.playState).toBe('paused');
  expect(twinkle.currentTime).toBeGreaterThan(5_000);
  // Gone from the page: dropped with the next frame.
  el.remove();
  advance(200);
  expect(jobs.size).toBe(0);
});
