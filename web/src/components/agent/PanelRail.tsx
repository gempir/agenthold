import { useQuery } from '@tanstack/react-query';
import {
  Activity,
  FileDiff,
  Folder,
  GitBranch,
  Globe,
  LayoutGrid,
  SquareTerminal,
  type LucideIcon,
} from 'lucide-react';
import {
  exposuresQuery,
  servicesQuery,
  sessionsQuery,
  type Agent,
  type Session,
} from '@/api/queries';
import { useThreadDiff } from '@/components/agent/GitMeta';
import {
  isBuiltinTab,
  type BuiltinTab,
  type PanelTab,
} from '@/components/agent/panelTabs';
import type { Access } from '@/components/agent/sections';
import { cn } from '@/lib/utils';

const TABS: {
  id: BuiltinTab;
  label: string;
  hint: string;
  icon: LucideIcon;
  needsUse?: boolean;
}[] = [
  {
    id: 'overview',
    label: 'Overview',
    hint: 'the agent and its threads',
    icon: LayoutGrid,
  },
  { id: 'diff', label: 'Diff', hint: 'changes of this thread', icon: FileDiff },
  { id: 'files', label: 'Files', hint: 'the workspace files', icon: Folder },
  { id: 'git', label: 'Git', hint: 'branches and commits', icon: GitBranch },
  {
    id: 'preview',
    label: 'Preview',
    hint: 'the browser and served ports',
    icon: Globe,
  },
  {
    id: 'terminal',
    label: 'Terminal',
    hint: 'a shell on the machine',
    icon: SquareTerminal,
    needsUse: true,
  },
  {
    id: 'activity',
    label: 'Activity',
    hint: 'the live log of the agent',
    icon: Activity,
    needsUse: true,
  },
];

/** "1.2k" for counts too wide for the rail. */
const short = (n: number) =>
  n >= 10_000
    ? `${Math.round(n / 1000)}k`
    : n >= 1000
      ? `${(n / 1000).toFixed(1)}k`
      : String(n);

/**
 * The slim rail at the right edge of the agent page (wider screens): one
 * button per panel tab with what is live there (the thread's +/− lines, a
 * served preview, the agent at work). A button opens the panel on its tab;
 * while the panel is open the rail is its tab switcher, and the open tab's
 * button closes it.
 */
export function PanelRail({
  agent,
  session,
  access,
  panel,
  onPanel,
}: {
  agent: Agent;
  session?: Session;
  access: Access;
  panel?: PanelTab;
  onPanel: (p: PanelTab | undefined) => void;
}) {
  const live = agent.state === 'running';
  const diff = useThreadDiff(agent, session);
  const exposures = useQuery({ ...exposuresQuery(agent.id), enabled: live });
  const services = useQuery({ ...servicesQuery(agent.id), enabled: live });
  const sessions = useQuery(sessionsQuery(agent.id));
  const serving =
    (exposures.data?.exposures.length ?? 0) > 0 ||
    (services.data?.services ?? []).some((s) => s.status?.state === 'running');
  const working = (sessions.data ?? []).some((s) => s.running);
  const d = diff.data;
  const changed = !!d && d.files.length > 0;
  const active = panel && isBuiltinTab(panel) ? panel : undefined;
  return (
    <nav
      aria-label="Panel tabs"
      data-testid="panel-rail"
      className="relative hidden w-11 shrink-0 flex-col items-center gap-1 pt-[calc(0.5rem+var(--safe-top))] pr-(--safe-right) pb-2 md:z-40 md:flex xl:z-auto"
    >
      {TABS.filter((t) => !t.needsUse || access.canUse).map((t) => {
        const Icon = t.icon;
        const on = active === t.id;
        const badge =
          t.id === 'diff' && changed
            ? `, ${d.additions} added and ${d.deletions} removed lines`
            : t.id === 'preview' && serving
              ? ', serving'
              : t.id === 'activity' && working
                ? ', working'
                : '';
        return (
          <button
            key={t.id}
            type="button"
            aria-label={`${t.label}${badge}`}
            aria-pressed={on}
            title={on ? `Close the ${t.label} panel` : `${t.label}: ${t.hint}`}
            onClick={() => onPanel(on ? undefined : t.id)}
            className={cn(
              'pressable relative flex w-9 flex-col items-center justify-center gap-0.5 rounded-xl py-2 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
              on
                ? 'bg-selected text-foreground shadow-control'
                : 'text-muted-foreground hover:bg-hover hover:text-foreground',
            )}
          >
            <Icon className="size-4" aria-hidden />
            {t.id === 'diff' && changed && (
              <span
                aria-hidden
                className="flex flex-col items-center font-mono text-[10px] leading-[11px] font-medium tabular-nums"
              >
                <span className="text-success">+{short(d.additions)}</span>
                <span className="text-destructive">−{short(d.deletions)}</span>
              </span>
            )}
            {((t.id === 'preview' && serving) ||
              (t.id === 'activity' && working)) && (
              <span
                aria-hidden
                className={cn(
                  'absolute top-1.5 right-1.5 size-1.5 rounded-full',
                  t.id === 'preview'
                    ? 'bg-success'
                    : 'bg-info motion-safe:animate-pulse',
                )}
              />
            )}
          </button>
        );
      })}
    </nav>
  );
}
