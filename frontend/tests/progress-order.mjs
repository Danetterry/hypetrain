// Model two requests that sampled the same job but arrived out of order.
// Progress can legitimately start at zero on a new stage: it is NOT max(percent).
import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { preview } from 'vite';
import { chromium } from 'playwright';

let browser, server;
before(async () => {
  server = await preview({ preview: { host: '127.0.0.1', port: 0 } });
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(async () => { await browser?.close(); await server?.close(); });
const stage = (done, name = 'Сбор ленты') => ({ running: true, work: { stage: name, done, total: 100, unit: 'статей' } });
const deferred = () => { let resolve; const promise = new Promise(r => resolve = r); return { resolve, promise }; };

for (const held of ['stats', 'progress']) test('late /' + held + ' cannot rewind job progress', { timeout: 15000 }, async t => {
  const ctx = await browser.newContext({ viewport: { width: held === 'progress' ? 390 : 1440, height: 844 }, reducedMotion: 'reduce' });
  const p = await ctx.newPage();
  const started = deferred(), release = deferred(), delivered = deferred();
  t.after(async () => { release.resolve(); await ctx.close(); });
  let toHold = '', current = stage(10), startedAt = 0;
  await p.route('**/api/**', async r => {
    const key = new URL(r.request().url()).pathname.slice(5);
    const snapshot = current;
    const hold = toHold === key;
    if (hold) {
      toHold = ''; startedAt++; started.resolve(); await release.promise;
    }
    const data = { stats: { progress: snapshot }, progress: snapshot, articles: [], feeds: [],
      folders: { paths: [], revision: '1' }, settings: { ranking_mode: 'classic' } };
    await r.fulfill({ json: data[key] ?? {} }).catch(() => {});
    if (hold) delivered.resolve();
  });
  // Freeze only app timers: request order is controlled without an extra real-time poll.
  await p.clock.install({ time: new Date('2026-12-31T12:00:00Z') });
  await p.clock.pauseAt(new Date('2026-12-31T12:00:01Z'));
  await p.goto(server.resolvedUrls.local[0]);
  const bar = p.locator('.posts .job progress').first();
  await bar.waitFor();
  assert.equal(await bar.evaluate(el => el.value), 10);
  async function refresh() {
    const menu = p.getByRole('button', { name: 'Меню', exact: true });
    if (await menu.isVisible() && await menu.getAttribute('aria-expanded') !== 'true') await menu.click();
    await p.getByRole('button', { name: 'Обновить', exact: true }).click();
    if (await menu.isVisible()) await menu.click();
  }
  async function value(n) {
    await p.waitForFunction(n => document.querySelector('.posts .job progress')?.value === n, n,
      { timeout: 2500, polling: 35 });
  }
  toHold = held;
  if (held === 'stats') await refresh(); else await p.clock.runFor(1000);
  await started.promise;
  current = stage(75);
  if (held === 'stats') await p.clock.runFor(1000); else await refresh();
  await value(75);
  release.resolve();
  await delivered.promise;
  // Wait for the page to read/apply the body before asserting; app timers stay frozen.
  await p.clock.runFor(100);
  assert.equal(await bar.evaluate(el => el.value), 75);
  assert.equal(startedAt, 1);
  current = stage(0, 'Новый этап');
  await p.clock.runFor(1000);
  await value(0);
  assert.equal(await bar.getAttribute('aria-label'), 'Новый этап');
});
