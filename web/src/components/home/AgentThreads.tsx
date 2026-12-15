import type { CSSProperties } from 'react';
import { Link } from '@tanstack/react-router';
import { blobCss, blobFor } from '@/components/AgentAvatar';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { relTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';
import { isWorking } from './ThreadTree';

const SHOWN = 8;

/** One agent's threads as a constellation hanging below its planet. */
export function AgentThreads({
  agentId,
  agentName,
  chats,
}: {
  agentId: string;
  agentName: string;
  chats: ChatEntry[];
}) {
  const now = useNow(30_000);
  if (!chats.length) return null;
  const style = {
    '--tint': blobCss(blobFor(agentName).colors[0]),
  } as CSSProperties;
  return (
    <div className="mt-6 w-full min-w-0 px-3" style={style}>
      <ul aria-label="Agent threads" className="home-stars grid pb-2">
        {chats.slice(0, SHOWN).map(({ session }) => {
          const working = isWorking(session);
          return (
            <li
              key={session.id}
              className={cn(
                'home-star',
                working && 'working',
                session.settledAt && 'settled',
              )}
            >
              <Link
                to="/a/$agentId"
                params={{ agentId }}
                search={{ s: session.id }}
                title={session.title || 'New thread'}
                className="group flex items-center gap-2 rounded-md py-1.5 pr-1 pl-5 text-[0.8125rem] transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span
                  className={cn(
                    'min-w-0 flex-1 truncate',
                    session.settledAt
                      ? 'text-subtle-foreground group-hover:text-muted-foreground'
                      : 'text-foreground',
                  )}
                >
                  {session.title || 'New thread'}
                </span>
                <time
                  dateTime={session.updatedAt}
                  className="shrink-0 text-2xs text-subtle-foreground tabular-nums opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                >
                  {relTime(session.updatedAt, now)}
                </time>
              </Link>
            </li>
          );
        })}
      </ul>
      {chats.length > SHOWN && (
        <Link
          to="/a/$agentId"
          params={{ agentId }}
          className="block py-1 pl-5 text-2xs text-subtle-foreground hover:text-foreground"
        >
          {chats.length - SHOWN} more
        </Link>
      )}
    </div>
  );
}
