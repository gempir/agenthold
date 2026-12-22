import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CircleAlert, Copy, RefreshCw } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentsQuery,
  imagesQuery,
  sandboxLimitsQuery,
  type Agent,
} from '@/api/queries';
import { AgentStateBadge } from '@/components/AgentStateBadge';
import { AgentInstructionsInput } from '@/components/agent/AgentInstructionsInput';
import { ErrorText } from '@/components/Spinner';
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
import { useAgentActions } from '@/hooks/useAgentActions';
import { cn } from '@/lib/utils';

/** State, lifecycle buttons and problems of one agent. */
export function AgentControls({
  agent: a,
  canUse,
  compact,
}: {
  agent: Agent;
  canUse: boolean;
  compact?: boolean;
}) {
  const { action, busy } = useAgentActions(a);
  const qc = useQueryClient();
  const upgrade = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/agents/{agentId}', {
          params: { path: { agentId: a.id } },
          body: { imageId: a.imageId || 'base' },
        }),
      ),
    onSuccess: async (updated) => {
      qc.setQueryData(['agents', a.id], updated);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
    },
  });
  const limits = useQuery(sandboxLimitsQuery).data;
  const tooSmall = !!limits && a.memoryMb < limits.minMemoryMb;
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <AgentStateBadge state={a.state} sleepsAt={a.sleepsAt} />
      </div>
      {a.state === 'unreachable' && (
        <p role="status" className="text-sm text-destructive">
          {a.nodeName || 'The assigned node'} is offline. This agent will be
          available when the node reconnects.
        </p>
      )}
      {a.state === 'error' && a.stateError && (
        <p
          role="alert"
          className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive-soft p-2.5 text-sm text-destructive"
        >
          <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
          {a.stateError}
        </p>
      )}
      {tooSmall && (
        <p
          role="alert"
          className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive-soft p-2.5 text-sm text-destructive"
        >
          <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
          This agent has only {a.memoryMb} MB of memory, too little to run a
          harness. Raise it to at least {limits.minMemoryMb} MB in settings.
        </p>
      )}
      {a.needsRebuild && (
        <p className="flex items-center gap-2 text-sm text-warning">
          <RefreshCw className="size-3.5" aria-hidden />
          Reset the system to apply image, resource or environment changes
        </p>
      )}
      {a.imageUpdateAvailable && a.role === 'owner' && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warning/30 bg-warning-soft p-2.5 text-sm">
          <span>
            A newer revision of <strong>{a.imageName}</strong> is available.
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={busy || upgrade.isPending}
            onClick={() => upgrade.mutate()}
          >
            Stage latest revision
          </Button>
        </div>
      )}
      {a.isTemplate && (
        <p className="flex items-start gap-2 rounded-lg border border-border bg-muted/40 p-2.5 text-sm text-muted-foreground">
          <Copy className="mt-0.5 size-4 shrink-0" aria-hidden />
          This machine is a template. It is never started or chatted with; clone
          it to get a new agent.
        </p>
      )}
      {canUse && !a.isTemplate && (
        <div className="flex flex-wrap gap-2">
          {(a.state === 'sleeping' ||
            a.state === 'error' ||
            a.state === 'unreachable') && (
            <Button
              size={compact ? 'sm' : 'default'}
              disabled={busy || a.state === 'unreachable'}
              onClick={() => action.mutate('start')}
            >
              Start
            </Button>
          )}
          {(a.state === 'running' ||
            a.state === 'error' ||
            a.state === 'unreachable') && (
            <Button
              size={compact ? 'sm' : 'default'}
              variant="outline"
              disabled={busy || a.state === 'unreachable'}
              onClick={() => action.mutate('stop')}
            >
              Stop
            </Button>
          )}
          {a.role === 'owner' &&
            (a.state === 'running' ||
              a.state === 'sleeping' ||
              a.state === 'error') && (
              <Button
                size={compact ? 'sm' : 'default'}
                variant={a.needsRebuild ? 'default' : 'outline'}
                className={a.needsRebuild ? 'ring-2 ring-warning' : undefined}
                disabled={busy}
                onClick={() => action.mutate('rebuild')}
              >
                Reset system
              </Button>
            )}
        </div>
      )}
      {a.role === 'owner' && (
        <p className="text-xs text-muted-foreground">
          Resetting the system discards system changes and keeps your home
          files.
        </p>
      )}
      <ErrorText error={action.error ?? upgrade.error} />
    </div>
  );
}

export function AgentDetails({
  agent: a,
  className,
}: {
  agent: Agent;
  className?: string;
}) {
  return (
    <dl
      className={cn(
        'grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 text-sm',
        className,
      )}
    >
      <dt className="text-muted-foreground">Image</dt>
      <dd className="flex flex-wrap items-center gap-1.5">
        <span>
          {a.imageName || 'agenthold Base'}
          {a.imageRevision ? ` (rev ${a.imageRevision})` : ''}
        </span>
        {a.imageUpdateAvailable && (
          <Badge variant="outline" tone="warning">
            Update available
          </Badge>
        )}
      </dd>
      {a.nodeId && (
        <>
          <dt className="text-muted-foreground">Node</dt>
          <dd>{a.nodeName || a.nodeId}</dd>
        </>
      )}
      <dt className="text-muted-foreground">CPUs</dt>
      <dd>{a.cpus}</dd>
      <dt className="text-muted-foreground">Memory</dt>
      <dd>{a.memoryMb} MB</dd>
      {a.diskGb !== undefined && (
        <>
          <dt className="text-muted-foreground">Disk</dt>
          <dd>{a.diskGb} GiB</dd>
        </>
      )}
      <dt className="text-muted-foreground">Sleep after (hours)</dt>
      <dd>
        {a.idleMinutes > 0
          ? (a.idleMinutes / 60).toLocaleString(undefined, {
              maximumFractionDigits: 4,
            })
          : 'Never'}
      </dd>
      <dt className="text-muted-foreground">Kind</dt>
      <dd>
        {a.kind === 'team'
          ? `Team${a.team ? ` (${a.team.name})` : ''} · API credentials only`
          : 'Personal'}
      </dd>
      <dt className="text-muted-foreground">Owner</dt>
      <dd>{a.owner.name}</dd>
      <dt className="text-muted-foreground">Created</dt>
      <dd>{new Date(a.createdAt).toLocaleString()}</dd>
    </dl>
  );
}

export function AgentSettingsForm({
  agent,
  onSaved,
}: {
  agent: Agent;
  onSaved: (a: Agent) => void;
}) {
  const qc = useQueryClient();
  const limits = useQuery(sandboxLimitsQuery).data;
  const imageCatalog = useQuery(imagesQuery).data;
  const readyImages = (imageCatalog?.images ?? []).filter(
    (img) => img.latestRevision > 0 && img.readyArches.length > 0,
  );
  const currentImageKey = agent.imageId || 'base';
  const [name, setName] = useState(agent.name);
  const [instructions, setInstructions] = useState(agent.instructions ?? '');
  const [cpus, setCpus] = useState(String(agent.cpus));
  const [mem, setMem] = useState(String(agent.memoryMb));
  const [idleHours, setIdleHours] = useState(String(agent.idleMinutes / 60));
  const [imageId, setImageId] = useState(currentImageKey);

  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/agents/{agentId}', {
          params: { path: { agentId: agent.id } },
          body: {
            name: name.trim(),
            cpus: Number(cpus),
            memoryMb: Number(mem),
            idleMinutes: Math.round(Number(idleHours) * 60),
            ...(instructions !== (agent.instructions ?? '') && {
              instructions,
            }),
            ...(imageId !== currentImageKey && { imageId }),
          },
        }),
      ),
    onSuccess: async (a) => {
      onSaved(a);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
    },
  });

  return (
    <form
      className="grid gap-3 rounded-lg border border-border bg-card p-4"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <h2 className="text-sm font-semibold">Settings</h2>
      <label className="grid gap-1 text-sm">
        Name
        <Input
          required
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <AgentInstructionsInput value={instructions} onChange={setInstructions} />
      <div className="grid gap-3 sm:grid-cols-3">
        <label className="grid gap-1 text-sm">
          CPUs
          <Input
            type="number"
            min={1}
            max={limits?.maxCpus}
            value={cpus}
            onChange={(e) => setCpus(e.target.value)}
          />
        </label>
        <label className="grid gap-1 text-sm">
          Memory (MB)
          <Input
            type="number"
            min={limits?.minMemoryMb}
            max={limits?.maxMemoryMb}
            value={mem}
            onChange={(e) => setMem(e.target.value)}
          />
        </label>
        <label className="grid gap-1 text-sm">
          Sleep after (hours)
          <Input
            required
            type="number"
            min={1 / 60}
            max={168}
            step="any"
            value={idleHours}
            onChange={(e) => setIdleHours(e.target.value)}
          />
        </label>
      </div>
      {(readyImages.length > 0 || agent.imageId) && (
        <label className="grid gap-1 text-sm">
          Image
          <Select value={imageId} onChange={(e) => setImageId(e.target.value)}>
            <option value="base">
              {imageCatalog?.base.name ?? 'agenthold Base'}
            </option>
            {readyImages.map((img) => (
              <option key={img.id} value={img.id}>
                {img.name} (rev {img.latestRevision})
              </option>
            ))}
          </Select>
          <span className="text-xs text-muted-foreground">
            Changing the image requires Reset system (home files are kept).
          </span>
        </label>
      )}
      <ErrorText error={save.error} />
      <div>
        <Button
          type="submit"
          disabled={!name.trim() || !limits || save.isPending}
        >
          Save
        </Button>
      </div>
    </form>
  );
}

export function DeleteAgent({ agent }: { agent: Agent }) {
  const { remove, busy } = useAgentActions(agent);
  const [open, setOpen] = useState(false);
  return (
    <section className="grid gap-2 rounded-lg border border-destructive/30 bg-card p-4">
      <h2 className="text-sm font-semibold">Delete agent</h2>
      <p className="text-sm text-muted-foreground">
        Destroys the sandbox, its files and all conversations.
      </p>
      <div>
        <Button
          variant="destructive"
          disabled={busy}
          onClick={() => setOpen(true)}
        >
          Delete
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete {agent.name}?</DialogTitle>
            <DialogDescription>
              The sandbox and its data are destroyed. This cannot be undone.
            </DialogDescription>
          </DialogHeader>
          <ErrorText error={remove.error} />
          <DialogFooter>
            <Button variant="outline" onClick={() => setOpen(false)}>
              Cancel
            </Button>
            <Button
              variant="destructive"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
            >
              Delete agent
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
