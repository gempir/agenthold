import { useState } from 'react';
import { Link } from '@tanstack/react-router';
import {
  AlarmClock,
  AlertCircle,
  Check,
  Clock,
  Folder,
  Radar,
  RotateCw,
} from 'lucide-react';
import type { Session } from '@/api/queries';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import { gitOf, scheduledWake } from '@/components/layout/ThreadCard';
import { Button } from '@/components/ui/button';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { relTime, untilTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';

export function isWorking(s: Session) {
  return (
    !s.settledAt &&
    (s.running || !!s.backgroundTasks?.length || !!s.queuedCount)
  );
}

function ThreadStatus({ session: s, now }: { session: Session; now: number }) {
  if (s.settledAt)
    return (
      <span>
        <Check /> Settled
      </span>
    );
  if (s.running && s.retry)
    return (
      <span className="text-warning">
        <RotateCw /> Retrying
      </span>
    );
  if (s.running)
    return (
      <span className="text-success">
        <i className="size-1.5 rounded-full bg-current" />
        Working
      </span>
    );
  if (s.backgroundTasks?.length)
    return (
      <span className="text-info">
        <Radar /> Watching
      </span>
    );
  if (s.queuedCount)
    return (
      <span className="text-info">
        <Clock /> Queued
      </span>
    );
  if (s.lastTurnFailed)
    return (
      <span className="text-destructive">
        <AlertCircle /> Failed
      </span>
    );
  if (s.snoozed)
    return (
      <span>
        <Clock /> Snoozed
      </span>
    );
  if (scheduledWake(s) !== undefined)
    return (
      <span className="text-info">
        <AlarmClock /> {untilTime(s.wakesAt!, now)}
      </span>
    );
  return <span>Open</span>;
}

const PAGE = 50;

// Start with the newest activity. Walk back to its visible root before
// emitting the family, so a busy child also brings its parent to the top.
// A filtered or inaccessible parent leaves the child as a standalone row.
function threadRows(chats: ChatEntry[], limit: number) {
  const byId = new Map(chats.map((c) => [c.session.id, c]));
  const children = new Map<string, ChatEntry[]>();
  for (const chat of chats) {
    const parent = chat.session.origin?.sessionId;
    if (!parent || !byId.has(parent)) continue;
    const siblings = children.get(parent) ?? [];
    siblings.push(chat);
    children.set(parent, siblings);
  }

  type Row = { chat: ChatEntry; branches: boolean[] };
  const rows: Row[] = [];
  const seen = new Set<string>();
  for (const chat of chats) {
    if (rows.length >= limit) break;
    if (seen.has(chat.session.id)) continue;
    let root = chat;
    const path = new Set<string>();
    while (root.session.origin) {
      const parent = byId.get(root.session.origin.sessionId);
      if (!parent || path.has(parent.session.id)) break;
      path.add(root.session.id);
      root = parent;
    }
    const stack: Row[] = [{ chat: root, branches: [] }];
    while (stack.length && rows.length < limit) {
      const row = stack.pop()!;
      const id = row.chat.session.id;
      if (seen.has(id)) continue;
      seen.add(id);
      rows.push(row);
      const group = children.get(id) ?? [];
      for (let i = group.length - 1; i >= 0; i--) {
        stack.push({
          chat: group[i],
          // Keep the most recent elbows on narrow screens and deep trees.
          branches: [...row.branches.slice(-3), i < group.length - 1],
        });
      }
    }
  }
  return rows;
}

export function ThreadTree({ chats }: { chats: ChatEntry[] }) {
  const [limit, setLimit] = useState(PAGE);
  const now = useNow(30_000);
  const rows = threadRows(chats, limit);
  return (
    <>
      <ul aria-label="Agent threads" className="-mx-2">
        {rows.map(({ chat: { agent, session }, branches }) => {
          const project = gitOf(session)?.project;
          const title = session.title || 'New thread';
          const origin = session.origin;
          const tint = branches.length
            ? blobCss(blobFor(agent.name).colors[0])
            : undefined;
          return (
            <li key={session.id}>
              <Link
                to="/a/$agentId"
                params={{ agentId: agent.id }}
                search={{ s: session.id }}
                className="flex items-center gap-2 rounded-xl px-2 text-sm transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring @2xl:gap-4"
                title={title}
              >
                <span className="flex min-w-0 flex-1 items-stretch">
                  {branches.map((more, i) => (
                    <span
                      key={i}
                      aria-hidden
                      className="relative w-4 shrink-0 @2xl:w-7"
                      style={{ color: tint }}
                    >
                      {more && (
                        <span className="absolute inset-y-0 left-2 w-px bg-current opacity-40 @2xl:left-3" />
                      )}
                      {i === branches.length - 1 && (
                        <span className="absolute top-0 right-0 left-2 h-1/2 rounded-bl-lg border-b border-l border-current opacity-50 @2xl:left-3" />
                      )}
                    </span>
                  ))}
                  <AgentAvatar
                    name={agent.name}
                    active={isWorking(session)}
                    className="mr-2 size-5 self-center @2xl:mr-3 @2xl:size-6"
                  />
                  <span className="flex min-w-0 flex-1 flex-col justify-center py-2.5 @2xl:flex-row @2xl:items-center @2xl:gap-4 @2xl:py-3.5">
                    <span
                      className={cn(
                        'line-clamp-2 wrap-anywhere @2xl:order-2 @2xl:line-clamp-none @2xl:flex-1 @2xl:truncate',
                        session.settledAt && 'text-muted-foreground',
                      )}
                    >
                      <span>{title}</span>
                      {origin && (
                        <span
                          className={
                            branches.length
                              ? 'sr-only'
                              : 'block truncate text-xs text-muted-foreground'
                          }
                        >
                          From {origin.agentName}
                          {origin.sessionTitle && ` · ${origin.sessionTitle}`}
                        </span>
                      )}
                    </span>
                    <span className="truncate text-xs text-muted-foreground @2xl:w-24 @2xl:text-sm">
                      {agent.name}
                    </span>
                  </span>
                </span>
                <span
                  className="hidden w-32 items-center gap-1.5 text-xs text-muted-foreground @3xl:flex"
                  title={project}
                >
                  {project && (
                    <>
                      <Folder className="size-3.5 shrink-0" aria-hidden />
                      <span className="truncate">{project}</span>
                    </>
                  )}
                </span>
                <span className="flex w-20 justify-end text-xs text-muted-foreground [&>span]:flex [&>span]:items-center [&>span]:gap-1.5 [&_svg]:size-3.5">
                  <ThreadStatus session={session} now={now} />
                </span>
                <time
                  dateTime={session.updatedAt}
                  className="w-10 text-right text-xs whitespace-nowrap text-subtle-foreground tabular-nums @2xl:w-14"
                >
                  {relTime(session.updatedAt, now)}
                </time>
              </Link>
            </li>
          );
        })}
      </ul>
      {rows.length < chats.length && (
        <Button
          variant="ghost"
          className="mt-2 w-full"
          onClick={() => setLimit(limit + PAGE)}
        >
          Show more threads
        </Button>
      )}
    </>
  );
}
