import { useEffect, useId, useRef } from 'react';
import { Dices } from 'lucide-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';

/**
 * Agent name field with a live preview of the agent's generated blob avatar
 * and a button to roll a new cute single-word name.
 */
export function AgentNameInput({
  value,
  onChange,
  onReroll,
  selectOnMount = false,
}: {
  value: string;
  onChange: (value: string) => void;
  onReroll: () => void;
  /** Highlight a pre-filled generated name so typing replaces it immediately. */
  selectOnMount?: boolean;
}) {
  const id = useId();
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (selectOnMount) inputRef.current?.select();
  }, [selectOnMount]);

  const trimmed = value.trim();

  return (
    <div className="grid gap-1 text-sm">
      <label htmlFor={id}>Name</label>
      <div className="flex items-center gap-2">
        <AgentAvatar
          name={trimmed || 'agent'}
          className={cn('size-7 transition-opacity', !trimmed && 'opacity-35')}
        />
        <Input
          ref={inputRef}
          id={id}
          required
          autoFocus
          value={value}
          placeholder="Pick a name"
          onChange={(e) => onChange(e.target.value)}
        />
        <Button
          type="button"
          variant="outline"
          size="icon"
          onClick={onReroll}
          aria-label="Generate random name"
          title="Generate random name"
          className="shrink-0"
        >
          <Dices className="size-4" aria-hidden />
        </Button>
      </div>
    </div>
  );
}
