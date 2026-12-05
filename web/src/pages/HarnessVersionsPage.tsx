import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  CheckCircle2,
  CircleAlert,
  Download,
  Loader2,
  RefreshCw,
  RotateCcw,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  harnessVersionsQuery,
  meQuery,
  type HarnessVersionState,
} from '@/api/queries';
import { HarnessIcon } from '@/components/HarnessIcon';
import { ErrorText, Loading } from '@/components/Spinner';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { relTime, useNow } from '@/lib/time';

/** Admin page: the built-in harnesses' versions, updates and auto-update. */
export function HarnessVersionsPage() {
  const me = useQuery(meQuery);
  if (me.isPending) return <Loading />;
  if (!me.data?.admin)
    return (
      <>
        <SettingsHeader title="Harnesses" />
        <p className="text-sm text-muted-foreground">
          Only admins manage harness versions.
        </p>
      </>
    );
  return <HarnessVersions />;
}

function HarnessVersions() {
  const list = useQuery(harnessVersionsQuery);
  const qc = useQueryClient();
  const now = useNow(30_000);

  const setList = (data: HarnessVersionState[]) =>
    qc.setQueryData(harnessVersionsQuery.queryKey, data);
  const setOne = (h: HarnessVersionState) =>
    qc.setQueryData(harnessVersionsQuery.queryKey, (old) =>
      old?.map((o) => (o.harnessId === h.harnessId ? h : o)),
    );

  const checkMut = useMutation({
    mutationFn: (harnessId?: string) =>
      unwrap(
        api.POST('/admin/harness-versions/check', {
          params: { query: harnessId ? { harnessId } : {} },
        }),
      ),
    onSuccess: setList,
  });
  const updateMut = useMutation({
    mutationFn: (harnessId: string) =>
      unwrap(
        api.POST('/admin/harness-versions/{harnessId}/update', {
          params: { path: { harnessId } },
        }),
      ),
    onSuccess: setOne,
  });
  const autoMut = useMutation({
    mutationFn: ({ id, on }: { id: string; on: boolean }) =>
      unwrap(
        api.PATCH('/admin/harness-versions/{harnessId}', {
          params: { path: { harnessId: id } },
          body: { autoUpdate: on },
        }),
      ),
    onSuccess: setOne,
  });
  const imageMut = useMutation({
    mutationFn: (harnessId: string) =>
      unwrap(
        api.POST('/admin/harness-versions/{harnessId}/use-image', {
          params: { path: { harnessId } },
        }),
      ),
    onSuccess: setOne,
  });

  if (list.isPending) return <Loading />;

  const checkingAll = checkMut.isPending && checkMut.variables === undefined;
  const busy = (id: string) =>
    (checkMut.isPending &&
      (checkMut.variables === undefined || checkMut.variables === id)) ||
    (updateMut.isPending && updateMut.variables === id) ||
    (autoMut.isPending && autoMut.variables?.id === id) ||
    (imageMut.isPending && imageMut.variables === id);

  return (
    <>
      <SettingsHeader
        title="Harnesses"
        description="The versions of the built-in coding harnesses. A new version installs into each sandbox in the background, and a running harness switches to it once no turn uses it, so work in progress is never interrupted."
      >
        <Button
          size="sm"
          variant="outline"
          disabled={checkMut.isPending}
          onClick={() => checkMut.mutate(undefined)}
        >
          {checkingAll ? (
            <Loader2 className="size-3.5 animate-spin" />
          ) : (
            <RefreshCw className="size-3.5" />
          )}
          Check for updates
        </Button>
      </SettingsHeader>
      <ErrorText
        error={
          list.error ??
          checkMut.error ??
          updateMut.error ??
          autoMut.error ??
          imageMut.error
        }
      />
      <ul aria-label="Harness versions" className="grid gap-3">
        {(list.data ?? []).map((h) => (
          <li
            key={h.harnessId}
            className="grid gap-3 rounded-xl bg-card p-4 shadow-sm"
          >
            <div className="flex flex-wrap items-center gap-2">
              <HarnessIcon harness={h.harnessId} className="size-5" />
              <h2 className="text-sm font-semibold">{h.name}</h2>
              <StatusBadge h={h} />
              <div className="ml-auto flex flex-wrap items-center gap-1.5">
                {h.updatable && (
                  <>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={busy(h.harnessId)}
                      onClick={() => checkMut.mutate(h.harnessId)}
                    >
                      <RefreshCw className="size-3.5" />
                      Check version
                    </Button>
                    {!h.fromImage && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy(h.harnessId)}
                        onClick={() => imageMut.mutate(h.harnessId)}
                        title={`Go back to ${h.imageVersion} and turn auto-update off`}
                      >
                        <RotateCcw className="size-3.5" />
                        Use image version
                      </Button>
                    )}
                    {(h.updateAvailable || !h.latestVersion) && (
                      <Button
                        size="sm"
                        disabled={busy(h.harnessId)}
                        onClick={() => updateMut.mutate(h.harnessId)}
                      >
                        {updateMut.isPending &&
                        updateMut.variables === h.harnessId ? (
                          <Loader2 className="size-3.5 animate-spin" />
                        ) : (
                          <Download className="size-3.5" />
                        )}
                        {h.updateAvailable
                          ? `Update to ${h.latestVersion}`
                          : 'Update'}
                      </Button>
                    )}
                  </>
                )}
              </div>
            </div>
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs sm:grid-cols-[auto_1fr_auto_1fr]">
              <dt className="text-muted-foreground">Installed</dt>
              <dd className="font-mono" data-testid={`version-${h.harnessId}`}>
                {h.version}
                {h.fromImage ? (
                  <span className="ml-1.5 font-sans text-muted-foreground">
                    (image)
                  </span>
                ) : null}
              </dd>
              <dt className="text-muted-foreground">Image</dt>
              <dd className="font-mono">{h.imageVersion || '—'}</dd>
              <dt className="text-muted-foreground">Latest</dt>
              <dd className="font-mono">{h.latestVersion || '—'}</dd>
              <dt className="text-muted-foreground">Checked</dt>
              <dd>{h.checkedAt ? checkedAgo(h.checkedAt, now) : 'never'}</dd>
            </dl>
            {h.checkError && (
              <p className="flex items-start gap-1.5 text-xs text-destructive">
                <CircleAlert className="mt-0.5 size-3 shrink-0" />
                <span className="break-all">{h.checkError}</span>
              </p>
            )}
            {h.updatable ? (
              <label className="flex w-fit cursor-pointer items-center gap-2 text-sm">
                <Checkbox
                  checked={h.autoUpdate}
                  disabled={busy(h.harnessId)}
                  onChange={(e) =>
                    autoMut.mutate({ id: h.harnessId, on: e.target.checked })
                  }
                />
                Update automatically
              </label>
            ) : (
              <p className="text-xs text-muted-foreground">
                Updates with agenthold releases.
              </p>
            )}
          </li>
        ))}
      </ul>
    </>
  );
}

function StatusBadge({ h }: { h: HarnessVersionState }) {
  if (h.updateAvailable) {
    return (
      <Badge variant="soft" tone="info">
        <Download className="size-3" />
        {h.latestVersion} available
      </Badge>
    );
  }
  if (h.latestVersion) {
    return (
      <Badge variant="soft" tone="success">
        <CheckCircle2 className="size-3" />
        Up to date
      </Badge>
    );
  }
  return null;
}

function checkedAgo(iso: string, now: number) {
  const r = relTime(iso, now);
  if (r === 'now') return 'just now';
  return /^\d+[mhdw]$/.test(r) ? `${r} ago` : r;
}
