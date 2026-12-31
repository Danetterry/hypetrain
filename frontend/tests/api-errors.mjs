// Transport failures can occur after fetch() has already returned the headers.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { api, send } from '../src/api.js';

test('malformed JSON reports a stable readable error without echoing the response', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response('UPSTREAM_DEBUG_DATA', { headers: { 'Content-Type': 'application/json' } }));
  await assert.rejects(api('/stats'), e => /некорректный JSON/i.test(e.message) && !e.message.includes('UPSTREAM_DEBUG_DATA'));
});
test('JSON media type is case-insensitive, including +JSON', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response('{"ok":true}', { headers: { 'Content-Type': 'Application/Vnd.local+JSON; Charset=UTF-8' } }));
  assert.deepEqual(await api('/stats'), { ok: true });
});
test('lost response body is distinguishable from being unable to connect', async t => {
  t.mock.method(globalThis, 'fetch', async () => ({
    ok: true, status: 200, headers: new Headers({ 'content-type': 'application/json' }),
    json: async () => { throw new TypeError('network transport internals'); },
  }));
  await assert.rejects(api('/articles/2'), /не удалось дочитать ответ сервера/i);
});
test('timeout after headers uses the timeout message, not a raw body exception', async t => {
  const controller = new AbortController();
  t.mock.method(globalThis, 'fetch', async () => ({
    ok: true, status: 200, headers: new Headers({ 'content-type': 'application/json' }),
    json: async () => { controller.abort(new DOMException('timeout', 'TimeoutError')); throw new TypeError('closed'); },
  }));
  await assert.rejects(api('/articles', { signal: controller.signal }), /полный ответ сервера за 30 секунд/);
});
test('HTTP status survives unreadable error bodies', async t => {
  t.mock.method(globalThis, 'fetch', async () => ({
    ok: false, status: 503,
    text: async () => { throw new TypeError('network transport internals'); },
  }));
  await assert.rejects(api('/health'), e => e.status === 503 && e.message.includes('503') && !e.message.includes('internals'));
});
test('existing server diagnostics and 204 add-feed ID still pass through', async t => {
  const mock = t.mock.method(globalThis, 'fetch', async () => new Response('Нужно выбрать источник', { status: 400 }));
  await assert.rejects(api('/feeds'), e => e.status === 400 && e.message === 'Нужно выбрать источник');
  mock.mock.mockImplementation(async () => new Response(null, { status: 204, headers: { 'X-Feed-ID': '17' } }));
  assert.equal(await send('POST', '/feeds', {}), 17);
});
