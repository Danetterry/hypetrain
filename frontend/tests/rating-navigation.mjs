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
const gate = () => { let release; const promise = new Promise(r => release = r); return { promise, release }; };
async function setup(t, width, mode) {
  const ctx = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: width === 390, reducedMotion: 'reduce' });
  const p = await ctx.newPage();
  const rating = gate(), submitted = gate();
  t.after(async () => { rating.release(); await ctx.close(); });
  p.setDefaultTimeout(2500);
  const rows = [1,2,3,4].map(id => ({ id, title: 'Пост '+id, feed_id: 9, feed: 'Пример', user_rating: null, published_at: '2026-12-31T09:00:00Z' }));
  const state = { hold: false, reorder: false, writes: [] }, errors = [];
  p.on('pageerror', e => errors.push(e.message));
  await p.route('**/api/**', async r => {
    const u = new URL(r.request().url()), key = u.pathname.slice(5);
    if (key === 'articles') {
      let list = u.searchParams.get('filter') === 'unrated' ? rows.filter(a => a.user_rating == null) : rows.slice();
      if (state.reorder && u.searchParams.get('filter') === 'unrated') list.reverse();
      return r.fulfill({ json: list, headers: { 'X-Hypetrain-Ranking-Mode': mode } });
    }
    if (/^articles\/[1-4]$/.test(key)) {
      const a = rows.find(a => a.id === Number(key.split('/')[1]));
      return r.fulfill({ json: { article: a, item: { content_text: 'Текст '+a.id } } });
    }
    if (/^articles\/[1-4]\/rating$/.test(key)) {
      const id = Number(key.split('/')[1]), value = r.request().postDataJSON().rating;
      state.writes.push([id,value]);
      if (state.hold) { submitted.release(); await rating.promise; }
      rows.find(a => a.id === id).user_rating = value;
      return r.fulfill({ status: 204 });
    }
    if (r.request().method() === 'POST') return r.fulfill({ status: 204 });
    const data = { stats: { cold_weight: 0 }, settings: { ranking_mode: mode }, feeds: [{id: 9,title: 'Пример',route: '/test',articles: 4}], folders: { paths: [], revision: '1' } };
    return r.fulfill({ json: data[key] ?? {} });
  });
  await p.goto(server.resolvedUrls.local[0]);
  await p.locator('[data-post-id="4"]').waitFor();
  const menu = p.getByRole('button', { name: 'Меню', exact: true });
  if (await menu.isVisible()) await menu.click();
  await p.getByRole('navigation').getByRole('button', {name: /Ждут оценки/}).click();
  await p.locator('[data-post-id="4"]').waitFor();
  return { p, state, rating, submitted, errors };
}
const body = (p, id) => p.frameLocator('iframe[title="Текст статьи"]').getByText('Текст '+id, {exact: true});
const next = p => p.getByRole('button', {name: 'Следующая статья', exact: true});
const prev = p => p.getByRole('button', {name: 'Предыдущая статья', exact: true});
async function rate(p, id) {
  await p.locator('[data-post-id="'+id+'"]').click();
  await body(p,id).waitFor();
  await body(p,id).click();
  await p.keyboard.press('4');
  await p.locator('[data-post-id="'+id+'"]').waitFor({state:'detached'});
}
for (const [width,mode] of [[1440,'classic'],[390,'fast']]) test(width+'px '+mode+': next article remains available after rating removes the current one', async t => {
  const {p,state,errors} = await setup(t,width,mode);
  state.reorder = true;
  await rate(p,2);
  assert.deepEqual(state.writes, [[2,4]]);
  // Server changes ordering while the previously chosen article disappears.
  // Continue with the former following article, not whichever is now first.
  assert.ok(await next(p).isEnabled());
  await next(p).click();
  await body(p,3).waitFor();
  assert.deepEqual(errors, []);
});

test('keyboard previous works when the last item disappears in the rated/unrated view, and next is disabled', async t => {
  const {p,state,errors} = await setup(t,390,'classic');
  await rate(p,4);
  assert.ok(await next(p).isDisabled());
  assert.ok(await prev(p).isEnabled());
  await body(p,4).click();
  await p.keyboard.press('k');
  await body(p,3).waitFor();
  assert.deepEqual(state.writes, [[4,4]]);
  assert.deepEqual(errors, []);
});

test('390px: a pending write does not pretend to accept a second rating for a different article', { timeout: 15000 }, async t => {
  const {p,state,rating,submitted,errors} = await setup(t,390,'fast');
  state.hold = true;
  await p.locator('[data-post-id="1"]').click();
  await body(p,1).click(); await p.keyboard.press('4');
  await submitted.promise;
  await next(p).click(); await body(p,2).waitFor();
  const slider = p.getByRole('slider', {name:'Моя оценка'});
  assert.equal(await slider.getAttribute('aria-disabled'),'true');
  await p.getByText('Сохраняем предыдущую оценку…',{exact:true}).waitFor();
  await slider.focus(); await p.keyboard.press('ArrowRight');
  assert.equal(await slider.getAttribute('aria-valuetext'),'нет оценки');
  assert.deepEqual(state.writes, [[1,4]]);
  rating.release();
  await p.locator('[data-post-id="1"]').waitFor({state:'detached'});
  await p.waitForFunction(() => document.querySelector('[role=slider]')?.getAttribute('aria-disabled') === 'false');
  await body(p,2).click(); await p.keyboard.press('3');
  await p.locator('[data-post-id="2"]').waitFor({state:'detached'});
  assert.deepEqual(state.writes, [[1,4],[2,3]]);
  assert.deepEqual(errors, []);
});
