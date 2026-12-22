import { can } from '@/lib/roles';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { ChevronLeft, HardDrive, Plus, Users } from 'lucide-react';
import { meQuery, type Agent } from '@/api/queries';
import { bytes, mib, vcpus } from '@/lib/overview';
import { AgentAvatar } from '@/components/AgentAvatar';
import { ErrorText } from '@/components/Spinner';
import { useShell } from '@/components/layout/shell';
import { useChatIndex } from '@/hooks/useChatIndex';
import { cn } from '@/lib/utils';
import { SkeletonRows } from './ThreadCard';

export function AgentsSidebarView({
  agents,
  loading,
  error,
  query: q,
  currentAgentId,
  onBack,
}: {
  agents: ReturnType<typeof useChatIndex>['agents'];
  loading: boolean;
  error: unknown;
  query: string;
  currentAgentId?: string;
  onBack: () => void;
}) {
  const shell = useShell();
  const me = useQuery(meQuery).data;
  const myId = me?.user.id;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 px-2">
        <button
          type="button"
          onClick={onBack}
          aria-label="Back to threads"
          className="pressable flex h-7 items-center gap-1 rounded-lg pr-2 pl-1 text-xs font-medium text-muted-foreground hover:bg-hover hover:text-foreground"
        >
          <ChevronLeft className="size-3.5" aria-hidden />
          <span>Agents</span>
        </button>
        {can(me, 'agents.create') && (
          <button
            type="button"
            onClick={shell.openNewAgent}
            aria-label="New agent"
            title="New agent"
            className="pressable ml-auto flex size-7 items-center justify-center rounded-lg text-muted-foreground hover:bg-hover hover:text-foreground"
          >
            <Plus className="size-4" />
          </button>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-1">
        <ErrorText error={error} />
        <ul aria-label="Agents" className="grid grid-cols-1 gap-px">
          {loading && agents.length === 0 && <SkeletonRows n={3} />}
          {!loading && agents.length === 0 && (
            <li className="px-2.5 py-2 text-xs text-subtle-foreground">
              {q ? 'No matching agents.' : 'No agents yet.'}
            </li>
          )}
          {agents.map(({ agent }) => {
            const current = currentAgentId === agent.id;
            const move = agent.move;
            const pct =
              move && move.totalBytes > 0
                ? Math.min(
                    100,
                    Math.round((move.doneBytes / move.totalBytes) * 100),
                  )
                : 0;
            return (
              <li key={agent.id} className="group relative">
                <Link
                  to="/a/$agentId/settings"
                  params={{ agentId: agent.id }}
                  aria-current={current ? 'page' : undefined}
                  className={cn(
                    'flex flex-col rounded-lg py-1.5 pr-8 pl-2.5 transition-colors hover:bg-hover',
                    current && 'bg-selected',
                  )}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <AgentAvatar
                      agentId={agent.id}
                      name={agent.name}
                      state={agent.state}
                      className="size-5"
                    />
                    <span
                      className={cn('min-w-0 flex-1 truncate', 'font-medium')}
                    >
                      {agent.name}
                    </span>
                    {agent.diskUsage?.low && (
                      <HardDrive
                        className="size-3.5 shrink-0 text-warning"
                        aria-label="disk nearly full"
                      >
                        <title>Disk nearly full</title>
                      </HardDrive>
                    )}
                    {(agent.kind === 'team' ||
                      (myId
                        ? agent.owner.id !== myId
                        : agent.role === 'shared')) && (
                      <Users
                        className="size-3.5 shrink-0 text-subtle-foreground"
                        aria-label={
                          agent.team
                            ? `team ${agent.team.name}`
                            : `shared by ${agent.owner.name}`
                        }
                      />
                    )}
                  </span>
                  <span className="truncate pl-7 text-2xs text-subtle-foreground">
                    {agentMeta(agent)}
                  </span>
                  {move && (
                    <span className="grid gap-1 pl-5">
                      <span className="truncate text-xs text-muted-foreground">
                        Moving to {move.toNodeName}
                        {move.state === 'copying' && ` · ${pct}%`}
                      </span>
                      <span
                        role="progressbar"
                        aria-label={`Moving ${agent.name}`}
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={pct}
                        className="h-1 overflow-hidden rounded-full bg-hover"
                      >
                        <span
                          className="block h-full bg-primary transition-[width]"
                          style={{ width: `${pct}%` }}
                        />
                      </span>
                    </span>
                  )}
                </Link>
                <Link
                  to="/a/$agentId"
                  params={{ agentId: agent.id }}
                  aria-label={`New thread with ${agent.name}`}
                  title="New thread"
                  className="absolute top-1.5 right-1 flex size-6 items-center justify-center rounded-md text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 hover:bg-selected hover:text-foreground focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
                >
                  <Plus className="size-3.5" />
                </Link>
              </li>
            );
          })}
        </ul>
      </div>
    </div>
  );
}

/** "2 vCPU · 4 GiB · 3.1 GiB disk · korriban": an agent's size and node. */
export function agentMeta(a: Agent): string {
  return [
    `${vcpus(a.cpus)} vCPU`,
    mib(a.memoryMb),
    a.diskBytes != null && `${bytes(a.diskBytes)} disk`,
    a.nodeName,
  ]
    .filter(Boolean)
    .join(' · ');
}
