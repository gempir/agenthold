import { useState } from 'react';
import {
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import {
  Clock,
  Webhook as Hook,
  Workflow as WorkflowIcon,
  Plus,
  Play,
  Trash2,
  X,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { agentsQuery, type Agent } from '@/api/queries';
import type { components } from '@/api/schema';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ErrorText, Loading } from '@/components/Spinner';
import { WorkflowSteps } from '@/components/WorkflowSteps';
import { TopBar, Crumb } from '@/components/layout/TopBar';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';

type Schedule = components['schemas']['Schedule'];
type Webhook = components['schemas']['Webhook'];
type Workflow = Schedule | Webhook;

function workflowsQuery(agent: Agent) {
  const params = { path: { agentId: agent.id } };
  return {
    queryKey: ['agents', agent.id, 'workflows', agent.role],
    queryFn: async (): Promise<Workflow[]> => {
      const [schedules, hooks] = await Promise.all([
        unwrap(api.GET('/agents/{agentId}/schedules', { params })),
        agent.role === 'owner'
          ? unwrap(api.GET('/agents/{agentId}/webhooks', { params }))
          : [],
      ]);
      return [...schedules, ...hooks];
    },
    refetchInterval: 60000,
  };
}

export function WorkflowsPage({ agentId }: { agentId?: string }) {
  useDocumentTitle('Workflows');
  const navigate = useNavigate();
  const agents = useQuery(agentsQuery);
  const all = agents.data ?? [];
  const owners = all.filter((a) => a.role === 'owner');
  const active = all.filter((a) => !agentId || agentId === a.id);
  const results = useQueries({ queries: active.map(workflowsQuery) });
  const rows = results.flatMap((result, i) =>
    (result.data ?? []).map((item) => ({ agent: active[i]!, item })),
  );
  const [editing, setEditing] = useState<Workflow | 'new' | null>(null);
  const [url, setUrl] = useState('');
  const filter = (agent?: string) =>
    void navigate({ to: '/workflows', search: { agent: agent || undefined } });
  const pending = agents.isPending || results.some((r) => r.isPending);
  const error = agents.error ?? results.find((r) => r.error)?.error;
  const initial = editing === 'new' ? undefined : editing;
  return (
    <>
      <TopBar>
        <Crumb current>
          <WorkflowIcon className="size-4" />
          Workflows
        </Crumb>
      </TopBar>
      <div
        className="min-h-0 flex-1 overflow-y-auto"
        key={editing ? 'editor' : 'list'}
      >
        <div className="mx-auto grid max-w-4xl gap-5 px-4 pt-5 pb-20 md:px-8 md:pt-10">
          {url && (
            <div
              role="status"
              className="rounded-xl bg-warning-soft p-4 text-sm"
            >
              <Button
                size="icon-sm"
                className="float-right"
                variant="ghost"
                aria-label="Dismiss delivery URL"
                onClick={() => setUrl('')}
              >
                <X className="size-4" />
              </Button>
              Copy the delivery URL now. It is only shown once.
              <code className="mt-2 block break-all rounded bg-background p-2 text-xs">
                {url}
              </code>
            </div>
          )}
          {editing ? (
            <WorkflowForm
              initial={initial ?? undefined}
              owners={owners}
              selected={agentId}
              close={() => setEditing(null)}
              saved={(id, hookUrl) => {
                setEditing(null);
                if (hookUrl) setUrl(hookUrl);
                if (agentId && agentId !== id) filter(id);
              }}
            />
          ) : (
            <>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <Select
                  aria-label="Filter by agent"
                  className="max-w-full"
                  value={agentId ?? ''}
                  onChange={(e) => filter(e.target.value)}
                >
                  <option value="">All agents</option>
                  {all.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                    </option>
                  ))}
                </Select>
                {owners.length > 0 && (
                  <Button onClick={() => setEditing('new')}>
                    <Plus className="size-4" />
                    New workflow
                  </Button>
                )}
              </div>
              <ErrorText error={error} />
              {pending && <Loading />}
              {!pending && !error && !rows.length && (
                <div className="grid justify-items-center gap-2 rounded-xl bg-card px-6 py-14 text-center shadow-sm">
                  <WorkflowIcon className="mb-1 size-6 text-muted-foreground" />
                  <h1 className="font-medium">No workflows here yet</h1>
                  <p className="max-w-sm text-sm text-muted-foreground">
                    {owners.length
                      ? 'Run a series of agent prompts on a schedule, from a webhook, or on demand.'
                      : 'Only agent owners can create workflows.'}
                  </p>
                </div>
              )}
              {!!rows.length && (
                <ul className="grid gap-3" aria-label="Workflows">
                  {rows.map(({ agent, item }) => (
                    <WorkflowRow
                      key={item.id}
                      agent={agent}
                      item={item}
                      edit={() => setEditing(item)}
                    />
                  ))}
                </ul>
              )}
            </>
          )}
        </div>
      </div>
    </>
  );
}

function WorkflowRow({
  agent,
  item,
  edit,
}: {
  agent: Agent;
  item: Workflow;
  edit: () => void;
}) {
  const qc = useQueryClient();
  const schedule = 'cron' in item;
  const refresh = () =>
    qc.invalidateQueries({ queryKey: workflowsQuery(agent).queryKey });
  const run = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/schedules/{scheduleId}/run', {
          params: { path: { scheduleId: item.id } },
        }),
      ),
    onSuccess: refresh,
  });
  const remove = useMutation({
    mutationFn: async () => {
      if (schedule)
        await unwrap(
          api.DELETE('/schedules/{scheduleId}', {
            params: { path: { scheduleId: item.id } },
          }),
        );
      else
        await unwrap(
          api.DELETE('/webhooks/{webhookId}', {
            params: { path: { webhookId: item.id } },
          }),
        );
    },
    onSuccess: refresh,
  });
  const Icon = schedule ? Clock : Hook;
  const count = (item.steps?.length ?? 0) + 1;
  const last = schedule ? item.lastRunAt : item.lastDeliveryAt;
  return (
    <li className="grid min-w-0 gap-3 rounded-xl bg-card p-4 text-sm shadow-sm">
      <div className="flex flex-wrap items-center gap-2">
        <Icon className="size-4 shrink-0 text-muted-foreground" />
        <h2 className="min-w-0 font-semibold wrap-anywhere">{item.name}</h2>
        {!item.enabled && <Badge variant="outline">Disabled</Badge>}
        <span className="ml-auto flex min-w-0 items-center gap-2 text-xs">
          <AgentAvatar
            className="size-4"
            name={agent.name}
            state={agent.state}
          />
          <span className="truncate">{agent.name}</span>
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        <span>
          {schedule ? (
            <>
              <code>{item.cron}</code> · {item.timezone}
            </>
          ) : item.signed ? (
            'Signed webhook'
          ) : (
            'Webhook'
          )}
        </span>
        <span>
          {count} {count === 1 ? 'step' : 'steps'}
        </span>
        {schedule && item.enabled && (
          <span>Next {new Date(item.nextRunAt).toLocaleString()}</span>
        )}
        {last && <span>Last {new Date(last).toLocaleString()}</span>}
      </div>
      <div className="flex flex-wrap items-center gap-1">
        {schedule && (
          <Button
            size="sm"
            variant="outline"
            disabled={run.isPending}
            onClick={() => run.mutate()}
          >
            <Play className="size-3" />
            Run now
          </Button>
        )}
        <Button size="sm" variant="ghost" asChild>
          <Link
            to="/a/$agentId"
            params={{ agentId: agent.id }}
            search={{ s: item.sessionId }}
          >
            Open thread
          </Link>
        </Button>
        {agent.role === 'owner' && (
          <>
            <Button
              className="ml-auto"
              size="sm"
              variant="ghost"
              onClick={edit}
            >
              Edit
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={'Delete ' + item.name}
              disabled={remove.isPending}
              onClick={() => {
                if (confirm('Delete ' + item.name + '?')) remove.mutate();
              }}
            >
              <Trash2 className="size-3.5" />
            </Button>
          </>
        )}
      </div>
      {item.lastError && (
        <span className="text-xs text-destructive">{item.lastError}</span>
      )}
      {run.isSuccess && (
        <span role="status" className="text-xs text-muted-foreground">
          Run started. Open the thread to follow progress.
        </span>
      )}
      <ErrorText error={run.error ?? remove.error} />
    </li>
  );
}

function WorkflowForm({
  owners,
  selected,
  initial,
  close,
  saved,
}: {
  owners: Agent[];
  selected?: string;
  initial?: Workflow;
  close: () => void;
  saved: (id: string, url: string) => void;
}) {
  const qc = useQueryClient();
  const sc = initial && 'cron' in initial ? initial : undefined;
  const hook = initial && 'promptTemplate' in initial ? initial : undefined;
  const [agentId, setAgentId] = useState(
    initial?.agentId ??
      owners.find((a) => a.id === selected)?.id ??
      owners[0]!.id,
  );
  const [name, setName] = useState(initial?.name ?? '');
  const [webhook, setWebhook] = useState(!!hook);
  const [cron, setCron] = useState(sc?.cron ?? '0 9 * * 1-5');
  const [timezone, setTimezone] = useState(
    sc?.timezone ?? (Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'),
  );
  const [secret, setSecret] = useState('');
  const [header, setHeader] = useState(
    hook?.signatureHeader ?? 'X-Hub-Signature-256',
  );
  const [steps, setSteps] = useState([
    sc?.prompt ?? hook?.promptTemplate ?? '',
    ...(initial?.steps ?? []),
  ]);
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const save = useMutation({
    mutationFn: async () => {
      const base = { name, steps: steps.slice(1), enabled };
      const params = { path: { agentId } };
      if (webhook) {
        const body = {
          ...base,
          promptTemplate: steps[0]!,
          signatureHeader: header,
          ...(secret && { signingSecret: secret }),
        };
        if (hook)
          await unwrap(
            api.PUT('/webhooks/{webhookId}', {
              params: { path: { webhookId: hook.id } },
              body,
            }),
          );
        else
          return (
            await unwrap(
              api.POST('/agents/{agentId}/webhooks', { params, body }),
            )
          ).url;
      } else {
        const body = { ...base, prompt: steps[0]!, cron, timezone };
        if (sc)
          await unwrap(
            api.PUT('/schedules/{scheduleId}', {
              params: { path: { scheduleId: sc.id } },
              body,
            }),
          );
        else
          await unwrap(
            api.POST('/agents/{agentId}/schedules', { params, body }),
          );
      }
      return '';
    },
    onSuccess: (url) => {
      saved(agentId, url);
      void qc.invalidateQueries({ queryKey: ['agents', agentId] });
    },
  });
  return (
    <form
      className="mx-auto grid w-full max-w-2xl gap-5 text-sm"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-semibold">
          {initial ? 'Edit workflow' : 'New workflow'}
        </h1>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={close}
          disabled={save.isPending}
        >
          Cancel
        </Button>
      </div>
      <label className="grid gap-1">
        Name
        <Input
          required
          maxLength={100}
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="Morning review"
        />
      </label>
      <div className="grid min-w-0 gap-3 sm:grid-cols-2">
        <label className="grid min-w-0 gap-1">
          Agent
          <Select
            disabled={!!initial}
            value={agentId}
            onChange={(e) => setAgentId(e.target.value)}
          >
            {owners.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </Select>
        </label>
        <label className="grid min-w-0 gap-1">
          Trigger
          <Select
            disabled={!!initial}
            value={webhook ? 'webhook' : 'schedule'}
            onChange={(e) => setWebhook(e.target.value === 'webhook')}
          >
            <option value="schedule">Schedule</option>
            <option value="webhook">Webhook</option>
          </Select>
        </label>
      </div>
      {webhook ? (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="grid gap-1">
              Signing secret
              <Input
                type="password"
                autoComplete="new-password"
                value={secret}
                placeholder={
                  hook?.signed ? 'Leave blank to keep' : 'Optional HMAC-SHA256'
                }
                onChange={(e) => setSecret(e.target.value)}
              />
            </label>
            <label className="grid gap-1">
              Signature header
              <Input
                value={header}
                onChange={(e) => setHeader(e.target.value)}
              />
            </label>
          </div>
          <p className="text-xs text-muted-foreground">
            Request bodies are marked as untrusted data.
          </p>
        </>
      ) : (
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="grid gap-1">
            Cron expression
            <Input
              value={cron}
              required
              className="font-mono"
              onChange={(e) => setCron(e.target.value)}
            />
          </label>
          <label className="grid gap-1">
            Time zone
            <Input
              value={timezone}
              onChange={(e) => setTimezone(e.target.value)}
            />
          </label>
        </div>
      )}
      <label className="flex items-center gap-2">
        <input
          type="checkbox"
          checked={enabled}
          onChange={(e) => setEnabled(e.target.checked)}
        />
        Enabled
      </label>
      <WorkflowSteps steps={steps} onChange={setSteps} webhook={webhook} />
      <ErrorText error={save.error} />
      <Button
        className="justify-self-end"
        type="submit"
        disabled={save.isPending}
      >
        Save workflow
      </Button>
    </form>
  );
}
