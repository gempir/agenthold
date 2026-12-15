import { useId, type CSSProperties } from 'react';
import { cn } from '@/lib/utils';

type Prominence = {
  /** Position around the limb in degrees (0 = right, -90 = top). */
  angle: number;
  /** Soft glowing plasma curtain filling the eruption volume. */
  veil: string;
  /** Primary sculpted plasma arch or billowing flare plume. */
  body: string;
  /** Incandescent magnetic core filament inside the plasma. */
  core: string;
  /** Fainter braided companion magnetic strands. */
  strands?: string[];
  /** Animation character: magnetic arch vs. rising eruptive plume. */
  kind: 'loop' | 'flare';
  /** Cycle duration in seconds. */
  duration: number;
  /** Negative delay so eruptions never move in lockstep. */
  delay: number;
};

/**
 * Three asymmetric solar prominences around the active limb belts.
 * Drawn in local coordinates where y = 0 sits just inside the chromosphere
 * and negative y rises outward into the corona.
 */
const PROMINENCES: Prominence[] = [
  // Hero coronal loop on the upper-right limb: layered magnetic plasma arch.
  {
    angle: -24,
    veil: 'M -12 3 C -13 -9, -5.5 -19.5, 3 -18 C 10.5 -16.5, 13 -7.5, 10.5 3 Z',
    body:
      'M -11.5 3 C -13 -8, -5.2 -19.5, 2.8 -18.2 C 10 -16.8, 12.8 -7.2, 10 3 ' +
      'L 6.6 3 C 8.4 -4.8, 6.2 -12.4, 1.6 -13.2 C -3.8 -14, -7.8 -6, -6.8 3 Z',
    core: 'M -9 2 C -10.2 -6.6, -4 -16.2, 2.3 -15.6 C 7.6 -15, 10 -6.2, 8.2 2',
    strands: [
      'M -7.2 2 C -8.2 -5.2, -2.5 -12.8, 2.5 -12.4 C 6.6 -12, 8.2 -5, 6.8 2',
      'M -4.8 2 C -5.4 -3.6, -1 -8.5, 2.6 -8.2 C 5.4 -8, 6.2 -3.2, 4.8 2',
    ],
    kind: 'loop',
    duration: 15,
    delay: -4.8,
  },
  // Eruptive solar flare plume on the lower-left limb: wispy curling plasma jet.
  {
    angle: 162,
    veil:
      'M -8 3 C -10 -5.5, -5.5 -14.5, 1.5 -18 C 7 -20.5, 11.5 -17, 9 -12 ' +
      'C 6 -8.5, 4 -3.5, 4 3 Z',
    body:
      'M -7.5 3 C -9.5 -5, -5 -14.5, 2 -18 C 7 -20.2, 11 -16.8, 9 -12.8 ' +
      'C 7.5 -15, 4.8 -15.6, 1.6 -13.8 C -2 -11.8, -3.2 -5.2, 0.4 3 Z',
    core: 'M -4.6 2 C -6.2 -4.8, -2.8 -12.8, 2.5 -15.6 C 6.2 -17.4, 8.8 -15.6, 8.2 -13.2',
    strands: [
      'M -2.2 2 C -3.4 -4, -0.5 -10.5, 3.6 -12.4 C 6.4 -13.6, 8 -12, 7.2 -10.2',
    ],
    kind: 'flare',
    duration: 12.5,
    delay: -5.2,
  },
  // Subtle low magnetic prominence hugging the upper-left limb.
  {
    angle: -118,
    veil: 'M -9 3 C -9 -4, -2.2 -9.5, 2.8 -8.8 C 7.5 -8.2, 9.5 -3.2, 8 3 Z',
    body:
      'M -8.6 3 C -8.8 -4, -2.2 -9.6, 2.8 -9 C 7.5 -8.2, 9.2 -3.2, 7.6 3 ' +
      'L 5 3 C 5.8 -1.8, 4.6 -5.8, 1.8 -6.2 C -1.4 -6.6, -5.2 -2.8, -4.8 3 Z',
    core: 'M -6.8 2 C -7 -3, -1.6 -7.6, 2.3 -7.2 C 5.8 -6.8, 7.2 -2.6, 6.2 2',
    kind: 'loop',
    duration: 18,
    delay: -11.4,
  },
];

/** Subtle magnetic active regions (faculae & tiny sunspot pores), tiled every 100 units. */
const ACTIVE_REGIONS: {
  x: number;
  y: number;
  rx: number;
  ry: number;
  rot: number;
  spots: [dx: number, dy: number, r: number][];
}[] = [
  {
    x: 32,
    y: 37,
    rx: 7.5,
    ry: 4,
    rot: -14,
    spots: [
      [-1.3, 0.3, 0.9],
      [1.5, -0.4, 0.55],
    ],
  },
  {
    x: 72,
    y: 62,
    rx: 6.5,
    ry: 3.6,
    rot: 11,
    spots: [
      [0, 0, 0.85],
      [2, 0.6, 0.48],
    ],
  },
  {
    x: 11,
    y: 58,
    rx: 5,
    ry: 3,
    rot: -8,
    spots: [[0, 0, 0.55]],
  },
];

/** Broad, faint, asymmetric coronal streamers behind the star. */
const STREAMERS: [angle: number, rx: number, ry: number, opacity: number][] = [
  [-24, 86, 26, 0.2],
  [158, 82, 26, 0.18],
  [52, 68, 22, 0.12],
  [-124, 70, 22, 0.13],
];

/**
 * The solar system's star: an incandescent photosphere with realistic limb
 * darkening, cellular plasma granulation, active regions, a seamless corona,
 * and turbulent solar prominences & flares erupting off the limb.
 */
export function Sun({
  active = false,
  className,
}: {
  active?: boolean;
  className?: string;
}) {
  const id = useId().replace(/[^\w-]/g, '');

  const surfaceTile = (
    <>
      {ACTIVE_REGIONS.map((region, i) => (
        <g key={`a${i}`}>
          {/* Subtle bright faculae around the active magnetic belt */}
          <ellipse
            cx={region.x}
            cy={region.y}
            rx={region.rx}
            ry={region.ry}
            transform={`rotate(${region.rot} ${region.x} ${region.y})`}
            fill="var(--sun-hot)"
            fillOpacity="0.22"
          />
          {region.spots.map(([dx, dy, r], j) => (
            <g key={j}>
              <circle
                cx={region.x + dx}
                cy={region.y + dy}
                r={r * 1.9}
                fill="var(--sun-spot-penumbra)"
                fillOpacity="0.34"
              />
              <circle
                cx={region.x + dx}
                cy={region.y + dy}
                r={r}
                fill="var(--sun-spot)"
                fillOpacity="0.52"
              />
            </g>
          ))}
        </g>
      ))}
    </>
  );

  return (
    <span
      className={cn('sun block', className)}
      data-active={active || undefined}
    >
      <svg
        viewBox="0 0 100 100"
        className="sun-svg size-full overflow-visible"
        aria-hidden
      >
        <defs>
          <clipPath id={`${id}clip`}>
            <circle cx="50" cy="50" r="46" />
          </clipPath>

          {/* Smooth multi-stop corona radiance (seamless falloff in dark & light themes) */}
          <radialGradient id={`${id}corona`} cx="50%" cy="50%" r="50%">
            <stop offset="35%" stopColor="var(--sun-hot)" stopOpacity="0.72" />
            <stop
              offset="43%"
              stopColor="var(--sun-corona)"
              stopOpacity="0.46"
            />
            <stop
              offset="55%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0.22"
            />
            <stop
              offset="72%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0.075"
            />
            <stop
              offset="88%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0.018"
            />
            <stop
              offset="100%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0"
            />
          </radialGradient>

          {/* Photosphere base with physically motivated center-to-limb darkening */}
          <radialGradient id={`${id}base`} cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="var(--sun-core)" />
            <stop offset="32%" stopColor="var(--sun-hot)" />
            <stop offset="68%" stopColor="var(--sun-mid)" />
            <stop offset="89%" stopColor="var(--sun-edge)" />
            <stop offset="100%" stopColor="var(--sun-limb)" />
          </radialGradient>

          {/* Spherical limb darkening glaze over the cellular granulation */}
          <radialGradient id={`${id}limb`} cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="var(--sun-core)" stopOpacity="0.32" />
            <stop offset="44%" stopColor="var(--sun-hot)" stopOpacity="0.08" />
            <stop offset="68%" stopColor="var(--sun-edge)" stopOpacity="0" />
            <stop offset="87%" stopColor="var(--sun-edge)" stopOpacity="0.28" />
            <stop offset="96%" stopColor="var(--sun-limb)" stopOpacity="0.54" />
            <stop offset="100%" stopColor="var(--sun-limb)" stopOpacity="0.7" />
          </radialGradient>

          {/* Coronal streamer fade */}
          <radialGradient id={`${id}streamer`} cx="50%" cy="50%" r="50%">
            <stop
              offset="32%"
              stopColor="var(--sun-corona)"
              stopOpacity="0.52"
            />
            <stop
              offset="68%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0.16"
            />
            <stop
              offset="100%"
              stopColor="var(--sun-corona-outer)"
              stopOpacity="0"
            />
          </radialGradient>

          {/* Prominence plasma gradient: bright fiery base tapering translucently into the corona */}
          <linearGradient
            id={`${id}promGrad`}
            x1="0"
            y1="3"
            x2="0"
            y2="-20"
            gradientUnits="userSpaceOnUse"
          >
            <stop offset="0%" stopColor="var(--sun-mid)" stopOpacity="0.96" />
            <stop offset="30%" stopColor="var(--sun-edge)" stopOpacity="0.9" />
            <stop
              offset="72%"
              stopColor="var(--sun-flare)"
              stopOpacity="0.72"
            />
            <stop
              offset="100%"
              stopColor="var(--sun-flare)"
              stopOpacity="0.32"
            />
          </linearGradient>

          {/* Cellular solar granulation using turbulence (sharp boiling plasma cells) */}
          <filter
            id={`${id}gran`}
            x="-5%"
            y="-5%"
            width="110%"
            height="110%"
            colorInterpolationFilters="sRGB"
          >
            <feTurbulence
              type="turbulence"
              baseFrequency="0.115"
              numOctaves="4"
              seed="7"
              result="cells"
            />
            <feColorMatrix
              in="cells"
              type="matrix"
              values="
                -0.85  0   0   0   1.02
                -1.35  0   0   0   0.92
                -0.95  0   0   0   0.38
                 0     0   0   0   0.62"
            />
          </filter>

          {/* Finer secondary supergranulation mottling */}
          <filter
            id={`${id}fineGran`}
            x="-5%"
            y="-5%"
            width="110%"
            height="110%"
            colorInterpolationFilters="sRGB"
          >
            <feTurbulence
              type="fractalNoise"
              baseFrequency="0.22"
              numOctaves="3"
              seed="23"
              result="fine"
            />
            <feColorMatrix
              in="fine"
              type="matrix"
              values="
                1.3  0   0   0   0.15
                0.75 0   0   0  -0.08
                0.15 0   0   0  -0.12
                0    0   0   0   0.36"
            />
          </filter>

          {/* Subtle blur for rotating active regions and sunspots */}
          <filter id={`${id}soft`} x="-25%" y="-25%" width="150%" height="150%">
            <feGaussianBlur stdDeviation="0.75" />
          </filter>

          {/* Feathery turbulent displacement so prominences read as glowing magnetized plasma */}
          <filter
            id={`${id}plasma`}
            x="-60%"
            y="-60%"
            width="220%"
            height="220%"
          >
            <feTurbulence
              type="fractalNoise"
              baseFrequency="0.24"
              numOctaves="3"
              seed="7"
              result="turb"
            />
            <feDisplacementMap
              in="SourceGraphic"
              in2="turb"
              scale="3.6"
              xChannelSelector="R"
              yChannelSelector="G"
              result="warped"
            />
            <feGaussianBlur in="warped" stdDeviation="0.7" />
          </filter>

          {/* Soft glowing outer sheath around prominences */}
          <filter
            id={`${id}flareGlow`}
            x="-70%"
            y="-70%"
            width="240%"
            height="240%"
          >
            <feGaussianBlur stdDeviation="2.6" />
          </filter>

          {/* Boiling chromospheric spicules softening the limb edge */}
          <filter
            id={`${id}spicules`}
            x="-20%"
            y="-20%"
            width="140%"
            height="140%"
          >
            <feTurbulence
              type="turbulence"
              baseFrequency="0.24"
              numOctaves="3"
              seed="19"
              result="t"
            />
            <feDisplacementMap
              in="SourceGraphic"
              in2="t"
              scale="2.8"
              xChannelSelector="R"
              yChannelSelector="G"
              result="w"
            />
            <feGaussianBlur in="w" stdDeviation="0.65" />
          </filter>
        </defs>

        {/* 1. Seamless outer corona radiance & broad asymmetric streamers */}
        <circle
          cx="50"
          cy="50"
          r="128"
          fill={`url(#${id}corona)`}
          className="sun-corona"
        />
        <g className="sun-streamers">
          {STREAMERS.map(([angle, rx, ry, opacity], i) => (
            <ellipse
              key={i}
              cx="50"
              cy="50"
              rx={rx}
              ry={ry}
              fill={`url(#${id}streamer)`}
              fillOpacity={opacity}
              transform={`rotate(${angle} 50 50)`}
            />
          ))}
        </g>

        {/* 2. Turbulent solar prominences & eruptive flares arcing off the limb */}
        <g className="sun-prominences">
          {PROMINENCES.map((p, i) => {
            const rad = (p.angle * Math.PI) / 180;
            const lx = 50 + Math.cos(rad) * 44.5;
            const ly = 50 + Math.sin(rad) * 44.5;
            const rot = p.angle + 90;
            const dur = active ? p.duration * 0.78 : p.duration;
            return (
              <g
                key={i}
                transform={`translate(${lx.toFixed(2)} ${ly.toFixed(2)}) rotate(${rot})`}
              >
                <g
                  className={
                    p.kind === 'flare' ? 'sun-flare' : 'sun-prominence'
                  }
                  style={
                    {
                      '--dur': `${dur.toFixed(1)}s`,
                      '--delay': `${p.delay.toFixed(1)}s`,
                    } as CSSProperties
                  }
                >
                  {/* Soft ambient plasma glow */}
                  <path
                    d={p.veil}
                    fill="var(--sun-flare)"
                    fillOpacity="0.38"
                    filter={`url(#${id}flareGlow)`}
                  />
                  {/* Turbulent fiery plasma curtain, arch, and braided magnetic filaments */}
                  <g filter={`url(#${id}plasma)`}>
                    <path
                      d={p.veil}
                      fill={`url(#${id}promGrad)`}
                      fillOpacity="0.24"
                    />
                    <path
                      d={p.body}
                      fill={`url(#${id}promGrad)`}
                      fillOpacity="0.88"
                    />
                    <path
                      d={p.core}
                      fill="none"
                      stroke="var(--sun-hot)"
                      strokeWidth="0.9"
                      strokeLinecap="round"
                      strokeOpacity="0.72"
                    />
                    {p.strands?.map((d, j) => (
                      <path
                        key={j}
                        d={d}
                        fill="none"
                        stroke="var(--sun-mid)"
                        strokeWidth={j === 0 ? '0.75' : '0.6'}
                        strokeLinecap="round"
                        strokeOpacity={j === 0 ? '0.52' : '0.38'}
                      />
                    ))}
                  </g>
                </g>
              </g>
            );
          })}
        </g>

        {/* 3. Boiling chromospheric spicules fringe around the limb */}
        <circle
          cx="50"
          cy="50"
          r="46.2"
          fill="none"
          stroke="var(--sun-edge)"
          strokeWidth="2.8"
          strokeOpacity="0.72"
          filter={`url(#${id}spicules)`}
        />

        {/* 4. Photosphere: incandescent globe, cellular boiling granulation, active regions, limb darkening */}
        <g clipPath={`url(#${id}clip)`}>
          <circle cx="50" cy="50" r="46" fill={`url(#${id}base)`} />

          {/* Cellular boiling plasma granulation */}
          <rect
            x="2"
            y="2"
            width="96"
            height="96"
            filter={`url(#${id}gran)`}
            className="sun-cells"
          />

          {/* Finer granulation mottling */}
          <rect
            x="2"
            y="2"
            width="96"
            height="96"
            filter={`url(#${id}fineGran)`}
            className="sun-granulation"
          />

          {/* Slowly rotating active faculae, filaments & sunspots */}
          <g className="sun-spin" filter={`url(#${id}soft)`}>
            <g>{surfaceTile}</g>
            <g transform="translate(100 0)">{surfaceTile}</g>
          </g>

          {/* Spherical limb darkening so the star reads as a blazing 3D globe */}
          <circle cx="50" cy="50" r="46" fill={`url(#${id}limb)`} />
        </g>
      </svg>
    </span>
  );
}
