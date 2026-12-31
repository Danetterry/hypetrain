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
const gate=()=>{let release;const promise=new Promise(r=>release=r);return{promise,release}};
async function setup(t,width,conflict){
  const ctx=await browser.newContext({viewport:{width,height:844},hasTouch:width===390,reducedMotion:'reduce'});
  t.after(()=>ctx.close());
  const p=await ctx.newPage();p.setDefaultTimeout(2500);
  let paths=['Архив','Архив/Первый','Фото','Другое'],revision='v1';
  const started=gate(),hold=gate(),writes=[],errors=[];
  t.after(()=>hold.release());p.on('pageerror',e=>errors.push(e.message));
  await p.route('**/api/**',async r=>{
    const key=new URL(r.request().url()).pathname.slice(5);
    if(key==='folders'){
      if(r.request().method()==='GET')return r.fulfill({json:{paths,revision}});
      const body=r.request().postDataJSON();writes.push(body);
      if(writes.length===1){
        started.release();await hold.promise;
        revision='v2';
        if(conflict==='parent')paths=paths.filter(p=>p!=='Архив'&&!p.startsWith('Архив/'));
        if(conflict==='source')paths=paths.map(p=>p==='Фото'?'Фото новое':p);
        if(conflict==='before')paths=paths.filter(p=>p!=='Архив/Первый');
        return r.fulfill({status:409,body:'Дерево изменилось, повторите перемещение'});
      }
      assert.equal(body.revision,revision);
      const target=body.parent?body.parent+'/'+body.path:body.path;
      paths=paths.map(p=>p===body.path?target:p);revision='v3';
      return r.fulfill({json:{paths,revision}});
    }
    const data={settings:{ranking_mode:'classic'},articles:[],feeds:[]};
    return r.fulfill({json:data[key]??{}});
  });
  await p.goto(server.resolvedUrls.local[0]);
  if(width===390)await p.getByRole('button',{name:'Меню',exact:true}).click();
  await p.getByTitle('Фото',{exact:true}).waitFor();
  if(width>390)await p.getByTitle('Фото',{exact:true}).hover();
  await p.getByRole('button',{name:'Переместить папку Фото',exact:true}).click();
  const dialog=p.getByRole('dialog');
  await dialog.getByLabel('Куда').selectOption('Архив');
  await dialog.getByLabel('Положение').selectOption('Архив/Первый');
  return{p,dialog,writes,started,hold,errors};
}
for(const width of [1440,390])test(width+'px: retry a conflicting folder move without re-entering its destination or position',{timeout:15000},async t=>{
  const {p,dialog,writes,started,hold,errors}=await setup(t,width,'revision');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();
  await started.promise;
  await dialog.getByRole('button',{name:'Перемещение…',exact:true}).waitFor();
  assert.ok(await dialog.getByRole('button',{name:'Отмена',exact:true}).isDisabled());
  await p.keyboard.press('Escape');
  assert.ok(await dialog.isVisible());
  hold.release();
  await dialog.getByRole('alert').filter({hasText:'Дерево изменилось'}).waitFor();
  assert.equal(await dialog.getByLabel('Куда').inputValue(),'Архив');
  assert.equal(await dialog.getByLabel('Положение').inputValue(),'Архив/Первый');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  await p.getByTitle('Архив/Фото',{exact:true}).waitFor();
  assert.deepEqual(writes,[{path:'Фото', parent:'Архив',before:'Архив/Первый',revision:'v1'},{path:'Фото',parent:'Архив',before:'Архив/Первый',revision:'v2'}]);
  assert.deepEqual(errors,[]);
});

test('when the destination disappears, require a new choice and never silently move to root', {timeout:15000}, async t=>{
  const {p,dialog,writes,started,hold,errors}=await setup(t,390,'parent');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();await started.promise;hold.release();
  await dialog.getByText('Папка назначения больше не существует. Выберите другое место.',{exact:true}).waitFor();
  assert.ok(await dialog.getByRole('button',{name:'Переместить',exact:true}).isDisabled());
  assert.equal(writes.length,1);
  await dialog.getByLabel('Куда').selectOption('Другое');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();
  await p.getByTitle('Другое/Фото',{exact:true}).waitFor();
  assert.equal(writes.length,2);assert.equal(writes[1].parent,'Другое');assert.equal(writes[1].before,'');assert.deepEqual(errors,[]);
});

test('when the moved folder disappears, keep the error in the dialog but block a stale retry',{timeout:15000},async t=>{
  const {p,dialog,writes,started,hold,errors}=await setup(t,1440,'source');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();await started.promise;hold.release();
  await dialog.getByText('Исходная папка больше не существует. Закройте окно и выберите её заново.',{exact:true}).waitFor();
  assert.ok(await dialog.getByRole('button',{name:'Переместить',exact:true}).isDisabled());
  assert.equal(writes.length,1);
  await dialog.getByRole('button',{name:'Отмена',exact:true}).click();
  await p.getByTitle('Фото новое',{exact:true}).waitFor();assert.deepEqual(errors,[]);
});

test('when the position anchor disappears, require explicit new ordering',{timeout:15000},async t=>{
  const {p,dialog,writes,started,hold,errors}=await setup(t,1440,'before');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();await started.promise;hold.release();
  await dialog.getByText('Выбранное положение больше недоступно. Выберите новое.',{exact:true}).waitFor();
  assert.ok(await dialog.getByRole('button',{name:'Переместить',exact:true}).isDisabled());
  assert.equal(writes.length,1);
  await dialog.getByLabel('Положение').selectOption('');
  await dialog.getByRole('button',{name:'Переместить',exact:true}).click();
  await p.getByTitle('Архив/Фото',{exact:true}).waitFor();
  assert.deepEqual(writes[1],{path:'Фото',parent:'Архив',before:'',revision:'v2'});assert.deepEqual(errors,[]);
});
