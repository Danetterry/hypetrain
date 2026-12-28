// Launched by TestSourceReviewRefreshIntegration with a local Go server and
// an isolated PostgreSQL schema. Exercises actual HTTP responses, no API mocks.
import assert from 'node:assert/strict';
import { chromium } from 'playwright';

const base = new URL(process.argv[2]);
assert.equal(base.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
const errors = [];
const follow = (page) => {
  page.setDefaultTimeout(10000);
  page.on('pageerror', err => errors.push(String(err)));
};
try {
  const pages = [];
  for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
    const page = await browser.newPage({ viewport });
    follow(page);
    await page.goto(base.href);
    const warning = page.getByRole('alert').getByText(/В MinIO не хватает места/);
    await warning.waitFor();
    assert.match(await warning.innerText(), /Фиды.*Reddit r\/Fixture/);
    const retry = page.getByRole('alert').getByRole('button', { name: 'Повторить обработку' });
    assert(await retry.isEnabled());
    pages.push(page);
  }
  const mobile = pages[1];
  const ack = mobile.waitForResponse(r => new URL(r.url()).pathname === '/api/run' && r.request().method() === 'POST');
  await mobile.getByRole('button', { name: 'Повторить обработку' }).click();
  assert.equal((await ack).status(), 202);
  for (const page of pages) {
    const deadline = Date.now() + 10_000;
    let rows;
    while (Date.now() < deadline) {
      rows = await (await page.request.get(new URL('/api/feeds', base).href)).json();
      if (rows.length === 1 && !rows[0].last_error_code && !rows[0].last_error && rows[0].articles === 1) break;
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    assert.equal(rows[0]?.articles, 1, JSON.stringify(rows));
    assert(!rows[0].last_error && !rows[0].last_error_code);
    await page.reload();
    await page.getByRole('button', { name: 'Повторить обработку' }).waitFor({ state: 'hidden' });
    // App navigation also initializes form state; a hash-only jump is not a click.
    if (page.viewportSize().width < 768) await page.getByRole('button', { name: 'Меню', exact: true }).click();
    await page.getByRole('button', { name: 'Добавить фид', exact: true }).click();
    await page.getByLabel('Адрес сайта').fill('https://review-fixture.invalid/post');
    const resolving = page.waitForResponse(r => new URL(r.url()).pathname === '/api/resolve');
    await page.getByRole('button', { name: 'Проверить источник', exact: true }).click();
    const resp = await resolving;
    assert.equal(resp.status(), 502);
    assert.doesNotMatch(await resp.text(), /PRIVATE-SYNTHETIC-CANARY|127\.0\.0\.1|\/api\/radar\/rules/);
    await page.getByText(/Поиск RSSHub недоступен/).waitFor();
    assert.doesNotMatch(await page.locator('body').innerText(), /PRIVATE-SYNTHETIC-CANARY/);
    const opened = page.waitForEvent('popup');
    await page.locator('.add-feed').getByRole('link', { name: 'Журнал источников', exact: true }).click();
    const log = await opened; follow(log);
    const event = log.locator('.journal-event').filter({ hasText: 'Поиск маршрутов RSSHub' }).first();
    await event.getByText('HTTP 503', { exact: true }).waitFor();
    assert.doesNotMatch(await log.locator('body').innerText(), /PRIVATE-SYNTHETIC-CANARY|\/api\/radar\/rules/);
    await log.close();
  }
  assert.deepEqual(errors, []);
  console.log('Desktop 1440x900 + mobile 390x844: S3 write failure → feed warning/name → retry → saved article; failed route search → redacted HTTP 503 in journal');
} finally {
  await browser.close();
}
