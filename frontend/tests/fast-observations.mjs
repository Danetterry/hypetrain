import assert from 'node:assert/strict';
import { observationQueue } from '../src/fast-observations.js';
import { expectedReadingMs } from '../src/reading-engagement.js';

assert.equal(expectedReadingMs(20),8000);
assert.equal(expectedReadingMs(220),60000);
assert.equal(expectedReadingMs(100000),1800000);

const win = new EventTarget(), doc = new EventTarget();
doc.hidden=false; doc.hasFocus=()=>true;
globalThis.window=win; globalThis.document=doc;
const realTimeout=globalThis.setTimeout, realClear=globalThis.clearTimeout, realNow=Date.now;
let now=0, next=0, timers=new Map();
Date.now=()=>now;
globalThis.setTimeout=(f,delay)=>{const id=++next;timers.set(id,{f,at:now+delay});return id};
globalThis.clearTimeout=id=>timers.delete(id);
async function advance(ms){
 const end=now+ms;
 for(;;){
  const item=[...timers.entries()].filter(([,x])=>x.at<=end).sort((a,b)=>a[1].at-b[1].at)[0];
  if(!item)break;
  timers.delete(item[0]);now=item[1].at;item[1].f();
  for(let i=0;i<5;i++)await Promise.resolve();
 }
 now=end;
}
try{
 let calls=[],fail=true,enabled=true;
 const q=observationQueue(async body=>{
  calls.push(body.events);
  if(fail){const e=new Error('retry');e.status=503;throw e}
 },()=>enabled);
 q.enqueue(1,'served');q.enqueue(1,'seen');
 await advance(10000);
 assert.equal(calls.length,3,'bounded failed retries');
 assert(calls.every(events=>events.length===1&&events[0].stage==='seen'),'coalesced stage');
 for(let i=0;i<4;i++){q.enqueue(1,'served');q.enqueue(1,'seen');await advance(3000)}
 assert.equal(calls.length,3,'same poll should not restart failures');
 fail=false;
 await advance(300001);
 q.enqueue(1,'seen');await advance(500);
 assert.equal(calls.length,4,'after cooldown, real observation can retry');
 q.enqueue(1,'seen');await advance(1000);
 assert.equal(calls.length,4,'accepted stage cached per hour');
 doc.hidden=true;doc.dispatchEvent(new Event('visibilitychange'));
 q.enqueue(2,'seen');await advance(10000);
 assert.equal(calls.length,4,'hidden no sending');
 doc.hidden=false;doc.dispatchEvent(new Event('visibilitychange'));
 await advance(500);assert.equal(calls.length,5,'deferred visibility batch');
 enabled=false;q.reset();q.enqueue(3,'served');await advance(2000);
 assert.equal(calls.length,5,'classic does not send');
 enabled=true;
 for(let i=10;i<80;i++)q.enqueue(i,'served');
 await advance(1000);
 assert(calls.slice(5).every(batch=>batch.length<=50),'batch cap');
 assert.equal(calls.slice(5).flat().length,70);
 q.dispose();assert.equal(timers.size,0,'timers released');
 console.log('Fast observation batching, visibility, cooldown, hour cache, mode switch and reading normalization OK');
} finally {
 globalThis.setTimeout=realTimeout;globalThis.clearTimeout=realClear;Date.now=realNow;
 delete globalThis.window;delete globalThis.document;
}
