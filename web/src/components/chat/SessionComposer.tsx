import { AGENT_HOME } from '@/lib/files';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { ArrowUpRight, MessageSquare, X } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { ErrorText } from '@/components/Spinner';
import { useDraft } from '@/lib/drafts';
import {
  Composer,
  DEFAULT_COMPOSER_PLACEHOLDER,
  type ComposerSubmitOptions,
} from '@/components/chat/Composer';
import { parseSlashCommand } from '@/components/chat/ComposerMenu';
import { QueuedMessages } from '@/components/chat/QueuedMessages';
import { formatTokens } from '@/components/chat/ChatStatus';
import {
  toImagePayload,
  uploadFileAttachments,
  useAttachments,
  type Attachment,
  type FileAttachment,
} from '@/lib/attachments';
import {
  serializeComposerContext,
  useComposerContext,
  type ComposerContextChip,
} from '@/lib/composerContext';
import { pushStash } from '@/lib/composerStash';
import {
  sessionQueueQuery,
  type QueuedMessage,
  type Session,
} from '@/api/queries';
import {
  type ContextUsage,
  type HarnessCommand,
  type HarnessCommands,
} from '@/lib/session';
import { cn } from '@/lib/utils';

function UsagePill({ usage }: { usage: ContextUsage | null }) {
  if (!usage || (usage.used <= 0 && usage.size <= 0)) return null;
  const pct =
    usage.size > 0
      ? Math.min(100, Math.round((usage.used / usage.size) * 100))
      : null;
  const label =
    usage.size > 0
      ? `${formatTokens(usage.used)} / ${formatTokens(usage.size)}`
      : `${formatTokens(usage.used)} tokens`;
  return (
    <span
      title={
        pct !== null
          ? `Context window: ${usage.used.toLocaleString()} / ${usage.size.toLocaleString()} tokens (${pct}%)${pct >= 80 ? '. Nearly full: /compact summarizes earlier messages to free it.' : ''}`
          : `Tokens used: ${usage.used.toLocaleString()}`
      }
      className={cn(
        'shrink-0 tabular-nums text-xs text-muted-foreground',
        pct !== null && pct >= 80 && 'text-warning',
      )}
    >
      {label}
    </span>
  );
}

/** The text a /compact sends: the command itself when the harness compacts
 * natively, else a request to summarize (the best a harness without
 * compaction can do). */
function compactPrompt(note: string, native: boolean): string {
  if (native) return note ? `/compact ${note}` : '/compact';
  return note
    ? `Please summarize and compact the conversation context. Focus on: ${note}`
    : 'Please summarize and compact the conversation context so we can continue cleanly.';
}

/** The advertised commands, if they are from the harness the session runs on
 * now (a thread can switch harnesses). */
export function harnessCommands(
  c: HarnessCommands | null,
  harness?: string,
): HarnessCommand[] | undefined {
  if (!c) return undefined;
  if (c.harness && harness && c.harness !== harness) return undefined;
  return c.list;
}

export function SessionComposer({
  sessionId,
  agentId,
  agentName,
  cwd,
  running,
  sleeping,
  offline,
  meta,
  usage,
  queuedMessages,
  onQueueMutated,
  sentHistory,
  onSent,
  onTypingChange,
  commands,
}: {
  sessionId: string;
  agentId?: string;
  agentName?: string;
  cwd?: string;
  running: boolean;
  sleeping: boolean;
  offline: boolean;
  meta?: ReactNode;
  usage?: ContextUsage | null;
  /** Slash commands the harness advertises; /compact goes to it natively. */
  commands?: HarnessCommand[];
  queuedMessages: QueuedMessage[];
  onQueueMutated: () => void;
  sentHistory: string[];
  onSent: () => void;
  onTypingChange?: (typing: boolean) => void;
}) {
  const qc = useQueryClient();
  const [text, setText] = useDraft(sessionId);
  const typingTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const handleTextChange = (next: string) => {
    setText(next);
    if (!onTypingChange) return;
    clearTimeout(typingTimer.current);
    if (next.trim().length > 0) {
      onTypingChange(true);
      typingTimer.current = setTimeout(() => onTypingChange(false), 3000);
    } else {
      onTypingChange(false);
    }
  };
  useEffect(() => () => clearTimeout(typingTimer.current), []);
  const att = useAttachments(sessionId, agentId);
  const ctx = useComposerContext(sessionId);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<Error | null>(null);
  const [sideChat, setSideChat] = useState<Session | null>(null);
  const [commandNote, setCommandNote] = useState<string | null>(null);
  const path = { params: { path: { sessionId } } };

  const invalidateQueue = () => {
    onQueueMutated();
    return qc.invalidateQueries({
      queryKey: sessionQueueQuery(sessionId).queryKey,
    });
  };

  const send = useMutation({
    mutationFn: (v: { text: string; images: Attachment[] }) =>
      unwrap(
        api.POST('/sessions/{sessionId}/prompt', {
          ...path,
          body: {
            text: v.text,
            ...(v.images.length && { images: toImagePayload(v.images) }),
          },
        }),
      ),
    onSuccess: () => {
      setText('');
      att.clear();
      ctx.clear();
      onSent();
    },
  });

  const enqueue = useMutation({
    mutationFn: (v: { text: string; images: Attachment[]; steer: boolean }) =>
      unwrap(
        api.POST('/sessions/{sessionId}/queue', {
          ...path,
          body: {
            text: v.text,
            steer: v.steer,
            ...(v.images.length && { images: toImagePayload(v.images) }),
          },
        }),
      ),
    onSuccess: () => {
      setText('');
      att.clear();
      ctx.clear();
      void invalidateQueue();
      onSent();
    },
  });

  const sendQueuedNow = useMutation({
    mutationFn: (messageId: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/queue/{messageId}/send-now', {
          params: { path: { sessionId, messageId } },
        }),
      ),
    onSuccess: () => void invalidateQueue(),
  });

  const deleteQueued = useMutation({
    mutationFn: (messageId: string) =>
      unwrap(
        api.DELETE('/sessions/{sessionId}/queue/{messageId}', {
          params: { path: { sessionId, messageId } },
        }),
      ),
    onSuccess: () => void invalidateQueue(),
  });

  const startSide = useMutation({
    mutationFn: (question: string) =>
      unwrap(
        api.POST('/sessions/{sessionId}/side-chats', {
          ...path,
          body: {
            ...(question && {
              text: question,
              title: question.slice(0, 200),
            }),
          },
        }),
      ),
    onSuccess: (created) => {
      setText('');
      att.clear();
      ctx.clear();
      setSideChat(created);
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
  });

  const setPlanMode = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH('/sessions/{sessionId}/settings', {
          ...path,
          body: { permissionMode: 'plan' },
        }),
      ),
    onSuccess: () => {
      setCommandNote('Switched permission mode to Plan');
      if (agentId) {
        void qc.invalidateQueries({
          queryKey: ['agents', agentId, 'sessions'],
        });
      }
    },
  });

  const cancel = useMutation({
    mutationFn: () => unwrap(api.POST('/sessions/{sessionId}/cancel', path)),
  });

  const openModelPicker = () => {
    document
      .querySelector<HTMLButtonElement>('[data-model-picker-trigger="true"]')
      ?.click();
  };

  const nativeCompact = !!commands?.some((c) => c.name === 'compact');

  const handleSlashMenuPick = (command: string) => {
    setCommandNote(null);
    switch (command) {
      case 'clear':
        setText('');
        att.clear();
        ctx.clear();
        setUploadError(null);
        return;
      case 'model':
        openModelPicker();
        return;
      case 'plan':
        setPlanMode.mutate();
        return;
      case 'compact': {
        const promptText = compactPrompt('', nativeCompact);
        if (running) {
          enqueue.mutate({ text: promptText, images: [], steer: false });
        } else {
          send.mutate({ text: promptText, images: [] });
        }
        return;
      }
    }
  };

  const handleEditQueued = (msg: QueuedMessage) => {
    if (msg.images?.length && !att.restoreImages(msg.images)) return;
    if (text.trim()) pushStash(text, sessionId);
    setText(msg.text);
    deleteQueued.mutate(msg.id);
  };

  const handleEditLatestQueued = () => {
    const latest = queuedMessages[queuedMessages.length - 1];
    if (latest) handleEditQueued(latest);
  };

  const handleInlineLargePaste = (f: FileAttachment) => {
    if (!f.pasteText) return;
    setText(text ? `${text}\n${f.pasteText}` : f.pasteText);
    att.removeFile(f.id);
  };

  const handleSubmit = async (opts?: ComposerSubmitOptions) => {
    setUploadError(null);
    setCommandNote(null);
    const trimmed = text.trim();
    const slash = parseSlashCommand(trimmed);
    if (slash) {
      if (slash.command === 'clear') {
        handleSlashMenuPick('clear');
        return;
      }
      if (slash.command === 'model') {
        setText('');
        openModelPicker();
        return;
      }
      if (slash.command === 'plan') {
        setText('');
        setPlanMode.mutate();
        return;
      }
      if (slash.command === 'side' || slash.command === 'btw') {
        startSide.mutate(slash.question);
        return;
      }
    }

    let promptBody = trimmed;
    if (slash?.command === 'compact') {
      promptBody = compactPrompt(slash.note, nativeCompact);
    } else if (slash?.command === 'goal' && slash.criteria) {
      promptBody = `Goal: ${slash.criteria}\n\nWork thoroughly and verify all completion criteria before finishing.`;
    }

    let uploadedChips: ComposerContextChip[] = [];
    if (att.files.length > 0 && agentId) {
      setUploading(true);
      try {
        const uploaded = await uploadFileAttachments(agentId, att.files);
        uploadedChips = uploaded.map((u) => ({
          id: `uploaded:${u.id}`,
          kind: 'file',
          path: `${AGENT_HOME}/${u.path}`,
          label: u.name,
          size: u.size,
        }));
      } catch (e) {
        setUploadError(
          e instanceof Error ? e : new Error('Could not upload attachment'),
        );
        return;
      } finally {
        setUploading(false);
      }
    }

    const finalText = serializeComposerContext(
      [...ctx.chips, ...uploadedChips],
      promptBody,
    );
    if (!finalText && att.items.length === 0) return;

    const mode = opts?.mode ?? (running ? 'queue' : 'send');
    if (running || mode === 'queue' || mode === 'steer') {
      enqueue.mutate({
        text: finalText,
        images: att.items,
        steer: mode === 'steer',
      });
    } else {
      send.mutate({ text: finalText, images: att.items });
    }
  };

  const err =
    uploadError ??
    send.error ??
    enqueue.error ??
    sendQueuedNow.error ??
    deleteQueued.error ??
    startSide.error ??
    setPlanMode.error ??
    cancel.error;

  return (
    <div className="grid gap-2">
      <ErrorText error={err} />
      {commandNote && (
        <div
          role="status"
          className="flex items-center justify-between gap-2 rounded-xl border bg-card/80 px-3 py-1.5 text-xs text-muted-foreground"
        >
          <span>{commandNote}</span>
          <button
            type="button"
            aria-label="Dismiss notice"
            onClick={() => setCommandNote(null)}
            className="rounded p-0.5 hover:text-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>
      )}
      {sideChat && (
        <div
          role="status"
          data-testid="side-chat-banner"
          className="flex items-center justify-between gap-2 rounded-xl border bg-card/80 px-3 py-1.5 text-xs"
        >
          <span className="flex min-w-0 items-center gap-1.5 text-foreground">
            <MessageSquare
              className="size-3.5 shrink-0 text-info"
              aria-hidden
            />
            <span className="truncate">
              Side chat started: {sideChat.title || 'Side chat'}
            </span>
          </span>
          <div className="flex shrink-0 items-center gap-1.5">
            {sideChat.agentId && (
              <Link
                to="/a/$agentId"
                params={{ agentId: sideChat.agentId }}
                search={{ s: sideChat.id }}
                className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-0.5 font-medium text-foreground hover:bg-accent"
              >
                Open side chat
                <ArrowUpRight className="size-3" aria-hidden />
              </Link>
            )}
            <button
              type="button"
              aria-label="Dismiss side chat notice"
              onClick={() => setSideChat(null)}
              className="rounded p-0.5 text-muted-foreground hover:text-foreground"
            >
              <X className="size-3.5" />
            </button>
          </div>
        </div>
      )}
      <QueuedMessages
        messages={queuedMessages}
        busy={sendQueuedNow.isPending || deleteQueued.isPending}
        onSendNow={(id) => sendQueuedNow.mutate(id)}
        onEdit={handleEditQueued}
        onRemove={(id) => deleteQueued.mutate(id)}
      />
      <Composer
        value={text}
        onChange={handleTextChange}
        running={running}
        busy={
          uploading ||
          send.isPending ||
          enqueue.isPending ||
          startSide.isPending ||
          cancel.isPending
        }
        disabled={offline}
        agentId={agentId}
        agentName={agentName}
        cwd={cwd}
        sessionId={sessionId}
        attachments={att.items}
        fileAttachments={att.files}
        contextChips={ctx.chips}
        attachError={att.error}
        onAttach={att.add}
        onRemoveAttachment={att.remove}
        onRemoveFileAttachment={att.removeFile}
        onLargePaste={(pasted) => void att.addLargePaste(pasted)}
        onInlineLargePaste={handleInlineLargePaste}
        onAddContextChip={ctx.add}
        onRemoveContextChip={ctx.remove}
        onSlashCommand={handleSlashMenuPick}
        harnessCommands={commands}
        onEditLatestQueued={
          queuedMessages.length > 0 ? handleEditLatestQueued : undefined
        }
        sentHistory={sentHistory}
        onSubmit={(opts) => void handleSubmit(opts)}
        onStop={() => cancel.mutate()}
        meta={
          meta || usage ? (
            <div className="flex min-w-0 items-center gap-2">
              {meta}
              <UsagePill usage={usage ?? null} />
            </div>
          ) : undefined
        }
        placeholder={
          sleeping
            ? 'Send a message to wake the agent…'
            : DEFAULT_COMPOSER_PLACEHOLDER
        }
      />
    </div>
  );
}
