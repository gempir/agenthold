import { useId } from 'react';
import { cn } from '@/lib/utils';

/** The agenthold logo, the app icon: a small banded sun on the edge of a
 * night-sky tile, four orbits and a planet on each. Flat, fixed colors.
 * Same artwork as favicon.svg. */
export function AppIcon({ className }: { className?: string }) {
  const clip = `${useId().replace(/[^\w-]/g, '')}t`;
  return (
    <svg
      viewBox="0 0 64 64"
      aria-hidden
      className={cn('size-6 shrink-0', className)}
    >
      <defs>
        <clipPath id={clip}>
          <rect width="64" height="64" rx="15" />
        </clipPath>
      </defs>
      <g clipPath={`url(#${clip})`}>
        <rect width="64" height="64" fill="#050506" />
        <g fill="none" stroke="#f2f2f4" strokeOpacity=".16">
          <circle cx="60" cy="32" r="22" />
          <circle cx="60" cy="32" r="33" />
          <circle cx="60" cy="32" r="44" />
          <circle cx="60" cy="32" r="55" />
        </g>
        <g fill="#f2f2f4" fillOpacity=".55">
          <circle cx="8" cy="10" r="0.8" />
          <circle cx="22" cy="6" r="0.6" />
          <circle cx="13" cy="28" r="0.55" />
          <circle cx="5" cy="30" r="0.7" />
          <circle cx="24" cy="58" r="0.6" />
          <circle cx="40" cy="7" r="0.55" />
          <circle cx="46" cy="56" r="0.5" />
        </g>
        <circle cx="60" cy="32" r="19" fill="#29230f" />
        <circle cx="60" cy="32" r="15" fill="#ef7f34" />
        <circle cx="60" cy="32" r="11.5" fill="#ffd75a" />
        <circle cx="60" cy="32" r="6" fill="#fffbe6" />
        <circle cx="39.3" cy="24.5" r="3.4" fill="#7ec58b" />
        <circle cx="32.6" cy="50.5" r="5.4" fill="#7eaef5" />
        <circle cx="23.5" cy="7.4" r="4" fill="#e5917f" />
        <circle cx="7.1" cy="47.2" r="3.2" fill="#e9b26a" />
      </g>
      <rect
        x=".5"
        y=".5"
        width="63"
        height="63"
        rx="14.5"
        fill="none"
        stroke="#fff"
        strokeOpacity=".12"
      />
    </svg>
  );
}
