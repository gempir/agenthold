import { useEffect, useRef, useState } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { parseServerMessage, terminalUrl } from '@/lib/terminal';

type Status =
  | { kind: 'connecting' }
  | { kind: 'status'; message: string }
  | { kind: 'live' }
  | { kind: 'ended'; text: string };

export function TerminalTab({
  agentId,
  auth,
  fillDesktop,
}: {
  agentId: string;
  auth?: string;
  fillDesktop?: boolean;
}) {
  const host = useRef<HTMLDivElement>(null);
  const [session, setSession] = useState(0);
  const [status, setStatus] = useState<Status>({ kind: 'connecting' });

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    setStatus({ kind: 'connecting' });
    const bg = getComputedStyle(el.parentElement ?? el).backgroundColor;
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: 'ui-monospace, Menlo, Consolas, monospace',
      theme: {
        background:
          bg && bg !== 'transparent' && bg !== 'rgba(0, 0, 0, 0)'
            ? bg
            : '#080808',
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    fit.fit();

    const { cols: initialCols, rows: initialRows } = term;
    const ws = new WebSocket(
      terminalUrl(globalThis.location, agentId, initialCols, initialRows, auth),
    );
    ws.binaryType = 'arraybuffer';
    const enc = new TextEncoder();
    let closed = false;
    const end = (text: string) => setStatus({ kind: 'ended', text });

    const sendSize = (cols: number, rows: number) => {
      if (ws.readyState === WebSocket.OPEN)
        ws.send(JSON.stringify({ type: 'resize', cols, rows }));
    };

    ws.onopen = () => {
      setStatus({ kind: 'live' });
      if (term.cols !== initialCols || term.rows !== initialRows)
        sendSize(term.cols, term.rows);
    };
    ws.onmessage = (ev: MessageEvent) => {
      if (typeof ev.data === 'string') {
        const m = parseServerMessage(ev.data);
        if (!m) return;
        if (m.type === 'status')
          setStatus({ kind: 'status', message: m.message });
        else if (m.type === 'exit') end(`Session ended (exit ${m.code})`);
        else end(m.message || 'Terminal error');
      } else {
        term.write(new Uint8Array(ev.data as ArrayBuffer));
        setStatus((s) => (s.kind === 'ended' ? s : { kind: 'live' }));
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
    const ro = new ResizeObserver(() => {
      try {
        fit.fit();
      } catch {
        // element hidden
      }
    });
    ro.observe(el);

    return () => {
      closed = true;
      ro.disconnect();
      data.dispose();
      resize.dispose();
      ws.close();
      term.dispose();
    };
  }, [agentId, auth, session]);

  return (
    <div
      className={cn(
        'grid min-w-0 gap-2',
        fillDesktop && 'xl:flex xl:min-h-0 xl:flex-1 xl:flex-col',
      )}
    >
      <div
        className={cn(
          'h-[60vh] min-h-[300px] min-w-0 overflow-hidden rounded-lg border border-border bg-terminal p-2',
          fillDesktop && 'xl:h-auto xl:min-h-0 xl:flex-1',
        )}
      >
        <div ref={host} data-testid="terminal" className="h-full w-full" />
      </div>
      <div className="flex shrink-0 items-center gap-3 text-sm text-muted-foreground">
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
    </div>
  );
}
