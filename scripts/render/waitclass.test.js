'use strict';
// SCENARIOS UI-27: the queued views count planned and stuck waits apart and group by wait_kind.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
let queuedWhy, waitCounts, whyText;
test.before(async () => {
  ({ queuedWhy, waitCounts } = await import('../../internal/api/web/pipeline.js'));
  ({ whyText } = await import('../../internal/api/web/pipeline-view.js'));
});

const wait = (kind, wait_kind) => ({ waiting: { kind, wait_kind } });
const many = (n, kind, wait_kind) => Array.from({ length: n }, () => (kind ? wait(kind, wait_kind) : {}));

test('UI-27 waitCounts counts planned and stuck waits apart and ignores ready tasks', () => {
  const tasks = [...many(3, 'active_pr', 'planned'), ...many(2, 'hold', 'stuck'), ...many(4)];
  assert.deepStrictEqual(waitCounts(tasks), { planned: 3, stuck: 2 });
});

test('UI-27 waitCounts of no waits is zero and a wait without a class counts as neither', () => {
  assert.deepStrictEqual(waitCounts([]), { planned: 0, stuck: 0 });
  assert.deepStrictEqual(waitCounts(many(2, 'future_kind')), { planned: 0, stuck: 0 });
});

test('UI-27 queuedWhy groups carry their wait_kind and the fold line shows the counts', () => {
  const groups = queuedWhy([...many(3, 'active_pr', 'planned'), ...many(2, 'hold', 'stuck')]);
  assert.deepStrictEqual(groups.map((g) => g.waitKind), ['planned', 'stuck']);
  assert.match(whyText(groups), /3 planned · 2 stuck/);
});

test('UI-27 the render fixture shows both groups', () => {
  const fx = JSON.parse(fs.readFileSync(path.join(__dirname, '../../internal/api/testdata/render/fixture.json'), 'utf8'));
  const afters = fx.tasks.filter((t) => t.State === 'queued' && t.After.length);
  const gone = afters.filter((t) => t.After.some((id) => !fx.tasks.some((o) => o.ID === id)));
  assert.ok(afters.length > gone.length && gone.length > 0, 'the fixture has queued tasks behind an open task and behind a missing one');
});
