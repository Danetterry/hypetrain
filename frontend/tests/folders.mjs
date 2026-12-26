import assert from 'node:assert/strict';
import { folderTree, dropPosition, siblings } from '../src/folders.js';

const tree = folderTree(['C', 'A', 'B', 'A/Z', 'A/Y', 'A/Z/Empty'], [
  { folder: '', articles: 3 },
  { folder: 'A/Z', articles: 5 },
  { folder: 'A', articles: 2 },
]);
assert.deepEqual(tree.paths, ['C', 'A', 'A/Z', 'A/Z/Empty', 'A/Y', 'B']);
assert.equal(tree.nodes.get('A').count, 7);
assert.equal(tree.roots.at(-1).path, '');
assert.deepEqual(siblings(tree, '', 'A').map(n => n.path), ['C', 'B']);
const drop = (path, target, zone) => dropPosition(tree, path, tree.nodes.get(target), zone);
assert.deepEqual(drop('B', 'C', 'before'), { parent: '', before: 'C' });
assert.deepEqual(drop('C', 'A', 'after'), { parent: '', before: 'B' });
assert.deepEqual(drop('A', 'C', 'after'), { parent: '', before: 'B' });
assert.deepEqual(drop('A/Z', 'A/Y', 'after'), { parent: 'A', before: '' });
assert.deepEqual(drop('C', 'A/Z', 'inside'), { parent: 'A/Z', before: '' });
assert.deepEqual(drop('A/Z/Empty', 'A/Y', 'before'), { parent: 'A', before: 'A/Y' });
assert.deepEqual(drop('A/Z', null, 'root'), { parent: '', before: '' });
assert.equal(drop('A', 'A/Z', 'inside'), null);
assert.equal(drop('A', 'A', 'before'), null);
assert.equal(drop('', 'C', 'inside'), null);
assert.equal(drop('A', '', 'inside'), null);
console.log('Folder model checks passed');
