import * as React from 'react';
import { cn } from '@/lib/utils';

function Checkbox({
  className,
  ...props
}: Omit<React.ComponentProps<'input'>, 'type'>) {
  return (
    <input
      type="checkbox"
      // Styled for every checkbox in index.css (base layer).
      className={cn('shrink-0', className)}
      {...props}
    />
  );
}

export { Checkbox };
