import { GlobalRegistrator } from '@happy-dom/global-registrator';

GlobalRegistrator.register({ url: 'http://localhost:3000/' });

// Unit tests never talk to a live WebSocket server; a silent default prevents
// stray ECONNREFUSED sockets and reconnect timers when a test does not stub it.
class NoopWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  readonly CONNECTING = 0;
  readonly OPEN = 1;
  readonly CLOSING = 2;
  readonly CLOSED = 3;
  readyState = NoopWebSocket.CONNECTING;
  url: string;
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  constructor(url: string | URL) {
    this.url = String(url);
  }
  send() {}
  close() {
    this.readyState = NoopWebSocket.CLOSED;
  }
  addEventListener() {}
  removeEventListener() {}
}
Object.defineProperty(globalThis, 'WebSocket', {
  configurable: true,
  writable: true,
  value: NoopWebSocket,
});

// Happy-DOM logs a NotSupportedError stack trace whenever a component mounts
// an <iframe src="http..."> while iframe page loading is disabled.
const origConsoleError = console.error.bind(console);
console.error = (...args: unknown[]) => {
  const first = args[0];
  if (
    first instanceof Error &&
    first.name === 'NotSupportedError' &&
    first.message.includes('Iframe page loading is disabled')
  ) {
    return;
  }
  origConsoleError(...args);
};
