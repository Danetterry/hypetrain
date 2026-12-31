// A route can be superseded or a story removed while browsing. Use real
// navigation, fixed browser time and controlled replies; never wait for polling.
import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { chromium } from 'playwright';
import { preview } from 'vite';
let browser, server;
before(async () => {
  server = await preview({ preview: { host: '127.0.0.1', port: 0 } });
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(async () => { await browser?.close(); await server?.close(); });
const story = (id, title) => ({ id, feed_id: 9, feed: 'Пример', title, published_at: '2026-12-31T09:00:00Z' });
const first = story(1, 'Первая статья'), second = story(2, 'Вторая статья');
const found = story(3, 'Найденная статья'), scoped = story(4, 'Только в источнике');
const gate = () => { let release; const promise = new Promise(r => release = r); return { promise, release }; };

async function setup(t, width) {
  const ctx = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: width === 390, reducedMotion: 'reduce' });
  const p = await ctx.newPage();
  const held = gate(), started = gate();
  t.after(async () => { held.release(); await ctx.close(); });
  p.setDefaultTimeout(2400);
  const state = { hold: false, gone: false, failAll: 0, query: 0, feed: 0, all: 0, stats: 0, detail2: 0 };
  const errors = []; p.on('pageerror', e => errors.push(e.message));
  await p.route('**/api/**', async route => {
    const url = new URL(route.request().url()), key = url.pathname.slice(5);
    if (key === 'articles') {
      if (url.searchParams.has('q')) { state.query++; return route.fulfill({ json: [found] }); }
      if (url.searchParams.has('feed_id')) {
        state.feed++;
        if (state.hold) { state.hold = false; started.release(); await held.promise; }
        return route.fulfill({ json: [scoped] }).catch(() => {});
      }
      state.all++;
      if (state.failAll > 0) {
        state.failAll--;
        return route.fulfill({ status: 503, body: 'Список временно недоступен' });
      }
      return route.fulfill({ json: state.gone ? [first] : [first, second] });
    }
    if (/^articles\/[1-4]$/.test(key)) {
      const id = Number(key.split('/')[1]);
      if (id === 2) {
        state.detail2++;
        if (state.gone) return route.fulfill({ status: 404, body: '404 page not found' });
      }
      const a = [first, second, found, scoped][id - 1];
      return route.fulfill({ json: { article: a, item: { content_text: a.title + ' · текст' } } });
    }
    if (key === 'stats') state.stats++;
    const data = { stats: {}, settings: { ranking_mode: 'classic' }, feeds: [{ id: 9, title: 'Пример', route: '/test', articles: 2 }], folders: { paths: [], revision: '1' } };
    return route.fulfill({ json: data[key] ?? {} });
  });
  await p.clock.install({ time: new Date('2026-12-31T12:00:00Z') });
  await p.clock.pauseAt(new Date('2026-12-31T12:00:01Z'));
  await p.goto(server.resolvedUrls.local[0]);
  await p.locator('[data-post-id="2"]').waitFor();
  await p.clock.runFor(30);
  await p.waitForLoadState('networkidle'); // let the initial slate settle before simulating an external removal
  return { p, state, errors, held, started };
}
async function nav(p, action) {
  const menu = p.getByRole('button', { name: 'Меню', exact: true });
  if (await menu.isVisible() && await menu.getAttribute('aria-expanded') !== 'true') await menu.click();
  await action();
}

test('returning to a search cancelled before its debounce fires fetches it immediately', async t => {
  const { p, state, errors } = await setup(t, 1440);
  await p.getByRole('searchbox').fill('нужное');
  await nav(p, () => p.getByRole('navigation').getByRole('button', { name: 'Настройки', exact: true }).click());
  await p.locator('#cfg').waitFor();
  assert.equal(state.query, 0);
  await p.keyboard.press('Control+k');
  await p.getByRole('searchbox').waitFor();
  assert.equal(await p.getByRole('searchbox').inputValue(), 'нужное');
  await p.clock.runFor(220);
  await p.locator('[data-post-id="3"]').waitFor();
  assert.equal(state.query, 1);
  assert.deepEqual(errors, []);
});

test('390px: returning to a feed superseded by a dashboard refresh restarts its list, not its old request', { timeout: 15000 }, async t => {
  const { p, state, errors, held, started } = await setup(t, 390);
  state.hold = true;
  const feed = () => p.locator('.feed-row .navi').click();
  await nav(p, feed);
  await p.clock.runFor(70);
  await started.promise;
  await nav(p, () => p.getByRole('navigation').getByRole('button', { name: 'Дашборд', exact: true }).click());
  const global = state.all;
  const response = p.waitForResponse(r => new URL(r.url()).pathname === '/api/articles' && new URL(r.url()).searchParams.has('session'));
  await nav(p, () => p.getByRole('button', { name: 'Обновить', exact: true }).click());
  await response;
  assert.ok(state.all > global);
  await nav(p, feed);
  await p.clock.runFor(100);
  await p.locator('[data-post-id="4"]').waitFor();
  assert.equal(state.feed, 2);
  held.release();
  await p.clock.runFor(100);
  assert.deepEqual(await p.locator('[data-post-id]').evaluateAll(nodes => nodes.map(n => n.dataset.postId)), ['4']);
  assert.deepEqual(errors, []);
});

for (const width of [1440,390]) test(width+'px: a missing article refreshes just the list and keeps the previous article', async t => {
  const { p, state, errors } = await setup(t, width);
  if (width === 1440) await p.frameLocator('iframe[title="Текст статьи"]').getByText('Первая статья · текст').waitFor();
  state.gone = true;
  await p.locator('[data-post-id="2"]').click();
  const notice = p.getByRole('alert').filter({ hasText: 'Статья больше недоступна' });
  await notice.waitFor();
  const global = state.all, stats = state.stats;
  await notice.getByRole('button', { name: 'Обновить список' }).click();
  await p.locator('[data-post-id="2"]').waitFor({ state: 'detached' });
  await notice.waitFor({ state: 'hidden' });
  assert.equal(state.all, global+1);
  assert.equal(state.stats, stats);
  assert.equal(state.detail2, 1);
  if (width === 1440) await p.frameLocator('iframe[title="Текст статьи"]').getByText('Первая статья · текст').waitFor();
  else await p.locator('[data-post-id="1"]').waitFor();
  assert.deepEqual(errors, []);
});

test('retry a failed list refresh without dropping its cached rows or fetching unrelated services', async t => {
  const { p, state, errors } = await setup(t, 390);
  state.gone = true;
  state.failAll = 1;
  await p.locator('[data-post-id="2"]').click();
  const global = state.all, stats = state.stats;
  await p.getByRole('alert').getByRole('button', { name: 'Обновить список' }).click();
  const alert = p.getByRole('alert').filter({ hasText: 'Список временно недоступен' });
  await alert.waitFor();
  assert.equal(await p.locator('[data-post-id]').count(), 2);
  await alert.getByRole('button', { name: 'Повторить загрузку списка' }).click();
  await p.locator('[data-post-id="2"]').waitFor({ state: 'detached' });
  assert.equal(state.all, global + 2);
  assert.equal(state.stats, stats);
  assert.equal(state.detail2, 1);
  assert.deepEqual(errors, []);
});
