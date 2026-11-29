import { useEffect, useRef, useState } from 'react';
import {
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { ApiError, api, unwrap } from '@/api/client';
import {
  isMoveActive,
  meQuery,
  nodesQuery,
  POLL_MS,
  type Agent,
  type AgentMove,
} from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/ui/notice';
import { Select } from '@/components/ui/select';
import { bytes } from '@/lib/overview';

/** The agent's move: in progress, or the latest finished one (null: none). */
export const agentMoveQuery = (agentId: string) =>
  queryOptions({
    queryKey: ['agents', agentId, 'move'],
    queryFn: async (): Promise<AgentMove | null> => {
      try {
        return await unwrap(
          api.GET('/agents/{agentId}/move', {
            params: { path: { agentId } },
          }),
        );
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }
    },
    refetchInterval: (q) =>
      isMoveActive(q.state.data ?? undefined) ? POLL_MS : false,
    retry: false,
  });

const STEP: Record<AgentMove['state'], string> = {
  stopping: 'Stopping the machine',
  preparing: 'Preparing the image on the new node',
  copying: 'Copying the home disk',
  finishing: 'Finishing',
  done: 'Moved',
  failed: 'Move failed',
  canceled: 'Move cancelled',
};

/** "~30s left", "~4 min left". */
function eta(seconds: number): string {
  if (seconds < 60) return `~${Math.max(1, Math.round(seconds))}s left`;
  if (seconds < 3600) return `~${Math.round(seconds / 60)} min left`;
  return `~${(seconds / 3600).toFixed(1)} h left`;
}

/** Progress of a move: step, bar, bytes, rate and time left. */
export function MoveProgress({ move }: { move: AgentMove }) {
  const pct =
    move.totalBytes > 0
      ? Math.min(100, (move.doneBytes / move.totalBytes) * 100)
      : move.state === 'finishing' || move.state === 'done'
        ? 100
        : 0;
  const rate = move.bytesPerSecond ?? 0;
  const left = Math.max(0, move.totalBytes - move.doneBytes);
  const details = [
    move.totalBytes > 0 &&
      `${bytes(Math.min(move.doneBytes, move.totalBytes))} of ${bytes(move.totalBytes)}`,
    move.state === 'copying' && rate > 0 && `${bytes(rate)}/s`,
    move.state === 'copying' && rate > 0 && left > 0 && eta(left / rate),
  ].filter(Boolean);
  return (
    <div className="grid gap-1.5">
      <div className="flex items-baseline justify-between gap-2 text-sm">
        <span>
          {STEP[move.state]}
          {isMoveActive(move) && '…'}
        </span>
        <span className="text-xs text-muted-foreground tabular-nums">
          {Math.round(pct)}%
        </span>
      </div>
      <div
        role="progressbar"
        aria-label="Move progress"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(pct)}
        className="h-1.5 overflow-hidden rounded-full bg-hover"
      >
        <div
          className="h-full bg-primary transition-[width]"
          style={{ width: `${pct}%` }}
        />
      </div>
      {details.length > 0 && (
        <p className="text-xs text-muted-foreground tabular-nums">
          {details.join(' · ')}
        </p>
      )}
    </div>
  );
}

/** Admins move a machine to another node (edge), following the copy. */
export function MoveAgent({ agent }: { agent: Agent }) {
  const me = useQuery(meQuery);
  if (!me.data?.admin) return null;
  return <MoveAgentCard agent={agent} />;
}

function MoveAgentCard({ agent }: { agent: Agent }) {
  const qc = useQueryClient();
  const nodes = useQuery(nodesQuery);
  const moveQ = useQuery(agentMoveQuery(agent.id));
  const [target, setTarget] = useState('');
  const move = moveQ.data ?? undefined;
  const active = isMoveActive(move);

  // Refresh the agent (and the sidebar) when a move this page followed ends.
  const wasActive = useRef(false);
  useEffect(() => {
    if (wasActive.current && !active)
      void qc.invalidateQueries({ queryKey: ['agents'] });
    wasActive.current = active;
  }, [active, qc]);

  const others = (nodes.data ?? []).filter((n) => n.id !== agent.nodeId);
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/move', {
          params: { path: { agentId: agent.id } },
          body: { nodeId: target },
        }),
      ),
    onSuccess: (mv) => {
      qc.setQueryData(agentMoveQuery(agent.id).queryKey, mv);
      setTarget('');
      void qc.invalidateQueries({ queryKey: ['agents'], exact: true });
      void qc.invalidateQueries({
        queryKey: ['agents', agent.id],
        exact: true,
      });
    },
  });
  const cancel = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/agents/{agentId}/move', {
          params: { path: { agentId: agent.id } },
        }),
      ),
    onSuccess: () => qc.invalidateQueries(agentMoveQuery(agent.id)),
  });

  const here = [
    agent.nodeName ?? agent.nodeId ?? 'unknown node',
    agent.nodeArch,
    agent.diskBytes != null && `${bytes(agent.diskBytes)} disk`,
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <section
      className="grid gap-3 rounded-xl border p-4"
      aria-label="Move to another node"
    >
      <div className="grid gap-1">
        <h2 className="text-sm font-semibold">Move to another node</h2>
        <p className="text-sm text-muted-foreground">
          Now on <span className="text-foreground">{here}</span>. The home disk
          is copied to the new node; the system disk is set up fresh there, as
          Reset system does, so changes outside the home are not kept. A running
          agent is stopped for the copy and started again on the new node.
          Admins only.
        </p>
      </div>
      {move && (
        <div className="grid gap-2 rounded-lg border bg-card p-3">
          <p className="text-xs text-muted-foreground">
            {move.fromNodeName} → {move.toNodeName}
          </p>
          <MoveProgress move={move} />
          {move.state === 'failed' && move.error && (
            <Notice tone="danger">{move.error}</Notice>
          )}
          {move.state === 'done' && move.warning && (
            <Notice tone="warning">{move.warning}</Notice>
          )}
          {active && move.state !== 'finishing' && (
            <div>
              <Button
                variant="outline"
                size="sm"
                disabled={cancel.isPending}
                onClick={() => cancel.mutate()}
              >
                Cancel move
              </Button>
            </div>
          )}
          <ErrorText error={cancel.error} />
        </div>
      )}
      {!active && (
        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (target) start.mutate();
          }}
        >
          <Select
            aria-label="Target node"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            className="min-w-56"
          >
            <option value="">Choose a node…</option>
            {others.map((n) => (
              <option key={n.id} value={n.id} disabled={!n.online}>
                {[
                  n.name,
                  n.arch,
                  n.availableMemoryBytes != null &&
                    `${bytes(n.availableMemoryBytes)} free`,
                  !n.online && 'offline',
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </option>
            ))}
          </Select>
          <Button
            type="submit"
            variant="outline"
            disabled={!target || start.isPending}
          >
            Move
          </Button>
        </form>
      )}
      {!active && others.length === 0 && nodes.isSuccess && (
        <p className="text-xs text-muted-foreground">
          There is no other node to move to.
        </p>
      )}
      <ErrorText error={start.error ?? nodes.error ?? moveQ.error} />
    </section>
  );
}
