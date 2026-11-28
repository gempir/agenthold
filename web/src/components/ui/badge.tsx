import * as React from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/lib/utils';

const badgeVariants = cva(
  'inline-flex items-center gap-1 whitespace-nowrap border px-1.5 py-0.5 text-2xs leading-none font-medium',
  {
    variants: {
      variant: {
        default: 'border-transparent bg-primary text-primary-foreground',
        secondary: 'border-transparent bg-secondary text-secondary-foreground',
        outline: 'border-border bg-transparent text-muted-foreground',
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
      pill: {
        false: 'rounded-md',
        true: 'rounded-full px-2 py-1',
      },
    },
    compoundVariants: [
      {
        variant: 'soft',
        tone: 'neutral',
        className: 'border-border bg-muted text-muted-foreground',
      },
      {
        variant: 'soft',
        tone: 'success',
        className: 'border-success/25 bg-success-soft text-success',
      },
      {
        variant: 'soft',
        tone: 'warning',
        className: 'border-warning/25 bg-warning-soft text-warning',
      },
      {
        variant: 'soft',
        tone: 'danger',
        className: 'border-destructive/25 bg-destructive-soft text-destructive',
      },
      {
        variant: 'soft',
        tone: 'info',
        className: 'border-info/25 bg-info-soft text-info',
      },
      {
        variant: 'soft',
        tone: 'violet',
        className: 'border-violet/25 bg-violet-soft text-violet',
      },
      {
        variant: 'outline',
        tone: 'success',
        className: 'border-success/30 text-success',
      },
      {
        variant: 'outline',
        tone: 'warning',
        className: 'border-warning/30 text-warning',
      },
      {
        variant: 'outline',
        tone: 'danger',
        className: 'border-destructive/30 text-destructive',
      },
      {
        variant: 'outline',
        tone: 'info',
        className: 'border-info/30 text-info',
      },
      {
        variant: 'outline',
        tone: 'violet',
        className: 'border-violet/30 text-violet',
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
