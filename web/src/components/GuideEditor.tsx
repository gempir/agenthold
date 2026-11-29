import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { mySettingsQuery } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';

/** The AGENTS.md template for one kind of thread, editable with its default. */
export function GuideEditor({
  field,
  title,
  description,
  value,
  fallback,
}: {
  field: 'projectGuide' | 'homeGuide';
  title: string;
  description: string;
  /** The template in effect. */
  value: string;
  /** The built-in default. */
  fallback: string;
}) {
  const qc = useQueryClient();
  const [text, setText] = useState(value);
  const save = useMutation({
    mutationFn: (next: string) =>
      unwrap(api.PUT('/me/settings', { body: { [field]: next } })),
    onSuccess: (s) => {
      qc.setQueryData(mySettingsQuery.queryKey, s);
      setText(s[field]);
    },
  });
  return (
    <section className="grid gap-2">
      <label className="grid gap-1.5 text-sm font-medium">
        {title}
        <Textarea
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            save.reset();
          }}
          rows={14}
          maxLength={20000}
          spellCheck={false}
          className="font-mono text-xs"
        />
      </label>
      <p className="text-xs text-muted-foreground">{description}</p>
      <div className="flex items-center gap-2">
        <Button
          size="sm"
          disabled={save.isPending || text === value}
          onClick={() => save.mutate(text)}
        >
          Save
        </Button>
        <Button
          size="sm"
          variant="ghost"
          disabled={save.isPending || text === fallback}
          onClick={() => save.mutate('')}
        >
          Reset to default
        </Button>
        {save.isSuccess && (
          <span role="status" className="text-xs text-success">
            Saved.
          </span>
        )}
      </div>
      <ErrorText error={save.error} />
    </section>
  );
}
