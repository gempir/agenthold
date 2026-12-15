import { Check, Settings2 } from 'lucide-react';
import { Menu, MenuItem } from '@/components/ui/menu';
import { useThreadViewPrefs } from '@/lib/threadViewPrefs';
import { cn } from '@/lib/utils';

/** The thread view's options, under the composer. They hold for every thread in this browser. */
export function ThreadViewSettings() {
  const [prefs, setPrefs] = useThreadViewPrefs();
  return (
    <Menu
      align="end"
      side="top"
      className="w-64"
      trigger={({ open, toggle }) => (
        <button
          type="button"
          aria-label="Thread view settings"
          title="Thread view settings"
          aria-haspopup="menu"
          aria-expanded={open}
          onClick={toggle}
          className={cn(
            'pressable flex size-6 shrink-0 items-center justify-center rounded-md text-subtle-foreground hover:bg-hover hover:text-foreground',
            open && 'bg-hover text-foreground',
          )}
        >
          <Settings2 className="size-3.5" aria-hidden />
        </button>
      )}
    >
      {() => (
        <>
          <p className="px-2 pt-1 pb-1.5 text-2xs font-medium text-subtle-foreground">
            Thread view
          </p>
          <MenuItem
            role="menuitemcheckbox"
            aria-checked={prefs.expandWork}
            onClick={() => setPrefs({ expandWork: !prefs.expandWork })}
            className="items-start"
          >
            <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
              {prefs.expandWork && <Check className="size-3.5" aria-hidden />}
            </span>
            <span className="grid gap-0.5">
              <span>Expand tool calls and thinking</span>
              <span className="text-2xs text-subtle-foreground">
                Otherwise folded, showing the latest step while the agent works.
              </span>
            </span>
          </MenuItem>
        </>
      )}
    </Menu>
  );
}
