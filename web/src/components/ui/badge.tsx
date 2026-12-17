import * as React from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/lib/utils';

const badgeVariants = cva(
  'inline-flex h-5 items-center gap-1.5 whitespace-nowrap rounded-full border px-2 text-2xs leading-none font-medium tabular-nums',
  {
    variants: {
      variant: {
        default: 'border-transparent bg-primary text-primary-foreground',
        secondary: 'border-transparent bg-secondary text-secondary-foreground',
        outline: 'border-input bg-transparent text-muted-foreground',
        soft: 'border-transparent',
      },
      tone: {
        neutral: '',
        success: '',
        warning: '',
        danger: '',
        info: '',
        violet: '',
      },
      // Badges are always pills; kept so existing callers still type-check.
      pill: {
        false: '',
        true: '',
      },
    },
    compoundVariants: [
      {
        variant: 'soft',
        tone: 'neutral',
        className: 'border-border-strong/25 bg-muted text-muted-foreground',
      },
      {
        variant: 'soft',
        tone: 'success',
        className: 'border-success/22 bg-success-soft text-success',
      },
      {
        variant: 'soft',
        tone: 'warning',
        className: 'border-warning/22 bg-warning-soft text-warning',
      },
      {
        variant: 'soft',
        tone: 'danger',
        className: 'border-destructive/22 bg-destructive-soft text-destructive',
      },
      {
        variant: 'soft',
        tone: 'info',
        className: 'border-info/22 bg-info-soft text-info',
      },
      {
        variant: 'soft',
        tone: 'violet',
        className: 'border-violet/22 bg-violet-soft text-violet',
      },
      {
        variant: 'outline',
        tone: 'success',
        className: 'border-success/40 text-success',
      },
      {
        variant: 'outline',
        tone: 'warning',
        className: 'border-warning/40 text-warning',
      },
      {
        variant: 'outline',
        tone: 'danger',
        className: 'border-destructive/40 text-destructive',
      },
      {
        variant: 'outline',
        tone: 'info',
        className: 'border-info/40 text-info',
      },
      {
        variant: 'outline',
        tone: 'violet',
        className: 'border-violet/40 text-violet',
      },
    ],
    defaultVariants: {
      variant: 'secondary',
      tone: 'neutral',
      pill: false,
    },
  },
);

export interface BadgeProps
  extends React.ComponentProps<'span'>, VariantProps<typeof badgeVariants> {}

function Badge({ className, variant, tone, pill, ...props }: BadgeProps) {
  return (
    <span
      className={cn(badgeVariants({ variant, tone, pill }), className)}
      {...props}
    />
  );
}

export { Badge, badgeVariants };
