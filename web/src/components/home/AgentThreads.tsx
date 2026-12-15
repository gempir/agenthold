import { Link } from '@tanstack/react-router';
import type { ChatEntry } from '@/hooks/useChatIndex';
import { relTime, useNow } from '@/lib/time';
import { cn } from '@/lib/utils';
import { isWorking } from './ThreadTree';

const SHOWN = 6;

/** A small list of one agent's threads, shown under its planet. */
export function AgentThreads({
  agentId,
  chats,
}: {
  agentId: string;
  chats: ChatEntry[];
}) {
  const now = useNow(30_000);
  if (!chats.length) return null;
  return (
    <div className="mt-3 w-full min-w-0">
      <ul aria-label="Agent threads" className="grid">
        {chats.slice(0, SHOWN).map(({ session }) => (
          <li key={session.id}>
            <Link
              to="/a/$agentId"
              params={{ agentId }}
              search={{ s: session.id }}
              title={session.title || 'New thread'}
              className="flex items-center gap-1.5 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring"
            >
              <i
                aria-hidden
                className={cn(
                  'size-1.5 shrink-0 rounded-full',
                  isWorking(session)
                    ? 'bg-success'
                    : session.settledAt
                      ? 'bg-transparent'
                      : 'bg-subtle-foreground',
                )}
              />
              <span
                className={cn(
                  'min-w-0 flex-1 truncate',
                  session.settledAt && 'text-muted-foreground',
                )}
              >
                {session.title || 'New thread'}
              </span>
              <time
                dateTime={session.updatedAt}
                className="shrink-0 text-2xs text-subtle-foreground tabular-nums"
              >
                {relTime(session.updatedAt, now)}
              </time>
            </Link>
          </li>
        ))}
      </ul>
      {chats.length > SHOWN && (
        <Link
          to="/a/$agentId"
          params={{ agentId }}
          className="mt-0.5 block px-1.5 py-1 text-2xs text-subtle-foreground hover:text-foreground"
        >
          {chats.length - SHOWN} more
        </Link>
      )}
    </div>
  );
}
