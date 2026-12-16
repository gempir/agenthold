import { useId } from 'react';
import { useQuery } from '@tanstack/react-query';
import * as Menu from '@radix-ui/react-dropdown-menu';
import {
  Check,
  ChevronDown,
  Cpu,
  HardDrive,
  MemoryStick,
  Plus,
} from 'lucide-react';
import { meQuery, type Agent } from '@/api/queries';
import { AgentAvatar } from '@/components/AgentAvatar';
import { cn } from '@/lib/utils';

function diskSize(agent: Agent) {
  if (agent.diskGb != null) return agent.diskGb + ' GiB';
  const usage = agent.diskUsage;
  if (usage?.homeTotalBytes && usage.rootTotalBytes) {
    const gib = (usage.homeTotalBytes + usage.rootTotalBytes) / 1024 ** 3;
    return Number(gib.toFixed(1)) + ' GiB';
  }
  return 'Node default';
}

function AgentChoice({ agent, myId }: { agent: Agent; myId?: string }) {
  const memory =
    agent.memoryMb % 1024 === 0
      ? agent.memoryMb / 1024 + ' GiB'
      : agent.memoryMb + ' MiB';
  const disk = diskSize(agent);
  const shared = myId ? agent.owner.id !== myId : agent.role === 'shared';
  return (
    <>
      <AgentAvatar agentId={agent.id} name={agent.name} state={agent.state} />
      <span className="grid min-w-0 flex-1 gap-0.5">
        <span className="flex min-w-0 items-center gap-2">
          <span className="truncate font-medium">{agent.name}</span>
          {agent.isTemplate && (
            <span className="text-2xs text-muted-foreground">Template</span>
          )}
          {(shared || agent.team) && (
            <span className="truncate text-2xs text-muted-foreground">
              {agent.team?.name ?? `Shared by ${agent.owner.name}`}
            </span>
          )}
        </span>
        <span className="flex flex-wrap gap-x-2 gap-y-0.5 text-2xs text-muted-foreground tabular-nums">
          <span className="inline-flex items-center gap-1" title="CPUs">
            <Cpu aria-hidden className="size-3" />
            {agent.cpus}
            <span className="sr-only"> CPUs</span>
          </span>
          <span className="inline-flex items-center gap-1" title="Memory">
            <MemoryStick aria-hidden className="size-3" />
            {memory}
            <span className="sr-only"> memory</span>
          </span>
          <span className="inline-flex items-center gap-1" title="Disk">
            <HardDrive aria-hidden className="size-3" />
            {disk}
            <span className="sr-only"> disk</span>
          </span>
        </span>
      </span>
    </>
  );
}

const row =
  'flex cursor-pointer items-center gap-2 rounded-lg px-2 py-2 text-sm outline-none data-highlighted:bg-selected';

/** A controlled agent choice. Callers supply only agents eligible for this action. */
export function AgentPicker({
  agents,
  value,
  onChange,
  label = 'Agent',
  emptyLabel,
  disabled,
  onCreate,
  compact = false,
}: {
  agents: readonly Agent[];
  value: string;
  onChange: (id: string) => void;
  label?: string;
  emptyLabel?: string;
  disabled?: boolean;
  onCreate?: () => void;
  compact?: boolean;
}) {
  const myId = useQuery(meQuery).data?.user.id;
  const selected = agents.find((a) => a.id === value);
  const description = useId();
  const placeholder = value
    ? 'Agent unavailable'
    : (emptyLabel ?? 'Choose an agent…');
  return (
    <Menu.Root>
      <Menu.Trigger
        type="button"
        aria-label={label}
        aria-describedby={description}
        disabled={disabled || (!agents.length && !onCreate && !emptyLabel)}
        className={cn(
          'inline-flex max-w-full min-w-0 cursor-pointer items-center text-left focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default',
          // Compact sits in a composer's footer next to the model picker:
          // one line, the same height and look as that trigger.
          compact
            ? 'gap-1.5 rounded-md px-1.5 py-1 hover:bg-accent hover:text-foreground disabled:opacity-60'
            : 'min-h-8 gap-2 rounded-lg border border-input bg-hover px-2.5 py-1.5 text-sm text-foreground hover:bg-selected',
        )}
      >
        <span
          id={description}
          className={cn(
            'flex min-w-0 flex-1 items-center',
            compact ? 'gap-1.5' : 'gap-2',
          )}
        >
          {selected ? (
            compact ? (
              <>
                <AgentAvatar
                  agentId={selected.id}
                  name={selected.name}
                  state={selected.state}
                  className="size-4"
                />
                <span className="truncate">{selected.name}</span>
              </>
            ) : (
              <AgentChoice agent={selected} myId={myId} />
            )
          ) : (
            placeholder
          )}
        </span>
        <ChevronDown
          aria-hidden
          className={cn(
            'shrink-0',
            compact ? 'size-3 opacity-70' : 'size-3.5 text-muted-foreground',
          )}
        />
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content
          side={compact ? 'top' : 'bottom'}
          align="start"
          sideOffset={5}
          collisionPadding={10}
          className="material materialize z-[70] flex flex-col max-h-[min(26rem,var(--radix-dropdown-menu-content-available-height))] w-[max(19rem,var(--radix-dropdown-menu-trigger-width))] max-w-[calc(100vw-1.25rem)] overflow-hidden rounded-xl border border-border p-1 text-popover-foreground"
        >
          <Menu.RadioGroup
            className="min-h-0 overflow-y-auto overscroll-contain"
            value={value}
            onValueChange={onChange}
          >
            {emptyLabel && (
              <Menu.RadioItem className={row} value="">
                <span className="flex-1">{emptyLabel}</span>
                <Menu.ItemIndicator>
                  <Check className="size-4" />
                </Menu.ItemIndicator>
              </Menu.RadioItem>
            )}
            {agents.map((agent) => (
              <Menu.RadioItem
                className={row}
                key={agent.id}
                value={agent.id}
                textValue={agent.name}
              >
                <AgentChoice agent={agent} myId={myId} />
                <Menu.ItemIndicator>
                  <Check className="size-4" />
                </Menu.ItemIndicator>
              </Menu.RadioItem>
            ))}
          </Menu.RadioGroup>
          {onCreate && (
            <>
              <Menu.Separator className="my-1 h-px shrink-0 bg-divider" />
              <Menu.Item className={cn(row, 'shrink-0')} onSelect={onCreate}>
                <Plus className="size-4" />
                New agent
              </Menu.Item>
            </>
          )}
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}
