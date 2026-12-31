import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { chromium } from 'playwright';
import { preview } from 'vite';
let browser, server;
before(async()=>{
  server=await preview({preview:{host:'127.0.0.1',port:0}});
  browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH});
});
after(async()=>{await browser?.close();await server?.close();});
const valid={title:'Рабочий фид',count:1,items:[{title:'Свежая статья',url:'https://example.test/post',content_text:'Текст'}]};
async function setup(t,width){
  const ctx=await browser.newContext({viewport:{width,height:844},hasTouch:width===390,reducedMotion:'reduce'});
  t.after(()=>ctx.close());
  const p=await ctx.newPage();p.setDefaultTimeout(2500);
  const state={bad:false,autoChoice:false,radarBad:false,servers:[{id:'fixed:0',label:'Сервер 1'}],previews:[],writes:[]},errors=[];
  p.on('pageerror',e=>errors.push(e.message));
  await p.route('**/api/**',async r=>{
    const key=new URL(r.request().url()).pathname.slice(5);
    if(key==='feeds/preview'){
      const body=r.request().postDataJSON();state.previews.push(body);
      return r.fulfill({json:state.bad ? {title:'Сломанный ответ',count:2,items:null}
        : state.autoChoice && body.kind==='auto' ? {title:'Каталог',count:0,items:null,choices:[{title:'Новости',route:'/news/latest'}]} : valid});
    }
    if(key==='feeds'&&r.request().method()==='POST'){
      state.writes.push(r.request().postDataJSON());
      return r.fulfill({status:204,headers:{'X-Feed-ID':'3'}});
    }
    const data={articles:[],feeds:[],folders:{paths:[],revision:'1'},settings:{ranking_mode:'classic'},
      health:{feed_proxy:{servers:state.servers}},'hub-routes':{},resolve:state.radarBad ? {unexpected:true} : []};
    return r.fulfill({json:data[key]??{}});
  });
  await p.goto(server.resolvedUrls.local[0]+'#add');
  return{p,state,errors};
}
const button=(p,name)=>p.getByRole('button',{name,exact:true});
const proxy=p=>p.getByLabel('Прокси источника');
const panel=p=>p.getByRole('complementary',{name:'Предпросмотр фида'});
const check=p=>button(p,'Проверить источник');
const save=p=>button(p,'Добавить в ленту');

for(const width of [1440,390])test(width+'px: all preview actions enforce the explicit direct route for the Reddit API', async t=>{
  const {p,state,errors}=await setup(t,width);
  await button(p,'Reddit API').click();
  await p.getByLabel('Сабреддит').fill('r/LocalLLaMA');
  await proxy(p).selectOption('xray');
  assert.ok(await check(p).isDisabled());
  assert.ok(await button(p,'Обновить предпросмотр').isDisabled());
  await p.getByText('Для Reddit API выберите прокси «Напрямую».',{exact:true}).waitFor();
  assert.equal(state.previews.length,0);
  await proxy(p).selectOption('direct');
  await button(p,'Обновить предпросмотр').click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.equal(state.previews.length,1);assert.equal(state.previews[0].proxy,'direct');assert.deepEqual(errors,[]);
});

test('a fixed proxy from a direct source cannot accidentally be submitted with an adapter',async t=>{
  const {p,state,errors}=await setup(t,1440);
  await button(p,'RSS / Atom').click();
  await p.getByLabel('Адрес ленты').fill('https://example.test/feed');
  await proxy(p).selectOption('fixed:0');
  await button(p,'RSSHub').click();
  await p.getByLabel('Маршрут RSSHub').fill('/hackernews/best');
  assert.equal(await proxy(p).inputValue(),'fixed:0');
  assert.ok(await check(p).isDisabled());
  assert.ok(await button(p,'Обновить предпросмотр').isDisabled());
  assert.equal(state.previews.length,0);
  await proxy(p).selectOption('xray');
  await check(p).click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.equal(state.previews[0].proxy,'xray');assert.deepEqual(errors,[]);
});

test('if a selected saved proxy disappears after preview, do not allow submitting the obsolete source',async t=>{
  const {p,state,errors}=await setup(t,1440);
  await button(p,'RSS / Atom').click();
  await p.getByLabel('Адрес ленты').fill('https://example.test/feed');
  await proxy(p).selectOption('fixed:0');
  await check(p).click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.ok(await save(p).isEnabled());
  state.servers=[];
  await Promise.all([p.waitForResponse(r=>r.url().endsWith('/api/health')),button(p,'Обновить').click()]);
  await p.getByText('Выберите другой маршрут. Сохранённый прокси недоступен.',{exact:true}).waitFor();
  assert.ok(await save(p).isDisabled());assert.equal(state.writes.length,0);
  await proxy(p).selectOption('direct');
  await panel(p).getByRole('button',{name:'Проверить изменения',exact:true}).click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  await save(p).click();
  await p.getByRole('button',{name:'Открыть фид',exact:true}).waitFor();
  assert.equal(state.writes.length,1);assert.equal(state.writes[0].source.proxy,'direct');assert.deepEqual(errors,[]);
});

test('390px: valid JSON with an incompatible preview shape permits retry instead of breaking the form',async t=>{
  const {p,state,errors}=await setup(t,390);
  await button(p,'RSS / Atom').click();
  await p.getByLabel('Адрес ленты').fill('https://example.test/feed');
  await p.getByLabel('Название фида').fill('Мой источник');
  state.bad=true;
  await check(p).click();
  await panel(p).getByRole('alert').filter({hasText:'Сервер вернул некорректный предпросмотр'}).waitFor();
  assert.ok(await save(p).isDisabled());
  assert.deepEqual(errors,[]);assert.equal(state.writes.length,0);
  state.bad=false;
  await panel(p).getByRole('button',{name:'Повторить проверку',exact:true}).click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.equal(await p.getByLabel('Название фида').inputValue(),'Мой источник');
  assert.ok(await save(p).isEnabled());assert.equal(state.previews.length,2);assert.deepEqual(errors,[]);
});

test('an auto-discovered adapter route is offered without changing a previously selected proxy or making an invalid request',async t=>{
  const {p,state,errors}=await setup(t,1440);
  state.autoChoice=true;
  await p.getByLabel('Адрес сайта').fill('https://example.test');
  await proxy(p).selectOption('fixed:0');
  await check(p).click();
  // Choices-only response intentionally allows null items; it is not a preview
  // of an actual feed yet and cannot directly be saved.
  await panel(p).getByRole('button',{name:/Новости.*news\/latest/}).click();
  await p.getByLabel('Маршрут RSSHub').waitFor();
  assert.equal(await p.getByLabel('Маршрут RSSHub').inputValue(),'/news/latest');
  assert.equal(await proxy(p).inputValue(),'fixed:0');
  assert.ok(await check(p).isDisabled());
  assert.equal(state.previews.length,1);assert.equal(state.writes.length,0);
  await proxy(p).selectOption('xray');
  await check(p).click();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.equal(state.previews.length,2);assert.equal(state.previews[1].url,'/news/latest');
  assert.deepEqual(errors,[]);
});

test('a malformed discovery catalogue does not break an otherwise valid feed preview',async t=>{
  const {p,state,errors}=await setup(t,390);
  state.radarBad=true;
  await p.getByLabel('Адрес сайта').fill('https://example.test/feed');
  await check(p).click();
  await panel(p).getByText(/Сервер вернул неожиданный каталог маршрутов/).waitFor();
  await panel(p).getByText('Свежая статья',{exact:true}).waitFor();
  assert.ok(await save(p).isEnabled());assert.deepEqual(errors,[]);
});
