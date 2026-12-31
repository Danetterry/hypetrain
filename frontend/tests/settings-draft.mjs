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

for (const width of [1440, 390]) test(width + 'px: discard restores saved settings without writes, including during a job', async t => {
  const ctx = await browser.newContext({ viewport: { width, height: 844 }, reducedMotion: 'reduce', hasTouch: width < 500 });
  t.after(() => ctx.close());
  const p = await ctx.newPage();
  p.setDefaultTimeout(3000);
  const writes = [];
  const busy = width === 390;
  await p.route('**/api/**', async r => {
    const key = new URL(r.request().url()).pathname.slice(5);
    if (['PUT','DELETE','PATCH','POST'].includes(r.request().method())) writes.push(key);
    const status = { running: busy, work: { stage: 'Обработка', done: 1, total: 10 } };
    const fixtures = { settings: { ranking_mode: 'classic', cron: '*/30 * * * *', embed_model: 'qwen3-embedding:4b' },
      stats: { progress: status, embedded: 30 }, progress: status, articles: [], feeds: [], folders: { paths: [], revision: 'one' } };
    return r.fulfill({ json: fixtures[key] ?? {} });
  });
  await p.goto(server.resolvedUrls.local[0] + '#settings');
  const form = p.locator('#cfg');
  const cron = form.getByLabel('Расписание (cron)', { exact: true });
  const mode = form.getByLabel('Режим ленты');
  const model = form.getByRole('button', { name: /0.6B/i });
  const save = form.getByRole('button', { name: 'Сохранить', exact: true });
  await cron.fill('15 * * * *');
  await mode.selectOption('fast');
  await model.click();
  if (busy) {
    await form.getByText('Сохранение будет доступно после завершения обработки.').waitFor();
    assert.ok(await save.isDisabled());
  }
  await form.getByRole('button', { name: 'Отменить изменения', exact: true }).click();
  assert.equal(await cron.inputValue(), '*/30 * * * *');
  assert.equal(await mode.inputValue(), 'classic');
  assert.equal(await form.getByLabel('Embedding-модель', { exact: true }).inputValue(), 'qwen3-embedding:4b');
  assert.ok(await save.isDisabled());
  await p.getByText('Несохранённые изменения отменены', { exact: true }).waitFor();
  assert.deepEqual(writes, []);
  assert.ok(await form.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
});
