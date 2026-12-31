import { preview } from 'vite';
import { chromium } from 'playwright';
import assert from 'node:assert/strict';
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
const server = await preview({ preview: { host: '127.0.0.1', port: 4173 } });
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
page.setDefaultTimeout(7000);
const errors = [];
page.on('pageerror', (err) => {
  errors.push(err);
  console.error(err);
});

let fail = false,
  failMap = true,
  failStats = false;
const feeds = ['Хабр', 'Новости науки', 'The Verge', 'Дизайн-кабак', 'Open Source'].map((title, id) => ({
  title,
  id,
  route: '/feed/' + id,
  articles: 5,
}));
feeds[0].icon_url = '/api/feeds/0/icon?v=1';
feeds[1].icon_url = '/api/feeds/1/icon?v=1';
feeds[1].source = {
  kind: 'html', proxy: 'direct', url: 'https://example.org/news', row: '.story', full: true, body: '.text', include: 'Наука', limit: 12,
};
const articles = Array.from({ length: 25 }, (_, id) => ({
  id,
  position: id + 1,
  confidence: 0.75,
  selection_reason: id === 3 ? 'thompson' : 'rank',
  feed_id: id % 5,
  feed: feeds[id % 5].title,
  author: 'Алексей Соколов',
  title: [
    'Как устроена память больших языковых моделей',
    'Телескоп «Джеймс Уэбб» обнаружил новую галактику',
    'Вышло обновление операционной системы',
    'Почему мы читаем с экрана иначе',
    'Разработка собственного приложения для заметок',
  ][id % 5],
  embedded: true,
  is_outlier: id === 2,
  user_rating: id % 4 ? null : 4,
  final_score: 5 - id / 10,
  nn_dist: id / 200,
  published_at: new Date(Date.now() - id * 600000),
  url: 'https://example.com',
}));
let progress = { running: true, work: { stage: 'Построение векторов', done: 12, total: 24, unit: 'статей' } };
const impressions = new Set();
const engagements = new Set();
const stats = {
  personal: 17,
  labels: 11,
  cold_weight: 0.57,
  quality: [
    {
      version: 'linear-v1-abcd1234',
      model: 'qwen3-embedding:4b',
      control: false,
      shown: 40,
      rated: 11,
      mae: 0.63,
      rmse: 0.81,
      ndcg10: 0.87,
      precision10: 0.7,
      diversity10: 0.32,
      explored: 8,
      explored_rated: 4,
      success: 0.5,
      sources: 4,
      available: 5,
      full_lists: 2,
      complete: 1,
      calibration: [{ predicted: 4.2, actual: 4, n: 5 }],
    },
  ],
  articles: 25,
  rated: 7,
  embedded: 25,
  outliers: 1,
  avg_score: 3.56,
  daily: Array.from({ length: 14 }, (_, i) => ({ day: String(i + 1).padStart(2, '0') + '.12', n: (i * 17) % 13 })),
  hist: [1, 2, 3, 4, 7, 2, 3, 3],
  runs: [],
};
const settings = {
  ranking_mode: 'classic',
  seed_until: 100,
  half_life: 90,
  feed_prior: 10,
  feed_weight: 0.2,
  ridge_limit: 0.5,
  mmr: 0.8,
  explore: 2,
  thompson_scale: 0.35,
  control_percent: 10,
  cron: '*/30 * * * *',
  ollama_url: 'http://localhost:11434',
  rsshub_url: 'http://localhost:1200',
  embed_model: 'qwen3-embedding:0.6b',
  knn_k: 7,
  min_train: 10,
  embed_max_chars: 8000,
  ridge_lambda: 0.1,
  outlier_sigma: 2,
};
const map = articles.map((a, i) => ({ ...a, x: ((i * 7) % 26) / 26, y: ((i * 11) % 28) / 28, score: a.final_score }));
const folders = new Set();
const snapshot = () => ({ paths: [...folders], revision: JSON.stringify([...folders]) });
let failMove = false;
let createdFeed, lastPreview, lastProxy;
let redditAttempts = 0;
let journalRequests = 0, failJournal = false, buildVersion = 'c360879ca348079f9bcd5b23450f402bfb8f2483';
let journal = [
  { id: 31, time: '2026-12-27T08:10:00Z', operation: 'preview', source: 'rsshub/twitter', transport: 'xray',
    outcome: 'error', category: 'http', http_status: 503, message: 'Источник ответил HTTP 503',
    action: 'Проверьте доступность адаптера RSSHub.', raw: 'DO-NOT-SHOW-934', url: 'https://secret.invalid' },
  { id: 30, time: '2026-12-27T08:09:00Z', operation: 'refresh', source: 'rsshub', feed_id: 3,
    transport: 'proxy', outcome: 'error', category: 'dns', message: 'Контейнер источника не найден (DNS)',
    action: 'Проверьте, запущен ли контейнер.' },
  { id: 29, time: '2026-12-27T08:08:00Z', operation: 'refresh', source: 'rss', transport: 'direct',
    outcome: 'ok', message: 'Источник обработан' },
];
const redditError = 'RedditBridge недоступен, резервный источник Arctic Shift: источник ответил HTTP 500';
let holdPhoto, holdArticle, detailRequests = 0;
let feedProxy = { mode: 'auto', setting: 'proxy', fixed: 2, list: true, listed: 128, result: 'ok', managed_tor: true, managed_xray: true, adapters: true };
await page.route('**/api/**', async (r) => {
  const [key, id, action] = new URL(r.request().url()).pathname.split('/').slice(2);
  if (key === 'proxy' && r.request().method() === 'PUT') {
    lastProxy = r.request().postDataJSON();
    if (lastProxy.bridges === 'invalid') return r.fulfill({ status: 400, body: 'Проверьте строку obfs4' });
    feedProxy = { ...feedProxy, setting: lastProxy.mode, mode: lastProxy.mode, has_bridges: !!lastProxy.bridges };
    return r.fulfill({ json: feedProxy });
  }
  if (key === 'run' && r.request().method() === 'POST') {
    for (const feed of feeds) { delete feed.last_error; delete feed.last_error_code; }
    return r.fulfill({ status: 202 });
  }
  if (key === 'version') return r.fulfill({ json: { version: buildVersion } });
  if (key === 'source-journal') {
    journalRequests++;
    return failJournal ? r.fulfill({ status: 500, body: 'DO-NOT-SHOW-934' }) : r.fulfill({ json: journal });
  }
  if (key === 'resolve') return r.fulfill({ json: [{ title: 'Новости', route: '/news/latest' }] });
  if (key === 'hub-routes')
    return r.fulfill({ json: {
      github: { name: 'GitHub', url: 'github.com', routes: {
        '/repos/:user': { name: 'Repositories', example: '/github/repos/example' },
        '/latest': { name: 'Latest' },
      } },
    } });
  if (key === 'bridges')
    return r.fulfill({
      json: {
        RedditBridge: { status: 'active', name: 'Reddit', uri: 'https://old.reddit.com',
          parameters: { single: { r: { name: 'Subreddit', required: true } } } },
        YoutubeBridge: {
          status: 'active',
          name: 'YouTube',
          parameters: {
            Channel: { c: { name: 'Channel ID', required: true } },
            Search: { s: { name: 'Query', required: true } },
            global: { duration: { name: 'Duration', type: 'number', defaultValue: 5 } },
          },
        },
      },
    });
  if (key === 'feeds' && action === 'icon') {
    return r.fulfill({ contentType: 'image/svg+xml', body: id === '0'
      ? '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 18 18"><rect width="18" height="18" rx="3" fill="#548eaa"/><path stroke="white" stroke-width="2" d="M5 4v10M13 4v10M5 9h8"/></svg>'
      : 'invalid image' });
  }
  if (key === 'feeds' && id === 'preview') {
    lastPreview = r.request().postDataJSON();
    if (lastPreview.bridge === 'RedditBridge' && ++redditAttempts === 1)
      return r.fulfill({ status: 422, body: redditError });
    if (lastPreview.url.includes('empty')) return r.fulfill({ status: 422, body: 'Нет публикаций' });
    return r.fulfill({
      json: {
        title: 'Журнал',
        count: 5,
        warning: lastPreview.bridge === 'RedditBridge' ? 'Показаны последние записи из Arctic Shift' : '',
        choices: lastPreview.kind === 'auto' ? [{ title: 'Новости сайта', route: 'https://example.org/feed' }] : [],
        items: articles
          .slice(0, 5)
          .map((a) => ({ title: a.title, url: 'https://example.org/post', content_text: 'Описание публикации' })),
      },
    });
  }
  if (key === 'media') {
    if (holdPhoto) {
      await holdPhoto;
      return r.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="300" height="400"></svg>' });
    }
    return r.fulfill({ status: 204 });
  }
  if (key === 'folders') {
    if (r.request().method() === 'GET') return r.fulfill({ json: snapshot() });
    if (r.request().method() === 'PUT') {
      const { path, parent, before, revision } = r.request().postDataJSON();
      if (failMove || revision !== snapshot().revision)
        return r.fulfill({ status: 409, body: 'Дерево папок изменилось' });
      const target = (parent ? parent + '/' : '') + path.split('/').at(-1);
      const inside = (p) => p === path || p?.startsWith(path + '/');
      const replace = (p) => inside(p) ? target + p.slice(path.length) : p;
      const branch = [...folders].filter(inside).map(replace);
      const rest = [...folders].filter((p) => !inside(p));
      rest.splice(before ? rest.indexOf(before) : rest.length, 0, ...branch);
      folders.clear();
      for (const p of rest) folders.add(p);
      for (const f of feeds) f.folder = replace(f.folder);
      return r.fulfill({ json: snapshot() });
    }
    const { path, name } = r.request().postDataJSON();
    if (r.request().method() === 'PATCH') {
      const target = path.slice(0, path.lastIndexOf('/') + 1) + name;
      const replace = (p) => p === path || p?.startsWith(path + '/') ? target + p.slice(path.length) : p;
      for (const f of feeds) f.folder = replace(f.folder);
      for (const p of [...folders]) { folders.delete(p); folders.add(replace(p)); }
      return r.fulfill({ status: 204 });
    }
    if (r.request().method() === 'POST') folders.add(path);
    else folders.delete(path);
    return r.fulfill({ status: 204 });
  }
  if (key === 'articles' && !id) {
    const qs = new URL(r.request().url()).searchParams;
    if (qs.has('folder')) return r.fulfill({ json: articles.filter(a => {
      const path = feeds[a.feed_id].folder ?? '';
      const parent = qs.get('folder');
      return path === parent || (parent && path.startsWith(parent + '/'));
    }) });
    if (qs.has('feed_id')) return r.fulfill({ json: articles.filter(a => a.feed_id === Number(qs.get('feed_id'))) });
  }
  if (key === 'feeds' && r.request().method() === 'PATCH') {
    feeds[id].folder = r.request().postDataJSON().folder;
    return r.fulfill({ status: 204 });
  }
  if (key === 'feeds' && r.request().method() === 'PUT') {
    const { source, folder } = r.request().postDataJSON();
    Object.assign(feeds[id], { title: source.name, folder, source });
    return r.fulfill({ status: 204 });
  }
  if (key === 'feeds' && r.request().method() === 'POST') {
    createdFeed = r.request().postDataJSON();
    return r.fulfill({ status: 204 });
  }
  if (key === 'progress') return r.fulfill({ json: progress });
  if (key === 'fast-engagement') return r.fulfill({status:204});
  if (key === 'impressions') {
    for (const id of r.request().postDataJSON().ids) impressions.add(id);
    return r.fulfill({ status: 204 });
  }
  if (key === 'map' && failMap) return r.fulfill({ status: 500, body: 'Ошибка карты' });
  if (key === 'stats' && failStats) return r.fulfill({ status: 500, body: 'Статистика недоступна' });
  if (action === 'engagement') {
    engagements.add(Number(id));
    return r.fulfill({ status: 204 });
  }
  if (action === 'rating') {
    if (fail) return r.fulfill({ status: 500, body: 'Сбой записи' });
    articles[id].user_rating = r.request().postDataJSON().rating;
    return r.fulfill({ status: 204 });
  }
  if (key === 'settings' && r.request().method() === 'PUT') Object.assign(settings, r.request().postDataJSON());
  if (key === 'articles' && id) {
    if (id === '1' && holdArticle) {
      detailRequests++;
      await holdArticle;
    }
    if (id === '0') await new Promise((r) => setTimeout(r, 450));
    return r.fulfill({
      json: {
        article: articles[id],
        item: {
          url: 'https://example.org/article',
          content_text: id === '3' ? '## Раздел\n\n![Фото](/photo.jpg)\n\n**Важно** и [ссылка](/post)\n\n```js\nlet a = 1;\n```\n\n<script>alert(1)</script> [x](javascript:alert(1))' :
            'Когда мы говорим о памяти, мы часто имеем в виду способность сохранять и восстанавливать информацию. Но как работает этот механизм в современных языковых моделях?\n\nПопробуем разобраться на примере простой задачи. У модели есть несколько способов использовать информацию из предыдущих сообщений.',
        },
      },
    });
  }
  return r.fulfill({
    json: { articles, feeds, stats: { ...stats, progress }, health: { model_ready: true, feed_proxy: feedProxy }, settings, map }[key],
  });
});
const btn = (name) => page.getByRole('button', { name, exact: true }).first();
const shot = async (name) => {
  await page.waitForTimeout(550);
  if (process.env.SCREENSHOTS) await page.screenshot({ path: process.env.SCREENSHOTS + '/' + name + '.png' });
  assert.deepEqual(
    await page.evaluate(() =>
      [...document.querySelectorAll('main,.dashboard,.card,.posts,nav,article')]
        .filter((e) => e.scrollWidth > e.clientWidth + 2)
        .map((e) => e.tagName + ':' + (e.scrollWidth - e.clientWidth)),
    ),
    [],
    name,
  );
};
async function stationaryPress(row) {
  await row.hover();
  const before = await row.boundingBox();
  await page.mouse.down();
  await page.waitForTimeout(220);
  assert.deepEqual(await row.boundingBox(), before);
  assert(await row.locator('.press-content').evaluate((el) => el.getBoundingClientRect().width < el.offsetWidth));
  await page.mouse.move(0, 0);
  await page.mouse.up();
}
try {
  await page.goto(server.resolvedUrls.local[0]);
  await page
    .getByText(/12 \/ 24 статей/)
    .first()
    .waitFor();
  await shot('progress');
  assert(impressions.size > 0 && impressions.size < 25);
  progress = { pulling: true, download: { stage: 'Скачивание слоя', total: 2000000, done: 1000000, unit: 'байт' } };
  await page
    .getByText(/Скачивание слоя/)
    .first()
    .waitFor();
  progress = { running: false, pulling: false };
  await page.locator('.job').first().waitFor({ state: 'hidden' });
  await shot('read');
  const feedButtons = page.locator('.feed-row .navi');
  const favicon = feedButtons.nth(0).locator('img.feed-icon');
  assert.deepEqual(await favicon.evaluate(async (img) => {
    await img.decode();
    return [img.width, img.height, img.alt];
  }), [18, 18, '']);
  await feedButtons.nth(1).locator('svg.feed-icon').waitFor(); // broken image
  await feedButtons.nth(2).locator('svg.feed-icon').waitFor(); // no icon declared
  await stationaryPress(page.locator('.post').first());
  await stationaryPress(page.locator('.post').nth(1));
  for (const button of [page.locator('.navi').first(), page.locator('.navi').nth(1), btn('Настройки')]) {
    await button.hover();
    const before = await button.boundingBox();
    await page.mouse.down();
    await page.waitForTimeout(220);
    const pressed = await button.boundingBox();
    assert(pressed.width < before.width && pressed.height < before.height);
    await page.mouse.move(0, 0);
    await page.mouse.up();
    await page.waitForTimeout(220);
    assert.deepEqual(await button.boundingBox(), before);
  }
  await stationaryPress(page.locator('.feed-row .navi').first());
  await stationaryPress(page.locator('.sort button').first());
  assert(await page.locator('.brand strong').evaluate((el) => getComputedStyle(el).fontFamily.includes('Hypetrain UI')));
  assert(
    await page
      .locator('article .paper, article .paper *')
      .evaluateAll(
        (nodes) => nodes.length > 0 && nodes.every((el) => getComputedStyle(el).fontFamily.includes('Gauge')),
      ),
  );
  const theme = page.getByRole('switch', { name: 'Тёмная тема' });
  assert.equal(await theme.count(), 0);
  await btn('Настройки').click();
  await page.getByLabel('Версия Hypetrain').getByText('c360879', { exact: true }).waitFor();
  await page.getByText('Автовыбор', { exact: true }).click();
  await page.getByText('Из списка: 128').waitFor();
  assert.equal(await page.locator('.settings-head').evaluate(el => getComputedStyle(el).position), 'static');
  await shot('settings-wide');
  await page.getByLabel('Свои прокси', { exact: true }).fill('socks5://example.org:1080');
  await btn('Отменить').click();
  assert.equal(await page.getByLabel('Свои прокси', { exact: true }).inputValue(), '');
  await btn('Tor').click();
  await shot('tor-wide');
  await btn('Отменить').click();
  assert.equal(await page.locator('[name=seed_until]').count(), 0);
  const prior = page.locator('[name=feed_prior]');
  await btn('Увеличить — Сглаживание фида').click();
  assert.equal(Number(await prior.inputValue()), 10.1);
  await btn('Уменьшить — Сглаживание фида').click();
  assert.equal(Number(await prior.inputValue()), 10);
  const model = page.locator('input[name=embed_model]');
  await page.locator('.presets[aria-label="Размер Qwen3 Embedding"] button').nth(1).click();
  assert.equal(await model.inputValue(), 'qwen3-embedding:4b');
  await page.locator('.presets[aria-label="Размер Qwen3 Embedding"] button').first().click();
  assert.equal(await model.inputValue(), 'qwen3-embedding:0.6b');
  await theme.click();
  await shot('appearance');
  await page.getByText('Все статьи', { exact: true }).first().click();
  await page.frameLocator('iframe').locator('h1').waitFor();
  await shot('dark');
  assert(await page.frames()[1].evaluate(() => document.documentElement.classList.contains('dark')));
  assert(
    await page.frames()[1].evaluate(async () => {
      await document.fonts.ready;
      return [...document.fonts].some((f) => f.family === 'Gauge' && f.status === 'loaded');
    }),
  );
  await page.reload();
  await page.locator('html[data-theme=dark]').waitFor();
  // Repeated clicks share the pending request. Switching cancels it.
  let releaseArticle, releasePhoto;
  holdArticle = new Promise(resolve => releaseArticle = resolve);
  holdPhoto = new Promise(resolve => releasePhoto = resolve);
  const canceled = page.waitForEvent('requestfailed', req => req.url().endsWith('/api/articles/1'));
  await page.locator('.post').nth(1).dblclick();
  const photo = page.waitForRequest('**/api/media?*');
  await page.locator('.post').nth(3).click();
  await canceled;
  releaseArticle();
  holdArticle = null;
  assert.equal(detailRequests, 1);
  await photo;
  // Text and dark theme must be usable while the image is still blocked.
  await page.waitForFunction(() => {
    const frame = document.querySelector('iframe');
    const doc = frame?.contentDocument;
    return frame?.offsetHeight > 100 && doc?.documentElement.classList.contains('dark') &&
      doc.querySelector('strong')?.textContent === 'Важно' && !doc.querySelector('img').complete;
  });
  const initialHeight = await page.locator('iframe').evaluate(f => f.offsetHeight);
  releasePhoto();
  holdPhoto = null;
  await page.waitForFunction(h => document.querySelector('iframe').offsetHeight > h + 300, initialHeight);
  assert.equal(await page.frameLocator('iframe').locator('h1').innerText(), articles[3].title);
  const doc = page.frameLocator('iframe');
  assert.equal(await doc.locator('h2').innerText(), 'Раздел');
  assert.equal(await doc.locator('strong').innerText(), 'Важно');
  assert.equal(await doc.locator('pre code').textContent(), 'let a = 1;\n');
  assert.equal(await doc.locator('a').getAttribute('href'), 'https://example.org/post');
  assert.equal(await doc.locator('img').getAttribute('src'),
    new URL('/api/media?url=' + encodeURIComponent('https://example.org/photo.jpg') + '&feed_id=3', page.url()).href);
  assert.equal(await doc.locator('script').count(), 0);
  await page.keyboard.press('4');
  await page.getByText('Сохранено ·', { exact: false }).waitFor();
  fail = true;
  await page.keyboard.press('2');
  await page.getByText(/Сбой записи/).waitFor();
  await btn('Обновить').click();
  await page.waitForTimeout(300);
  assert(await page.getByText(/Сбой записи/).isVisible());
  await btn('Закрыть уведомление').click();
  await btn('Дашборд').click();
  await page.getByText(/Ошибка карты/).waitFor();
  failMap = false;
  await btn('Повторить').click();
  await page.locator('.dot').first().waitFor();
  const checkDashboardPalette = async () => {
    const failures = await page.locator('.dashboard').evaluate((dashboard) => {
      // Let the browser resolve theme variables and color-mix in the same format as the charts.
      const probe = document.createElement('div');
      probe.hidden = true;
      dashboard.append(probe);
      const resolve = (value) => {
        probe.style.backgroundColor = value;
        return getComputedStyle(probe).backgroundColor;
      };
      const ink = resolve('var(--color-base-content)');
      const shades = [35, 48, 61, 74, 87, 100].map((level) =>
        resolve(`color-mix(in srgb, var(--color-base-content) ${level}%, var(--color-base-100))`),
      );
      const failures = [];
      const check = (selector, allowed, property = 'backgroundColor') => {
        const nodes = dashboard.querySelectorAll(selector);
        if (!nodes.length) failures.push(`Missing ${selector}`);
        for (const node of nodes) {
          const actual = getComputedStyle(node)[property];
          if (!allowed.includes(actual)) failures.push({ selector, actual, allowed });
        }
      };
      check('.dot', [...shades, resolve('var(--off)')]);
      check('.grow-x', [ink]);
      check('.days .grow-y', [ink, resolve('var(--muted)'), resolve('var(--rule)')]);
      check('polyline', [ink], 'stroke');
      probe.remove();
      return failures;
    });
    assert.deepEqual(failures, []);
  };
  await shot('dash-dark');
  await checkDashboardPalette();
  await btn('Настройки').click();
  await theme.click();
  await page.locator('html[data-theme=light]').waitFor();
  await btn('Дашборд').click();
  await page.locator('.dot').first().waitFor();
  await shot('dash');
  const day = page.locator('.days button').nth(2);
  await day.hover();
  const track = await day.locator('.bar-track').boundingBox();
  const bar = await day.locator('.grow-y').boundingBox();
  assert.equal(track.x, bar.x);
  assert.equal(track.width, bar.width);
  assert.equal(track.y + track.height, bar.y + bar.height);
  assert.equal(
    await page.locator('.days').locator('..').locator('[aria-live]').innerText(),
    await day.locator('.num').innerText(),
  );
  await shot('days-hover');
  await page.getByText('NDCG@10').waitFor();
  await page.getByText('Сравнение и калибровка').click();
  if (process.env.SCREENSHOTS)
    await page
      .locator('section[aria-label="Качество рекомендаций"]')
      .screenshot({ path: process.env.SCREENSHOTS + '/quality.png' });
  await checkDashboardPalette();
  await btn('7 дней').click();
  assert.equal(await page.locator('.days button').count(), 7);
  await page.locator('.days button').first().click();
  assert.equal(await page.locator('.days button').first().getAttribute('aria-pressed'), 'true');
  await btn('Добавить виджет').click();
  await btn('Фиды').click();
  await page.locator('section[aria-label="Фиды"]').waitFor();
  await btn('Настроить').click();
  await btn('Сдвинуть позже').click();
  await page.waitForTimeout(600);
  await page.reload();
  await page.locator('.dashboard').waitFor();
  assert.match(await page.locator('.dashboard h2').first().innerText(), /Публикации/);
  await btn('Настроить').click();
  await btn('Сбросить виджеты').click();
  for (const width of [1024, 768, 390, 320]) {
    await page.setViewportSize({ width, height: 810 });
    await shot('dash' + width);
  }
  await btn('Меню').click();
  await btn('Добавить фид').click();
  await page.waitForFunction(() => document.querySelector('.add-feed')?.getAnimations().some(
    animation => animation.effect.getTiming().duration === 320
  ));
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await btn('Меню').click();
  await btn('Настройки').click();
  await page.getByLabel('Версия Hypetrain').getByText('c360879', { exact: true }).waitFor();
  await page.getByText('Автовыбор', { exact: true }).click();
  await page.getByText('Ответ получен').waitFor();
  await shot('settings');
  await btn('Xray').click();
  const xray = page.getByLabel('Конфигурация Xray (JSON)');
  await xray.fill('{');
  await btn('Применить маршрут').click();
  await page.getByText(/Проверьте JSON Xray/).waitFor();
  const config = '{"outbounds":[{"protocol":"freedom"}]}';
  await xray.fill(config);
  await btn('Применить маршрут').click();
  await page.getByText('Маршрут сохранён').waitFor();
  assert.deepEqual(lastProxy, { mode: 'xray', xray: config });
  assert.equal(await xray.inputValue(), '');
  await btn('Tor').click();
  await shot('tor-mobile');
  const bridges = page.getByLabel('Мосты obfs4');
  await bridges.fill('invalid');
  await btn('Применить маршрут').click();
  await page.getByText('Проверьте строку obfs4').waitFor();
  await bridges.fill('obfs4 sample');
  await btn('Применить маршрут').click();
  await page.getByText(/Сохранено. Подключение Tor/).waitFor();
  assert.deepEqual(lastProxy, { mode: 'tor', bridges: 'obfs4 sample' });
  assert.equal(await bridges.inputValue(), '');
  await page.locator('input[aria-describedby="h-knn_k"]').fill('15');
  await page.locator('input[name=explore]').fill('3');
  if (process.env.SCREENSHOTS)
    await page
      .locator('input[name=explore]')
      .locator('xpath=ancestor::section')
      .screenshot({ path: process.env.SCREENSHOTS + '/algorithms.png' });
  await btn('Сохранить').click();
  await page.getByText('Настройки сохранены').waitFor();
  const rankingMode = page.getByLabel('Режим ленты', { exact: true });
  assert.equal(await rankingMode.inputValue(), 'classic');
  await rankingMode.selectOption('fast');
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith('/api/settings') && r.request().method() === 'PUT' && r.ok()),
    btn('Сохранить').click(),
  ]);
  await page.getByText(/Ваши оценки — основной сигнал интереса/).waitFor();
  assert.equal(settings.ranking_mode, 'fast');
  await btn('Меню').click();
  await page.getByText('Все статьи', { exact: true }).first().click();
  await page.getByText('Быстрая лента', { exact: true }).waitFor();
  await page.bringToFront();
  const unreadIndex = articles.findIndex(a => a.user_rating == null);
  assert(unreadIndex >= 0);
  const readPost = page.locator('.post').nth(unreadIndex);
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith('/engagement') && r.ok(), { timeout: 15000 }),
    readPost.click(),
  ]);
  assert(engagements.has(articles[unreadIndex].id));
  await btn('Меню').click();
  await btn('Настройки').click();
  await rankingMode.selectOption('classic');
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith('/api/settings') && r.request().method() === 'PUT' && r.ok()),
    btn('Сохранить').click(),
  ]);
  await page.getByText(/Стабильный порядок/).waitFor();
  assert.equal(settings.ranking_mode, 'classic');
  await btn('Меню').click();
  await page.getByText('Все статьи', { exact: true }).first().click();
  await shot('posts');
  assert(await page.locator('.mobile-bar strong').evaluate((el) => getComputedStyle(el).fontFamily.includes('Hypetrain UI')));
  await page.locator('.post').first().click();
  await shot('mobile');
  fail = false;
  await page.getByRole('slider').click();
  await page.getByText(/Сохранено ·/).waitFor();
  assert.equal(settings.knn_k, 15);
  assert.equal(settings.explore, 3);
  failStats = true;
  await page.reload();
  await page
    .locator('[role=alert]')
    .getByText(/Статистика недоступна/)
    .waitFor();
  assert.equal(await page.locator('.post').count(), 25);
  failStats = false;
  await btn('Проверить снова').click();
  await page.locator('[role=alert]').waitFor({ state: 'hidden' });
  // Current API contract; the UI must not depend on the English MinIO body.
  for (const feed of feeds.slice(0, 2)) {
    feed.last_error_code = 'storage_full';
    feed.last_error = 'Место закончилось';
  }
  await page.reload();
  const storageAlert = page.getByRole('alert');
  await storageAlert.getByText(/В MinIO не хватает места/).waitFor();
  assert.match(await storageAlert.innerText(), /Хабр, Новости науки/);
  assert.doesNotMatch(await storageAlert.innerText(), /Storage backend/);
  assert.equal(await feedButtons.first().locator('svg.text-error').count(), 1);
  await btn('Повторить обработку').click();
  await storageAlert.waitFor({ state: 'hidden' });
  assert.equal(feeds[0].last_error, undefined);
  await btn('Меню').click();
  await btn('Добавить фид').click();
  await page.reload();
  await page.getByLabel('Адрес сайта').waitFor();
  await shot('add-mobile');
  const previewToggle = page.locator('.preview-toggle');
  assert(await previewToggle.evaluate(el => el.getBoundingClientRect().bottom <= innerHeight));
  assert.equal(new URL(page.url()).hash, '#add');
  await page.getByLabel('Адрес сайта').fill('empty.org');
  await btn('Проверить источник').click();
  await page.getByText('Нет публикаций').waitFor();
  assert.equal(await previewToggle.getAttribute('aria-expanded'), 'true');
  await previewToggle.click();
  assert.equal(await previewToggle.getAttribute('aria-expanded'), 'false');
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByLabel('Прокси источника').selectOption('tor');
  await page.getByLabel('Адрес сайта').fill('example.org');
  await btn('Проверить источник').click();
  await page.getByText('Новости сайта').click();
  await btn('Проверить снова').waitFor();
  assert.equal(lastPreview.kind, 'feed');
  assert.equal(lastPreview.proxy, 'tor');
  assert.equal(lastPreview.url, 'https://example.org/feed');
  await page.locator('main').evaluate((el) => (el.scrollTop = 0));
  await shot('add-feed');
  await page.setViewportSize({ width: 1440, height: 530 });
  await page.locator('main').evaluate(el => (el.scrollTop = el.scrollHeight));
  await shot('preview-sticky');
  assert(await page.locator('.preview').evaluate(el => {
    const rect = el.getBoundingClientRect();
    return rect.top >= 0 && rect.top <= 25 && rect.bottom <= innerHeight;
  }));
  assert(await page.locator('.preview-body').evaluate(el => {
    el.scrollTop = el.scrollHeight;
    return el.scrollTop > 0;
  }));
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByLabel('Включать слова').fill('Новости');
  assert(await btn('Добавить в ленту').isDisabled());
  await btn('HTML').click();
  await page.getByLabel('Блок публикации').fill('.post');
  await page.getByLabel('Загружать полный текст').check();
  await page.getByLabel('CSS-селектор текста статьи').fill('.body');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  assert.equal(lastPreview.row, '.post');
  assert.equal(lastPreview.body, '.body');
  await btn('JSON API').click();
  await page.getByLabel('Путь к массиву').fill('posts');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  assert.equal(lastPreview.kind, 'json');
  assert.equal(lastPreview.row, 'posts');
  assert.equal(lastPreview.link, 'url');
  await btn('RSSHub').click();
  const filter = page.getByRole('combobox', { name: 'Поиск по каталогу' });
  await page.getByLabel('Источник RSSHub').click();
  await filter.fill('github.com');
  assert.equal(await page.getByRole('listbox').getByRole('option').count(), 2);
  await filter.fill('/REPOS');
  await filter.press('Enter');
  assert.equal(await page.getByLabel('Маршрут RSSHub').inputValue(), '/github/repos/example');
  await page.getByText('Шаблон: /github/repos/:user').waitFor();
  await page.getByLabel('Маршрут RSSHub').fill('/news');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  assert.equal(lastPreview.kind, 'hub');
  await btn('Reddit API').click();
  await page.getByLabel('Сабреддит', {exact:true}).fill('r/LocalLLaMA');
  await page.getByLabel('Прокси источника').selectOption('direct');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  assert.equal(lastPreview.kind, 'reddit');
  assert.equal(lastPreview.url, 'r/LocalLLaMA');
  assert.equal(lastPreview.proxy, 'direct');
  assert.equal(lastPreview.full, false);
  await page.getByLabel('Прокси источника').selectOption('tor');
  await btn('RSS-Bridge').click();
  const adapter = page.getByLabel('Адаптер', { exact: true });
  await adapter.click();
  await filter.fill('missing');
  await page.getByText('Адаптеры не найдены').waitFor();
  await filter.fill('old.reddit');
  await page.getByRole('option', { name: 'Reddit' }).click();
  assert.equal((await adapter.innerText()).trim(), 'Reddit');
  await page.getByLabel('Subreddit').fill('r/LocalLLaMA');
  await btn('Проверить источник').click();
  await page.getByText(redditError).waitFor();
  assert.equal(await page.getByRole('link', { name: 'Открыть журнал источников' }).getAttribute('href'), '#journal');
  assert.equal(await page.getByRole('link', { name: 'Открыть журнал источников' }).getAttribute('target'), '_blank');
  assert.equal(lastPreview.params.r, 'r/LocalLLaMA');
  await btn('Проверить источник').click();
  await page.getByText('Показаны последние записи из Arctic Shift').waitFor();
  assert.equal(redditAttempts, 2);
  await adapter.click();
  await filter.press('ArrowDown');
  await filter.press('Enter');
  await page.getByLabel('Способ получения').selectOption('Search');
  await page.getByLabel('Query').fill('Hypetrain');
  await adapter.click();
  await filter.fill('red');
  await shot('bridge-search');
  await filter.press('Escape');
  assert.equal(await page.getByLabel('Query').inputValue(), 'Hypetrain');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  await page.locator('main').evaluate((el) => (el.scrollTop = 0));
  await shot('add-bridge');
  await page.getByLabel('Запустить обработку сразу').uncheck();
  await btn('Добавить в ленту').click();
  await btn('Открыть фид').waitFor();
  assert.equal(createdFeed.run, false);
  assert.equal(createdFeed.source.proxy, 'tor');
  assert.equal(createdFeed.source.bridge, 'YoutubeBridge');
  assert.deepEqual(createdFeed.source.params, { duration: '5', s: 'Hypetrain' });
  assert.equal(createdFeed.source.include, 'Новости');
  await btn('Добавить ещё').click();
  assert.equal(await page.getByLabel('Адрес сайта').inputValue(), '');
  await btn('Настройки').click();
  await theme.click();
  await btn('Добавить фид').click();
  assert.equal(await page.getByLabel('Прокси источника').inputValue(), '');
  await page.getByLabel('Адрес сайта').fill('example.org');
  await btn('Проверить источник').click();
  await page.getByText('Новости сайта').waitFor();
  await shot('add-dark');
  await btn('Добавить в ленту').click();
  await btn('Открыть фид').waitFor();
  assert.equal(createdFeed.run, true);
  assert.equal(createdFeed.source.kind, 'auto');
  assert.equal(createdFeed.source.proxy, '');
  await page.locator('.feed-row').nth(0).hover();
  await btn('Редактировать фид Хабр').click();
  assert.equal(await page.getByLabel('Маршрут RSSHub', { exact: true }).inputValue(), '/feed/0');
  await btn('Отмена').click();
  await page.locator('.feed-row').nth(1).hover();
  await btn('Редактировать фид Новости науки').click();
  assert.equal(await page.getByLabel('Блок публикации *').inputValue(), '.story');
  assert.equal(await page.getByLabel('Название фида').inputValue(), 'Новости науки');
  assert.equal(await page.getByLabel('Прокси источника').inputValue(), 'direct');
  await page.getByLabel('Прокси источника').selectOption('proxy');
  await page.getByLabel('Папка', { exact: true }).fill('Разработка');
  await page.getByLabel('Название фида').fill('Наука');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  await page.getByLabel('Включать слова').fill('Космос');
  assert(await btn('Сохранить изменения').isDisabled());
  await btn('Проверить изменения').click();
  await btn('Сохранить изменения').click();
  await btn('Открыть фид').waitFor();
  assert.equal(feeds[1].title, 'Наука');
  assert.equal(feeds[1].source.proxy, 'proxy');
  assert.equal(feeds[1].source.include, 'Космос');
  assert.equal(feeds[1].source.limit, 12);
  assert.equal(feeds[1].source.body, '.text');
  await page.getByTitle('Разработка', { exact: true }).waitFor();
  await page.locator('.feed-row').filter({ hasText: 'Хабр' }).hover();
  await btn('Редактировать фид Хабр').click();
  await page.getByLabel('Папка', { exact: true }).fill(' Разработка ');
  await btn('Изменить только папку').click();
  await page.locator('.post').nth(4).waitFor();
  assert.equal(await page.locator('.post').count(), 5);
  await page.reload();
  await btn('Свернуть папку Разработка').click();
  assert.equal(await page.locator('.feed-row').count(), 3);
  await page.getByTitle('Разработка', { exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 10);
  await page.getByTitle('Без папки', { exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 15);
  const tech = 'Технологии';
  const dev = tech + '/Разработка';
  const leaf = dev + '/Практика';
  const folderButton = (path) => page.locator('nav').getByTitle(path, { exact: true });
  ['Дизайн', 'Наука', tech, dev, leaf].forEach((path) => folders.add(path));
  [dev, 'Наука', tech, 'Дизайн', leaf].forEach((path, i) => { feeds[i].folder = path; });
  await page.setViewportSize({ width: 1520, height: 1020 });
  await page.reload();
  await folderButton(tech).click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 15);
  await page.locator('iframe').waitFor();
  await page.mouse.move(0, 0);
  await shot('folder-tree');
  await folderButton(dev).click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 10);
  await page.locator('iframe').waitFor();
  await page.mouse.move(0, 0);
  await shot('folder-branch');
  const rows = await page.locator('.feed-tree .navi').evaluateAll((buttons) => buttons.map((b) => ({
    icon: b.querySelector('svg, img.feed-icon').getBoundingClientRect().left,
    count: b.querySelector('.num').getBoundingClientRect().right,
  })));
  assert.equal(new Set(rows.map((b) => b.count)).size, 1);
  assert.equal(rows[5].icon, rows[6].icon);
  assert.equal(rows[7].icon, rows[8].icon);
  assert.ok(rows[9].icon > rows[7].icon);
  await folderButton(leaf).click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 5);
  await btn('Свернуть папку ' + dev).click();
  assert.equal(await folderButton(leaf).count(), 0);
  await btn('Добавить подпапку').click();
  const pathInput = page.getByLabel('Название папки', { exact: true });
  assert.equal(await pathInput.inputValue(), '');
  assert.ok(await pathInput.evaluate(el => document.activeElement === el));
  await pathInput.fill('Go');
  await btn('Создать').click();
  await folderButton(leaf + '/Go').hover();
  await btn('Удалить папку ' + leaf + '/Go').click();
  await folderButton(leaf + '/Go').waitFor({ state: 'detached' });
  await folderButton(tech).hover();
  const confirmation = page.waitForEvent('dialog');
  const deletion = btn('Удалить папку ' + tech).click();
  const prompt = await confirmation;
  assert.match(prompt.message(), /Без папки/);
  await prompt.dismiss();
  await deletion;
  await btn('Переименовать папку ' + tech).click();
  const title = page.getByLabel('Название папки', { exact: true });
  assert.equal(await title.inputValue(), tech);
  assert.equal(await page.locator('dialog[open]').count(), 0);
  assert.ok(await title.evaluate((el) => el.closest('.folder-row') && document.activeElement === el &&
    el.selectionStart === 0 && el.selectionEnd === el.value.length));
  await title.fill('Наука');
  assert.equal(await btn('Переименовать').isDisabled(), true);
  await title.press('Escape');
  assert.equal(await title.count(), 0);
  assert.ok(await folderButton(tech).isVisible());
  await folderButton(tech).press('F2');
  await title.fill('Инженерия');
  await shot('rename');
  await title.press('Enter');
  const renamed = 'Инженерия/Разработка/Практика';
  await folderButton(renamed).waitFor();
  assert.equal(await folderButton(renamed).getAttribute('aria-current'), 'page');
  await page.locator('.folder-crumbs').getByText('Инженерия').click();
  await page.waitForFunction(() => document.querySelectorAll('.post').length === 15);
  const roots = () => page.locator('.feed-tree > li > .folder-row > .navi').evaluateAll((rows) => rows.map(b => b.title));
  const dragFolder = async (path, target, y = 18) => {
    await folderButton(path).dragTo(target, { targetPosition: { x: 22, y } });
    await page.locator('.feed-tree[aria-busy="false"]').waitFor();
  };
  await dragFolder('Инженерия', folderButton('Дизайн'), 3);
  assert.deepEqual(await roots(), ['Инженерия', 'Дизайн', 'Наука']);
  await page.reload();
  await folderButton(renamed).click();
  assert.deepEqual(await roots(), ['Инженерия', 'Дизайн', 'Наука']);
  await dragFolder('Инженерия', folderButton('Наука'));
  await folderButton('Наука/' + renamed).waitFor();
  assert.equal(await folderButton('Наука/' + renamed).getAttribute('aria-current'), 'page');
  assert.equal(feeds[4].folder, 'Наука/' + renamed);
  await page.reload();
  await folderButton('Наука/' + renamed).waitFor();
  // The root target appears only after dragstart.
  const origin = await folderButton('Наука/Инженерия').boundingBox();
  await page.mouse.move(origin.x + 20, origin.y + 15);
  await page.mouse.down();
  await page.mouse.move(origin.x + 20, origin.y + 5, { steps: 3 });
  await page.locator('.root-drop').hover();
  await page.mouse.up();
  await folderButton(renamed).waitFor();
  assert.deepEqual(await roots(), ['Дизайн', 'Наука', 'Инженерия']);
  failMove = true;
  await dragFolder('Дизайн', folderButton('Наука'), 35);
  await page.getByText('Дерево папок изменилось').waitFor();
  assert.deepEqual(await roots(), ['Дизайн', 'Наука', 'Инженерия']);
  failMove = false;
  await folderButton('Инженерия').hover();
  await btn('Переместить папку Инженерия').press('Enter');
  const moveDialog = page.getByRole('dialog');
  assert.equal(await moveDialog.locator('select').first().getByText(renamed).count(), 0);
  await moveDialog.getByLabel('Положение').selectOption({ value: 'Дизайн' });
  await moveDialog.getByRole('button', { name: 'Переместить' }).press('Enter');
  await page.waitForFunction(() => document.querySelector('.feed-tree .navi')?.title === 'Инженерия');
  await page.reload();
  await folderButton(renamed).waitFor();
  assert.deepEqual(await roots(), ['Инженерия', 'Дизайн', 'Наука']);
  await page.setViewportSize({ width: 390, height: 844 });
  await btn('Меню').click();
  await folderButton(renamed).waitFor();
  await shot('tree-mobile');
  await folderButton('Дизайн').hover();
  await btn('Переместить папку Дизайн').click();
  await moveDialog.getByLabel('Куда').selectOption({ value: 'Инженерия' });
  await moveDialog.getByLabel('Положение').selectOption({ value: 'Инженерия/Разработка' });
  await moveDialog.getByRole('button', { name: 'Переместить' }).click();
  await folderButton('Инженерия/Дизайн').waitFor();
  assert.equal(feeds[3].folder, 'Инженерия/Дизайн');
  await page.setViewportSize({ width: 1440, height: 900 });
  feeds[3].source = {kind:'bridge', bridge:'RedditBridge', params:{r:'LocalLLaMA'}, proxy:'xray', name:feeds[3].title, limit:30};
  const oldFeedId = feeds[3].id;
  const oldPosts = articles.filter(a=>a.feed_id===oldFeedId).map(a=>[a.id,a.user_rating]);
  await page.reload();
  await page.locator('.feed-row').filter({hasText: feeds[3].title}).hover();
  await btn('Редактировать фид '+feeds[3].title).click();
  await btn('Reddit API').click();
  assert.equal(await page.getByLabel('Сабреддит',{exact:true}).inputValue(),'LocalLLaMA');
  assert.equal(await page.getByLabel('Прокси источника').inputValue(),'xray');
  assert(await btn('Проверить источник').isDisabled());
  await page.getByLabel('Прокси источника').selectOption('direct');
  await btn('Проверить источник').click();
  await btn('Проверить снова').waitFor();
  await btn('Сохранить изменения').click();
  await btn('Открыть фид').waitFor();
  assert.equal(feeds[3].id,oldFeedId);
  assert.equal(feeds[3].source.kind,'reddit');
  assert.deepEqual(articles.filter(a=>a.feed_id===oldFeedId).map(a=>[a.id,a.user_rating]),oldPosts);
  await btn('Журнал источников').click();
  const journalPanel = page.getByRole('region', { name: 'Журнал источников' });
  const events = journalPanel.locator('.journal-event');
  await events.first().waitFor();
  assert.equal(await events.count(), 3);
  assert.equal(journalRequests, 1);
  await journalPanel.getByText('HTTP 503', { exact: true }).waitFor();
  await journalPanel.getByText('Контейнер источника не найден (DNS)', { exact: true }).waitFor();
  assert.equal(await journalPanel.getByText('Фид', { exact: true }).count(), 1);
  assert.equal((await journalPanel.innerText()).includes('DO-NOT-SHOW-934'), false);
  assert.equal((await journalPanel.innerText()).includes('secret.invalid'), false);
  await journalPanel.getByLabel('Результат').selectOption('error');
  assert.equal(await events.count(), 2);
  await journalPanel.getByLabel('Источник').selectOption('rsshub/twitter');
  assert.equal(await events.count(), 1);
  await journalPanel.getByLabel('Транспорт').selectOption('proxy');
  await journalPanel.getByText('Нет событий по выбранным фильтрам.').waitFor();
  await journalPanel.getByRole('button', { name: 'Сбросить фильтры' }).click();
  assert.equal(await events.count(), 3);
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await events.first().getByRole('button', { name: 'Копировать запись' }).click();
  await journalPanel.getByText('Запись скопирована.').waitFor();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  assert.equal(JSON.parse(copied).http_status, 503);
  assert.equal(copied.includes('DO-NOT-SHOW-934'), false);
  assert.equal(copied.includes('secret.invalid'), false);
  await shot('journal-wide');
  await page.setViewportSize({ width: 390, height: 844 });
  await shot('journal-mobile');
  assert.equal(journalRequests, 1);
  failJournal = true;
  await journalPanel.getByRole('button', { name: 'Обновить журнал' }).click();
  await journalPanel.getByText(/Не удалось загрузить журнал/).waitFor();
  assert.equal((await journalPanel.innerText()).includes('DO-NOT-SHOW-934'), false);
  failJournal = false;
  journal = [];
  await journalPanel.getByRole('button', { name: 'Повторить' }).click();
  await journalPanel.getByText('Журнал пока пуст. Проверьте или обновите источник.').waitFor();
  assert.equal(journalRequests, 3);
  await btn('Меню').click();
  await btn('Дашборд').click();
  await btn('Меню').click();
  await btn('Журнал источников').click();
  await journalPanel.getByText('Журнал пока пуст. Проверьте или обновите источник.').waitFor();
  assert.equal(journalRequests, 4);
  buildVersion = 'unknown';
  await btn('Меню').click();
  await btn('Настройки').click();
  await page.getByLabel('Версия Hypetrain').getByText('не определена', { exact: true }).waitFor();
  assert.equal(errors.length, 0);
  console.log('UI smoke checks passed');
} finally {
  await browser.close();
  await server.close();
}
