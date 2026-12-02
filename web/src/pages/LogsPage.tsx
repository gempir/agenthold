import { useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { meQuery } from '@/api/queries';
import type { components } from '@/api/schema';
import { ErrorText, Loading } from '@/components/Spinner';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { cn } from '@/lib/utils';

type Entry = components['schemas']['ServerLogEntry'];
type Level = Entry['level'];

const LOGS_POLL_MS = 3000;

const LEVEL_TONE: Record<Level, string> = {
  debug: 'text-subtle-foreground',
  info: 'text-muted-foreground',
  warn: 'text-warning',
  error: 'text-destructive',
};

/** The controller's own log, filterable and groupable by type. Admins only. */
export function LogsPage() {
  const me = useQuery(meQuery);
  return (
    <>
      <SettingsHeader
        title="Logs"
        description="What the agenthold server is logging, newest at the bottom"
      />
      {me.isPending ? (
        <Loading />
      ) : me.data?.admin ? (
        <LogsContent />
      ) : (
        <p className="text-sm text-muted-foreground">
          Only admins can see the logs.
        </p>
      )}
    </>
  );
}

function LogsContent() {
  const [level, setLevel] = useState<Level>('info');
  const [types, setTypes] = useState<string[]>([]);
  const [text, setText] = useState('');
  const [grouped, setGrouped] = useState(false);

  const logs = useQuery({
    queryKey: ['admin', 'logs', level, types, text],
    queryFn: () =>
      unwrap(
        api.GET('/admin/logs', {
          params: {
            query: {
              level,
              type: types.length ? types : undefined,
              q: text || undefined,
              limit: 500,
            },
          },
        }),
      ),
    refetchInterval: LOGS_POLL_MS,
    refetchIntervalInBackground: false,
    placeholderData: keepPreviousData,
    retry: false,
  });

  const data = logs.data;
  const knownTypes = Object.entries(data?.types ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  const toggle = (t: string) =>
    setTypes((cur) =>
      cur.includes(t) ? cur.filter((x) => x !== t) : [...cur, t],
    );

  const all = data?.entries ?? [];
  const byType = new Map<string, Entry[]>();
  for (const e of all) byType.set(e.type, [...(byType.get(e.type) ?? []), e]);
  const groups: [string, Entry[]][] = grouped
    ? [...byType.entries()].sort(([x], [y]) => x.localeCompare(y))
    : [['', all]];

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="Search logs"
          placeholder="Search…"
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="w-56"
        />
        <Select
          aria-label="Minimum level"
          value={level}
          onChange={(e) => setLevel(e.target.value as Level)}
        >
          <option value="debug">Debug and up</option>
          <option value="info">Info and up</option>
          <option value="warn">Warnings and up</option>
          <option value="error">Errors only</option>
        </Select>
        <label className="flex items-center gap-1.5 text-sm text-muted-foreground">
          <input
            type="checkbox"
            checked={grouped}
            onChange={(e) => setGrouped(e.target.checked)}
          />
          Group by type
        </label>
      </div>
      <div className="flex flex-wrap gap-1.5" aria-label="Types">
        {knownTypes.map(([t, n]) => (
          <button
            key={t}
            type="button"
            aria-pressed={types.includes(t)}
            onClick={() => toggle(t)}
            className="pressable"
          >
            <Badge
              variant={types.includes(t) ? 'default' : 'outline'}
              pill
              className="cursor-pointer"
            >
              {t} <span className="opacity-60">{n}</span>
            </Badge>
          </button>
        ))}
        {types.length > 0 && (
          <button
            type="button"
            onClick={() => setTypes([])}
            className="text-xs text-muted-foreground underline"
          >
            Clear
          </button>
        )}
      </div>
      {logs.isPending ? (
        <Loading />
      ) : (
        <>
          {logs.error && <ErrorText error={logs.error} />}
          {data && data.entries.length === 0 && (
            <p className="text-sm text-muted-foreground">
              No log records match.
            </p>
          )}
          {groups.map(([type, entries]) => (
            <section key={type} aria-label={type || 'All records'}>
              {grouped && (
                <h3 className="mb-1 text-xs font-semibold text-muted-foreground">
                  {type} <span className="font-normal">({entries.length})</span>
                </h3>
              )}
              <LogLines entries={entries} showType={!grouped} />
            </section>
          ))}
        </>
      )}
    </div>
  );
}

function LogLines({
  entries,
  showType,
}: {
  entries: readonly Entry[];
  showType: boolean;
}) {
  if (entries.length === 0) return null;
  return (
    <ol className="max-h-[70vh] overflow-auto rounded-lg bg-muted/50 p-2 font-mono text-xs leading-5">
      {entries.map((e) => (
        <li key={e.seq} className="flex gap-2 whitespace-pre-wrap break-all">
          <time
            dateTime={e.at}
            className="shrink-0 text-subtle-foreground tabular-nums"
          >
            {new Date(e.at).toLocaleTimeString()}
          </time>
          <span className={cn('w-10 shrink-0 uppercase', LEVEL_TONE[e.level])}>
            {e.level}
          </span>
          {showType && (
            <span className="w-20 shrink-0 truncate text-muted-foreground">
              {e.type}
            </span>
          )}
          <span>{e.message}</span>
        </li>
      ))}
    </ol>
  );
}
