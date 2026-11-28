import type { ReactNode } from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/lib/utils';

const noticeVariants = cva(
  'flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border px-3 py-2 text-sm',
  {
    variants: {
      tone: {
        neutral: 'border-border bg-card text-muted-foreground',
        info: 'border-info/30 bg-info-soft text-foreground',
        warning: 'border-warning/30 bg-warning-soft text-foreground',
        danger: 'border-destructive/30 bg-destructive-soft text-destructive',
        success: 'border-success/30 bg-success-soft text-foreground',
      },
    },
    defaultVariants: {
      tone: 'neutral',
    },
  },
);

export interface NoticeProps
  extends React.ComponentProps<'div'>, VariantProps<typeof noticeVariants> {
  icon?: ReactNode;
  action?: ReactNode;
}

export function Notice({
  tone,
  icon,
  action,
  className,
  children,
  ...props
}: NoticeProps) {
  return (
    <div className={cn(noticeVariants({ tone }), className)} {...props}>
      {icon && <span className="shrink-0">{icon}</span>}
      <div className="min-w-0 flex-1">{children}</div>
      {action && (
        <div className="flex shrink-0 items-center gap-2">{action}</div>
      )}
    </div>
  );
}
