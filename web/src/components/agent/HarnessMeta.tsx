import {
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { api, unwrap } from '@/api/client';
import {
  agentQuery,
  agentsQuery,
  harnessesQuery,
  modelsQuery,
  sessionsQuery,
  type Agent,
  type PermissionMode,
  type Session,
} from '@/api/queries';
import {
  ModelPicker,
  type DraftModelTarget,
  type HarnessChoice,
} from '@/components/ModelPicker';
import { PermissionModePicker } from '@/components/agent/PermissionModePicker';
import { rememberThreadModel } from '@/hooks/useDraftModel';
import { choiceLabel, toChoice, type Choice } from '@/lib/models';

/** Installs a harness on the agent so its threads can use it. */
export function useInstallHarness(agent: Agent) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (harness: string) =>
      unwrap(
        api.POST('/agents/{agentId}/harnesses', {
          params: { path: { agentId: agent.id } },
          body: { harness },
        }),
      ),
    onSuccess: async (a) => {
      qc.setQueryData(agentQuery(a.id).queryKey, a);
      await qc.invalidateQueries({ queryKey: agentsQuery.queryKey });
    },
  });
}

/**
 * The harness, model, and permission mode controls inside the composer footer.
 * Every thread chooses its own harness among those installed on the agent
 * (several threads can run on different harnesses, or the same one, at once);
 * one that is not installed yet offers to install it.
 * - Inside a thread (`session` set): changes harness, model, and permission
 *   mode for THIS thread ONLY (`PATCH /sessions/{sessionId}/harness`,
 *   `PUT /sessions/{sessionId}/model`, `PATCH /sessions/{sessionId}/settings`).
 * - On a draft (`!session`): holds draft choices (harness, model, including
 *   Shift-click multi-model selection) and applies them when the thread(s)
 *   start.
 */
export function HarnessMeta({
  agent,
  session,
  draft,
  onDraft,
  draftHarness,
  multiModels,
  onMultiModels,
  permissionMode,
  onPermissionMode,
  canUse = true,
}: {
  agent: Agent;
  session?: Session;
  draft?: Choice;
  onDraft?: (harness: string, choice: Choice) => void;
  /** The harness chosen for the thread being drafted ('' = the agent's default). */
  draftHarness?: string;
  multiModels?: DraftModelTarget[];
  onMultiModels?: (models: DraftModelTarget[]) => void;
  permissionMode?: PermissionMode;
  onPermissionMode?: (mode: PermissionMode) => void;
  canUse?: boolean;
}) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const harnesses = useQuery(harnessesQuery);
  const effectiveHarness =
    (session ? session.harness : draftHarness) || agent.harness;
  const pinnedHarness = effectiveHarness !== agent.harness;
  const currentHarness = harnesses.data?.find((h) => h.id === effectiveHarness);
  const name = currentHarness?.name ?? effectiveHarness;
  const models = useQuery(
    modelsQuery(agent.id, pinnedHarness ? effectiveHarness : undefined),
  );
  const isOwner = agent.role === 'owner';
  // Any harness can be picked: the installed ones at once, the others after
  // installing them (owners only; others see just what is installed).
  const installed = new Set(agent.harnesses);
  const otherHarnesses = canUse
    ? (harnesses.data ?? []).filter(
        (h) => h.id !== effectiveHarness && (isOwner || installed.has(h.id)),
      )
    : [];
  const otherModels = useQueries({
    queries: otherHarnesses.map((h) => ({
      ...modelsQuery(agent.id, h.id),
      enabled: isOwner,
    })),
  });
  const install = useInstallHarness(agent);
  const switchThreadHarness = useMutation({
    mutationFn: ({ harness, model }: { harness: string; model: string }) =>
      unwrap(
        api.PATCH('/sessions/{sessionId}/harness', {
          params: { path: { sessionId: session!.id } },
          body: {
            harness,
            ...(model ? { model } : {}),
            modelOptions: {},
          },
        }),
      ),
    onSuccess: async (_s, vars) => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: sessionsQuery(agent.id).queryKey }),
        qc.invalidateQueries({
          queryKey: modelsQuery(agent.id, vars.harness).queryKey,
        }),
      ]);
    },
  });
  const agentDefault = pinnedHarness
    ? { model: '', options: {} }
    : toChoice({
        model: agent.model,
        options: agent.modelOptions,
      });
  const setModel = useMutation({
    scope: { id: `session-model:${session?.id ?? ''}` },
    mutationFn: ({ choice }: { harness: string; choice: Choice }) =>
      unwrap(
        api.PUT('/sessions/{sessionId}/model', {
          params: { path: { sessionId: session!.id } },
          body: { model: choice.model, options: choice.options },
        }),
      ),
    onSuccess: (_session, { harness, choice }) => {
      rememberThreadModel(agent.id, harness, choice);
      return qc.invalidateQueries({
        queryKey: ['agents', agent.id, 'sessions'],
      });
    },
  });
  const setPerm = useMutation({
    mutationFn: (mode: PermissionMode) =>
      unwrap(
        api.PATCH('/sessions/{sessionId}/settings', {
          params: { path: { sessionId: session!.id } },
          body: { permissionMode: mode },
        }),
      ),
    onSuccess: () =>
      qc.invalidateQueries({ queryKey: ['agents', agent.id, 'sessions'] }),
  });
  const refreshModels = useMutation({
    mutationFn: (harness: string) =>
      unwrap(
        api.POST('/agents/{agentId}/models/refresh', {
          params: {
            path: { agentId: agent.id },
            query: harness && harness !== agent.harness ? { harness } : {},
          },
        }),
      ),
    onSuccess: async (data, harness) => {
      qc.setQueryData(
        modelsQuery(
          agent.id,
          harness && harness !== agent.harness ? harness : undefined,
        ).queryKey,
        data,
      );
      await qc.invalidateQueries({
        predicate: (q) =>
          q.queryKey[0] === 'agents' && q.queryKey[2] === 'models',
      });
    },
  });
  const value = session
    ? setModel.isPending && setModel.variables
      ? setModel.variables.choice
      : toChoice(session.model)
    : (draft ?? { model: '', options: {} });
  const effectivePermission: PermissionMode = session
    ? (setPerm.isPending && setPerm.variables) ||
      session.permissionMode ||
      'full-access'
    : (permissionMode ?? 'full-access');
  const defaultLabel = choiceLabel(models.data, agentDefault, 'Default model');
  const switchable = models.data?.switchable ?? true;
  const others: HarnessChoice[] = otherHarnesses.map((h, i) => ({
    id: h.id,
    name: h.name,
    iconUrl: h.iconUrl,
    installed: installed.has(h.id),
    catalog: otherModels[i]?.data,
  }));
  const err = setModel.error ?? setPerm.error;
  return (
    <div className="flex min-w-0 items-center gap-0.5">
      <ModelPicker
        catalog={models.data}
        value={value}
        defaultLabel={defaultLabel}
        defaultChoice={agentDefault}
        // Shared users choose among the models the harness reported.
        disabled={
          !canUse ||
          (!switchable && !!session && others.length === 0) ||
          (!isOwner && !session && models.data?.source !== 'harness')
        }
        allowCustom={isOwner}
        label="Model for this conversation"
        harness={{
          id: effectiveHarness,
          name,
          iconUrl: currentHarness?.iconUrl,
        }}
        multiSelect={!session && !!onMultiModels}
        selectedModels={!session ? multiModels : undefined}
        onSelectedModelsChange={!session ? onMultiModels : undefined}
        harnessSwitch={
          others.length > 0
            ? {
                agentName: agent.name,
                scope: session ? 'thread' : 'draft',
                others,
                busy: session ? session.running : false,
                onInstall: isOwner
                  ? (harness: string) => install.mutateAsync(harness)
                  : undefined,
                onSwitch: async (harness, model) => {
                  const choice = { model, options: {} };
                  if (session) {
                    await switchThreadHarness.mutateAsync({ harness, model });
                    rememberThreadModel(agent.id, harness, choice);
                  } else {
                    onDraft?.(harness, choice);
                    onMultiModels?.([]);
                  }
                },
              }
            : undefined
        }
        onChange={(c) =>
          session
            ? setModel.mutate({ harness: effectiveHarness, choice: c })
            : onDraft?.(effectiveHarness, c)
        }
        onOpenLogins={() => void navigate({ to: '/settings/providers' })}
        onRefresh={canUse ? (h) => refreshModels.mutateAsync(h) : undefined}
        canRefresh={(h) => isOwner || h === agent.harness}
        footerEnd={
          session || onPermissionMode ? (
            <PermissionModePicker
              value={effectivePermission}
              disabled={!canUse || setPerm.isPending}
              onChange={(mode) =>
                session ? setPerm.mutate(mode) : onPermissionMode?.(mode)
              }
            />
          ) : undefined
        }
      />
      {err && (
        <span role="alert" className="truncate text-destructive">
          {err instanceof Error ? err.message : 'Could not update settings'}
        </span>
      )}
    </div>
  );
}
