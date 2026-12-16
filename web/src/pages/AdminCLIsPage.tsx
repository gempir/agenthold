import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowUpRight,
  Building2,
  CheckCircle2,
  CircleAlert,
  Hammer,
  KeyRound,
  Layers,
  Loader2,
  Pencil,
  Plug,
  ScrollText,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
  User,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  cliLayerBuildQuery,
  cliToolsQuery,
  meQuery,
  myCLIsQuery,
  type CLILayerStatus,
  type CLIPreset,
  type CLITool,
  type CLIToolInput,
} from '@/api/queries';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { ErrorText, Loading } from '@/components/Spinner';
import {
  authModeLabel,
  defaultCLIInput,
  defaultMCPInput,
  presetToToolInput,
  type ToolKind,
} from '@/components/tools/toolInput';
import { PresetPickerDialog } from '@/components/tools/PresetPickerDialog';
import { ToolEditorDialog } from '@/components/tools/ToolEditorDialog';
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

/** Administration page for org-wide CLI & MCP tools, personal tool promotion, and the shared CLI layer. */
export function AdminCLIsPage() {
  const me = useQuery(meQuery);
  const list = useQuery(cliToolsQuery);
  const qc = useQueryClient();

  const [pickerKind, setPickerKind] = useState<ToolKind | null>(null);
  const [editing, setEditing] = useState<{
    scope: 'org' | 'personal';
    kind: ToolKind;
    existing?: CLITool;
    initial: CLIToolInput;
  } | null>(null);
  const [orgCredTool, setOrgCredTool] = useState<CLITool | null>(null);
  const [viewingBuildId, setViewingBuildId] = useState<string | null>(null);

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: cliToolsQuery.queryKey });
    await qc.invalidateQueries({ queryKey: myCLIsQuery.queryKey });
  };

  const buildLayerMut = useMutation({
    mutationFn: () => unwrap(api.POST('/cli-tools/layer/build')),
    onSuccess: async (builds) => {
      await refresh();
      if (builds[0]?.id) setViewingBuildId(builds[0].id);
    },
  });

  const deleteMut = useMutation({
    mutationFn: (toolId: string) =>
      unwrap(
        api.DELETE('/cli-tools/{toolId}', { params: { path: { toolId } } }),
      ),
    onSuccess: refresh,
  });

  const toggleMut = useMutation({
    mutationFn: (tool: CLITool) =>
      unwrap(
        api.PUT('/cli-tools/{toolId}', {
          params: { path: { toolId: tool.id } },
          body: {
            slug: tool.slug,
            name: tool.name,
            description: tool.description,
            config: tool.config,
            allowedRoles: tool.allowedRoles,
            enabled: !tool.enabled,
          },
        }),
      ),
    onSuccess: refresh,
  });

  const promoteMut = useMutation({
    mutationFn: (tool: CLITool) =>
      unwrap(
        api.POST('/cli-tools/{toolId}/promote', {
          params: { path: { toolId: tool.id } },
          body: { allowedRoles: ['admin', 'user'] },
        }),
      ),
    onSuccess: refresh,
  });

  if (me.isPending || list.isPending) return <Loading />;

  const tools = list.data?.tools ?? [];
  const orgTools = tools.filter((t) => t.scope === 'org');
  const personalTools = tools.filter((t) => t.scope === 'personal');
  const layer = list.data?.layer;

  const openFromPreset = (p: CLIPreset, kind: ToolKind) => {
    setPickerKind(null);
    setEditing({
      scope: 'org',
      kind,
      initial: presetToToolInput(p, 'org'),
    });
  };

  const openEdit = (tool: CLITool) =>
    setEditing({
      scope: tool.scope,
      kind: tool.hasMcp ? 'mcp' : 'cli',
      existing: tool,
      initial: {
        slug: tool.slug,
        name: tool.name,
        description: tool.description,
        config: structuredClone(tool.config),
        allowedRoles: [...tool.allowedRoles],
        enabled: tool.enabled,
      },
    });

  return (
    <>
      <SettingsHeader
        title="Tools"
        description="Manage organization-wide CLIs and MCP servers, rebuild the shared CLI layer, or promote users' personal tools to everyone."
      >
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" onClick={() => setPickerKind('cli')}>
            <Terminal className="size-3.5" />
            Add CLI
          </Button>
          <Button
            size="sm"
            variant="outline"
            onClick={() => setPickerKind('mcp')}
          >
            <Plug className="size-3.5" />
            Add MCP
          </Button>
        </div>
      </SettingsHeader>

      <div className="grid gap-5">
        <ErrorText
          error={
            list.error ??
            buildLayerMut.error ??
            deleteMut.error ??
            toggleMut.error ??
            promoteMut.error
          }
        />

        {layer && (
          <CLILayerCard
            layer={layer}
            building={buildLayerMut.isPending}
            onRebuild={() => buildLayerMut.mutate()}
            onViewBuild={(id) => setViewingBuildId(id)}
          />
        )}

        <div className="grid gap-3">
          {personalTools.length > 0 && (
            <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
              Organization tools
            </h2>
          )}
          {orgTools.length === 0 ? (
            <div className="grid gap-3 rounded-lg border border-border bg-card p-6 text-center">
              <Terminal className="mx-auto size-6 text-muted-foreground" />
              <div className="grid gap-1">
                <p className="text-sm font-medium">
                  No organization tools added yet
                </p>
                <p className="mx-auto max-w-md text-sm text-muted-foreground">
                  Start from a CLI or MCP preset, ask an agent to run{' '}
                  <code className="font-mono">agenthold tools apply --org</code>
                  , or promote a user&apos;s personal tool below.
                </p>
              </div>
              <div className="flex flex-wrap justify-center gap-2">
                <Button size="sm" onClick={() => setPickerKind('cli')}>
                  <Terminal className="size-3.5" />
                  Add CLI tool
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => setPickerKind('mcp')}
                >
                  <Plug className="size-3.5" />
                  Add MCP server
                </Button>
              </div>
            </div>
          ) : (
            <div className="grid gap-3">
              {orgTools.map((tool) => (
                <AdminToolCard
                  key={tool.id}
                  tool={tool}
                  busy={
                    deleteMut.isPending ||
                    toggleMut.isPending ||
                    promoteMut.isPending
                  }
                  onEdit={() => openEdit(tool)}
                  onToggle={() => toggleMut.mutate(tool)}
                  onDelete={() => {
                    if (
                      confirm(
                        `Delete ${tool.name}? All users' stored credentials for ${tool.slug} will be removed.`,
                      )
                    ) {
                      deleteMut.mutate(tool.id);
                    }
                  }}
                  onOrgCred={() => setOrgCredTool(tool)}
                />
              ))}
            </div>
          )}
        </div>

        {personalTools.length > 0 && (
          <div className="grid gap-3">
            <div className="grid gap-0.5">
              <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                Personal tools (users)
              </h2>
              <p className="text-xs text-muted-foreground">
                Tools created by users or their agents for their own sandboxes.
                Promote a tool to make it available organization-wide and build
                its install script into the shared layer.
              </p>
            </div>
            <div className="grid gap-3">
              {personalTools.map((tool) => (
                <AdminToolCard
                  key={tool.id}
                  tool={tool}
                  busy={
                    deleteMut.isPending ||
                    toggleMut.isPending ||
                    promoteMut.isPending
                  }
                  onEdit={() => openEdit(tool)}
                  onToggle={() => toggleMut.mutate(tool)}
                  onPromote={() => {
                    if (
                      confirm(
                        `Promote "${tool.name}" (${tool.slug}) to an organization-wide tool? Every user will be able to connect it and any install script will build into the shared CLI layer.`,
                      )
                    ) {
                      promoteMut.mutate(tool);
                    }
                  }}
                  onDelete={() => {
                    if (
                      confirm(
                        `Delete ${tool.name}? Stored credentials for ${tool.slug} will be removed.`,
                      )
                    ) {
                      deleteMut.mutate(tool.id);
                    }
                  }}
                />
              ))}
            </div>
          </div>
        )}
      </div>

      <PresetPickerDialog
        open={pickerKind !== null}
        onOpenChange={(o) => !o && setPickerKind(null)}
        scope="org"
        initialKind={pickerKind ?? 'cli'}
        existingSlugs={orgTools.map((t) => t.slug)}
        onPickPreset={openFromPreset}
        onQuickInstalled={refresh}
        onBlank={(kind) => {
          setPickerKind(null);
          setEditing({
            scope: 'org',
            kind,
            initial: kind === 'mcp' ? defaultMCPInput() : defaultCLIInput(),
          });
        }}
      />

      {editing && (
        <ToolEditorDialog
          scope={editing.scope}
          kind={editing.kind}
          existing={editing.existing}
          initial={editing.initial}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            await refresh();
            setEditing(null);
          }}
        />
      )}

      {orgCredTool && (
        <OrgCredentialDialog
          tool={orgCredTool}
          onClose={() => setOrgCredTool(null)}
          onSaved={async () => {
            await refresh();
            setOrgCredTool(null);
          }}
        />
      )}

      {viewingBuildId && (
        <CLILayerBuildLogDialog
          buildId={viewingBuildId}
          onClose={() => setViewingBuildId(null)}
        />
      )}
    </>
  );
}

function AdminToolCard({
  tool,
  busy,
  onEdit,
  onToggle,
  onDelete,
  onOrgCred,
  onPromote,
}: {
  tool: CLITool;
  busy: boolean;
  onEdit: () => void;
  onToggle: () => void;
  onDelete: () => void;
  onOrgCred?: () => void;
  onPromote?: () => void;
}) {
  const isPersonal = tool.scope === 'personal';

  return (
    <section
      aria-label={tool.name}
      className="grid gap-2.5 rounded-lg border border-border bg-card p-4"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-semibold">{tool.name}</h3>
        <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
          {tool.slug}
        </code>
        {isPersonal && (
          <Badge variant="outline" className="gap-1 text-2xs">
            <User className="size-3" />
            {tool.ownerName || tool.ownerEmail || 'Personal'}
          </Badge>
        )}
        {tool.hasMcp && (
          <Badge variant="soft" className="gap-1 text-2xs">
            <Plug className="size-3" />
            MCP · {tool.config.mcp?.transport}
          </Badge>
        )}
        {tool.config.skill &&
          (tool.config.skill.content || tool.config.skill.source) && (
            <Badge variant="soft" tone="violet" className="gap-1 text-2xs">
              <Sparkles className="size-3" />
              Skill · {tool.config.skill.slug || tool.slug}
            </Badge>
          )}
        {!tool.enabled && <Badge variant="outline">disabled</Badge>}
        <Badge variant="soft" className="text-2xs">
          {authModeLabel(tool.config.auth.mode)}
        </Badge>
        {tool.config.auth.mode !== 'none' &&
          (tool.inSandbox ? (
            <Badge variant="outline" className="text-2xs text-muted-foreground">
              in sandbox
            </Badge>
          ) : (
            <Badge
              variant="outline"
              className="gap-1 text-2xs text-muted-foreground"
            >
              <ShieldCheck className="size-3" />
              proxy-protected
            </Badge>
          ))}
        {!isPersonal && tool.hasOrgCredential && (
          <Badge variant="soft" tone="success" className="gap-1 text-2xs">
            <Building2 className="size-3" />
            org default
          </Badge>
        )}

        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          {isPersonal && onPromote && (
            <Button
              size="sm"
              variant="default"
              disabled={busy}
              onClick={onPromote}
            >
              <ArrowUpRight className="size-3.5" />
              Promote to org
            </Button>
          )}
          {!isPersonal &&
            onOrgCred &&
            (tool.config.auth.mode === 'token' ||
              tool.config.auth.alternatives?.some((a) => a.mode === 'token')) &&
            tool.config.auth.allowOrgFallback && (
              <Button size="sm" variant="outline" onClick={onOrgCred}>
                <KeyRound className="size-3.5" />
                {tool.hasOrgCredential ? 'Org token' : 'Set org token'}
              </Button>
            )}
          <Button size="sm" variant="outline" onClick={onEdit}>
            <Pencil className="size-3.5" />
            Edit
          </Button>
          <Button size="sm" variant="ghost" disabled={busy} onClick={onToggle}>
            {tool.enabled ? 'Disable' : 'Enable'}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            aria-label={`Delete ${tool.name}`}
            disabled={busy}
            onClick={onDelete}
          >
            <Trash2 className="size-3.5 text-muted-foreground" />
          </Button>
        </div>
      </div>

      {tool.description && (
        <p className="text-sm text-muted-foreground">{tool.description}</p>
      )}

      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
        {isPersonal ? (
          <span>
            Owner: {tool.ownerEmail || tool.ownerName || tool.ownerId}
          </span>
        ) : (
          <>
            <span>
              {tool.connectedUsers} user
              {tool.connectedUsers === 1 ? '' : 's'} connected
            </span>
            <span>Roles: {tool.allowedRoles.join(', ') || 'Everyone'}</span>
          </>
        )}
        {tool.config.install?.script ||
        (tool.config.install?.aptPackages?.length ?? 0) > 0 ? (
          <span>
            {isPersonal
              ? 'Installs in owner sandboxes (~/.local/bin)'
              : 'Installed via shared CLI layer'}
          </span>
        ) : tool.hasMcp ? (
          <span>
            {tool.config.mcp?.transport === 'http'
              ? tool.config.mcp.url
              : `${tool.config.mcp?.command ?? ''} ${(tool.config.mcp?.args ?? []).join(' ')}`.trim()}
          </span>
        ) : (
          <span>Uses image-provided binary</span>
        )}
        {(tool.config.auth.egress?.hosts.length ?? 0) > 0 && (
          <span className="font-mono">
            {tool.config.auth.egress!.hosts.join(', ')}
          </span>
        )}
      </div>
    </section>
  );
}

function CLILayerCard({
  layer,
  building,
  onRebuild,
  onViewBuild,
}: {
  layer: CLILayerStatus;
  building: boolean;
  onRebuild: () => void;
  onViewBuild: (buildId: string) => void;
}) {
  const latest = layer.builds[0];
  return (
    <section
      aria-label="Shared CLI layer"
      className="flex flex-col gap-3 rounded-lg border border-border bg-card p-4 sm:flex-row sm:items-center"
    >
      <div className="flex min-w-0 flex-1 items-start gap-3">
        <Layers className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <div className="grid min-w-0 flex-1 gap-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-medium">Shared CLI layer</span>
            {layer.building ? (
              <Badge variant="soft" className="gap-1 text-2xs">
                <Loader2 className="size-3 animate-spin" />
                building
              </Badge>
            ) : layer.latestBuildStatus === 'failed' ? (
              <Badge variant="soft" tone="warning" className="gap-1 text-2xs">
                <CircleAlert className="size-3" />
                last build failed
              </Badge>
            ) : layer.latestRevision > 0 ? (
              <Badge variant="soft" tone="success" className="gap-1 text-2xs">
                <CheckCircle2 className="size-3" />
                rev {layer.latestRevision}
                {layer.readyArches.length > 0 &&
                  ` (${layer.readyArches.join(', ')})`}
              </Badge>
            ) : (
              <Badge variant="outline" className="text-2xs">
                {layer.hasInstall ? 'not built yet' : 'no install scripts'}
              </Badge>
            )}
          </div>
          <p className="text-xs text-muted-foreground">
            {layer.hasInstall
              ? 'Read-only ext4 layer stacked on every sandbox with binaries from enabled organization tools.'
              : 'Add an install script or apt package to any organization tool to build a shared layer.'}
          </p>
        </div>
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        {latest && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => onViewBuild(latest.id)}
          >
            <ScrollText className="size-3.5" />
            Build log
          </Button>
        )}
        <Button
          size="sm"
          variant="outline"
          disabled={!layer.hasInstall || building || layer.building}
          onClick={onRebuild}
        >
          {building || layer.building ? (
            <Loader2 className="size-3.5 animate-spin" />
          ) : (
            <Hammer className="size-3.5" />
          )}
          Rebuild layer
        </Button>
      </div>
    </section>
  );
}

function OrgCredentialDialog({
  tool,
  onClose,
  onSaved,
}: {
  tool: CLITool;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const fields = tool.config.auth.fields?.length
    ? tool.config.auth.fields
    : [{ name: 'token', label: 'Token', secret: true, required: true }];
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(fields.map((f) => [f.name, f.default ?? ''])),
  );

  const saveMut = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT('/cli-tools/{toolId}/org-credential', {
          params: { path: { toolId: tool.id } },
          body: { fields: values },
        }),
      ),
    onSuccess: () => onSaved(),
  });

  const clearMut = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/cli-tools/{toolId}/org-credential', {
          params: { path: { toolId: tool.id } },
        }),
      ),
    onSuccess: () => onSaved(),
  });

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>Organization default for {tool.name}</DialogTitle>
          <DialogDescription>
            Shared fallback token used when a user has not connected their own
            account. Stays in the egress proxy.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            saveMut.mutate();
          }}
        >
          {fields.map((f) => (
            <label key={f.name} className="grid gap-1 text-xs">
              <span className="font-medium">
                {f.label}
                {f.required && ' *'}
              </span>
              <Input
                type={f.secret ? 'password' : 'text'}
                required={!!f.required}
                autoComplete="off"
                placeholder={f.placeholder ?? ''}
                value={values[f.name] ?? ''}
                onChange={(e) =>
                  setValues((prev) => ({ ...prev, [f.name]: e.target.value }))
                }
              />
            </label>
          ))}
          <ErrorText error={saveMut.error ?? clearMut.error} />
          <DialogFooter>
            {tool.hasOrgCredential && (
              <Button
                type="button"
                variant="ghost"
                disabled={clearMut.isPending}
                onClick={() => clearMut.mutate()}
              >
                Remove fallback
              </Button>
            )}
            <Button type="submit" disabled={saveMut.isPending}>
              {saveMut.isPending && (
                <Loader2 className="size-3.5 animate-spin" />
              )}
              Save org fallback
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function CLILayerBuildLogDialog({
  buildId,
  onClose,
}: {
  buildId: string;
  onClose: () => void;
}) {
  const build = useQuery(cliLayerBuildQuery(buildId));
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle>Shared CLI layer build</DialogTitle>
          <DialogDescription>
            {build.data
              ? `Revision ${build.data.revision} · ${build.data.arch} · ${build.data.status}`
              : 'Loading build log…'}
          </DialogDescription>
        </DialogHeader>
        {build.isPending ? (
          <Loading />
        ) : (
          <pre className="max-h-[55vh] overflow-auto rounded-md border border-border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap">
            {build.data?.log || '(no output yet)'}
          </pre>
        )}
        <ErrorText error={build.error} />
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
