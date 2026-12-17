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
 * One shared loop draws every mounted planet, each only as often as its
 * turning moves a pixel, and only while it is on screen. Textures are built
 * one per idle slot and cached per name and theme.
 */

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
  rgb: Float32Array;
  /** Cloud cover 0–1 per texel (a layer that turns faster). */
  cloud: Float32Array;
  /** Emitted light (lava), RGB added on the night side too. */
  glow: Float32Array;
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
  const rgb = new Float32Array(TW * TH * 3);
  const cloud = new Float32Array(TW * TH);
  const glow = new Float32Array(TW * TH * 3);
  const water = new Uint8Array(TW * TH);

  // Features, placed in (lon, lat) and turned into unit vectors once.
  const nCr =
    kind === 'moon' ? 34 : kind === 'desert' ? 16 : kind === 'ice' ? 6 : 0;
  const craters: [number, number, number, number][] = [];
  for (let i = 0; i < nCr; i++) {
    const lon = r() * Math.PI * 2;
    const lat = (r() * 2 - 1) * 1.2;
    const cr = 0.04 + r() ** 2 * 0.22;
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
  const warp = 0.18 + r() * 0.3;
  const sea = 0.47 + r() * 0.08;
  const capLat = 1.05 + r() * 0.3;
  const lavaHue = mixed(name, 61);
  const C = {
    a: T(0),
    b: T(1),
    c: T(2),
    aD: T(0, -0.16),
    bD: T(1, -0.2),
    cD: T(2, -0.18),
    aL: T(0, 0.14, 0.7),
    bL: T(1, 0.14, 0.7),
    cL: T(2, 0.16, 0.6),
    grey: T(0, -0.02, 0.12),
    greyD: T(0, -0.2, 0.1),
    greyL: T(0, 0.12, 0.08),
    deep: T(1, -0.32, 0.9),
    shelf: T(1, -0.14, 0.8),
    ice: T(0, 0.24, 0.12),
    snow: [244, 246, 250] as RGB,
    rock: T(0, -0.5, 0.3),
    rockL: T(0, -0.4, 0.25),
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
      let cloudA = 0;
      let g: RGB | null = null;
      const crater = () => {
        let d = 0;
        let rim = 0;
        for (const [cx, cy, cz, cr] of craters) {
          const ang = Math.acos(
            Math.max(-1, Math.min(1, px * cx + py * cy + pz * cz)),
          );
          if (ang < cr * 1.25) {
            const t = ang / cr;
            if (t < 1) d = Math.max(d, 0.55 * (1 - t * t));
            rim = Math.max(rim, smooth(0.8, 1, t) * (1 - smooth(1, 1.25, t)));
          }
        }
        return [d, rim];
      };
      if (kind === 'gas' || kind === 'ringed') {
        const w = fbm(px * 2.2, py * 2.2, pz * 2.2, 4) - 0.5;
        const t = Math.sin((py + w * warp) * bandF + bandPh) * 0.5 + 0.5;
        const t2 =
          Math.sin((py + w * warp * 1.6) * bandF * 2.3 + bandPh * 2) * 0.5 +
          0.5;
        col = t < 0.5 ? mix(C.a, C.b, t * 2) : mix(C.b, C.c, (t - 0.5) * 2);
        col = mix(col, t2 > 0.5 ? C.aL : C.bD, Math.abs(t2 - 0.5) * 0.55);
        // The great storm.
        const dlon = Math.atan2(
          Math.sin(lon - storm[0]),
          Math.cos(lon - storm[0]),
        );
        const e = (dlon / storm[2]) ** 2 + ((lat - storm[1]) / storm[3]) ** 2;
        if (e < 1) {
          const s = 1 - e;
          col = mix(
            col,
            mix(C.cD, C.cL, smooth(0.5, 1, s) * 0.8 + w),
            smooth(0, 0.35, s),
          );
        }
      } else if (kind === 'terra' || kind === 'ocean') {
        const h = fbm(px * 1.7, py * 1.7, pz * 1.7, 5);
        const lvl = kind === 'ocean' ? sea + 0.12 : sea;
        if (h < lvl) {
          col = mix(C.deep, C.shelf, smooth(lvl - 0.12, lvl, h));
          water[i] = 1;
        } else {
          const e = smooth(lvl, lvl + 0.22, h);
          col = mix(C.a, mix(C.c, C.aL, e), e);
        }
        const cap = capLat + (fbm2(px * 3, py * 3, pz * 3, 3) - 0.5) * 0.35;
        if (Math.abs(lat) > cap) {
          col = C.snow;
          water[i] = 0;
        }
        const cn = fbm2(px * 2.6 + 5, py * 3.4, pz * 2.6, 5);
        cloudA = smooth(kind === 'ocean' ? 0.5 : 0.54, 0.72, cn) * 0.9;
      } else if (kind === 'desert') {
        const w = fbm(px * 2, py * 2, pz * 2, 4);
        const dunes = Math.sin((py * 9 + w * 3 + px * 2) * 3) * 0.5 + 0.5;
        col = mix(C.a, C.aL, dunes * 0.35);
        const m = fbm2(px * 1.4, py * 1.4, pz * 1.4, 4);
        col = mix(col, C.bD, smooth(0.46, 0.38, m) * 0.85);
        const [d, rim] = crater();
        col = mix(mix(col, C.aD, d), C.aL, rim * 0.5);
        if (Math.abs(lat) > capLat + 0.25) col = mix(col, C.snow, 0.7);
      } else if (kind === 'moon') {
        const m = fbm(px * 1.6, py * 1.6, pz * 1.6, 5);
        col = mix(C.greyL, C.grey, smooth(0.4, 0.6, m));
        col = mix(
          col,
          C.greyD,
          smooth(0.42, 0.32, fbm2(px * 1.2, py * 1.2, pz * 1.2, 3)) * 0.8,
        );
        const [d, rim] = crater();
        col = mix(mix(col, C.greyD, d), C.greyL, rim * 0.7);
        col = mix(col, C.a, 0.12);
      } else if (kind === 'ice') {
        const m = fbm(px * 2.4, py * 2.4, pz * 2.4, 5);
        col = mix(C.ice, mix(C.aL, C.bL, m), 0.35);
        const crack = Math.abs(fbm2(px * 3.2, py * 3.2, pz * 3.2, 4) - 0.5);
        col = mix(col, C.bD, smooth(0.032, 0.008, crack) * 0.6);
        const [d, rim] = crater();
        col = mix(mix(col, C.bD, d * 0.5), C.snow, rim * 0.4);
        if (Math.abs(lat) > capLat - 0.1) col = mix(col, C.snow, 0.85);
      } else {
        // Lava: dark crust, glowing fissures and pools.
        const m = fbm(px * 2, py * 2, pz * 2, 5);
        col = mix(C.rock, C.rockL, m);
        const f = Math.abs(fbm2(px * 2.6, py * 2.6, pz * 2.6, 4) - 0.5);
        const k = Math.max(smooth(0.035, 0.004, f), smooth(0.62, 0.72, m));
        col = mix(col, C.magma, k);
        g = mix(C.magma, C.magmaHot, smooth(0.5, 1, k)).map(
          (v) => v * k * 0.9,
        ) as RGB;
      }
      rgb[i * 3] = col[0];
      rgb[i * 3 + 1] = col[1];
      rgb[i * 3 + 2] = col[2];
      cloud[i] = cloudA;
      if (g) {
        glow[i * 3] = g[0];
        glow[i * 3 + 1] = g[1];
        glow[i * 3 + 2] = g[2];
      }
    }
  }
  const t: PlanetTexture = {
    kind,
    rgb,
    cloud,
    glow,
    water,
    atmo:
      kind === 'moon'
        ? null
        : kind === 'lava'
          ? oklchToRgb(0.7, 0.16, 40)
          : T(2, 0.2, 0.6),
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
export const ACTIVE_PERIOD = 2.5;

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
  /** Per lit pixel: offset, u, row, lambert, z, specular, coverage. */
  pix: Float32Array | null;
  img: ImageData | null;
  visible: boolean;
  /** When it was last drawn, and at what turn. */
  drawnAt: number;
  dirty: boolean;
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
  const dpr = Math.min(2, window.devicePixelRatio || 1);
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
  const out: number[] = [];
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
      out.push(
        (y * S + x) * 4,
        lon / (Math.PI * 2) + 0.5,
        Math.min(TH - 1, Math.floor((0.5 - lat / Math.PI) * TH)),
        lam,
        nz,
        spec,
        clamp01(edge + 0.5),
      );
    }
  m.pix = Float32Array.from(out);
  m.img = m.ctx.createImageData(S, S);
}

function periodOf(m: Mounted) {
  return m.opts.active ? ACTIVE_PERIOD : m.t!.period;
}

function draw(m: Mounted, now: number) {
  const t = m.t!;
  if (!m.pix) project(m);
  const pix = m.pix!;
  const img = m.img!;
  const d = img.data;
  d.fill(0);
  const moving = !m.opts.still && !reducedMotion();
  const off = t.phase + (moving ? now / 1000 / periodOf(m) : 0);
  const coff = off * 1.25 + 0.3;
  for (let k = 0; k < pix.length; k += 7) {
    const o = pix[k];
    const u0 = pix[k + 1];
    const row = pix[k + 2];
    const lam = pix[k + 3];
    const nz = pix[k + 4];
    const spec = pix[k + 5];
    const cov = pix[k + 6];
    const u = u0 + off;
    const i = row * TW + (Math.floor((u - Math.floor(u)) * TW) % TW);
    const uc = u0 + coff;
    const ic = row * TW + (Math.floor((uc - Math.floor(uc)) * TW) % TW);
    const day = smooth(-0.18, 0.55, lam);
    const shade = 0.1 + 0.9 * day;
    let r = t.rgb[i * 3] * shade;
    let g = t.rgb[i * 3 + 1] * shade;
    let b = t.rgb[i * 3 + 2] * shade;
    if (t.water[i]) {
      const s = 255 * spec * 0.7 * day;
      r += s;
      g += s;
      b += s;
    }
    const ca = t.cloud[ic];
    if (ca) {
      const cs = 238 * (0.12 + 0.88 * day);
      r += (cs - r) * ca;
      g += (cs - g) * ca;
      b += (cs + 6 - b) * ca;
    }
    const night = 1 - day * 0.4;
    r += t.glow[i * 3] * night;
    g += t.glow[i * 3 + 1] * night;
    b += t.glow[i * 3 + 2] * night;
    if (t.atmo) {
      const a = (1 - nz) ** 2.5 * 0.85 * smooth(-0.35, 0.4, lam);
      r += (t.atmo[0] - r) * a;
      g += (t.atmo[1] - g) * a;
      b += (t.atmo[2] - b) * a;
    }
    d[o] = r;
    d[o + 1] = g;
    d[o + 2] = b;
    d[o + 3] = 255 * cov;
  }
  m.ctx.putImageData(img, 0, 0);
  m.drawnAt = now;
  m.dirty = false;
}

/** How long a planet may wait between frames: until its surface has moved
 * about half a pixel at the equator, and no faster than 30 fps. */
function interval(m: Mounted) {
  const pxPerSec = (Math.PI * m.size) / periodOf(m);
  return Math.max(33, 500 / pxPerSec);
}

function frame(now: number) {
  raf = 0;
  const theme = themeNow();
  const moving = !reducedMotion();
  let animating = false;
  for (const m of mounted) {
    if (m.theme !== theme && m.t) {
      // Rebuild for the other theme in the idle queue; keep the old look till then.
      m.theme = theme;
      queue(m);
      continue;
    }
    if (!m.t || !m.visible) continue;
    const turns = moving && !m.opts.still;
    if (m.dirty || (turns && now - m.drawnAt >= interval(m))) draw(m, now);
    if (turns) animating = true;
  }
  if (animating) raf = requestAnimationFrame(frame);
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
    drawnAt: 0,
    dirty: true,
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
      wake();
    },
    unmount() {
      mounted.delete(m);
      io?.unobserve(canvas);
      ro?.unobserve(canvas);
    },
  };
}
