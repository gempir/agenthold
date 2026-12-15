import { Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { type KVRow } from './toolInput';

export function KeyValueEditor({
  label,
  addLabel,
  keyPlaceholder,
  valuePlaceholder,
  rows,
  onChange,
}: {
  label: string;
  addLabel: string;
  keyPlaceholder: string;
  valuePlaceholder: string;
  rows: KVRow[];
  onChange: (next: KVRow[]) => void;
}) {
  return (
    <div className="grid gap-1.5">
      <div className="flex items-center justify-between">
        <span className="text-xs font-medium">{label}</span>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={() => onChange([...rows, { key: '', value: '' }])}
        >
          <Plus className="size-3" /> {addLabel}
        </Button>
      </div>
      {rows.map((row, idx) => (
        <div key={idx} className="flex gap-2">
          <Input
            className="font-mono text-xs"
            placeholder={keyPlaceholder}
            value={row.key}
            onChange={(e) =>
              onChange(
                rows.map((x, i) =>
                  i === idx ? { ...x, key: e.target.value } : x,
                ),
              )
            }
          />
          <Input
            className="font-mono text-xs"
            placeholder={valuePlaceholder}
            value={row.value}
            onChange={(e) =>
              onChange(
                rows.map((x, i) =>
                  i === idx ? { ...x, value: e.target.value } : x,
                ),
              )
            }
          />
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => onChange(rows.filter((_, i) => i !== idx))}
          >
            <X className="size-3.5" />
          </Button>
        </div>
      ))}
    </div>
  );
}
