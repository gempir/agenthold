import { useEffect, useRef } from 'react';
import { cn } from '@/lib/utils';

const VERTEX_SHADER = /* glsl */ `
attribute vec2 aPos;
varying vec2 vUv;
void main() {
  vUv = aPos;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`;

const FRAGMENT_SHADER = /* glsl */ `
precision highp float;

varying vec2 vUv;

uniform float uTime;
uniform float uLight;

// 3D Simplex noise (Ashima Arts / Ian McEwan) — seamless, organic, isotropic.
vec4 permute(vec4 x) { return mod(((x * 34.0) + 1.0) * x, 289.0); }
vec4 taylorInvSqrt(vec4 r) { return 1.79284291400159 - 0.85373472095314 * r; }

float snoise(vec3 v) {
  const vec2 C = vec2(1.0 / 6.0, 1.0 / 3.0);
  const vec4 D = vec4(0.0, 0.5, 1.0, 2.0);

  vec3 i = floor(v + dot(v, C.yyy));
  vec3 x0 = v - i + dot(i, C.xxx);

  vec3 g = step(x0.yzx, x0.xyz);
  vec3 l = 1.0 - g;
  vec3 i1 = min(g.xyz, l.zxy);
  vec3 i2 = max(g.xyz, l.zxy);

  vec3 x1 = x0 - i1 + C.xxx;
  vec3 x2 = x0 - i2 + C.yyy;
  vec3 x3 = x0 - D.yyy;

  i = mod(i, 289.0);
  vec4 p = permute(
    permute(
      permute(i.z + vec4(0.0, i1.z, i2.z, 1.0)) +
      i.y + vec4(0.0, i1.y, i2.y, 1.0)
    ) +
    i.x + vec4(0.0, i1.x, i2.x, 1.0)
  );

  float n_ = 1.0 / 7.0;
  vec3 ns = n_ * D.wyz - D.xzx;

  vec4 j = p - 49.0 * floor(p * ns.z * ns.z);
  vec4 x_ = floor(j * ns.z);
  vec4 y_ = floor(j - 7.0 * x_);

  vec4 x = x_ * ns.x + ns.yyyy;
  vec4 y = y_ * ns.x + ns.yyyy;
  vec4 h = 1.0 - abs(x) - abs(y);

  vec4 b0 = vec4(x.xy, y.xy);
  vec4 b1 = vec4(x.zw, y.zw);

  vec4 s0 = floor(b0) * 2.0 + 1.0;
  vec4 s1 = floor(b1) * 2.0 + 1.0;
  vec4 sh = -step(h, vec4(0.0));

  vec4 a0 = b0.xzyw + s0.xzyw * sh.xxyy;
  vec4 a1 = b1.xzyw + s1.xzyw * sh.zzww;

  vec3 p0 = vec3(a0.xy, h.x);
  vec3 p1 = vec3(a0.zw, h.y);
  vec3 p2 = vec3(a1.xy, h.z);
  vec3 p3 = vec3(a1.zw, h.w);

  vec4 norm = taylorInvSqrt(vec4(dot(p0, p0), dot(p1, p1), dot(p2, p2), dot(p3, p3)));
  p0 *= norm.x;
  p1 *= norm.y;
  p2 *= norm.z;
  p3 *= norm.w;

  vec4 m = max(0.6 - vec4(dot(x0, x0), dot(x1, x1), dot(x2, x2), dot(x3, x3)), 0.0);
  m = m * m;
  return 42.0 * dot(m * m, vec4(dot(p0, x0), dot(p1, x1), dot(p2, x2), dot(p3, x3)));
}

float fbm(vec3 p) {
  float v = 0.0;
  float a = 0.5;
  for (int i = 0; i < 5; i++) {
    v += a * snoise(p);
    p = p * 2.04 + vec3(13.1, 7.7, 5.3);
    a *= 0.5;
  }
  return v * 0.5 + 0.5;
}

float fbm3(vec3 p) {
  float v = 0.0;
  float a = 0.5;
  for (int i = 0; i < 3; i++) {
    v += a * snoise(p);
    p = p * 2.08 + vec3(9.3, 4.1, 11.7);
    a *= 0.5;
  }
  return v * 0.5 + 0.5;
}

mat2 rot2(float a) {
  float c = cos(a), s = sin(a);
  return mat2(c, -s, s, c);
}

// Blazing yellow-gold solar blackbody ramp: fiery orange crevices -> incandescent lemon-white.
vec3 solarRamp(float h) {
  h = clamp(h, 0.0, 1.0);
  vec3 c0 = vec3(0.92, 0.28, 0.01); // fiery deep orange convection lanes
  vec3 c1 = vec3(1.00, 0.55, 0.02); // glowing tangerine-amber
  vec3 c2 = vec3(1.00, 0.84, 0.06); // blazing solar gold
  vec3 c3 = vec3(1.00, 0.96, 0.34); // incandescent lemon-yellow
  vec3 c4 = vec3(1.00, 0.99, 0.84); // white-hot plasma flare
  vec3 col = mix(c0, c1, smoothstep(0.0, 0.30, h));
  col = mix(col, c2, smoothstep(0.26, 0.60, h));
  col = mix(col, c3, smoothstep(0.56, 0.86, h));
  col = mix(col, c4, smoothstep(0.82, 1.00, h));
  return col;
}

// Wispy, turbulent, billowing eruptive flare plume rising off the chromosphere.
float flarePlume(
  vec2 p,
  float angle,
  float maxH,
  float baseW,
  float bend,
  float seed,
  float t
) {
  vec2 d = rot2(-angle) * p; // +x points radially outward, y is tangent to limb
  float ny = d.x - 0.96;
  if (ny < -0.05 || ny > maxH + 0.16) return 0.0;

  float life = 0.78 + 0.22 * sin(t * 0.38 + seed * 6.2831);
  float h = maxH * life;
  float frac = clamp(ny / max(h, 0.01), 0.0, 1.4);

  // Domain-warp with animated turbulence so the eruption curls and feathers like real plasma.
  vec3 np = vec3(d * 9.5 + vec2(seed * 7.1, 0.0), t * 0.19 + seed * 3.0);
  float w1 = snoise(np);
  float w2 = snoise(np * 2.4 + vec3(4.2, -3.1, t * 0.16));
  float curl = bend * frac * frac + (w1 * 0.062 + w2 * 0.026) * (0.28 + frac);
  float ty = d.y - curl;

  // Slightly bulbous/feathery eruptive head while tapering delicately at the tip.
  float width = baseW * mix(1.0, 0.44, pow(clamp(frac, 0.0, 1.0), 0.72)) +
                0.024 * max(0.0, w1) * frac;
  float radial = smoothstep(-0.02, 0.03, ny) * smoothstep(1.06, 0.36, frac);
  float across = exp(-(ty * ty) / max(width * width, 0.00024));

  // Fine burning wisps & filaments inside the plume.
  float wisps = 0.52 + 0.72 * smoothstep(0.24, 0.76, fbm3(vec3(d * 17.0, t * 0.22 + seed)));
  return radial * across * wisps * (0.72 + 0.28 * life);
}

// Delicate, jagged, broken coronal prominence arch arcing off the limb.
float flareArch(
  vec2 p,
  float angle,
  float halfSpan,
  float peakH,
  float seed,
  float t
) {
  vec2 d = rot2(-angle) * p;
  float ny = d.x - 0.965;
  if (ny < -0.04 || ny > peakH + 0.14 || abs(d.y) > halfSpan + 0.14) return 0.0;

  float life = 0.8 + 0.2 * sin(t * 0.31 + seed * 6.2831);
  float h = peakH * life;

  float u = d.y / halfSpan;
  float archH = h * max(0.0, 1.0 - u * u);

  vec3 np = vec3(d * 12.5 + vec2(seed * 5.3, 1.7), t * 0.18 + seed * 2.1);
  float turb = snoise(np) * 0.028 + snoise(np * 2.3) * 0.012;
  float distToArc = abs(ny - archH + turb);

  // Fine bright plasma filament with soft fiery sheath.
  float core = exp(-(distToArc * distToArc) / 0.00042);
  float halo = exp(-(distToArc * distToArc) / 0.0026) * 0.42;
  float spanMask = smoothstep(1.12, 0.8, abs(u)) * smoothstep(-0.02, 0.02, ny);
  float breakup = smoothstep(0.2, 0.72, fbm3(vec3(d * 19.0, t * 0.22 + seed)));

  return (core + halo) * spanMask * (0.48 + 0.78 * breakup);
}

void main() {
  // Map [-1, 1] quad to [-2.8, 2.8] so the photosphere has radius 1.0
  // and sweeping volumetric coronal streamers fade cleanly to 0 before the edge.
  vec2 p = vUv * 2.8;
  float r = length(p);
  float t = uTime;

  // --------------------------------------------------- 1. Volumetric Corona
  float a = atan(p.y, p.x);
  vec2 dir = vec2(cos(a), sin(a));
  float dOut = max(0.0, r - 0.97);

  // Broad sweeping plumes + medium rays + subtle fine texture -> organic fiery corona.
  float raysBroad = fbm3(vec3(dir * 2.3, dOut * 0.30 - t * 0.055));
  float raysMid   = fbm3(vec3(dir * 5.6, dOut * 0.48 - t * 0.095));
  float raysFine  = fbm3(vec3(dir * 13.0, dOut * 0.72 - t * 0.14));

  float streamer = raysBroad * 0.50 + raysMid * 0.34 + raysFine * 0.16;
  float rayShape = pow(clamp(streamer * 1.24, 0.0, 1.35), 1.55);

  float outerFade = smoothstep(2.74, 1.62, r);
  float lightTighten = mix(1.0, 1.32, uLight);

  // Separate intensity (alpha) from straight fiery hue so light mode NEVER turns grey/brown!
  float innerGlow = exp(-dOut * 7.2 * lightTighten) * (0.88 + 0.25 * raysMid);
  float midStreamers = exp(-dOut * 1.85 * lightTighten) * rayShape * mix(0.86, 0.62, uLight);
  float wideBloom = exp(-dOut * 1.35 * lightTighten) * mix(0.24, 0.10, uLight);

  float coronaAlpha = clamp((innerGlow * 0.9 + midStreamers * 0.85 + wideBloom * 0.6) * outerFade, 0.0, 1.0);

  // Straight (unpremultiplied) fiery corona color: blazing gold near limb -> vivid fiery orange outside.
  vec3 innerCoronaHue = vec3(1.00, 0.84, 0.16);
  vec3 outerCoronaHue = mix(vec3(1.00, 0.43, 0.03), vec3(1.00, 0.52, 0.06), uLight);
  float coronaHueMix = clamp(innerGlow / max(innerGlow + midStreamers * 1.15 + wideBloom, 0.001), 0.0, 1.0);
  vec3 coronaHue = mix(outerCoronaHue, innerCoronaHue, pow(coronaHueMix, 0.75));

  // ------------------------------------------------ 2. Limb Eruptions / Flares
  float flare = 0.0;
  // Hero billowing eruptive plume near upper-left (~10:30, like the reference).
  flare += flarePlume(p, 2.28, 0.30, 0.068, 0.055, 0.13, t) * 1.25;
  // Graceful curling prominence arch near 12:30.
  flare += flareArch(p, 1.32, 0.20, 0.175, 0.21, t) * 1.08;
  // Wispy curling flare jets & jagged spicule eruptions around the limb.
  flare += flarePlume(p, 2.82, 0.21, 0.034, -0.048, 0.84, t) * 1.02;
  flare += flarePlume(p, 0.38, 0.20, 0.032, -0.042, 0.29, t) * 0.98;
  flare += flarePlume(p, -0.52, 0.22, 0.036, 0.052, 0.63, t) * 1.04;
  flare += flarePlume(p, -1.52, 0.19, 0.034, -0.025, 0.91, t) * 0.96;
  flare += flarePlume(p, -2.35, 0.17, 0.030, 0.035, 0.52, t) * 0.88;
  // Secondary low broken prominence arches hugging close to the chromosphere.
  flare += flareArch(p, -0.98, 0.18, 0.135, 0.58, t) * 0.92;
  flare += flareArch(p, 1.88, 0.15, 0.12, 0.41, t) * 0.88;

  // Bright golden-orange eruptions standing out against the deeper orange corona.
  float flareAlpha = clamp(flare * 0.94, 0.0, 1.0);
  float flareHeat = clamp(0.30 + flare * 0.38 + exp(-dOut * 9.0) * 0.16, 0.0, 0.78);
  vec3 flareHue = solarRamp(flareHeat);

  // ------------------------------------------------ 3. 3D Boiling Photosphere
  float limbEdgeNoise = (snoise(vec3(dir * 24.0, t * 0.26)) * 0.5 + 0.5) * 0.022 +
                        (snoise(vec3(dir * 48.0, t * 0.38)) * 0.5 + 0.5) * 0.009;
  float discMask = smoothstep(1.008 + limbEdgeNoise, 0.968 + limbEdgeNoise * 0.5, r);

  vec3 discCol = vec3(0.0);
  if (discMask > 0.001) {
    float rClamped = min(r, 0.999);
    float z = sqrt(max(0.0, 1.0 - rClamped * rClamped));

    // Rotate 3D sphere smoothly around slightly tilted solar axis.
    vec3 sp = vec3(p.x, p.y, z);
    sp.yz = rot2(0.18) * sp.yz;
    sp.xz = rot2(t * 0.05) * sp.xz;

    // 3D domain-warped FBM for rich boiling convection & crisp fine granulation.
    vec3 warp = vec3(
      fbm3(sp * 2.5 + vec3(0.0, t * 0.055, 0.0)),
      fbm3(sp * 2.5 + vec3(5.2, 1.3, -t * 0.05)),
      fbm3(sp * 2.5 + vec3(1.7, 9.2, t * 0.045))
    ) - 0.5;

    float coarse = fbm(sp * 3.6 + warp * 1.35 + vec3(0.0, 0.0, t * 0.08));
    float fine   = fbm(sp * 10.5 - warp * 0.75 + vec3(t * 0.065, -t * 0.045, 0.0));
    float micro  = snoise(sp * 24.0 + warp * 1.15 + vec3(0.0, t * 0.12, 0.0)) * 0.5 + 0.5;

    // Scattered incandescent active regions across the solar face.
    float activePatch = smoothstep(0.55, 0.85, fbm3(sp * 2.2 + warp * 0.65));

    // Rich convective contrast: blazing yellow cells with glowing orange intergranular veins.
    float heat = 0.36 + coarse * 0.44 + (fine - 0.5) * 0.34 + (micro - 0.5) * 0.16;
    heat += activePatch * 0.30;

    // Subtle deeper orange magnetic crevices.
    float crevices = smoothstep(0.28, 0.14, coarse) * smoothstep(0.48, 0.24, fine);
    heat -= crevices * 0.26;

    // Gentle realistic limb darkening: blazing yellow across most of the disc,
    // warming to rich fiery tangerine at the horizon.
    float limb = pow(max(z, 0.001), 0.36);
    heat = heat * mix(0.46, 1.04, limb);

    float rimGlow = pow(1.0 - z, 3.0) * (0.24 + 0.24 * fine);
    discCol = solarRamp(heat) + vec3(1.0, 0.50, 0.05) * rimGlow;
    discCol += vec3(0.18, 0.15, 0.04) * smoothstep(0.74, 1.0, heat);
  }

  // --------------------------------------------------- 4. Clean Straight-Alpha Composite
  // Composite flares over corona in straight color space so alpha never darkens the glow!
  float outerAlpha = max(coronaAlpha, flareAlpha);
  float flareBlend = flareAlpha / max(flareAlpha + coronaAlpha * 0.55, 0.001);
  vec3 outerCol = mix(coronaHue, flareHue, clamp(flareBlend * (0.55 + 0.45 * flareAlpha), 0.0, 1.0));

  vec3 col = mix(outerCol, discCol, discMask);
  // Subtle bright flash right where eruptions break off the boiling photosphere edge.
  col = mix(col, flareHue, flareAlpha * 0.35 * discMask * (1.0 - smoothstep(0.84, 0.98, r)));

  float alpha = max(outerAlpha, discMask);

  // Gentle highlight roll-off keeping golden luminosity rich without clipping harsh white.
  col = clamp(col / (1.0 + col * 0.12) * 1.12, 0.0, 1.0);

  // Premultiply ONCE at the very end for crisp, clean compositing on both dark & light themes.
  gl_FragColor = vec4(col * alpha, alpha);
}
`;

function compileShader(
  gl: WebGLRenderingContext,
  type: number,
  source: string,
): WebGLShader | null {
  const shader = gl.createShader(type);
  if (!shader) return null;
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    gl.deleteShader(shader);
    return null;
  }
  return shader;
}

/**
 * The solar system's star: a real-time WebGL 3D procedural photosphere with
 * boiling convection granulation, blazing incandescent active regions,
 * volumetric fiery orange coronal streamers, and wispy animated solar
 * prominences erupting off the limb.
 */
export function Sun({
  active = false,
  paused = false,
  className,
}: {
  active?: boolean;
  /** Out of sight (the camera is inside a planet): stop rendering. */
  paused?: boolean;
  className?: string;
}) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const activeRef = useRef(active);
  const pausedRef = useRef(paused);
  useEffect(() => {
    activeRef.current = active;
  }, [active]);
  useEffect(() => {
    pausedRef.current = paused;
  }, [paused]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;

    let gl: WebGLRenderingContext | null = null;
    try {
      gl = canvas.getContext('webgl', {
        alpha: true,
        antialias: true,
        depth: false,
        stencil: false,
        premultipliedAlpha: true,
        powerPreference: 'low-power',
      });
    } catch {
      return;
    }
    if (!gl) return;

    const vs = compileShader(gl, gl.VERTEX_SHADER, VERTEX_SHADER);
    const fs = compileShader(gl, gl.FRAGMENT_SHADER, FRAGMENT_SHADER);
    if (!vs || !fs) {
      if (vs) gl.deleteShader(vs);
      if (fs) gl.deleteShader(fs);
      return;
    }

    const program = gl.createProgram();
    if (!program) {
      gl.deleteShader(vs);
      gl.deleteShader(fs);
      return;
    }
    gl.attachShader(program, vs);
    gl.attachShader(program, fs);
    gl.linkProgram(program);
    gl.deleteShader(vs);
    gl.deleteShader(fs);

    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
      gl.deleteProgram(program);
      return;
    }

    const buffer = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
    gl.bufferData(
      gl.ARRAY_BUFFER,
      new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]),
      gl.STATIC_DRAW,
    );

    const aPos = gl.getAttribLocation(program, 'aPos');
    const uTime = gl.getUniformLocation(program, 'uTime');
    const uLight = gl.getUniformLocation(program, 'uLight');

    gl.useProgram(program);
    gl.enableVertexAttribArray(aPos);
    gl.vertexAttribPointer(aPos, 2, gl.FLOAT, false, 0, 0);

    const isLight = () => document.documentElement.dataset.theme === 'light';
    const motionQuery =
      typeof window.matchMedia === 'function'
        ? window.matchMedia('(prefers-reduced-motion: reduce)')
        : null;

    let width = 0;
    let height = 0;
    // The layout size, not getBoundingClientRect: that includes the camera's
    // zoom transform (up to 14x), which would grow the canvas ~200 times over
    // and reallocate it on every frame of the flight.
    const syncSize = () => {
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const nextW = Math.max(2, Math.round(canvas.clientWidth * dpr));
      const nextH = Math.max(2, Math.round(canvas.clientHeight * dpr));
      if (nextW !== width || nextH !== height) {
        width = nextW;
        height = nextH;
        canvas.width = width;
        canvas.height = height;
        gl.viewport(0, 0, width, height);
      }
    };

    // Start at a lively phase so the hero eruptions are visible right away.
    let simTime = 3.6;
    let lastNow = performance.now();
    let raf = 0;

    const draw = () => {
      syncSize();
      gl.clearColor(0, 0, 0, 0);
      gl.clear(gl.COLOR_BUFFER_BIT);
      gl.uniform1f(uTime, simTime);
      gl.uniform1f(uLight, isLight() ? 1.0 : 0.0);
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
    };

    const tick = (now: number) => {
      const dt = Math.min(0.1, Math.max(0, (now - lastNow) / 1000));
      lastNow = now;
      if (!document.hidden && !pausedRef.current) {
        simTime += dt * (activeRef.current ? 1.25 : 0.85);
        draw();
      }
      raf = requestAnimationFrame(tick);
    };

    const startOrStatic = () => {
      cancelAnimationFrame(raf);
      raf = 0;
      draw();
      if (!motionQuery?.matches) {
        lastNow = performance.now();
        raf = requestAnimationFrame(tick);
      }
    };

    startOrStatic();

    const resizeObserver =
      typeof ResizeObserver !== 'undefined'
        ? new ResizeObserver(() => draw())
        : null;
    resizeObserver?.observe(canvas);

    const themeObserver = new MutationObserver(() => draw());
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme'],
    });

    const onMotionChange = () => startOrStatic();
    motionQuery?.addEventListener('change', onMotionChange);

    return () => {
      cancelAnimationFrame(raf);
      resizeObserver?.disconnect();
      themeObserver.disconnect();
      motionQuery?.removeEventListener('change', onMotionChange);
      gl.deleteBuffer(buffer);
      gl.deleteProgram(program);
    };
  }, []);

  return (
    <span
      className={cn('sun block', className)}
      data-active={active || undefined}
      aria-hidden
    >
      <canvas ref={canvasRef} className="sun-canvas" />
    </span>
  );
}
