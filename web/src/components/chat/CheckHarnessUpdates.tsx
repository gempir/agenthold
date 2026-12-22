import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { RefreshCw } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { agentQuery, harnessStateQuery, modelsQuery } from '@/api/queries';
import { Button } from '@/components/ui/button';
import { Menu } from '@/components/ui/menu';
import { cn } from '@/lib/utils';

const updatesKey = (agentId: string) =>
  ['agents', agentId, 'harness-updates'] as const;

/**
 * Under the composer, next to the thread view settings. Opening it looks for
 * new releases and shows, per harness of the agent, what runs and what an
 * update would install; "Update all" then installs them and restarts the
 * harnesses on them. Only for owners (it installs software in the sandbox).
 */
export function CheckHarnessUpdates({ agentId }: { agentId: string }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const agent = useQuery(agentQuery(agentId)).data;
  const owner = agent?.role === 'owner' && !agent.isTemplate;
  const check = useQuery({
    queryKey: updatesKey(agentId),
    queryFn: () =>
      unwrap(
        api.GET('/agents/{agentId}/harnesses/update', {
          params: { path: { agentId } },
        }),
      ),
    enabled: owner && open,
    staleTime: 0,
    retry: false,
  });
  const update = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/agents/{agentId}/harnesses/update', {
          params: { path: { agentId } },
        }),
      ),
    onSettled: async () => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: updatesKey(agentId) }),
        qc.invalidateQueries({ queryKey: harnessStateQuery(agentId).queryKey }),
        qc.invalidateQueries({ queryKey: modelsQuery(agentId).queryKey }),
      ]);
    },
  });
  if (!owner) return null;
  const rows = check.data?.harnesses ?? [];
  const available = rows.some((r) => r.updateAvailable);
  const failed = update.data?.harnesses.filter((r) => r.error) ?? [];
  const waiting =
    update.data?.harnesses.filter((r) => !r.error && !r.restarted) ?? [];
  return (
    <Menu
      align="end"
      side="top"
      className="w-80"
      onOpenChange={(o) => {
        setOpen(o);
        if (o) update.reset();
      }}
      trigger={({ open: isOpen, toggle }) => (
        <button
          type="button"
          aria-label="Check for harness updates"
          title="Check for harness updates"
          aria-haspopup="menu"
          aria-expanded={isOpen}
          onClick={toggle}
          className={cn(
            'pressable relative flex size-6 shrink-0 items-center justify-center rounded-md text-subtle-foreground hover:bg-hover hover:text-foreground',
            isOpen && 'bg-hover text-foreground',
          )}
        >
          <RefreshCw
            className={cn(
              'size-3.5',
              (check.isFetching || update.isPending) && 'animate-spin',
            )}
            aria-hidden
          />
          {available && !isOpen && (
            <span
              className="absolute top-0.5 right-0.5 size-1.5 rounded-full bg-info"
              aria-hidden
            />
          )}
        </button>
      )}
    >
      {() => (
        <div className="grid gap-2 px-2 py-1.5 text-sm">
          <p className="text-2xs font-medium text-subtle-foreground">
            Harness updates
          </p>
          <div role="status" className="grid gap-1.5">
            {check.isPending && (
              <p className="text-muted-foreground">Checking for updates…</p>
            )}
            {check.error && (
              <p className="text-destructive">{check.error.message}</p>
            )}
            {check.data?.checkError && (
              <p className="text-xs text-muted-foreground">
                Could not reach the release channels: {check.data.checkError}
              </p>
            )}
            {rows.map((r) => (
              <p key={r.harness} className="flex flex-wrap gap-x-1.5">
                <span className="font-medium">{r.name}</span>
                <span
                  className={
                    r.updateAvailable ? 'text-info' : 'text-muted-foreground'
                  }
                >
                  {!r.managed
                    ? 'not managed by agenthold'
                    : r.updateAvailable
                      ? `${r.version} → ${r.latest}`
                      : `up to date${r.version ? ` (${r.version})` : ''}`}
                  {r.managed && !r.running && ' · not running'}
                </span>
              </p>
            ))}
            {update.isPending && (
              <p className="text-muted-foreground">
                Installing updates and restarting harnesses…
              </p>
            )}
            {update.error && (
              <p className="text-destructive">{update.error.message}</p>
            )}
            {failed.map((r) => (
              <p key={r.harness} className="text-destructive">
                {r.name}: {r.error}
              </p>
            ))}
            {update.isSuccess && failed.length === 0 && (
              <p className="text-success">
                {waiting.length > 0
                  ? `Updated. ${waiting.map((r) => r.name).join(', ')} restarts when idle.`
                  : 'Updated.'}
              </p>
            )}
          </div>
          {rows.some((r) => r.managed) && (
            <Button
              size="sm"
              disabled={!available || update.isPending || check.isFetching}
              onClick={() => update.mutate()}
            >
              Update all
            </Button>
          )}
        </div>
      )}
    </Menu>
  );
}
