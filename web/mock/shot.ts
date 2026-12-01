/**
 * Screenshots of the UI, e.g. with `bun run dev:mock` running:
 *
 *   bun run shot '/a/a1?s=s1'                        both themes, desktop
 *   bun run shot /new --size 390x844 --theme light   one theme, phone
 *   bun run shot '/a/a1?s=s1' --click '[aria-label="Thread details"]'
 *   bun run shot '/a/a1?s=s1' --hover '[data-testid=tool-call] >> nth=3'
 *
 * Saved to test-results/shots/ unless --out names a directory.
 */
import { parseArgs } from 'node:util';
import { chromium } from '@playwright/test';

const { values: opt, positionals } = parseArgs({
  allowPositionals: true,
  options: {
    size: { type: 'string', default: '1440x860' },
    theme: { type: 'string' },
    click: { type: 'string', multiple: true, default: [] },
    hover: { type: 'string' },
    out: { type: 'string', default: 'test-results/shots' },
    base: { type: 'string', default: 'http://localhost:5173' },
    wait: { type: 'string', default: '1200' },
  },
});
const [width, height] = opt.size.split('x').map(Number);
const phone = width < 768;
const browser = await chromium.launch();
for (const path of positionals.length ? positionals : ['/'])
  for (const theme of opt.theme ? [opt.theme] : ['dark', 'light']) {
    const context = await browser.newContext({
      viewport: { width, height },
      deviceScaleFactor: 2,
      isMobile: phone,
      hasTouch: phone,
    });
    const page = await context.newPage();
    page.on('pageerror', (e) => console.error(`${path}: ${e.message}`));
    await page.addInitScript(
      (t) => localStorage.setItem('agenthold.theme', t),
      theme,
    );
    await page.goto(new URL(path, opt.base).href);
    await page.waitForTimeout(Number(opt.wait));
    for (const selector of opt.click) {
      await page.locator(selector).first().click();
      await page.waitForTimeout(500);
    }
    if (opt.hover) {
      await page.locator(opt.hover).first().hover();
      await page.waitForTimeout(800);
    }
    const name = path.replace(/[^a-z0-9]+/gi, '-').replace(/^-|-$/g, '');
    const file = `${opt.out}/${name || 'home'}-${theme}-${opt.size}.png`;
    await page.screenshot({ path: file });
    console.log(file);
    await context.close();
  }
await browser.close();
