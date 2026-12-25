import { onAmbient } from './ambient';

/** Steps the endless ambient CSS animations (space.css) on the ambient clock.
 * Left to the browser they run at every screen refresh, which costs far more
 * than their slow motion is worth. Each is taken over as it starts, so it
 * keeps its keyframes, phase and duration from the stylesheet. */

const FAST = 1000 / 60;
/** An orbiting body moves less than a device pixel per frame at this rate. */
const ORBIT = 1000 / 30;
/** Opacity changes by under 1% per frame at this rate. */
const TWINKLE = 100;

/** The shooting star is only in the sky for the first 6% of its cycle. */
function untilStar(time: number, cycle: number) {
  const at = time % cycle;
  return at < cycle * 0.07 ? FAST : Math.max(FAST, cycle - at);
}

const driven = new WeakSet<Animation>();

function drive(animation: Animation, name: string, el: Element) {
  if (driven.has(animation)) return;
  driven.add(animation);
  const cycle = Number(animation.effect?.getComputedTiming().duration) || 1;
  let time = Number(animation.currentTime) || 0;
  animation.pause();
  const orbit = name.startsWith('orb-');
  // The moon of a working thread is a sign of work, not decoration.
  const orb = orbit ? el.closest('.planet-moons .orb') : null;
  const working = () => !!orb?.querySelector('.lit');
  onAmbient({
    every: () =>
      orbit
        ? working()
          ? FAST
          : ORBIT
        : name === 'shoot'
          ? untilStar(time, cycle)
          : TWINKLE,
    always: working,
    alive: () => el.isConnected && animation.playState !== 'idle',
    run(ms) {
      if (!ms || (orbit && el.closest('.paused'))) return;
      time += ms;
      animation.currentTime = time;
    },
  });
}

const AMBIENT = new Set(['twinkle', 'shoot', 'orb-x', 'orb-y', 'orb-depth']);

/** Takes over ambient animations as they start; returns how to stop that. */
export function driveAmbientCss(root: Document = document) {
  const onStart = (e: AnimationEvent) => {
    const el = e.target;
    if (!AMBIENT.has(e.animationName) || !(el instanceof Element)) return;
    for (const a of el.getAnimations?.({ subtree: !!e.pseudoElement }) ?? []) {
      const effect = a.effect as KeyframeEffect | null;
      if (
        (a as CSSAnimation).animationName === e.animationName &&
        effect?.target === el &&
        (effect.pseudoElement ?? '') === e.pseudoElement
      )
        drive(a, e.animationName, el);
    }
  };
  root.addEventListener('animationstart', onStart);
  return () => root.removeEventListener('animationstart', onStart);
}
