import { useId } from 'react';
import { Textarea } from '@/components/ui/textarea';

export function AgentInstructionsInput({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const id = useId();
  return (
    <div className="grid gap-1">
      <label htmlFor={id} className="text-sm">
        AGENTS.md
      </label>
      <Textarea
        id={id}
        aria-describedby={`${id}-help`}
        className="min-w-0 resize-y font-mono"
        rows={4}
        maxLength={16000}
        placeholder="Describe the agent’s role, workflow, and response style."
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
      <p id={`${id}-help`} className="text-xs text-muted-foreground">
        Markdown instructions for this agent across all threads, including
        projects. Changes apply from the next message.
      </p>
    </div>
  );
}
