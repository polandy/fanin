'use strict';
// SCENARIOS UI-12: the layout logic of the pipeline view.
const test = require('node:test');
const assert = require('node:assert');
const Pipeline = require('../../internal/api/web/pipeline.js');

// The daemon delivers the stage (internal/api/attention.go); these fixtures spell it out.
const STAGE = { needs_owner: 'owner', paused: 'owner', failed: 'owner', running: 'running', gating: 'gating', post_merge: 'merging', done: 'done', canceled: 'done' };
const task = (id, project, state, after = [], created = 0) => ({
  id, project, title: id, state, after, stage: STAGE[state] || 'queued', created_at: new Date(Date.UTC(2026, 10, 30, 12, created)).toISOString(),
});
const board = (project, count, ids = []) => ({ project, done: { count, newest: ids.map((id) => ({ id, title: id, state: 'done' })) } });
const snapOf = (projects, tasks, boards = []) => ({
  projects, tasks, board: boards.length ? boards : projects.map((p) => board(p, 0)), runs: [], holds: [], locks: [], project_info: [],
});
const nodeOf = (L, id) => L.nodes.find((n) => n.id === id);

test('UI-12 the columns run queued, needs you, running, gating, merging, done', () => {
  assert.deepStrictEqual(Pipeline.COLUMNS.map((c) => c.label), ['Queued', 'Needs you', 'Running', 'Gating', 'Merging', 'Done']);
});

// The state-to-column rules live in Go (internal/api/attention_test.go, UI-R13); the browser reads the stage.
test('UI-12 a task lands in the column its stage names', () => {
  for (const col of Pipeline.STAGES) assert.strictEqual(Pipeline.stageOf({ state: 'x', stage: col }), col, col);
});

test('UI-12 one lane per project in snapshot order, a project with nothing has none', () => {
  const L = Pipeline.layout(snapOf(['b', 'a', 'idle'], [task('a1', 'a', 'running'), task('b1', 'b', 'queued')]));
  assert.deepStrictEqual(L.lanes.map((l) => l.project), ['b', 'a']);
  assert.ok(L.lanes[1].y >= L.lanes[0].y + L.lanes[0].h, 'lanes do not overlap');
});

test('UI-12 a node sits in the column of its stage', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('q', 'p', 'queued'), task('o', 'p', 'needs_owner'), task('r', 'p', 'running'),
    task('g', 'p', 'gating'), task('m', 'p', 'post_merge')]));
  for (const [id, key] of [['q', 'queued'], ['o', 'owner'], ['r', 'running'], ['g', 'gating'], ['m', 'merging']]) {
    const col = L.cols.find((c) => c.key === key);
    const n = nodeOf(L, id);
    assert.ok(n.x >= col.x && n.x + n.w <= col.x + col.w, `${id} is inside ${key}`);
  }
});

test('UI-12 a chain reads as one row, a sibling drops one row', () => {
  const tasks = [task('a', 'p', 'running', [], 0), task('b', 'p', 'queued', ['a'], 1), task('c', 'p', 'queued', ['a'], 2)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.strictEqual(nodeOf(L, 'a').row, 0);
  assert.strictEqual(nodeOf(L, 'b').row, 0);
  assert.strictEqual(nodeOf(L, 'c').row, 1);
  assert.strictEqual(nodeOf(L, 'c').y - nodeOf(L, 'b').y, Pipeline.ROW_H);
});

test('UI-12 chains are ordered by their earliest stage, then by creation', () => {
  const tasks = [task('late', 'p', 'gating', [], 0), task('x', 'p', 'queued', [], 5), task('y', 'p', 'running', ['x'], 6),
    task('ask', 'p', 'needs_owner', [], 9)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const rowOf = (id) => nodeOf(L, id).row;
  assert.ok(rowOf('x') < rowOf('ask') && rowOf('ask') < rowOf('late'), 'queued chain, then owner, then gating');
  assert.strictEqual(rowOf('y'), rowOf('x'), 'a chain stays on its rows');
});

test('UI-12 the layout is the same for the same snapshot', () => {
  const tasks = [task('a', 'p', 'running'), task('b', 'p', 'queued', ['a'], 1), task('c', 'p', 'gating', [], 2)];
  const first = Pipeline.layout(snapOf(['p'], tasks));
  const again = Pipeline.layout(snapOf(['p'], [...tasks].reverse()));
  const flat = (L) => L.nodes.map((n) => [n.id, n.x, n.y]).sort();
  assert.deepStrictEqual(flat(again), flat(first));
});

test('UI-12 edges run from the waiting task to its dependency, stuck and dead waits are marked', () => {
  const tasks = [task('ok', 'p', 'running'), task('w1', 'p', 'queued', ['ok'], 1),
    task('bad', 'p', 'failed', [], 2), task('w2', 'p', 'queued', ['bad'], 3),
    task('ask', 'p', 'needs_owner', [], 4), task('w3', 'p', 'queued', ['ask'], 5)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const edge = (from) => L.edges.find((e) => e.from === from);
  assert.deepStrictEqual([edge('w1').to, edge('w1').cls], ['ok', '']);
  assert.deepStrictEqual([edge('w2').to, edge('w2').cls], ['bad', 'dead']);
  assert.deepStrictEqual([edge('w3').to, edge('w3').cls], ['ask', 'hot']);
  assert.strictEqual(L.edges.length, 3);
});

test('UI-12 a wait on a task outside the snapshot draws no edge and does not block', () => {
  const t = task('w', 'p', 'queued', ['gone']);
  const L = Pipeline.layout(snapOf(['p'], [t]));
  assert.strictEqual(L.edges.length, 0);
  assert.strictEqual(Pipeline.pillState(L.nodes[0].task, L.byId), 'queued');
});

test('UI-12 a stuck task counts the open tasks it drags along', () => {
  const tasks = [task('bad', 'p', 'failed'), task('b', 'p', 'queued', ['bad'], 1), task('c', 'p', 'queued', ['b'], 2),
    task('d', 'p', 'queued', [], 3)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.deepStrictEqual(Pipeline.openDownstream('bad', L.byId).sort(), ['b', 'c']);
  assert.deepStrictEqual(Pipeline.openDownstream('d', L.byId), []);
  assert.strictEqual(Pipeline.pillState(L.byId.get('b'), L.byId), 'blocked');
});

test('UI-12 done tasks fold into one n-done toggle per lane and unfold on request', () => {
  const s = snapOf(['p', 'q'], [task('a', 'p', 'running'), task('b', 'q', 'queued')],
    [board('p', 7, ['d1', 'd2']), board('q', 0)]);
  const folded = Pipeline.layout(s);
  const fold = folded.nodes.filter((n) => n.fold);
  assert.deepStrictEqual(fold.map((n) => [n.project, n.count, n.open]), [['p', 7, false]]);
  assert.ok(!folded.nodes.some((n) => n.col === 'done' && !n.fold), 'no done task shows while folded');

  const open = Pipeline.layout(s, { doneOpen: new Set(['p']) });
  const done = open.nodes.filter((n) => n.col === 'done' && !n.fold);
  assert.deepStrictEqual(done.map((n) => n.id), ['d1', 'd2']);
  assert.ok(done.every((n) => n.x >= open.cols[5].x), 'done tasks sit in the done column');
  assert.ok(open.lanes[0].h > folded.lanes[0].h, 'the lane grows to hold them');
  assert.strictEqual(open.cols[5].count, 7);
});

test('UI-12 a project with only done tasks keeps its lane with the toggle', () => {
  const L = Pipeline.layout(snapOf(['p'], [], [board('p', 3, ['d1'])]));
  assert.deepStrictEqual(L.lanes.map((l) => l.project), ['p']);
  assert.strictEqual(L.nodes.length, 1);
  assert.ok(L.nodes[0].fold);
});

test('UI-12 gating shows ready for go and CI red; an empty snapshot lays out nothing', () => {
  const ready = { ...task('r', 'p', 'gating'), gate_verdict: { state: 'green', ready: true }, attention: { kind: 'go', owner: true } };
  const red = { ...task('x', 'p', 'gating'), gate_verdict: { state: 'red', ready: false }, attention: { kind: 'ci_red', owner: false } };
  const L = Pipeline.layout(snapOf(['p'], [ready, red]));
  assert.strictEqual(Pipeline.pillState(L.byId.get('r'), L.byId), 'ready');
  assert.strictEqual(Pipeline.pillState(L.byId.get('x'), L.byId), 'fixing');
  const empty = Pipeline.layout({ projects: [], tasks: [], board: [] });
  assert.deepStrictEqual([empty.nodes.length, empty.lanes.length, empty.H], [0, 0, 0]);
});

test('UI-12 a dependency cycle still lays out', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'queued', ['b']), task('b', 'p', 'queued', ['a'], 1)]));
  assert.strictEqual(L.nodes.length, 2);
});

test('UI-12 a task the daemon staged as owner sits in needs you', () => {
  const s = snapOf(['p'], [{ ...task('d', 'p', 'queued'), stage: 'owner' }]);
  assert.strictEqual(nodeOf(Pipeline.layout(s), 'd').col, 'owner');
});
