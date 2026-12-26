// Launched by TestReaderLatency against a local, isolated Go server.
import assert from 'node:assert/strict';
import { chromium } from 'playwright';

const origin = process.argv[2];
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
  page.setDefaultTimeout(9000);
  const articles = Array.from({ length: 8 }, (_, i) => ({
    id: i + 1, title: 'Test ' + (i + 1), feed_id: 1, feed: 'Synthetic', published_at: '2026-12-11T12:00:00Z',
  }));
  const fixtures = { '/api/articles': articles, '/api/folders': { paths: [], revision: 'fixture' }, '/api/feeds': [] };
  let delayed = 0;
  await page.route('**/*', async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    if (!url.pathname.startsWith('/api/') || /^\/api\/articles\/\d+$/.test(url.pathname)) return route.continue();
    if (url.pathname === '/api/media') {
      if (/\/[234]$/.test(url.searchParams.get('url'))) {
        delayed++;
        await new Promise(resolve => setTimeout(resolve, 5000));
      }
      return route.fulfill({ status: 204 });
    }
    return route.fulfill({ json: fixtures[url.pathname] ?? {} });
  });
  await page.goto(origin);
  await page.waitForFunction(() => document.querySelector('iframe')?.offsetHeight > 30);
  for (const [scenario, ids] of [['slow image', [2, 3, 4]], ['cold', [5, 6, 7]], ['repeat', [5, 6, 7]]]) {
    const samples = [];
    for (const id of ids) {
      const ms = await page.evaluate(async (id) => {
        const start = performance.now();
        document.querySelectorAll('.post')[id - 1].click();
        while (performance.now() - start < 8000) {
          await new Promise(requestAnimationFrame);
          const frame = document.querySelector('iframe');
          if (frame?.contentDocument?.querySelector('p')?.textContent === 'Body ' + id &&
              frame.offsetHeight > 30 && Number(getComputedStyle(frame.closest('.paper')).opacity) > 0)
            return Math.round(performance.now() - start);
        }
        throw new Error('Article did not become visible');
      }, id);
      samples.push(ms);
    }
    console.log(scenario, samples, 'median (ms)', [...samples].sort((a, b) => a - b)[1]);
  }
  assert.equal(delayed, 3);
} finally {
  await browser.close();
}
