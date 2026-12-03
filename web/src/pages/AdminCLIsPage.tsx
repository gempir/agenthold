import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Building2,
  Check,
  CheckCircle2,
  CircleAlert,
  Copy,
  Hammer,
  KeyRound,
  Layers,
  Loader2,
  Pencil,
  Plus,
  ScrollText,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  cliLayerBuildQuery,
  cliPresetsQuery,
  cliToolsQuery,
  meQuery,
  myCLIsQuery,
  type CLIFieldSpec,
  type CLILayerStatus,
  type CLIPreset,
  type CLITool,
  type CLIToolConfig,
  type CLIToolInput,
} from '@/api/queries';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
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
import { Select } from '@/components/ui/select';
import { Textarea } from '@/components/ui/textarea';

type KVRow = { key: string; value: string };

function mapToRows(m?: Record<string, string>): KVRow[] {
  if (!m) return [];
  return Object.entries(m).map(([key, value]) => ({ key, value }));
}

function rowsToMap(rows: KVRow[]): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const k = r.key.trim();
    if (k) out[k] = r.value;
  }
  return Object.keys(out).length ? out : undefined;
}

function splitList(raw: string): string[] {
  return raw
    .split(/[\s,\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function defaultToolInput(): CLIToolInput {
  return {
    slug: '',
    name: '',
    description: '',
    allowedRoles: ['admin', 'user'],
    enabled: true,
    config: {
      auth: {
        mode: 'token',
        allowOrgFallback: false,
        fields: [
          {
            name: 'token',
            label: 'API Token',
            secret: true,
            required: true,
          },
        ],
        egress: {
          hosts: ['api.example.com'],
          header: 'Authorization',
          placeholderOnly: true,
        },
      },
      env: { MY_CLI_TOKEN: '{{placeholder}}' },
    },
  };
}

/** Administration page for org-wide CLI tools, presets, and the shared CLI layer. */
export function AdminCLIsPage() {
  const me = useQuery(meQuery);
  const list = useQuery(cliToolsQuery);
  const presets = useQuery(cliPresetsQuery);
  const qc = useQueryClient();

  const [presetPickerOpen, setPresetPickerOpen] = useState(false);
  const [editing, setEditing] = useState<{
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

  if (me.isPending || list.isPending) return <Loading />;

  const tools = list.data?.tools ?? [];
  const layer = list.data?.layer;

  const openFromPreset = (p: CLIPreset) => {
    setPresetPickerOpen(false);
    setEditing({
      initial: {
        slug: p.slug,
        name: p.toolName,
        description: p.toolDescription,
        allowedRoles: ['admin', 'user'],
        enabled: true,
        config: structuredClone(p.config),
      },
    });
  };

  return (
    <>
      <SettingsHeader
        title="CLI tools"
        description="Install and pre-configure CLIs once for every user. Binaries build into a shared read-only layer, preset config files sync to sandboxes, and users connect their own auth under Settings → CLIs."
      >
        <Button size="sm" onClick={() => setPresetPickerOpen(true)}>
          <Plus className="size-3.5" />
          Add CLI
        </Button>
      </SettingsHeader>

      <div className="grid gap-4">
        <ErrorText
          error={
            list.error ??
            buildLayerMut.error ??
            deleteMut.error ??
            toggleMut.error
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

        {tools.length === 0 ? (
          <div className="grid gap-3 rounded-lg border border-border bg-card p-6 text-center">
            <Terminal className="mx-auto size-6 text-muted-foreground" />
            <div className="grid gap-1">
              <p className="text-sm font-medium">No CLI tools added yet</p>
              <p className="mx-auto max-w-md text-sm text-muted-foreground">
                Start from a preset like Grafana{' '}
                <code className="font-mono">gcx</code>, Sentry CLI, or a custom
                work CLI template (token, OAuth2/OIDC, or interactive CLI
                login).
              </p>
            </div>
            <div className="flex justify-center gap-2">
              <Button size="sm" onClick={() => setPresetPickerOpen(true)}>
                <Sparkles className="size-3.5" />
                Choose a preset or custom CLI
              </Button>
            </div>
          </div>
        ) : (
          <div className="grid gap-3">
            {tools.map((tool) => (
              <section
                key={tool.id}
                aria-label={tool.name}
                className="grid gap-2.5 rounded-lg border border-border bg-card p-4"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="text-sm font-semibold">{tool.name}</h2>
                  <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
                    {tool.slug}
                  </code>
                  {!tool.enabled && <Badge variant="outline">disabled</Badge>}
                  <Badge variant="soft" className="text-2xs">
                    {authModeLabel(tool.config.auth.mode)}
                  </Badge>
                  {tool.config.auth.mode !== 'none' &&
                    (tool.inSandbox ? (
                      <Badge
                        variant="outline"
                        className="text-2xs text-muted-foreground"
                      >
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
                  {tool.hasOrgCredential && (
                    <Badge
                      variant="soft"
                      tone="success"
                      className="gap-1 text-2xs"
                    >
                      <Building2 className="size-3" />
                      org default
                    </Badge>
                  )}

                  <div className="ml-auto flex flex-wrap items-center gap-1.5">
                    {tool.config.auth.mode === 'token' &&
                      tool.config.auth.allowOrgFallback && (
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => setOrgCredTool(tool)}
                        >
                          <KeyRound className="size-3.5" />
                          {tool.hasOrgCredential
                            ? 'Org token'
                            : 'Set org token'}
                        </Button>
                      )}
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() =>
                        setEditing({
                          existing: tool,
                          initial: {
                            slug: tool.slug,
                            name: tool.name,
                            description: tool.description,
                            config: structuredClone(tool.config),
                            allowedRoles: [...tool.allowedRoles],
                            enabled: tool.enabled,
                          },
                        })
                      }
                    >
                      <Pencil className="size-3.5" />
                      Edit
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={toggleMut.isPending}
                      onClick={() => toggleMut.mutate(tool)}
                    >
                      {tool.enabled ? 'Disable' : 'Enable'}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`Delete ${tool.name}`}
                      disabled={deleteMut.isPending}
                      onClick={() => {
                        if (
                          confirm(
                            `Delete ${tool.name}? All users' stored credentials for ${tool.slug} will be removed.`,
                          )
                        ) {
                          deleteMut.mutate(tool.id);
                        }
                      }}
                    >
                      <Trash2 className="size-3.5 text-muted-foreground" />
                    </Button>
                  </div>
                </div>

                {tool.description && (
                  <p className="text-sm text-muted-foreground">
                    {tool.description}
                  </p>
                )}

                <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                  <span>
                    {tool.connectedUsers} user
                    {tool.connectedUsers === 1 ? '' : 's'} connected
                  </span>
                  <span>Roles: {tool.allowedRoles.join(', ')}</span>
                  {tool.config.install?.script ||
                  (tool.config.install?.aptPackages?.length ?? 0) > 0 ? (
                    <span>Installed via shared CLI layer</span>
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
            ))}
          </div>
        )}
      </div>

      <Dialog open={presetPickerOpen} onOpenChange={setPresetPickerOpen}>
        <DialogContent className="max-w-2xl">
          <DialogHeader>
            <DialogTitle>Add a CLI tool</DialogTitle>
            <DialogDescription>
              Pick a starter recipe and customize it for your organization, or
              start from a blank template for any internal CLI.
            </DialogDescription>
          </DialogHeader>
          <div className="grid max-h-[60vh] gap-2 overflow-y-auto py-1">
            {presets.isPending && <Loading />}
            {presets.data?.map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => openFromPreset(p)}
                className="flex flex-col gap-1 rounded-lg border border-border bg-card p-3 text-left transition-colors hover:bg-hover"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium">{p.name}</span>
                  <Badge variant="soft" className="text-2xs">
                    {p.category}
                  </Badge>
                  <Badge variant="outline" className="text-2xs">
                    {authModeLabel(p.config.auth.mode)}
                  </Badge>
                </div>
                <p className="text-xs text-muted-foreground">{p.description}</p>
              </button>
            ))}
          </div>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                setPresetPickerOpen(false);
                setEditing({ initial: defaultToolInput() });
              }}
            >
              Start from blank
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {editing && (
        <CLIToolEditorDialog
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

function authModeLabel(mode: string): string {
  switch (mode) {
    case 'token':
      return 'Token / API key';
    case 'oauth2':
      return 'OAuth2 / OIDC';
    case 'cli_login':
      return 'Interactive CLI login';
    default:
      return 'No auth';
  }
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
              ? 'Read-only ext4 layer stacked on every sandbox with binaries from enabled CLI install scripts.'
              : 'Add an install script or apt package to any CLI to automatically build a shared layer.'}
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

function CLIToolEditorDialog({
  existing,
  initial,
  onClose,
  onSaved,
}: {
  existing?: CLITool;
  initial: CLIToolInput;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const [jsonMode, setJsonMode] = useState(false);
  const [rawJson, setRawJson] = useState('');
  const [jsonErr, setJsonErr] = useState<string | null>(null);

  const [slug, setSlug] = useState(initial.slug);
  const [name, setName] = useState(initial.name);
  const [description, setDescription] = useState(initial.description ?? '');
  const [enabled, setEnabled] = useState(initial.enabled ?? true);
  const [roles, setRoles] = useState<string[]>(
    initial.allowedRoles ?? ['admin', 'user'],
  );
  const [instructions, setInstructions] = useState(
    initial.config.instructions ?? '',
  );
  const [aptPackages, setAptPackages] = useState(
    (initial.config.install?.aptPackages ?? []).join(' '),
  );
  const [installScript, setInstallScript] = useState(
    initial.config.install?.script ?? '',
  );
  const [envRows, setEnvRows] = useState<KVRow[]>(
    mapToRows(initial.config.env),
  );
  const [fileRows, setFileRows] = useState<KVRow[]>(
    mapToRows(initial.config.files),
  );

  // Auth state
  const [authMode, setAuthMode] = useState<CLIToolConfig['auth']['mode']>(
    initial.config.auth.mode,
  );
  const [allowOrgFallback, setAllowOrgFallback] = useState(
    !!initial.config.auth.allowOrgFallback,
  );
  const [inSandbox, setInSandbox] = useState(!!initial.config.auth.inSandbox);
  const [helpText, setHelpText] = useState(initial.config.auth.helpText ?? '');
  const [helpUrl, setHelpUrl] = useState(initial.config.auth.helpUrl ?? '');

  // Token fields
  const [fields, setFields] = useState<CLIFieldSpec[]>(
    initial.config.auth.fields?.length
      ? initial.config.auth.fields
      : [{ name: 'token', label: 'API Token', secret: true, required: true }],
  );

  // Egress auth
  const [hosts, setHosts] = useState(
    (initial.config.auth.egress?.hosts ?? []).join(', '),
  );
  const [egressHeader, setEgressHeader] = useState(
    initial.config.auth.egress?.header ?? 'Authorization',
  );
  const [egressTemplate, setEgressTemplate] = useState(
    initial.config.auth.egress?.template ?? '',
  );
  const [placeholderOnly, setPlaceholderOnly] = useState(
    initial.config.auth.egress?.placeholderOnly ?? true,
  );
  const [placeholderPrefix, setPlaceholderPrefix] = useState(
    initial.config.auth.egress?.placeholderPrefix ?? '',
  );

  // Verify
  const [verifyUrl, setVerifyUrl] = useState(
    initial.config.auth.verify?.url ?? '',
  );
  const [verifyLabelPath, setVerifyLabelPath] = useState(
    initial.config.auth.verify?.labelJsonPath ?? '',
  );

  // OAuth2
  const [oauthFlow, setOauthFlow] = useState<'authorization_code' | 'device'>(
    initial.config.auth.oauth?.flow ?? 'authorization_code',
  );
  const [oauthIssuer, setOauthIssuer] = useState(
    initial.config.auth.oauth?.issuer ?? '',
  );
  const [oauthAuthorizeUrl, setOauthAuthorizeUrl] = useState(
    initial.config.auth.oauth?.authorizeUrl ?? '',
  );
  const [oauthTokenUrl, setOauthTokenUrl] = useState(
    initial.config.auth.oauth?.tokenUrl ?? '',
  );
  const [oauthDeviceUrl, setOauthDeviceUrl] = useState(
    initial.config.auth.oauth?.deviceAuthUrl ?? '',
  );
  const [oauthUserinfoUrl, setOauthUserinfoUrl] = useState(
    initial.config.auth.oauth?.userinfoUrl ?? '',
  );
  const [oauthClientId, setOauthClientId] = useState(
    initial.config.auth.oauth?.clientId ?? '',
  );
  const [oauthClientSecret, setOauthClientSecret] = useState('');
  const [oauthScopes, setOauthScopes] = useState(
    (initial.config.auth.oauth?.scopes ?? []).join(' '),
  );
  const [oauthLabelPath, setOauthLabelPath] = useState(
    initial.config.auth.oauth?.labelJsonPath ?? '',
  );
  const [copiedCallback, setCopiedCallback] = useState(false);

  // CLI login
  const [cliLoginCmd, setCliLoginCmd] = useState(
    initial.config.auth.cliLogin?.command ?? '',
  );
  const [cliLoginPaths, setCliLoginPaths] = useState(
    (initial.config.auth.cliLogin?.credentialPaths ?? []).join('\n'),
  );
  const [cliLoginCallbackMode, setCliLoginCallbackMode] = useState<
    'auto' | 'stdin' | 'localhost_replay' | 'poll'
  >(initial.config.auth.cliLogin?.callbackMode ?? 'auto');
  const [cliLoginUrlPattern, setCliLoginUrlPattern] = useState(
    initial.config.auth.cliLogin?.urlPattern ?? '',
  );
  const [cliLoginEnvRows, setCliLoginEnvRows] = useState<KVRow[]>(
    mapToRows(initial.config.auth.cliLogin?.env),
  );

  const buildPayload = (): CLIToolInput => {
    const auth: CLIToolConfig['auth'] = {
      mode: authMode,
      allowOrgFallback: authMode === 'token' ? allowOrgFallback : false,
      inSandbox: authMode === 'cli_login' ? true : inSandbox,
      ...(helpText.trim() && { helpText: helpText.trim() }),
      ...(helpUrl.trim() && { helpUrl: helpUrl.trim() }),
    };

    const parsedHosts = splitList(hosts);
    const egressCfg = parsedHosts.length
      ? {
          hosts: parsedHosts,
          ...(egressHeader.trim() && { header: egressHeader.trim() }),
          ...(egressTemplate.trim() && { template: egressTemplate.trim() }),
          placeholderOnly,
          ...(placeholderPrefix.trim() && {
            placeholderPrefix: placeholderPrefix.trim(),
          }),
        }
      : undefined;

    if (authMode === 'token') {
      auth.fields = fields.filter((f) => f.name.trim());
      if (!inSandbox && egressCfg) auth.egress = egressCfg;
      if (verifyUrl.trim()) {
        auth.verify = {
          url: verifyUrl.trim(),
          method: 'GET',
          ...(verifyLabelPath.trim() && {
            labelJsonPath: verifyLabelPath.trim(),
          }),
        };
      }
    } else if (authMode === 'oauth2') {
      auth.oauth = {
        flow: oauthFlow,
        clientId: oauthClientId.trim(),
        ...(oauthIssuer.trim() && { issuer: oauthIssuer.trim() }),
        ...(oauthAuthorizeUrl.trim() && {
          authorizeUrl: oauthAuthorizeUrl.trim(),
        }),
        ...(oauthTokenUrl.trim() && { tokenUrl: oauthTokenUrl.trim() }),
        ...(oauthDeviceUrl.trim() && { deviceAuthUrl: oauthDeviceUrl.trim() }),
        ...(oauthUserinfoUrl.trim() && {
          userinfoUrl: oauthUserinfoUrl.trim(),
        }),
        ...(oauthLabelPath.trim() && { labelJsonPath: oauthLabelPath.trim() }),
        ...(splitList(oauthScopes).length > 0 && {
          scopes: splitList(oauthScopes),
        }),
      };
      if (egressCfg) auth.egress = egressCfg;
    } else if (authMode === 'cli_login') {
      auth.cliLogin = {
        command: cliLoginCmd.trim(),
        credentialPaths: splitList(cliLoginPaths),
        callbackMode: cliLoginCallbackMode,
        ...(cliLoginUrlPattern.trim() && {
          urlPattern: cliLoginUrlPattern.trim(),
        }),
        ...(rowsToMap(cliLoginEnvRows) && {
          env: rowsToMap(cliLoginEnvRows),
        }),
      };
    }

    const pkgs = splitList(aptPackages);
    const config: CLIToolConfig = {
      ...(pkgs.length > 0 || installScript.trim()
        ? {
            install: {
              ...(pkgs.length > 0 && { aptPackages: pkgs }),
              ...(installScript.trim() && { script: installScript }),
            },
          }
        : {}),
      ...(instructions.trim() && { instructions: instructions.trim() }),
      ...(rowsToMap(envRows) && { env: rowsToMap(envRows) }),
      ...(rowsToMap(fileRows) && { files: rowsToMap(fileRows) }),
      auth,
    };

    const payload: CLIToolInput = {
      slug: slug.trim(),
      name: name.trim(),
      description: description.trim(),
      allowedRoles: roles,
      enabled,
      config,
    };
    if (oauthClientSecret.trim()) {
      payload.oauthClientSecret = oauthClientSecret.trim();
    }
    return payload;
  };

  const toggleJsonMode = () => {
    if (!jsonMode) {
      setRawJson(JSON.stringify(buildPayload(), null, 2));
      setJsonErr(null);
      setJsonMode(true);
    } else {
      try {
        const parsed = JSON.parse(rawJson) as CLIToolInput;
        setSlug(parsed.slug ?? '');
        setName(parsed.name ?? '');
        setDescription(parsed.description ?? '');
        setEnabled(parsed.enabled ?? true);
        setRoles(parsed.allowedRoles ?? ['admin', 'user']);
        setInstructions(parsed.config?.instructions ?? '');
        setAptPackages((parsed.config?.install?.aptPackages ?? []).join(' '));
        setInstallScript(parsed.config?.install?.script ?? '');
        setEnvRows(mapToRows(parsed.config?.env));
        setFileRows(mapToRows(parsed.config?.files));
        const a = parsed.config?.auth;
        if (a) {
          setAuthMode(a.mode ?? 'none');
          setAllowOrgFallback(!!a.allowOrgFallback);
          setInSandbox(!!a.inSandbox);
          setHelpText(a.helpText ?? '');
          setHelpUrl(a.helpUrl ?? '');
          if (a.fields?.length) setFields(a.fields);
          setHosts((a.egress?.hosts ?? []).join(', '));
          setEgressHeader(a.egress?.header ?? 'Authorization');
          setEgressTemplate(a.egress?.template ?? '');
          setPlaceholderOnly(a.egress?.placeholderOnly ?? true);
          setPlaceholderPrefix(a.egress?.placeholderPrefix ?? '');
          setVerifyUrl(a.verify?.url ?? '');
          setVerifyLabelPath(a.verify?.labelJsonPath ?? '');
          if (a.oauth) {
            setOauthFlow(a.oauth.flow ?? 'authorization_code');
            setOauthIssuer(a.oauth.issuer ?? '');
            setOauthAuthorizeUrl(a.oauth.authorizeUrl ?? '');
            setOauthTokenUrl(a.oauth.tokenUrl ?? '');
            setOauthDeviceUrl(a.oauth.deviceAuthUrl ?? '');
            setOauthUserinfoUrl(a.oauth.userinfoUrl ?? '');
            setOauthClientId(a.oauth.clientId ?? '');
            setOauthScopes((a.oauth.scopes ?? []).join(' '));
            setOauthLabelPath(a.oauth.labelJsonPath ?? '');
          }
          if (a.cliLogin) {
            setCliLoginCmd(a.cliLogin.command ?? '');
            setCliLoginPaths((a.cliLogin.credentialPaths ?? []).join('\n'));
            setCliLoginCallbackMode(a.cliLogin.callbackMode ?? 'auto');
            setCliLoginUrlPattern(a.cliLogin.urlPattern ?? '');
            setCliLoginEnvRows(mapToRows(a.cliLogin.env));
          }
        }
        setJsonErr(null);
        setJsonMode(false);
      } catch (err) {
        setJsonErr(err instanceof Error ? err.message : 'Invalid JSON');
      }
    }
  };

  const saveMut = useMutation({
    mutationFn: async () => {
      let body: CLIToolInput;
      if (jsonMode) {
        body = JSON.parse(rawJson) as CLIToolInput;
      } else {
        body = buildPayload();
      }
      if (existing) {
        return unwrap(
          api.PUT('/cli-tools/{toolId}', {
            params: { path: { toolId: existing.id } },
            body,
          }),
        );
      }
      return unwrap(api.POST('/cli-tools', { body }));
    },
    onSuccess: () => onSaved(),
  });

  const callbackUrl = `${window.location.origin}/api/v1/me/clis/oauth/callback`;

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <div className="flex items-center justify-between gap-2 pr-6">
            <div>
              <DialogTitle>
                {existing ? `Edit ${existing.name}` : 'Configure CLI tool'}
              </DialogTitle>
              <DialogDescription>
                Declarative recipe for installing, pre-configuring, and
                authenticating any CLI across all sandboxes.
              </DialogDescription>
            </div>
            <Button
              size="sm"
              variant="outline"
              type="button"
              onClick={toggleJsonMode}
            >
              {jsonMode ? 'Form editor' : 'JSON recipe'}
            </Button>
          </div>
        </DialogHeader>

        <form
          className="grid max-h-[68vh] gap-4 overflow-y-auto pr-1"
          onSubmit={(e) => {
            e.preventDefault();
            saveMut.mutate();
          }}
        >
          {jsonMode ? (
            <div className="grid gap-2">
              <Textarea
                rows={20}
                className="font-mono text-xs"
                value={rawJson}
                onChange={(e) => setRawJson(e.target.value)}
              />
              {jsonErr && <p className="text-xs text-destructive">{jsonErr}</p>}
            </div>
          ) : (
            <>
              <div className="grid gap-3 sm:grid-cols-2">
                <label className="grid gap-1 text-xs">
                  <span className="font-medium">Name *</span>
                  <Input
                    required
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Grafana CLI (gcx)"
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span className="font-medium">Slug *</span>
                  <Input
                    required
                    value={slug}
                    onChange={(e) => setSlug(e.target.value)}
                    placeholder="gcx"
                    className="font-mono"
                  />
                </label>
              </div>

              <label className="grid gap-1 text-xs">
                <span className="font-medium">Description</span>
                <Input
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  placeholder="Query Grafana dashboards, alerts, and logs."
                />
              </label>

              <label className="grid gap-1 text-xs">
                <span className="font-medium">
                  Agent instructions (added to AGENTS.md)
                </span>
                <Textarea
                  rows={2}
                  value={instructions}
                  onChange={(e) => setInstructions(e.target.value)}
                  placeholder="`gcx` is pre-configured for the default context. Run `gcx --help` to inspect commands."
                />
              </label>

              <div className="flex flex-wrap items-center gap-4 text-xs">
                <label className="flex items-center gap-2">
                  <Checkbox
                    checked={enabled}
                    onChange={(e) => setEnabled(e.target.checked)}
                  />
                  <span>Enabled</span>
                </label>
                <span className="text-muted-foreground">Allowed roles:</span>
                {(['admin', 'user'] as const).map((r) => (
                  <label key={r} className="flex items-center gap-1.5">
                    <Checkbox
                      checked={roles.includes(r)}
                      onChange={(e) =>
                        setRoles((prev) =>
                          e.target.checked
                            ? [...prev, r]
                            : prev.filter((x) => x !== r),
                        )
                      }
                    />
                    <span>{r}</span>
                  </label>
                ))}
              </div>

              <fieldset className="grid gap-2.5 rounded-md border border-border p-3">
                <legend className="px-1 text-xs font-semibold">
                  Installation (shared read-only CLI layer)
                </legend>
                <label className="grid gap-1 text-xs">
                  <span className="font-medium">APT packages (optional)</span>
                  <Input
                    value={aptPackages}
                    onChange={(e) => setAptPackages(e.target.value)}
                    placeholder="e.g. jq glab"
                    className="font-mono"
                  />
                </label>
                <label className="grid gap-1 text-xs">
                  <span className="font-medium">
                    Install script (optional bash, runs as root during layer
                    build)
                  </span>
                  <Textarea
                    rows={4}
                    className="font-mono text-xs"
                    value={installScript}
                    onChange={(e) => setInstallScript(e.target.value)}
                    placeholder={`arch=$(dpkg --print-architecture)\ncurl -fsSL https://.../my-cli_linux_\${arch}.tar.gz | tar -xz -C /usr/local/bin my-cli`}
                  />
                </label>
              </fieldset>

              <fieldset className="grid gap-2.5 rounded-md border border-border p-3">
                <legend className="px-1 text-xs font-semibold">
                  Preset environment &amp; config files
                </legend>
                <p className="text-2xs text-muted-foreground">
                  Supports{' '}
                  <code className="font-mono">{'{{placeholder}}'}</code>,{' '}
                  <code className="font-mono">{'{{user.email}}'}</code>, and{' '}
                  <code className="font-mono">{'{{user.name}}'}</code>.
                </p>

                <div className="grid gap-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-medium">
                      Environment variables
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        setEnvRows((r) => [...r, { key: '', value: '' }])
                      }
                    >
                      <Plus className="size-3" /> Add env
                    </Button>
                  </div>
                  {envRows.map((row, idx) => (
                    <div key={idx} className="flex gap-2">
                      <Input
                        className="font-mono text-xs"
                        placeholder="GRAFANA_TOKEN"
                        value={row.key}
                        onChange={(e) =>
                          setEnvRows((prev) =>
                            prev.map((x, i) =>
                              i === idx ? { ...x, key: e.target.value } : x,
                            ),
                          )
                        }
                      />
                      <Input
                        className="font-mono text-xs"
                        placeholder="{{placeholder}}"
                        value={row.value}
                        onChange={(e) =>
                          setEnvRows((prev) =>
                            prev.map((x, i) =>
                              i === idx ? { ...x, value: e.target.value } : x,
                            ),
                          )
                        }
                      />
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() =>
                          setEnvRows((prev) => prev.filter((_, i) => i !== idx))
                        }
                      >
                        <X className="size-3.5" />
                      </Button>
                    </div>
                  ))}
                </div>

                <div className="grid gap-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-medium">
                      Preset config files (relative to $HOME)
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        setFileRows((r) => [...r, { key: '', value: '' }])
                      }
                    >
                      <Plus className="size-3" /> Add file
                    </Button>
                  </div>
                  {fileRows.map((row, idx) => (
                    <div
                      key={idx}
                      className="grid gap-1.5 rounded border border-border/70 p-2"
                    >
                      <div className="flex gap-2">
                        <Input
                          className="font-mono text-xs"
                          placeholder=".config/gcx/config.yaml"
                          value={row.key}
                          onChange={(e) =>
                            setFileRows((prev) =>
                              prev.map((x, i) =>
                                i === idx ? { ...x, key: e.target.value } : x,
                              ),
                            )
                          }
                        />
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            setFileRows((prev) =>
                              prev.filter((_, i) => i !== idx),
                            )
                          }
                        >
                          <X className="size-3.5" />
                        </Button>
                      </div>
                      <Textarea
                        rows={4}
                        className="font-mono text-xs"
                        placeholder="File contents..."
                        value={row.value}
                        onChange={(e) =>
                          setFileRows((prev) =>
                            prev.map((x, i) =>
                              i === idx ? { ...x, value: e.target.value } : x,
                            ),
                          )
                        }
                      />
                    </div>
                  ))}
                </div>
              </fieldset>

              <fieldset className="grid gap-3 rounded-md border border-border p-3">
                <legend className="px-1 text-xs font-semibold">
                  Authentication
                </legend>
                <label className="grid gap-1 text-xs">
                  <span className="font-medium">Auth mode</span>
                  <Select
                    value={authMode}
                    onChange={(e) =>
                      setAuthMode(
                        e.target.value as CLIToolConfig['auth']['mode'],
                      )
                    }
                  >
                    <option value="token">
                      Token / API Key (proxy-protected)
                    </option>
                    <option value="oauth2">
                      OAuth2 / OIDC (browser or device flow, proxy-protected)
                    </option>
                    <option value="cli_login">
                      Interactive CLI Login (captures credential files)
                    </option>
                    <option value="none">No authentication</option>
                  </Select>
                </label>

                {authMode !== 'none' && (
                  <div className="grid gap-2 sm:grid-cols-2">
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">Help text for users</span>
                      <Input
                        value={helpText}
                        onChange={(e) => setHelpText(e.target.value)}
                        placeholder="Where to create a token or sign in"
                      />
                    </label>
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">Help URL (optional)</span>
                      <Input
                        value={helpUrl}
                        onChange={(e) => setHelpUrl(e.target.value)}
                        placeholder="https://myorg.grafana.net/org/serviceaccounts"
                      />
                    </label>
                  </div>
                )}

                {authMode === 'token' && (
                  <div className="grid gap-3">
                    <div className="flex flex-wrap gap-4 text-xs">
                      <label className="flex items-center gap-2">
                        <Checkbox
                          checked={allowOrgFallback}
                          onChange={(e) =>
                            setAllowOrgFallback(e.target.checked)
                          }
                        />
                        <span>Allow shared org fallback token</span>
                      </label>
                      <label className="flex items-center gap-2">
                        <Checkbox
                          checked={inSandbox}
                          onChange={(e) => setInSandbox(e.target.checked)}
                        />
                        <span>
                          Deliver real token in sandbox (only for non-HTTP CLIs)
                        </span>
                      </label>
                    </div>

                    <div className="grid gap-1.5">
                      <div className="flex items-center justify-between">
                        <span className="text-xs font-medium">
                          Credential fields
                        </span>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            setFields((prev) => [
                              ...prev,
                              {
                                name: '',
                                label: '',
                                secret: true,
                                required: true,
                              },
                            ])
                          }
                        >
                          <Plus className="size-3" /> Add field
                        </Button>
                      </div>
                      {fields.map((f, idx) => (
                        <div
                          key={idx}
                          className="grid items-center gap-2 sm:grid-cols-[1fr_1fr_auto_auto]"
                        >
                          <Input
                            className="font-mono text-xs"
                            placeholder="token"
                            value={f.name}
                            onChange={(e) =>
                              setFields((prev) =>
                                prev.map((x, i) =>
                                  i === idx
                                    ? { ...x, name: e.target.value }
                                    : x,
                                ),
                              )
                            }
                          />
                          <Input
                            className="text-xs"
                            placeholder="API Token"
                            value={f.label}
                            onChange={(e) =>
                              setFields((prev) =>
                                prev.map((x, i) =>
                                  i === idx
                                    ? { ...x, label: e.target.value }
                                    : x,
                                ),
                              )
                            }
                          />
                          <label className="flex items-center gap-1 text-2xs">
                            <Checkbox
                              checked={!!f.secret}
                              onChange={(e) =>
                                setFields((prev) =>
                                  prev.map((x, i) =>
                                    i === idx
                                      ? { ...x, secret: e.target.checked }
                                      : x,
                                  ),
                                )
                              }
                            />
                            secret
                          </label>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={fields.length <= 1}
                            onClick={() =>
                              setFields((prev) =>
                                prev.filter((_, i) => i !== idx),
                              )
                            }
                          >
                            <X className="size-3.5" />
                          </Button>
                        </div>
                      ))}
                    </div>

                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Verify URL (optional)
                        </span>
                        <Input
                          value={verifyUrl}
                          onChange={(e) => setVerifyUrl(e.target.value)}
                          placeholder="https://myorg.grafana.net/api/user"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Label JSON path (optional)
                        </span>
                        <Input
                          value={verifyLabelPath}
                          onChange={(e) => setVerifyLabelPath(e.target.value)}
                          placeholder="email"
                          className="font-mono"
                        />
                      </label>
                    </div>
                  </div>
                )}

                {authMode === 'oauth2' && (
                  <div className="grid gap-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded bg-muted/50 px-2.5 py-2 text-xs">
                      <div className="min-w-0">
                        <span className="text-muted-foreground">
                          Redirect URI:{' '}
                        </span>
                        <code className="font-mono break-all">
                          {callbackUrl}
                        </code>
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          void navigator.clipboard.writeText(callbackUrl);
                          setCopiedCallback(true);
                          window.setTimeout(
                            () => setCopiedCallback(false),
                            1500,
                          );
                        }}
                      >
                        {copiedCallback ? (
                          <Check className="size-3.5" />
                        ) : (
                          <Copy className="size-3.5" />
                        )}
                      </Button>
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">OAuth2 Flow</span>
                        <Select
                          value={oauthFlow}
                          onChange={(e) =>
                            setOauthFlow(
                              e.target.value as 'authorization_code' | 'device',
                            )
                          }
                        >
                          <option value="authorization_code">
                            Browser redirect (Auth Code + PKCE)
                          </option>
                          <option value="device">
                            Device Authorization Flow
                          </option>
                        </Select>
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          OIDC Issuer URL (auto-discovers endpoints)
                        </span>
                        <Input
                          value={oauthIssuer}
                          onChange={(e) => setOauthIssuer(e.target.value)}
                          placeholder="https://auth.example.com"
                        />
                      </label>
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Client ID *</span>
                        <Input
                          required
                          value={oauthClientId}
                          onChange={(e) => setOauthClientId(e.target.value)}
                          className="font-mono"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Client Secret{' '}
                          {existing?.hasClientSecret
                            ? '(leave blank to keep existing)'
                            : '(optional for PKCE)'}
                        </span>
                        <Input
                          type="password"
                          autoComplete="new-password"
                          value={oauthClientSecret}
                          onChange={(e) => setOauthClientSecret(e.target.value)}
                          placeholder={
                            existing?.hasClientSecret ? '••••••••' : ''
                          }
                        />
                      </label>
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Scopes</span>
                        <Input
                          value={oauthScopes}
                          onChange={(e) => setOauthScopes(e.target.value)}
                          placeholder="openid profile email offline_access"
                          className="font-mono"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Userinfo label path (optional)
                        </span>
                        <Input
                          value={oauthLabelPath}
                          onChange={(e) => setOauthLabelPath(e.target.value)}
                          placeholder="email"
                          className="font-mono"
                        />
                      </label>
                    </div>
                    <details className="rounded border border-border/60 p-2 text-xs">
                      <summary className="cursor-pointer font-medium text-muted-foreground">
                        Manual OAuth2 endpoints (if no OIDC discovery)
                      </summary>
                      <div className="mt-2 grid gap-2 sm:grid-cols-2">
                        <Input
                          placeholder="Authorize URL"
                          value={oauthAuthorizeUrl}
                          onChange={(e) => setOauthAuthorizeUrl(e.target.value)}
                        />
                        <Input
                          placeholder="Token URL"
                          value={oauthTokenUrl}
                          onChange={(e) => setOauthTokenUrl(e.target.value)}
                        />
                        <Input
                          placeholder="Device Authorization URL"
                          value={oauthDeviceUrl}
                          onChange={(e) => setOauthDeviceUrl(e.target.value)}
                        />
                        <Input
                          placeholder="Userinfo URL"
                          value={oauthUserinfoUrl}
                          onChange={(e) => setOauthUserinfoUrl(e.target.value)}
                        />
                      </div>
                    </details>
                  </div>
                )}

                {((authMode === 'token' && !inSandbox) ||
                  authMode === 'oauth2') && (
                  <div className="grid gap-2 border-t border-border/60 pt-2.5">
                    <span className="text-xs font-medium">
                      Egress proxy injection (keeps real secrets out of
                      sandboxes)
                    </span>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Allowed hosts *</span>
                        <Input
                          required
                          value={hosts}
                          onChange={(e) => setHosts(e.target.value)}
                          placeholder="myorg.grafana.net, *.example.com"
                          className="font-mono"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Header (blank = replace placeholder anywhere)
                        </span>
                        <Input
                          value={egressHeader}
                          onChange={(e) => setEgressHeader(e.target.value)}
                          placeholder="Authorization"
                          className="font-mono"
                        />
                      </label>
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Header template (optional)
                        </span>
                        <Input
                          value={egressTemplate}
                          onChange={(e) => setEgressTemplate(e.target.value)}
                          placeholder="Bearer {{.Value}}"
                          className="font-mono"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Placeholder prefix (optional)
                        </span>
                        <Input
                          value={placeholderPrefix}
                          onChange={(e) => setPlaceholderPrefix(e.target.value)}
                          placeholder="glsa_"
                          className="font-mono"
                        />
                      </label>
                    </div>
                    <label className="flex items-center gap-2 text-xs">
                      <Checkbox
                        checked={placeholderOnly}
                        onChange={(e) => setPlaceholderOnly(e.target.checked)}
                      />
                      <span>
                        Replace placeholder in header only (recommended when CLI
                        sends its own Bearer/Basic prefix)
                      </span>
                    </label>
                  </div>
                )}

                {authMode === 'cli_login' && (
                  <div className="grid gap-2.5">
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">Login command *</span>
                      <Input
                        required
                        className="font-mono"
                        value={cliLoginCmd}
                        onChange={(e) => setCliLoginCmd(e.target.value)}
                        placeholder="gcx login"
                      />
                    </label>
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">
                        Credential file paths to capture (one per line, relative
                        to $HOME) *
                      </span>
                      <Textarea
                        required
                        rows={3}
                        className="font-mono text-xs"
                        value={cliLoginPaths}
                        onChange={(e) => setCliLoginPaths(e.target.value)}
                        placeholder=".config/gcx/config.yaml"
                      />
                    </label>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Callback handling</span>
                        <Select
                          value={cliLoginCallbackMode}
                          onChange={(e) =>
                            setCliLoginCallbackMode(
                              e.target.value as
                                'auto' | 'stdin' | 'localhost_replay' | 'poll',
                            )
                          }
                        >
                          <option value="auto">
                            Auto (code or localhost URL replay)
                          </option>
                          <option value="localhost_replay">
                            Localhost callback URL replay
                          </option>
                          <option value="stdin">Paste code to stdin</option>
                          <option value="poll">
                            Auto-poll only (device code)
                          </option>
                        </Select>
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Custom URL regex (optional)
                        </span>
                        <Input
                          className="font-mono"
                          value={cliLoginUrlPattern}
                          onChange={(e) =>
                            setCliLoginUrlPattern(e.target.value)
                          }
                          placeholder="https://auth\\.example\\.com/\\S+"
                        />
                      </label>
                    </div>
                    <div className="grid gap-1.5">
                      <div className="flex items-center justify-between">
                        <span className="text-xs font-medium">
                          Extra env during login (optional)
                        </span>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            setCliLoginEnvRows((r) => [
                              ...r,
                              { key: '', value: '' },
                            ])
                          }
                        >
                          <Plus className="size-3" /> Add env
                        </Button>
                      </div>
                      {cliLoginEnvRows.map((row, idx) => (
                        <div key={idx} className="flex gap-2">
                          <Input
                            className="font-mono text-xs"
                            placeholder="GCX_KEYCHAIN"
                            value={row.key}
                            onChange={(e) =>
                              setCliLoginEnvRows((prev) =>
                                prev.map((x, i) =>
                                  i === idx ? { ...x, key: e.target.value } : x,
                                ),
                              )
                            }
                          />
                          <Input
                            className="font-mono text-xs"
                            placeholder="off"
                            value={row.value}
                            onChange={(e) =>
                              setCliLoginEnvRows((prev) =>
                                prev.map((x, i) =>
                                  i === idx
                                    ? { ...x, value: e.target.value }
                                    : x,
                                ),
                              )
                            }
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              setCliLoginEnvRows((prev) =>
                                prev.filter((_, i) => i !== idx),
                              )
                            }
                          >
                            <X className="size-3.5" />
                          </Button>
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </fieldset>
            </>
          )}

          <ErrorText error={saveMut.error} />

          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={saveMut.isPending}>
              {saveMut.isPending && (
                <Loader2 className="size-3.5 animate-spin" />
              )}
              {existing ? 'Save changes' : 'Create CLI tool'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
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
