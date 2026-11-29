import { useInstallHarness } from '@/components/agent/HarnessMeta';
import { lazy, Suspense, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  CheckCircle2,
  Copy,
  ExternalLink,
  Loader2,
  TriangleAlert,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentsQuery,
  harnessesQuery,
  modelsQuery,
  type Agent,
  type HarnessAuthFlow,
} from '@/api/queries';
import { ModelPicker } from '@/components/ModelPicker';
import { ErrorText, Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { choiceLabel, toChoice, type Choice } from '@/lib/models';

const TerminalTab = lazy(() =>
  import('@/components/TerminalTab').then((m) => ({ default: m.TerminalTab })),
);

export function HarnessPanel({
  agent,
  isOwner,
  onSaved,
}: {
  agent: Agent;
  isOwner: boolean;
  onSaved: (a: Agent) => void;
}) {
  return (
    <section className="grid gap-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold">Harnesses</h2>
        {agent.credentialsInSandbox && (
          <span className="inline-flex items-center gap-1 rounded-md border border-warning/25 bg-warning-soft px-2 py-0.5 text-xs text-warning">
            <TriangleAlert className="size-3" aria-hidden />
            credentials inside sandbox
          </span>
        )}
      </div>
      {isOwner ? (
        <>
          <InstalledHarnesses agent={agent} />
          <HarnessForm key={agent.updatedAt} agent={agent} onSaved={onSaved} />
        </>
      ) : (
        <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-sm">
          <dt className="text-muted-foreground">Default harness</dt>
          <dd>{agent.harness}</dd>
          <dt className="text-muted-foreground">Installed</dt>
          <dd>{agent.harnesses.join(', ')}</dd>
          <dt className="text-muted-foreground">Model</dt>
          <dd>
            <ModelSummary agent={agent} />
          </dd>
        </dl>
      )}
      <AccountLogin agent={agent} isOwner={isOwner} onSaved={onSaved} />
      {isOwner && agent.harness === 'antigravity' && (
        <AntigravitySignIn agent={agent} />
      )}
      {isOwner && (
        <details className="border-t pt-3">
          <summary className="cursor-pointer text-sm text-muted-foreground">
            Sign in inside this sandbox instead
          </summary>
          <SignIn agent={agent} />
        </details>
      )}
    </section>
  );
}

/** Which login the harness uses: the account login of agent.login.user. */
function AccountLogin({
  agent,
  isOwner,
  onSaved,
}: {
  agent: Agent;
  isOwner: boolean;
  onSaved: (a: Agent) => void;
}) {
  const harnesses = useQuery(harnessesQuery);
  const name =
    harnesses.data?.find((h) => h.id === agent.harness)?.name ?? agent.harness;
  const l = agent.login;
  const change = useMutation({
    mutationFn: (use: boolean) =>
      unwrap(
        use
          ? api.PUT('/agents/{agentId}/login', {
              params: { path: { agentId: agent.id } },
            })
          : api.DELETE('/agents/{agentId}/login', {
              params: { path: { agentId: agent.id } },
            }),
      ),
    onSuccess: onSaved,
  });
  if (l.source === 'unsupported') return null;
  const whose = l.mine ? 'your' : `${l.user?.name ?? 'someone'}'s`;
  const settings = (
    <Link to="/settings/providers" className="underline">
      Provider logins
    </Link>
  );
  let text: ReactNode;
  if (l.source === 'secret') {
    text = `Signs in with an API key secret attached to this agent.`;
  } else if (l.source === 'account' && l.connected) {
    text = (
      <>
        Signs in with {whose} {name} login
        {l.status === 'error' && (
          <span className="text-warning">
            {' '}
            (it needs to be connected again{l.mine && <>: {settings}</>})
          </span>
        )}
        .
      </>
    );
  } else if (l.source === 'account') {
    text = l.mine ? (
      <>
        Your {name} login is not connected. Connect it under {settings}.
      </>
    ) : (
      `${whose} account has no ${name} login.`
    );
  } else {
    text = `Uses the login inside its sandbox${l.reason ? ` (${l.reason})` : ''}.`;
  }
  const canStop = l.user && (isOwner || l.mine);
  return (
    <div className="grid gap-2 border-t pt-3">
      <h3 className="text-sm font-medium">Login</h3>
      <p className="text-sm" data-testid="agent-login">
        {text}
      </p>
      <div className="flex flex-wrap gap-2">
        {isOwner && !l.mine && (
          <Button
            size="sm"
            variant="outline"
            disabled={change.isPending}
            onClick={() => change.mutate(true)}
          >
            Use my logins
          </Button>
        )}
        {canStop && (
          <Button
            size="sm"
            variant="ghost"
            disabled={change.isPending}
            onClick={() => change.mutate(false)}
          >
            {l.mine ? 'Stop using my logins' : 'Stop using these logins'}
          </Button>
        )}
      </div>
      <ErrorText error={change.error} />
    </div>
  );
}

function HarnessForm({
  agent,
  onSaved,
}: {
  agent: Agent;
  onSaved: (a: Agent) => void;
}) {
  const qc = useQueryClient();
  const harnesses = useQuery(harnessesQuery);
  const [harness, setHarness] = useState(agent.harness);
  const [model, setModel] = useState<Choice>(() =>
    toChoice({ model: agent.model, options: agent.modelOptions }),
  );
  const all = harnesses.data ?? [];
  // Only installed harnesses can be the default; the rest are installed below.
  const options = all.filter((h) => agent.harnesses.includes(h.id));
  const models = useQuery(modelsQuery(agent.id));
  // The catalog is the saved harness's: another harness starts on its default.
  const harnessChanged = harness !== agent.harness;
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/agents/{agentId}', {
          params: { path: { agentId: agent.id } },
          body: harnessChanged
            ? { harness, model: '', modelOptions: {} }
            : {
                harness,
                model: model.model,
                modelOptions: model.options,
              },
        }),
      ),
    onSuccess: async (a) => {
      onSaved(a);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
      await qc.invalidateQueries({ queryKey: modelsQuery(a.id).queryKey });
    },
  });
  return (
    <form
      className="grid gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-sm">
          Default harness
          <Select value={harness} onChange={(e) => setHarness(e.target.value)}>
            {!options.some((h) => h.id === harness) && (
              <option value={harness}>{harness}</option>
            )}
            {options.map((h) => (
              <option key={h.id} value={h.id}>
                {h.name}
              </option>
            ))}
          </Select>
        </label>
        <div className="grid gap-1 text-sm">
          <span id="default-model-label">Default model</span>
          {harnessChanged ? (
            <p className="flex h-9 items-center text-xs text-muted-foreground">
              The new harness starts on its default; choose a model after
              saving.
            </p>
          ) : (
            <div className="flex h-9 items-center rounded-md border border-input px-1.5">
              <ModelPicker
                catalog={models.data}
                value={model}
                onChange={setModel}
                side="bottom"
                label="Default model"
                harness={{
                  id: agent.harness,
                  name:
                    options.find((h) => h.id === agent.harness)?.name ??
                    agent.harness,
                  iconUrl: options.find((h) => h.id === agent.harness)?.iconUrl,
                }}
                defaultLabel="Harness default"
                defaultDescription="Whatever the harness is configured to use"
                className="w-full"
              />
            </div>
          )}
        </div>
      </div>
      <ErrorText error={save.error} />
      <div>
        <Button type="submit" disabled={save.isPending}>
          Save
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        New threads start on the default harness. Each thread can use any
        installed harness instead, several at once, from its model picker.
      </p>
    </form>
  );
}

/** The harnesses installed on the agent, and a way to install another. */
function InstalledHarnesses({ agent }: { agent: Agent }) {
  const all = useQuery(harnessesQuery).data ?? [];
  const install = useInstallHarness(agent);
  const [pick, setPick] = useState('');
  const missing = all.filter((h) => !agent.harnesses.includes(h.id));
  const target = pick || missing[0]?.id || '';
  return (
    <div className="grid gap-2 text-sm">
      <span>Installed harnesses</span>
      <ul className="flex flex-wrap gap-1.5">
        {agent.harnesses.map((id) => (
          <li
            key={id}
            className="rounded-md border px-2 py-0.5 text-xs text-muted-foreground"
          >
            {all.find((h) => h.id === id)?.name ?? id}
          </li>
        ))}
      </ul>
      {missing.length > 0 && (
        <div className="flex items-center gap-2">
          <Select
            aria-label="Harness to install"
            value={target}
            onChange={(e) => setPick(e.target.value)}
          >
            {missing.map((h) => (
              <option key={h.id} value={h.id}>
                {h.name}
              </option>
            ))}
          </Select>
          <Button
            type="button"
            variant="outline"
            disabled={!target || install.isPending}
            onClick={() =>
              install.mutate(target, { onSuccess: () => setPick('') })
            }
          >
            Install
          </Button>
        </div>
      )}
      <ErrorText error={install.error} />
    </div>
  );
}

function AntigravitySignIn({ agent }: { agent: Agent }) {
  const qc = useQueryClient();
  const [flow, setFlow] = useState<HarnessAuthFlow | null>(null);
  const [code, setCode] = useState('');
  const [copied, setCopied] = useState(false);

  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/harness/auth/start', {
          params: { path: { agentId: agent.id } },
          body: {},
        }),
      ),
    onSuccess: (res) => {
      setCode('');
      setFlow(res);
      if (res.status === 'completed') {
        void qc.invalidateQueries({ queryKey: ['agents', agent.id] });
        void qc.invalidateQueries({ queryKey: modelsQuery(agent.id).queryKey });
      }
    },
  });

  const submit = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/harness/auth/submit', {
          params: { path: { agentId: agent.id } },
          body: { flowId: flow!.flowId, code: code.trim() },
        }),
      ),
    onSuccess: (res) => {
      setFlow(res);
      if (res.status === 'completed') {
        setCode('');
        void qc.invalidateQueries({ queryKey: ['agents', agent.id] });
        void qc.invalidateQueries({ queryKey: modelsQuery(agent.id).queryKey });
      }
    },
  });

  const cancel = useMutation({
    mutationFn: (flowId: string) =>
      unwrap(
        api.POST('/agents/{agentId}/harness/auth/cancel', {
          params: { path: { agentId: agent.id } },
          body: { flowId },
        }),
      ),
  });

  const closeDialog = () => {
    if (flow?.status === 'waiting_for_code') {
      cancel.mutate(flow.flowId);
    }
    setFlow(null);
    setCode('');
    submit.reset();
    start.reset();
  };

  return (
    <div className="grid gap-2 border-t pt-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="grid gap-0.5">
          <h3 className="text-sm font-medium">
            Google account sign-in (Gemini subscription)
          </h3>
          <p className="text-xs text-muted-foreground">
            Sign in with your Google account to use your Gemini subscription
            with Antigravity in this sandbox.
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={start.isPending}
          onClick={() => start.mutate()}
        >
          {start.isPending && (
            <Loader2 className="mr-1.5 size-3.5 animate-spin" aria-hidden />
          )}
          Sign in with Google
        </Button>
      </div>
      <ErrorText error={start.error} />

      {flow && (
        <Dialog open onOpenChange={(o) => !o && closeDialog()}>
          <DialogContent className="max-w-lg">
            <DialogHeader>
              <DialogTitle>Sign in to Antigravity with Google</DialogTitle>
              <DialogDescription>
                Open the Google sign-in link in your browser, approve access,
                and paste back the authorization code or callback URL.
              </DialogDescription>
            </DialogHeader>

            {flow.status === 'waiting_for_code' && flow.authorizationUrl && (
              <form
                className="grid gap-4"
                onSubmit={(e) => {
                  e.preventDefault();
                  submit.mutate();
                }}
              >
                <div className="grid gap-2">
                  <p className="text-sm font-medium">1. Open Google sign-in</p>
                  <div className="flex flex-wrap gap-2">
                    <a
                      href={flow.authorizationUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex h-8 items-center gap-1.5 rounded-md bg-primary px-3 text-sm font-medium text-primary-foreground hover:bg-primary/90"
                    >
                      Open Google sign-in
                      <ExternalLink className="size-3.5" aria-hidden />
                    </a>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        void navigator.clipboard?.writeText(
                          flow.authorizationUrl!,
                        );
                        setCopied(true);
                        setTimeout(() => setCopied(false), 2000);
                      }}
                    >
                      <Copy className="mr-1.5 size-3.5" aria-hidden />
                      {copied ? 'Copied' : 'Copy link'}
                    </Button>
                  </div>
                </div>

                <label className="grid gap-1.5 text-sm">
                  <span className="font-medium">
                    2. Paste authorization code or callback URL
                  </span>
                  <Input
                    autoFocus
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    placeholder="Paste code or https://antigravity.google/oauth-callback?..."
                    autoComplete="off"
                    spellCheck={false}
                    required
                  />
                </label>

                <ErrorText error={submit.error} />

                <div className="flex justify-end gap-2">
                  <Button
                    type="button"
                    variant="ghost"
                    disabled={submit.isPending}
                    onClick={closeDialog}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    disabled={submit.isPending || !code.trim()}
                  >
                    {submit.isPending && (
                      <Loader2
                        className="mr-1.5 size-3.5 animate-spin"
                        aria-hidden
                      />
                    )}
                    Complete sign-in
                  </Button>
                </div>
              </form>
            )}

            {flow.status === 'completed' && (
              <div className="grid gap-4">
                <p className="flex items-center gap-2 text-sm text-success">
                  <CheckCircle2 className="size-4 shrink-0" aria-hidden />
                  {flow.message ?? 'Signed in to Antigravity.'}
                </p>
                <div className="flex justify-end">
                  <Button onClick={closeDialog}>Done</Button>
                </div>
              </div>
            )}

            {flow.status === 'failed' && (
              <div className="grid gap-4">
                <p role="alert" className="text-sm text-destructive">
                  {flow.message ?? 'Antigravity sign-in failed.'}
                </p>
                <div className="flex justify-end gap-2">
                  <Button variant="ghost" onClick={closeDialog}>
                    Close
                  </Button>
                  <Button
                    disabled={start.isPending}
                    onClick={() => start.mutate()}
                  >
                    Try again
                  </Button>
                </div>
              </div>
            )}
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function SignIn({ agent }: { agent: Agent }) {
  const qc = useQueryClient();
  const [method, setMethod] = useState<{ id: string; name: string } | null>(
    null,
  );
  const check = useMutation({
    mutationFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/harness', {
          params: {
            path: { agentId: agent.id },
            query: { connect: true },
          },
        }),
      ),
  });
  const methods = check.data?.authMethods ?? [];
  return (
    <div className="grid gap-2 pt-3">
      <p className="text-sm text-muted-foreground">
        Log the harness in inside this sandbox only. This wakes the agent if
        needed. The credentials then live inside the sandbox, where the agent
        can read them. A connected account login takes precedence.
      </p>
      <div>
        <Button
          variant="outline"
          disabled={check.isPending}
          onClick={() => check.mutate()}
        >
          Check login methods
        </Button>
      </div>
      <ErrorText error={check.error} />
      {check.data && methods.length === 0 && (
        <p className="text-sm text-muted-foreground">
          No login methods reported.
        </p>
      )}
      <ul className="grid gap-2">
        {methods
          .filter((m) => m.type === 'terminal')
          .map((m) => (
            <li key={m.id} className="flex flex-wrap items-center gap-3">
              <Button size="sm" onClick={() => setMethod(m)}>
                Sign in with {m.name}
              </Button>
              <span className="text-sm text-muted-foreground">
                {m.description}
              </span>
            </li>
          ))}
      </ul>
      {method && (
        <Dialog
          open
          onOpenChange={(o) => {
            if (o) return;
            setMethod(null);
            void qc.invalidateQueries({ queryKey: ['agents', agent.id] });
          }}
        >
          <DialogContent className="max-w-3xl">
            <DialogHeader>
              <DialogTitle>Sign in with {method.name}</DialogTitle>
              <DialogDescription>
                The login URL or code appears in the terminal below. Open the
                URL in your browser and paste any code back into the terminal.
              </DialogDescription>
            </DialogHeader>
            <Suspense fallback={<Loading />}>
              <TerminalTab agentId={agent.id} auth={method.id} />
            </Suspense>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function ModelSummary({ agent }: { agent: Agent }) {
  const models = useQuery(modelsQuery(agent.id));
  return (
    <>
      {choiceLabel(
        models.data,
        toChoice({ model: agent.model, options: agent.modelOptions }),
        'default',
      )}
    </>
  );
}
