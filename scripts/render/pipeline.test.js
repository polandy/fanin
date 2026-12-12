'use strict';
// SCENARIOS UI-12: the layout logic of the pipeline view.
const test = require('node:test');
const assert = require('node:assert');
let Pipeline;
test.before(async () => { ({ Pipeline } = await import('../../internal/api/web/pipeline.js')); });

// The daemon delivers the stage (internal/api/attention.go); these fixtures spell it out.
const STAGE = { needs_owner: 'owner', paused: 'owner', failed: 'owner', running: 'running', gating: 'gating', post_merge: 'merging', done: 'done', canceled: 'done', backlog: 'backlog' };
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

test('UI-R12 layout reports the projects without a lane as idle, in snapshot order', () => {
  const L = Pipeline.layout(snapOf(['x', 'a', 'y', 'z'], [task('a1', 'a', 'running')]));
  assert.deepStrictEqual(L.lanes.map((l) => l.project), ['a']);
  assert.deepStrictEqual(L.idle, ['x', 'y', 'z']);
  assert.deepStrictEqual(Pipeline.layout(snapOf(['a'], [task('a1', 'a', 'running')])).idle, []);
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
  const tasks = [task('c1', 'p', 'running', [], 0), task('c2', 'p', 'queued', ['c1'], 1), task('x', 'p', 'queued', [], 5),
    task('y', 'p', 'running', ['x'], 6), task('z', 'p', 'gating', [], 7), task('w', 'p', 'queued', ['z'], 8)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const rowOf = (id) => nodeOf(L, id).row;
  assert.ok(rowOf('x') < rowOf('z'), 'the chain that starts queued comes before the one that starts at gating');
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

test('UI-12 a project with only done tasks keeps its lane with the toggle once expanded', () => {
  const L = Pipeline.layout(snapOf(['p'], [], [board('p', 3, ['d1'])]), { idleOpen: new Set(['p']) });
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

const queuedOf = (L) => L.nodes.filter((n) => !n.fold && n.col === 'queued');
const rowsOf = (n) => `${n.col}:${n.row}`;

test('UI-R12 tasks without edges stack column-wise and share a row when the column is free', () => {
  const tasks = [task('q1', 'p', 'queued', [], 0), task('q2', 'p', 'queued', [], 1), task('q3', 'p', 'queued', [], 2),
    task('r1', 'p', 'running', [], 3), task('g1', 'p', 'gating', [], 4)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.deepStrictEqual(['q1', 'q2', 'q3'].map((id) => nodeOf(L, id).row), [0, 1, 2]);
  assert.strictEqual(nodeOf(L, 'r1').row, 0);
  assert.strictEqual(nodeOf(L, 'g1').row, 0);
  assert.strictEqual(L.lanes[0].rows, 3);
  assert.strictEqual(new Set(L.nodes.map(rowsOf)).size, L.nodes.length, 'no two nodes share a cell');
});

test('UI-R12 a chain keeps its row, a single does not sit under its edge', () => {
  const tasks = [task('a', 'p', 'queued', [], 0), task('b', 'p', 'gating', ['a'], 1), task('s', 'p', 'running', [], 2)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.strictEqual(nodeOf(L, 'a').row, nodeOf(L, 'b').row);
  assert.notStrictEqual(nodeOf(L, 's').row, nodeOf(L, 'a').row, 'the edge a-b crosses the running column');
});

test('UI-R12 the queued column collapses above five entries into one stub and unfolds on request', () => {
  const five = Array.from({ length: 5 }, (_, i) => task('q' + i, 'p', 'queued', [], i));
  assert.ok(!Pipeline.layout(snapOf(['p'], five)).nodes.some((n) => n.fold), 'five entries stay open');
  const many = [...five, task('q5', 'p', 'queued', [], 5), task('r', 'p', 'running', [], 9)];
  const folded = Pipeline.layout(snapOf(['p'], many));
  assert.deepStrictEqual(queuedOf(folded), []);
  const stub = folded.nodes.find((n) => n.fold === 'queued');
  assert.deepStrictEqual([stub.project, stub.count, stub.open, stub.col], ['p', 6, false, 'queued']);
  assert.strictEqual(folded.cols[0].count, 6, 'the column head still counts every queued task');
  assert.ok(nodeOf(folded, 'r'), 'other stages are not folded');
  const open = Pipeline.layout(snapOf(['p'], many), { queuedOpen: new Set(['p']) });
  assert.strictEqual(queuedOf(open).length, 6);
  assert.strictEqual(open.nodes.find((n) => n.fold === 'queued').open, true);
  assert.ok(open.lanes[0].h > folded.lanes[0].h);
});

test('UI-R12 a collapsed queued column drops the edges to the hidden tasks', () => {
  const tasks = [task('a', 'p', 'running', [], 0), task('b', 'p', 'queued', ['a'], 1),
    ...Array.from({ length: 5 }, (_, i) => task('q' + i, 'p', 'queued', [], 2 + i))];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.strictEqual(L.edges.length, 0);
  assert.strictEqual(nodeOf(L, 'b'), undefined);
});

test('UI-R12 a lane without open work is one compact row with its last merge, and expands on request', () => {
  const s = snapOf(['busy', 'idle'], [task('a', 'busy', 'running')], [board('busy', 0),
    { project: 'idle', done: { count: 4, newest: [{ id: 'd1', title: 'd1', state: 'done', updated_at: '2026-11-30T08:00:00Z' },
      { id: 'd2', title: 'd2', state: 'done', updated_at: '2026-11-29T08:00:00Z' }] } }]);
  const L = Pipeline.layout(s);
  const idle = L.lanes.find((l) => l.project === 'idle');
  assert.strictEqual(idle.compact, true);
  assert.strictEqual(idle.lastMerge, '2026-11-30T08:00:00Z');
  assert.ok(idle.h <= Pipeline.COMPACT_H && idle.h < L.lanes[0].h / 2);
  assert.ok(!L.nodes.some((n) => n.project === 'idle' || (n.task && n.task.project === 'idle')), 'a compact lane draws no node');
  const open = Pipeline.layout(s, { idleOpen: new Set(['idle']) });
  const lane = open.lanes.find((l) => l.project === 'idle');
  assert.strictEqual(lane.compact, false);
  assert.ok(lane.h > Pipeline.COMPACT_H);
  assert.ok(open.nodes.some((n) => n.fold === 'done' && n.project === 'idle'));
});

test('UI-R12 the last merge of a compact lane also comes from the merges of today', () => {
  const s = { ...snapOf(['busy', 'idle', 'none'], [task('a', 'busy', 'running')]),
    merged_today: [{ id: 'm1', project: 'idle', title: 'm1', merged_at: '2026-11-30T09:00:00Z' }, { id: 'm2', project: 'idle', title: 'm2', merged_at: '2026-11-30T10:00:00Z' }] };
  const L = Pipeline.layout(s);
  assert.deepStrictEqual(L.lanes.map((l) => [l.project, l.compact, l.lastMerge]), [['busy', false, ''], ['idle', true, '2026-11-30T10:00:00Z']]);
});

test('UI-R12 UI-R17 agoLabel names the age in the largest whole unit, under a minute just now', () => {
  const now = Date.parse('2026-11-30T12:00:00Z');
  assert.deepStrictEqual(['2026-11-30T11:59:30Z', '2026-11-30T11:30:00Z', '2026-11-30T07:00:00Z', '2026-11-27T12:00:00Z', ''].map((t) => Pipeline.agoLabel(t, now)),
    ['just now', '30 min ago', '5 h ago', '3 d ago', '']);
});

// The render fixture's shape: 8 projects, one with about 120 open tasks (internal/api/testdata/render/large.json).
const large = () => {
  const fx = require('../../internal/api/testdata/render/large.json');
  const tasks = fx.tasks.map((t) => ({ id: t.ID, project: t.Project, title: t.Title, state: t.State, after: t.After,
    stage: STAGE[t.State] || 'queued', created_at: t.CreatedAt }));
  const boards = fx.projects.map((p) => {
    const d = fx.done.filter((t) => t.Project === p);
    return { project: p, done: { count: d.length * 3, newest: d.map((t) => ({ id: t.ID, title: t.Title, state: 'done', updated_at: t.UpdatedAt })) } };
  });
  return { fx, tasks, snap: snapOf(fx.projects, tasks, boards) };
};
const CHROME_H = 120; // page header and column head above the lanes

test('UI-R12 the large fixture fits every lane head into 900 px without scrolling', () => {
  const { fx, tasks, snap } = large();
  assert.strictEqual(fx.projects.length, 8);
  assert.ok(tasks.filter((t) => t.project === 'harbor').length >= 120);
  const L = Pipeline.layout(snap);
  assert.strictEqual(L.lanes.length, 8);
  assert.ok(L.lanes.filter((l) => l.compact).length >= 4, 'the projects without open work are compact');
  const lastHead = L.lanes[L.lanes.length - 1];
  assert.ok(CHROME_H + lastHead.y + Pipeline.LANE_HEAD <= 900, `last lane head ends at ${CHROME_H + lastHead.y + Pipeline.LANE_HEAD}`);
  assert.ok(CHROME_H + L.H <= 900, `the pipeline is ${CHROME_H + L.H} px tall`);
});

test('CH-16 UI-R12 backlog is one folded row per project, never a column node, and unfolds on request', () => {
  const tasks = [task('p1', 'p', 'backlog'), task('p2', 'p', 'backlog'), task('p3', 'p', 'queued')];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const fold = L.nodes.find((n) => n.fold === 'backlog');
  assert.strictEqual(fold.count, 2);
  assert.strictEqual(fold.id, Pipeline.BACKLOG_FOLD_ID + 'p');
  assert.deepStrictEqual(L.nodes.filter((n) => !n.fold).map((n) => n.id), ['p3'], 'no backlog task is placed while folded');
  assert.strictEqual(L.cols.find((c) => c.key === 'queued').count, 1, 'the queued count leaves the backlog out');
  const open = Pipeline.layout(snapOf(['p'], tasks), { backlogOpen: new Set(['p']) });
  assert.deepStrictEqual(open.nodes.filter((n) => !n.fold).map((n) => n.id).sort(), ['p1', 'p2', 'p3']);
});

test('CH-16 a project with only backlog still gets a lane', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('p1', 'p', 'backlog')]));
  assert.strictEqual(L.lanes[0].compact, false);
  assert.ok(L.nodes.some((n) => n.fold === 'backlog'));
});

test('UI-R13 queued tasks with an owner attention sit in the owner column, never in the queued fold', () => {
  const ask = { kind: 'question', owner: true, reason: 'Which table?' };
  const tasks = Array.from({ length: 8 }, (_, i) => task('t' + i, 'p', 'queued', [], i));
  for (const t of tasks.slice(0, 2)) Object.assign(t, { stage: 'owner', attention: ask });
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.strictEqual(L.nodes.find((n) => n.fold === 'queued').count, 6);
  assert.strictEqual(L.nodes.filter((n) => !n.fold && n.col === 'owner').length, 2);
  assert.strictEqual(L.cols.find((c) => c.key === 'owner').count, 2);
  assert.strictEqual(Pipeline.pillState(tasks[0], L.byId), 'asks');
  assert.strictEqual(Pipeline.pillState(tasks[7], L.byId), 'queued');
});

test('UI-R13 an open question wins over blocked in the pill', () => {
  const blocked = { ...task('b', 'p', 'queued', ['a']), stage: 'owner', attention: { kind: 'question', owner: true, reason: 'q?' } };
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'running'), blocked]));
  assert.strictEqual(Pipeline.pillState(L.byId.get('b'), L.byId), 'asks');
});

test('UI-R13 pillState names the red cause and one table holds the labels', () => {
  const red = (id, kind) => ({ ...task(id, 'p', 'gating'), attention: { kind, owner: false } });
  const L = Pipeline.layout(snapOf(['p'], [red('a', 'review_open'), red('b', 'conflict'), red('c', 'ci_red')]));
  assert.deepStrictEqual(['a', 'b', 'c'].map((id) => Pipeline.pillState(L.byId.get(id), L.byId)), ['reviewing', 'conflict', 'fixing']);
  const G = Pipeline.layout(snapOf(['p'], [red('d', 'gate_red')]));
  assert.strictEqual(Pipeline.pillState(G.byId.get('d'), G.byId), 'gatered');
  assert.deepStrictEqual(Object.fromEntries(Object.entries(Pipeline.RED_KINDS).map(([k, v]) => [k, [v.label, v.color]])),
    { review_open: ['review open', 'gating'], conflict: ['conflict', 'paused'], ci_red: ['CI red', 'failed'], gate_red: ['gate red', 'failed'] });
});

// A node as the browser measures it: the layout position plus a height.
const boxes = (L, h = 70) => new Map(L.nodes.map((n) => [n.id, { x: n.x, y: n.y, w: n.w, h }]));
const startOf = (d) => d.match(/^M([\d.]+) ([\d.]+)/).slice(1).map(Number);
const endOf = (d) => d.trim().split(/[ L]+/).slice(-2).map(Number);

test('UI-R04 two tasks of one chain in one column', () => {
  const tasks = [task('a', 'p', 'running', [], 0), task('b', 'p', 'running', ['a'], 1)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const e = L.edges[0];
  assert.strictEqual(e.sameCol, true);
  const pos = boxes(L);
  const d = Pipeline.edgePath(e, pos);
  const [b, a] = [pos.get('b'), pos.get('a')];
  const [x0, y0] = startOf(d);
  const [x1, y1] = endOf(d);
  assert.strictEqual(x0, x1, 'the edge is vertical');
  assert.ok(x0 > b.x && x0 < b.x + b.w && x0 > a.x && x0 < a.x + a.w, 'inside both nodes');
  assert.strictEqual(y0, b.y, 'starts at the top of the waiting node');
  assert.strictEqual(y1, a.y + a.h, 'ends at the bottom of its predecessor');
});

test('UI-R04 an edge between columns keeps its side-to-side path', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'running', [], 0), task('b', 'p', 'gating', ['a'], 1)]));
  assert.strictEqual(L.edges[0].sameCol, false);
  const pos = boxes(L);
  const d = Pipeline.edgePath(L.edges[0], pos);
  assert.deepStrictEqual(startOf(d), [pos.get('b').x, pos.get('b').y + 35]);
  assert.deepStrictEqual(endOf(d), [pos.get('a').x + pos.get('a').w, pos.get('a').y + 35]);
});

test('UI-R12 an empty column collapses to a stub and the columns right of it move left', () => {
  const tasks = [task('q', 'p', 'queued', [], 0), task('r', 'p', 'running', [], 1), task('g', 'p', 'gating', ['r'], 2)];
  const L = Pipeline.layout(snapOf(['p'], tasks, [board('p', 2, ['d1'])]));
  assert.strictEqual(Pipeline.STUB_W, 56);
  assert.deepStrictEqual(L.cols.map((c) => c.w), [252, 56, 214, 214, 56, 150]);
  assert.deepStrictEqual(L.cols.map((c) => !!c.stub), [false, true, false, false, true, false]);
  assert.strictEqual(L.W, 942);
  for (const n of L.nodes) {
    const col = L.cols.find((c) => c.key === n.col);
    assert.ok(n.x >= col.x && n.x + n.w <= col.x + col.w, `${n.id} is inside ${n.col}`);
  }
  const owned = Pipeline.layout(snapOf(['p'], [...tasks, task('o', 'p', 'needs_owner', [], 3)], [board('p', 2, ['d1'])]));
  assert.strictEqual(owned.cols.find((c) => c.key === 'owner').w, 214);
  assert.strictEqual(nodeOf(owned, 'r').x - nodeOf(L, 'r').x, 158);
  assert.strictEqual(owned.W, 942 + 158);
});

test('UI-R12 queued and done are no stubs while they hold only a fold', () => {
  const tasks = Array.from({ length: Pipeline.QUEUED_FOLD_MIN + 1 }, (_, i) => task('q' + i, 'p', 'queued', [], i));
  const L = Pipeline.layout(snapOf(['p'], tasks, [board('p', 3)]));
  assert.ok(L.nodes.every((n) => n.fold), 'only folds are placed');
  assert.deepStrictEqual(L.cols.map((c) => c.w), [252, 56, 56, 56, 56, 150]);
});

// UI-R23: an open queue of more than five tasks is a block of compact rows, grouped by waiting cause, below the lane's graph.
const waits = (t, kind) => ({ ...t, waiting: kind ? { kind, short: kind } : undefined });
const queue30 = () => {
  const ready = Array.from({ length: 10 }, (_, i) => task('ready' + i, 'p', 'queued', [], 20 + i));
  const pr = Array.from({ length: 12 }, (_, i) => waits(task('pr' + i, 'p', 'queued', [], 40 + i), 'active_pr'));
  const chained = [['a1', ['r'], 0], ['b1', ['r'], 1], ['a2', ['a1'], 2], ['b2', ['b1'], 3], ['a3', ['a2'], 4], ['b3', ['b2'], 5],
    ['a4', ['a3'], 6], ['b4', ['b2'], 7]].map(([id, after, c]) => waits(task(id, 'p', 'queued', after, c), 'predecessor'));
  return [task('r', 'p', 'running', [], 0), ...chained, ...pr, ...ready];
};
const QWIDTH = 720; // two queue columns of 340 px with their gap

test('UI-R23 the open queue groups ready, PR limit, chains in order, chain members adjacent, lane height from the rows', () => {
  const L = Pipeline.layout(snapOf(['p'], queue30()), { queuedOpen: new Set(['p']), width: QWIDTH });
  const q = L.lanes[0].queue;
  assert.strictEqual(q.cols, 2);
  assert.deepStrictEqual(q.groups.map((g) => [g.key, g.label, g.count]),
    [['ready', 'ready', 10], ['active_pr', 'wait on PR limit', 12], ['predecessor', 'in chains', 8]]);
  const chain = q.groups[2].ids;
  assert.deepStrictEqual(chain, ['a1', 'a2', 'a3', 'a4', 'b1', 'b2', 'b3', 'b4'], 'each task right after its predecessor');
  assert.deepStrictEqual(chain.map((id) => nodeOf(L, id).depth), [0, 1, 2, 3, 0, 1, 2, 2]);
  const rows = L.nodes.filter((n) => n.qrow);
  assert.strictEqual(rows.length, 30);
  assert.ok(rows.every((n) => n.col === 'queued' && n.w === Pipeline.QCOL_W));
  assert.strictEqual(nodeOf(L, 'r').row, 0);
  const first = Pipeline.LANE_HEAD + Pipeline.ROW_H;
  assert.strictEqual(L.lanes[0].h, first + 3 * Pipeline.QROW_H + Math.ceil(30 / 2) * Pipeline.QROW_H + Pipeline.LANE_PAD);
  assert.strictEqual(q.y, L.lanes[0].y + first, 'the block sits below the lane row');
  assert.ok(rows.every((n) => n.y >= q.y && n.y + Pipeline.QROW_H <= q.y + q.h && n.x >= q.x && n.x + n.w <= q.x + q.w), 'rows inside the block');
  const pr0 = nodeOf(L, 'pr0');
  assert.strictEqual(pr0.y, q.groups[1].y + Pipeline.QROW_H, 'a group starts under its header');
  assert.strictEqual(nodeOf(L, 'pr6').x, pr0.x + Pipeline.QCOL_W + Pipeline.QCOL_GAP, 'rows fill a column, then the next');
});

test('UI-R23 other waiting kinds follow the chains alphabetically', () => {
  const tasks = [waits(task('h', 'p', 'queued', [], 0), 'hold'), waits(task('b', 'p', 'queued', [], 1), 'budget'),
    waits(task('c', 'p', 'queued', [], 2), 'predecessor'), waits(task('w', 'p', 'queued', [], 3), 'active_pr'),
    task('x', 'p', 'queued', [], 4), task('y', 'p', 'queued', [], 5)];
  const L = Pipeline.layout(snapOf(['p'], tasks), { queuedOpen: new Set(['p']), width: QWIDTH });
  assert.deepStrictEqual(L.lanes[0].queue.groups.map((g) => g.key), ['ready', 'active_pr', 'predecessor', 'budget', 'hold']);
});

test('UI-R23 edges of compact rows are marked so the view draws them only for the selected task', () => {
  const L = Pipeline.layout(snapOf(['p'], queue30()), { queuedOpen: new Set(['p']), width: QWIDTH });
  assert.ok(L.edges.length > 0);
  assert.ok(L.edges.every((e) => e.q), 'every edge touches a compact row');
  assert.ok(L.edges.some((e) => e.from === 'a1' && e.to === 'r'));
});

test('UI-R23 five queued tasks keep their full nodes; a folded queue has no rows', () => {
  const five = Array.from({ length: 5 }, (_, i) => task('q' + i, 'p', 'queued', [], i));
  const L = Pipeline.layout(snapOf(['p'], five), { queuedOpen: new Set(['p']), width: QWIDTH });
  assert.ok(!L.nodes.some((n) => n.qrow));
  assert.strictEqual(L.lanes[0].queue, null);
  const folded = Pipeline.layout(snapOf(['p'], queue30()), { width: QWIDTH });
  assert.ok(!folded.nodes.some((n) => n.qrow));
  assert.strictEqual(folded.lanes[0].queue, null);
});
