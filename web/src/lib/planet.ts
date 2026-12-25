/**
 * Agent planets, generated from the agent's name: same name, same world, in
 * every size, theme and place.
 *
 *   name ─hash→ palette (blobFor: 3 oklch colors) + kind + seeds
 *        → texture(): an equirectangular map (2:1, seamless east–west), which
 *          a WebGL sphere can wrap as-is
 *        → a canvas: orthographic projection onto a sphere lit from the upper
 *          left, turned by shifting the map's longitude
 *
 * The ambient clock (lib/ambient.ts) turns every mounted planet, each only as
 * often as its turning moves a pixel, and only while it is on screen. Textures
 * are built one per idle slot and cached per name and theme.
 */
import { ambientChanged, ambientNow, onAmbient } from './ambient';

// ------------------------------------------------------------- identity

function hash(s: string): number {
  let h = 2166136261;
  for (const c of s) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return h >>> 0;
}

/** Small seeded PRNG (mulberry32), so a name always draws the same planet. */
export function rng(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** Stable 0–1 numbers from a name, so each planet keeps its character. */
export function seeded(name: string, salt = 0) {
  let h = 2166136261 ^ salt;
  for (const c of name) h = Math.imul(h ^ (c.codePointAt(0) ?? 0), 16777619);
  return (h >>> 0) / 4294967296;
}

/** Like `seeded`, but every bit of the name moves every bit of the result
 * (murmur3's finalizer), so names that differ only at the end (worker-1,
 * worker-2) still get unrelated planets. */
export function mixed(name: string, salt = 0) {
  let h = Math.floor(seeded(name, salt) * 4294967296);
  h = Math.imul(h ^ (h >>> 16), 0x85ebca6b);
  h = Math.imul(h ^ (h >>> 13), 0xc2b2ae35);
  return ((h ^ (h >>> 16)) >>> 0) / 4294967296;
}

export type BlobColor = {
  /** Lightness offset from the theme's --blob-l. */
  dl: number;
  chroma: number;
  hue: number;
};

export type AgentBlob = {
  /** Base color, then two that go with it. */
  colors: [BlobColor, BlobColor, BlobColor];
};

const round = (n: number) => Math.round(n * 100) / 100;

/** Hue offsets of the second and third color: analogous, split-complementary
 * or triadic, so some agents are calm and some are bright. */
const SCHEMES: [number, number][] = [
  [40, 80],
  [-45, 45],
  [150, 210],
  [120, 240],
  [60, -60],
];

/** An agent's colors, from its name: the same name always gets the same
 * three, which its planet and everything tinted after it are drawn in. */
export function blobFor(name: string): AgentBlob {
  const rand = rng(hash(name));
  const between = (lo: number, hi: number) => lo + rand() * (hi - lo);

  // Skip the draws that once shaped the old blob outline (a count, a turn and
  // two per point), so every agent keeps the colors it always had.
  const skip = 1 + 2 * (5 + Math.floor(rand() * 3));
  for (let i = 0; i < skip; i++) rand();

  const hue = Math.floor(rand() * 360);
  const [o1, o2] = SCHEMES[Math.floor(rand() * SCHEMES.length)];
  const color = (h: number): BlobColor => ({
    dl: round(between(-0.07, 0.07)),
    chroma: round(between(0.13, 0.19)),
    hue: ((Math.round(h + between(-12, 12)) % 360) + 360) % 360,
  });
  rand(); // Once the angle of the blob's color spots; kept for the same reason.

  return {
    colors: [color(hue), color(hue + o1), color(hue + o2)],
  };
}

// ---------------------------------------------------------------- kinds

export type PlanetKind =
  'gas' | 'ringed' | 'terra' | 'desert' | 'moon' | 'ice' | 'ocean' | 'lava';

const KINDS: [PlanetKind, number][] = [
  ['gas', 0.3],
  ['ringed', 0.38],
  ['terra', 0.52],
  ['desert', 0.64],
  ['moon', 0.74],
  ['ice', 0.86],
  ['ocean', 0.94],
  ['lava', 1],
];

/** What kind of world a name makes. Ringed giants are gas giants that Home
 * draws with rings. */
export function kindFor(name: string): PlanetKind {
  const k = mixed(name, 17);
  for (const [kind, upto] of KINDS) if (k < upto) return kind;
  return 'gas';
}

// ---------------------------------------------------------------- color

export type Theme = 'dark' | 'light';
type RGB = [number, number, number];

/** --blob-l: the middle lightness of an agent's colors. */
const BLOB_L: Record<Theme, number> = { dark: 0.72, light: 0.7 };

function oklchToRgb(L: number, C: number, H: number): RGB {
  const h = (H * Math.PI) / 180;
  const a = C * Math.cos(h);
  const b = C * Math.sin(h);
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const lin = [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
  return lin.map((x) => {
    x = Math.max(0, Math.min(1, x));
    return 255 * (x <= 0.0031308 ? 12.92 * x : 1.055 * x ** (1 / 2.4) - 0.055);
  }) as RGB;
}

// ---------------------------------------------------------------- noise

/** Seeded 3D value noise with fBm, sampled on the sphere so maps are seamless. */
function makeNoise(seed: number) {
  const r = rng(seed);
  const perm = Array.from({ length: 256 }, (_, i) => i);
  for (let i = 255; i > 0; i--) {
    const j = Math.floor(r() * (i + 1));
    [perm[i], perm[j]] = [perm[j], perm[i]];
  }
  const p = new Uint8Array(512);
  for (let i = 0; i < 512; i++) p[i] = perm[i & 255];
  const v = new Float32Array(256);
  for (let i = 0; i < 256; i++) v[i] = r();
  const fade = (t: number) => t * t * (3 - 2 * t);
  const lerp = (a: number, b: number, t: number) => a + (b - a) * t;
  const n3 = (x: number, y: number, z: number) => {
    const X = Math.floor(x);
    const Y = Math.floor(y);
    const Z = Math.floor(z);
    const xf = fade(x - X);
    const yf = fade(y - Y);
    const zf = fade(z - Z);
    const h = (i: number, j: number, k: number) =>
      v[p[p[p[(X + i) & 255] + ((Y + j) & 255)] + ((Z + k) & 255)]];
    return lerp(
      lerp(
        lerp(h(0, 0, 0), h(1, 0, 0), xf),
        lerp(h(0, 1, 0), h(1, 1, 0), xf),
        yf,
      ),
      lerp(
        lerp(h(0, 0, 1), h(1, 0, 1), xf),
        lerp(h(0, 1, 1), h(1, 1, 1), xf),
        yf,
      ),
      zf,
    );
  };
  return (x: number, y: number, z: number, oct = 4) => {
    let s = 0;
    let a = 0.5;
    let f = 1;
    let n = 0;
    for (let o = 0; o < oct; o++) {
      s += a * n3(x * f + 17.3 * o, y * f, z * f);
      n += a;
      a *= 0.5;
      f *= 2.03;
    }
    return s / n;
  };
}

const mix = (a: RGB, b: RGB, t: number): RGB => [
  a[0] + (b[0] - a[0]) * t,
  a[1] + (b[1] - a[1]) * t,
  a[2] + (b[2] - a[2]) * t,
];
const clamp01 = (x: number) => (x < 0 ? 0 : x > 1 ? 1 : x);
const smooth = (e0: number, e1: number, x: number) => {
  const t = clamp01((x - e0) / (e1 - e0));
  return t * t * (3 - 2 * t);
};

// -------------------------------------------------------------- texture

/** Width and height of every planet map (equirectangular, 2:1). */
export const TW = 256;
export const TH = 128;

export type PlanetTexture = {
  kind: PlanetKind;
  /** Surface color, RGB 0–255 per texel. */
  rgb: Uint8ClampedArray;
  /** East and south slopes for directional relief on solid surfaces. */
  slopes: Int8Array | null;
  /** Cloud cover 0–1 per texel (a layer that turns faster). */
  cloud: Float32Array;
  /** Emitted light (lava), RGB added on the night side too. */
  glow: Uint8ClampedArray | null;
  /** 1 where the surface is water (gets a glint). */
  water: Uint8Array;
  /** Atmosphere rim color, or null for airless worlds. */
  atmo: RGB | null;
  /** Ring band colors, for ringed giants. */
  ring: RGB[] | null;
  /** Axial tilt in radians. */
  tilt: number;
  /** Seconds per turn at rest. */
  period: number;
  /** Starting longitude, 0–1. */
  phase: number;
};

/** Central differences, with longitude wrapped and latitude clamped.
 * Store slopes in signed bytes so the cached maps stay small. */
function slopesFor(height: Float32Array) {
  const slopes = new Int8Array(TW * TH * 2);
  const pack = (delta: number) =>
    Math.round(Math.max(-127, Math.min(127, delta * 64)));
  for (let y = 0; y < TH; y++) {
    const row = y * TW;
    for (let x = 0; x < TW; x++) {
      const i = row + x;
      slopes[i * 2] = pack(
        height[row + ((x + 1) % TW)] - height[row + ((x + TW - 1) % TW)],
      );
      slopes[i * 2 + 1] = pack(
        height[y === TH - 1 ? i : i + TW] - height[y === 0 ? i : i - TW],
      );
    }
  }
  return slopes;
}

const cache = new Map<string, PlanetTexture>();

/** The planet's map, built once per name and theme. */
export function texture(name: string, theme: Theme = 'dark'): PlanetTexture {
  const key = `${theme}\u0000${name}`;
  const hit = cache.get(key);
  if (hit) return hit;
  const kind = kindFor(name);
  const cols = blobFor(name).colors;
  const base = BLOB_L[theme];
  const T = (i: number, dl = 0, cm = 1) => {
    const c = cols[i];
    return oklchToRgb(
      Math.max(0.05, Math.min(0.98, base + c.dl + dl)),
      c.chroma * cm,
      c.hue,
    );
  };
  const seed = Math.floor(mixed(name, 29) * 2 ** 32);
  const r = rng(seed);
  const fbm = makeNoise(seed);
  const fbm2 = makeNoise(seed ^ 0x9e3779b9);
  const giant = kind === 'gas' || kind === 'ringed';
  const height = giant ? null : new Float32Array(TW * TH);
  const rgb = new Uint8ClampedArray(TW * TH * 3);
  const cloud = new Float32Array(TW * TH);
  const glow = kind === 'lava' ? new Uint8ClampedArray(TW * TH * 3) : null;
  const water = new Uint8Array(TW * TH);

  // Features, placed in (lon, lat) and turned into unit vectors once.
  const nCr =
    kind === 'moon' ? 34 : kind === 'desert' ? 16 : kind === 'ice' ? 6 : 0;
  const craters: [number, number, number, number][] = [];
  for (let i = 0; i < nCr; i++) {
    const lon = r() * Math.PI * 2;
    const lat = (r() * 2 - 1) * 1.2;
    const cr = 0.028 + r() ** 2 * 0.16;
    craters.push([
      Math.cos(lat) * Math.cos(lon),
      Math.sin(lat),
      Math.cos(lat) * Math.sin(lon),
      cr,
    ]);
  }
  const storm = [
    r() * Math.PI * 2,
    -(0.25 + r() * 0.45),
    0.16 + r() * 0.1,
    0.08 + r() * 0.05,
  ];
  const bandF = 7 + r() * 9;
  const bandPh = r() * 6;
  const warp = 0.09 + r() * 0.13;
  const sea = 0.47 + r() * 0.08;
  const capLat = 1.05 + r() * 0.3;
  const lavaHue = mixed(name, 61);
  const C = {
    base: T(0, -0.02, 0.85),
    shadow: T(0, -0.31, 0.68),
    light: T(0, 0.15, 0.42),
    accent: T(1, -0.14, 0.64),
    pale: T(2, 0.12, 0.34),
    grey: T(0, -0.04, 0.17),
    greyD: T(0, -0.29, 0.13),
    deep: T(1, -0.39, 0.65),
    shelf: T(1, -0.09, 0.84),
    ice: mix(T(0, 0.12, 0.32), [155, 204, 244], 0.45),
    snow: [238, 245, 255] as RGB,
    rock: T(0, -0.54, 0.25),
    rockL: T(0, -0.32, 0.37),
    magma: oklchToRgb(0.68, 0.19, 28 + lavaHue * 40),
    magmaHot: oklchToRgb(0.9, 0.12, 75 + lavaHue * 20),
  };

  for (let y = 0; y < TH; y++) {
    const lat = (0.5 - (y + 0.5) / TH) * Math.PI;
    const cl = Math.cos(lat);
    const py = Math.sin(lat);
    for (let x = 0; x < TW; x++) {
      const lon = ((x + 0.5) / TW) * Math.PI * 2;
      const px = cl * Math.cos(lon);
      const pz = cl * Math.sin(lon);
      const i = y * TW + x;
      let col: RGB;
      let elevation = 0;
      let g: RGB | null = null;
      const grain = fbm(px * 19, py * 19, pz * 19, 2) - 0.5;
      if (giant) {
        // Turbulent belts with thinner, faster streams between them. Bend
        // the flow around the storm, including where it straddles the seam.
        const dx = Math.sin(lon - storm[0]) / storm[2];
        const dy = (lat - storm[1]) / storm[3];
        const radius =
          Math.cos(lon - storm[0]) > 0 ? Math.sqrt(dx * dx + dy * dy) : 3;
        const swirl = smooth(2.4, 0, radius) * 4;
        const jet =
          py + (dx * Math.sin(swirl) + dy * (Math.cos(swirl) - 1)) * storm[3];
        const w = fbm(px * 3, jet * 6, pz * 3) - 0.5;
        const flow = jet + w * warp;
        const wisps = fbm2(px * 4, flow * 38, pz * 4, 3);
        const band = flow * bandF + bandPh;
        const belt =
          Math.sin(band) * 0.28 + Math.sin(band * 2.4) * 0.12 + wisps;
        col = mix(C.shadow, C.base, smooth(0, 0.58, belt));
        col = mix(col, C.pale, smooth(0.52, 1, belt) * 0.85);
        col = mix(col, C.accent, smooth(0.35, 0.75, wisps) * 0.4);
        if (radius < 1.3) {
          const eye = radius + w * 0.35;
          col = mix(col, C.light, smooth(1.3, 0.9, eye));
          col = mix(col, C.accent, smooth(1, 0.45, eye));
        }
        cloud[i] = smooth(0.53, 0.82, fbm2(px * 5, py * 46, pz * 5, 3)) * 0.32;
      } else if (kind === 'terra' || kind === 'ocean') {
        const h = fbm(px * 1.7, py * 1.7, pz * 1.7, 5);
        const lvl = kind === 'ocean' ? sea + 0.12 : sea;
        if (h < lvl) {
          col = mix(C.deep, C.shelf, smooth(lvl - 0.16, lvl, h));
          water[i] = 1;
        } else {
          const e = smooth(lvl, lvl + 0.22, h);
          col = mix(C.base, C.shadow, e);
          col = mix(col, C.light, smooth(0.68, 1, e + grain));
          elevation = (h - lvl) * 5 + grain * 0.35;
        }
        const cap = capLat + (fbm2(px * 3, py * 3, pz * 3, 3) - 0.5) * 0.35;
        if (Math.abs(lat) > cap) {
          col = C.snow;
          water[i] = 0;
        }
      } else if (kind === 'desert') {
        const basin = fbm2(px * 1.4, py * 1.4, pz * 1.4, 4);
        const ridges = Math.abs(fbm(px * 4, py * 4, pz * 4) - 0.5);
        col = mix(C.shadow, C.base, smooth(0.26, 0.62, basin));
        col = mix(col, C.accent, smooth(0.47, 0.29, basin) * 0.45);
        col = mix(
          col,
          C.light,
          smooth(0.06, 0.32, ridges + grain * 0.2) * 0.78,
        );
        elevation = basin + ridges * 1.55 + grain * 0.26;
      } else if (kind === 'moon') {
        const m = fbm(px * 1.6, py * 1.6, pz * 1.6, 5);
        const highland = smooth(0.32, 0.65, m);
        col = mix(C.greyD, C.grey, highland);
        elevation = m * 2 + grain * (0.32 + highland * 0.5);
      } else if (kind === 'ice') {
        const m = fbm(px * 2.4, py * 2.4, pz * 2.4, 5);
        const f = Math.abs(fbm2(px * 3.2, py * 3.2, pz * 3.2) - 0.5);
        const rift = smooth(0.12, 0, f);
        col = mix(C.ice, C.snow, smooth(0.3, 0.75, m + grain * 0.28));
        col = mix(col, C.shadow, rift * rift * 0.52);
        elevation = m - rift * 0.16 + grain * 0.22;
      } else {
        // Lava: dark crust, glowing fissures and pools.
        const m = fbm(px * 2, py * 2, pz * 2, 5);
        col = mix(C.rock, C.rockL, smooth(0.25, 0.7, m + grain * 0.5));
        const f = Math.abs(fbm2(px * 2.6, py * 2.6, pz * 2.6) - 0.5);
        const k = Math.max(smooth(0.066, 0, f), smooth(0.62, 0.76, m));
        elevation = m + grain * 0.5 - k * 0.23;
        g = mix(C.magma, C.magmaHot, smooth(0.7, 1, k)).map(
          (v) => v * k,
        ) as RGB;
      }
      for (const [cx, cy, cz, cr] of craters) {
        // Squared chord distance avoids an acos for every crater and texel.
        const d2 = 2 * (1 - px * cx - py * cy - pz * cz);
        if (d2 >= cr * cr * 1.96) continue;
        const d = Math.sqrt(Math.max(0, d2)) / cr;
        const floor = smooth(1, 0.45, d);
        const rim = smooth(0.72, 1, d) * smooth(1.4, 1, d);
        elevation += ((rim * 0.11 - floor * 0.24) * cr * TH) / Math.PI;
        col = mix(mix(col, C.greyD, floor * 0.24), C.snow, rim * 0.24);
      }
      if (height) height[i] = elevation;
      if (
        kind === 'terra' ||
        kind === 'ocean' ||
        kind === 'desert' ||
        kind === 'ice'
      ) {
        // Shear the weather by latitude. The entire cloud map drifts
        // independently of the surface at draw time.
        const wind =
          0.48 * Math.sin(py * 5) +
          (fbm(px * 3, py * 3, pz * 3, 3) - 0.5) * 0.85;
        const wx = cl * Math.cos(lon + wind);
        const wz = cl * Math.sin(lon + wind);
        const vapor = fbm2(wx * 4 + 5, py * 6, wz * 4, 5);
        const dry = kind === 'desert' || kind === 'ice';
        cloud[i] = smooth(dry ? 0.52 : 0.43, 0.74, vapor) * (dry ? 0.54 : 0.94);
      }
      col = mix(col, C.snow, Math.max(0, grain) * (giant ? 0.13 : 0.26));
      rgb[i * 3] = col[0];
      rgb[i * 3 + 1] = col[1];
      rgb[i * 3 + 2] = col[2];
      if (g && glow) {
        glow[i * 3] = g[0];
        glow[i * 3 + 1] = g[1];
        glow[i * 3 + 2] = g[2];
      }
    }
  }
  const t: PlanetTexture = {
    kind,
    rgb,
    slopes: height && slopesFor(height),
    cloud,
    glow,
    water,
    atmo:
      kind === 'moon'
        ? null
        : kind === 'lava'
          ? oklchToRgb(0.7, 0.16, 40)
          : mix(
              C.light,
              [108, 183, 255],
              giant || kind === 'desert' ? 0.24 : 0.66,
            ),
    ring:
      kind === 'ringed'
        ? [T(1, 0.12, 0.6), T(2, 0.04, 0.8), T(0, 0.2, 0.4)]
        : null,
    tilt: (mixed(name, 41) - 0.5) * 0.7,
    period: 70 + mixed(name, 23) * 40,
    phase: mixed(name, 53),
  };
  cache.set(key, t);
  return t;
}

// ------------------------------------------------------------ rendering

/** Light from the upper left, as everywhere in the app. */
const LIGHT = (() => {
  const v = [-0.55, -0.5, 0.67];
  const n = Math.hypot(...v);
  return v.map((x) => x / n);
})();
const HALF = (() => {
  const v = [LIGHT[0], LIGHT[1], LIGHT[2] + 1];
  const n = Math.hypot(...v);
  return v.map((x) => x / n);
})();

/** Seconds per turn while the agent works. */
export const ACTIVE_PERIOD = 12;

export type PlanetOptions = {
  name: string;
  /** Turns briskly while true. */
  active?: boolean;
  /** Stops turning (offline agents). */
  still?: boolean;
};

type Mounted = {
  canvas: HTMLCanvasElement;
  ctx: CanvasRenderingContext2D;
  opts: PlanetOptions;
  theme: Theme | null;
  size: number;
  t: PlanetTexture | null;
  /** Per lit pixel: offset, u, v, daylight, haze, specular, coverage, light east/south. */
  pix: Float32Array | null;
  img: ImageData | null;
  visible: boolean;
  /** Needs drawing once, whether or not it turns. */
  dirty: boolean;
  /** Turns gained by working, on top of the slow drift all planets share. */
  gained: number;
  /** Ambient time of the last step, and how to stop stepping. */
  at: number;
  stop: (() => void) | null;
};

const mounted = new Set<Mounted>();
const pending: Mounted[] = [];
let raf = 0;
let idle = 0;
let watching = false;
let io: IntersectionObserver | null = null;
let ro: ResizeObserver | null = null;
const byCanvas = new WeakMap<Element, Mounted>();

const themeNow = (): Theme =>
  document.documentElement.getAttribute('data-theme') === 'light'
    ? 'light'
    : 'dark';
const reducedMotion = () =>
  typeof matchMedia === 'function' &&
  matchMedia('(prefers-reduced-motion: reduce)').matches;

function measure(m: Mounted) {
  const css = m.canvas.getBoundingClientRect().width || 24;
  // Supersample small avatars so thin bands and clouds survive at 1x.
  const dpr = css < 64 ? 2 : Math.min(2, window.devicePixelRatio || 1);
  const size = Math.max(8, Math.round(css * dpr));
  if (size === m.size) return;
  m.size = size;
  m.canvas.width = size;
  m.canvas.height = size;
  m.pix = null;
}

/** Precomputes where each canvas pixel looks on the map, and its lighting. */
function project(m: Mounted) {
  const t = m.t!;
  const S = m.size;
  const R = S / 2;
  const c = S / 2;
  const ct = Math.cos(t.tilt);
  const st = Math.sin(t.tilt);
  const lx = LIGHT[0] * ct + LIGHT[1] * st;
  const ly = -LIGHT[0] * st + LIGHT[1] * ct;
  const out = new Float32Array(S * S * 9);
  let k = 0;
  for (let y = 0; y < S; y++)
    for (let x = 0; x < S; x++) {
      const dx = (x + 0.5 - c) / R;
      const dy = (y + 0.5 - c) / R;
      const d2 = dx * dx + dy * dy;
      const edge = (1 - Math.sqrt(d2)) * R;
      if (edge < -0.5) continue;
      const nz = Math.sqrt(Math.max(0, 1 - d2));
      const tx = dx * ct + dy * st;
      const ty = -dx * st + dy * ct;
      const lat = Math.asin(Math.max(-1, Math.min(1, -ty)));
      const lon = Math.atan2(tx, nz);
      const lam = dx * LIGHT[0] + dy * LIGHT[1] + nz * LIGHT[2];
      const spec =
        Math.max(0, dx * HALF[0] + dy * HALF[1] + nz * HALF[2]) ** 48;
      // Let twilight fall away gradually at the terminator.
      const day =
        Math.sqrt(clamp01((lam + 0.16) / 1.16)) * smooth(-0.16, 0.12, lam);
      const haze = (1 - nz) ** 1.85 * smooth(-0.45, 0.45, lam);
      // Resolve the light along the tangent plane once. As the planet
      // turns, only the slopes beneath this pixel change.
      const east = lx * Math.cos(lon) - LIGHT[2] * Math.sin(lon);
      const south =
        ly * Math.cos(lat) +
        Math.sin(lat) * (lx * Math.sin(lon) + LIGHT[2] * Math.cos(lon));
      out[k++] = (y * S + x) * 4;
      out[k++] = (lon / (Math.PI * 2) + 0.5) * TW - 0.5;
      out[k++] = Math.max(
        0,
        Math.min(TH - 1, (0.5 - lat / Math.PI) * TH - 0.5),
      );
      out[k++] = day;
      out[k++] = haze;
      out[k++] = spec;
      out[k++] = clamp01(edge + 0.5);
      out[k++] = east;
      out[k++] = south;
    }
  m.pix = out.subarray(0, k);
  m.img = m.ctx.createImageData(S, S);
}

function periodOf(m: Mounted) {
  return m.opts.active ? ACTIVE_PERIOD : m.t!.period;
}

/** Bilinear filtering at texel centers. i and j are the left and right
 * texels (wrapped at the seam), down is zero on the last row. */
function sample(
  map: ArrayLike<number>,
  i: number,
  j: number,
  down: number,
  x: number,
  y: number,
) {
  const top = map[i] + x * (map[j] - map[i]);
  const bottom = map[i + down] + x * (map[j + down] - map[i + down]);
  return top + y * (bottom - top);
}

// A shared tile of fine detail for close-ups, where a single map texel
// spans several screen pixels. Wrap both axes and move with the surface.
const detail = (() => {
  const rand = rng(1729);
  return Float32Array.from({ length: TW * TH }, () => rand() - 0.5);
})();

function draw(m: Mounted) {
  const t = m.t!;
  if (!m.pix) project(m);
  const pix = m.pix!;
  const img = m.img!;
  const d = img.data;
  d.fill(0);
  const moving = !m.opts.still && !reducedMotion();
  const off =
    t.phase + (moving ? ambientNow() / 1000 / t.period + m.gained : 0);
  const coff = off * 1.25 + 0.3;
  const detailStrength = smooth(100, 240, m.size) * 0.17;
  const repeat = t.slopes ? 5 : 2;
  for (let k = 0; k < pix.length; k += 9) {
    const o = pix[k];
    const u = pix[k + 1] + off * TW;
    const v = pix[k + 2];
    const day = pix[k + 3];
    const haze = pix[k + 4];
    const spec = pix[k + 5];
    const cov = pix[k + 6];
    const row = Math.floor(v) * TW;
    const col = Math.floor(u) % TW;
    const x = u - Math.floor(u);
    const y = v - Math.floor(v);
    const i = row + col;
    const j = row + ((col + 1) % TW);
    const down = v < TH - 1 ? TW : 0;
    let shade = 0.055 + 1.02 * day;
    if (t.slopes) {
      const east = sample(t.slopes, 2 * i, 2 * j, 2 * down, x, y);
      const south = sample(t.slopes, 2 * i + 1, 2 * j + 1, 2 * down, x, y);
      shade *= 1 - (east * pix[k + 7] + south * pix[k + 8]) / 128;
    }
    if (detailStrength) {
      // Stretch the fine detail along the belts of gas giants.
      const du = u * repeat;
      const dv = v * 5;
      const dx = Math.floor(du) % TW;
      const dy = Math.floor(dv) % TH;
      const noise = sample(
        detail,
        dy * TW + dx,
        dy * TW + ((dx + 1) % TW),
        dy === TH - 1 ? -dy * TW : TW,
        du - Math.floor(du),
        dv - Math.floor(dv),
      );
      shade *= 1 + detailStrength * noise;
    }
    const a = i * 3;
    const b = j * 3;
    const step = down * 3;
    const glint =
      spec > 0.001 ? spec * 135 * sample(t.water, i, j, down, x, y) : 0;
    let red = sample(t.rgb, a, b, step, x, y) * shade + glint;
    let green = sample(t.rgb, a + 1, b + 1, step, x, y) * shade + glint;
    let blue = sample(t.rgb, a + 2, b + 2, step, x, y) * shade + glint;
    if (t.glow) {
      red += sample(t.glow, a, b, step, x, y);
      green += sample(t.glow, a + 1, b + 1, step, x, y);
      blue += sample(t.glow, a + 2, b + 2, step, x, y);
    }
    if (t.atmo) {
      const uc = pix[k + 1] + coff * TW;
      const cx = Math.floor(uc) % TW;
      const ca = sample(
        t.cloud,
        row + cx,
        row + ((cx + 1) % TW),
        down,
        uc - Math.floor(uc),
        y,
      );
      const cs = 17 + 236 * day;
      red += (cs - red) * ca;
      green += (cs - green) * ca;
      blue += (cs + 6 - blue) * ca;
      red += (t.atmo[0] - red) * haze;
      green += (t.atmo[1] - green) * haze;
      blue += (t.atmo[2] - blue) * haze;
    }
    d[o] = red;
    d[o + 1] = green;
    d[o + 2] = blue;
    d[o + 3] = 255 * cov;
  }
  m.ctx.putImageData(img, 0, 0);
  m.dirty = false;
}

/** How long a planet may wait between frames: until its surface has moved
 * about half a pixel at the equator, and no faster than 30 fps. */
function interval(m: Mounted) {
  const pxPerSec = (Math.PI * m.size) / periodOf(m);
  return Math.max(33, 500 / pxPerSec);
}

/** Keeps a planet turning on the ambient clock while it is on screen. */
function turn(m: Mounted) {
  if (!m.t || !m.visible || m.opts.still || !mounted.has(m)) {
    m.stop?.();
    m.stop = null;
  } else if (m.stop) ambientChanged();
  else {
    m.at = ambientNow();
    m.stop = onAmbient({
      every: () => interval(m),
      always: () => !!m.opts.active,
      run(ms) {
        const now = ambientNow();
        if (m.opts.active)
          m.gained +=
            ms / 1000 / ACTIVE_PERIOD - (now - m.at) / 1000 / m.t!.period;
        m.at = now;
        draw(m);
      },
    });
  }
}

/** Draws what changed; runs once per change, also while motion rests. */
function frame() {
  raf = 0;
  const theme = themeNow();
  for (const m of mounted) {
    if (m.theme !== theme && m.t) {
      // Rebuild for the other theme in the idle queue; keep the old look till then.
      m.theme = theme;
      queue(m);
      continue;
    }
    if (m.dirty && m.t && m.visible) draw(m);
  }
}

function wake() {
  if (!raf && typeof requestAnimationFrame === 'function')
    raf = requestAnimationFrame(frame);
}

const whenIdle = (fn: (budget: () => number) => void) =>
  typeof requestIdleCallback === 'function'
    ? requestIdleCallback((d) => fn(() => d.timeRemaining()), { timeout: 60 })
    : (setTimeout(() => fn(() => 0), 16) as unknown as number);

function queue(m: Mounted) {
  if (!pending.includes(m)) pending.push(m);
  if (!idle)
    idle = whenIdle(function build(budget) {
      idle = 0;
      // Visible ones first; at least one texture per slot, more while the
      // browser has time to spare, so the page stays responsive.
      pending.sort((a, b) => Number(b.visible) - Number(a.visible));
      do {
        const m = pending.shift();
        if (!m || !mounted.has(m)) continue;
        const theme = themeNow();
        m.theme = theme;
        m.t = texture(m.opts.name, theme);
        m.pix = null;
        m.dirty = true;
        m.canvas.dataset.ready = '';
        turn(m);
      } while (pending.length && budget() > 10);
      wake();
      if (pending.length) idle = whenIdle(build);
    });
}

function watch() {
  if (watching) return;
  watching = true;
  new MutationObserver(() => {
    for (const m of mounted) m.dirty = true;
    wake();
  }).observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-theme'],
  });
  if (typeof matchMedia === 'function')
    matchMedia('(prefers-reduced-motion: reduce)').addEventListener?.(
      'change',
      () => {
        for (const m of mounted) m.dirty = true;
        wake();
      },
    );
  if (typeof IntersectionObserver === 'function')
    io = new IntersectionObserver((entries) => {
      for (const e of entries) {
        const m = byCanvas.get(e.target);
        if (!m) continue;
        m.visible = e.isIntersecting;
        if (m.visible) m.dirty = true;
        turn(m);
      }
      wake();
    });
  if (typeof ResizeObserver === 'function')
    ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        const m = byCanvas.get(e.target);
        if (!m) continue;
        measure(m);
        m.dirty = true;
      }
      wake();
    });
}

/** Draws a name's planet into a canvas and keeps it turning; returns an
 * update function and a cleanup. Does nothing where canvas is unavailable. */
export function mountPlanet(canvas: HTMLCanvasElement, opts: PlanetOptions) {
  const ctx = canvas.getContext?.('2d', { willReadFrequently: false });
  if (!ctx) return { update: () => {}, unmount: () => {} };
  watch();
  const m: Mounted = {
    canvas,
    ctx,
    opts,
    theme: null,
    size: 0,
    t: null,
    pix: null,
    img: null,
    visible: !io,
    dirty: true,
    gained: 0,
    at: 0,
    stop: null,
  };
  measure(m);
  mounted.add(m);
  byCanvas.set(canvas, m);
  io?.observe(canvas);
  ro?.observe(canvas);
  const theme = themeNow();
  if (cache.has(`${theme}\u0000${opts.name}`)) {
    m.theme = theme;
    m.t = texture(opts.name, theme);
    canvas.dataset.ready = '';
    turn(m);
    wake();
  } else queue(m);
  return {
    update(next: PlanetOptions) {
      const renamed = next.name !== m.opts.name;
      m.opts = next;
      m.dirty = true;
      if (renamed) {
        m.t = null;
        delete canvas.dataset.ready;
        queue(m);
      }
      turn(m);
      wake();
    },
    unmount() {
      mounted.delete(m);
      turn(m);
      io?.unobserve(canvas);
      ro?.unobserve(canvas);
    },
  };
}
