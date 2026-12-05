'use strict';
// SCENARIOS UI-R15: the queued fold says why the hidden tasks wait.
const test = require('node:test');
const assert = require('node:assert');
let queuedWhy;
test.before(async () => { ({ queuedWhy } = await import('../../internal/api/web/pipeline.js')); });

const many = (n, kind) => Array.from({ length: n }, () => (kind ? { waiting: { kind } } : {}));
const flat = (groups) => groups.map((g) => g.count + ' ' + g.label);

test('UI-R15 queuedWhy groups by cause, largest first, with the specified wording', () => {
  const groups = queuedWhy([...many(2), ...many(3, 'predecessor'), ...many(5, 'active_pr')]);
  assert.deepStrictEqual(groups.map((g) => g.key), ['active_pr', 'predecessor', 'ready']);
  assert.deepStrictEqual(groups.map((g) => g.count), [5, 3, 2]);
  assert.deepStrictEqual(groups.map((g) => g.label), ['wait on PR limit', 'in chains', 'ready']);
});

test('UI-R15 queuedWhy words any other kind with underscores as spaces', () => {
  assert.deepStrictEqual(flat(queuedWhy(many(2, 'parked_ceiling'))), ['2 parked ceiling']);
});

test('UI-R15 queuedWhy keeps three groups: the smallest are summed as other', () => {
  const groups = queuedWhy([...many(5, 'active_pr'), ...many(4, 'predecessor'), ...many(3, 'hold'), ...many(2, 'fix_lane'), ...many(1)]);
  assert.deepStrictEqual(flat(groups), ['5 wait on PR limit', '4 in chains', '6 other']);
  assert.strictEqual(groups[2].key, 'other');
});

test('UI-R15 queuedWhy of an empty list has no groups', () => {
  assert.deepStrictEqual(queuedWhy([]), []);
});
