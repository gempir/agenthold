import { useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import {
  Check,
  ChevronDown,
  Link2,
  MoreHorizontal,
  Settings2,
  Share2,
  Undo2,
} from 'lucide-react';
import type { Session } from '@/api/queries';
import { Menu, MenuItem, MenuSeparator } from '@/components/ui/menu';
import { cn } from '@/lib/utils';

/**
 * The thread's actions in the top bar as one split button: Settle (or
 * Unsettle) on the left, and a menu with sharing, the thread's link and the
 * agent's settings on the right. Those who may only view get the menu alone.
 */
export function ThreadActions({
  agentId,
  session,
  canUse,
  settling,
  onSettle,
  onShare,
}: {
  agentId: string;
  session: Session;
  canUse: boolean;
  settling: boolean;
  onSettle: () => void;
  onShare: () => void;
}) {
  const navigate = useNavigate();
  const [copied, setCopied] = useState(false);
  const settled = !!session.settledAt;
  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(window.location.href);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // No clipboard (an insecure context).
    }
  };
  const half =
    'pressable flex h-7 items-center gap-1.5 text-xs font-medium text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:opacity-50';
  return (
    <div
      role="group"
      aria-label="Thread actions"
      className="ml-1 flex shrink-0 items-center rounded-full bg-hover"
    >
      {canUse && (
        <button
          type="button"
          disabled={settling}
          title={
            settled
              ? 'Unsettle: move the thread back to the active list'
              : 'Settle: mark the thread done and move it out of the active list'
          }
          aria-label={settled ? 'Unsettle thread' : 'Settle thread'}
          onClick={onSettle}
          className={cn(half, 'rounded-l-full pr-2 pl-2.5')}
        >
          {settled ? (
            <Undo2 className="size-3.5" aria-hidden />
          ) : (
            <Check className="size-3.5" aria-hidden />
          )}
          <span className="hidden @lg/topbar:inline">
            {settled ? 'Unsettle' : 'Settle'}
          </span>
        </button>
      )}
      {canUse && <span aria-hidden className="h-3.5 w-px bg-border" />}
      <Menu
        align="end"
        className="w-56"
        trigger={({ open, toggle }) => (
          <button
            type="button"
            aria-label="More thread actions"
            title="More: share the thread, copy its link, agent settings"
            aria-haspopup="menu"
            aria-expanded={open}
            onClick={toggle}
            className={cn(
              half,
              canUse ? 'rounded-r-full pr-2 pl-1.5' : 'rounded-full px-2',
              open && 'bg-selected text-foreground',
            )}
          >
            {canUse ? (
              <ChevronDown
                className={cn(
                  'size-3.5 transition-transform duration-200',
                  open && 'rotate-180',
                )}
                aria-hidden
              />
            ) : (
              <MoreHorizontal className="size-4" aria-hidden />
            )}
          </button>
        )}
      >
        {(close) => (
          <>
            <MenuItem
              onClick={() => {
                close();
                onShare();
              }}
            >
              <Share2 className="size-4 text-muted-foreground" aria-hidden />
              Share thread…
            </MenuItem>
            <MenuItem
              onClick={() => {
                void copyLink();
              }}
            >
              {copied ? (
                <Check className="size-4 text-success" aria-hidden />
              ) : (
                <Link2 className="size-4 text-muted-foreground" aria-hidden />
              )}
              {copied ? 'Link copied' : 'Copy link'}
            </MenuItem>
            <MenuSeparator />
            <MenuItem
              onClick={() => {
                close();
                void navigate({
                  to: '/a/$agentId/settings',
                  params: { agentId },
                });
              }}
            >
              <Settings2 className="size-4 text-muted-foreground" aria-hidden />
              Agent settings
            </MenuItem>
          </>
        )}
      </Menu>
    </div>
  );
}
