import { memo, useMemo, useState } from 'react';
import { structuredPatch } from 'diff';
import {
  Check,
  ChevronRight,
  Copy,
  FileText,
  Globe,
  Lightbulb,
  Loader2,
  MoveRight,
  Pencil,
  RotateCw,
  Search,
  SquareTerminal,
  Trash2,
  Wrench,
  type LucideIcon,
  type LucideProps,
} from 'lucide-react';
import { errorMessage } from '@/api/client';
import { missingFields, useFullTool } from '@/lib/fullEvent';
import type { ToolCall, ToolContent, ToolKind } from '@/lib/session';
import { cn } from '@/lib/utils';
import { McpAppCard } from '@/components/chat/McpAppCard';

function stringify(v: unknown): string {
  if (typeof v === 'string') return v;
  try {
    return JSON.stringify(v, null, 2) ?? String(v);
  } catch {
    return String(v);
  }
}

/** A tool call's input as `key: value` lines; nested values as indented JSON. */
export function formatToolInput(
  input: unknown,
): { key: string; value: string }[] {
  if (input == null) return [];
  if (typeof input !== 'object' || Array.isArray(input)) {
    const value = stringify(input);
    return value ? [{ key: '', value }] : [];
  }
  return Object.entries(input as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .map(([key, v]) => ({ key, value: stringify(v) }));
}

function extractTextBlocks(items: unknown[]): string | null {
  if (items.length === 0) return '';
  const texts: string[] = [];
  for (const item of items) {
    if (
      item &&
      typeof item === 'object' &&
      !Array.isArray(item) &&
      (item as Record<string, unknown>).type === 'text' &&
      typeof (item as Record<string, unknown>).text === 'string'
    ) {
      texts.push((item as { text: string }).text);
    } else {
      return null;
    }
  }
  const joined = texts.join('\n');
  return joined.trim() ? joined : '';
}

const MCP_APP_KEYS = new Set(['_meta', 'ui', 'ui_resource', 'resource']);
const DIFF_INPUT_KEYS = new Set([
  'file_path',
  'path',
  'old_string',
  'new_string',
  'oldText',
  'newText',
]);

/** Formats a tool call's raw output as readable text when structured content isn't present. */
export function formatToolOutput(output: unknown, hasMcpApp = false): string {
  if (output == null) return '';
  if (typeof output === 'string') return output.trim() ? output : '';
  if (Array.isArray(output)) {
    const blocks = extractTextBlocks(output);
    if (blocks !== null) return blocks;
    return stringify(output);
  }
  if (typeof output === 'object') {
    const obj = output as Record<string, unknown>;
    const keys = Object.keys(obj);
    if (keys.length === 0) return '';
    if (Array.isArray(obj.content)) {
      const blocks = extractTextBlocks(obj.content);
      if (blocks !== null) return blocks;
    }
    if (hasMcpApp && keys.every((k) => MCP_APP_KEYS.has(k))) return '';
    return stringify(output);
  }
  return stringify(output);
}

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

/** The icon for a tool call's kind. */
export function ToolKindIcon({
  kind,
  ...props
}: { kind: ToolKind } & LucideProps) {
  const Icon = ICONS[kind] ?? Wrench;
  return <Icon {...props} />;
}

const STATUS_CLASSES = {
  pending: 'text-subtle-foreground',
  in_progress: 'text-subtle-foreground motion-safe:animate-pulse',
  completed: 'text-success/60',
  failed: 'text-destructive/60',
} satisfies Record<ToolCall['status'], string>;

export const DiffView = memo(function DiffView({
  path,
  oldText,
  newText,
}: {
  path: string;
  oldText?: string | null;
  newText: string;
}) {
  const patch = useMemo(
    () =>
      structuredPatch(path, path, oldText ?? '', newText, '', '', {
        context: 3,
      }),
    [path, oldText, newText],
  );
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
});

function OutputContent({ c }: { c: ToolContent }) {
  if (c.type === 'terminal')
    return (
      <p className="text-xs text-muted-foreground">
        Terminal output ({c.terminalId})
      </p>
    );
  if (c.type === 'content' && c.content?.text)
    return (
      <pre className="max-h-64 overflow-auto overscroll-contain font-mono text-2xs leading-relaxed whitespace-pre-wrap break-words text-muted-foreground [overflow-wrap:anywhere]">
        {c.content.text}
      </pre>
    );
  return null;
}

/** Unwrap the single shell-quoted script in a Bash invocation for the summary row. */
function unwrapBashCommand(command: string): string {
  const prefix = '/bin/bash -lc ';
  if (!command.startsWith(prefix)) return command;

  const argument = command.slice(prefix.length);
  let script = '';
  let end = 0;
  for (const part of argument.matchAll(
    /"((?:[^"\\]|\\.)*)"|'([^']*)'|[\w./:@%+=-]+/gs,
  )) {
    if (part.index !== end) return command;
    script += part[1]?.replace(/\\(["\\$`])/g, '$1') ?? part[2] ?? part[0];
    end += part[0].length;
  }
  return end === argument.length && script.trim() ? script : command;
}

/** A tool call's one-line title and the command, path or query beside it. */
export function toolSummary(tool: ToolCall): { title: string; detail: string } {
  const title = (
    tool.toolKind === 'execute' ? unwrapBashCommand(tool.title) : tool.title
  ).replace(/\s+/g, ' ');
  return { title, detail: toolDetail(tool, title) };
}

/** The command, path or query a tool was called with, when the title doesn't already carry it. */
function toolDetail(tool: ToolCall, title: string): string {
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
      const text =
        tool.toolKind === 'execute' && (k === 'command' || k === 'cmd')
          ? unwrapBashCommand(v)
          : v;
      const detail = text.replace(/\s+/g, ' ').trim();
      return title.includes(detail) ? '' : detail;
    }
  }
  return '';
}

function formatDelay(seconds: number): string {
  if (seconds < 90) return `${Math.round(seconds)}s`;
  if (seconds < 90 * 60) return `${Math.round(seconds / 60)} min`;
  return `${Math.round((seconds / 3600) * 10) / 10} h`;
}

/** Extra context for the expanded details, such as why and when an agent wakes up again. */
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

function hasNonEmptyInput(input: unknown, hasDiff: boolean): boolean {
  if (input == null) return false;
  if (typeof input !== 'object' || Array.isArray(input)) {
    return typeof input === 'string' ? input.length > 0 : true;
  }
  for (const [key, v] of Object.entries(input as Record<string, unknown>)) {
    if (v === undefined) continue;
    if (hasDiff && DIFF_INPUT_KEYS.has(key)) continue;
    return true;
  }
  return false;
}

function hasNonEmptyOutput(output: unknown, hasMcpApp: boolean): boolean {
  if (output == null) return false;
  if (typeof output === 'string') return output.trim().length > 0;
  if (Array.isArray(output)) return output.length > 0;
  if (typeof output === 'object') {
    const obj = output as Record<string, unknown>;
    const keys = Object.keys(obj);
    if (keys.length === 0) return false;
    if (hasMcpApp && keys.every((k) => MCP_APP_KEYS.has(k))) return false;
    return true;
  }
  return true;
}

/** What an open card has to show. */
function toolBody(tool: ToolCall) {
  const diffs = tool.content.filter((c) => c.type === 'diff');
  const hasDiff = diffs.length > 0;
  // A diff already names its file and shows the change; don't repeat those fields.
  const diffPaths = new Set(diffs.map((c) => c.path));
  const locations = tool.locations.filter((l) => !diffPaths.has(l.path));
  const hint = toolHint(tool);
  const hasInput = hasNonEmptyInput(tool.rawInput, hasDiff) || Boolean(hint);
  const outputContents = tool.content.filter(
    (c) =>
      c.type === 'terminal' || Boolean(c.type === 'content' && c.content?.text),
  );
  const hasOutput =
    outputContents.length > 0 ||
    (tool.content.length === 0 &&
      hasNonEmptyOutput(tool.rawOutput, Boolean(tool.mcpApp)));
  const hasBody = hasInput || hasOutput || hasDiff || locations.length > 0;
  return {
    diffContents: diffs,
    hasDiff,
    locations,
    hint,
    hasInput,
    outputContents,
    hasOutput,
    hasBody,
  };
}

/** An open card's locations, input, output and diffs. */
function ToolDetails({ tool }: { tool: ToolCall }) {
  const {
    diffContents,
    hasDiff,
    locations,
    hint,
    hasInput,
    outputContents,
    hasOutput,
  } = useMemo(() => toolBody(tool), [tool]);
  const visibleInputFields = useMemo(() => {
    if (!hasInput) return [];
    const inputFields = formatToolInput(tool.rawInput);
    return hasDiff
      ? inputFields.filter((f) => !DIFF_INPUT_KEYS.has(f.key))
      : inputFields;
  }, [hasInput, tool.rawInput, hasDiff]);
  const rawOutputText = useMemo(() => {
    if (tool.content.length > 0) return '';
    return formatToolOutput(tool.rawOutput, Boolean(tool.mcpApp));
  }, [tool.content.length, tool.rawOutput, tool.mcpApp]);
  return (
    <>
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
      {(hasInput || hasOutput) && (
        <div className="divide-y divide-divider overflow-hidden rounded-lg border bg-card/60">
          {hasInput && (
            <div
              data-testid="tool-input"
              className="grid min-w-0 gap-1.5 px-3 py-2"
            >
              <div className="text-2xs font-medium text-subtle-foreground">
                Input
              </div>
              {hint && (
                <div className="text-xs text-muted-foreground">{hint}</div>
              )}
              {visibleInputFields.length > 0 && (
                <dl className="grid max-h-64 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 overflow-auto overscroll-contain font-mono text-2xs leading-relaxed">
                  {visibleInputFields.map((f, i) =>
                    f.key ? (
                      <div key={i} className="contents">
                        <dt className="text-subtle-foreground">{f.key}</dt>
                        <dd className="whitespace-pre-wrap break-words text-muted-foreground [overflow-wrap:anywhere]">
                          {f.value}
                        </dd>
                      </div>
                    ) : (
                      <dd
                        key={i}
                        className="col-span-2 whitespace-pre-wrap break-words text-muted-foreground [overflow-wrap:anywhere]"
                      >
                        {f.value}
                      </dd>
                    ),
                  )}
                </dl>
              )}
            </div>
          )}
          {hasOutput && (
            <div
              data-testid="tool-output"
              className="grid min-w-0 gap-1.5 bg-terminal/40 px-3 py-2 [[data-theme=light]_&]:bg-muted/50"
            >
              <div className="text-2xs font-medium text-subtle-foreground">
                Output
              </div>
              <div className="grid min-w-0 gap-2">
                {outputContents.map((c, i) => (
                  <OutputContent key={i} c={c} />
                ))}
                {outputContents.length === 0 && rawOutputText && (
                  <pre className="max-h-64 overflow-auto overscroll-contain font-mono text-2xs leading-relaxed whitespace-pre-wrap break-words text-muted-foreground [overflow-wrap:anywhere]">
                    {rawOutputText}
                  </pre>
                )}
              </div>
            </div>
          )}
        </div>
      )}
      {diffContents.map((c, i) => (
        <DiffView
          key={i}
          path={c.path}
          oldText={c.oldText}
          newText={c.newText}
        />
      ))}
    </>
  );
}

/** An open card whose long fields were cut from the page: loads them first. */
function TruncatedToolDetails({
  tool,
  sessionId,
}: {
  tool: ToolCall;
  sessionId: string;
}) {
  const full = useFullTool(sessionId, tool);
  return (
    <>
      <ToolDetails tool={full.tool} />
      {full.tool.truncated &&
        (full.error ? (
          <div
            role="alert"
            className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-destructive/30 bg-destructive-soft px-3 py-2 text-xs text-destructive"
          >
            <span className="min-w-0">
              Couldn’t load the full details. {errorMessage(full.error)}
            </span>
            <button
              type="button"
              onClick={full.retry}
              className="flex items-center gap-1 rounded font-medium underline-offset-2 hover:underline"
            >
              <RotateCw className="size-3" aria-hidden />
              Retry
            </button>
          </div>
        ) : (
          <p
            role="status"
            className="flex items-center gap-2 rounded-lg border bg-card/60 px-3 py-2 text-xs text-muted-foreground"
          >
            <Loader2 className="size-3 animate-spin" aria-hidden />
            Loading details…
          </p>
        ))}
    </>
  );
}

/** One tool call as a quiet one-line row that expands to its input and output. */
export const ToolCard = memo(function ToolCard({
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
  const { hasDiff, hasBody: hasLoadedBody } = useMemo(
    () => toolBody(tool),
    [tool],
  );
  const truncated = missingFields(tool).length > 0;
  const hasBody = hasLoadedBody || truncated;
  const [open, setOpen] = useState(hasDiff);
  const Icon = ICONS[tool.toolKind] ?? Wrench;
  const isCommand = tool.toolKind === 'execute';
  const { title, detail } = toolSummary(tool);
  const command = isCommand ? rawCommand(tool) || detail || tool.title : '';
  return (
    <div className="min-w-0 text-sm" data-testid="tool-call">
      <div className="group/row -mx-1.5 flex min-w-0 items-center rounded-md px-1.5 transition-colors hover:bg-hover">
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
              {title}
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
      </div>
      {open && hasBody && (
        <div
          className="mt-1 mb-2 ml-5 grid min-w-0 gap-2"
          data-testid="tool-details"
        >
          {truncated ? (
            <TruncatedToolDetails tool={tool} sessionId={sessionId ?? ''} />
          ) : (
            <ToolDetails tool={tool} />
          )}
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
});
