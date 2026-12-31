import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { chromium } from 'playwright';
import { preview } from 'vite';
import { fileURLToPath } from 'node:url';
import { statSync } from 'node:fs';
import { validateFontBytes, MAX_FONT_BYTES } from '../src/ui-fonts.js';

const fontFile = (weight) => fileURLToPath(new URL(`../node_modules/@fontsource/pt-sans/files/pt-sans-cyrillic-${weight}-normal.woff2`, import.meta.url));
let browser, server;
before(async () => {
  server = await preview({ preview: { host: '127.0.0.1', port: 0 } });
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(async () => { await browser?.close(); await server?.close(); });

async function actualFont(page, locator, expected) {
  await page.evaluate(() => document.fonts.ready);
  await locator.evaluate(e => e.setAttribute('data-font-test', 'true'));
  const cdp = await page.context().newCDPSession(page);
  try {
    await cdp.send('DOM.enable');await cdp.send('CSS.enable');
    const { root } = await cdp.send('DOM.getDocument');
    const { nodeId } = await cdp.send('DOM.querySelector', { nodeId: root.nodeId, selector: '[data-font-test="true"]' });
    const { fonts } = await cdp.send('CSS.getPlatformFontsForNode', { nodeId });
    assert.ok(fonts.some(f => f.isCustomFont && f.glyphCount > 0 && expected.test(f.familyName)), JSON.stringify(fonts));
  } finally { await cdp.detach();await locator.evaluate(e => e.removeAttribute('data-font-test')); }
}

function message(page, name) { return page.getByRole('region', { name: 'Шрифт интерфейса' }).getByText(name, {exact: true}); }
async function stored(page) {
  return page.evaluate(() => new Promise((resolve, reject) => {
    const req = indexedDB.open('hypetrain-ui-font', 1);
    req.onerror = () => reject(req.error);
    req.onsuccess = () => { const db = req.result;const get=db.transaction('fonts').objectStore('fonts').get('interface');get.onsuccess=()=>{const value=get.result;db.close();resolve(value?.faces.map(f=>({name:f.name,weight:f.weight,size:f.bytes.byteLength})) ?? null);};get.onerror=()=>{db.close();reject(get.error);}; };
  }));
}

test('font size, signature and table bounds are checked before parsing', () => {
  assert.throws(() => validateFontBytes(new ArrayBuffer(MAX_FONT_BYTES + 1)), /размер/);
  assert.throws(() => validateFontBytes(new TextEncoder().encode('<html>not a font</html>').buffer), /Выберите файл/);
  const bad = new ArrayBuffer(48);const dv=new DataView(bad);dv.setUint32(0,0x774f4632);dv.setUint32(8,47);dv.setUint16(12,1);assert.throws(()=>validateFontBytes(bad),/Повреждённый/);
  const sfnt = new ArrayBuffer(28);const d=new DataView(sfnt);d.setUint32(0,0x00010000);d.setUint16(4,1);d.setUint32(20,28);d.setUint32(24,5);assert.throws(()=>validateFontBytes(sfnt),/Повреждённый/);
});

for (const width of [1440,390]) test(`${width}px: local font preview, invalid file, apply, reload and reset without API writes`, async t => {
  const ctx = await browser.newContext({ viewport: {width,height:844}, hasTouch:width<500, reducedMotion:'reduce' });t.after(()=>ctx.close());
  const p=await ctx.newPage();p.setDefaultTimeout(7000);const writes=[];const errors=[];p.on('pageerror',e=>errors.push(e));
  await p.route('**/api/**',async r=>{
    const key=new URL(r.request().url()).pathname.slice(5);if(r.request().method()!=='GET') writes.push(key);
    const status={running:false};const fixtures={settings:{ranking_mode:'classic',cron:'*/30 * * * *',embed_model:'qwen3-embedding:4b'},stats:{progress:status},progress:status,articles:[],feeds:[],folders:{paths:[],revision:'one'}};
    return r.fulfill({json:fixtures[key]??{}});
  });
  await p.goto(server.resolvedUrls.local[0]+'#settings');const card=p.getByRole('region',{name:'Шрифт интерфейса'});const heading=p.locator('#cfg h1');
  const regular=card.getByLabel('Файл Обычный · 400',{exact:true});const bold=card.getByLabel('Файл Жирный · 700',{exact:true});const apply=card.getByRole('button',{name:'Применить шрифт'});const reset=card.getByRole('button',{name:'Вернуть Inter'});
  await regular.waitFor({state:'attached'});assert.ok(await apply.isDisabled());await actualFont(p,heading,/^Inter$/);assert.equal(await stored(p),null);
  await regular.setInputFiles({name:'broken.woff2',mimeType:'font/woff2',buffer:Buffer.from('not a font at all')});await card.getByRole('alert').getByText('Выберите файл WOFF2, WOFF, TTF или OTF.').waitFor();assert.ok(await apply.isDisabled());
  await regular.setInputFiles(fontFile(400));await card.getByText('pt-sans-cyrillic-400-normal.woff2',{exact:true}).waitFor();await bold.setInputFiles(fontFile(700));await card.getByText('pt-sans-cyrillic-700-normal.woff2',{exact:true}).waitFor();
  const sample=card.getByLabel('Предпросмотр шрифта').locator('p').nth(1);await actualFont(p,sample,/PT Sans/);await actualFont(p,heading,/^Inter$/);assert.equal(await stored(p),null);
  await apply.click();await message(p,'Шрифт применён в этом браузере.').waitFor();await actualFont(p,heading,/PT Sans/);assert.deepEqual(await stored(p),[400,700].map(weight=>({name:`pt-sans-cyrillic-${weight}-normal.woff2`,weight:String(weight),size:statSync(fontFile(weight)).size})));
  await p.reload();await card.getByText('Подключён свой шрифт',{exact:true}).waitFor();await actualFont(p,heading,/PT Sans/);
  await regular.setInputFiles({name:'corrupt.ttf',mimeType:'font/ttf',buffer:Buffer.from('not a font unchanged')});await card.getByRole('alert').waitFor();await actualFont(p,heading,/PT Sans/);assert.equal((await stored(p)).length,2);
  // Reset deletes bytes atomically and restores the bundled licensed fallback.
  await reset.click();await message(p,'Возвращён шрифт Inter.').waitFor();await actualFont(p,heading,/^Inter$/);assert.equal(await stored(p),null);
  await p.reload();await regular.waitFor({state:'attached'});await actualFont(p,heading,/^Inter$/);assert.equal(await stored(p),null);assert.ok(await p.locator('#cfg').evaluate(e=>e.scrollWidth<=e.clientWidth+1));assert.deepEqual(writes,[]);assert.deepEqual(errors,[]);
});
