import { useEffect, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  CheckCircle2,
  Download,
  ExternalLink,
  Eye,
  GitBranch,
  Loader2,
  Search,
  Sparkles,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  skillCatalogQuery,
  type CLIToolSkillConfig,
  type RemoteSkill,
  type SkillCatalogEntry,
} from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { SkillPreviewDialog } from './SkillPreviewDialog';

export function formatInstalls(n: number): string {
  if (n >= 1_000_000)
    return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1).replace(/\.0$/, '')}k`;
  return String(n);
}

/**
 * Reusable dialog to browse skills.sh or inspect any public GitHub repository
 * and select a skill to attach to a CLI/MCP tool.
 */
export function SkillPickerDialog({
  onSelect,
  onClose,
}: {
  onSelect: (skill: CLIToolSkillConfig) => void;
  onClose: () => void;
}) {
  const [mode, setMode] = useState<'catalog' | 'github'>('catalog');
  const [searchInput, setSearchInput] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [tab, setTab] = useState<'all-time' | 'trending' | 'hot'>('all-time');
  const [githubInput, setGithubInput] = useState('');
  const [preview, setPreview] = useState<RemoteSkill | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);

  useEffect(() => {
    const t = setTimeout(() => setDebouncedQuery(searchInput.trim()), 250);
    return () => clearTimeout(t);
  }, [searchInput]);

  const catalog = useQuery({
    ...skillCatalogQuery({ q: debouncedQuery, tab, page: 0, limit: 25 }),
    enabled: mode === 'catalog',
  });

  const inspectMut = useMutation({
    mutationFn: (source: string) =>
      unwrap(api.POST('/skills/inspect', { body: { source } })),
  });

  const toToolSkill = (rem: RemoteSkill): CLIToolSkillConfig => ({
    slug: rem.slug,
    name: rem.name,
    description: rem.description,
    content: rem.content,
    ...(rem.files.length > 0 ? { files: rem.files } : {}),
    source: rem.sourceRepo,
    ...(rem.path ? { sourcePath: rem.path } : {}),
    ...(rem.skillId ? { sourceSkill: rem.skillId } : {}),
    ...(rem.sourceRef ? { sourceRef: rem.sourceRef } : {}),
    ...(rem.sourceUrl ? { sourceUrl: rem.sourceUrl } : {}),
  });

  const fetchAndPickCatalog = async (
    entry: SkillCatalogEntry,
    openPreview: boolean,
  ) => {
    setBusyId(entry.id);
    try {
      const res = await unwrap(
        api.POST('/skills/inspect', {
          body: { source: `${entry.source}` },
        }),
      );
      const match =
        res.skills.find(
          (s) =>
            s.skillId.toLowerCase() === entry.skillId.toLowerCase() ||
            s.slug.toLowerCase() === entry.skillId.toLowerCase() ||
            s.path.split('/').pop()?.toLowerCase() ===
              entry.skillId.toLowerCase(),
        ) ?? res.skills[0];
      if (!match) {
        throw new Error(`Could not find ${entry.skillId} in ${entry.source}`);
      }
      if (openPreview) {
        setPreview(match);
      } else {
        onSelect(toToolSkill(match));
      }
    } finally {
      setBusyId(null);
    }
  };

  const [pickError, setPickError] = useState<unknown>(null);

  const handleCatalogAction = (
    entry: SkillCatalogEntry,
    openPreview: boolean,
  ) => {
    setPickError(null);
    fetchAndPickCatalog(entry, openPreview).catch((err) => setPickError(err));
  };

  return (
    <>
      <Dialog open onOpenChange={(open) => !open && onClose()}>
        <DialogContent className="flex max-h-[85vh] max-w-2xl flex-col">
          <DialogHeader>
            <DialogTitle>Import skill for this tool</DialogTitle>
            <DialogDescription>
              Browse skills.sh or inspect any public GitHub repository to attach
              a SKILL.md bundle to this tool.
            </DialogDescription>
          </DialogHeader>

          <div className="inline-flex w-fit rounded-lg bg-muted/70 p-0.5 text-xs">
            <button
              type="button"
              onClick={() => setMode('catalog')}
              className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 font-medium transition-colors ${
                mode === 'catalog'
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              <Sparkles className="size-3.5" />
              Browse skills.sh
            </button>
            <button
              type="button"
              onClick={() => setMode('github')}
              className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 font-medium transition-colors ${
                mode === 'github'
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              <GitBranch className="size-3.5" />
              From GitHub
            </button>
          </div>

          {mode === 'catalog' ? (
            <div className="flex min-h-0 flex-1 flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <div className="relative min-w-48 flex-1">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={searchInput}
                    onChange={(e) => setSearchInput(e.target.value)}
                    placeholder="Search skills.sh..."
                    className="pl-8"
                  />
                </div>
                {!debouncedQuery && (
                  <div className="inline-flex rounded-md bg-muted/70 p-0.5 text-xs">
                    {(
                      [
                        ['all-time', 'All time'],
                        ['trending', 'Trending'],
                        ['hot', 'Hot'],
                      ] as const
                    ).map(([id, label]) => (
                      <button
                        key={id}
                        type="button"
                        onClick={() => setTab(id)}
                        className={`rounded px-2 py-1 font-medium transition-colors ${
                          tab === id
                            ? 'bg-card text-foreground shadow-sm'
                            : 'text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                )}
              </div>

              <ErrorText error={catalog.error ?? pickError} />

              <div className="min-h-0 flex-1 space-y-2 overflow-y-auto pr-1">
                {catalog.isPending ? (
                  <div className="flex items-center justify-center py-8 text-xs text-muted-foreground">
                    <Loader2 className="mr-2 size-4 animate-spin" />
                    Loading skills.sh...
                  </div>
                ) : (catalog.data?.skills.length ?? 0) === 0 ? (
                  <p className="py-8 text-center text-xs text-muted-foreground">
                    No matching skills found.
                  </p>
                ) : (
                  catalog.data?.skills.map((entry) => {
                    const busy = busyId === entry.id;
                    return (
                      <div
                        key={entry.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-card/60 px-3 py-2.5"
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate text-sm font-medium">
                              {entry.name}
                            </span>
                            {entry.isOfficial && (
                              <Badge variant="secondary" className="text-2xs">
                                <CheckCircle2 className="mr-0.5 size-2.5" />
                                Official
                              </Badge>
                            )}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-2 text-2xs text-muted-foreground">
                            <span className="font-mono">{entry.source}</span>
                            <span>
                              {formatInstalls(entry.installs)} installs
                            </span>
                            <a
                              href={entry.url}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="inline-flex items-center gap-0.5 hover:text-foreground"
                            >
                              skills.sh
                              <ExternalLink className="size-2.5" />
                            </a>
                          </div>
                        </div>
                        <div className="flex items-center gap-1.5">
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={!!busyId}
                            onClick={() => handleCatalogAction(entry, true)}
                          >
                            <Eye className="size-3.5" />
                            Preview
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            disabled={!!busyId}
                            onClick={() => handleCatalogAction(entry, false)}
                          >
                            {busy ? (
                              <Loader2 className="size-3.5 animate-spin" />
                            ) : (
                              <Download className="size-3.5" />
                            )}
                            Attach
                          </Button>
                        </div>
                      </div>
                    );
                  })
                )}
              </div>
            </div>
          ) : (
            <div className="flex min-h-0 flex-1 flex-col gap-3">
              <form
                className="flex gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (githubInput.trim()) inspectMut.mutate(githubInput.trim());
                }}
              >
                <Input
                  value={githubInput}
                  onChange={(e) => setGithubInput(e.target.value)}
                  placeholder="owner/repo or https://github.com/owner/repo"
                  className="font-mono text-xs"
                />
                <Button
                  type="submit"
                  size="sm"
                  disabled={inspectMut.isPending || !githubInput.trim()}
                >
                  {inspectMut.isPending && (
                    <Loader2 className="size-3.5 animate-spin" />
                  )}
                  Inspect
                </Button>
              </form>

              <ErrorText error={inspectMut.error} />

              <div className="min-h-0 flex-1 space-y-2 overflow-y-auto pr-1">
                {inspectMut.data && inspectMut.data.skills.length === 0 && (
                  <p className="py-8 text-center text-xs text-muted-foreground">
                    No SKILL.md files found in {inspectMut.data.repo}.
                  </p>
                )}
                {inspectMut.data?.skills.map((sk) => (
                  <div
                    key={`${sk.path}:${sk.slug}`}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-card/60 px-3 py-2.5"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-sm font-medium">{sk.name}</span>
                        <Badge variant="outline" className="font-mono text-2xs">
                          {sk.slug}
                        </Badge>
                        {sk.files.length > 0 && (
                          <Badge variant="secondary" className="text-2xs">
                            +{sk.files.length} file
                            {sk.files.length === 1 ? '' : 's'}
                          </Badge>
                        )}
                      </div>
                      {sk.description && (
                        <p className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">
                          {sk.description}
                        </p>
                      )}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setPreview(sk)}
                      >
                        <Eye className="size-3.5" />
                        Preview
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        onClick={() => onSelect(toToolSkill(sk))}
                      >
                        <Download className="size-3.5" />
                        Attach
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <SkillPreviewDialog
        skill={preview}
        onClose={() => setPreview(null)}
        primaryAction={
          preview
            ? {
                label: 'Attach to tool',
                onClick: () => {
                  const chosen = preview;
                  setPreview(null);
                  onSelect(toToolSkill(chosen));
                },
              }
            : undefined
        }
      />
    </>
  );
}
