import { expect, it } from 'bun:test';
import { buildSandboxedHtml } from './visualSandbox';

it('establishes the visual policy before any supplied document or fragment', () => {
  for (const html of [
    '<!-- <head> --><main>chart</main>',
    '<!doctype html><html><head><title>chart</title></head><body>chart</body></html>',
    '<main>chart</main>',
  ]) {
    const doc = buildSandboxedHtml(html, { frameId: 'visual', theme: 'dark' });
    expect(doc.endsWith(html)).toBe(true);
    const prefix = doc.slice(0, -html.length);
    expect(prefix).toContain('<meta http-equiv="Content-Security-Policy"');
    expect(prefix).toContain("connect-src 'none'");
  }
});
