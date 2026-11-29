import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { modelsQuery, type Agent } from '@/api/queries';
import { readPref, writePref } from '@/components/layout/shell';
import {
  effectiveModel,
  keepOptions,
  modelOptionsFor,
  type Choice,
} from '@/lib/models';

const KEY = 'thread.lastModel';
const DEFAULT_MODEL: Choice = { model: '', options: {} };

interface SavedModel {
  agentId: string;
  harness: string;
  choice: Choice;
}

function readModel(): SavedModel | undefined {
  try {
    const saved = JSON.parse(readPref(KEY, 'null')) as SavedModel | null;
    if (
      saved &&
      typeof saved.agentId === 'string' &&
      typeof saved.harness === 'string' &&
      typeof saved.choice?.model === 'string' &&
      saved.choice.options &&
      Object.values(saved.choice.options).every((v) => typeof v === 'string')
    ) {
      return saved;
    }
  } catch {
    // Invalid stored preference.
  }
}

export function rememberThreadModel(
  agentId: string,
  harness: string,
  choice: Choice,
) {
  const saved = { agentId, harness, choice };
  writePref(KEY, JSON.stringify(saved));
  return saved;
}

export function useDraftModel(agent: Agent | undefined, enabled = true) {
  // The draft keeps its own choice when browser storage is unavailable.
  const [picked, setPicked] = useState<SavedModel>();
  const saved = picked && picked.agentId === agent?.id ? picked : readModel();
  const harness = saved?.harness;
  const available =
    enabled &&
    !!agent &&
    !!harness &&
    (agent.harness === harness || agent.harnesses.includes(harness));
  const draftHarness = available && harness !== agent?.harness ? harness : '';
  const crossAgent = !!saved && !!agent && saved.agentId !== agent.id;
  const shared = agent?.role !== 'owner';
  const canReadCatalog = !shared || !draftHarness;
  const checkCatalog = !!(
    available &&
    saved &&
    crossAgent &&
    canReadCatalog &&
    ((shared && saved.choice.model) || Object.keys(saved.choice.options).length)
  );
  const catalog = useQuery({
    ...modelsQuery(agent?.id ?? '', draftHarness || undefined),
    enabled: checkCatalog,
  });

  let draftModel = DEFAULT_MODEL;
  if (available && saved) {
    if (!crossAgent) {
      draftModel = saved.choice;
    } else {
      const { model, options } = saved.choice;
      const canUseModel =
        !shared ||
        !model ||
        (canReadCatalog &&
          catalog.data?.source === 'harness' &&
          catalog.data.models.some((m) => m.id === model));
      if (canUseModel) {
        const reported = canReadCatalog ? catalog.data : undefined;
        const target = effectiveModel(reported, model);
        draftModel = {
          model,
          options: modelOptionsFor(reported, target)
            ? keepOptions(reported, target, options)
            : {},
        };
      }
    }
  }

  return {
    draftHarness,
    draftModel,
    resolvingModel: checkCatalog && catalog.isPending,
    pickDraftModel: (harness: string, choice: Choice) => {
      if (agent) setPicked(rememberThreadModel(agent.id, harness, choice));
    },
  };
}
