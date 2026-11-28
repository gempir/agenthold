import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import { cn } from '@/lib/utils';

// Native <select>: accessible and mobile-friendly out of the box, and keeps
// us off a second Radix dependency. Swap for shadcn's Radix select if we ever
// need custom option rendering.
function Select({ className, ...props }: React.ComponentProps<'select'>) {
  return (
    <span
      className={cn('relative inline-flex h-8 items-center text-sm', className)}
    >
      <select
        className="h-full w-full cursor-pointer appearance-none rounded-md border border-input bg-card pl-2.5 pr-8 text-[length:inherit] leading-[inherit] text-foreground transition-colors hover:border-border-strong focus-visible:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
        {...props}
      />
      <ChevronDown
        aria-hidden
        className="pointer-events-none absolute right-2.5 size-3.5 text-muted-foreground"
      />
    </span>
  );
}

export { Select };
