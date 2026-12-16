/** A night sky without a grid: stars scattered at random (always the same
 * random), most of them faint specks, a few bright, some tinted, many gathered
 * along a soft diagonal band like a far-off galaxy. Drawn once as SVG tiles
 * large enough that the repeat never shows, and set as CSS variables that the
 * `.starfield` class paints. */

function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

type Palette = { star: string; cool: string; warm: string; gain: number };

const DARK: Palette = {
  star: '#ffffff',
  cool: '#cfdcff',
  warm: '#ffe1c2',
  gain: 1,
};
const INK: Palette = {
  star: '#2b2e3a',
  cool: '#34437a',
  warm: '#7a4b2b',
  gain: 0.55,
};

function sky(
  seed: number,
  w: number,
  h: number,
  count: number,
  bright: number,
  p: Palette,
  floor = 0,
) {
  const rand = rng(seed);
  const gauss = () => (rand() + rand() + rand() - 1.5) / 1.5;
  let out = '';
  for (let i = 0; i < count; i++) {
    let x: number;
    let y: number;
    if (rand() < 0.38) {
      // Along the band: a diagonal from bottom left to top right.
      const t = rand();
      x = t * w;
      y = h * (0.85 - 0.7 * t) + gauss() * h * 0.12;
    } else {
      x = rand() * w;
      y = rand() * h;
    }
    y = ((y % h) + h) % h;
    // Mostly specks; brightness rises steeply for the few big ones.
    const m = floor + Math.pow(rand(), 5) * bright;
    const r = 0.35 + m * 1.25;
    const o = Math.min(1, (0.18 + rand() * 0.3 + m * 0.6) * p.gain);
    const tint = rand();
    const fill = tint < 0.08 ? p.cool : tint < 0.13 ? p.warm : p.star;
    out += `<circle cx="${x.toFixed(1)}" cy="${y.toFixed(1)}" r="${r.toFixed(2)}" fill="${fill}" fill-opacity="${o.toFixed(2)}"/>`;
  }
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}">${out}</svg>`;
  return `url("data:image/svg+xml,${encodeURIComponent(svg)}")`;
}

export function installStarfield(root: HTMLElement = document.documentElement) {
  root.style.setProperty('--stars-dark', sky(7, 1500, 1100, 300, 1, DARK));
  root.style.setProperty('--stars-ink', sky(7, 1500, 1100, 300, 1, INK));
  // Fewer, brighter stars on another tile size: these twinkle.
  root.style.setProperty(
    '--glints-dark',
    sky(23, 1900, 1300, 24, 0.8, DARK, 0.45),
  );
  root.style.setProperty(
    '--glints-ink',
    sky(23, 1900, 1300, 24, 0.8, INK, 0.45),
  );
}
