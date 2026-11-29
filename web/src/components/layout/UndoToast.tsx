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
      className="material materialize fixed bottom-16 left-3 z-50 flex origin-bottom-left items-center gap-3 rounded-xl border border-border py-1.5 pr-1.5 pl-3 text-sm text-popover-foreground starting:translate-y-2"
    >
      <span>{action.label}</span>
      <button
        type="button"
        className="cursor-pointer pressable rounded-lg bg-selected px-2.5 py-1 text-xs font-medium text-foreground hover:bg-hover"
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
