// Built UI, real Chromium, deterministic local API faults (no external feeds).
import { before, after, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium } from 'playwright';
import { preview } from 'vite';

let server, browser, origin;
before(async () => {
  server = await preview({ preview: { host: '127.0.0.1', port: 0 } });
  origin = server.resolvedUrls.local[0];
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(async () => { await browser?.close(); await server?.close(); });

const stories = [1, 2].map(id => ({ id, feed_id: 1, title: 'Статья ' + id, feed: 'Фид', published_at: '2026-12-20T14:00:00Z' }));
async function setup(t, width) {
  const context = await browser.newContext({ viewport: { width, height: 844 }, reducedMotion: 'reduce', hasTouch: width < 500 });
  t.after(() => context.close());
  const page = await context.newPage();
  const faults = { search: true, detail: true, form: false, malformed: false };
  const calls = { stats: 0, search: 0, detail: 0, ratings: [] };
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  page.setDefaultTimeout(2500);
  await page.route('**/api/**', async route => {
    const u = new URL(route.request().url());
    const key = u.pathname.slice(5);
    if (key === 'articles' && u.searchParams.get('q') === 'сломай') {
      calls.search++;
      if (faults.search) return route.fulfill({ status: 503, body: 'Тест: поиск временно недоступен' });
    }
    if (key === 'stats') calls.stats++;
    if (/^articles\/[12]$/.test(key)) {
      const id = Number(key.split('/')[1]);
      if (id === 2) {
        calls.detail++;
        if (faults.malformed) return route.fulfill({ status: 200, contentType: 'application/json', body: 'UPSTREAM_DEBUG_DATA' });
        if (faults.detail) return route.fulfill({ status: 503, body: 'Тест: статья временно недоступна' });
      }
      return route.fulfill({ json: { article: stories[id - 1], item: faults.form
        ? { content_html: '<p>Текст статьи ' + id + '</p><textarea aria-label="Поле внутри статьи"></textarea>' }
        : { content_text: 'Текст статьи ' + id } } });
    }
    if (/^articles\/[12]\/rating$/.test(key)) calls.ratings.push([key, route.request().postDataJSON().rating]);
    if (route.request().method() === 'POST') return route.fulfill({ status: 204 });
    const fixtures = { articles: stories, folders: { paths: [], revision: 'test' }, feeds: [], settings: { ranking_mode: 'classic' } };
    return route.fulfill({ json: fixtures[key] ?? {} });
  });
  await page.goto(origin);
  await page.locator('[data-post-id="2"]').waitFor();
  return { page, faults, calls, errors };
}

for (const width of [1440, 390]) {
  test(width + 'px: clearing a failed search also clears its error', async t => {
    const { page, errors } = await setup(t, width);
    const search = page.getByRole('searchbox');
    await search.fill('сломай');
    await page.getByRole('alert').filter({ hasText: 'Тест: поиск' }).waitFor();
    await search.fill('');
    await page.locator('[data-post-id="1"]').waitFor();
    await page.getByRole('alert').filter({ hasText: 'Тест: поиск' }).waitFor({ state: 'hidden' });
    assert.deepEqual(errors, []);
  });
  test(width + 'px: retrying a failed search does not reload unrelated services', async t => {
    const { page, calls, faults, errors } = await setup(t, width);
    await page.getByRole('searchbox').fill('сломай');
    const retry = page.locator('.posts').getByRole('button', { name: 'Повторить', exact: true });
    await retry.waitFor();
    const stats = calls.stats, searches = calls.search;
    faults.search = false;
    await retry.click();
    await page.locator('[data-post-id="2"]').waitFor();
    assert.equal(calls.search, searches + 1);
    assert.equal(calls.stats, stats);
    assert.deepEqual(errors, []);
  });
  test(width + 'px: retry the failed story in place without changing the feed', async t => {
    const { page, faults, calls, errors } = await setup(t, width);
    await page.locator('[data-post-id="2"]').click();
    const alert = page.getByRole('alert').filter({ hasText: 'Тест: статья' });
    await alert.waitFor();
    faults.detail = false;
    const stats = calls.stats;
    await alert.getByRole('button', { name: 'Повторить открытие' }).click();
    await page.frameLocator('iframe[title="Текст статьи"]').getByText('Текст статьи 2', { exact: true }).waitFor();
    assert.equal(calls.detail, 2);
    assert.equal(calls.stats, stats);
    await alert.waitFor({ state: 'hidden' });
    assert.deepEqual(errors, []);
  });
}

for (const width of [1440, 390]) {
  test(width + 'px: reading shortcuts follow focused article text and return focus to its row', async t => {
    const { page, faults, errors } = await setup(t, width);
    faults.detail = false;
    await page.locator('[data-post-id="1"]').click();
    const frame = page.frameLocator('iframe[title="Текст статьи"]');
    await frame.getByText('Текст статьи 1', { exact: true }).click();
    // Use a real Chromium keyboard event, not a synthetic DOM dispatch.
    await page.keyboard.press('j');
    await frame.getByText('Текст статьи 2', { exact: true }).click();
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => !document.querySelector('iframe[title="Текст статьи"]') &&
      document.activeElement?.dataset.postId === '2');
    assert.deepEqual(errors, []);
  });
}

test('trusted number rates the read item, while typing inside embedded controls stays local', async t => {
  const { page, faults, calls } = await setup(t, 390);
  faults.form = true;
  faults.detail = false;
  await page.locator('[data-post-id="1"]').click();
  const frame = page.frameLocator('iframe[title="Текст статьи"]');
  const field = frame.getByRole('textbox');
  await field.click();
  await page.keyboard.type('j2');
  assert.equal(await field.inputValue(), 'j2');
  assert.deepEqual(calls.ratings, []);
  await frame.getByText('Текст статьи 1', { exact: true }).click();
  await Promise.all([page.waitForResponse(r => r.url().includes('/api/articles/1/rating')), page.keyboard.press('4')]);
  assert.deepEqual(calls.ratings, [['articles/1/rating', 4]]);
  await page.getByRole('button', { name: 'К списку' }).click();
  await page.waitForFunction(() => document.activeElement?.dataset.postId === '1');
});

test('malformed upstream JSON has a readable retry action without exposing raw data', async t => {
  const { page, faults, calls, errors } = await setup(t, 390);
  faults.detail = false; faults.malformed = true;
  await page.locator('[data-post-id="2"]').click();
  const alert = page.getByRole('alert');
  await alert.filter({ hasText: 'некорректный JSON' }).waitFor();
  assert.doesNotMatch(await alert.innerText(), /UPSTREAM_DEBUG_DATA|SyntaxError/);
  faults.malformed = false;
  await alert.getByRole('button', { name: 'Повторить открытие' }).click();
  await page.frameLocator('iframe[title="Текст статьи"]').getByText('Текст статьи 2', { exact: true }).waitFor();
  assert.equal(calls.detail, 2);
  assert.deepEqual(errors, []);
});
