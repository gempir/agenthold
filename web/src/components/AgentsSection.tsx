import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import { Copy, User, Users } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import {
  agentsQuery,
  harnessesQuery,
  imagesQuery,
  isOwner,
  meQuery,
  nodesQuery,
  templatesQuery,
  sandboxLimitsQuery,
  type Agent,
  type AgentKind,
} from '@/api/queries';
import { AgentPicker } from '@/components/AgentPicker';
import { cn } from '@/lib/utils';
import { can, quotaFull, quotaText } from '@/lib/roles';
import { AgentAvatar } from '@/components/AgentAvatar';
import { AgentNameInput } from '@/components/AgentNameInput';
import { AgentStateBadge } from '@/components/AgentStateBadge';
import { AgentInstructionsInput } from '@/components/agent/AgentInstructionsInput';
import { generateAgentName } from '@/lib/agentNames';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { SectionHeader } from '@/components/ui/section-header';
import { Select } from '@/components/ui/select';
import { nodeChoice, nodeLabel } from '@/lib/nodes';

export function AgentList({ agents }: { agents: Agent[] }) {
  const myId = useQuery(meQuery).data?.user.id;
  if (agents.length === 0)
    return <p className="text-sm text-muted-foreground">No agents yet.</p>;
  return (
    <ul
      aria-label="Agents"
      className="flex flex-col divide-y divide-divider overflow-hidden rounded-lg border border-border bg-card"
    >
      {agents.map((a) => (
        <li key={a.id}>
          <Link
            to="/a/$agentId/settings"
            params={{ agentId: a.id }}
            className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-3 text-sm transition-colors hover:bg-hover"
          >
            <AgentAvatar agentId={a.id} name={a.name} state={a.state} />
            <span className="font-medium text-foreground">{a.name}</span>
            <Badge variant="outline" className="text-2xs">
              {a.kind === 'team' ? 'Team' : 'Personal'}
            </Badge>
            <AgentStateBadge state={a.state} sleepsAt={a.sleepsAt} />
            {a.needsRebuild && (
              <Badge variant="soft" tone="warning" className="px-2 py-1">
                Reset pending
              </Badge>
            )}
            <span className="ml-auto text-xs whitespace-nowrap text-subtle-foreground">
              {agentOwnership(a, myId)}
            </span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

/** Whose an agent is, from the viewer's side: "yours", "team Infra" or "shared by Bob". */
export function agentOwnership(a: Agent, myId?: string): string {
  if (a.team) return `team ${a.team.name}`;
  return (myId ? a.owner.id === myId : a.role === 'owner')
    ? 'yours'
    : `shared by ${a.owner.name}`;
}

/** Templates are never chatted with: each row opens its settings, where it is cloned. */
export function TemplateList({ templates }: { templates: Agent[] }) {
  return (
    <ul
      aria-label="Templates"
      className="flex flex-col divide-y divide-divider overflow-hidden rounded-lg border border-border bg-card"
    >
      {templates.map((a) => (
        <li key={a.id}>
          <Link
            to="/a/$agentId/settings"
            params={{ agentId: a.id }}
            search={{ tab: 'general' }}
            className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-3 text-sm transition-colors hover:bg-hover"
          >
            <Copy className="size-3.5 text-subtle-foreground" aria-hidden />
            <span className="font-medium text-foreground">{a.name}</span>
            <AgentStateBadge state={a.state} sleepsAt={a.sleepsAt} />
            <span className="ml-auto text-xs whitespace-nowrap text-subtle-foreground tabular-nums">
              {a.memoryMb} MB · {a.cpus} CPU
            </span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

export function AgentsSection({ showHeader = true }: { showHeader?: boolean }) {
  const agents = useQuery(agentsQuery);
  const me = useQuery(meQuery).data;
  const mayCreate = can(me, 'agents.create');
  const [open, setOpen] = useState(false);
  const templates = useQuery(templatesQuery).data ?? [];
  return (
    <>
      <section className="flex flex-col gap-3">
        {showHeader && (
          <SectionHeader
            title="Agents"
            action={
              mayCreate ? (
                <Button size="sm" onClick={() => setOpen(true)}>
                  New agent
                </Button>
              ) : undefined
            }
          />
        )}
        {agents.isPending && <Loading />}
        <ErrorText error={agents.error} />
        {agents.data && <AgentList agents={agents.data} />}
        {open && <NewAgentDialog onClose={() => setOpen(false)} />}
      </section>
      {templates.length > 0 && (
        <section className="mt-8 flex flex-col gap-3">
          <SectionHeader
            title="Templates"
            description="Stopped machines to start new agents from."
          />
          <TemplateList templates={templates} />
        </section>
      )}
    </>
  );
}

export function NewAgentDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const limits = useQuery(sandboxLimitsQuery);
  const l = limits.data;
  const harnesses = useQuery(harnessesQuery);
  // Which harnesses to install. undefined until the user ticks one: only the
  // server's default harness. Threads then pick any installed harness.
  const [pickedHarnesses, setPickedHarnesses] = useState<string[]>();
  const defaultHarness = harnesses.data?.find((h) => h.default)?.id;
  const installs = pickedHarnesses ?? (defaultHarness ? [defaultHarness] : []);
  const [harnessPick, setHarnessPick] = useState('');
  const primaryHarness = installs.includes(harnessPick)
    ? harnessPick
    : installs[0];
  const agents = useQuery(agentsQuery).data ?? [];
  const toggleHarness = (id: string, on: boolean) =>
    setPickedHarnesses(
      on ? [...installs, id] : installs.filter((x) => x !== id),
    );
  const [name, setName] = useState(() =>
    generateAgentName(
      (qc.getQueryData(agentsQuery.queryKey) ?? []).map((a) => a.name),
    ),
  );
  // undefined until the user edits the field: the server's default.
  const [cpusEdit, setCpus] = useState<string>();
  const [memEdit, setMem] = useState<string>();
  const cpus = cpusEdit ?? (l ? String(l.defaultCpus) : '');
  const mem = memEdit ?? (l ? String(l.defaultMemoryMb) : '');
  const cpusN = Number(cpus);
  const memN = Number(mem);
  const resourcesValid =
    !!l &&
    cpus !== '' &&
    mem !== '' &&
    cpusN >= 1 &&
    cpusN <= l.maxCpus &&
    memN >= l.minMemoryMb &&
    memN <= l.maxMemoryMb;
  const [disk, setDisk] = useState('10');
  const [idleHours, setIdleHours] = useState('24');
  // '' is a blank agent; otherwise the id of the template to clone. Only
  // templates you own can be cloned.
  const allTemplates = useQuery(templatesQuery).data ?? [];
  const templates = allTemplates.filter(isOwner);
  const [templateId, setTemplateId] = useState('');
  const template = templates.find((t) => t.id === templateId);
  const [memorySourcePick, setMemorySourcePick] = useState('');
  const memorySources = [...agents, ...allTemplates].filter(
    (a) => a.id !== template?.id,
  );
  const memorySourceAgentId =
    memorySourcePick === template?.id ? '' : memorySourcePick;
  const sourceUnavailable =
    !!memorySourceAgentId &&
    !memorySources.some((a) => a.id === memorySourceAgentId);
  const [instructionDrafts, setInstructionDrafts] = useState<
    Record<string, string>
  >({});
  const instructionDraft = instructionDrafts[templateId];
  // Admins may pick the node. '' is automatic placement.
  const meData = useQuery(meQuery).data;
  const admin = !!meData?.admin;
  const quota = meData?.agents;
  // Unknown until /me loads; the server decides anyway.
  const mayCreate = !meData || can(meData, 'agents.create');
  const full = !mayCreate || quotaFull(quota);
  // Two kinds of agents: personal (for one user) and team (shared with a team,
  // API credentials only — never personal subscriptions).
  const teams = meData?.teams ?? [];
  const [kind, setKind] = useState<AgentKind>('personal');
  const [teamIdPick, setTeamIdPick] = useState('');
  const templateBlocksTeam = !!template?.credentialsInSandbox;
  const effectiveKind: AgentKind = templateBlocksTeam ? 'personal' : kind;
  const teamId =
    effectiveKind === 'team' ? teamIdPick || teams[0]?.id || '' : '';
  const missingTeam = effectiveKind === 'team' && !teamId;
  const nodes = useQuery({ ...nodesQuery, enabled: admin }).data ?? [];
  const [nodePick, setNodePick] = useState('');
  const chosen = nodes.find((n) => n.id === nodePick);
  const nodeProblem = chosen ? nodeChoice(chosen, memN) : undefined;
  // With one node there is nothing to choose.
  const pickNode = !template && nodes.length > 1;
  const imageCatalog = useQuery(imagesQuery).data;
  const readyImages = (imageCatalog?.images ?? []).filter(
    (img) => img.latestRevision > 0 && img.readyArches.length > 0,
  );
  const defaultImage = readyImages.find((img) => img.isDefault);
  const [imageId, setImageId] = useState('');

  const create = useMutation({
    mutationFn: () =>
      template
        ? unwrap(
            api.POST('/agents/{agentId}/clone', {
              params: { path: { agentId: template.id } },
              body: {
                name: name.trim(),
                kind: effectiveKind,
                ...(effectiveKind === 'team' && teamId && { teamId }),
                ...(memorySourceAgentId && { memorySourceAgentId }),
                ...(instructionDraft !== undefined && {
                  instructions: instructionDraft,
                }),
              },
            }),
          )
        : unwrap(
            api.POST('/agents', {
              body: {
                name: name.trim(),
                kind: effectiveKind,
                ...(memorySourceAgentId && { memorySourceAgentId }),
                cpus: cpusN,
                memoryMb: memN,
                diskGb: Number(disk),
                idleMinutes: Math.round(Number(idleHours) * 60),
                ...(installs.length > 0 && { harnesses: installs }),
                ...(primaryHarness && { harness: primaryHarness }),
                ...(instructionDraft && { instructions: instructionDraft }),
                ...(imageId && { imageId }),
                ...(pickNode && chosen && { nodeId: chosen.id }),
                ...(effectiveKind === 'team' && teamId && { teamId }),
              },
            }),
          ),
    onSuccess: async (a) => {
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
      await qc.invalidateQueries({ queryKey: meQuery.queryKey, exact: true });
      onClose();
      await navigate({ to: '/a/$agentId', params: { agentId: a.id } });
    },
  });

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New agent</DialogTitle>
          <DialogDescription>
            Choose a personal agent (uses your personal logins) or a team agent
            (shared with a team, API credentials only).
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <fieldset className="grid gap-1.5 text-sm">
            <legend className="mb-0.5 font-medium">Agent kind</legend>
            <div className="grid grid-cols-2 gap-2">
              <label
                className={cn(
                  'flex cursor-pointer flex-col gap-1 rounded-lg border p-2.5 transition-colors hover:bg-hover',
                  effectiveKind === 'personal'
                    ? 'border-border-strong bg-hover'
                    : 'border-input',
                )}
              >
                <span className="flex items-center gap-1.5 font-medium">
                  <input
                    type="radio"
                    name="agent-kind"
                    value="personal"
                    checked={effectiveKind === 'personal'}
                    onChange={() => setKind('personal')}
                    className="sr-only"
                  />
                  <User className="size-3.5 shrink-0" aria-hidden />
                  Personal
                </span>
                <span className="text-xs text-muted-foreground">
                  For you. Uses your personal subscriptions or API keys.
                </span>
              </label>
              <label
                className={cn(
                  'flex flex-col gap-1 rounded-lg border p-2.5 transition-colors',
                  templateBlocksTeam
                    ? 'cursor-not-allowed border-input opacity-60'
                    : 'cursor-pointer hover:bg-hover',
                  effectiveKind === 'team'
                    ? 'border-border-strong bg-hover'
                    : 'border-input',
                )}
              >
                <span className="flex items-center gap-1.5 font-medium">
                  <input
                    type="radio"
                    name="agent-kind"
                    value="team"
                    disabled={templateBlocksTeam}
                    checked={effectiveKind === 'team'}
                    onChange={() => setKind('team')}
                    className="sr-only"
                  />
                  <Users className="size-3.5 shrink-0" aria-hidden />
                  Team
                </span>
                <span className="text-xs text-muted-foreground">
                  Shared with a team. API credentials only — never personal
                  subscriptions.
                </span>
              </label>
            </div>
            {templateBlocksTeam && (
              <p className="text-xs text-muted-foreground">
                This template has credentials inside its sandbox and can only be
                cloned as a personal agent.
              </p>
            )}
          </fieldset>
          {effectiveKind === 'team' && (
            <div className="grid gap-1 text-sm">
              {teams.length > 0 ? (
                <label className="grid gap-1 text-sm">
                  Team
                  <Select
                    value={teamId}
                    onChange={(e) => setTeamIdPick(e.target.value)}
                  >
                    {teams.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.name}
                      </option>
                    ))}
                  </Select>
                </label>
              ) : (
                <p role="alert" className="text-xs text-destructive">
                  You are not in any team yet. Ask an admin to assign your role
                  to a team before creating a team agent.
                </p>
              )}
              <p className="text-xs text-muted-foreground">
                Team agents use team or organization API credentials (API key or
                gateway) and never personal subscriptions.
              </p>
            </div>
          )}
          {templates.length > 0 && (
            <div className="grid min-w-0 gap-1 text-sm">
              Start from
              <AgentPicker
                agents={templates}
                label="Start from"
                value={templateId}
                onChange={setTemplateId}
                emptyLabel="Blank agent"
              />
            </div>
          )}
          <AgentNameInput
            value={name}
            onChange={setName}
            selectOnMount
            onReroll={() =>
              setName((cur) =>
                generateAgentName([
                  ...(qc.getQueryData(agentsQuery.queryKey) ?? []).map(
                    (a) => a.name,
                  ),
                  ...templates.map((t) => t.name),
                  cur,
                ]),
              )
            }
          />
          <AgentInstructionsInput
            value={instructionDraft ?? template?.instructions ?? ''}
            onChange={(value) =>
              setInstructionDrafts((drafts) => ({
                ...drafts,
                [templateId]: value,
              }))
            }
          />
          {(memorySources.length > 0 || sourceUnavailable) && (
            <div className="grid min-w-0 gap-1 text-sm">
              Import memories from
              <AgentPicker
                agents={memorySources}
                label="Import memories from"
                value={memorySourceAgentId}
                onChange={setMemorySourcePick}
                emptyLabel={template ? 'Template only' : 'No import'}
              />
            </div>
          )}
          {template ? (
            <p className="text-sm text-muted-foreground">
              A copy of {template.name}: its files, {template.cpus} CPUs,{' '}
              {template.memoryMb} MB of memory and its harness settings. It runs
              on the same node
              {template.nodeName ? ` (${template.nodeName})` : ''}.
            </p>
          ) : (
            <>
              <div className="grid grid-cols-3 gap-3">
                <label className="grid gap-1 text-sm">
                  CPUs
                  <Input
                    type="number"
                    min={1}
                    max={l?.maxCpus}
                    value={cpus}
                    disabled={!l}
                    onChange={(e) => setCpus(e.target.value)}
                  />
                </label>
                <label className="grid gap-1 text-sm">
                  Memory (MB)
                  <Input
                    type="number"
                    min={l?.minMemoryMb}
                    max={l?.maxMemoryMb}
                    value={mem}
                    disabled={!l}
                    onChange={(e) => setMem(e.target.value)}
                  />
                </label>
                <label className="grid gap-1 text-sm">
                  Disk (GiB)
                  <Input
                    required
                    type="number"
                    min={1}
                    max={1048576}
                    value={disk}
                    onChange={(e) => setDisk(e.target.value)}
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
              {!!harnesses.data?.length && (
                <fieldset className="min-w-0 text-sm">
                  <legend className="mb-1">Install harnesses</legend>
                  <div className="flex flex-wrap gap-1.5">
                    {harnesses.data.map((h) => (
                      <label
                        key={h.id}
                        className="flex min-w-0 cursor-pointer items-center gap-1.5 rounded-lg border border-input px-2 py-1 hover:bg-hover has-checked:border-border-strong has-checked:bg-hover"
                      >
                        <Checkbox
                          checked={installs.includes(h.id)}
                          onChange={(e) =>
                            toggleHarness(h.id, e.target.checked)
                          }
                        />
                        <span className="min-w-0 wrap-anywhere">{h.name}</span>
                      </label>
                    ))}
                  </div>
                  {installs.length === 0 && (
                    <p className="mt-1 text-xs text-muted-foreground">
                      Select at least one harness.
                    </p>
                  )}
                  {installs.length > 1 && (
                    <label className="mt-2 grid gap-1">
                      Default harness
                      <Select
                        value={primaryHarness}
                        onChange={(e) => setHarnessPick(e.target.value)}
                      >
                        {harnesses.data
                          .filter((h) => installs.includes(h.id))
                          .map((h) => (
                            <option key={h.id} value={h.id}>
                              {h.name}
                            </option>
                          ))}
                      </Select>
                    </label>
                  )}
                </fieldset>
              )}
              {readyImages.length > 0 && (
                <label className="grid gap-1 text-sm">
                  Image
                  <Select
                    value={imageId}
                    onChange={(e) => setImageId(e.target.value)}
                  >
                    <option value="">
                      Default (
                      {defaultImage
                        ? `${defaultImage.name} · rev ${defaultImage.latestRevision}`
                        : (imageCatalog?.base.name ?? 'agenthold Base')}
                      )
                    </option>
                    {defaultImage && (
                      <option value="base">
                        {imageCatalog?.base.name ?? 'agenthold Base'}
                      </option>
                    )}
                    {readyImages.map((img) => (
                      <option key={img.id} value={img.id}>
                        {img.name} (rev {img.latestRevision} ·{' '}
                        {img.readyArches.join(', ')})
                      </option>
                    ))}
                  </Select>
                </label>
              )}
              {pickNode && (
                <label className="grid gap-1 text-sm">
                  Node
                  <Select
                    value={nodePick}
                    onChange={(e) => setNodePick(e.target.value)}
                  >
                    <option value="">
                      Automatic (the node with the most free memory)
                    </option>
                    {nodes.map((n) => (
                      <option
                        key={n.id}
                        value={n.id}
                        disabled={nodeChoice(n, memN).disabled}
                      >
                        {nodeLabel(n, memN)}
                      </option>
                    ))}
                  </Select>
                  {nodeProblem?.disabled && (
                    <span role="alert" className="text-destructive">
                      {nodeProblem.reason}
                    </span>
                  )}
                </label>
              )}
            </>
          )}
          {!mayCreate && (
            <p role="alert" className="text-sm text-destructive">
              Your account cannot create agents. Ask an admin for the
              agents.create permission.
            </p>
          )}
          {mayCreate && quotaText(quota) && (
            <p
              className={cn(
                'text-sm',
                full ? 'text-destructive' : 'text-muted-foreground',
              )}
            >
              {quotaText(quota)}
              {full &&
                '. Delete an agent or ask an admin for more; templates and clones count, too.'}
            </p>
          )}
          <ErrorText error={create.error} />
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={
                !name.trim() ||
                full ||
                missingTeam ||
                sourceUnavailable ||
                (!template && !resourcesValid) ||
                (!template &&
                  !!harnesses.data?.length &&
                  installs.length === 0) ||
                (pickNode && !!nodeProblem?.disabled) ||
                create.isPending
              }
            >
              Create
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
