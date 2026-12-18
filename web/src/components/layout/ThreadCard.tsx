import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import {
  AlarmClock,
  AlertCircle,
  Bell,
  Check,
  Clock,
  Loader2,
  MoreHorizontal,
  PauseCircle,
  PenLine,
  Pencil,
  Pin,
  PinOff,
  Radar,
  RotateCw,
  Undo2,
} from 'lucide-react';
import { modelsQuery, type HarnessType, type SessionGit } from '@/api/queries';
import { AgentAvatar, blobCss, blobFor } from '@/components/AgentAvatar';
import { BrandIcon, HarnessIcon } from '@/components/HarnessIcon';
import { Menu, MenuItem, MenuSeparator } from '@/components/ui/menu';
import { type ChatEntry } from '@/hooks/useChatIndex';
import { useRename } from '@/hooks/useRename';
import { prefetchSessionHistory } from '@/lib/sessionCache';
import { useHasDraft } from '@/lib/drafts';
import { harnessLabel, providerBrand } from '@/lib/harnesses';
import { effectiveModel, shortModelName } from '@/lib/models';
import { relTime, untilTime } from '@/lib/time';
import { cn } from '@/lib/utils';

/** When the server continues an idle thread with its agent's scheduled
 * wake-up (a due one runs within seconds). */
export function scheduledWake(session: ChatEntry['session']) {
  if (session.snoozed || session.running || !session.wakesAt) return undefined;
  const at = new Date(session.wakesAt).getTime();
  return Number.isFinite(at) ? at : undefined;
}

export const SNOOZE_OPTIONS = [
  { label: '1 hour', hours: 1 },
  { label: '3 hours', hours: 3 },
  { label: 'Tomorrow 9:00 AM', tomorrow: true },
  { label: 'Indefinitely', indefinite: true },
] as const;

/**
 * A thread row with the title and status above the agent avatar and model logo.
 */
export function ThreadCard({
  chat: { session, agent },
  harnessMeta,
  subthreads,
  nativeChildren,
  activeSessionId,
  now,
  active,
  done,
  doneIds,
  me,
  canManage,
  onToggleSettled,
  onTogglePin,
  onSnooze,
  onWake,
  settling,
}: {
  chat: ChatEntry;
  harnessMeta?: HarnessType;
  subthreads?: ChatEntry[];
  nativeChildren?: Map<string, ChatEntry[]>;
  activeSessionId?: string;
  now: number;
  active: boolean;
  done: boolean;
  doneIds: Set<string>;
  me?: string;
  canManage: boolean;
  onToggleSettled?: () => void;
  onTogglePin?: () => void;
  onSnooze?: (until?: string) => void;
  onWake?: () => void;
  settling: boolean;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const rename = useRename();
  const title = session.title || 'New thread';
  const hasDraft = useHasDraft(session.id);
  const pinned = Boolean(session.pinnedAt);
  const settleLabel = session.settledAt ? 'Unsettle' : 'Settle';
  const by =
    session.origin != null
      ? session.origin.agentId === agent.id
        ? 'sub-thread'
        : `from ${session.origin.agentName}`
      : me && session.createdBy.id !== me
        ? `by ${session.createdBy.name}`
        : null;

  // Idle, but not finished: it has follow-ups queued or sub-threads still working.
  const waiting =
    (session.queuedCount ?? 0) > 0 ||
    Boolean(subthreads?.some((c) => c.session.running));

  // Idle, but tasks it left running (a monitor, a background shell, a
  // subagent) still work and will wake it.
  const tasks = session.running ? [] : (session.backgroundTasks ?? []);
  const watching = tasks.length > 0;

  const working = session.running || waiting || watching;
  // Keep the spinner tinted with the agent's color.
  const tint = blobCss(blobFor(agent.name).colors[0]);

  const harness = session.harness || agent.harness;
  const ownHarness = harness === agent.harness;
  const catalog = useQuery({
    ...modelsQuery(agent.id, ownHarness ? undefined : harness),
    enabled: canManage,
    staleTime: 5 * 60_000,
  }).data;
  const modelId = effectiveModel(
    catalog,
    session.model?.model ?? (ownHarness ? agent.model : ''),
  );
  const modelLabel = shortModelName(catalog, modelId);
  const model = catalog?.models.find((m) => m.id === modelId);
  const brand = providerBrand(model?.group, modelId, modelLabel);
  const harnessName = harnessMeta?.name ?? harnessLabel(harness);
  const logoLabel = modelId ? modelLabel : harnessName;

  const wakeAt = scheduledWake(session);
  const status = hasDraft ? (
    <span className="flex shrink-0 items-center gap-1 text-2xs font-medium text-warning">
      <PenLine className="size-3" aria-hidden />
      Draft
    </span>
  ) : session.running && session.paused ? (
    <span
      className="flex shrink-0 items-center gap-1 text-2xs font-medium text-warning"
      title={`Paused: ${session.paused.reason}`}
    >
      <PauseCircle className="size-3" aria-hidden />
      Paused
    </span>
  ) : session.running && session.retry ? (
    <span
      className="shrink-0 text-2xs font-medium text-warning tabular-nums"
      title={
        session.retry.reason
          ? `Retrying (${session.retry.attempt}/${session.retry.maxAttempts}): ${session.retry.reason}`
          : `Retrying (${session.retry.attempt}/${session.retry.maxAttempts})`
      }
    >
      Retry {session.retry.attempt}/{session.retry.maxAttempts}
    </span>
  ) : watching ? (
    <span
      className="flex min-w-0 items-center gap-1 text-2xs font-medium text-info"
      title={tasks
        .map((t) => t.description?.trim() || 'Background task')
        .join('\n')}
    >
      <Radar className="size-3 shrink-0" aria-hidden />
      <span className="truncate">
        Watching
        {tasks[0]?.description?.trim()
          ? ` · ${tasks[0].description.trim()}`
          : ''}
        {tasks.length > 1 ? ` +${tasks.length - 1}` : ''}
      </span>
    </span>
  ) : wakeAt !== undefined ? (
    <span
      className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-info tabular-nums"
      title={`The agent continues at ${new Date(wakeAt).toLocaleTimeString()}`}
    >
      <AlarmClock className="size-3" aria-hidden />
      {untilTime(session.wakesAt!, now)}
    </span>
  ) : session.lastTurnFailed ? (
    <span className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-destructive">
      <AlertCircle className="size-3" aria-hidden />
      Failed
    </span>
  ) : done ? (
    <span className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-success">
      <Check className="size-3" aria-hidden />
      Done
    </span>
  ) : working ? null : (
    <time
      dateTime={session.updatedAt}
      className="shrink-0 text-2xs text-subtle-foreground/60 tabular-nums"
    >
      {relTime(session.updatedAt, now)}
    </time>
  );

  const saveRename = (value: string) => {
    setRenaming(false);
    const next = value.trim();
    if (next && next !== session.title)
      rename.mutate({ session, title: next.slice(0, 200) });
  };

  const actionBtn =
    'pressable flex size-6 items-center justify-center rounded-[7px] text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50';

  return (
    <div>
      <div className={cn('group/thread relative', menuOpen && 'z-20')}>
        <Link
          to="/a/$agentId"
          params={{ agentId: agent.id }}
          search={{ s: session.id }}
          aria-current={active ? 'page' : undefined}
          title={[
            title,
            agent.name,
            by,
            (me ? agent.owner.id !== me : agent.role === 'shared') &&
              `shared by ${agent.owner.name}`,
          ]
            .filter(Boolean)
            .join(' · ')}
          onPointerEnter={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          onFocus={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          onPointerDown={() =>
            void prefetchSessionHistory(session.id, {
              updatedAt: session.updatedAt,
            })
          }
          className={cn(
            'grid grid-cols-1 gap-0.5 rounded-lg px-2.5 py-1.5 transition-colors group-hover/thread:bg-hover',
            active && 'bg-selected',
            menuOpen && 'bg-hover',
          )}
        >
          <span className="flex min-w-0 items-center gap-1.5 text-sm leading-5 font-medium text-foreground">
            {pinned && (
              <Pin
                role="img"
                aria-label="Pinned"
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            {renaming ? (
              <input
                autoFocus
                aria-label="Thread title"
                defaultValue={session.title}
                maxLength={200}
                onFocus={(e) => e.currentTarget.select()}
                onClick={(e) => e.preventDefault()}
                onBlur={(e) => saveRename(e.currentTarget.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') saveRename(e.currentTarget.value);
                  if (e.key === 'Escape') setRenaming(false);
                }}
                className="min-w-0 flex-1 rounded border border-border bg-background px-1 py-0 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
            ) : (
              <span className="min-w-0 flex-1 truncate">{title}</span>
            )}
            {(status || working) && (
              <span className="flex min-w-0 max-w-[55%] items-center gap-1">
                {status}
                {working && (
                  <Loader2
                    role="img"
                    aria-label={
                      session.running
                        ? 'running'
                        : watching
                          ? 'watching in the background'
                          : 'waiting'
                    }
                    style={{ color: tint }}
                    className={cn(
                      'size-3.5 shrink-0',
                      session.running && 'animate-spin',
                      watching && 'animate-[spin_3s_linear_infinite]',
                    )}
                  />
                )}
              </span>
            )}
          </span>
          <span className="flex h-4 items-center justify-between">
            <AgentAvatar
              name={agent.name}
              state={agent.state}
              active={working}
              className={cn(
                'size-4',
                !active &&
                  !working &&
                  'saturate-50 opacity-75 group-hover/thread:saturate-100 group-hover/thread:opacity-100',
              )}
            />
            <span
              role="img"
              aria-label={logoLabel}
              title={logoLabel}
              className={cn(
                'text-muted-foreground',
                !active &&
                  'grayscale opacity-60 group-hover/thread:grayscale-0 group-hover/thread:opacity-100',
              )}
            >
              {brand ? (
                <BrandIcon brand={brand} className="size-3.5" />
              ) : (
                <HarnessIcon
                  harness={harness}
                  iconUrl={harnessMeta?.iconUrl}
                  className="size-3.5"
                />
              )}
            </span>
          </span>
        </Link>

        {canManage && (
          <div
            className={cn(
              'absolute top-[23px] right-0.5 flex items-center rounded-lg bg-popover p-px opacity-0 shadow-control transition-opacity duration-100 [@media(hover:none)]:right-7 [@media(hover:none)]:bg-transparent [@media(hover:none)]:shadow-none group-has-[:focus-visible]/thread:opacity-100 group-hover/thread:opacity-100 [@media(hover:none)]:opacity-100',
              menuOpen && 'z-10 opacity-100',
            )}
          >
            {onTogglePin && (
              <button
                type="button"
                aria-label={pinned ? 'Unpin' : 'Pin'}
                title={pinned ? 'Unpin' : 'Pin'}
                onClick={onTogglePin}
                className={cn(
                  actionBtn,
                  !session.snoozed && '[@media(hover:none)]:hidden',
                  pinned && 'text-foreground',
                )}
              >
                {pinned ? (
                  <PinOff className="size-3" aria-hidden />
                ) : (
                  <Pin className="size-3" aria-hidden />
                )}
              </button>
            )}
            {session.snoozed ? (
              onWake && (
                <button
                  type="button"
                  aria-label="Wake"
                  title="Wake thread"
                  onClick={onWake}
                  className="pressable inline-flex h-6 items-center gap-1 rounded-[7px] px-1.5 text-2xs font-medium text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <Bell className="size-3" aria-hidden />
                  Wake
                </button>
              )
            ) : (
              <>
                <Menu
                  align="end"
                  onOpenChange={setMenuOpen}
                  trigger={({ open, toggle }) => (
                    <button
                      type="button"
                      className={cn(
                        actionBtn,
                        open && 'bg-selected text-foreground',
                      )}
                      aria-label={`Actions for ${title}`}
                      aria-haspopup="menu"
                      aria-expanded={open}
                      title="More actions"
                      onClick={toggle}
                    >
                      <MoreHorizontal className="size-3.5" aria-hidden />
                    </button>
                  )}
                >
                  {(close) => (
                    <>
                      {onTogglePin && (
                        <MenuItem
                          onClick={() => {
                            onTogglePin();
                            close();
                          }}
                        >
                          {pinned ? (
                            <PinOff
                              className="size-3.5 text-muted-foreground"
                              aria-hidden
                            />
                          ) : (
                            <Pin
                              className="size-3.5 text-muted-foreground"
                              aria-hidden
                            />
                          )}
                          {pinned ? 'Unpin' : 'Pin'}
                        </MenuItem>
                      )}
                      <MenuItem
                        onClick={() => {
                          setRenaming(true);
                          close();
                        }}
                      >
                        <Pencil
                          className="size-3.5 text-muted-foreground"
                          aria-hidden
                        />
                        Rename
                      </MenuItem>
                      {onToggleSettled && (
                        <MenuItem
                          onClick={() => {
                            onToggleSettled();
                            close();
                          }}
                        >
                          <Check
                            className="size-3.5 text-muted-foreground"
                            aria-hidden
                          />
                          {settleLabel}
                        </MenuItem>
                      )}
                      {onSnooze && (
                        <>
                          <MenuSeparator />
                          <span className="flex items-center gap-1.5 px-2 py-1 text-2xs font-medium text-subtle-foreground">
                            <Clock className="size-3" aria-hidden />
                            Snooze
                          </span>
                          {SNOOZE_OPTIONS.map((opt) => (
                            <MenuItem
                              key={opt.label}
                              className="pl-7.5"
                              onClick={() => {
                                if ('indefinite' in opt) {
                                  onSnooze(undefined);
                                } else if ('tomorrow' in opt) {
                                  const tomorrow = new Date();
                                  tomorrow.setDate(tomorrow.getDate() + 1);
                                  tomorrow.setHours(9, 0, 0, 0);
                                  onSnooze(tomorrow.toISOString());
                                } else {
                                  onSnooze(
                                    new Date(
                                      Date.now() + opt.hours * 3600000,
                                    ).toISOString(),
                                  );
                                }
                                close();
                              }}
                            >
                              {opt.label}
                            </MenuItem>
                          ))}
                        </>
                      )}
                    </>
                  )}
                </Menu>
                {onToggleSettled && (
                  <button
                    type="button"
                    onClick={onToggleSettled}
                    disabled={settling}
                    aria-label={`${settleLabel} thread ${title}`}
                    title={`${settleLabel} thread`}
                    className="pressable inline-flex h-6 items-center rounded-[7px] px-1.5 text-2xs font-medium text-muted-foreground hover:bg-selected hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50 [@media(hover:none)]:hidden"
                  >
                    {settleLabel}
                  </button>
                )}
              </>
            )}
          </div>
        )}
      </div>

      <SubthreadRows
        subthreads={subthreads}
        activeSessionId={activeSessionId}
        doneIds={doneIds}
        now={now}
        title={title}
        nativeChildren={nativeChildren}
      />
    </div>
  );
}

export function SubthreadRows({
  subthreads,
  activeSessionId,
  doneIds,
  now,
  title,
  nativeChildren,
}: {
  subthreads?: ChatEntry[];
  activeSessionId?: string;
  doneIds: Set<string>;
  now: number;
  title: string;
  nativeChildren?: Map<string, ChatEntry[]>;
}) {
  if (!subthreads?.length) return null;
  return (
    <ul
      aria-label={`Sub-threads of ${title}`}
      className="relative mb-1 ml-4 grid grid-cols-1 pl-2.5 before:absolute before:inset-y-1 before:left-0 before:w-px before:bg-border"
    >
      {subthreads.map(({ session: sub, agent: subAgent }) => {
        const subActive = activeSessionId === sub.id;
        const subDone = doneIds.has(sub.id);
        const subTitle = sub.title || 'Sub-thread';
        return (
          <li key={sub.id}>
            <Link
              to="/a/$agentId"
              params={{ agentId: subAgent.id }}
              search={{ s: sub.id }}
              aria-current={subActive ? 'page' : undefined}
              title={subTitle}
              onPointerEnter={() =>
                void prefetchSessionHistory(sub.id, {
                  updatedAt: sub.updatedAt,
                })
              }
              onFocus={() =>
                void prefetchSessionHistory(sub.id, {
                  updatedAt: sub.updatedAt,
                })
              }
              onPointerDown={() =>
                void prefetchSessionHistory(sub.id, {
                  updatedAt: sub.updatedAt,
                })
              }
              className={cn(
                'flex h-6.5 items-center gap-1.5 rounded-lg pr-2.5 pl-2 text-xs text-muted-foreground transition-colors hover:bg-hover hover:text-foreground',
                subActive && 'bg-selected text-foreground',
              )}
            >
              <HarnessIcon
                harness={sub.harness || subAgent.harness}
                className="size-3 shrink-0"
              />
              <span className="min-w-0 flex-1 truncate">{subTitle}</span>
              {sub.running && sub.paused ? (
                <span
                  className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-warning"
                  title={`Paused: ${sub.paused.reason}`}
                >
                  <PauseCircle className="size-3" aria-hidden />
                  Paused
                </span>
              ) : sub.running && sub.retry ? (
                <span
                  className="flex shrink-0 items-center gap-0.5 text-2xs font-medium text-warning tabular-nums"
                  title={
                    sub.retry.reason
                      ? `Retrying (${sub.retry.attempt}/${sub.retry.maxAttempts}): ${sub.retry.reason}`
                      : `Retrying (${sub.retry.attempt}/${sub.retry.maxAttempts})`
                  }
                >
                  <RotateCw className="size-3 animate-spin" aria-hidden />
                  {sub.retry.attempt}/{sub.retry.maxAttempts}
                </span>
              ) : sub.running ? (
                <Loader2
                  role="img"
                  aria-label="running"
                  className="size-3 shrink-0 animate-spin text-info"
                />
              ) : sub.lastTurnFailed ? (
                <AlertCircle
                  role="img"
                  aria-label="failed"
                  className="size-3 shrink-0 text-destructive"
                />
              ) : subDone ? (
                <Check className="size-3 shrink-0 text-success" aria-hidden />
              ) : (
                <span className="shrink-0 text-2xs text-subtle-foreground tabular-nums">
                  {relTime(sub.updatedAt, now)}
                </span>
              )}
            </Link>
            <SubthreadRows
              subthreads={nativeChildren?.get(sub.id)}
              activeSessionId={activeSessionId}
              doneIds={doneIds}
              now={now}
              title={subTitle}
              nativeChildren={nativeChildren}
            />
          </li>
        );
      })}
    </ul>
  );
}

/** A settled thread: compact, with Unsettle on hover. */
export function SettledRow({
  chat: { session, agent },
  now,
  active,
  onUnsettle,
}: {
  chat: ChatEntry;
  now: number;
  active: boolean;
  onUnsettle?: () => void;
}) {
  const title = session.title || 'New thread';
  const hasDraft = useHasDraft(session.id);
  return (
    <div className="group relative">
      <Link
        to="/a/$agentId"
        params={{ agentId: agent.id }}
        search={{ s: session.id }}
        aria-current={active ? 'page' : undefined}
        title={[title, agent.name, session.git?.project, session.git?.branch]
          .filter(Boolean)
          .join(' · ')}
        className={cn(
          'flex h-7 items-center gap-2 rounded-lg px-2.5 transition-colors hover:bg-hover',
          active && 'bg-selected',
        )}
      >
        <AgentAvatar name={agent.name} state={agent.state} className="size-4" />
        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground group-hover:text-foreground">
          {title}
        </span>
        <span
          className={cn(
            'shrink-0 text-2xs text-subtle-foreground/60 tabular-nums',
            onUnsettle &&
              'group-focus-within:invisible group-hover:invisible [@media(hover:none)]:invisible',
          )}
        >
          {hasDraft ? (
            <span className="flex items-center gap-1 font-medium text-warning">
              <PenLine className="size-3" aria-hidden />
              Draft
            </span>
          ) : (
            relTime(session.updatedAt, now)
          )}
        </span>
      </Link>
      {onUnsettle && (
        <button
          type="button"
          onClick={onUnsettle}
          aria-label={`Unsettle thread ${title}`}
          title="Unsettle thread"
          className="absolute top-0.5 right-1 flex size-6 cursor-pointer items-center justify-center rounded-lg text-muted-foreground opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-selected hover:text-foreground focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
        >
          <Undo2 className="size-3.5" />
        </button>
      )}
    </div>
  );
}

/** Where a thread works: its repository, or for a project thread the
 * project and the thread's branch. */
export const gitOf = (s: ChatEntry['session']): SessionGit | undefined =>
  s.git ??
  (s.project && { project: s.project.name, branch: s.project.branch ?? '' });

export function SkeletonRows({ n, tall }: { n: number; tall?: boolean }) {
  return (
    <>
      {Array.from({ length: n }, (_, i) => (
        <li
          key={i}
          aria-hidden
          className={cn(
            'mx-2 my-1 animate-pulse rounded-lg bg-hover',
            tall ? 'h-9' : 'h-6',
          )}
        />
      ))}
    </>
  );
}
