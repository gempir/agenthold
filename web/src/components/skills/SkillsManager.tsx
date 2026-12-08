import { useEffect, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  Building2,
  CheckCircle2,
  Download,
  ExternalLink,
  Eye,
  FileCode2,
  GitBranch,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Terminal,
  Trash2,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentSkillsQuery,
  skillCatalogQuery,
  skillsQuery,
  type RemoteSkill,
  type Skill,
  type SkillCatalogEntry,
  type ToolProvidedSkill,
} from '@/api/queries';
import { SkillEditorDialog } from '@/components/skills/SkillEditorDialog';
import { formatInstalls } from '@/components/skills/SkillPickerDialog';
import {
  SkillPreviewDialog,
  type SkillPreviewData,
} from '@/components/skills/SkillPreviewDialog';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';

type SkillsTab = 'installed' | 'catalog' | 'github';

export interface SkillsManagerProps {
  scope: 'global' | 'agent';
  agentId?: string;
  canEdit: boolean;
  /** Optional header renderer that receives an opener for the "New skill" dialog. */
  renderHeader?: (openNew: () => void) => ReactNode;
  /** Show the "New skill" button inline beside the tab strip (used on agent settings). */
  showInlineCreateButton?: boolean;
}

/**
 * Shared skills management UI for both organization-wide global skills and
 * per-agent skills (Installed, Browse skills.sh, From GitHub).
 */
export function SkillsManager({
  scope,
  agentId,
  canEdit,
  renderHeader,
  showInlineCreateButton = false,
}: SkillsManagerProps) {
  const isAgent = scope === 'agent' && !!agentId;
  const qc = useQueryClient();

  const globalQuery = useQuery({
    ...skillsQuery,
    enabled: !isAgent,
  });
  const agentQuery = useQuery({
    ...agentSkillsQuery(agentId ?? ''),
    enabled: isAgent,
  });

  const [activeTab, setActiveTab] = useState<SkillsTab>('installed');
  const [editing, setEditing] = useState<{ existing?: Skill } | null>(null);
  const [preview, setPreview] = useState<{
    data: SkillPreviewData;
    installPayload?: {
      source: string;
      skillId?: string;
      path?: string;
      overwrite?: boolean;
    };
  } | null>(null);

  // skills.sh catalog state
  const [searchInput, setSearchInput] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [catalogTab, setCatalogTab] = useState<'all-time' | 'trending' | 'hot'>(
    'all-time',
  );
  const [catalogPage, setCatalogPage] = useState(0);
  const [installingKey, setInstallingKey] = useState<string | null>(null);
  const [previewingKey, setPreviewingKey] = useState<string | null>(null);
  const [catalogActionErr, setCatalogActionErr] = useState<unknown>(null);

  // GitHub repo inspection state
  const [githubInput, setGithubInput] = useState('');

  useEffect(() => {
    const t = setTimeout(() => {
      setDebouncedQuery(searchInput.trim());
      setCatalogPage(0);
    }, 250);
    return () => clearTimeout(t);
  }, [searchInput]);

  const catalog = useQuery({
    ...skillCatalogQuery({
      q: debouncedQuery,
      tab: catalogTab,
      page: catalogPage,
      limit: 30,
    }),
    enabled: activeTab === 'catalog',
  });

  const refreshAll = async () => {
    if (isAgent && agentId) {
      await qc.invalidateQueries({
        queryKey: agentSkillsQuery(agentId).queryKey,
      });
    } else {
      await qc.invalidateQueries({ queryKey: skillsQuery.queryKey });
    }
  };

  const toggleMut = useMutation({
    mutationFn: (sk: Skill) => {
      const body = {
        slug: sk.slug,
        name: sk.name,
        description: sk.description,
        content: sk.content,
        files: sk.files,
        enabled: !sk.enabled,
      };
      if (isAgent && agentId) {
        return unwrap(
          api.PUT('/agents/{agentId}/skills/{skillId}', {
            params: { path: { agentId, skillId: sk.id } },
            body,
          }),
        );
      }
      return unwrap(
        api.PUT('/skills/{skillId}', {
          params: { path: { skillId: sk.id } },
          body,
        }),
      );
    },
    onSuccess: refreshAll,
  });

  const refreshMut = useMutation({
    mutationFn: (skillId: string) => {
      if (isAgent && agentId) {
        return unwrap(
          api.POST('/agents/{agentId}/skills/{skillId}/refresh', {
            params: { path: { agentId, skillId } },
          }),
        );
      }
      return unwrap(
        api.POST('/skills/{skillId}/refresh', {
          params: { path: { skillId } },
        }),
      );
    },
    onSuccess: refreshAll,
  });

  const deleteMut = useMutation({
    mutationFn: (skillId: string) => {
      if (isAgent && agentId) {
        return unwrap(
          api.DELETE('/agents/{agentId}/skills/{skillId}', {
            params: { path: { agentId, skillId } },
          }),
        );
      }
      return unwrap(
        api.DELETE('/skills/{skillId}', {
          params: { path: { skillId } },
        }),
      );
    },
    onSuccess: refreshAll,
  });

  const inspectMut = useMutation({
    mutationFn: (source: string) =>
      unwrap(api.POST('/skills/inspect', { body: { source } })),
  });

  const installMut = useMutation({
    mutationFn: async (opts: {
      key: string;
      source: string;
      skillId?: string;
      path?: string;
      overwrite?: boolean;
    }) => {
      setInstallingKey(opts.key);
      try {
        const body = {
          source: opts.source,
          ...(opts.skillId ? { skillId: opts.skillId } : {}),
          ...(opts.path ? { path: opts.path } : {}),
          ...(opts.overwrite ? { overwrite: true } : {}),
        };
        if (isAgent && agentId) {
          return await unwrap(
            api.POST('/agents/{agentId}/skills/install', {
              params: { path: { agentId } },
              body,
            }),
          );
        }
        return await unwrap(api.POST('/skills/install', { body }));
      } finally {
        setInstallingKey(null);
      }
    },
    onSuccess: async () => {
      await refreshAll();
      setPreview(null);
    },
  });

  const activeList = isAgent ? agentQuery : globalQuery;
  if (activeList.isPending) return <Loading />;

  const managedSkills: Skill[] = activeList.data?.skills ?? [];
  const inheritedGlobalSkills: Skill[] = isAgent
    ? (agentQuery.data?.globalSkills ?? [])
    : [];
  const toolSkills: ToolProvidedSkill[] = activeList.data?.toolSkills ?? [];

  const installedSlugs = new Set(
    managedSkills.map((s) => s.slug.toLowerCase()),
  );
  const installedKeys = new Set(
    managedSkills
      .filter((s) => s.sourceRepo && s.sourceSkillId)
      .map((s) => `${s.sourceRepo}/${s.sourceSkillId}`.toLowerCase()),
  );
  const inheritedSlugs = new Set(
    inheritedGlobalSkills.map((s) => s.slug.toLowerCase()),
  );
  const inheritedKeys = new Set(
    inheritedGlobalSkills
      .filter((s) => s.sourceRepo && s.sourceSkillId)
      .map((s) => `${s.sourceRepo}/${s.sourceSkillId}`.toLowerCase()),
  );

  const isCatalogInstalled = (entry: SkillCatalogEntry) =>
    installedKeys.has(`${entry.source}/${entry.skillId}`.toLowerCase()) ||
    installedSlugs.has(entry.skillId.toLowerCase());

  const isCatalogInherited = (entry: SkillCatalogEntry) =>
    isAgent &&
    (inheritedKeys.has(`${entry.source}/${entry.skillId}`.toLowerCase()) ||
      inheritedSlugs.has(entry.skillId.toLowerCase()));

  const handlePreviewCatalog = async (entry: SkillCatalogEntry) => {
    setCatalogActionErr(null);
    setPreviewingKey(entry.id);
    try {
      const res = await unwrap(
        api.POST('/skills/inspect', { body: { source: entry.source } }),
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
        throw new Error(`Skill ${entry.skillId} not found in ${entry.source}`);
      }
      setPreview({
        data: match,
        installPayload: canEdit
          ? {
              source: entry.source,
              skillId: entry.skillId,
              overwrite: isCatalogInstalled(entry),
            }
          : undefined,
      });
    } catch (err) {
      setCatalogActionErr(err);
    } finally {
      setPreviewingKey(null);
    }
  };

  return (
    <>
      {renderHeader?.(() => setEditing({}))}
      <div className="grid gap-5">
        {/* Segmented tabs + optional inline create button */}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div
            role="tablist"
            aria-label="Skills views"
            className="inline-flex w-fit flex-wrap items-center gap-0.5 rounded-lg bg-muted/70 p-1 text-xs"
          >
            {(
              [
                ['installed', `Installed (${managedSkills.length})`, Sparkles],
                ['catalog', 'Browse skills.sh', Search],
                ['github', 'From GitHub', GitBranch],
              ] as const
            ).map(([id, label, Icon]) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={activeTab === id}
                onClick={() => setActiveTab(id)}
                className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 font-medium transition-colors ${
                  activeTab === id
                    ? 'bg-card text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                <Icon className="size-3.5" />
                {label}
              </button>
            ))}
          </div>
          {showInlineCreateButton && canEdit && (
            <Button size="sm" onClick={() => setEditing({})}>
              <Plus className="size-3.5" />
              New skill
            </Button>
          )}
        </div>

        <ErrorText
          error={
            activeList.error ??
            toggleMut.error ??
            refreshMut.error ??
            deleteMut.error ??
            installMut.error ??
            catalogActionErr
          }
        />

        {/* Tab 1: Installed skills */}
        {activeTab === 'installed' && (
          <div className="grid gap-5">
            {managedSkills.length === 0 ? (
              <div className="grid gap-3 rounded-lg border border-border bg-card p-6 text-center">
                <Sparkles className="mx-auto size-6 text-muted-foreground" />
                <div className="grid gap-1">
                  <p className="text-sm font-medium">
                    {isAgent
                      ? 'No agent-specific skills installed yet'
                      : 'No global skills installed yet'}
                  </p>
                  <p className="mx-auto max-w-md text-sm text-muted-foreground">
                    Browse skills from{' '}
                    <span className="font-mono">skills.sh</span>, install from
                    any public GitHub repository, or write a custom{' '}
                    <span className="font-mono">SKILL.md</span>
                    {isAgent ? ' for this agent.' : ' for your organization.'}
                  </p>
                </div>
                <div className="flex flex-wrap justify-center gap-2">
                  <Button size="sm" onClick={() => setActiveTab('catalog')}>
                    <Search className="size-3.5" />
                    Browse skills.sh
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => setActiveTab('github')}
                  >
                    <GitBranch className="size-3.5" />
                    Install from GitHub
                  </Button>
                  {canEdit && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => setEditing({})}
                    >
                      <Plus className="size-3.5" />
                      New skill
                    </Button>
                  )}
                </div>
              </div>
            ) : (
              <div className="grid gap-3">
                {managedSkills.map((sk) => (
                  <InstalledSkillCard
                    key={sk.id}
                    skill={sk}
                    canEdit={canEdit}
                    busy={
                      toggleMut.isPending ||
                      deleteMut.isPending ||
                      (refreshMut.isPending && refreshMut.variables === sk.id)
                    }
                    refreshing={
                      refreshMut.isPending && refreshMut.variables === sk.id
                    }
                    onPreview={() => setPreview({ data: sk })}
                    onEdit={() => setEditing({ existing: sk })}
                    onToggle={() => toggleMut.mutate(sk)}
                    onRefresh={() => refreshMut.mutate(sk.id)}
                    onDelete={() => {
                      const scopeNoun = isAgent ? 'agent' : 'global';
                      const targetDesc = isAgent
                        ? 'this agent'
                        : 'all running agents';
                      if (
                        confirm(
                          `Delete ${scopeNoun} skill "${sk.name}" (${sk.slug})? It will be removed from ${targetDesc}.`,
                        )
                      ) {
                        deleteMut.mutate(sk.id);
                      }
                    }}
                  />
                ))}
              </div>
            )}

            {isAgent && inheritedGlobalSkills.length > 0 && (
              <div className="grid gap-3">
                <div className="grid gap-0.5">
                  <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                    Inherited from organization
                  </h2>
                  <p className="text-xs text-muted-foreground">
                    Global skills automatically synced to every agent in the
                    organization.
                  </p>
                </div>
                <div className="grid gap-2.5">
                  {inheritedGlobalSkills.map((sk) => (
                    <InheritedGlobalSkillRow
                      key={sk.id}
                      skill={sk}
                      overridden={installedSlugs.has(sk.slug.toLowerCase())}
                      onPreview={() => setPreview({ data: sk })}
                    />
                  ))}
                </div>
              </div>
            )}

            {toolSkills.length > 0 && (
              <div className="grid gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="grid gap-0.5">
                    <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                      Provided by tools
                    </h2>
                    <p className="text-xs text-muted-foreground">
                      {isAgent
                        ? 'Optional skills attached to enabled tools active for this agent.'
                        : 'Optional skills attached to enabled organization tools. Delivered automatically whenever the tool is active.'}
                    </p>
                  </div>
                  <Link
                    to={isAgent ? '/settings/clis' : '/settings/cli-tools'}
                    className="text-xs text-muted-foreground hover:text-foreground"
                  >
                    Manage tools
                  </Link>
                </div>
                <div className="grid gap-2.5">
                  {toolSkills.map((ts) => (
                    <ToolSkillRow key={`${ts.toolId}:${ts.slug}`} skill={ts} />
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {/* Tab 2: Browse skills.sh */}
        {activeTab === 'catalog' && (
          <div className="grid gap-4">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative min-w-56 flex-1">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={searchInput}
                  onChange={(e) => setSearchInput(e.target.value)}
                  placeholder="Search thousands of skills on skills.sh..."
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
                      onClick={() => {
                        setCatalogTab(id);
                        setCatalogPage(0);
                      }}
                      className={`rounded px-2.5 py-1 font-medium transition-colors ${
                        catalogTab === id
                          ? 'bg-card text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              )}
              <a
                href="https://skills.sh"
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
              >
                skills.sh
                <ExternalLink className="size-3" />
              </a>
            </div>

            <ErrorText error={catalog.error} />

            {catalog.isPending ? (
              <Loading />
            ) : (catalog.data?.skills.length ?? 0) === 0 ? (
              <div className="rounded-lg border border-border bg-card p-6 text-center text-sm text-muted-foreground">
                No skills matched your search on skills.sh.
              </div>
            ) : (
              <div className="grid gap-2.5">
                {catalog.data?.skills.map((entry) => {
                  const installed = isCatalogInstalled(entry);
                  const inherited = isCatalogInherited(entry);
                  const busy = installingKey === entry.id;
                  const previewing = previewingKey === entry.id;
                  return (
                    <div
                      key={entry.id}
                      className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card px-4 py-3"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="truncate text-sm font-medium">
                            {entry.name}
                          </span>
                          {entry.isOfficial && (
                            <Badge variant="secondary" className="text-2xs">
                              <CheckCircle2 className="mr-0.5 size-3" />
                              Official
                            </Badge>
                          )}
                          {installed && (
                            <Badge variant="outline" className="text-2xs">
                              Installed
                            </Badge>
                          )}
                          {!installed && inherited && (
                            <Badge variant="soft" className="text-2xs">
                              <Building2 className="mr-0.5 size-3" />
                              Org
                            </Badge>
                          )}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
                          <span className="font-mono">{entry.source}</span>
                          <span>{formatInstalls(entry.installs)} installs</span>
                          <a
                            href={entry.url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="inline-flex items-center gap-0.5 hover:text-foreground"
                          >
                            Details
                            <ExternalLink className="size-3" />
                          </a>
                        </div>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={!!previewingKey || !!installingKey}
                          onClick={() => void handlePreviewCatalog(entry)}
                        >
                          {previewing ? (
                            <Loader2 className="size-3.5 animate-spin" />
                          ) : (
                            <Eye className="size-3.5" />
                          )}
                          Preview
                        </Button>
                        {canEdit && (
                          <Button
                            size="sm"
                            variant={installed ? 'outline' : 'default'}
                            disabled={!!installingKey}
                            onClick={() =>
                              installMut.mutate({
                                key: entry.id,
                                source: entry.source,
                                skillId: entry.skillId,
                                overwrite: installed,
                              })
                            }
                          >
                            {busy ? (
                              <Loader2 className="size-3.5 animate-spin" />
                            ) : (
                              <Download className="size-3.5" />
                            )}
                            {installed ? 'Reinstall' : 'Install'}
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}

                {(catalogPage > 0 || catalog.data?.hasMore) && (
                  <div className="flex items-center justify-between pt-2">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={catalogPage === 0 || catalog.isFetching}
                      onClick={() => setCatalogPage((p) => Math.max(0, p - 1))}
                    >
                      Previous
                    </Button>
                    <span className="text-xs text-muted-foreground">
                      Page {catalogPage + 1}
                      {catalog.data?.total
                        ? ` · ${catalog.data.total.toLocaleString()} skills`
                        : ''}
                    </span>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={!catalog.data?.hasMore || catalog.isFetching}
                      onClick={() => setCatalogPage((p) => p + 1)}
                    >
                      Next
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {/* Tab 3: Install from any public GitHub repo */}
        {activeTab === 'github' && (
          <div className="grid gap-4">
            <div className="grid gap-3 rounded-lg border border-border bg-card p-4">
              <div className="grid gap-1">
                <h2 className="text-sm font-medium">
                  Inspect a public GitHub repository
                </h2>
                <p className="text-xs text-muted-foreground">
                  Paste <span className="font-mono">owner/repo</span>, a GitHub
                  URL (including branch or subdirectory), or a{' '}
                  <span className="font-mono">skills.sh</span> link. Agenthold
                  discovers every <span className="font-mono">SKILL.md</span>{' '}
                  bundle and its companion files.
                </p>
              </div>
              <form
                className="flex flex-wrap gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (githubInput.trim()) inspectMut.mutate(githubInput.trim());
                }}
              >
                <Input
                  value={githubInput}
                  onChange={(e) => setGithubInput(e.target.value)}
                  placeholder="vercel-labs/agent-skills or https://github.com/owner/repo"
                  className="min-w-60 flex-1 font-mono text-xs"
                />
                <Button
                  type="submit"
                  size="sm"
                  disabled={inspectMut.isPending || !githubInput.trim()}
                >
                  {inspectMut.isPending && (
                    <Loader2 className="size-3.5 animate-spin" />
                  )}
                  Inspect repository
                </Button>
              </form>
              <ErrorText error={inspectMut.error} />
            </div>

            {inspectMut.data && (
              <div className="grid gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-medium text-muted-foreground">
                    Found {inspectMut.data.skills.length} skill
                    {inspectMut.data.skills.length === 1 ? '' : 's'} in{' '}
                    <span className="font-mono text-foreground">
                      {inspectMut.data.repo}
                    </span>
                    {inspectMut.data.commit && (
                      <span className="ml-1.5 font-mono text-2xs">
                        @{inspectMut.data.commit.slice(0, 7)}
                      </span>
                    )}
                  </span>
                </div>

                {inspectMut.data.skills.length === 0 ? (
                  <div className="rounded-lg border border-border bg-card p-6 text-center text-sm text-muted-foreground">
                    No <span className="font-mono">SKILL.md</span> files were
                    found in this repository.
                  </div>
                ) : (
                  inspectMut.data.skills.map((rem) => (
                    <RemoteSkillCard
                      key={`${rem.path}:${rem.slug}`}
                      skill={rem}
                      canEdit={canEdit}
                      installed={installedSlugs.has(rem.slug.toLowerCase())}
                      busy={installingKey === `${rem.sourceRepo}:${rem.path}`}
                      anyBusy={!!installingKey}
                      onPreview={() =>
                        setPreview({
                          data: rem,
                          installPayload: canEdit
                            ? {
                                source: inspectMut.data.source,
                                skillId: rem.skillId,
                                path: rem.path,
                                overwrite: installedSlugs.has(
                                  rem.slug.toLowerCase(),
                                ),
                              }
                            : undefined,
                        })
                      }
                      onInstall={() =>
                        installMut.mutate({
                          key: `${rem.sourceRepo}:${rem.path}`,
                          source: inspectMut.data.source,
                          skillId: rem.skillId,
                          path: rem.path,
                          overwrite: installedSlugs.has(rem.slug.toLowerCase()),
                        })
                      }
                    />
                  ))
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {editing && (
        <SkillEditorDialog
          agentId={isAgent ? agentId : undefined}
          existing={editing.existing}
          onClose={() => setEditing(null)}
          onSaved={refreshAll}
        />
      )}

      <SkillPreviewDialog
        skill={preview?.data ?? null}
        onClose={() => setPreview(null)}
        primaryAction={
          preview?.installPayload
            ? {
                label: preview.installPayload.overwrite
                  ? isAgent
                    ? 'Reinstall on agent'
                    : 'Reinstall globally'
                  : isAgent
                    ? 'Install on agent'
                    : 'Install globally',
                busy: installMut.isPending,
                onClick: () => {
                  const p = preview.installPayload!;
                  installMut.mutate({
                    key: `preview:${p.source}:${p.skillId ?? p.path ?? ''}`,
                    ...p,
                  });
                },
              }
            : undefined
        }
      />
    </>
  );
}

function InstalledSkillCard({
  skill,
  canEdit,
  busy,
  refreshing,
  onPreview,
  onEdit,
  onToggle,
  onRefresh,
  onDelete,
}: {
  skill: Skill;
  canEdit: boolean;
  busy: boolean;
  refreshing: boolean;
  onPreview: () => void;
  onEdit: () => void;
  onToggle: () => void;
  onRefresh: () => void;
  onDelete: () => void;
}) {
  const sourceLabel =
    skill.sourceType === 'skills_sh'
      ? 'skills.sh'
      : skill.sourceType === 'github'
        ? 'GitHub'
        : 'Custom';

  return (
    <div className="grid gap-2.5 rounded-lg border border-border bg-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-semibold">{skill.name}</span>
            <Badge variant="outline" className="font-mono text-2xs">
              {skill.slug}
            </Badge>
            <Badge variant="secondary" className="text-2xs">
              {sourceLabel}
            </Badge>
            {skill.files.length > 0 && (
              <Badge variant="outline" className="text-2xs">
                <FileCode2 className="mr-1 size-3" />+{skill.files.length} file
                {skill.files.length === 1 ? '' : 's'}
              </Badge>
            )}
            {!skill.enabled && (
              <Badge
                variant="outline"
                className="text-2xs text-muted-foreground"
              >
                Disabled
              </Badge>
            )}
          </div>
          {skill.description && (
            <p className="mt-1 text-xs text-muted-foreground">
              {skill.description}
            </p>
          )}
          {skill.sourceRepo && (
            <div className="mt-1.5 flex flex-wrap items-center gap-2 text-2xs text-muted-foreground">
              <span className="font-mono">{skill.sourceRepo}</span>
              {skill.sourceRef && (
                <span className="font-mono">
                  @{skill.sourceRef.slice(0, 7)}
                </span>
              )}
              {skill.sourceUrl && (
                <a
                  href={skill.sourceUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-0.5 hover:text-foreground"
                >
                  Source
                  <ExternalLink className="size-2.5" />
                </a>
              )}
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1">
          <Button size="sm" variant="ghost" onClick={onPreview}>
            <Eye className="size-3.5" />
            View
          </Button>
          {canEdit && (
            <>
              {skill.sourceRepo && (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  title="Re-fetch latest version from source"
                  onClick={onRefresh}
                >
                  <RefreshCw
                    className={`size-3.5 ${refreshing ? 'animate-spin' : ''}`}
                  />
                  Update
                </Button>
              )}
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={onEdit}
              >
                <Pencil className="size-3.5" />
                Edit
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={onToggle}
              >
                {skill.enabled ? 'Disable' : 'Enable'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                aria-label={`Delete ${skill.name}`}
                onClick={onDelete}
              >
                <Trash2 className="size-3.5 text-destructive" />
              </Button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

function InheritedGlobalSkillRow({
  skill,
  overridden,
  onPreview,
}: {
  skill: Skill;
  overridden: boolean;
  onPreview: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-card/60 px-4 py-2.5">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm font-medium">{skill.name}</span>
          <Badge variant="outline" className="font-mono text-2xs">
            {skill.slug}
          </Badge>
          <Badge variant="soft" className="text-2xs">
            <Building2 className="mr-0.5 size-3" />
            Org
          </Badge>
          {skill.files.length > 0 && (
            <Badge variant="outline" className="text-2xs">
              +{skill.files.length} file{skill.files.length === 1 ? '' : 's'}
            </Badge>
          )}
          {overridden && (
            <Badge variant="outline" className="text-2xs text-muted-foreground">
              Overridden on agent
            </Badge>
          )}
        </div>
        {skill.description && (
          <p className="mt-0.5 text-xs text-muted-foreground">
            {skill.description}
          </p>
        )}
      </div>
      <Button size="sm" variant="ghost" onClick={onPreview}>
        <Eye className="size-3.5" />
        View
      </Button>
    </div>
  );
}

function RemoteSkillCard({
  skill,
  canEdit,
  installed,
  busy,
  anyBusy,
  onPreview,
  onInstall,
}: {
  skill: RemoteSkill;
  canEdit: boolean;
  installed: boolean;
  busy: boolean;
  anyBusy: boolean;
  onPreview: () => void;
  onInstall: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card px-4 py-3">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm font-medium">{skill.name}</span>
          <Badge variant="outline" className="font-mono text-2xs">
            {skill.slug}
          </Badge>
          {skill.files.length > 0 && (
            <Badge variant="secondary" className="text-2xs">
              +{skill.files.length} file{skill.files.length === 1 ? '' : 's'}
            </Badge>
          )}
          {installed && (
            <Badge variant="outline" className="text-2xs">
              Installed
            </Badge>
          )}
        </div>
        {skill.description && (
          <p className="mt-1 text-xs text-muted-foreground">
            {skill.description}
          </p>
        )}
        {skill.path && (
          <p className="mt-1 font-mono text-2xs text-muted-foreground">
            {skill.path}/SKILL.md
          </p>
        )}
      </div>
      <div className="flex items-center gap-1.5">
        <Button size="sm" variant="ghost" onClick={onPreview}>
          <Eye className="size-3.5" />
          Preview
        </Button>
        {canEdit && (
          <Button
            size="sm"
            variant={installed ? 'outline' : 'default'}
            disabled={anyBusy}
            onClick={onInstall}
          >
            {busy ? (
              <Loader2 className="size-3.5 animate-spin" />
            ) : (
              <Download className="size-3.5" />
            )}
            {installed ? 'Update' : 'Install'}
          </Button>
        )}
      </div>
    </div>
  );
}

function ToolSkillRow({ skill }: { skill: ToolProvidedSkill }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-card/60 px-4 py-2.5">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm font-medium">{skill.name}</span>
          <Badge variant="outline" className="font-mono text-2xs">
            {skill.slug}
          </Badge>
          <Badge variant="secondary" className="text-2xs">
            <Terminal className="mr-1 size-3" />
            {skill.toolName}
          </Badge>
          {skill.fileCount > 0 && (
            <Badge variant="outline" className="text-2xs">
              +{skill.fileCount} file{skill.fileCount === 1 ? '' : 's'}
            </Badge>
          )}
        </div>
        {skill.description && (
          <p className="mt-0.5 text-xs text-muted-foreground">
            {skill.description}
          </p>
        )}
      </div>
      {skill.sourceUrl && (
        <a
          href={skill.sourceUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex items-center gap-0.5 text-xs text-muted-foreground hover:text-foreground"
        >
          Source
          <ExternalLink className="size-3" />
        </a>
      )}
    </div>
  );
}
