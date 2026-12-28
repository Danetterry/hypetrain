import assert from 'node:assert/strict';
import { chromium } from 'playwright';
const base = new URL(process.argv[2]);
assert.equal(base.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
const errors = [];
const sessionOf = (url) => new URL(url).searchParams.get('session');
const isSlate = (r) => new URL(r.url()).pathname === '/api/articles' && sessionOf(r.url());

try {
  for (const viewport of [{width:1440,height:900},{width:390,height:844}]) {
    const mobile = viewport.width < 768;
    const page = await browser.newPage({viewport});
    page.setDefaultTimeout(12_000);
    page.on('pageerror',e=>errors.push(String(e)));
    const initial = page.waitForResponse(isSlate);
    await page.goto(base.href);
    const initialResponse = await initial;
    assert.equal(initialResponse.status(),200);
    const session = sessionOf(initialResponse.url());
    const rows = await initialResponse.json();
    assert(rows.length >= 9 && rows[0].selection_reason === 'cold' && !rows[0].embedded && rows[0].final_score === null);
    assert(new Set(rows.slice(0,4).map(a=>a.feed_id)).size===2);
    const post = page.locator('.post').filter({hasText:rows[0].title}).first();
    await post.waitFor();
    assert.match(await post.innerText(),/Адаптация/);
    assert.equal(await page.getByText('Датасет',{exact:true}).count(),0);
    if (mobile) await post.click();
    const slider=page.getByRole('slider',{name:'Моя оценка',exact:true});
    await slider.waitFor();
    // On desktop the first article opens automatically; on mobile we opened it.
    const rating=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/articles/'+rows[0].id+'/rating' && r.request().method()==='POST');
    const updated=page.waitForResponse(r=>isSlate(r)&&sessionOf(r.url())!==session);
    await slider.focus();
    await page.keyboard.press('5');
    const saved=await rating;
    assert.equal(saved.status(),204);
    const reranked=await updated;
    const next=await reranked.json();
    assert.equal(next.find(a=>a.id===rows[0].id)?.user_rating,5);
    assert.notEqual(next[0].id,rows[0].id);
    await page.keyboard.press('Escape');
    if (mobile) await page.getByRole('button',{name:'Меню',exact:true}).click();
    await page.getByRole('button',{name:'Дашборд',exact:true}).click();
    await page.getByText('Стартовая адаптация',{exact:true}).waitFor();
    assert.equal(await page.getByText('Вес стартовых данных',{exact:true}).count(),0);
    if (mobile) await page.getByRole('button',{name:'Меню',exact:true}).click();
    await page.getByRole('button',{name:'Настройки',exact:true}).click();
    await page.getByText('Сглаживание фида',{exact:true}).waitFor();
    assert.equal(await page.locator('[name=seed_until]').count(),0);
    await page.close();
  }
  assert.deepEqual(errors,[]);
  console.log('Chromium desktop 1440x900 and mobile 390x844: user feed coverage before embeddings, explicit rating -> new session, real adaptive status and no dataset controls');
} finally {
  await browser.close();
}
