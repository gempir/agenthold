import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Brain,
  Download,
  Globe,
  Lock,
  Pencil,
  Pin,
  PinOff,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentMemoriesQuery,
  agentsQuery,
  projectMemoriesQuery,
  type Memory,
  type MemoryImportMode,
  type MemoryImportResult,
  type MemoryInput,
  type MemoryPatch,
} from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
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
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';
import { relTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';

type MemorySectionProps =
  | { scope: 'project'; projectId: string; canEdit: boolean }
  | { scope: 'agent'; agentId: string; canEdit: boolean };

const EMPTY_MEMORIES: Memory[] = [];

function parseTagsInput(raw: string): string[] {
  return raw
    .split(',')
    .map((t) => t.trim().toLowerCase().replace(/\s+/g, '-'))
    .filter(Boolean);
}

export function MemorySection(props: MemorySectionProps) {
  const qc = useQueryClient();
  const now = useNow(60_000);
  const [search, setSearch] = useState('');
  const [editing, setEditing] = useState<Memory | 'new' | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [importBanner, setImportBanner] = useState<string | null>(null);

  const listQuery = useQuery(
    props.scope === 'project'
      ? projectMemoriesQuery(props.projectId)
      : agentMemoriesQuery(props.agentId),
  );

  const queryKey =
    props.scope === 'project'
      ? (['projects', props.projectId, 'memories'] as const)
      : (['agents', props.agentId, 'memories'] as const);

  const invalidate = () => qc.invalidateQueries({ queryKey });

  const togglePin = useMutation({
    mutationFn: (m: Memory) => {
      const body: MemoryPatch = { pinned: !m.pinned };
      if (props.scope === 'project') {
        return unwrap(
          api.PATCH('/projects/{projectId}/memories/{memoryId}', {
            params: { path: { projectId: props.projectId, memoryId: m.id } },
            body,
          }),
        );
      }
      return unwrap(
        api.PATCH('/agents/{agentId}/memories/{memoryId}', {
          params: { path: { agentId: props.agentId, memoryId: m.id } },
          body,
        }),
      );
    },
    onSuccess: invalidate,
  });

  const del = useMutation({
    mutationFn: (m: Memory) => {
      if (props.scope === 'project') {
        return unwrap(
          api.DELETE('/projects/{projectId}/memories/{memoryId}', {
            params: { path: { projectId: props.projectId, memoryId: m.id } },
          }),
        );
      }
      return unwrap(
        api.DELETE('/agents/{agentId}/memories/{memoryId}', {
          params: { path: { agentId: props.agentId, memoryId: m.id } },
        }),
      );
    },
    onSuccess: invalidate,
  });

  const memories = listQuery.data ?? EMPTY_MEMORIES;
  const filtered = useMemo(() => {
    const tokens = search.trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (!tokens.length) return memories;
    return memories.filter((m) => {
      const hay = `${m.title}\n${m.content}\n${m.tags.join(' ')}`.toLowerCase();
      return tokens.every((t) => hay.includes(t));
    });
  }, [memories, search]);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-48 flex-1">
          <Search
            className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
            aria-hidden
          />
          <Input
            aria-label="Search memories"
            placeholder="Filter by title, content, or tag…"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="pl-9"
          />
        </div>
        {props.canEdit && props.scope === 'agent' && (
          <Button
            variant="outline"
            onClick={() => {
              setImportBanner(null);
              setImportOpen(true);
            }}
          >
            <Download className="size-4" aria-hidden />
            Import from agent
          </Button>
        )}
        {props.canEdit && (
          <Button onClick={() => setEditing('new')}>
            <Plus className="size-4" aria-hidden />
            Add memory
          </Button>
        )}
      </div>

      {importBanner && (
        <div
          role="status"
          className="flex items-center justify-between gap-3 rounded-xl bg-success-soft px-3.5 py-2.5 text-sm text-success"
        >
          <span>{importBanner}</span>
          <button
            type="button"
            aria-label="Dismiss notice"
            className="rounded-md p-1 hover:bg-hover"
            onClick={() => setImportBanner(null)}
          >
            <X className="size-3.5" />
          </button>
        </div>
      )}

      {listQuery.isLoading && <Loading />}
      <ErrorText error={listQuery.error ?? togglePin.error ?? del.error} />

      {!listQuery.isLoading && memories.length === 0 && (
        <div className="flex flex-col items-center justify-center gap-2 rounded-2xl bg-card px-6 py-10 text-center shadow-sm">
          <div className="flex size-10 items-center justify-center rounded-full bg-muted text-muted-foreground">
            <Brain className="size-5" aria-hidden />
          </div>
          <p className="text-sm font-medium">No memories yet</p>
          <p className="max-w-md text-xs text-muted-foreground">
            {props.scope === 'project'
              ? 'Save tricky problems, build quirks, or decisions here. Every agent working on this project gets them indexed into @MEMORY.md automatically.'
              : 'Save preferences, workflows, or machine tips private to this agent, or import memories from another agent.'}
          </p>
        </div>
      )}

      {!listQuery.isLoading && memories.length > 0 && filtered.length === 0 && (
        <p className="py-6 text-center text-sm text-muted-foreground">
          No memories match &ldquo;{search.trim()}&rdquo;.
        </p>
      )}

      <ul aria-label="Memories" className="grid gap-3">
        {filtered.map((m) => (
          <MemoryCard
            key={m.id}
            memory={m}
            now={now}
            canEdit={props.canEdit}
            busy={togglePin.isPending || del.isPending}
            onTogglePin={() => togglePin.mutate(m)}
            onEdit={() => setEditing(m)}
            onDelete={() => {
              if (confirm(`Delete memory “${m.title}”?`)) del.mutate(m);
            }}
          />
        ))}
      </ul>

      {editing !== null && (
        <MemoryEditorDialog
          props={props}
          initial={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            await invalidate();
            setEditing(null);
          }}
        />
      )}

      {props.scope === 'agent' && importOpen && (
        <ImportMemoriesDialog
          targetAgentId={props.agentId}
          existingTitles={
            new Set(memories.map((m) => m.title.trim().toLowerCase()))
          }
          onClose={() => setImportOpen(false)}
          onImported={async (res, sourceName) => {
            await invalidate();
            const parts: string[] = [];
            if (res.imported > 0)
              parts.push(
                `Imported ${res.imported} ${res.imported === 1 ? 'memory' : 'memories'}`,
              );
            if (res.updated > 0) parts.push(`updated ${res.updated}`);
            if (res.skipped > 0) parts.push(`skipped ${res.skipped} existing`);
            setImportBanner(
              parts.length > 0
                ? `${parts.join(', ')} from ${sourceName}.`
                : `No new memories to import from ${sourceName}.`,
            );
            setImportOpen(false);
          }}
        />
      )}
    </div>
  );
}

function MemoryCard({
  memory: m,
  now,
  canEdit,
  busy,
  onTogglePin,
  onEdit,
  onDelete,
}: {
  memory: Memory;
  now: number;
  canEdit: boolean;
  busy: boolean;
  onTogglePin: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const long = m.content.length > 260 || m.content.split('\n').length > 4;

  return (
    <li className="rounded-xl bg-card p-4 shadow-sm transition-shadow hover:shadow-md">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <h3 className="text-sm font-medium leading-snug text-foreground">
              {m.title}
            </h3>
            {m.pinned && (
              <Badge variant="soft" tone="warning" pill>
                <Pin className="size-2.5" aria-hidden />
                Pinned
              </Badge>
            )}
            {m.scope === 'project' &&
              (m.shared ? (
                <Badge
                  variant="soft"
                  tone="info"
                  pill
                  title="Shared across all users and agents working on this project or its repositories"
                >
                  <Globe className="size-2.5" aria-hidden />
                  Shared
                </Badge>
              ) : (
                <Badge
                  variant="outline"
                  pill
                  title="Only visible to this project"
                >
                  <Lock className="size-2.5" aria-hidden />
                  Private
                </Badge>
              ))}
          </div>
        </div>
        {canEdit && (
          <div className="flex shrink-0 items-center gap-0.5">
            <Button
              size="icon"
              variant="ghost"
              className="size-7 text-muted-foreground hover:text-foreground"
              aria-label={m.pinned ? `Unpin ${m.title}` : `Pin ${m.title}`}
              title={
                m.pinned
                  ? 'Unpin from top of MEMORY.md'
                  : 'Pin to top of MEMORY.md'
              }
              disabled={busy}
              onClick={onTogglePin}
            >
              {m.pinned ? (
                <PinOff className="size-3.5" />
              ) : (
                <Pin className="size-3.5" />
              )}
            </Button>
            <Button
              size="icon"
              variant="ghost"
              className="size-7 text-muted-foreground hover:text-foreground"
              aria-label={`Edit ${m.title}`}
              title="Edit memory"
              disabled={busy}
              onClick={onEdit}
            >
              <Pencil className="size-3.5" />
            </Button>
            <Button
              size="icon"
              variant="ghost"
              className="size-7 text-muted-foreground hover:text-destructive"
              aria-label={`Delete ${m.title}`}
              title="Delete memory"
              disabled={busy}
              onClick={onDelete}
            >
              <Trash2 className="size-3.5" />
            </Button>
          </div>
        )}
      </div>

      <p
        className={cn(
          'mt-2 whitespace-pre-wrap break-words text-sm leading-relaxed text-muted-foreground',
          !expanded && long && 'line-clamp-4',
        )}
      >
        {m.content}
      </p>
      {long && (
        <button
          type="button"
          className="mt-1 text-xs font-medium text-foreground/70 hover:text-foreground"
          onClick={() => setExpanded((v) => !v)}
        >
          {expanded ? 'Show less' : 'Show more'}
        </button>
      )}

      <div className="mt-3 flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <div className="flex flex-wrap items-center gap-1.5">
          {m.tags.map((t) => (
            <Badge key={t} variant="secondary">
              {t}
            </Badge>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {m.createdByName && <span>by {m.createdByName}</span>}
          <span title={m.updatedAt}>{relTime(m.updatedAt, now)}</span>
          <code className="rounded bg-muted px-1.5 py-0.5 text-[11px]">
            {m.id}
          </code>
        </div>
      </div>
    </li>
  );
}

function MemoryEditorDialog({
  props,
  initial,
  onClose,
  onSaved,
}: {
  props: MemorySectionProps;
  initial: Memory | null;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const [title, setTitle] = useState(initial?.title ?? '');
  const [content, setContent] = useState(initial?.content ?? '');
  const [tagsRaw, setTagsRaw] = useState(initial?.tags.join(', ') ?? '');
  const [pinned, setPinned] = useState(initial?.pinned ?? false);
  const [shared, setShared] = useState(initial?.shared ?? true);

  const save = useMutation({
    mutationFn: async () => {
      const tags = parseTagsInput(tagsRaw);
      if (initial) {
        const body: MemoryPatch = {
          title: title.trim(),
          content: content.trim(),
          tags,
          pinned,
          ...(props.scope === 'project' ? { shared } : {}),
        };
        if (props.scope === 'project') {
          return unwrap(
            api.PATCH('/projects/{projectId}/memories/{memoryId}', {
              params: {
                path: { projectId: props.projectId, memoryId: initial.id },
              },
              body,
            }),
          );
        }
        return unwrap(
          api.PATCH('/agents/{agentId}/memories/{memoryId}', {
            params: {
              path: { agentId: props.agentId, memoryId: initial.id },
            },
            body,
          }),
        );
      }
      const body: MemoryInput = {
        title: title.trim(),
        content: content.trim(),
        tags,
        pinned,
        ...(props.scope === 'project' ? { shared } : {}),
      };
      if (props.scope === 'project') {
        return unwrap(
          api.POST('/projects/{projectId}/memories', {
            params: { path: { projectId: props.projectId } },
            body,
          }),
        );
      }
      return unwrap(
        api.POST('/agents/{agentId}/memories', {
          params: { path: { agentId: props.agentId } },
          body,
        }),
      );
    },
    onSuccess: () => onSaved(),
  });

  const valid = title.trim().length > 0 && content.trim().length > 0;

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{initial ? 'Edit memory' : 'Add memory'}</DialogTitle>
          <DialogDescription>
            {props.scope === 'project'
              ? 'Indexed into @MEMORY.md for agents working on this project.'
              : 'Indexed into @MEMORY.md for this agent.'}
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (valid) save.mutate();
          }}
        >
          <label className="grid gap-1 text-sm">
            <span className="font-medium">Title</span>
            <Input
              aria-label="Title"
              placeholder="e.g. SQLite vs Postgres migration integer types"
              value={title}
              maxLength={200}
              onChange={(e) => setTitle(e.target.value)}
              autoFocus
            />
          </label>
          <label className="grid gap-1 text-sm">
            <span className="font-medium">Details</span>
            <Textarea
              aria-label="Details"
              rows={6}
              placeholder="Describe the problem, root cause, and fix or guidance…"
              value={content}
              onChange={(e) => setContent(e.target.value)}
            />
          </label>
          <label className="grid gap-1 text-sm">
            <span className="font-medium">
              Tags{' '}
              <span className="font-normal text-muted-foreground">
                (comma-separated)
              </span>
            </span>
            <Input
              aria-label="Tags"
              placeholder="migrations, sqlc, build"
              value={tagsRaw}
              onChange={(e) => setTagsRaw(e.target.value)}
            />
          </label>
          <div className="grid gap-2 pt-1">
            <label className="flex items-center gap-2 text-sm text-muted-foreground">
              <input
                type="checkbox"
                checked={pinned}
                onChange={(e) => setPinned(e.target.checked)}
              />
              Pin to top of MEMORY.md
            </label>
            {props.scope === 'project' && (
              <label className="flex items-center gap-2 text-sm text-muted-foreground">
                <input
                  type="checkbox"
                  checked={shared}
                  onChange={(e) => setShared(e.target.checked)}
                />
                Share across all users and agents on this project&apos;s
                repositories
              </label>
            )}
          </div>
          <ErrorText error={save.error} />
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!valid || save.isPending}>
              {save.isPending
                ? 'Saving…'
                : initial
                  ? 'Save changes'
                  : 'Save memory'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ImportMemoriesDialog({
  targetAgentId,
  existingTitles,
  onClose,
  onImported,
}: {
  targetAgentId: string;
  existingTitles: Set<string>;
  onClose: () => void;
  onImported: (res: MemoryImportResult, sourceName: string) => Promise<void>;
}) {
  const agents = useQuery(agentsQuery);
  const candidates = useMemo(
    () => (agents.data ?? []).filter((a) => a.id !== targetAgentId),
    [agents.data, targetAgentId],
  );
  const [sourceAgentId, setSourceAgentId] = useState('');
  const [mode, setMode] = useState<MemoryImportMode>('skip');
  const [deselected, setDeselected] = useState<Set<string>>(() => new Set());

  const sourceMemories = useQuery({
    ...agentMemoriesQuery(sourceAgentId),
    enabled: sourceAgentId !== '',
  });

  const items = sourceMemories.data ?? EMPTY_MEMORIES;
  const selectedIds = useMemo(
    () => items.filter((m) => !deselected.has(m.id)).map((m) => m.id),
    [items, deselected],
  );
  const sourceAgent = candidates.find((a) => a.id === sourceAgentId);

  const runImport = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/memories/import', {
          params: { path: { agentId: targetAgentId } },
          body: {
            sourceAgentId,
            memoryIds: selectedIds,
            mode,
          },
        }),
      ),
    onSuccess: (res) => onImported(res, sourceAgent?.name ?? sourceAgentId),
  });

  const toggleId = (id: string) =>
    setDeselected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>Import memories from another agent</DialogTitle>
          <DialogDescription>
            Copy memories from any agent you own or that is shared with you.
          </DialogDescription>
        </DialogHeader>

        <div className="grid gap-3">
          <label className="grid gap-1 text-sm">
            <span className="font-medium">Source agent</span>
            <Select
              aria-label="Source agent"
              value={sourceAgentId}
              onChange={(e) => {
                setSourceAgentId(e.target.value);
                setDeselected(new Set());
              }}
            >
              <option value="">Choose an agent…</option>
              {candidates.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                  {a.role === 'shared' ? ` (shared by ${a.owner.name})` : ''}
                </option>
              ))}
            </Select>
          </label>

          {sourceAgentId && sourceMemories.isLoading && <Loading />}
          <ErrorText error={sourceMemories.error} />

          {sourceAgentId && !sourceMemories.isLoading && items.length === 0 && (
            <p className="rounded-xl bg-muted/60 px-3.5 py-4 text-center text-sm text-muted-foreground">
              {sourceAgent?.name ?? 'This agent'} has no memories to import.
            </p>
          )}

          {sourceAgentId && items.length > 0 && (
            <>
              <div className="flex items-center justify-between text-xs text-muted-foreground">
                <span>
                  {selectedIds.length} of {items.length} selected
                </span>
                <div className="flex items-center gap-3">
                  <button
                    type="button"
                    className="hover:text-foreground"
                    onClick={() => setDeselected(new Set())}
                  >
                    Select all
                  </button>
                  <button
                    type="button"
                    className="hover:text-foreground"
                    onClick={() =>
                      setDeselected(new Set(items.map((m) => m.id)))
                    }
                  >
                    Clear
                  </button>
                </div>
              </div>

              <ul
                aria-label="Source agent memories"
                className="grid max-h-64 gap-1.5 overflow-y-auto pr-1"
              >
                {items.map((m) => {
                  const checked = !deselected.has(m.id);
                  const exists = existingTitles.has(
                    m.title.trim().toLowerCase(),
                  );
                  return (
                    <li key={m.id}>
                      <label className="flex cursor-pointer items-start gap-2.5 rounded-lg bg-muted/50 px-3 py-2 text-sm hover:bg-hover">
                        <input
                          type="checkbox"
                          className="mt-0.5"
                          checked={checked}
                          onChange={() => toggleId(m.id)}
                        />
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="font-medium leading-snug">
                              {m.title}
                            </span>
                            {exists && (
                              <Badge variant="outline">already exists</Badge>
                            )}
                          </div>
                          <p className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">
                            {m.content}
                          </p>
                        </div>
                      </label>
                    </li>
                  );
                })}
              </ul>

              <label className="grid gap-1 text-sm">
                <span className="font-medium">When a title already exists</span>
                <Select
                  aria-label="Conflict handling"
                  value={mode}
                  onChange={(e) => setMode(e.target.value as MemoryImportMode)}
                >
                  <option value="skip">Skip existing memories</option>
                  <option value="overwrite">Overwrite existing memories</option>
                  <option value="duplicate">Keep both copies</option>
                </Select>
              </label>
            </>
          )}

          <ErrorText error={runImport.error} />
        </div>

        <DialogFooter>
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            disabled={
              !sourceAgentId || selectedIds.length === 0 || runImport.isPending
            }
            onClick={() => runImport.mutate()}
          >
            {runImport.isPending
              ? 'Importing…'
              : `Import ${selectedIds.length || ''} ${selectedIds.length === 1 ? 'memory' : 'memories'}`.trim()}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
