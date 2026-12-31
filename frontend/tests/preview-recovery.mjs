// A slow or failed feed check must not lose the draft or block another attempt.
import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { preview } from 'vite';
import { chromium } from 'playwright';

let server, browser;
before(async () => {
  server = await preview({ preview: { host: '127.0.0.1', port: 0 } });
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(async () => { await browser?.close(); await server?.close(); });
for (const width of [1440, 390]) {
  for (const scenario of ['cancel', 'retry']) test(width + 'px: preview ' + scenario, { timeout: 15000 }, async t => {
    const ctx = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: width < 500, reducedMotion: 'reduce' });
    t.after(() => ctx.close());
    const p = await ctx.newPage();
    p.setDefaultTimeout(3000);
    let release, requested;
    const started = new Promise(r => requested = r);
    const block = new Promise(r => release = r);
    t.after(release);
    const calls = [], errors = [];
    let writes = 0;
    p.on('pageerror', e => errors.push(e.message));
    await p.route('**/api/**', async r => {
      const key = new URL(r.request().url()).pathname.slice(5);
      if (key === 'feeds/preview') {
        calls.push(r.request().postDataJSON());
        if (calls.length === 1) {
          requested();
          if (scenario === 'retry') return r.fulfill({ status: 503, body: 'Временный сбой источника' });
          await block;
          // A cancelled Fetch can already have closed the route.
          return r.fulfill({ json: { title: 'Старый ответ', count: 1, items: [] } }).catch(() => {});
        }
        return r.fulfill({ json: { title: 'Рабочий источник', count: 1, items: [{ title: 'Свежая статья' }] } });
      }
      if (key === 'feeds' && r.request().method() !== 'GET') writes++;
      const fixtures = { articles: [], folders: { paths: [], revision: '1' }, feeds: [], settings: { ranking_mode: 'classic' } };
      return r.fulfill({ json: fixtures[key] ?? {} });
    });
    await p.goto(server.resolvedUrls.local[0] + '#add');
    await p.getByRole('button', { name: 'RSS / Atom', exact: true }).click();
    const address = p.getByRole('textbox', { name: 'Адрес ленты' });
    const name = p.getByRole('textbox', { name: 'Название фида' });
    await address.fill('https://example.test/slow');
    await name.fill('Мой черновик');
    await p.getByRole('button', { name: 'Проверить источник' }).click();
    await started;
    const panel = p.getByRole('complementary', { name: 'Предпросмотр фида' });
    if (scenario === 'cancel') {
      await panel.getByRole('button', { name: 'Отменить проверку' }).click();
      assert.equal(await address.inputValue(), 'https://example.test/slow');
      assert.equal(await name.inputValue(), 'Мой черновик');
      await address.fill('https://example.test/ready');
      await p.getByRole('button', { name: 'Проверить источник' }).click();
    } else {
      await panel.getByRole('alert').waitFor();
      await panel.getByRole('button', { name: 'Повторить проверку' }).click();
    }
    await panel.getByText('Свежая статья', { exact: true }).waitFor();
    release();
    assert.equal(calls.length, 2);
    assert.equal(calls[1].url, 'https://example.test/' + (scenario === 'cancel' ? 'ready' : 'slow'));
    assert.equal(calls[1].name, 'Мой черновик');
    assert.equal(writes, 0);
    assert.equal(await panel.getByRole('button', { name: 'Добавить в ленту' }).isEnabled(), true);
    assert.equal(await panel.getByText('Старый ответ').count(), 0);
    assert.deepEqual(errors, []);
  });
}

test('cancel closes both outstanding HTTP requests in auto mode without a save', async t => {
  const responses = new Map(), closed = new Set();
  let writes = 0;
  const http = await preview({ preview: { host: '127.0.0.1', port: 0 }, plugins: [{
    name: 'local-slow-api-fixture',
    configurePreviewServer({ middlewares }) {
      middlewares.use((req, res, next) => {
        const path = new URL(req.url, 'http://127.0.0.1').pathname;
        if (!path.startsWith('/api/')) return next();
        const key = path.slice(5);
        if (key === 'feeds' && req.method !== 'GET') writes++;
        if (key === 'feeds/preview' || key === 'resolve') {
          responses.set(key, res);
          res.on('close', () => { if (!res.writableEnded) closed.add(key); });
          return;
        }
        const data = { articles: [], folders: { paths: [], revision: '1' }, feeds: [], settings: { ranking_mode: 'classic' } };
        res.setHeader('Content-Type', 'application/json');
        res.end(JSON.stringify(data[key] ?? {}));
      });
    },
  }] });
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, reducedMotion: 'reduce' });
  t.after(async () => { for (const res of responses.values()) res.destroy(); await ctx.close(); await http.close(); });
  const p = await ctx.newPage();
  p.setDefaultTimeout(3500);
  await p.goto(http.resolvedUrls.local[0] + '#add');
  await p.getByRole('textbox', { name: 'Адрес сайта' }).fill('https://example.test/slow');
  await p.getByRole('button', { name: 'Проверить источник' }).click();
  async function waitUntil(predicate, label) {
    const deadline = Date.now() + 3500;
    while (!predicate() && Date.now() < deadline) await new Promise(r => setTimeout(r, 25));
    assert.ok(predicate(), label);
  }
  await waitUntil(() => responses.size === 2, 'both HTTP requests arrived');
  await p.getByRole('button', { name: 'Отменить проверку' }).click();
  await waitUntil(() => closed.size === 2, 'browser cancelled preview and route lookup');
  assert.equal(writes, 0);
});
