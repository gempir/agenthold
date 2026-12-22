import { useState } from 'react';
import { KeyRound } from 'lucide-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import {
  agentsQuery,
  orgProvidersQuery,
  teamProvidersQuery,
  type TeamProviderLogin,
  type TeamProviderLoginInput,
} from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';

const PROVIDER_NAMES: Record<string, string> = {
  'claude-code': 'Claude Code',
  codex: 'Codex',
  antigravity: 'Antigravity',
  opencode: 'OpenCode',
};

const KIND_LABEL: Record<TeamProviderLoginInput['kind'], string> = {
  api_key: 'API key',
  gateway: 'Gateway',
};

/**
 * Team API credentials (API key or gateway only; never personal subscriptions).
 * Used in Teams settings and on a team agent's Harness settings page.
 */
export function TeamProvidersSection({
  teamId,
  teamName,
  canEdit,
  provider,
}: {
  teamId: string;
  teamName?: string;
  canEdit: boolean;
  /** When set, shows only this provider (used on a single agent's Harness tab). */
  provider?: string;
}) {
  const q = useQuery(teamProvidersQuery(teamId));
  const org = useQuery(orgProvidersQuery);
  const orgAPIPools = new Set(
    (org.data ?? [])
      .filter(
        (p) =>
          p.configured &&
          p.enabled &&
          (p.kind === 'api_key' || p.kind === 'gateway'),
      )
      .map((p) => p.provider),
  );
  const rows = (q.data ?? []).filter(
    (p) => !provider || p.provider === provider,
  );
  if (q.isPending) return <Loading />;
  if (q.error) return <ErrorText error={q.error} />;
  if (rows.length === 0) return null;

  return (
    <div
      className="grid gap-2"
      aria-label={
        teamName ? `${teamName} API credentials` : 'Team API credentials'
      }
    >
      <p className="text-xs text-muted-foreground">
        Team agents only use API credentials (API key or gateway) and never
        personal subscriptions. When unset, the organization&apos;s API
        credential is used if configured.
      </p>
      <ul className="divide-y divide-divider rounded-md border border-border">
        {rows.map((p) => (
          <TeamProviderRow
            key={p.provider}
            teamId={teamId}
            pool={p}
            name={PROVIDER_NAMES[p.provider] ?? p.provider}
            canEdit={canEdit}
            orgFallback={orgAPIPools.has(p.provider)}
          />
        ))}
      </ul>
    </div>
  );
}

function TeamProviderRow({
  teamId,
  pool,
  name,
  canEdit,
  orgFallback,
}: {
  teamId: string;
  pool: TeamProviderLogin;
  name: string;
  canEdit: boolean;
  orgFallback: boolean;
}) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const refresh = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: teamProvidersQuery(teamId).queryKey }),
      qc.invalidateQueries({ queryKey: agentsQuery.queryKey }),
    ]);
  };
  const remove = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE('/teams/{teamId}/providers/{provider}', {
          params: { path: { teamId, provider: pool.provider } },
        }),
      ),
    onSuccess: refresh,
  });
  const active = pool.configured && pool.enabled;
  return (
    <li aria-label={`${name} team API credentials`} className="grid gap-2 p-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className="font-medium">{name}</span>
        {active ? (
          <Badge
            variant="soft"
            tone="success"
            className="border border-success/25"
          >
            <KeyRound className="size-3" aria-hidden />
            Team API credential
          </Badge>
        ) : pool.configured ? (
          <Badge variant="outline">paused</Badge>
        ) : orgFallback ? (
          <Badge variant="soft" tone="info" className="border border-info/25">
            org API fallback
          </Badge>
        ) : (
          <Badge variant="outline">not configured</Badge>
        )}
        {pool.configured && pool.kind && (
          <span className="text-xs text-muted-foreground">
            {KIND_LABEL[pool.kind]}
            {pool.label && ` · ${pool.label}`}
          </span>
        )}
        {canEdit && (
          <div className="ml-auto flex gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setOpen(!open)}
            >
              {pool.configured ? 'Update' : 'Configure'}
            </Button>
            {pool.configured && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={remove.isPending}
                onClick={() => {
                  if (
                    confirm(
                      `Remove the team ${name} API credential? Team agents will fall back to organization API credentials if configured.`,
                    )
                  )
                    remove.mutate();
                }}
              >
                Remove
              </Button>
            )}
          </div>
        )}
      </div>
      <ErrorText error={remove.error} />
      {open && (
        <TeamProviderForm
          teamId={teamId}
          pool={pool}
          name={name}
          onDone={() => setOpen(false)}
        />
      )}
    </li>
  );
}

function TeamProviderForm({
  teamId,
  pool,
  name,
  onDone,
}: {
  teamId: string;
  pool: TeamProviderLogin;
  name: string;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const [kind, setKind] = useState<TeamProviderLoginInput['kind']>(
    pool.kind ?? 'api_key',
  );
  const [label, setLabel] = useState(pool.label ?? '');
  const [credential, setCredential] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [header, setHeader] = useState('');
  const [enabled, setEnabled] = useState(pool.configured ? pool.enabled : true);
  const save = useMutation({
    mutationFn: () => {
      const body: TeamProviderLoginInput = {
        kind,
        enabled,
        ...(label.trim() && { label: label.trim() }),
        ...(credential && { credential }),
        ...(kind === 'gateway' &&
          baseUrl.trim() && { baseUrl: baseUrl.trim() }),
        ...(kind === 'gateway' && header.trim() && { header: header.trim() }),
      };
      return unwrap(
        api.PUT('/teams/{teamId}/providers/{provider}', {
          params: { path: { teamId, provider: pool.provider } },
          body,
        }),
      );
    },
    onSuccess: async () => {
      setCredential('');
      await Promise.all([
        qc.invalidateQueries({ queryKey: teamProvidersQuery(teamId).queryKey }),
        qc.invalidateQueries({ queryKey: agentsQuery.queryKey }),
      ]);
      onDone();
    },
  });
  const id = `team-${teamId}-${pool.provider}`;
  return (
    <form
      aria-label={`Team ${name} API credential`}
      className="grid gap-3 border-t pt-3 text-sm"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <label className="grid gap-1">
        Credential type
        <Select
          value={kind}
          onChange={(e) =>
            setKind(e.target.value as TeamProviderLoginInput['kind'])
          }
        >
          <option value="api_key">API key</option>
          <option value="gateway">Gateway</option>
        </Select>
      </label>
      <label className="grid gap-1" htmlFor={`${id}-label`}>
        Label (optional)
        <Input
          id={`${id}-label`}
          value={label}
          onChange={(e) => setLabel(e.target.value)}
          placeholder="Team API key"
        />
      </label>
      {kind === 'gateway' && (
        <>
          <label className="grid gap-1" htmlFor={`${id}-url`}>
            Gateway URL
            <Input
              id={`${id}-url`}
              type="url"
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
              placeholder="https://gateway.example.com"
              required={!pool.configured}
            />
          </label>
          <label className="grid gap-1" htmlFor={`${id}-header`}>
            Auth header (optional)
            <Input
              id={`${id}-header`}
              value={header}
              onChange={(e) => setHeader(e.target.value)}
              placeholder="Authorization"
            />
          </label>
        </>
      )}
      <label className="grid gap-1" htmlFor={`${id}-cred`}>
        API key
        <Input
          id={`${id}-cred`}
          type="password"
          value={credential}
          onChange={(e) => setCredential(e.target.value)}
          placeholder={
            pool.configured ? 'Leave empty to keep the saved one' : ''
          }
          autoComplete="off"
          required={!pool.configured}
        />
      </label>
      <label className="flex items-center gap-2">
        <Checkbox
          checked={enabled}
          onChange={(e) => setEnabled(e.target.checked)}
        />
        Enabled for this team&apos;s agents
      </label>
      <p className="text-xs text-muted-foreground">
        Stored encrypted on this server and injected by the egress proxy. Never
        use a personal subscription token here.
      </p>
      <ErrorText error={save.error} />
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={save.isPending}>
          Save API credential
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={onDone}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
