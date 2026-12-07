export function terminalUrl(
  loc: { protocol: string; host: string },
  agentId: string,
  cols: number,
  rows: number,
  auth?: string,
): string {
  const scheme = loc.protocol === 'https:' ? 'wss' : 'ws';
  return `${scheme}://${loc.host}/api/v1/agents/${encodeURIComponent(agentId)}/terminal?cols=${cols}&rows=${rows}${auth ? `&auth=${encodeURIComponent(auth)}` : ''}`;
}

export function cliLoginTerminalUrl(
  loc: { protocol: string; host: string },
  toolId: string,
  cols: number,
  rows: number,
): string {
  const scheme = loc.protocol === 'https:' ? 'wss' : 'ws';
  return `${scheme}://${loc.host}/api/v1/me/clis/${encodeURIComponent(toolId)}/cli-login/terminal?cols=${cols}&rows=${rows}`;
}

export type ServerMessage =
  | { type: 'status'; message: string }
  | { type: 'exit'; code: number }
  | { type: 'error'; message: string };

/** Parses a server text frame; returns null for anything unrecognised. */
export function parseServerMessage(text: string): ServerMessage | null {
  try {
    const m: unknown = JSON.parse(text);
    if (!m || typeof m !== 'object') return null;
    const o = m as Record<string, unknown>;
    if (o.type === 'status' || o.type === 'error')
      return { type: o.type, message: String(o.message ?? '') };
    if (o.type === 'exit') return { type: 'exit', code: Number(o.code ?? 0) };
  } catch {
    // not JSON
  }
  return null;
}

export type CLILoginServerMessage =
  | { type: 'status'; message: string }
  | { type: 'url'; url: string }
  | { type: 'needs_callback'; needed: boolean }
  | { type: 'callback_result'; ok: boolean; message: string }
  | { type: 'completed'; label: string; message: string }
  | { type: 'exit'; code: number; message: string }
  | { type: 'error'; message: string };

/** Parses a server text frame from the CLI login terminal socket. */
export function parseCLILoginServerMessage(
  text: string,
): CLILoginServerMessage | null {
  try {
    const m: unknown = JSON.parse(text);
    if (!m || typeof m !== 'object') return null;
    const o = m as Record<string, unknown>;
    switch (o.type) {
      case 'status':
      case 'error':
        return { type: o.type, message: String(o.message ?? '') };
      case 'url':
        return typeof o.url === 'string' && o.url
          ? { type: 'url', url: o.url }
          : null;
      case 'needs_callback':
        return { type: 'needs_callback', needed: Boolean(o.needed) };
      case 'callback_result':
        return {
          type: 'callback_result',
          ok: Boolean(o.ok),
          message: String(o.message ?? ''),
        };
      case 'completed':
        return {
          type: 'completed',
          label: String(o.label ?? ''),
          message: String(o.message ?? ''),
        };
      case 'exit':
        return {
          type: 'exit',
          code: Number(o.code ?? 0),
          message: String(o.message ?? ''),
        };
      default:
        return null;
    }
  } catch {
    // not JSON
  }
  return null;
}
