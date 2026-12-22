import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { RefreshCw } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { agentQuery, harnessStateQuery, modelsQuery } from '@/api/queries';
import { Menu } from '@/components/ui/menu';
import { cn } from '@/lib/utils';

/**
 * Under the composer, next to the thread view settings: looks for new releases
 * of the agent's harnesses and updates each to the newest, restarting it on
 * it. Only for owners (it installs software in the sandbox).
 */
export function CheckHarnessUpdates({ agentId }: { agentId: string }) {
  const qc = useQueryClient();
  const agent = useQuery(agentQuery(agentId)).data;
  const update = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/harnesses/update', {
          params: { path: { agentId } },
        }),
      ),
    onSettled: async () => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: harnessStateQuery(agentId).queryKey }),
        qc.invalidateQueries({ queryKey: modelsQuery(agentId).queryKey }),
      ]);
    },
  });
  if (agent?.role !== 'owner' || agent.isTemplate) return null;
  const results = update.data?.harnesses ?? [];
  return (
    <Menu
      align="end"
      side="top"
      className="w-72"
      onOpenChange={(open) => {
        if (open && !update.isPending) update.mutate();
      }}
      trigger={({ open, toggle }) => (
        <button
          type="button"
          aria-label="Check for harness updates"
          title="Check for harness updates"
          aria-haspopup="menu"
          aria-expanded={open}
          onClick={toggle}
          className={cn(
            'pressable flex size-6 shrink-0 items-center justify-center rounded-md text-subtle-foreground hover:bg-hover hover:text-foreground',
            open && 'bg-hover text-foreground',
          )}
        >
          <RefreshCw
            className={cn('size-3.5', update.isPending && 'animate-spin')}
            aria-hidden
          />
        </button>
      )}
    >
      {() => (
        <div className="grid gap-1.5 px-2 py-1.5 text-sm" role="status">
          <p className="text-2xs font-medium text-subtle-foreground">
            Harness updates
          </p>
          {update.isPending && (
            <p className="text-muted-foreground">
              Checking for updates and installing them…
            </p>
          )}
          {update.error && (
            <p className="text-destructive">{update.error.message}</p>
          )}
          {!update.isPending && update.data?.checkError && (
            <p className="text-xs text-muted-foreground">
              Could not reach the release channels: {update.data.checkError}
            </p>
          )}
          {!update.isPending &&
            results.map((r) => (
              <p key={r.harness} className="flex flex-wrap gap-x-1.5">
                <span className="font-medium">{r.name}</span>
                <span
                  className={
                    r.error ? 'text-destructive' : 'text-muted-foreground'
                  }
                >
                  {r.error
                    ? r.error
                    : !r.managed
                      ? 'not managed by agenthold'
                      : r.before && r.after && r.before !== r.after
                        ? `${r.before} → ${r.after}${r.restarted ? '' : ' (restarts when idle)'}`
                        : r.restarted
                          ? `up to date${r.after ? ` (${r.after})` : ''}`
                          : 'restarts when idle'}
                </span>
              </p>
            ))}
        </div>
      )}
    </Menu>
  );
}
