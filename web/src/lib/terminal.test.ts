import { expect, it } from 'bun:test';
import {
  cliLoginTerminalUrl,
  parseCLILoginServerMessage,
  parseServerMessage,
  terminalUrl,
} from './terminal';

it('builds ws/wss urls', () => {
  expect(terminalUrl({ protocol: 'http:', host: 'h:1' }, 'a1', 80, 24)).toBe(
    'ws://h:1/api/v1/agents/a1/terminal?cols=80&rows=24',
  );
  expect(terminalUrl({ protocol: 'https:', host: 'h' }, 'a1', 1, 2)).toMatch(
    /^wss:\/\/h\//,
  );
  expect(
    cliLoginTerminalUrl({ protocol: 'https:', host: 'h' }, 'cli_1', 100, 30),
  ).toBe('wss://h/api/v1/me/clis/cli_1/cli-login/terminal?cols=100&rows=30');
});

it('appends the auth method', () => {
  expect(
    terminalUrl({ protocol: 'http:', host: 'h' }, 'a1', 1, 2, 'claude-login'),
  ).toMatch(/&auth=claude-login$/);
});

it('parses server messages', () => {
  expect(parseServerMessage('{"type":"exit","code":3}')).toEqual({
    type: 'exit',
    code: 3,
  });
  expect(parseServerMessage('{"type":"status","message":"waking"}')).toEqual({
    type: 'status',
    message: 'waking',
  });
  expect(parseServerMessage('nope')).toBeNull();
  expect(parseServerMessage('{"type":"x"}')).toBeNull();
});

it('parses cli login server messages', () => {
  expect(
    parseCLILoginServerMessage(
      '{"type":"url","url":"https://auth.atlassian.com/oauth/activate"}',
    ),
  ).toEqual({
    type: 'url',
    url: 'https://auth.atlassian.com/oauth/activate',
  });
  expect(
    parseCLILoginServerMessage('{"type":"needs_callback","needed":true}'),
  ).toEqual({ type: 'needs_callback', needed: true });
  expect(
    parseCLILoginServerMessage(
      '{"type":"callback_result","ok":true,"message":"Callback delivered."}',
    ),
  ).toEqual({
    type: 'callback_result',
    ok: true,
    message: 'Callback delivered.',
  });
  expect(
    parseCLILoginServerMessage(
      '{"type":"completed","label":"Signed in","message":"Connected."}',
    ),
  ).toEqual({
    type: 'completed',
    label: 'Signed in',
    message: 'Connected.',
  });
  expect(
    parseCLILoginServerMessage(
      '{"type":"exit","code":1,"message":"exited with code 1"}',
    ),
  ).toEqual({ type: 'exit', code: 1, message: 'exited with code 1' });
  expect(parseCLILoginServerMessage('{"type":"unknown"}')).toBeNull();
});
