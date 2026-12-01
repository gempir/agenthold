import { useState } from 'react';
import { structuredPatch } from 'diff';
import {
  Check,
  ChevronRight,
  Copy,
  FileText,
  Globe,
  Lightbulb,
  MoveRight,
  Pencil,
  Search,
  SquareTerminal,
  Trash2,
  Wrench,
  type LucideIcon,
} from 'lucide-react';
import type { ToolCall, ToolContent, ToolKind } from '@/lib/session';
import { cn } from '@/lib/utils';
import { McpAppCard } from '@/components/chat/McpAppCard';
import { ToolInputTooltip } from '@/components/chat/ToolInputTooltip';

const ICONS: Record<ToolKind, LucideIcon> = {
  read: FileText,
  edit: Pencil,
  delete: Trash2,
  move: MoveRight,
  search: Search,
  execute: SquareTerminal,
  think: Lightbulb,
  fetch: Globe,
  other: Wrench,
};

const STATUS_CLASSES = {
  pending: 'text-subtle-foreground',
  in_progress: 'text-subtle-foreground motion-safe:animate-pulse',
  completed: 'text-success/60',
  failed: 'text-destructive/60',
} satisfies Record<ToolCall['status'], string>;

export function DiffView({
  path,
  oldText,
  newText,
}: {
  path: string;
  oldText?: string | null;
  newText: string;
}) {
  const patch = structuredPatch(path, path, oldText ?? '', newText, '', '', {
    context: 3,
  });
  return (
    <div
      data-testid="diff"
      className="overflow-x-auto rounded-lg border bg-card/60 text-xs"
    >
      <div className="border-b border-divider px-3 py-1.5 font-mono text-2xs text-muted-foreground">
        {path}
      </div>
      {patch.hunks.length === 0 && (
        <div className="px-3 py-1 text-muted-foreground">No changes</div>
      )}
      {patch.hunks.map((h, i) => (
        <pre key={i} className="py-1 font-mono leading-snug">
          <div className="px-3 text-subtle-foreground">
            {`@@ -${h.oldStart},${h.oldLines} +${h.newStart},${h.newLines} @@`}
          </div>
          {h.lines.map((l, j) => (
            <div
              key={j}
              className={`px-3 whitespace-pre ${
                l[0] === '+'
                  ? 'bg-success-soft text-success'
                  : l[0] === '-'
                    ? 'bg-destructive-soft text-destructive'
                    : ''
              }`}
            >
              {l || ' '}
            </div>
          ))}
        </pre>
      ))}
    </div>
  );
}

function Content({ c }: { c: ToolContent }) {
  if (c.type === 'diff')
    return <DiffView path={c.path} oldText={c.oldText} newText={c.newText} />;
  if (c.type === 'terminal')
    return (
      <p className="text-xs text-muted-foreground">
        Terminal output ({c.terminalId})
      </p>
    );
  if (c.content?.text)
    return (
      <pre className="max-h-64 overflow-auto rounded-lg bg-terminal/60 p-2.5 font-mono text-2xs leading-relaxed whitespace-pre-wrap text-muted-foreground [[data-theme=light]_&]:bg-muted">
        {c.content.text}
      </pre>
    );
  return null;
}

/** The command, path or query a tool was called with, when the title doesn't already carry it. */
function toolDetail(tool: ToolCall): string {
  const input = tool.rawInput;
  if (!input || typeof input !== 'object') return '';
  const o = input as Record<string, unknown>;
  for (const k of [
    'command',
    'cmd',
    'file_path',
    'path',
    'pattern',
    'url',
    'query',
  ]) {
    let v = o[k];
    if (Array.isArray(v)) v = v.join(' ');
    if (typeof v === 'string' && v.trim()) {
      const d = v.replace(/\s+/g, ' ').trim();
      return tool.title.includes(d) ? '' : d;
    }
  }
  return '';
}

function formatDelay(seconds: number): string {
  if (seconds < 90) return `${Math.round(seconds)}s`;
  if (seconds < 90 * 60) return `${Math.round(seconds / 60)} min`;
  return `${Math.round((seconds / 3600) * 10) / 10} h`;
}

/** Extra context for the row's tooltip, such as why and when an agent wakes up again. */
function toolHint(tool: ToolCall): string {
  const input = tool.rawInput;
  if (!input || typeof input !== 'object') return '';
  const o = input as Record<string, unknown>;
  const parts: string[] = [];
  if (o.stop === true) parts.push('Stops the loop');
  else {
    // schedule_wakeup (agenthold) or ScheduleWakeup (Claude Code).
    const delay = o.delay_seconds ?? o.delaySeconds;
    if (typeof delay === 'number')
      parts.push(`Wakes up in ${formatDelay(delay)}`);
  }
  for (const k of ['reason', 'description']) {
    const v = o[k];
    if (typeof v === 'string' && v.trim()) {
      parts.push(v.replace(/\s+/g, ' ').trim());
      break;
    }
  }
  return parts.join(' · ');
}

/** The full, unabridged command of a shell tool call, for copying. */
function rawCommand(tool: ToolCall): string {
  const input = tool.rawInput;
  if (!input || typeof input !== 'object') return '';
  const o = input as Record<string, unknown>;
  for (const k of ['command', 'cmd']) {
    const v = o[k];
    if (Array.isArray(v)) return v.join(' ');
    if (typeof v === 'string' && v.trim()) return v;
  }
  return '';
}

function CopyCommandButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      aria-label={copied ? 'Copied' : 'Copy command'}
      title={copied ? 'Copied' : 'Copy command'}
      onClick={() => {
        void navigator.clipboard?.writeText(text).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        });
      }}
      className="ml-1 shrink-0 rounded p-1 text-subtle-foreground opacity-0 transition-opacity group-hover/row:opacity-100 hover:text-foreground focus-visible:opacity-100"
    >
      {copied ? (
        <Check className="size-3.5" aria-hidden />
      ) : (
        <Copy className="size-3.5" aria-hidden />
      )}
    </button>
  );
}

/** One tool call as a quiet one-line row that expands to its output. */
export function ToolCard({
  tool,
  sessionId,
  canUse = false,
  running = false,
}: {
  tool: ToolCall;
  sessionId?: string;
  canUse?: boolean;
  running?: boolean;
}) {
  const hasDiff = tool.content.some((c) => c.type === 'diff');
  const [open, setOpen] = useState(hasDiff);
  const Icon = ICONS[tool.toolKind] ?? Wrench;
  const isCommand = tool.toolKind === 'execute';
  // A diff already names its file; don't list it again as a location.
  const diffPaths = new Set(
    tool.content.flatMap((c) => (c.type === 'diff' ? [c.path] : [])),
  );
  const locations = tool.locations.filter((l) => !diffPaths.has(l.path));
  const detail = toolDetail(tool);
  const hint = toolHint(tool);
  const hasBody = tool.content.length > 0 || locations.length > 0;
  const command = isCommand ? rawCommand(tool) || detail || tool.title : '';
  return (
    <div className="min-w-0 text-sm" data-testid="tool-call">
      <ToolInputTooltip
        title={tool.title.replace(/\s+/g, ' ')}
        hint={hint}
        input={tool.rawInput}
        className="group/row -mx-1.5 flex min-w-0 items-center rounded-md px-1.5 transition-colors hover:bg-hover"
      >
        <button
          type="button"
          aria-expanded={hasBody ? open : undefined}
          disabled={!hasBody}
          onClick={() => setOpen((o) => !o)}
          className="group flex h-6 w-full min-w-0 flex-1 items-center gap-2 overflow-hidden rounded-md text-left text-xs text-subtle-foreground enabled:hover:text-foreground"
        >
          <Icon
            role="img"
            aria-label={tool.status.replace('_', ' ')}
            className={cn('size-3.5 shrink-0', STATUS_CLASSES[tool.status])}
          />
          <span className="min-w-0 truncate">
            <span className="text-muted-foreground group-enabled:group-hover:text-foreground">
              {tool.title.replace(/\s+/g, ' ')}
            </span>
            {detail && (
              <span className="ml-2 font-mono text-2xs text-subtle-foreground">
                {detail}
              </span>
            )}
          </span>
          {hasBody && (
            <ChevronRight
              className={`size-3.5 shrink-0 opacity-50 transition-[rotate,opacity] duration-300 ease-(--ease-spring) group-hover:opacity-100 ${open ? 'rotate-90' : ''}`}
              aria-hidden
            />
          )}
        </button>
        {command && <CopyCommandButton text={command} />}
      </ToolInputTooltip>
      {open && hasBody && (
        <div className="mt-1 mb-2 ml-5 grid gap-2">
          {locations.length > 0 && (
            <ul className="font-mono text-xs text-muted-foreground">
              {locations.map((l, i) => (
                <li key={i}>
                  {l.path}
                  {l.line != null ? `:${l.line}` : ''}
                </li>
              ))}
            </ul>
          )}
          {tool.content.map((c, i) => (
            <Content key={i} c={c} />
          ))}
        </div>
      )}
      {tool.mcpApp && (
        <McpAppCard
          app={tool.mcpApp}
          sessionId={sessionId ?? ''}
          canUse={canUse}
          running={running}
        />
      )}
    </div>
  );
}
