/** One clock for all ambient motion: turning planets, orbits, the sun, the
 * twinkling sky. Nothing here moves fast, so each task says how often it needs
 * a frame, and due tasks share frames instead of keeping the browser drawing
 * at every screen refresh.
 *
 * The clock eases to a stop when nobody is looking (the window loses focus, or
 * goes a minute without input) and goes on from there at the next input.
 * Motion that means something (an agent at work) sets `always` and only stops
 * while the page is hidden or motion is reduced. While stopped, no timer or
 * frame is left running. */

export type AmbientTask = {
  /** Milliseconds between frames that still look smooth. */
  every: () => number;
  /** Advances by `ms` of this task's own time. */
  run: (ms: number) => void;
  /** Shows work in progress: keeps going while ambient motion rests. */
  always?: () => boolean;
  /** Checked before any due task runs; false drops the task. */
  alive?: () => boolean;
};

/** Without input for this long, ambient motion comes to rest. */
export const IDLE_MS = 60_000;
/** The same for a window that has no focus but is hovered or scrolled. */
export const UNFOCUSED_MS = 5_000;
const EASE_OUT_MS = 900;
const EASE_IN_MS = 250;
/** Frames fall on multiples of this, so that tasks meet in the same ones. */
const SLOT = 1000 / 60;

type Entry = { task: AmbientTask; slot: number; clock: number; real: number };

const tasks = new Set<Entry>();
let raf = 0;
let timer: ReturnType<typeof setTimeout> | undefined;
let idleTimer: ReturnType<typeof setTimeout> | undefined;
let awake = false;
let lastInput = 0;
let pointer = '';
/** Speed of the ambient clock, 0 to 1. */
let rate = 0;
let clock = 0;
let real = 0;
let last = 0;
let slot = 0;
let origin = 0;
let motion: MediaQueryList | undefined;

/** Ambient time in milliseconds; stands still while motion rests. */
export const ambientNow = () => clock;

const reduced = () => motion?.matches ?? false;
const patience = () => (document.hasFocus() ? IDLE_MS : UNFOCUSED_MS);
const moves = (e: Entry) => awake || rate > 0 || !!e.task.always?.();

/** A task's interval in slots: even, so that tasks share frames; slow ones
 * (from 300 ms) in steps of 100 ms. */
function stride(e: Entry) {
  const n = Math.floor(e.task.every() / SLOT + 0.01);
  return n < 2 ? 1 : n - (n % (n < 18 ? 2 : 6));
}

function schedule() {
  if (raf || document.hidden || reduced()) return;
  let next = Infinity;
  for (const e of tasks) {
    if (!moves(e)) continue;
    const n = stride(e);
    next = Math.min(next, (Math.floor(e.slot / n) + 1) * n);
  }
  clearTimeout(timer);
  timer = undefined;
  if (next === Infinity) {
    last = 0;
    return;
  }
  // Wake a little early, to catch the refresh that falls on the slot.
  const wait = last ? origin + next * SLOT - performance.now() - 5 : 0;
  if (wait < 4) raf = requestAnimationFrame(frame);
  else
    timer = setTimeout(() => {
      timer = undefined;
      raf = requestAnimationFrame(frame);
    }, wait);
}

function frame() {
  raf = 0;
  // Not the frame's own timestamp: a frame asked for between two refreshes
  // may carry the time of the one before.
  const now = performance.now();
  const ms = last ? Math.min(1000, Math.max(0, now - last)) : 0;
  slot = last ? Math.max(slot, Math.round((now - origin) / SLOT)) : slot + 1;
  // Late frames shift the slots, which keeps them in step with the display.
  const start = now - slot * SLOT;
  origin = last ? Math.max(origin, start) : start;
  last = now;
  const from = rate;
  rate = awake
    ? Math.min(1, rate + ms / EASE_IN_MS)
    : Math.max(0, rate - ms / EASE_OUT_MS);
  clock += (ms * (from + rate)) / 2;
  real += ms;
  const due: Entry[] = [];
  for (const e of tasks) {
    const n = stride(e);
    if (Math.floor(slot / n) === Math.floor(e.slot / n)) continue;
    e.slot = slot;
    if (from > 0 || moves(e)) due.push(e);
  }
  // Ask first, then write: asking after a write would recalculate styles.
  for (const e of due) if (e.task.alive?.() === false) tasks.delete(e);
  for (const e of due) {
    if (!tasks.has(e)) continue;
    const dt = e.task.always?.() ? real - e.real : clock - e.clock;
    e.clock = clock;
    e.real = real;
    e.task.run(dt);
  }
  if (tasks.size) schedule();
  else uninstall();
}

/** Something changed: plan anew, from now if the clock stood still. */
function replan() {
  if (document.hidden || reduced()) {
    halt();
    return;
  }
  schedule();
}

function halt() {
  if (raf) cancelAnimationFrame(raf);
  clearTimeout(timer);
  raf = 0;
  timer = undefined;
  last = 0;
  rate = 0;
}

function rest() {
  clearTimeout(idleTimer);
  idleTimer = undefined;
  awake = false;
  replan();
}

function checkIdle() {
  const left = lastInput + patience() - performance.now();
  if (left <= 0) rest();
  else idleTimer = setTimeout(checkIdle, left);
}

function onInput() {
  lastInput = performance.now();
  if (awake || document.hidden) return;
  awake = true;
  clearTimeout(idleTimer);
  idleTimer = setTimeout(checkIdle, patience());
  replan();
}

function onPointerMove(e: Event) {
  // Browsers also report moves when the page moves under a still pointer.
  const { screenX, screenY } = e as PointerEvent;
  const at = `${screenX},${screenY}`;
  if (at === pointer) return;
  pointer = at;
  onInput();
}

function onBlur() {
  // Focus moving into an embedded frame is not leaving the window.
  if (!document.hasFocus()) rest();
}

function onVisibility() {
  if (document.hidden) rest();
  else if (document.hasFocus()) onInput();
  else replan();
}

const INPUTS = ['pointerdown', 'keydown', 'wheel', 'touchmove'];
const PASSIVE = { capture: true, passive: true };

function install() {
  if (typeof matchMedia === 'function')
    motion = matchMedia('(prefers-reduced-motion: reduce)');
  motion?.addEventListener?.('change', replan);
  for (const type of INPUTS) window.addEventListener(type, onInput, PASSIVE);
  window.addEventListener('pointermove', onPointerMove, PASSIVE);
  window.addEventListener('focus', onInput);
  window.addEventListener('blur', onBlur);
  document.addEventListener('visibilitychange', onVisibility);
  if (document.hasFocus()) onInput();
}

function uninstall() {
  halt();
  clearTimeout(idleTimer);
  idleTimer = undefined;
  awake = false;
  motion?.removeEventListener?.('change', replan);
  for (const type of INPUTS) window.removeEventListener(type, onInput, PASSIVE);
  window.removeEventListener('pointermove', onPointerMove, PASSIVE);
  window.removeEventListener('focus', onInput);
  window.removeEventListener('blur', onBlur);
  document.removeEventListener('visibilitychange', onVisibility);
}

/** Runs a task on the ambient clock until the returned function is called. */
export function onAmbient(task: AmbientTask): () => void {
  if (typeof requestAnimationFrame !== 'function') return () => {};
  const entry: Entry = { task, slot, clock, real };
  tasks.add(entry);
  if (tasks.size === 1) install();
  replan();
  return () => {
    if (tasks.delete(entry) && !tasks.size) uninstall();
  };
}

/** Call when a task's `every` or `always` changed. */
export const ambientChanged = () => {
  if (tasks.size) replan();
};
