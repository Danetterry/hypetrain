import assert from 'node:assert/strict';
import { safeJournal, copyJournalEntry } from '../src/sourceJournal.js';

const record = {
  id: 1, time: '2026-12-27T08:10:00Z', operation: 'preview', source: 'rsshub/twitter',
  transport: 'xray', outcome: 'error', category: 'http', http_status: 503,
  message: 'Источник ответил HTTP 503', action: 'Проверьте состояние RSSHub.',
  raw: 'private-data-934', url: 'https://private-url.invalid', credentials: 'private-secret-934',
};
const [safe] = safeJournal([record]);
assert.equal(safe.http_status, 503);
assert.equal(safe.source, 'rsshub/twitter');
assert.equal(safe.message, record.message);
assert.equal(safe.time, '2026-12-27T08:10:00.000Z');
assert.equal(safe.feed_id, null);
assert.equal(Object.hasOwn(safe, 'raw'), false);
assert.equal(Object.hasOwn(safe, 'url'), false);
assert.equal(Object.hasOwn(safe, 'credentials'), false);
assert.equal(copyJournalEntry(record).includes('private-'), false);
assert.deepEqual(JSON.parse(copyJournalEntry(record)), safe);

const [invalid] = safeJournal([{
  id: 'private-934', time: 'invalid', source: 'javascript', transport: 'private-934', operation: 'private-934',
  http_status: 123456, category: 'private-934', outcome: 'private-934', feed_id: 'private-934',
  message: '<script>alert(1)</script>', action: 'token=private-934',
}]);
assert.equal(invalid.id, 'local-0');
assert.equal(invalid.time, null);
assert.equal(invalid.source, 'unknown');
assert.equal(invalid.transport, 'unknown');
assert.equal(invalid.operation, null);
assert.equal(invalid.http_status, null);
assert.equal(invalid.category, null);
assert.equal(invalid.outcome, 'unknown');
assert.equal(invalid.feed_id, null);
assert.equal(invalid.message, '');
assert.equal(invalid.action, '');
assert.equal(copyJournalEntry(invalid).includes('private-934'), false);
assert.equal(safeJournal(Array(190).fill(record)).length, 180);
assert.deepEqual(safeJournal([]), []);
assert.throws(() => safeJournal({ entries: [] }));
console.log('Source journal data normalization and copy-whitelist checks passed');
