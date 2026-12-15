import { Profiler } from 'react';
import { act, render } from '@testing-library/react';
import { describe, expect, it } from 'bun:test';
import { stubGlobal } from '@/test-setup';
import { TerminalTab } from './TerminalTab';

class FakeWebSocket {
  static OPEN = 1;
  static instances: FakeWebSocket[] = [];
  url: string;
  binaryType = 'blob';
  readyState = FakeWebSocket.OPEN;
  sent: (string | Uint8Array)[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  send(data: string | Uint8Array) {
    this.sent.push(data);
  }

  close() {
    this.closed = true;
    this.readyState = 3;
  }
}

describe('TerminalTab', () => {
  it('connects without re-rendering on steady-state binary output', () => {
    FakeWebSocket.instances = [];
    stubGlobal('WebSocket', FakeWebSocket);

    let renders = 0;
    const { unmount } = render(
      <Profiler
        id="terminal"
        onRender={() => {
          renders++;
        }}
      >
        <TerminalTab agentId="ag_1" fill />
      </Profiler>,
    );
    expect(FakeWebSocket.instances).toHaveLength(1);
    const ws = FakeWebSocket.instances[0];
    expect(ws.url).toContain('/api/v1/agents/ag_1/terminal?');

    act(() => {
      ws.onopen?.();
    });
    const rendersAfterOpen = renders;

    const payload = new TextEncoder().encode('hello world\r\n').buffer;
    act(() => {
      for (let i = 0; i < 20; i++) {
        ws.onmessage?.(new MessageEvent('message', { data: payload }));
      }
    });

    expect(renders).toBe(rendersAfterOpen);
    unmount();
    expect(ws.closed).toBe(true);
  });
});
