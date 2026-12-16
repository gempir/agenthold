import { RotateCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { VIEWPORTS, type ViewportId, viewportSize } from './browserGeometry';

export function ViewportPicker({
  value,
  rotated,
  allowFill,
  onChange,
  onRotate,
}: {
  value: ViewportId;
  rotated: boolean;
  allowFill: boolean;
  onChange: (v: ViewportId) => void;
  onRotate: () => void;
}) {
  const size = viewportSize(value, rotated);
  return (
    <div className="flex items-center gap-1">
      <select
        aria-label="Viewport"
        value={value}
        onChange={(e) => onChange(e.target.value as ViewportId)}
        className="h-7 rounded-md border border-input bg-transparent px-1.5 text-xs"
      >
        {VIEWPORTS.filter((v) => allowFill || v.id !== 'fill').map((v) => (
          <option key={v.id} value={v.id}>
            {v.label}
            {v.width ? ` ${v.width}×${v.height}` : ''}
          </option>
        ))}
      </select>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label="Rotate viewport"
        title="Rotate"
        disabled={!size}
        aria-pressed={rotated}
        onClick={onRotate}
      >
        <RotateCw className="size-3.5" />
      </Button>
    </div>
  );
}
