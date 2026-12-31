// Public UI + local mutable tree fixture; never deletes outside this browser test.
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
async function setup(t, width) {
  const ctx = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: width < 500, reducedMotion: 'reduce' });
  t.after(() => ctx.close());
  const page = await ctx.newPage();
  page.setDefaultTimeout(3000);
  const writes = [];
  let paths = ['Фото', 'Архив', 'Архив/Фото', 'Архив/Ещё', 'Другое'];
  const rev = () => ({ paths, revision: JSON.stringify(paths) });
  await page.route('**/api/**', async r => {
    const key = new URL(r.request().url()).pathname.slice(5);
    const method = r.request().method();
    if (key === 'folders') {
      if (method === 'GET') return r.fulfill({ json: rev() });
      const body = r.request().postDataJSON();
      writes.push([method, body]);
      if (method === 'DELETE') {
        paths = paths.filter(s => s !== body.path && !s.startsWith(body.path + '/'));
      } else if (method === 'PUT') {
        const target = body.parent + '/' + body.path;
        if (paths.includes(target)) return r.fulfill({ status: 409, body: 'Конфликт имён' });
        paths = paths.filter(s => s !== body.path).concat(target);
      }
      return r.fulfill({ json: rev() });
    }
    const data = { articles: [], feeds: [], settings: { ranking_mode: 'classic' } };
    return r.fulfill({ json: data[key] ?? {} });
  });
  await page.goto(server.resolvedUrls.local[0]);
  if (width < 500) await page.getByRole('button', { name: 'Меню', exact: true }).click();
  return { page, writes };
}
for (const width of [1440, 390]) {
  test(width + 'px: occupied folder name is explained before submit; valid alternate still saves', async t => {
    const { page, writes } = await setup(t, width);
    const label = page.getByTitle('Фото', { exact: true });
    if (width > 500) await label.hover();
    await page.getByRole('button', { name: 'Переместить папку Фото', exact: true }).click();
    const dialog = page.getByRole('dialog');
    const dest = dialog.getByLabel('Куда');
    const save = dialog.getByRole('button', { name: 'Переместить', exact: true });
    await dest.selectOption('Архив');
    await dialog.getByRole('alert').filter({ hasText: 'Архив/Фото' }).waitFor();
    assert.ok(await save.isDisabled());
    assert.equal(writes.length, 0);
    await dest.selectOption('Другое');
    await save.click();
    await page.getByTitle('Другое/Фото', { exact: true }).waitFor();
    assert.equal(writes.length, 1);
    assert.equal(writes[0][1].parent, 'Другое');
  });
  test(width + 'px: cancelling deletion keeps an empty folder hierarchy intact', async t => {
    const { page, writes } = await setup(t, width);
    const root = page.getByTitle('Архив', { exact: true });
    if (width > 500) await root.hover();
    let question;
    page.once('dialog', async d => { question = d.message(); await d.dismiss(); });
    await page.getByRole('button', { name: 'Удалить папку Архив', exact: true }).click();
    assert.match(question ?? '', /Архив/);
    assert.match(question, /2/);
    assert.equal(writes.length, 0);
    await page.getByTitle('Архив/Фото', { exact: true }).waitFor();
    page.once('dialog', d => d.accept());
    if (width > 500) await root.hover();
    await page.getByRole('button', { name: 'Удалить папку Архив', exact: true }).click();
    await root.waitFor({ state: 'detached' });
    assert.equal(writes.length, 1);
    assert.deepEqual(writes[0], ['DELETE', { path: 'Архив', confirmed: false }]);
  });
}

test('desktop drag shows the conflict without submitting a move', async t => {
  const { page, writes } = await setup(t, 1440);
  const start = await page.getByTitle('Фото', { exact: true }).boundingBox();
  await page.mouse.move(start.x + 25, start.y + 15);
  await page.mouse.down();
  await page.mouse.move(start.x + 25, start.y + 4, { steps: 4 });
  const dest = page.getByTitle('Архив', { exact: true });
  const box = await dest.boundingBox();
  await page.mouse.move(box.x + 24, box.y + box.height / 2, { steps: 5 });
  await page.mouse.move(box.x + 26, box.y + box.height / 2);
  await page.locator('.folder-row[data-drop="conflict"]').getByText('Имя занято').waitFor();
  await page.mouse.up();
  assert.equal(writes.length, 0);
  await page.getByTitle('Фото', { exact: true }).waitFor();
});
