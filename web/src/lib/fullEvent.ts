import { queryOptions, useQueries } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import type {
  EventRef,
  PromptImage,
  SessionEvent,
  ToolCall,
  ToolContent,
  TruncatedField,
} from '@/lib/session';

/** Give up on a stalled connection after this long, so Retry is offered. */
const TIMEOUT_MS = 60_000;

export function eventImageUrl(
  sessionId: string,
  ref: NonNullable<PromptImage['ref']>,
): string {
  return `/api/v1/sessions/${encodeURIComponent(sessionId)}/events/${ref.seq}/images/${ref.index}?at=${Date.parse(ref.at)}`;
}

/** The whole of an event that a slim page cut. Stored events never change. */
const fullEventQuery = (sessionId: string, ref: EventRef) =>
  queryOptions({
    queryKey: ['sessions', sessionId, 'events', ref.seq, ref.at],
    queryFn: async ({ signal }) => {
      const ev: SessionEvent = await unwrap(
        api.GET('/sessions/{sessionId}/events/{eventSeq}', {
          params: { path: { sessionId, eventSeq: ref.seq } },
          signal: AbortSignal.any([signal, AbortSignal.timeout(TIMEOUT_MS)]),
        }),
      );
      if (Date.parse(ev.at) !== Date.parse(ref.at))
        throw new Error('This part of the thread was rewound.');
      return ev.data;
    },
    staleTime: Infinity,
    // Fail and offer Retry when offline instead of waiting silently.
    networkMode: 'always',
    retry: 1,
  });

/** The cut fields an open card shows: raw output only stands in for content. */
export function missingFields(tool: ToolCall): TruncatedField[] {
  return (Object.keys(tool.truncated ?? {}) as TruncatedField[]).filter(
    (f) => f !== 'rawOutput' || tool.content.length === 0,
  );
}

/**
 * Loads the whole value of a tool call's cut fields. Until all are there,
 * `tool` lacks them altogether, so a preview never passes for the content.
 */
export function useFullTool(
  sessionId: string,
  tool: ToolCall,
): { tool: ToolCall; error: Error | null; retry: () => void } {
  const fields = missingFields(tool);
  const refs = new Map(
    fields.map((f) => [tool.truncated![f]!.seq, tool.truncated![f]!]),
  );
  const queries = useQueries({
    queries: [...refs.values()].map((ref) => fullEventQuery(sessionId, ref)),
  });
  const data = new Map(
    [...refs.keys()].map((seq, i) => [seq, queries[i].data]),
  );
  const full: ToolCall = { ...tool, truncated: undefined };
  for (const f of fields) {
    const value = data.get(tool.truncated![f]!.seq)?.[f];
    if (f === 'content')
      full.content = Array.isArray(value) ? (value as ToolContent[]) : [];
    else full[f] = value;
  }
  const loaded = queries.every((q) => q.data);
  // Without its content, a tool would show its raw output instead.
  if (!loaded && fields.includes('content')) full.rawOutput = undefined;
  if (!loaded) full.truncated = tool.truncated;
  return {
    tool: full,
    error: queries.find((q) => q.isError && !q.isFetching)?.error ?? null,
    retry: () => {
      for (const q of queries) if (q.isError) void q.refetch();
    },
  };
}
