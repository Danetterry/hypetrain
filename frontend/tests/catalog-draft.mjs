import assert from 'node:assert/strict';
import { before, after, test } from 'node:test';
import { chromium } from 'playwright';
import { preview } from 'vite';
let browser,server;
before(async()=>{
  server=await preview({preview:{host:'127.0.0.1',port:0}});
  browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH});
});
after(async()=>{await browser?.close();await server?.close();});
const adapter={name:'Reddit',status:'active',parameters:{global:{r:{name:'Subreddit',required:true}}}};
const absent={OtherBridge:{name:'Другой адаптер',status:'active',parameters:{}}};
const gate=()=>{let release;const promise=new Promise(r=>release=r);return{promise,release};};
async function setup(t,width,delay){
  const ctx=await browser.newContext({viewport:{width,height:844},hasTouch:width===390,reducedMotion:'reduce'});
  t.after(()=>ctx.close());
  const p=await ctx.newPage();p.setDefaultTimeout(2500);
  const started=gate(),held=gate(),delivered=gate(),errors=[],writes=[];
  t.after(()=>held.release());
  let calls=0;
  p.on('pageerror',e=>errors.push(e.message));
  await p.route('**/api/**',async r=>{
    const key=new URL(r.request().url()).pathname.slice(5);
    if(key==='bridges'){
      const first=++calls===1;
      if(first&&delay){started.release();await held.promise;}
      await r.fulfill({json:first?absent:{...absent,RedditBridge:adapter}}).catch(()=>{});
      if(first&&delay)delivered.release();
      return;
    }
    if(r.request().method()!=='GET')writes.push(key);
    const data={articles:[],folders:{paths:[],revision:'1'},settings:{ranking_mode:'classic'},
      feeds:[{id:1,title:'Мой Reddit',route:'/source/bridge',articles:3,source:{kind:'bridge',bridge:'RedditBridge',params:{r:'LocalLLaMA'},proxy:'xray',name:'Мой Reddit'}}]};
    return r.fulfill({json:data[key]??{}});
  });
  await p.goto(server.resolvedUrls.local[0]);
  if(width===390)await p.getByRole('button',{name:'Меню',exact:true}).click();
  const row=p.locator('.feed-row').filter({hasText:'Мой Reddit'});
  await row.hover();
  await row.getByRole('button',{name:'Редактировать фид Мой Reddit'}).click();
  return{p,started,held,delivered,errors,writes,calls:()=>calls};
}
test('partial adapter catalogue does not erase the saved adapter or its parameters',{timeout:15000},async t=>{
  const {p,errors,writes,calls}=await setup(t,1440,false);
  await p.getByText('Адаптер RedditBridge отсутствует в каталоге. Сохранённые параметры не изменены.',{exact:true}).waitFor();
  assert.equal(calls(),1);assert.deepEqual(writes,[]);
  await p.getByRole('button',{name:'Обновить каталог RSS-Bridge',exact:true}).click();
  await p.getByLabel('Subreddit',{exact:false}).waitFor();
  assert.equal(await p.getByLabel('Subreddit',{exact:false}).inputValue(),'LocalLLaMA');
  assert.equal(calls(),2);assert.deepEqual(writes,[]);assert.deepEqual(errors,[]);
});

test('390px: a catalogue response from an abandoned source mode cannot erase the newer draft',{timeout:15000},async t=>{
  const {p,started,held,delivered,errors,writes,calls}=await setup(t,390,true);
  await started.promise;
  await p.getByRole('button',{name:'RSS / Atom',exact:true}).click();
  await p.getByRole('button',{name:'RSS-Bridge',exact:true}).click();
  const field=p.getByLabel('Subreddit',{exact:false});
  assert.equal(await field.inputValue(),'LocalLLaMA');
  await field.fill('golang');
  held.release();await delivered.promise;
  await p.waitForLoadState('networkidle');
  assert.equal(await field.inputValue(),'golang');
  assert.equal(calls(),2);assert.deepEqual(writes,[]);assert.deepEqual(errors,[]);
});
