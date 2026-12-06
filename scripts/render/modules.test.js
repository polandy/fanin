'use strict';
// SCENARIOS UI-R11: the UI is ES modules without a build step; the state table, the shared constants and the snapshot
// index are checked by importing the modules directly.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const ROOT = path.join(__dirname, '../..');
const WEB = path.join(ROOT, 'internal/api/web');
const load = () => import('../../internal/api/web/pipeline.js');

// goTaskStates reads the task state constants of internal/model, the one list the UI table must cover.
const goTaskStates = () => [...fs.readFileSync(path.join(ROOT, 'internal/model/task.go'), 'utf8').matchAll(/Task\w+\s+TaskState\s*=\s*"(\w+)"/g)].map((m) => m[1]);

test('UI-R11 the state table covers every Go task state with a label, a colour and a column', async () => {
  const { STATES, STAGES } = await load();
  const css = fs.readFileSync(path.join(WEB, 'style.css'), 'utf8');
  const states = goTaskStates();
  assert.ok(states.includes('canceled') && states.length >= 10, 'the Go constants were read: ' + states);
  for (const s of states) {
    const row = STATES[s];
    assert.ok(row, `STATES has no row for the Go state ${s}`);
    assert.ok(row.label && row.color && STAGES.includes(row.column) || row.column === 'backlog', `${s}: label, colour, column`);
    assert.ok(css.includes(`--s-${row.color}:`), `${s}: style.css defines --s-${row.color}`);
  }
  for (const [name, row] of Object.entries(STATES)) assert.ok(css.includes(`--s-${row.color}-bg:`), `${name}: --s-${row.color}-bg`);
});

test('UI-R11 the state lists are exported once from pipeline.js', async () => {
  const { DEAD_STATES, CLOSED_STATES } = await load();
  assert.deepStrictEqual(DEAD_STATES, ['failed', 'canceled']);
  assert.deepStrictEqual(CLOSED_STATES, ['done', 'canceled']);
});

test('UI-R11 the phone breakpoint and the lane head height are the CSS values', async () => {
  const { PHONE_MAX_W, NARROW_MAX_W, TARGET_MAX_W, LANE_HEAD } = await load();
  const css = fs.readFileSync(path.join(WEB, 'style.css'), 'utf8');
  const widths = [...css.matchAll(/max-width:\s*(\d+)px\)/g)].map((m) => Number(m[1]));
  assert.ok(widths.includes(PHONE_MAX_W), 'style.css has the phone media query');
  assert.deepStrictEqual(widths.filter((w) => w !== PHONE_MAX_W && w !== NARROW_MAX_W && w !== TARGET_MAX_W), [], 'every breakpoint of style.css is a named constant');
  assert.match(css, new RegExp(`\\.lanehead \\{[^}]*height: ${LANE_HEAD}px`));
});

test('UI-R18 the pipeline starts at 1100 px and 700 to 1099 px is two columns', async () => {
  const { PHONE_MAX_W, SPLIT_MIN_W, DRAWER_WIDE_MIN_W } = await load();
  const css = fs.readFileSync(path.join(WEB, 'style.css'), 'utf8');
  assert.strictEqual(PHONE_MAX_W, 1099);
  assert.strictEqual(SPLIT_MIN_W, 700);
  const mins = [...css.matchAll(/min-width:\s*(\d+)px\)/g)].map((m) => Number(m[1]));
  assert.deepStrictEqual([...new Set(mins)].sort((a, b) => a - b), [SPLIT_MIN_W, DRAWER_WIDE_MIN_W], 'every min-width breakpoint of style.css is SPLIT_MIN_W or DRAWER_WIDE_MIN_W');
  assert.match(css, new RegExp(`@media \\(min-width: ${SPLIT_MIN_W}px\\) and \\(max-width: ${PHONE_MAX_W}px\\)`));
});

test('UI-R11 indexSnapshot builds the task and last-run maps in one pass', async () => {
  const { indexSnapshot } = await load();
  const snap = { tasks: [{ id: 'a' }, { id: 'b' }], runs: [{ task_id: 'a', number: 1 }, { task_id: 'a', number: 3 }, { task_id: 'a', number: 2 }, { task_id: 'b', number: 1 }] };
  const ix = indexSnapshot(snap);
  assert.strictEqual(ix.taskById.get('b'), snap.tasks[1]);
  assert.strictEqual(ix.lastRunByTask.get('a').number, 3);
  assert.strictEqual(ix.lastRunByTask.get('c'), undefined);
});

// UI-R14c: theme-init.js is the one classic script; it runs before the first paint so a stored theme never flashes.
test('UI-R11 index.html loads one module and, besides theme-init.js, no classic script', () => {
  const html = fs.readFileSync(path.join(WEB, 'index.html'), 'utf8');
  assert.deepStrictEqual([...html.matchAll(/<script\b[^>]*>/gi)].map((m) => m[0]), ['<script src="theme-init.js">', '<script type="module" src="app.js">']);
});
