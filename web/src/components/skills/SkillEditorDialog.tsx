import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Loader2, Plus, X } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import type { Skill, SkillFile, SkillInput } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';

function slugifySkill(s: string): string {
  return s
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^[-_]+|[-_]+$/g, '')
    .slice(0, 64);
}

const STARTER_CONTENT = `---
name: my-skill
description: Describe when agents should activate this skill.
---

# My Skill

Step-by-step instructions and conventions for agents.
`;

export function SkillEditorDialog({
  agentId,
  existing,
  onClose,
  onSaved,
}: {
  agentId?: string;
  existing?: Skill;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const isAgent = !!agentId;
  const [name, setName] = useState(existing?.name ?? '');
  const [slug, setSlug] = useState(existing?.slug ?? '');
  const [slugTouched, setSlugTouched] = useState(!!existing);
  const [description, setDescription] = useState(existing?.description ?? '');
  const [content, setContent] = useState(existing?.content ?? STARTER_CONTENT);
  const [files, setFiles] = useState<SkillFile[]>(existing?.files ?? []);
  const [enabled, setEnabled] = useState(existing?.enabled ?? true);

  const saveMut = useMutation({
    mutationFn: async () => {
      const body: SkillInput = {
        slug: slug.trim() || undefined,
        name: name.trim() || undefined,
        description: description.trim() || undefined,
        content,
        files: files
          .filter((f) => f.path.trim() !== '')
          .map((f) => ({
            path: f.path.trim(),
            content: f.content,
            ...(f.executable ? { executable: true } : {}),
          })),
        enabled,
      };
      if (agentId) {
        if (existing) {
          await unwrap(
            api.PUT('/agents/{agentId}/skills/{skillId}', {
              params: { path: { agentId, skillId: existing.id } },
              body,
            }),
          );
        } else {
          await unwrap(
            api.POST('/agents/{agentId}/skills', {
              params: { path: { agentId } },
              body,
            }),
          );
        }
      } else if (existing) {
        await unwrap(
          api.PUT('/skills/{skillId}', {
            params: { path: { skillId: existing.id } },
            body,
          }),
        );
      } else {
        await unwrap(api.POST('/skills', { body }));
      }
    },
    onSuccess: async () => {
      await onSaved();
      onClose();
    },
  });

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex max-h-[90vh] max-w-2xl flex-col">
        <DialogHeader>
          <DialogTitle>
            {existing
              ? `Edit ${existing.name}`
              : isAgent
                ? 'New agent skill'
                : 'New global skill'}
          </DialogTitle>
          <DialogDescription>
            {isAgent
              ? 'Agent skills are synced into this agent across Claude Code, Codex, OpenCode, and Antigravity alongside organization skills.'
              : 'Global skills are synced to every agent in the organization across Claude Code, Codex, OpenCode, and Antigravity.'}
          </DialogDescription>
        </DialogHeader>

        <form
          className="grid min-h-0 flex-1 gap-3.5 overflow-y-auto pr-1"
          onSubmit={(e) => {
            e.preventDefault();
            saveMut.mutate();
          }}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="grid gap-1 text-xs">
              <span className="font-medium">Name</span>
              <Input
                value={name}
                onChange={(e) => {
                  const v = e.target.value;
                  setName(v);
                  if (!slugTouched) setSlug(slugifySkill(v));
                }}
                placeholder="React Best Practices"
              />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="font-medium">Slug (directory name)</span>
              <Input
                value={slug}
                onChange={(e) => {
                  setSlugTouched(true);
                  setSlug(e.target.value);
                }}
                placeholder="react-best-practices"
                className="font-mono"
              />
            </label>
          </div>

          <label className="grid gap-1 text-xs">
            <span className="font-medium">Description</span>
            <Input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="When agents should activate and apply this skill"
            />
          </label>

          <label className="grid gap-1 text-xs">
            <span className="font-medium">SKILL.md content</span>
            <Textarea
              rows={12}
              value={content}
              onChange={(e) => setContent(e.target.value)}
              className="font-mono text-xs leading-relaxed"
              placeholder="---\nname: my-skill\ndescription: ...\n---\n\n# Instructions"
              required
            />
          </label>

          <div className="grid gap-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium">
                Companion files (optional)
              </span>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() =>
                  setFiles((prev) => [
                    ...prev,
                    { path: '', content: '', executable: false },
                  ])
                }
              >
                <Plus className="size-3" />
                Add file
              </Button>
            </div>
            {files.map((f, idx) => (
              <div
                key={idx}
                className="grid gap-2 rounded-md border border-border bg-card/50 p-2.5"
              >
                <div className="flex items-center gap-2">
                  <Input
                    value={f.path}
                    onChange={(e) =>
                      setFiles((prev) =>
                        prev.map((item, i) =>
                          i === idx ? { ...item, path: e.target.value } : item,
                        ),
                      )
                    }
                    placeholder="references/guide.md or scripts/check.sh"
                    className="font-mono text-xs"
                  />
                  <label className="flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground">
                    <Checkbox
                      checked={!!f.executable}
                      onChange={(e) =>
                        setFiles((prev) =>
                          prev.map((item, i) =>
                            i === idx
                              ? { ...item, executable: e.target.checked }
                              : item,
                          ),
                        )
                      }
                    />
                    +x
                  </label>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    aria-label="Remove file"
                    onClick={() =>
                      setFiles((prev) => prev.filter((_, i) => i !== idx))
                    }
                  >
                    <X className="size-3.5" />
                  </Button>
                </div>
                <Textarea
                  rows={4}
                  value={f.content}
                  onChange={(e) =>
                    setFiles((prev) =>
                      prev.map((item, i) =>
                        i === idx ? { ...item, content: e.target.value } : item,
                      ),
                    )
                  }
                  placeholder="File contents..."
                  className="font-mono text-xs"
                />
              </div>
            ))}
          </div>

          <label className="flex items-center gap-2 text-xs">
            <Checkbox
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            <span>
              {isAgent
                ? 'Enabled on this agent'
                : 'Enabled for all agents in the organization'}
            </span>
          </label>

          <ErrorText error={saveMut.error} />

          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={saveMut.isPending}>
              {saveMut.isPending && (
                <Loader2 className="size-3.5 animate-spin" />
              )}
              {existing ? 'Save changes' : 'Create skill'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
