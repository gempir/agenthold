import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { parseServerMessage, terminalUrl } from '@/lib/terminal';
import { createXTerm, type XTermInstance } from '@/lib/xterm';
import { cn } from '@/lib/utils';

type Status =
  | { kind: 'connecting' }
  | { kind: 'status'; message: string }
  | { kind: 'live' }
  | { kind: 'ended'; text: string };

export function TerminalTab({
  agentId,
  auth,
  active = true,
  fill = false,
}: {
  agentId: string;
  auth?: string;
  active?: boolean;
  fill?: boolean;
}) {
  const host = useRef<HTMLDivElement>(null);
  const xtermRef = useRef<XTermInstance | null>(null);
  const activeRef = useRef(active);
  const [session, setSession] = useState(0);
  const [status, setStatus] = useState<Status>({ kind: 'connecting' });

  useEffect(() => {
    activeRef.current = active;
    if (!active) return;
    const xt = xtermRef.current;
    if (!xt) return;
    const id = requestAnimationFrame(() => {
      xt.fitIfVisible();
      if (xt.term.rows > 0) xt.term.refresh(0, xt.term.rows - 1);
      xt.focus();
    });
    return () => cancelAnimationFrame(id);
  }, [active]);

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    setStatus({ kind: 'connecting' });

    const xt = createXTerm(el, { fallbackBg: '#080808' });
    xtermRef.current = xt;
    const { term } = xt;

    const { cols: initialCols, rows: initialRows } = term;
    const ws = new WebSocket(
      terminalUrl(globalThis.location, agentId, initialCols, initialRows, auth),
    );
    ws.binaryType = 'arraybuffer';
    const enc = new TextEncoder();
    let closed = false;
    let live = false;
    const end = (text: string) => {
      live = false;
      setStatus({ kind: 'ended', text });
    };

    const sendSize = (cols: number, rows: number) => {
      if (ws.readyState === WebSocket.OPEN)
        ws.send(JSON.stringify({ type: 'resize', cols, rows }));
    };

    ws.onopen = () => {
      live = true;
      setStatus((s) => (s.kind === 'live' ? s : { kind: 'live' }));
      if (term.cols !== initialCols || term.rows !== initialRows)
        sendSize(term.cols, term.rows);
      if (activeRef.current) xt.focus();
    };
    ws.onmessage = (ev: MessageEvent) => {
      if (typeof ev.data === 'string') {
        const m = parseServerMessage(ev.data);
        if (!m) return;
        if (m.type === 'status') {
          live = false;
          setStatus({ kind: 'status', message: m.message });
        } else if (m.type === 'exit') {
          end(`Session ended (exit ${m.code})`);
        } else {
          end(m.message || 'Terminal error');
        }
      } else {
        term.write(new Uint8Array(ev.data as ArrayBuffer));
        if (!live) {
          live = true;
          setStatus((s) =>
            s.kind === 'live' || s.kind === 'ended' ? s : { kind: 'live' },
          );
        }
      }
    };
    ws.onclose = () =>
      setStatus((s) =>
        closed || s.kind === 'ended'
          ? s
          : { kind: 'ended', text: 'Disconnected' },
      );

    const data = term.onData((d) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(enc.encode(d));
    });
    const resize = term.onResize(({ cols, rows }) => sendSize(cols, rows));

    return () => {
      closed = true;
      xtermRef.current = null;
      data.dispose();
      resize.dispose();
      ws.close();
      xt.dispose();
    };
  }, [agentId, auth, session]);

  return (
    <div
      className={cn(
        fill
          ? 'flex min-h-0 min-w-0 flex-1 flex-col gap-2 p-2'
          : 'grid min-w-0 gap-2',
      )}
    >
      <div
        onClick={() => xtermRef.current?.focus()}
        className={cn(
          'min-w-0 overflow-hidden rounded-lg border border-border bg-terminal p-2',
          fill ? 'min-h-0 flex-1' : 'h-[60vh] min-h-[300px]',
        )}
      >
        <div ref={host} data-testid="terminal" className="h-full w-full" />
      </div>
      {status.kind !== 'live' && (
        <div className="flex shrink-0 items-center gap-3 px-1 text-sm text-muted-foreground">
          {status.kind === 'connecting' && <span>Connecting...</span>}
          {status.kind === 'status' && <span>{status.message}</span>}
          {status.kind === 'ended' && (
            <>
              <span role="status">{status.text}</span>
              <Button size="sm" onClick={() => setSession((s) => s + 1)}>
                Reconnect
              </Button>
            </>
          )}
        </div>
      )}
    </div>
  );
}
