import { useEffect, useRef, useState } from 'react';
import { FitAddon } from '@xterm/addon-fit';
import { Terminal } from '@xterm/xterm';
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ClipboardPaste,
  Copy,
  ExternalLink,
  Link2,
  Loader2,
  RotateCcw,
} from 'lucide-react';
import type { UserCLIStatus } from '@/api/queries';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import {
  cliLoginTerminalUrl,
  parseCLILoginServerMessage,
} from '@/lib/terminal';

type Status =
  | { kind: 'connecting' }
  | { kind: 'status'; message: string }
  | { kind: 'live' }
  | { kind: 'completed'; label: string; message: string }
  | { kind: 'ended'; message: string };

const NO_AUTOFILL = {
  autoComplete: 'off',
  autoCorrect: 'off',
  autoCapitalize: 'off',
  spellCheck: false,
  'data-bwignore': 'true',
  'data-1p-ignore': 'true',
  'data-lpignore': 'true',
  'data-form-type': 'other',
} as const;

function applyNoAutofill(el: HTMLElement) {
  const ta = el.querySelector('textarea');
  if (!ta) return;
  ta.setAttribute('autocomplete', 'off');
  ta.setAttribute('autocorrect', 'off');
  ta.setAttribute('autocapitalize', 'off');
  ta.setAttribute('spellcheck', 'false');
  ta.setAttribute('data-bwignore', 'true');
  ta.setAttribute('data-1p-ignore', 'true');
  ta.setAttribute('data-lpignore', 'true');
  ta.setAttribute('data-form-type', 'other');
}

function displayUrl(raw: string): string {
  try {
    const u = new URL(raw);
    const path = u.pathname === '/' ? '' : u.pathname;
    return `${u.host}${path}${u.search}`;
  } catch {
    return raw;
  }
}

export function CLILoginDialog({
  cli,
  open,
  onClose,
  onConnected,
}: {
  cli: UserCLIStatus;
  open: boolean;
  onClose: () => void;
  onConnected: () => Promise<void> | void;
}) {
  const [session, setSession] = useState(0);

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[92dvh] max-w-3xl gap-3 overflow-x-hidden overflow-y-auto p-4 sm:p-5">
        <DialogHeader className="min-w-0">
          <DialogTitle>Sign in to {cli.name}</DialogTitle>
          <DialogDescription>
            Answer prompts directly in the terminal below. Detected browser
            links appear above the terminal, and you can paste tokens with
            Cmd/Ctrl+V or the Paste button.
          </DialogDescription>
        </DialogHeader>

        {open && (
          <CLILoginSession
            key={`${cli.id}:${session}`}
            cli={cli}
            onClose={onClose}
            onConnected={onConnected}
            onRetry={() => setSession((s) => s + 1)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function CLILoginSession({
  cli,
  onClose,
  onConnected,
  onRetry,
}: {
  cli: UserCLIStatus;
  onClose: () => void;
  onConnected: () => Promise<void> | void;
  onRetry: () => void;
}) {
  const [hostEl, setHostEl] = useState<HTMLDivElement | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const onConnectedRef = useRef(onConnected);
  useEffect(() => {
    onConnectedRef.current = onConnected;
  }, [onConnected]);

  const [status, setStatus] = useState<Status>({ kind: 'connecting' });
  const [detectedUrl, setDetectedUrl] = useState<string | null>(null);
  const [copiedUrl, setCopiedUrl] = useState(false);
  const [pasteHint, setPasteHint] = useState<string | null>(null);

  const allowCallback =
    cli.callbackMode !== 'poll' && cli.callbackMode !== 'stdin';
  const [showCallback, setShowCallback] = useState(false);
  const [callbackInput, setCallbackInput] = useState('');
  const [callbackPending, setCallbackPending] = useState(false);
  const [callbackResult, setCallbackResult] = useState<{
    ok: boolean;
    message: string;
  } | null>(null);

  useEffect(() => {
    if (!hostEl) return;
    const el = hostEl;
    let closed = false;
    let settled = false;

    const bg = getComputedStyle(el.parentElement ?? el).backgroundColor;
    let term: Terminal | null = null;
    let fit: FitAddon | null = null;
    let dataSub: { dispose(): void } | undefined;
    let resizeSub: { dispose(): void } | undefined;
    try {
      term = new Terminal({
        cursorBlink: true,
        fontSize: 13,
        scrollback: 5000,
        fontFamily:
          'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
        theme: {
          background:
            bg && bg !== 'transparent' && bg !== 'rgba(0, 0, 0, 0)'
              ? bg
              : '#141416',
        },
      });
      fit = new FitAddon();
      term.loadAddon(fit);
      term.open(el);
      applyNoAutofill(el);
      try {
        fit.fit();
      } catch {
        // hidden or non-layout container (e.g. unit tests)
      }
      requestAnimationFrame(() => {
        if (closed) return;
        try {
          fit?.fit();
        } catch {
          // ignore
        }
      });
      void document.fonts?.ready?.then(() => {
        if (closed) return;
        try {
          fit?.fit();
        } catch {
          // ignore
        }
      });
      term.focus();
      termRef.current = term;

      const isMac =
        typeof navigator !== 'undefined' &&
        /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent);
      term.attachCustomKeyEventHandler((ev) => {
        if (ev.type !== 'keydown') return true;
        const key = ev.key.toLowerCase();
        // Let Ctrl+V paste natively on Linux/Windows instead of sending ^V.
        if (!isMac && ev.ctrlKey && !ev.shiftKey && !ev.altKey && key === 'v') {
          return false;
        }
        // Copy when text is selected; otherwise forward Ctrl+C (SIGINT).
        if (
          !isMac &&
          ev.ctrlKey &&
          !ev.shiftKey &&
          !ev.altKey &&
          key === 'c' &&
          term?.hasSelection()
        ) {
          void navigator.clipboard?.writeText(term.getSelection());
          term.clearSelection();
          return false;
        }
        return true;
      });
    } catch {
      // Headless DOM environments without canvas/layout support (unit tests).
      term = null;
      fit = null;
      termRef.current = null;
    }

    const cols = term?.cols || 80;
    const rows = term?.rows || 24;
    const ws = new WebSocket(
      cliLoginTerminalUrl(globalThis.location, cli.id, cols, rows),
    );
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    const enc = new TextEncoder();

    ws.onopen = () => {
      if (closed) return;
      setStatus((s) => (s.kind === 'connecting' ? { kind: 'live' } : s));
      term?.focus();
    };
    ws.onmessage = (ev: MessageEvent) => {
      if (closed) return;
      if (typeof ev.data === 'string') {
        const m = parseCLILoginServerMessage(ev.data);
        if (!m) return;
        switch (m.type) {
          case 'status':
            setStatus((s) =>
              s.kind === 'completed' || s.kind === 'ended'
                ? s
                : { kind: 'status', message: m.message },
            );
            break;
          case 'url':
            setDetectedUrl(m.url);
            setCopiedUrl(false);
            break;
          case 'needs_callback':
            if (m.needed) setShowCallback(true);
            break;
          case 'callback_result':
            setCallbackPending(false);
            setCallbackResult({ ok: m.ok, message: m.message });
            if (m.ok) {
              setCallbackInput('');
              term?.focus();
            }
            break;
          case 'completed':
            settled = true;
            setStatus({
              kind: 'completed',
              label: m.label,
              message: m.message || 'Signed in and credentials saved.',
            });
            void onConnectedRef.current();
            break;
          case 'exit':
            settled = true;
            setStatus({
              kind: 'ended',
              message: m.message || `CLI login exited with code ${m.code}`,
            });
            break;
          case 'error':
            settled = true;
            setStatus({
              kind: 'ended',
              message: m.message || 'CLI login failed.',
            });
            break;
        }
        return;
      }
      term?.write(new Uint8Array(ev.data as ArrayBuffer));
      setStatus((s) =>
        s.kind === 'completed' || s.kind === 'ended' ? s : { kind: 'live' },
      );
    };
    ws.onclose = () => {
      if (closed || settled) return;
      setStatus((s) =>
        s.kind === 'completed' || s.kind === 'ended'
          ? s
          : { kind: 'ended', message: 'Sign-in terminal disconnected.' },
      );
    };

    dataSub = term?.onData((d) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(enc.encode(d));
      }
    });
    resizeSub = term?.onResize(({ cols: c, rows: r }) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: c, rows: r }));
      }
    });
    let ro: ResizeObserver | undefined;
    if (fit && typeof ResizeObserver !== 'undefined') {
      const fitAddon = fit;
      ro = new ResizeObserver(() => {
        try {
          fitAddon.fit();
        } catch {
          // element hidden
        }
      });
      ro.observe(el);
    }

    return () => {
      closed = true;
      ro?.disconnect();
      dataSub?.dispose();
      resizeSub?.dispose();
      wsRef.current = null;
      termRef.current = null;
      ws.close();
      term?.dispose();
    };
  }, [cli.id, hostEl]);

  const isActive =
    status.kind === 'connecting' ||
    status.kind === 'status' ||
    status.kind === 'live';

  const handlePaste = async () => {
    setPasteHint(null);
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    try {
      if (!navigator.clipboard?.readText) {
        throw new Error('clipboard unavailable');
      }
      const text = await navigator.clipboard.readText();
      if (!text) {
        setPasteHint('Clipboard is empty.');
        termRef.current?.focus();
        return;
      }
      ws.send(new TextEncoder().encode(text));
      termRef.current?.focus();
    } catch {
      setPasteHint('Press Cmd+V or Ctrl+V inside the terminal to paste.');
      termRef.current?.focus();
    }
  };

  const submitCallback = () => {
    const url = callbackInput.trim();
    const ws = wsRef.current;
    if (!url || !ws || ws.readyState !== WebSocket.OPEN) return;
    setCallbackPending(true);
    setCallbackResult(null);
    ws.send(JSON.stringify({ type: 'callback', url }));
  };

  return (
    <>
      {detectedUrl && status.kind !== 'completed' && (
        <div className="materialize flex min-w-0 flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/50 px-3 py-2">
          <Button asChild size="sm">
            <a href={detectedUrl} target="_blank" rel="noopener noreferrer">
              Open sign-in link
              <ExternalLink className="size-3.5" aria-hidden />
            </a>
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => {
              void navigator.clipboard?.writeText(detectedUrl);
              setCopiedUrl(true);
              window.setTimeout(() => setCopiedUrl(false), 2000);
            }}
          >
            {copiedUrl ? (
              <Check className="size-3.5" aria-hidden />
            ) : (
              <Copy className="size-3.5" aria-hidden />
            )}
            {copiedUrl ? 'Copied' : 'Copy link'}
          </Button>
          <span
            className="min-w-0 basis-full truncate font-mono text-2xs text-muted-foreground sm:basis-0 sm:flex-1"
            title={detectedUrl}
          >
            {displayUrl(detectedUrl)}
          </span>
        </div>
      )}

      <div
        className="relative h-[46vh] min-h-[260px] max-h-[500px] min-w-0 overflow-hidden rounded-lg border border-border bg-terminal p-2.5"
        onClick={() => termRef.current?.focus()}
      >
        <div
          ref={setHostEl}
          data-testid="cli-login-terminal"
          className="h-full w-full"
        />
        {(status.kind === 'connecting' || status.kind === 'status') && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 flex items-center gap-2 bg-terminal/90 px-3 py-2 text-xs text-muted-foreground backdrop-blur-xs">
            <Loader2 className="size-3.5 shrink-0 animate-spin" aria-hidden />
            <span>
              {status.kind === 'connecting'
                ? 'Connecting to sandbox…'
                : status.message}
            </span>
          </div>
        )}
      </div>

      {allowCallback && isActive && showCallback && (
        <form
          className="grid min-w-0 gap-2 rounded-lg border border-border bg-muted/40 p-3"
          onSubmit={(e) => {
            e.preventDefault();
            submitCallback();
          }}
        >
          <div className="grid gap-0.5 text-xs">
            <label
              htmlFor={`cli-cb-${cli.id}`}
              className="font-medium text-foreground"
            >
              Deliver localhost callback URL
            </label>
            <span className="text-muted-foreground">
              If your browser redirected to a localhost page that failed to
              load, paste that full URL here.
            </span>
          </div>
          <div className="flex flex-wrap gap-2">
            <Input
              id={`cli-cb-${cli.id}`}
              name="local-redirect-url"
              type="text"
              inputMode="url"
              value={callbackInput}
              onChange={(e) => setCallbackInput(e.target.value)}
              placeholder="http://localhost:.../callback?code=..."
              className="min-w-0 flex-1 font-mono text-xs"
              {...NO_AUTOFILL}
            />
            <Button
              type="submit"
              size="sm"
              variant="outline"
              disabled={callbackPending || !callbackInput.trim()}
            >
              {callbackPending && (
                <Loader2 className="size-3.5 animate-spin" aria-hidden />
              )}
              Deliver
            </Button>
          </div>
          {callbackResult && (
            <p
              className={`text-xs ${callbackResult.ok ? 'text-success' : 'text-destructive'}`}
            >
              {callbackResult.message}
            </p>
          )}
        </form>
      )}

      {status.kind === 'completed' && (
        <div className="flex min-w-0 items-center gap-2 rounded-lg border border-success/30 bg-success/10 px-3 py-2.5 text-sm text-foreground">
          <CheckCircle2 className="size-4 shrink-0 text-success" aria-hidden />
          <span>
            {status.message} Credentials are saved encrypted and synced to your
            agents.
          </span>
        </div>
      )}

      {status.kind === 'ended' && (
        <div
          role="alert"
          className="flex min-w-0 items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2.5 text-sm text-foreground"
        >
          <AlertTriangle
            className="mt-0.5 size-4 shrink-0 text-destructive"
            aria-hidden
          />
          <span>{status.message}</span>
        </div>
      )}

      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 pt-0.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs text-muted-foreground">
          {status.kind === 'live' && (
            <>
              <span className="inline-flex items-center gap-1.5">
                <span
                  className="size-1.5 rounded-full bg-success"
                  aria-hidden
                />
                Interactive terminal ready
              </span>
              {allowCallback && !showCallback && (
                <button
                  type="button"
                  onClick={() => setShowCallback(true)}
                  className="inline-flex cursor-pointer items-center gap-1 text-muted-foreground underline underline-offset-4 hover:text-foreground"
                >
                  <Link2 className="size-3" aria-hidden />
                  Redirected to a localhost page?
                </button>
              )}
            </>
          )}
          {pasteHint && (
            <span className="text-muted-foreground">{pasteHint}</span>
          )}
        </div>

        <div className="ml-auto flex flex-wrap items-center gap-2">
          {status.kind === 'live' && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void handlePaste()}
            >
              <ClipboardPaste className="size-3.5" aria-hidden />
              Paste
            </Button>
          )}
          {isActive && (
            <Button type="button" size="sm" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
          )}
          {status.kind === 'ended' && (
            <>
              <Button type="button" size="sm" variant="ghost" onClick={onClose}>
                Close
              </Button>
              <Button type="button" size="sm" onClick={onRetry}>
                <RotateCcw className="size-3.5" aria-hidden />
                Try again
              </Button>
            </>
          )}
          {status.kind === 'completed' && (
            <Button type="button" size="sm" onClick={onClose}>
              Done
            </Button>
          )}
        </div>
      </div>
    </>
  );
}
