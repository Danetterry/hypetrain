import { chromium } from 'playwright';
import assert from 'node:assert/strict';
const browser = await chromium.launch({executablePath: process.env.CHROMIUM_PATH});
const url = process.argv[2], realWait = ms => new Promise(r => setTimeout(r,ms));
try {
 const page = await browser.newPage({viewport:{width:1440,height:900}});
 page.setDefaultTimeout(5000);
 let attempts=[], stages=[], batches=[], globalRequests=0, scopedRequests=0;
 let failFirstBatch=true;
 await page.route("**/api/fast-engagement",r=>{if(failFirstBatch){failFirstBatch=false;return r.fulfill({status:503,body:"Temporary observation failure"})}return r.continue()});
 page.on('request', r => {
   const u=new URL(r.url());
   if(u.pathname==='/api/articles') {
     if(u.searchParams.has('feed_id')) scopedRequests++; else globalRequests++;
   }
   if(u.pathname.endsWith('/engagement')) { attempts.push(u.pathname); stages.push(r.postDataJSON()); }
   if(u.pathname==='/api/fast-engagement') batches.push(r.postDataJSON().events);
 });
 await page.addInitScript(() => {
   window.auditFocus = true; window.auditHidden = false;
   Object.defineProperty(document,'hasFocus',{value:()=>window.auditFocus,configurable:true});
   Object.defineProperty(document,'hidden',{get:()=>window.auditHidden,configurable:true});
 });
 await page.clock.install();
 await page.goto(url); await page.getByText('Быстрая лента',{exact:true}).waitFor(); await page.locator('article').waitFor();
 const time=async ms=>{await page.clock.runFor(ms);await realWait(110)};
 const focus=async v=>page.evaluate(v=>{window.auditFocus=v;window.dispatchEvent(new FocusEvent(v?'focus':'blur'))},v);
 const initialTop=await page.locator('.post').evaluateAll(ns=>ns.slice(0,10).map(n=>n.dataset.postId));
 await time(8600);
 // Network callbacks are real-time while the browser clock is simulated.
 // Under the Go race detector, the first failed response may settle near
 // the end of that fake interval. Advance through its actual retry delay.
 for(let i=0;i<8&&batches.length<2;i++)await time(500);
 assert.equal(attempts.length,0,'auto-open is not feedback');
 assert(batches.length>=2,'batch retry');
 assert(batches.flat().some(e=>e.stage==='served')&&batches.flat().some(e=>e.stage==='seen'),'distinct delivered and visible states');
 assert.deepEqual(await page.locator('.post').evaluateAll(ns=>ns.slice(0,10).map(n=>n.dataset.postId)),initialTop,'current session should not chase its own observations');
 assert(await page.locator('.post [title*="Оценки похожих статей"]').count()>0,'rank explanations displayed');
 assert(batches.every(b=>b.length<=50&&b.every(e=>Object.keys(e).every(k=>['id','stage'].includes(k)))),'bounded private aggregate');
 const open=async title=>{
   await Promise.all([
     page.waitForResponse(r=>/\/api\/articles\/\d+$/.test(r.url()) && r.ok()),
     page.locator('.post').filter({hasText:title}).first().click(),
   ]);await realWait(80);
 };
 await open('Loud news 2');
 await time(500); await focus(false); await time(6900); await focus(true); await time(800);
 assert.equal(attempts.length,0,'blurred time not counted');
 await time(6900); assert.equal(attempts.length,1,'remaining foreground counted');
 assert.equal(stages[0].stage,'done','short full visible post completion');
 assert(stages[0].fraction>=50&&stages[0].fraction<=100);
 let once=true;
 await page.route('**/api/articles/*/engagement',r=>{if(once){once=false;return r.fulfill({status:503,body:'Temporary failure'})}return r.continue()});
 await open('Loud news 3');
 await focus(false); await time(8500); await focus(true); await time(8300);
 assert.equal(attempts.length,2,'after focus reacquired, initial attempt failed once');
 await time(2200);
 assert.equal(attempts.length,3,'bounded retry after 503');
 assert.equal(attempts[1],attempts[2]);
 await time(9000); assert.equal(attempts.length,3,'no repeat after accepted');
 console.log('desktop: auto-open excluded, focus loss/resume, distinct served/seen, stable slate and 503 retries passed');
 await open('Loud news 4');
 await time(8300);
 assert.equal(stages.at(-1).stage,'reading','long article cannot complete in eight seconds');
 assert(stages.at(-1).fraction<50);
 const readingCount=stages.length;
 await page.locator('article').evaluate(e=>{e.scrollTop=e.scrollHeight});
 await time(16000);
 assert(!stages.slice(readingCount).some(e=>e.stage==='done'),'programmatic jump/insufficient reading time not completion');
 await open('Loud news 5');
 await time(8200);
 assert.equal(stages.at(-1).stage,'reading','moderate article starts with a partial read');
 const partial=stages.at(-1).fraction;
 await time(4000);
 await page.getByRole('button',{name:'К списку'}).click();
 await realWait(200);
 assert.equal(stages.at(-1).stage,'reading');
 assert(stages.at(-1).fraction>=partial+10,'meaningful final partial aggregate on leaving');
 console.log('desktop: long, short and partial article normalization passed');
 await page.getByText('Source One',{exact:true}).first().click(); await time(1000); await page.locator('.post').first().waitFor();
 globalRequests=scopedRequests=0;
 await time(3001); await time(3001); await time(3001); await time(3001);
 assert.equal(globalRequests,0); assert(scopedRequests>=2&&scopedRequests<=5,'single scoped polling request');
 console.log('active source in 12 seconds:',scopedRequests,'scoped /',globalRequests,'global');
 await page.evaluate(()=>{window.auditHidden=true;document.dispatchEvent(new Event('visibilitychange'))});await realWait(100);
 globalRequests=scopedRequests=0;
 await time(15000); assert.equal(globalRequests+scopedRequests,0,'hidden no articles polling');
 await page.evaluate(()=>{window.auditHidden=false;document.dispatchEvent(new Event('visibilitychange'))});await time(500);
 const mobile = await browser.newPage({viewport:{width:390,height:820}});
 let mobileStages=[];
 mobile.on('request',r=>{if(r.url().endsWith('/engagement'))mobileStages.push(r.postDataJSON())});
 await mobile.clock.install();
 await mobile.goto(url);await mobile.getByText('Быстрая лента',{exact:true}).waitFor();await mobile.locator('.post').first().waitFor();
 assert.equal(await mobile.getByText('Old needle in archive',{exact:true}).count(),0);
 await mobile.bringToFront();
 await mobile.locator('.post').first().click();await mobile.locator('article iframe').waitFor();
 await mobile.clock.runFor(8700);await realWait(200);
 assert(mobileStages.some(e=>e.stage==='done'||e.stage==='reading'),'mobile deliberate visible read');
 await mobile.getByRole('button',{name:'К списку'}).click();
 assert(await mobile.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'mobile no horizontal overflow');
 await mobile.getByLabel('Поиск по заголовку').fill('Old needle');await mobile.clock.runFor(300);await mobile.getByText('Old needle in archive',{exact:true}).waitFor();
 assert.equal(await mobile.locator('.post').count(),1);
 await mobile.getByLabel('Поиск по заголовку').fill('');await mobile.clock.runFor(300);await mobile.getByText('Быстрая лента',{exact:true}).waitFor();
 const cfg=await (await mobile.request.get(url+'/api/settings')).json();cfg.ranking_mode='classic';assert((await mobile.request.put(url+'/api/settings',{data:cfg})).ok());
 for(let i=0;i<4;i++){await mobile.clock.runFor(3000);await realWait(100)}
 assert.equal(await mobile.getByText('Быстрая лента',{exact:true}).count(),0,'cross-client mode synchronized');
 console.log('mobile: archived rated article found, cross-client mode switch synchronized');
 await mobile.close();await page.close();
} finally { await browser.close(); }
