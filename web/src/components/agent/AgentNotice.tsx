import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  CircleAlert,
  Copy,
  HardDrive,
  Loader2,
  Moon,
  RefreshCw,
} from 'lucide-react';
import { harnessStateQuery, isTransient, type Agent } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/ui/notice';
import { useAgentActions } from '@/hooks/useAgentActions';
import { useUpdateHarness } from '@/hooks/useUpdateHarness';
import { bytes } from '@/lib/overview';

/** One slim line above the composer when the agent is not simply running. */
export function AgentNotice({
  agent: a,
  canUse,
}: {
  agent: Agent;
  canUse: boolean;
}) {
  const { action, busy } = useAgentActions(a);
  const updatable =
    a.role === 'owner' && a.state === 'running' && !a.isTemplate;
  const harness = useQuery({ ...harnessStateQuery(a.id), enabled: updatable });
  const update = useUpdateHarness(a.id);
  if (a.isTemplate)
    return (
      <Notice
        role="status"
        className="mb-2"
        icon={<Copy className="size-4 text-muted-foreground" aria-hidden />}
        action={
          <Button asChild size="sm" variant="outline">
            <Link
              to="/a/$agentId/settings"
              params={{ agentId: a.id }}
              search={{ tab: 'general' }}
            >
              Open settings
            </Link>
          </Button>
        }
      >
        <p>
          This machine is a template. It cannot be chatted with; clone it to get
          a new agent.
        </p>
      </Notice>
    );
  if (a.state === 'unreachable')
    return (
      <Notice
        role="status"
        tone="danger"
        className="mb-2"
        icon={<CircleAlert className="size-4" aria-hidden />}
      >
        <p>
          {a.nodeName || 'The assigned node'} is offline. This agent will be
          available when the node reconnects.
        </p>
      </Notice>
    );
  if (a.state === 'sleeping')
    return (
      <Notice
        role="status"
        className="mb-2"
        icon={<Moon className="size-4 text-muted-foreground" aria-hidden />}
        action={
          canUse ? (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => action.mutate('start')}
            >
              Wake now
            </Button>
          ) : undefined
        }
      >
        <p>
          This agent is asleep. Its files and conversations are kept.
          {canUse
            ? ' Sending a message wakes it.'
            : ' Someone who can use it can wake it.'}
        </p>
        <ErrorText error={action.error} />
      </Notice>
    );
  if (a.state === 'error')
    return (
      <Notice
        role="alert"
        tone="danger"
        className="mb-2"
        icon={<CircleAlert className="size-4" aria-hidden />}
        action={
          canUse ? (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => action.mutate('start')}
            >
              Start
            </Button>
          ) : undefined
        }
      >
        <p>{a.stateError || 'The sandbox is in an error state.'}</p>
        <ErrorText error={action.error} />
      </Notice>
    );
  if (a.state === 'running' && a.diskUsage?.low) {
    const d = a.diskUsage;
    const home = d.homeTotalBytes > 0 ? d.homeUsedBytes / d.homeTotalBytes : 0;
    const root = d.rootTotalBytes > 0 ? d.rootUsedBytes / d.rootTotalBytes : 0;
    const [name, used, total] =
      home >= root
        ? ['home disk', d.homeUsedBytes, d.homeTotalBytes]
        : ['system disk', d.rootUsedBytes, d.rootTotalBytes];
    return (
      <Notice
        role="status"
        tone="warning"
        className="mb-2"
        icon={<HardDrive className="size-4 text-warning" aria-hidden />}
        action={
          <Button asChild size="sm" variant="outline">
            <Link
              to="/a/$agentId/settings"
              params={{ agentId: a.id }}
              search={{ tab: 'storage' }}
            >
              Free space
            </Link>
          </Button>
        }
      >
        <p>
          The {name} is nearly full ({bytes(used)} of {bytes(total)}). When it
          runs out, builds and the harness start to fail.
        </p>
      </Notice>
    );
  }
  if (updatable && harness.data?.updatePending)
    return (
      <Notice
        role="status"
        tone="info"
        className="mb-2"
        icon={<RefreshCw className="size-4 text-info" aria-hidden />}
        action={
          <Button
            size="sm"
            variant="outline"
            disabled={update.isPending}
            onClick={() => update.mutate()}
          >
            {update.isPending ? 'Updating…' : 'Update now'}
          </Button>
        }
      >
        <p>
          A harness update is installed. It applies when the agent is idle, or
          now.
        </p>
        <ErrorText error={update.error} />
      </Notice>
    );
  if (isTransient(a.state))
    return (
      <Notice
        role="status"
        tone="info"
        className="mb-2"
        icon={<Loader2 className="size-4 animate-spin text-info" aria-hidden />}
      >
        <p className="text-muted-foreground">
          {a.state === 'creating'
            ? 'Setting up the sandbox…'
            : a.state === 'starting'
              ? 'Waking the agent…'
              : `Sandbox is ${a.state}…`}
        </p>
      </Notice>
    );
  return null;
}
