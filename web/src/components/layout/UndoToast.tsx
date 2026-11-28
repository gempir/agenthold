import { useEffect } from 'react';

export interface UndoAction {
  label: string;
  undo: () => void;
}
export function UndoToast({
  action,
  onClose,
}: {
  action: UndoAction | null;
  onClose: () => void;
}) {
  useEffect(() => {
    if (!action) return;
    const timer = window.setTimeout(onClose, 5000);
    const key = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (
        (e.metaKey || e.ctrlKey) &&
        e.key.toLowerCase() === 'z' &&
        !(
          el instanceof HTMLElement &&
          el.closest('input, textarea, [contenteditable="true"]')
        )
      ) {
        e.preventDefault();
        action.undo();
        onClose();
      }
    };
    window.addEventListener('keydown', key);
    return () => {
      clearTimeout(timer);
      window.removeEventListener('keydown', key);
    };
  }, [action, onClose]);
  if (!action) return null;
  return (
    <div
      role="status"
      className="fixed bottom-5 left-5 z-50 flex items-center gap-3 rounded-lg border border-border bg-popover px-3.5 py-2.5 text-sm text-popover-foreground shadow-raised"
    >
      <span>{action.label}</span>
      <button
        type="button"
        className="cursor-pointer rounded-md px-2 py-0.5 text-xs font-medium text-foreground underline underline-offset-2 transition-colors hover:bg-hover"
        onClick={() => {
          action.undo();
          onClose();
        }}
      >
        Undo
      </button>
    </div>
  );
}
