import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  Check,
  ChevronRight,
  Copy,
  Download,
  Loader2,
  Plug,
  Plus,
  SlidersHorizontal,
  Terminal,
  X,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  cliPresetsQuery,
  type CLIFieldSpec,
  type CLIPreset,
  type CLIToolConfig,
  type CLIToolInput,
} from '@/api/queries';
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

export type ToolKind = 'cli' | 'mcp';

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

function splitLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function slugify(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40);
}

function hostFromUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    return new URL(trimmed).hostname;
  } catch {
    return '';
  }
}

export function authModeLabel(mode: string): string {
  switch (mode) {
    case 'token':
      return 'API token';
    case 'oauth2':
      return 'OAuth2 / OIDC';
    case 'cli_login':
      return 'Interactive login';
    case 'file':
      return 'Credential file';
    default:
      return 'No auth';
  }
}

function pickAuthExtras(a: CLIToolConfig['auth']) {
  return {
    mode: a.mode,
    label: a.label,
    env: a.env,
    file: a.file,
    alternatives: a.alternatives,
  };
}

export function presetToToolInput(
  p: CLIPreset,
  scope: 'org' | 'personal',
): CLIToolInput {
  const cfg = structuredClone(p.config);
  if (scope === 'personal') {
    if (cfg.install?.aptPackages) {
      delete cfg.install.aptPackages;
    }
    cfg.auth.allowOrgFallback = false;
  }
  return {
    slug: p.slug,
    name: p.toolName,
    description: p.toolDescription,
    ...(scope === 'org' ? { allowedRoles: ['admin', 'user'] } : {}),
    enabled: true,
    config: cfg,
  };
}

function isQuickInstallable(p: CLIPreset, scope: 'org' | 'personal'): boolean {
  if (p.category === 'Custom' || p.config.mcp) return false;
  const serialized = JSON.stringify(p.config);
  if (serialized.includes('example.com') || serialized.includes('myorg.')) {
    return false;
  }
  if (scope === 'personal') {
    if ((p.config.install?.aptPackages?.length ?? 0) > 0) return false;
    const sc = p.config.install?.script ?? '';
    if (sc.includes('/usr/local/bin') && !sc.includes('.local/bin')) {
      return false;
    }
    if (sc.includes('sentry.io/get-cli')) return false;
  }
  return true;
}

export function defaultCLIInput(): CLIToolInput {
  return {
    slug: '',
    name: '',
    description: '',
    allowedRoles: ['admin', 'user'],
    enabled: true,
    config: {
      auth: {
        mode: 'none',
        allowOrgFallback: false,
      },
    },
  };
}

export function defaultMCPInput(
  transport: 'http' | 'stdio' = 'http',
): CLIToolInput {
  if (transport === 'stdio') {
    return {
      slug: '',
      name: '',
      description: '',
      allowedRoles: ['admin', 'user'],
      enabled: true,
      config: {
        mcp: {
          transport: 'stdio',
          command: 'npx',
          args: [],
        },
        auth: {
          mode: 'none',
          allowOrgFallback: false,
        },
      },
    };
  }
  return {
    slug: '',
    name: '',
    description: '',
    allowedRoles: ['admin', 'user'],
    enabled: true,
    config: {
      mcp: {
        transport: 'http',
        url: '',
      },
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
      },
    },
  };
}

export function defaultToolInput(): CLIToolInput {
  return defaultCLIInput();
}

export function PresetPickerDialog({
  open,
  onOpenChange,
  scope,
  initialKind = 'cli',
  existingSlugs = [],
  onPickPreset,
  onQuickInstalled,
  onBlank,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  scope: 'org' | 'personal';
  initialKind?: ToolKind;
  existingSlugs?: string[];
  onPickPreset: (preset: CLIPreset, kind: ToolKind) => void;
  onQuickInstalled: () => Promise<void>;
  onBlank: (kind: ToolKind) => void;
}) {
  const presets = useQuery({ ...cliPresetsQuery, enabled: open });
  const [kind, setKind] = useState<ToolKind>(initialKind);
  const [prevInitial, setPrevInitial] = useState(initialKind);
  const [prevOpen, setPrevOpen] = useState(open);

  if (open !== prevOpen || initialKind !== prevInitial) {
    setPrevOpen(open);
    setPrevInitial(initialKind);
    if (open) {
      setKind(initialKind);
    }
  }

  const [installingId, setInstallingId] = useState<string | null>(null);
  const quickInstallMut = useMutation({
    mutationFn: async (p: CLIPreset) => {
      setInstallingId(p.id);
      const body = presetToToolInput(p, scope);
      if (scope === 'personal') {
        return unwrap(api.POST('/me/clis', { body }));
      }
      return unwrap(api.POST('/cli-tools', { body }));
    },
    onSuccess: async () => {
      setInstallingId(null);
      await onQuickInstalled();
      onOpenChange(false);
    },
    onError: () => {
      setInstallingId(null);
    },
  });

  const installedSet = new Set(existingSlugs.map((s) => s.toLowerCase()));
  const allPresets = presets.data ?? [];
  const cliPresets = allPresets.filter(
    (p) => !p.config.mcp && p.category !== 'Custom',
  );
  const mcpPresets = allPresets.filter((p) => !!p.config.mcp);
  const visible = kind === 'mcp' ? mcpPresets : cliPresets;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {kind === 'mcp'
              ? scope === 'personal'
                ? 'Add an MCP server'
                : 'Add an organization MCP server'
              : scope === 'personal'
                ? 'Add a CLI tool'
                : 'Add an organization CLI tool'}
          </DialogTitle>
          <DialogDescription>
            {kind === 'mcp'
              ? 'Connect a remote HTTP or local stdio MCP server for your agent sessions.'
              : scope === 'personal'
                ? 'Install a CLI into your sandboxes. An admin can promote it to the organization later.'
                : 'Install a CLI into the shared layer for everyone in your organization.'}
          </DialogDescription>
        </DialogHeader>

        <div
          role="tablist"
          aria-label="Tool type"
          className="grid grid-cols-2 gap-1 rounded-lg bg-muted/60 p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={kind === 'cli'}
            onClick={() => setKind('cli')}
            className={`flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              kind === 'cli'
                ? 'bg-card text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Terminal className="size-3.5" />
            CLI tools
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={kind === 'mcp'}
            onClick={() => setKind('mcp')}
            className={`flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              kind === 'mcp'
                ? 'bg-card text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Plug className="size-3.5" />
            MCP servers
          </button>
        </div>

        <div className="grid max-h-[56vh] gap-2 overflow-y-auto py-0.5">
          {presets.isPending && <Loading />}
          <ErrorText error={presets.error ?? quickInstallMut.error} />
          {visible.map((p) => {
            const alreadyInstalled = installedSet.has(p.slug.toLowerCase());
            const canQuickInstall =
              !alreadyInstalled && isQuickInstallable(p, scope);
            const isInstalling =
              quickInstallMut.isPending && installingId === p.id;

            if (canQuickInstall) {
              return (
                <div
                  key={p.id}
                  className="flex flex-col gap-2.5 rounded-lg border border-border bg-card p-3.5 sm:flex-row sm:items-center"
                >
                  <div className="grid min-w-0 flex-1 gap-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-sm font-medium">{p.name}</span>
                      <Badge variant="outline" className="text-2xs">
                        {authModeLabel(p.config.auth.mode)}
                      </Badge>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      {p.description}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={quickInstallMut.isPending}
                      onClick={() => onPickPreset(p, kind)}
                    >
                      <SlidersHorizontal className="size-3.5" />
                      Customize
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      disabled={quickInstallMut.isPending}
                      onClick={() => quickInstallMut.mutate(p)}
                    >
                      {isInstalling ? (
                        <Loader2 className="size-3.5 animate-spin" />
                      ) : (
                        <Download className="size-3.5" />
                      )}
                      Install
                    </Button>
                  </div>
                </div>
              );
            }

            return (
              <button
                key={p.id}
                type="button"
                onClick={() => onPickPreset(p, kind)}
                className="flex items-center justify-between gap-3 rounded-lg border border-border bg-card p-3.5 text-left transition-colors hover:bg-hover"
              >
                <div className="grid min-w-0 flex-1 gap-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-sm font-medium">{p.name}</span>
                    {alreadyInstalled && (
                      <Badge variant="soft" tone="success" className="text-2xs">
                        Installed
                      </Badge>
                    )}
                    {p.config.mcp && (
                      <Badge variant="soft" className="text-2xs">
                        {p.config.mcp.transport === 'http'
                          ? 'Remote HTTP'
                          : 'Local stdio'}
                      </Badge>
                    )}
                    <Badge variant="outline" className="text-2xs">
                      {authModeLabel(p.config.auth.mode)}
                    </Badge>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {p.description}
                  </p>
                </div>
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
              </button>
            );
          })}
        </div>

        <DialogFooter className="flex-row items-center justify-between sm:justify-between">
          <span className="text-xs text-muted-foreground">
            {kind === 'mcp'
              ? 'Need something else?'
              : 'Installing a different CLI?'}
          </span>
          <Button variant="outline" size="sm" onClick={() => onBlank(kind)}>
            <Plus className="size-3.5" />
            {kind === 'mcp' ? 'Custom MCP server' : 'Custom CLI'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ToolEditorDialog({
  scope,
  kind: kindProp,
  existing,
  initial,
  onClose,
  onSaved,
}: {
  scope: 'org' | 'personal';
  kind?: ToolKind;
  existing?: { id: string; name: string; hasClientSecret?: boolean };
  initial: CLIToolInput;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const isPersonal = scope === 'personal';
  const kind: ToolKind = kindProp ?? (initial.config.mcp ? 'mcp' : 'cli');
  const isMCP = kind === 'mcp';

  const [jsonMode, setJsonMode] = useState(false);
  const [rawJson, setRawJson] = useState('');
  const [jsonErr, setJsonErr] = useState<string | null>(null);

  const [slug, setSlug] = useState(initial.slug);
  const [slugTouched, setSlugTouched] = useState(!!initial.slug || !!existing);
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
  const hasInitialInstall =
    !!initial.config.install?.script?.trim() ||
    (initial.config.install?.aptPackages?.length ?? 0) > 0;
  const [editingInstall, setEditingInstall] = useState(
    !hasInitialInstall && !isMCP,
  );
  const [installKind, setInstallKind] = useState<'script' | 'apt' | 'none'>(
    (initial.config.install?.aptPackages?.length ?? 0) > 0 &&
      !initial.config.install?.script?.trim()
      ? 'apt'
      : initial.config.install?.script?.trim()
        ? 'script'
        : 'script',
  );

  const [envRows, setEnvRows] = useState<KVRow[]>(
    mapToRows(initial.config.env),
  );
  const [fileRows, setFileRows] = useState<KVRow[]>(
    mapToRows(initial.config.files),
  );

  // MCP server state
  const [mcpTransport, setMcpTransport] = useState<'http' | 'stdio'>(
    initial.config.mcp?.transport === 'stdio' ? 'stdio' : 'http',
  );
  const [mcpUrl, setMcpUrl] = useState(initial.config.mcp?.url ?? '');
  const [mcpHeaderRows, setMcpHeaderRows] = useState<KVRow[]>(
    mapToRows(initial.config.mcp?.headers),
  );
  const [mcpCommand, setMcpCommand] = useState(
    initial.config.mcp?.command ?? '',
  );
  const [mcpArgs, setMcpArgs] = useState(
    (initial.config.mcp?.args ?? []).join('\n'),
  );
  const [mcpEnvRows, setMcpEnvRows] = useState<KVRow[]>(
    mapToRows(initial.config.mcp?.env),
  );

  // Auth state
  const [authMode, setAuthMode] = useState<CLIToolConfig['auth']['mode']>(
    initial.config.auth.mode,
  );
  const [allowOrgFallback, setAllowOrgFallback] = useState(
    !isPersonal && !!initial.config.auth.allowOrgFallback,
  );
  const [inSandbox, setInSandbox] = useState(!!initial.config.auth.inSandbox);
  const [helpText, setHelpText] = useState(initial.config.auth.helpText ?? '');
  const [helpUrl, setHelpUrl] = useState(initial.config.auth.helpUrl ?? '');
  // Settings the form has no fields for (method label, method env, credential
  // file paths, alternative sign-in methods) are kept as-is; edit them as JSON.
  const [authExtras, setAuthExtras] = useState(() =>
    pickAuthExtras(initial.config.auth),
  );
  const alternatives = authExtras.alternatives ?? [];
  const hasTokenMethod =
    authMode === 'token' || alternatives.some((a) => a.mode === 'token');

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

  const inferredMcpHost =
    isMCP && mcpTransport === 'http' ? hostFromUrl(mcpUrl) : '';

  // Primary env var holding {{placeholder}} for CLI or stdio MCP tools.
  const activeEnvRows =
    isMCP && mcpTransport === 'stdio' ? mcpEnvRows : envRows;
  const setActiveEnvRows =
    isMCP && mcpTransport === 'stdio' ? setMcpEnvRows : setEnvRows;
  const placeholderEnvRow = activeEnvRows.find((r) =>
    r.value.includes('{{placeholder}}'),
  );
  const tokenEnvVar = placeholderEnvRow?.key ?? '';

  const setTokenEnvVar = (nextKey: string) => {
    setActiveEnvRows((prev) => {
      const idx = prev.findIndex((r) => r.value.includes('{{placeholder}}'));
      const trimmed = nextKey.trim();
      if (!trimmed) {
        return idx >= 0 ? prev.filter((_, i) => i !== idx) : prev;
      }
      if (idx >= 0) {
        return prev.map((r, i) => (i === idx ? { ...r, key: nextKey } : r));
      }
      return [...prev, { key: nextKey, value: '{{placeholder}}' }];
    });
  };

  const buildPayload = (): CLIToolInput => {
    const auth: CLIToolConfig['auth'] = {
      mode: authMode,
      ...(authMode === authExtras.mode && {
        ...(authExtras.label && { label: authExtras.label }),
        ...(authExtras.env && { env: authExtras.env }),
        ...(authExtras.file && { file: authExtras.file }),
      }),
      ...(authMode !== 'none' &&
        alternatives.length > 0 && {
          alternatives: alternatives.filter((a) => a.mode !== authMode),
        }),
      allowOrgFallback:
        !isPersonal && hasTokenMethod ? allowOrgFallback : false,
      inSandbox:
        authMode === 'cli_login' || authMode === 'file' ? true : inSandbox,
      ...(helpText.trim() && { helpText: helpText.trim() }),
      ...(helpUrl.trim() && { helpUrl: helpUrl.trim() }),
    };

    let parsedHosts = splitList(hosts);
    if (parsedHosts.length === 0 && inferredMcpHost) {
      parsedHosts = [inferredMcpHost];
    }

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

    const pkgs = isPersonal ? [] : splitList(aptPackages);
    const effectiveHeaders = (() => {
      const base = rowsToMap(mcpHeaderRows) ?? {};
      if (
        isMCP &&
        mcpTransport === 'http' &&
        (authMode === 'token' || authMode === 'oauth2') &&
        Object.keys(base).length === 0
      ) {
        const hdr = egressHeader.trim() || 'Authorization';
        base[hdr] =
          hdr.toLowerCase() === 'authorization'
            ? 'Bearer {{placeholder}}'
            : '{{placeholder}}';
      }
      return Object.keys(base).length ? base : undefined;
    })();

    const mcp: CLIToolConfig['mcp'] = isMCP
      ? mcpTransport === 'http'
        ? {
            transport: 'http',
            url: mcpUrl.trim(),
            ...(effectiveHeaders && { headers: effectiveHeaders }),
          }
        : {
            transport: 'stdio',
            command: mcpCommand.trim(),
            ...(splitLines(mcpArgs).length > 0 && {
              args: splitLines(mcpArgs),
            }),
            ...(rowsToMap(mcpEnvRows) && { env: rowsToMap(mcpEnvRows) }),
          }
      : undefined;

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
      ...(mcp && { mcp }),
      auth,
    };

    const payload: CLIToolInput = {
      slug: slug.trim(),
      name: name.trim(),
      description: description.trim(),
      ...(isPersonal ? {} : { allowedRoles: roles }),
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
        const m = parsed.config?.mcp;
        if (m?.transport === 'stdio' || m?.transport === 'http') {
          setMcpTransport(m.transport);
        }
        setMcpUrl(m?.url ?? '');
        setMcpHeaderRows(mapToRows(m?.headers));
        setMcpCommand(m?.command ?? '');
        setMcpArgs((m?.args ?? []).join('\n'));
        setMcpEnvRows(mapToRows(m?.env));
        const a = parsed.config?.auth;
        if (a) {
          setAuthMode(a.mode ?? 'none');
          setAuthExtras(pickAuthExtras(a));
          setAllowOrgFallback(!isPersonal && !!a.allowOrgFallback);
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
      if (isPersonal) {
        if (existing) {
          return unwrap(
            api.PUT('/me/clis/{toolId}/config', {
              params: { path: { toolId: existing.id } },
              body,
            }),
          );
        }
        return unwrap(api.POST('/me/clis', { body }));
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
  const accessValue = roles.includes('user') ? 'everyone' : 'admins';

  const advancedParts: string[] = [];
  if (envRows.length > 0) {
    advancedParts.push(
      `${envRows.length} env var${envRows.length === 1 ? '' : 's'}`,
    );
  }
  if (fileRows.length > 0) {
    advancedParts.push(
      `${fileRows.length} config file${fileRows.length === 1 ? '' : 's'}`,
    );
  }
  if (isMCP && mcpTransport === 'http' && mcpHeaderRows.length > 0) {
    advancedParts.push(
      `${mcpHeaderRows.length} header${mcpHeaderRows.length === 1 ? '' : 's'}`,
    );
  }
  if (instructions.trim()) {
    advancedParts.push('agent instructions');
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <div className="flex items-start justify-between gap-2 pr-6">
            <div className="grid gap-1">
              <div className="flex items-center gap-2">
                <DialogTitle>
                  {existing
                    ? `Edit ${existing.name}`
                    : isMCP
                      ? isPersonal
                        ? 'Add MCP server'
                        : 'Add organization MCP server'
                      : isPersonal
                        ? 'Add CLI tool'
                        : 'Add organization CLI tool'}
                </DialogTitle>
                <Badge variant="soft" className="text-2xs">
                  {isMCP ? 'MCP' : 'CLI'}
                </Badge>
              </div>
              <DialogDescription>
                {isMCP
                  ? isPersonal
                    ? 'Attaches this MCP server to your agent sessions.'
                    : 'Makes this MCP server available across your organization.'
                  : isPersonal
                    ? 'Installs this CLI into your sandboxes (~/.local/bin).'
                    : 'Installs this CLI into the shared layer for everyone.'}
              </DialogDescription>
            </div>
            <Button
              size="sm"
              variant="ghost"
              type="button"
              onClick={toggleJsonMode}
            >
              {jsonMode ? 'Form' : 'JSON'}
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
                rows={18}
                className="font-mono text-xs"
                value={rawJson}
                onChange={(e) => setRawJson(e.target.value)}
              />
              {jsonErr && <p className="text-xs text-destructive">{jsonErr}</p>}
            </div>
          ) : (
            <>
              {/* 1. Basics */}
              <div className="grid gap-3">
                <div className="grid gap-3 sm:grid-cols-2">
                  <label className="grid gap-1 text-xs">
                    <span className="font-medium">Name *</span>
                    <Input
                      required
                      value={name}
                      onChange={(e) => {
                        const next = e.target.value;
                        setName(next);
                        if (!slugTouched) {
                          setSlug(slugify(next));
                        }
                      }}
                      placeholder={isMCP ? 'Linear MCP' : 'GitHub CLI (gh)'}
                    />
                  </label>
                  <label className="grid gap-1 text-xs">
                    <span className="font-medium">
                      {isMCP ? 'Slug *' : 'Command / slug *'}
                    </span>
                    <Input
                      required
                      value={slug}
                      onChange={(e) => {
                        setSlugTouched(true);
                        setSlug(e.target.value);
                      }}
                      placeholder={isMCP ? 'linear' : 'gh'}
                      className="font-mono"
                    />
                  </label>
                </div>

                <div
                  className={`grid gap-3 ${!isPersonal ? 'sm:grid-cols-[1fr_auto]' : ''}`}
                >
                  <label className="grid gap-1 text-xs">
                    <span className="font-medium">Description (optional)</span>
                    <Input
                      value={description}
                      onChange={(e) => setDescription(e.target.value)}
                      placeholder={
                        isMCP
                          ? 'What this MCP server lets agents do.'
                          : 'Short summary shown in Settings → Tools.'
                      }
                    />
                  </label>
                  {!isPersonal && (
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">Who can use it</span>
                      <Select
                        value={accessValue}
                        onChange={(e) =>
                          setRoles(
                            e.target.value === 'admins'
                              ? ['admin']
                              : ['admin', 'user'],
                          )
                        }
                      >
                        <option value="everyone">Everyone</option>
                        <option value="admins">Admins only</option>
                      </Select>
                    </label>
                  )}
                </div>
              </div>

              {/* 2. MCP Connection OR CLI Installation */}
              {isMCP ? (
                <div className="grid gap-3 rounded-lg border border-border bg-card/50 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-xs font-semibold">
                      Server connection
                    </span>
                    <div className="inline-flex rounded-md bg-muted/70 p-0.5 text-xs">
                      <button
                        type="button"
                        onClick={() => setMcpTransport('http')}
                        className={`rounded px-2.5 py-1 font-medium transition-colors ${
                          mcpTransport === 'http'
                            ? 'bg-card text-foreground shadow-sm'
                            : 'text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        Remote (HTTP)
                      </button>
                      <button
                        type="button"
                        onClick={() => setMcpTransport('stdio')}
                        className={`rounded px-2.5 py-1 font-medium transition-colors ${
                          mcpTransport === 'stdio'
                            ? 'bg-card text-foreground shadow-sm'
                            : 'text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        Local (stdio)
                      </button>
                    </div>
                  </div>

                  {mcpTransport === 'http' ? (
                    <label className="grid gap-1 text-xs">
                      <span className="font-medium">Server URL *</span>
                      <Input
                        required
                        className="font-mono text-xs"
                        value={mcpUrl}
                        onChange={(e) => setMcpUrl(e.target.value)}
                        placeholder="https://mcp.linear.app/mcp"
                      />
                    </label>
                  ) : (
                    <div className="grid gap-2.5">
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Command *</span>
                        <Input
                          required
                          className="font-mono text-xs"
                          value={mcpCommand}
                          onChange={(e) => setMcpCommand(e.target.value)}
                          placeholder="npx"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">
                          Arguments (one per line)
                        </span>
                        <Textarea
                          rows={2}
                          className="font-mono text-xs"
                          value={mcpArgs}
                          onChange={(e) => setMcpArgs(e.target.value)}
                          placeholder={
                            '-y\n@modelcontextprotocol/server-everything'
                          }
                        />
                      </label>
                    </div>
                  )}
                </div>
              ) : (
                <div className="grid gap-2.5 rounded-lg border border-border bg-card/50 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-xs font-semibold">Installation</span>
                    {!editingInstall && hasInitialInstall ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setEditingInstall(true)}
                      >
                        Edit install
                      </Button>
                    ) : (
                      !isPersonal && (
                        <div className="inline-flex rounded-md bg-muted/70 p-0.5 text-xs">
                          {(
                            [
                              ['script', 'Script'],
                              ['apt', 'APT'],
                              ['none', 'Preinstalled'],
                            ] as const
                          ).map(([val, label]) => (
                            <button
                              key={val}
                              type="button"
                              onClick={() => {
                                setInstallKind(val);
                                if (val === 'none') {
                                  setAptPackages('');
                                  setInstallScript('');
                                }
                              }}
                              className={`rounded px-2 py-0.5 font-medium transition-colors ${
                                installKind === val
                                  ? 'bg-card text-foreground shadow-sm'
                                  : 'text-muted-foreground hover:text-foreground'
                              }`}
                            >
                              {label}
                            </button>
                          ))}
                        </div>
                      )
                    )}
                  </div>

                  {!editingInstall && hasInitialInstall ? (
                    <p className="text-xs text-muted-foreground">
                      {aptPackages.trim()
                        ? `Installs Debian package${splitList(aptPackages).length === 1 ? '' : 's'}: ${aptPackages.trim()}`
                        : isPersonal
                          ? 'Pre-configured install script (installs into ~/.local/bin).'
                          : 'Pre-configured install script (builds into the shared CLI layer).'}
                    </p>
                  ) : installKind === 'none' && !isPersonal ? (
                    <p className="text-xs text-muted-foreground">
                      Uses a binary already present in the sandbox base image.
                    </p>
                  ) : (
                    <>
                      {!isPersonal && installKind === 'apt' && (
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">APT package(s)</span>
                          <Input
                            value={aptPackages}
                            onChange={(e) => setAptPackages(e.target.value)}
                            placeholder="e.g. glab"
                            className="font-mono"
                          />
                        </label>
                      )}
                      {(isPersonal || installKind === 'script') && (
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">
                            {isPersonal
                              ? 'Install script (bash, installs into ~/.local/bin)'
                              : 'Install script (bash, installs into /usr/local/bin)'}
                          </span>
                          <Textarea
                            rows={3}
                            className="font-mono text-xs"
                            value={installScript}
                            onChange={(e) => setInstallScript(e.target.value)}
                            placeholder={
                              isPersonal
                                ? `curl -fsSL https://.../my-cli.tar.gz | tar -xz -C "$HOME/.local/bin" my-cli`
                                : `curl -fsSL https://.../my-cli.tar.gz | tar -xz -C /usr/local/bin my-cli`
                            }
                          />
                        </label>
                      )}
                    </>
                  )}
                </div>
              )}

              {/* 3. Authentication */}
              <div className="grid gap-3 rounded-lg border border-border bg-card/50 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-semibold">Authentication</span>
                  <Select
                    aria-label="Authentication method"
                    className="w-auto min-w-52"
                    value={authMode}
                    onChange={(e) =>
                      setAuthMode(
                        e.target.value as CLIToolConfig['auth']['mode'],
                      )
                    }
                  >
                    <option value="token">API token / key</option>
                    <option value="oauth2">OAuth2 / OIDC sign-in</option>
                    {!isMCP && (
                      <option value="cli_login">Interactive CLI login</option>
                    )}
                    {!isMCP && authExtras.file && (
                      <option value="file">Credential file</option>
                    )}
                    <option value="none">No authentication</option>
                  </Select>
                </div>

                {authMode === 'none' && (
                  <p className="text-xs text-muted-foreground">
                    Agents can use this {isMCP ? 'MCP server' : 'CLI'} right
                    away without connecting credentials.
                  </p>
                )}

                {authMode === 'token' && (
                  <div className="grid gap-2.5">
                    {isMCP && mcpTransport === 'http' ? (
                      <p className="text-xs text-muted-foreground">
                        Users paste an API token in{' '}
                        <strong>Settings → Tools</strong>. The egress proxy
                        injects{' '}
                        <code className="font-mono">Authorization: Bearer</code>
                        {hosts.trim() || inferredMcpHost ? (
                          <>
                            {' '}
                            on{' '}
                            <code className="font-mono">
                              {hosts.trim() || inferredMcpHost}
                            </code>
                          </>
                        ) : null}{' '}
                        — tokens never enter sandboxes.
                      </p>
                    ) : (
                      <div className="grid gap-2.5 sm:grid-cols-2">
                        {!inSandbox && (
                          <label className="grid gap-1 text-xs">
                            <span className="font-medium">API host(s) *</span>
                            <Input
                              required
                              value={hosts}
                              onChange={(e) => setHosts(e.target.value)}
                              placeholder="api.example.com"
                              className="font-mono"
                            />
                          </label>
                        )}
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">
                            Token env variable
                          </span>
                          <Input
                            value={tokenEnvVar}
                            onChange={(e) => setTokenEnvVar(e.target.value)}
                            placeholder="MY_API_TOKEN"
                            className="font-mono"
                          />
                        </label>
                      </div>
                    )}

                    {!isPersonal && (
                      <label className="flex items-center gap-2 text-xs">
                        <Checkbox
                          checked={allowOrgFallback}
                          onChange={(e) =>
                            setAllowOrgFallback(e.target.checked)
                          }
                        />
                        <span>Allow shared organization fallback token</span>
                      </label>
                    )}
                  </div>
                )}

                {authMode === 'oauth2' && (
                  <div className="grid gap-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded bg-muted/50 px-2.5 py-1.5 text-xs">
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
                        <span className="font-medium">Issuer URL</span>
                        <Input
                          value={oauthIssuer}
                          onChange={(e) => setOauthIssuer(e.target.value)}
                          placeholder="https://auth.example.com"
                        />
                      </label>
                      <label className="grid gap-1 text-xs">
                        <span className="font-medium">Flow</span>
                        <Select
                          value={oauthFlow}
                          onChange={(e) =>
                            setOauthFlow(
                              e.target.value as 'authorization_code' | 'device',
                            )
                          }
                        >
                          <option value="authorization_code">
                            Browser redirect (PKCE)
                          </option>
                          <option value="device">Device flow</option>
                        </Select>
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
                            ? '(keep existing)'
                            : '(optional)'}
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
                      {(!isMCP || mcpTransport === 'stdio') && (
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">API host(s) *</span>
                          <Input
                            required
                            value={hosts}
                            onChange={(e) => setHosts(e.target.value)}
                            placeholder="api.example.com"
                            className="font-mono"
                          />
                        </label>
                      )}
                    </div>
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
                        Credential files to sync (relative to $HOME) *
                      </span>
                      <Textarea
                        required
                        rows={2}
                        className="font-mono text-xs"
                        value={cliLoginPaths}
                        onChange={(e) => setCliLoginPaths(e.target.value)}
                        placeholder=".config/gcx/config.yaml"
                      />
                    </label>
                  </div>
                )}

                {authMode === 'file' && (
                  <p className="text-xs text-muted-foreground">
                    Users paste the credential files{' '}
                    {(authExtras.file?.paths ?? []).map((p, i) => (
                      <span key={p}>
                        {i > 0 && ', '}
                        <code className="font-mono">~/{p}</code>
                      </span>
                    ))}{' '}
                    from their own machine. Edit the paths as JSON.
                  </p>
                )}

                {authMode !== 'none' && alternatives.length > 0 && (
                  <div className="grid gap-2 rounded-md bg-muted/50 px-2.5 py-2 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span>
                        <span className="font-medium">
                          Users can also sign in with:
                        </span>{' '}
                        {alternatives
                          .filter((a) => a.mode !== authMode)
                          .map((a) => a.label || authModeLabel(a.mode))
                          .join(', ')}
                      </span>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() =>
                          setAuthExtras((prev) => ({
                            ...prev,
                            alternatives: undefined,
                          }))
                        }
                      >
                        Remove
                      </Button>
                    </div>
                    {!isPersonal && authMode !== 'token' && hasTokenMethod && (
                      <label className="flex items-center gap-2">
                        <Checkbox
                          checked={allowOrgFallback}
                          onChange={(e) =>
                            setAllowOrgFallback(e.target.checked)
                          }
                        />
                        <span>Allow shared organization fallback token</span>
                      </label>
                    )}
                    <span className="text-muted-foreground">
                      Edit alternative sign-in methods as JSON.
                    </span>
                  </div>
                )}

                {authMode !== 'none' && (
                  <details className="rounded-md border border-border/60 px-2.5 py-2 text-xs">
                    <summary className="cursor-pointer font-medium text-muted-foreground">
                      Advanced auth options
                    </summary>
                    <div className="mt-3 grid gap-3">
                      <div className="grid gap-2 sm:grid-cols-2">
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">
                            Help text for users
                          </span>
                          <Input
                            value={helpText}
                            onChange={(e) => setHelpText(e.target.value)}
                            placeholder="Where to create a token or sign in"
                          />
                        </label>
                        <label className="grid gap-1 text-xs">
                          <span className="font-medium">Help URL</span>
                          <Input
                            value={helpUrl}
                            onChange={(e) => setHelpUrl(e.target.value)}
                            placeholder="https://example.com/settings/tokens"
                          />
                        </label>
                      </div>

                      {authMode === 'token' && (
                        <>
                          <label className="flex items-center gap-2 text-xs">
                            <Checkbox
                              checked={inSandbox}
                              onChange={(e) => setInSandbox(e.target.checked)}
                            />
                            <span>
                              Deliver real token inside sandbox (only for
                              non-HTTP CLIs)
                            </span>
                          </label>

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
                                            ? {
                                                ...x,
                                                secret: e.target.checked,
                                              }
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
                              <span className="font-medium">Verify URL</span>
                              <Input
                                value={verifyUrl}
                                onChange={(e) => setVerifyUrl(e.target.value)}
                                placeholder="https://api.example.com/me"
                              />
                            </label>
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">
                                Label JSON path
                              </span>
                              <Input
                                value={verifyLabelPath}
                                onChange={(e) =>
                                  setVerifyLabelPath(e.target.value)
                                }
                                placeholder="email"
                                className="font-mono"
                              />
                            </label>
                          </div>
                        </>
                      )}

                      {authMode === 'oauth2' && (
                        <div className="grid gap-2">
                          <label className="grid gap-1 text-xs">
                            <span className="font-medium">
                              Userinfo label path
                            </span>
                            <Input
                              value={oauthLabelPath}
                              onChange={(e) =>
                                setOauthLabelPath(e.target.value)
                              }
                              placeholder="email"
                              className="font-mono"
                            />
                          </label>
                          <div className="grid gap-2 sm:grid-cols-2">
                            <Input
                              placeholder="Authorize URL (manual)"
                              value={oauthAuthorizeUrl}
                              onChange={(e) =>
                                setOauthAuthorizeUrl(e.target.value)
                              }
                            />
                            <Input
                              placeholder="Token URL (manual)"
                              value={oauthTokenUrl}
                              onChange={(e) => setOauthTokenUrl(e.target.value)}
                            />
                            <Input
                              placeholder="Device auth URL (manual)"
                              value={oauthDeviceUrl}
                              onChange={(e) =>
                                setOauthDeviceUrl(e.target.value)
                              }
                            />
                            <Input
                              placeholder="Userinfo URL (manual)"
                              value={oauthUserinfoUrl}
                              onChange={(e) =>
                                setOauthUserinfoUrl(e.target.value)
                              }
                            />
                          </div>
                        </div>
                      )}

                      {((authMode === 'token' && !inSandbox) ||
                        authMode === 'oauth2') && (
                        <div className="grid gap-2 border-t border-border/60 pt-2.5">
                          <span className="text-xs font-medium text-muted-foreground">
                            Egress proxy header settings
                          </span>
                          <div className="grid gap-2 sm:grid-cols-2">
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">Allowed hosts</span>
                              <Input
                                value={hosts}
                                onChange={(e) => setHosts(e.target.value)}
                                placeholder={
                                  inferredMcpHost || 'api.example.com'
                                }
                                className="font-mono"
                              />
                            </label>
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">Header name</span>
                              <Input
                                value={egressHeader}
                                onChange={(e) =>
                                  setEgressHeader(e.target.value)
                                }
                                placeholder="Authorization"
                                className="font-mono"
                              />
                            </label>
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">
                                Header template
                              </span>
                              <Input
                                value={egressTemplate}
                                onChange={(e) =>
                                  setEgressTemplate(e.target.value)
                                }
                                placeholder="Bearer {{.Value}}"
                                className="font-mono"
                              />
                            </label>
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">
                                Placeholder prefix
                              </span>
                              <Input
                                value={placeholderPrefix}
                                onChange={(e) =>
                                  setPlaceholderPrefix(e.target.value)
                                }
                                placeholder="glsa_"
                                className="font-mono"
                              />
                            </label>
                          </div>
                          <label className="flex items-center gap-2 text-xs">
                            <Checkbox
                              checked={placeholderOnly}
                              onChange={(e) =>
                                setPlaceholderOnly(e.target.checked)
                              }
                            />
                            <span>
                              Replace placeholder in header only (recommended)
                            </span>
                          </label>
                        </div>
                      )}

                      {authMode === 'cli_login' && (
                        <div className="grid gap-2.5">
                          <div className="grid gap-2 sm:grid-cols-2">
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">
                                Callback handling
                              </span>
                              <Select
                                value={cliLoginCallbackMode}
                                onChange={(e) =>
                                  setCliLoginCallbackMode(
                                    e.target.value as
                                      | 'auto'
                                      | 'stdin'
                                      | 'localhost_replay'
                                      | 'poll',
                                  )
                                }
                              >
                                <option value="auto">
                                  Auto (code or localhost replay)
                                </option>
                                <option value="localhost_replay">
                                  Localhost callback replay
                                </option>
                                <option value="stdin">
                                  Paste code to stdin
                                </option>
                                <option value="poll">
                                  Auto-poll (device code)
                                </option>
                              </Select>
                            </label>
                            <label className="grid gap-1 text-xs">
                              <span className="font-medium">
                                Custom URL regex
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
                          <KeyValueEditor
                            label="Extra env during login"
                            addLabel="Add env"
                            keyPlaceholder="GCX_KEYCHAIN"
                            valuePlaceholder="off"
                            rows={cliLoginEnvRows}
                            onChange={setCliLoginEnvRows}
                          />
                        </div>
                      )}
                    </div>
                  </details>
                )}
              </div>

              {/* 4. Advanced settings (collapsed by default) */}
              <details className="group rounded-lg border border-border px-3.5 py-2.5 text-xs">
                <summary className="flex cursor-pointer list-none items-center justify-between gap-2 font-medium text-muted-foreground [&::-webkit-details-marker]:hidden">
                  <span className="inline-flex items-center gap-1.5">
                    <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                    Advanced settings
                  </span>
                  {advancedParts.length > 0 && (
                    <span className="text-2xs font-normal text-muted-foreground">
                      {advancedParts.join(' · ')}
                    </span>
                  )}
                </summary>

                <div className="mt-3 grid gap-3">
                  {existing && (
                    <label className="flex items-center gap-2 text-xs">
                      <Checkbox
                        checked={enabled}
                        onChange={(e) => setEnabled(e.target.checked)}
                      />
                      <span>Enabled</span>
                    </label>
                  )}

                  <label className="grid gap-1 text-xs">
                    <span className="font-medium">
                      Agent instructions (added to AGENTS.md)
                    </span>
                    <Textarea
                      rows={2}
                      value={instructions}
                      onChange={(e) => setInstructions(e.target.value)}
                      placeholder={
                        isMCP
                          ? 'Optional guidance on when agents should use this MCP server.'
                          : 'Short usage hint for agents.'
                      }
                    />
                  </label>

                  {isMCP && mcpTransport === 'http' && (
                    <KeyValueEditor
                      label="Custom HTTP headers (supports {{placeholder}})"
                      addLabel="Add header"
                      keyPlaceholder="Authorization"
                      valuePlaceholder="Bearer {{placeholder}}"
                      rows={mcpHeaderRows}
                      onChange={setMcpHeaderRows}
                    />
                  )}

                  {isMCP && mcpTransport === 'stdio' && (
                    <KeyValueEditor
                      label="MCP process environment (supports {{placeholder}})"
                      addLabel="Add env"
                      keyPlaceholder="API_TOKEN"
                      valuePlaceholder="{{placeholder}}"
                      rows={mcpEnvRows}
                      onChange={setMcpEnvRows}
                    />
                  )}

                  {!isMCP && (
                    <>
                      <KeyValueEditor
                        label="Environment variables (supports {{placeholder}})"
                        addLabel="Add env"
                        keyPlaceholder="MY_TOKEN"
                        valuePlaceholder="{{placeholder}}"
                        rows={envRows}
                        onChange={setEnvRows}
                      />

                      <div className="grid gap-1.5">
                        <div className="flex items-center justify-between">
                          <span className="text-xs font-medium">
                            Config files (relative to $HOME)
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
                                placeholder=".config/my-cli/config.yaml"
                                value={row.key}
                                onChange={(e) =>
                                  setFileRows((prev) =>
                                    prev.map((x, i) =>
                                      i === idx
                                        ? { ...x, key: e.target.value }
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
                                  setFileRows((prev) =>
                                    prev.filter((_, i) => i !== idx),
                                  )
                                }
                              >
                                <X className="size-3.5" />
                              </Button>
                            </div>
                            <Textarea
                              rows={3}
                              className="font-mono text-xs"
                              placeholder="File contents..."
                              value={row.value}
                              onChange={(e) =>
                                setFileRows((prev) =>
                                  prev.map((x, i) =>
                                    i === idx
                                      ? { ...x, value: e.target.value }
                                      : x,
                                  ),
                                )
                              }
                            />
                          </div>
                        ))}
                      </div>
                    </>
                  )}
                </div>
              </details>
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
              {existing
                ? 'Save changes'
                : isMCP
                  ? 'Add MCP server'
                  : 'Add CLI tool'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function KeyValueEditor({
  label,
  addLabel,
  keyPlaceholder,
  valuePlaceholder,
  rows,
  onChange,
}: {
  label: string;
  addLabel: string;
  keyPlaceholder: string;
  valuePlaceholder: string;
  rows: KVRow[];
  onChange: (next: KVRow[]) => void;
}) {
  return (
    <div className="grid gap-1.5">
      <div className="flex items-center justify-between">
        <span className="text-xs font-medium">{label}</span>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={() => onChange([...rows, { key: '', value: '' }])}
        >
          <Plus className="size-3" /> {addLabel}
        </Button>
      </div>
      {rows.map((row, idx) => (
        <div key={idx} className="flex gap-2">
          <Input
            className="font-mono text-xs"
            placeholder={keyPlaceholder}
            value={row.key}
            onChange={(e) =>
              onChange(
                rows.map((x, i) =>
                  i === idx ? { ...x, key: e.target.value } : x,
                ),
              )
            }
          />
          <Input
            className="font-mono text-xs"
            placeholder={valuePlaceholder}
            value={row.value}
            onChange={(e) =>
              onChange(
                rows.map((x, i) =>
                  i === idx ? { ...x, value: e.target.value } : x,
                ),
              )
            }
          />
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => onChange(rows.filter((_, i) => i !== idx))}
          >
            <X className="size-3.5" />
          </Button>
        </div>
      ))}
    </div>
  );
}
