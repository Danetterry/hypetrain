import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { chromium } from 'playwright';
import { preview } from 'vite';
let server, browser;
before(async () => {
  server=await preview({preview: {host:'127.0.0.1',port:0}});
  browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH});
});
after(async()=>{await browser?.close();await server?.close();});
const gate=()=>{let release; const promise=new Promise(r=>release=r);return{promise,release};};
const feed=(id,title,folder)=>({id,title,folder,route:'/demo/'+id,articles:1});
const post=(id,title)=>({id,feed_id:id,feed:title,title,published_at:'2026-12-31T09:00:00Z'});
async function setup(t,width) {
  const ctx=await browser.newContext({viewport:{width,height:844},hasTouch:width===390,reducedMotion:'reduce'});
  const p=await ctx.newPage();
  const hold=gate(), began=gate(), delivered=gate(), listHold=gate(), listBegan=gate();
  t.after(async()=>{hold.release();listHold.release();await ctx.close();});
  p.setDefaultTimeout(2500);
  let feeds=[feed(1,'Первый',''),feed(2,'Второй','Папка')];
  let rows=[post(1,'Первый пост'),post(2,'Второй пост')];
  const state={holdDetail:0,holdList:false,failDelete:false,lists:0,deletes:[]}, errors=[];
  p.on('pageerror',e=>errors.push(e.message));
  await p.route('**/api/**',async r=>{
    const u=new URL(r.request().url()),key=u.pathname.slice(5);
    if(key==='articles'){
      state.lists++;
      const folder=u.searchParams.get('folder'), id=u.searchParams.get('feed_id');
      const items=rows.filter(a=>id==null || a.feed_id===Number(id)).filter(a=>folder==null || feeds.find(f=>f.id===a.feed_id)?.folder===folder);
      if(state.holdList){ state.holdList=false;listBegan.release();await listHold.promise; }
      return r.fulfill({json:items}).catch(()=>{});
    }
    if(/^articles\/[12]$/.test(key)){
      const id=Number(key.split('/')[1]), a=rows.find(a=>a.id===id);
      const delayed=state.holdDetail===id;
      if(delayed){state.holdDetail=0;began.release();await hold.promise;}
      await r.fulfill(a ? {json:{article:a,item:{content_text:'Текст '+id}}} : {status:404,body:'404 page not found'}).catch(()=>{});
      if(delayed)delivered.release();
      return;
    }
    if(/^feeds\/[12]$/.test(key)&&r.request().method()==='DELETE'){
      const id=Number(key.split('/')[1]); state.deletes.push(id);
      if(state.failDelete)return r.fulfill({status:503,body:'Удаление временно недоступно'});
      feeds=feeds.filter(f=>f.id!==id);rows=rows.filter(a=>a.feed_id!==id);
      return r.fulfill({status:204});
    }
    const data={settings:{ranking_mode:'classic'},feeds,folders:{paths:['Папка'],revision:'1'}};
    return r.fulfill({json:data[key]??{}});
  });
  await p.goto(server.resolvedUrls.local[0]);
  await p.locator('[data-post-id="1"]').waitFor();
  await p.waitForLoadState('networkidle');
  return{p,state,hold,began,delivered,listHold,listBegan,errors};
}
const body=(p,id)=>p.frameLocator('iframe[title="Текст статьи"]').getByText('Текст '+id,{exact:true});
async function menu(p){const m=p.getByRole('button',{name:'Меню',exact:true}); if(await m.isVisible()&&await m.getAttribute('aria-expanded')!=='true')await m.click();}
async function del(p,id){
  await menu(p);
  const b=p.getByRole('button',{name:'Удалить фид /demo/'+id,exact:true});
  await p.locator('.feed-row').filter({has:b}).hover();
  p.once('dialog',d=>d.accept());
  await Promise.all([p.waitForResponse(r=>r.request().method()==='DELETE'&&r.url().endsWith('/feeds/'+id)),b.click()]);
  await b.waitFor({state:'detached'});
}

test('deleting the source of a pending article cancels it without closing an unrelated reader', {timeout:15000}, async t=>{
  const {p,state,hold,began,delivered,errors}=await setup(t,1440);
  await body(p,1).waitFor();
  state.holdDetail=2;
  await p.locator('[data-post-id="2"]').click();
  await began.promise;
  await del(p,2);
  hold.release(); await delivered.promise;
  await p.waitForLoadState('networkidle');
  await body(p,1).waitFor();
  assert.equal(await body(p,2).count(),0);
  assert.deepEqual(state.deletes,[2]);
  assert.deepEqual(errors,[]);
});

test('deleting a displayed article must not cancel a newer in-flight article from a surviving feed', {timeout:15000}, async t=>{
  const {p,state,hold,began,delivered,errors}=await setup(t,1440);
  await body(p,1).waitFor();
  state.holdDetail=2;
  await p.locator('[data-post-id="2"]').click();
  await began.promise;
  await del(p,1);
  hold.release();await delivered.promise;
  await body(p,2).waitFor();
  assert.deepEqual(state.deletes,[1]);
  assert.deepEqual(errors,[]);
});

test('390px: deleting another folder feed does not leave the unassigned collection',async t=>{
  const {p,state,errors}=await setup(t,390);
  await menu(p);
  await p.getByTitle('Без папки',{exact:true}).click();
  await p.locator('.posts h1').getByText('Без папки',{exact:true}).waitFor();
  await del(p,2);
  const m=p.getByRole('button',{name:'Меню',exact:true});
  if(await m.getAttribute('aria-expanded')==='true')await m.click();
  await p.locator('.posts h1').getByText('Без папки',{exact:true}).waitFor();
  assert.deepEqual(await p.locator('[data-post-id]').evaluateAll(ns=>ns.map(n=>n.dataset.postId)),['1']);
  assert.deepEqual(state.deletes,[2]);
  assert.deepEqual(errors,[]);
});

test('a pre-deletion list response cannot restore a deleted feed in the current slate', {timeout:15000}, async t=>{
  const {p,state,listHold,listBegan,errors}=await setup(t,1440);
  state.holdList=true;
  await p.getByRole('button',{name:'Обновить',exact:true}).click();
  await listBegan.promise;
  const before=state.lists;
  await del(p,2);
  await p.locator('[data-post-id="2"]').waitFor({state:'detached'});
  listHold.release();
  await p.waitForLoadState('networkidle');
  assert.ok(state.lists>before);
  assert.deepEqual(await p.locator('[data-post-id]').evaluateAll(ns=>ns.map(n=>n.dataset.postId)),['1']);
  assert.deepEqual(errors,[]);
});

test('a rejected deletion leaves the source, visible articles and open reader intact', async t=>{
  const {p,state,errors}=await setup(t,1440);
  await body(p,1).waitFor();
  state.failDelete=true;
  const row=p.locator('.feed-row').filter({hasText:'Первый'});
  await row.hover(); p.once('dialog',d=>d.accept());
  await row.getByRole('button',{name:'Удалить фид /demo/1'}).click();
  await p.getByRole('alert').filter({hasText:'Удаление временно недоступно'}).waitFor();
  await row.waitFor(); await body(p,1).waitFor();
  assert.equal(await p.locator('[data-post-id]').count(),2);
  assert.deepEqual(state.deletes,[1]);
  assert.deepEqual(errors,[]);
});
