import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  AlertTriangle,
  Building2,
  CheckCircle2,
  ExternalLink,
  Loader2,
  Pencil,
  Plug,
  ShieldCheck,
  Terminal,
  Trash2,
  Unplug,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  cliToolsQuery,
  meQuery,
  myCLIsQuery,
  type CLILoginFlow,
  type CLIOAuthStart,
  type CLIPreset,
  type CLIToolInput,
  type UserCLIStatus,
} from '@/api/queries';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { ErrorText, Loading } from '@/components/Spinner';
import {
  defaultCLIInput,
  defaultMCPInput,
  presetToToolInput,
  type ToolKind,
} from '@/components/tools/toolInput';
import { PresetPickerDialog } from '@/components/tools/PresetPickerDialog';
import { ToolEditorDialog } from '@/components/tools/ToolEditorDialog';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';

/** User-level CLI & MCP tools: connect org tools or create personal tools for all your agents. */
export function CLIsPage({
  connectedId,
  oauthError,
}: {
  connectedId?: string;
  oauthError?: string;
}) {
  const me = useQuery(meQuery);
  const clis = useQuery(myCLIsQuery);
  const qc = useQueryClient();
  const isAdmin = !!me.data?.admin;

  const [pickerKind, setPickerKind] = useState<ToolKind | null>(null);
  const [editing, setEditing] = useState<{
    kind: ToolKind;
    existing?: { id: string; name: string; hasClientSecret?: boolean };
    initial: CLIToolInput;
  } | null>(null);

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: myCLIsQuery.queryKey });
    if (isAdmin) {
      await qc.invalidateQueries({ queryKey: cliToolsQuery.queryKey });
    }
  };

  const allTools = clis.data ?? [];
  const personalTools = allTools.filter((c) => c.scope === 'personal');
  const orgTools = allTools.filter((c) => c.scope !== 'personal');

  const connectedTool = connectedId
    ? allTools.find((c) => c.id === connectedId)
    : undefined;

  const openFromPreset = (p: CLIPreset, kind: ToolKind) => {
    setPickerKind(null);
    setEditing({
      kind,
      initial: presetToToolInput(p, 'personal'),
    });
  };

  const openEditPersonal = (cli: UserCLIStatus) => {
    if (!cli.config) return;
    setEditing({
      kind: cli.hasMcp ? 'mcp' : 'cli',
      existing: {
        id: cli.id,
        name: cli.name,
        hasClientSecret: cli.hasClientSecret,
      },
      initial: {
        slug: cli.slug,
        name: cli.name,
        description: cli.description,
        enabled: cli.enabled,
        config: structuredClone(cli.config),
      },
    });
  };

  return (
    <>
      <SettingsHeader
        title="Tools"
        description="Connect CLIs and MCP servers once on your account, or add personal tools for your agents. You can also ask any agent to configure one with agenthold tools."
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
          {isAdmin && (
            <Button asChild size="sm" variant="ghost">
              <Link to="/settings/cli-tools">Manage org tools</Link>
            </Button>
          )}
        </div>
      </SettingsHeader>

      <div className="grid gap-5">
        {connectedId && (
          <div className="flex items-center gap-2 rounded-lg border border-success/30 bg-success/10 px-3.5 py-2.5 text-sm text-foreground">
            <CheckCircle2 className="size-4 shrink-0 text-success" />
            <span>
              Connected {connectedTool ? connectedTool.name : 'tool'} to your
              account. Your agents can use it right away.
            </span>
          </div>
        )}
        {oauthError && (
          <div className="flex items-center gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3.5 py-2.5 text-sm text-foreground">
            <AlertTriangle className="size-4 shrink-0 text-destructive" />
            <span>{oauthError}</span>
          </div>
        )}

        {clis.isPending && <Loading />}
        <ErrorText error={clis.error} />

        {!clis.isPending && !clis.error && allTools.length === 0 && (
          <div className="grid gap-3 rounded-lg border border-border bg-card p-6 text-center">
            <Terminal className="mx-auto size-6 text-muted-foreground" />
            <div className="grid gap-1">
              <p className="text-sm font-medium">No tools configured yet</p>
              <p className="mx-auto max-w-md text-sm text-muted-foreground">
                Add a personal CLI or MCP server for your agents — or ask an
                agent to set one up with{' '}
                <code className="font-mono">agenthold tools</code>. Admins can
                promote personal tools to the whole organization.
              </p>
            </div>
            <div className="flex flex-wrap justify-center gap-2 pt-1">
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
              {isAdmin && (
                <Button asChild size="sm" variant="ghost">
                  <Link to="/settings/cli-tools">Configure org tools</Link>
                </Button>
              )}
            </div>
          </div>
        )}

        {personalTools.length > 0 && (
          <div className="grid gap-3">
            {orgTools.length > 0 && (
              <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                My personal tools
              </h2>
            )}
            {personalTools.map((cli) => (
              <CLICard
                key={cli.id}
                cli={cli}
                onEdit={() => openEditPersonal(cli)}
                onChanged={refresh}
              />
            ))}
          </div>
        )}

        {orgTools.length > 0 && (
          <div className="grid gap-3">
            {personalTools.length > 0 && (
              <h2 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                Organization tools
              </h2>
            )}
            {orgTools.map((cli) => (
              <CLICard key={cli.id} cli={cli} onChanged={refresh} />
            ))}
          </div>
        )}
      </div>

      <PresetPickerDialog
        open={pickerKind !== null}
        onOpenChange={(o) => !o && setPickerKind(null)}
        scope="personal"
        initialKind={pickerKind ?? 'cli'}
        existingSlugs={personalTools.map((c) => c.slug)}
        onPickPreset={openFromPreset}
        onQuickInstalled={refresh}
        onBlank={(kind) => {
          setPickerKind(null);
          setEditing({
            kind,
            initial: kind === 'mcp' ? defaultMCPInput() : defaultCLIInput(),
          });
        }}
      />

      {editing && (
        <ToolEditorDialog
          scope="personal"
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
    </>
  );
}

function CLICard({
  cli,
  onEdit,
  onChanged,
}: {
  cli: UserCLIStatus;
  onEdit?: () => void;
  onChanged: () => Promise<void>;
}) {
  const [expanded, setExpanded] = useState(false);
  const isPersonal = cli.scope === 'personal';

  const disconnect = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/me/clis/{toolId}', {
          params: { path: { toolId: cli.id } },
        }),
      ),
    onSuccess: onChanged,
  });

  const toggleEnabled = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT('/me/clis/{toolId}/enabled', {
          params: { path: { toolId: cli.id } },
          body: { enabled: !cli.enabled },
        }),
      ),
    onSuccess: onChanged,
  });

  const deletePersonal = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/me/clis/{toolId}/config', {
          params: { path: { toolId: cli.id } },
        }),
      ),
    onSuccess: onChanged,
  });

  const methods = cli.methods?.length
    ? cli.methods
    : cli.authMode === 'none'
      ? []
      : [methodOf(cli)];
  const [methodMode, setMethodMode] = useState<string | undefined>(undefined);
  const selected =
    methods.find((m) => m.mode === methodMode) ??
    methods.find((m) => m.mode === cli.connectedMode) ??
    methods[0];
  const methodCli = selected ? withMethod(cli, selected) : cli;
  const firstMode = methods[0]?.mode ?? cli.authMode;

  const statusBadge = (() => {
    if (!cli.enabled) {
      return <Badge variant="outline">disabled</Badge>;
    }
    if (cli.authMode === 'none') {
      return (
        <Badge
          variant="soft"
          tone="success"
          className="border border-success/25"
        >
          ready
        </Badge>
      );
    }
    if (cli.refreshError) {
      return (
        <Badge
          variant="soft"
          tone="warning"
          className="border border-warning/25"
        >
          reconnect needed
        </Badge>
      );
    }
    if (cli.source === 'user') {
      return (
        <Badge
          variant="soft"
          tone="success"
          className="border border-success/25"
        >
          connected
        </Badge>
      );
    }
    if (cli.source === 'org_fallback') {
      return (
        <Badge variant="soft" className="gap-1">
          <Building2 className="size-3" />
          org default
        </Badge>
      );
    }
    return <Badge variant="outline">not connected</Badge>;
  })();

  return (
    <section
      aria-label={cli.name}
      className={`grid gap-3 rounded-lg border border-border bg-card p-4 ${!cli.enabled ? 'opacity-75' : ''}`}
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-semibold">{cli.name}</h3>
        <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
          {cli.slug}
        </code>
        {isPersonal && (
          <Badge variant="outline" className="text-2xs">
            personal
          </Badge>
        )}
        {cli.hasMcp && (
          <Badge variant="soft" className="gap-1 text-2xs">
            <Plug className="size-3" />
            MCP{cli.mcpTransport ? ` · ${cli.mcpTransport}` : ''}
          </Badge>
        )}
        {statusBadge}
        {cli.authMode !== 'none' &&
          (cli.inSandbox ? (
            <Badge
              variant="outline"
              className="gap-1 text-2xs text-muted-foreground"
              title="Credentials for this tool are synced into your sandboxes."
            >
              stored in sandbox
            </Badge>
          ) : (
            <Badge
              variant="outline"
              className="gap-1 text-2xs text-muted-foreground"
              title="Real credentials stay in the egress proxy and never enter sandboxes."
            >
              <ShieldCheck className="size-3" />
              proxy-protected
            </Badge>
          ))}

        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          {cli.authMode !== 'none' &&
            (methods.length === 1 &&
            cli.authMode === 'oauth2' &&
            cli.oauthFlow !== 'device' &&
            !expanded ? (
              <OAuthBrowserButton cli={cli} />
            ) : (
              <Button
                size="sm"
                variant="outline"
                onClick={() => setExpanded((v) => !v)}
              >
                {expanded
                  ? 'Close'
                  : cli.source === 'user'
                    ? 'Reconnect'
                    : cli.source === 'org_fallback'
                      ? 'Use my own'
                      : firstMode === 'cli_login' || firstMode === 'oauth2'
                        ? 'Sign in'
                        : 'Connect'}
              </Button>
            ))}
          {cli.authMode !== 'none' && cli.source === 'user' && (
            <Button
              size="sm"
              variant="ghost"
              disabled={disconnect.isPending}
              onClick={() => {
                if (
                  confirm(
                    `Disconnect ${cli.name}? Your agents will stop using your personal credentials.`,
                  )
                ) {
                  disconnect.mutate();
                }
              }}
            >
              <Unplug className="size-3.5" />
              Disconnect
            </Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            disabled={toggleEnabled.isPending}
            onClick={() => toggleEnabled.mutate()}
          >
            {cli.enabled ? 'Disable' : 'Enable'}
          </Button>
          {isPersonal && onEdit && (
            <Button
              size="sm"
              variant="ghost"
              aria-label={`Edit ${cli.name}`}
              onClick={onEdit}
            >
              <Pencil className="size-3.5 text-muted-foreground" />
            </Button>
          )}
          {isPersonal && (
            <Button
              size="sm"
              variant="ghost"
              aria-label={`Delete ${cli.name}`}
              disabled={deletePersonal.isPending}
              onClick={() => {
                if (
                  confirm(
                    `Delete personal tool "${cli.name}"? Its configuration and saved credential will be removed.`,
                  )
                ) {
                  deletePersonal.mutate();
                }
              }}
            >
              <Trash2 className="size-3.5 text-muted-foreground" />
            </Button>
          )}
        </div>
      </div>

      {cli.description && (
        <p className="text-sm text-muted-foreground">{cli.description}</p>
      )}

      {cli.source === 'user' && (
        <p className="text-xs text-muted-foreground">
          {cli.hasOrgFallback && 'Overrides the organization default · '}
          {cli.label || 'Connected'}
          {cli.expiresAt &&
            ` · refreshes automatically (expires ${new Date(cli.expiresAt).toLocaleString()})`}
        </p>
      )}
      {cli.source === 'org_fallback' && (
        <p className="text-xs text-muted-foreground">
          Using organization shared credential
          {cli.orgFallbackLabel ? ` (${cli.orgFallbackLabel})` : ''}. Connect
          your own account to override it.
        </p>
      )}
      {cli.refreshError && (
        <p className="text-xs text-warning">
          Token refresh failed: {cli.refreshError}
        </p>
      )}
      <ErrorText
        error={disconnect.error ?? toggleEnabled.error ?? deletePersonal.error}
      />

      {expanded && cli.authMode !== 'none' && (
        <div className="grid gap-2">
          {methods.length > 1 && (
            <div
              role="radiogroup"
              aria-label="Sign-in method"
              className="flex w-fit flex-wrap gap-1 rounded-lg bg-muted p-1"
            >
              {methods.map((m) => (
                <button
                  key={m.mode}
                  type="button"
                  role="radio"
                  aria-checked={m.mode === methodCli.authMode}
                  onClick={() => setMethodMode(m.mode)}
                  className={`pressable rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                    m.mode === methodCli.authMode
                      ? 'bg-background text-foreground shadow-sm'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {m.label}
                  {m.mode === methods[0].mode && (
                    <span className="ml-1 font-normal text-muted-foreground">
                      · default
                    </span>
                  )}
                </button>
              ))}
            </div>
          )}
          <MethodPanel
            key={methodCli.authMode}
            cli={methodCli}
            onDone={async () => {
              await onChanged();
              setExpanded(false);
            }}
          />
        </div>
      )}
    </section>
  );
}

type AuthMethod = NonNullable<UserCLIStatus['methods']>[number];

/** The sign-in method described by a status' top-level (default) fields. */
function methodOf(cli: UserCLIStatus): AuthMethod {
  return {
    mode: cli.authMode as AuthMethod['mode'],
    label: cli.authMode,
    helpText: cli.helpText,
    helpUrl: cli.helpUrl,
    fields: cli.fields,
    oauthFlow: cli.oauthFlow,
    callbackMode: cli.callbackMode,
  };
}

/** cli narrowed to one sign-in method, so the connect panels read that method's settings. */
function withMethod(
  cli: UserCLIStatus,
  m: AuthMethod,
): UserCLIStatus & {
  filePaths?: string[];
} {
  return {
    ...cli,
    authMode: m.mode,
    helpText: m.helpText,
    helpUrl: m.helpUrl,
    fields: m.fields,
    oauthFlow: m.oauthFlow,
    callbackMode: m.callbackMode,
    filePaths: m.filePaths,
  };
}

function MethodPanel({
  cli,
  onDone,
}: {
  cli: UserCLIStatus & { filePaths?: string[] };
  onDone: () => Promise<void>;
}) {
  switch (cli.authMode) {
    case 'token':
      return <TokenConnectForm cli={cli} onDone={onDone} />;
    case 'oauth2':
      return cli.oauthFlow === 'device' ? (
        <OAuthDeviceFlowPanel cli={cli} onDone={onDone} />
      ) : (
        <div className="grid gap-3 rounded-md border border-border/70 bg-muted/30 p-3">
          {cli.helpText && (
            <p className="text-xs text-muted-foreground">{cli.helpText}</p>
          )}
          <OAuthBrowserButton cli={cli} />
        </div>
      );
    case 'cli_login':
      return <InteractiveCLILoginPanel cli={cli} onDone={onDone} />;
    case 'file':
      return (
        <FileConnectForm
          cli={cli}
          paths={cli.filePaths ?? []}
          onDone={onDone}
        />
      );
    default:
      return null;
  }
}

function FileConnectForm({
  cli,
  paths,
  onDone,
}: {
  cli: UserCLIStatus;
  paths: string[];
  onDone: () => Promise<void>;
}) {
  const [values, setValues] = useState<Record<string, string>>({});

  const connect = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT('/me/clis/{toolId}/files', {
          params: { path: { toolId: cli.id } },
          body: { files: values },
        }),
      ),
    onSuccess: () => onDone(),
  });

  return (
    <form
      className="grid gap-3 rounded-md border border-border/70 bg-muted/30 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        connect.mutate();
      }}
    >
      {cli.helpText && (
        <p className="text-xs text-muted-foreground">{cli.helpText}</p>
      )}
      <div className="grid gap-2.5">
        {paths.map((p) => (
          <label key={p} className="grid gap-1 text-xs">
            <code className="font-mono font-medium text-foreground">~/{p}</code>
            <Textarea
              spellCheck={false}
              autoComplete="off"
              rows={6}
              placeholder={`Paste the contents of ~/${p}`}
              value={values[p] ?? ''}
              onChange={(e) =>
                setValues((prev) => ({ ...prev, [p]: e.target.value }))
              }
              className="font-mono text-xs md:text-xs"
            />
          </label>
        ))}
      </div>
      <p className="text-xs text-muted-foreground">
        Saved encrypted and written into your sandboxes as-is.
      </p>
      <ErrorText error={connect.error} />
      <div className="flex justify-end gap-2">
        <Button
          size="sm"
          type="submit"
          disabled={
            connect.isPending || !Object.values(values).some((v) => v.trim())
          }
        >
          {connect.isPending && <Loader2 className="size-3.5 animate-spin" />}
          Save &amp; connect
        </Button>
      </div>
    </form>
  );
}

function OAuthBrowserButton({ cli }: { cli: UserCLIStatus }) {
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/me/clis/{toolId}/oauth/start', {
          params: { path: { toolId: cli.id } },
        }),
      ),
    onSuccess: (res) => {
      if (res.authorizationUrl) {
        window.location.assign(res.authorizationUrl);
      }
    },
  });

  return (
    <div className="flex items-center gap-2">
      <Button
        size="sm"
        variant="outline"
        disabled={start.isPending}
        onClick={() => start.mutate()}
      >
        {start.isPending && <Loader2 className="size-3.5 animate-spin" />}
        {cli.source === 'user' ? 'Reconnect' : 'Connect'}
      </Button>
      <ErrorText error={start.error} />
    </div>
  );
}

function TokenConnectForm({
  cli,
  onDone,
}: {
  cli: UserCLIStatus;
  onDone: () => Promise<void>;
}) {
  const fields = cli.fields?.length
    ? cli.fields
    : [{ name: 'token', label: 'API Token', secret: true, required: true }];
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(fields.map((f) => [f.name, f.default ?? ''])),
  );

  const connect = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT('/me/clis/{toolId}/token', {
          params: { path: { toolId: cli.id } },
          body: { fields: values },
        }),
      ),
    onSuccess: () => onDone(),
  });

  return (
    <form
      className="grid gap-3 rounded-md border border-border/70 bg-muted/30 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        connect.mutate();
      }}
    >
      {cli.helpText && (
        <p className="text-xs text-muted-foreground">{cli.helpText}</p>
      )}
      {cli.helpUrl && (
        <a
          href={cli.helpUrl}
          target="_blank"
          rel="noreferrer"
          className="inline-flex w-fit items-center gap-1 text-xs font-medium text-foreground underline underline-offset-4"
        >
          Open token settings
          <ExternalLink className="size-3" />
        </a>
      )}
      <div className="grid gap-2.5">
        {fields.map((f) => (
          <label key={f.name} className="grid gap-1 text-xs">
            <span className="font-medium text-foreground">
              {f.label}
              {f.required && ' *'}
            </span>
            <Input
              type={f.secret ? 'password' : 'text'}
              autoComplete="off"
              placeholder={f.placeholder ?? ''}
              required={!!f.required}
              value={values[f.name] ?? ''}
              onChange={(e) =>
                setValues((prev) => ({ ...prev, [f.name]: e.target.value }))
              }
            />
          </label>
        ))}
      </div>
      <ErrorText error={connect.error} />
      <div className="flex justify-end gap-2">
        <Button size="sm" type="submit" disabled={connect.isPending}>
          {connect.isPending && <Loader2 className="size-3.5 animate-spin" />}
          Save &amp; connect
        </Button>
      </div>
    </form>
  );
}

function OAuthDeviceFlowPanel({
  cli,
  onDone,
}: {
  cli: UserCLIStatus;
  onDone: () => Promise<void>;
}) {
  const [flow, setFlow] = useState<CLIOAuthStart | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/me/clis/{toolId}/oauth/start', {
          params: { path: { toolId: cli.id } },
        }),
      ),
    onSuccess: (res) => {
      setFlow(res);
      setStatusMsg('Waiting for authorization in your browser…');
    },
  });

  useEffect(() => {
    if (!flow?.flowId) return;
    let active = true;
    const ms = Math.max(2, flow.interval ?? 5) * 1000;
    const timer = window.setInterval(async () => {
      try {
        const res = await unwrap(
          api.POST('/me/clis/{toolId}/oauth/poll', {
            params: { path: { toolId: cli.id } },
            body: { flowId: flow.flowId! },
          }),
        );
        if (!active) return;
        if (res.status === 'connected') {
          window.clearInterval(timer);
          await onDone();
        } else if (res.status === 'expired' || res.status === 'denied') {
          window.clearInterval(timer);
          setStatusMsg(res.message ?? `Sign-in ${res.status}.`);
          setFlow(null);
        }
      } catch (err) {
        if (!active) return;
        setStatusMsg(err instanceof Error ? err.message : 'Poll failed');
      }
    }, ms);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [cli.id, flow?.flowId, flow?.interval, onDone]);

  return (
    <div className="grid gap-3 rounded-md border border-border/70 bg-muted/30 p-3">
      {cli.helpText && (
        <p className="text-xs text-muted-foreground">{cli.helpText}</p>
      )}
      {!flow ? (
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            disabled={start.isPending}
            onClick={() => start.mutate()}
          >
            {start.isPending && <Loader2 className="size-3.5 animate-spin" />}
            Start device sign-in
          </Button>
          {statusMsg && (
            <span className="text-xs text-muted-foreground">{statusMsg}</span>
          )}
        </div>
      ) : (
        <div className="grid gap-2">
          <div className="flex flex-wrap items-center gap-3">
            <span className="rounded border border-border bg-card px-2.5 py-1 font-mono text-base font-semibold tracking-wider">
              {flow.userCode}
            </span>
            <Button asChild size="sm" variant="outline">
              <a
                href={flow.verificationUriComplete || flow.verificationUri}
                target="_blank"
                rel="noreferrer"
              >
                Open verification page
                <ExternalLink className="size-3.5" />
              </a>
            </Button>
          </div>
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Loader2 className="size-3 animate-spin" />
            {statusMsg}
          </p>
        </div>
      )}
      <ErrorText error={start.error} />
    </div>
  );
}

// CLILoginOutput is what the login command printed: its prompts while waiting,
// and why it failed afterwards.
function CLILoginOutput({ output }: { output: string }) {
  return (
    <pre className="max-h-40 overflow-auto rounded-md border border-border bg-background p-2.5 font-mono text-2xs whitespace-pre-wrap text-muted-foreground">
      {output}
    </pre>
  );
}

function InteractiveCLILoginPanel({
  cli,
  onDone,
}: {
  cli: UserCLIStatus;
  onDone: () => Promise<void>;
}) {
  const [flow, setFlow] = useState<CLILoginFlow | null>(null);
  const [input, setInput] = useState('');
  const replyForm = useRef<HTMLFormElement>(null);

  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/me/clis/{toolId}/cli-login/start', {
          params: { path: { toolId: cli.id } },
          body: {},
        }),
      ),
    onSuccess: async (res) => {
      setFlow(res);
      if (res.status === 'completed') {
        await onDone();
      }
    },
  });

  const submit = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/me/clis/{toolId}/cli-login/submit', {
          params: { path: { toolId: cli.id } },
          body: { flowId: flow!.flowId, input },
        }),
      ),
    onSuccess: async (res) => {
      setFlow(res);
      setInput('');
      if (res.status === 'completed') {
        await onDone();
      }
    },
  });

  const cancel = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/me/clis/{toolId}/cli-login/cancel', {
          params: { path: { toolId: cli.id } },
          body: { flowId: flow!.flowId },
        }),
      ),
    onSuccess: () => {
      setFlow(null);
      setInput('');
    },
  });

  const flowId = flow?.flowId;
  const flowStatus = flow?.status;

  useEffect(() => {
    if (flowId && flowStatus === 'waiting') {
      replyForm.current?.scrollIntoView?.({ block: 'nearest' });
    }
  }, [flowId, flowStatus]);

  useEffect(() => {
    if (!flowId || flowStatus !== 'waiting') return;
    let active = true;
    const timer = window.setInterval(async () => {
      try {
        const res = await unwrap(
          api.GET('/me/clis/{toolId}/cli-login/{flowId}', {
            params: { path: { toolId: cli.id, flowId } },
          }),
        );
        if (!active) return;
        setFlow(res);
        if (res.status === 'completed') {
          window.clearInterval(timer);
          await onDone();
        } else if (res.status === 'failed') {
          window.clearInterval(timer);
        }
      } catch {
        // Ignore transient poll errors while waiting.
      }
    }, 2000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [cli.id, flowId, flowStatus, onDone]);

  return (
    <div className="grid gap-3 rounded-md border border-border/70 bg-muted/30 p-3">
      {cli.helpText && (
        <p className="text-xs text-muted-foreground">{cli.helpText}</p>
      )}
      <p className="text-xs text-muted-foreground">
        Runs the CLI&apos;s login command inside a temporary home directory on
        one of your sandboxes, saves the resulting credential files encrypted,
        and syncs them to all of your agents.
      </p>

      {!flow || flow.status === 'failed' ? (
        <div className="grid gap-2">
          {flow?.message && (
            <p className="text-xs text-destructive">{flow.message}</p>
          )}
          {flow?.output && <CLILoginOutput output={flow.output} />}
          <div>
            <Button
              size="sm"
              disabled={start.isPending}
              onClick={() => start.mutate()}
            >
              {start.isPending && <Loader2 className="size-3.5 animate-spin" />}
              Start sign-in
            </Button>
          </div>
        </div>
      ) : (
        <div className="grid gap-3">
          {flow.authorizationUrl && (
            <div className="flex flex-wrap items-center gap-2">
              <Button asChild size="sm">
                <a
                  href={flow.authorizationUrl}
                  target="_blank"
                  rel="noreferrer"
                >
                  Open sign-in link
                  <ExternalLink className="size-3.5" />
                </a>
              </Button>
              <span className="text-xs text-muted-foreground">
                Complete sign-in in your browser.
              </span>
            </div>
          )}

          {flow.output && <CLILoginOutput output={flow.output} />}

          {(flow.callbackMode ?? cli.callbackMode) !== 'poll' && (
            <form
              ref={replyForm}
              className="grid gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                submit.mutate();
              }}
            >
              <div className="grid gap-1 text-xs">
                <label
                  htmlFor={`cli-login-input-${cli.id}`}
                  className="font-medium text-foreground"
                >
                  {flow.authorizationUrl
                    ? 'Prompt response, authorization code, or callback URL'
                    : 'Respond to the sign-in prompt'}
                </label>
                <span className="text-muted-foreground">
                  {flow.authorizationUrl ? (
                    <>
                      Answer any prompt shown above. If the browser redirects to
                      a localhost page that fails to load, paste its full URL
                      here.
                    </>
                  ) : (
                    'Type your answer below and select Send.'
                  )}
                </span>
                <div className="flex gap-2">
                  <Input
                    id={`cli-login-input-${cli.id}`}
                    value={input}
                    onChange={(e) => setInput(e.target.value)}
                    placeholder={
                      flow.authorizationUrl
                        ? 'Paste code or http://localhost:.../callback?...'
                        : 'Type your response'
                    }
                    autoComplete="off"
                  />
                  <Button
                    size="sm"
                    type="submit"
                    disabled={submit.isPending || !input.trim()}
                  >
                    {submit.isPending && (
                      <Loader2 className="size-3.5 animate-spin" />
                    )}
                    Send
                  </Button>
                </div>
              </div>
            </form>
          )}

          <div className="flex items-center justify-between text-xs text-muted-foreground">
            <span className="flex items-center gap-1.5">
              <Loader2 className="size-3 animate-spin" />
              Waiting for sign-in to complete…
            </span>
            <Button
              size="sm"
              variant="ghost"
              disabled={cancel.isPending}
              onClick={() => cancel.mutate()}
            >
              Cancel
            </Button>
          </div>
        </div>
      )}

      <ErrorText error={start.error ?? submit.error ?? cancel.error} />
    </div>
  );
}
