import { useState } from 'react';
import { ExternalLink, FileCode2, FileText } from 'lucide-react';
import type { SkillFile } from '@/api/queries';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';

export interface SkillPreviewData {
  slug: string;
  name: string;
  description?: string;
  content: string;
  files?: SkillFile[];
  sourceRepo?: string;
  sourceUrl?: string;
}

export function SkillPreviewDialog({
  skill,
  onClose,
  primaryAction,
}: {
  skill: SkillPreviewData | null;
  onClose: () => void;
  primaryAction?: {
    label: string;
    busy?: boolean;
    disabled?: boolean;
    onClick: () => void;
  };
}) {
  const [selectedFile, setSelectedFile] = useState<string>('SKILL.md');

  if (!skill) return null;

  const files = skill.files ?? [];
  const activeFile =
    selectedFile === 'SKILL.md'
      ? { path: 'SKILL.md', content: skill.content, executable: false }
      : (files.find((f) => f.path === selectedFile) ?? {
          path: 'SKILL.md',
          content: skill.content,
          executable: false,
        });

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex max-h-[85vh] max-w-3xl flex-col">
        <DialogHeader>
          <div className="flex flex-wrap items-center gap-2 pr-6">
            <DialogTitle>{skill.name || skill.slug}</DialogTitle>
            <Badge variant="outline" className="font-mono text-2xs">
              {skill.slug}
            </Badge>
            {skill.sourceRepo && (
              <Badge variant="secondary" className="font-mono text-2xs">
                {skill.sourceRepo}
              </Badge>
            )}
          </div>
          {skill.description && (
            <DialogDescription>{skill.description}</DialogDescription>
          )}
        </DialogHeader>

        {files.length > 0 && (
          <div className="flex flex-wrap gap-1.5 border-b border-border pb-2.5">
            <button
              type="button"
              onClick={() => setSelectedFile('SKILL.md')}
              className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-mono text-xs transition-colors ${
                activeFile.path === 'SKILL.md'
                  ? 'bg-accent text-accent-foreground font-medium'
                  : 'text-muted-foreground hover:bg-muted hover:text-foreground'
              }`}
            >
              <FileText className="size-3" />
              SKILL.md
            </button>
            {files.map((f) => (
              <button
                key={f.path}
                type="button"
                onClick={() => setSelectedFile(f.path)}
                className={`inline-flex items-center gap-1 rounded-md px-2 py-1 font-mono text-xs transition-colors ${
                  activeFile.path === f.path
                    ? 'bg-accent text-accent-foreground font-medium'
                    : 'text-muted-foreground hover:bg-muted hover:text-foreground'
                }`}
              >
                <FileCode2 className="size-3" />
                {f.path}
              </button>
            ))}
          </div>
        )}

        <div className="min-h-0 flex-1 overflow-auto rounded-lg border border-border bg-muted/40 p-3.5">
          <pre className="whitespace-pre-wrap break-words font-mono text-xs leading-relaxed text-foreground">
            {activeFile.content}
          </pre>
        </div>

        <DialogFooter className="flex-wrap justify-between gap-2 sm:justify-between">
          <div>
            {skill.sourceUrl && (
              <a
                href={skill.sourceUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
              >
                View source
                <ExternalLink className="size-3" />
              </a>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="outline" size="sm" onClick={onClose}>
              Close
            </Button>
            {primaryAction && (
              <Button
                type="button"
                size="sm"
                disabled={primaryAction.disabled || primaryAction.busy}
                onClick={primaryAction.onClick}
              >
                {primaryAction.label}
              </Button>
            )}
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
