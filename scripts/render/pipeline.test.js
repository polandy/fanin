'use strict';
// SCENARIOS UI-12, UI-R41: the layout logic of the pipeline board.
const test = require('node:test');
const assert = require('node:assert');
let Pipeline;
let QUEUED_RAIL_W;
let DONE_RAIL_W;
test.before(async () => { ({ Pipeline, QUEUED_RAIL_W, DONE_RAIL_W } = await import('../../internal/api/web/pipeline.js')); });

// The daemon delivers the stage (internal/api/attention.go); these fixtures spell it out.
const STAGE = { needs_owner: 'owner', paused: 'owner', failed: 'owner', running: 'running', gating: 'gating', post_merge: 'merging', done: 'done', canceled: 'done', backlog: 'backlog' };
const task = (id, project, state, after = [], created = 0) => ({
  id, project, title: id, state, after, stage: STAGE[state] || 'queued', created_at: new Date(Date.UTC(2026, 10, 30, 12, created)).toISOString(),
});
const board = (project, count, ids = [], next = []) => ({ project, next: next.map((id) => ({ id })), done: { count, newest: ids.map((id) => ({ id, title: id, state: 'done' })) } });
const snapOf = (projects, tasks, boards = []) => ({
  projects, tasks, board: boards.length ? boards : projects.map((p) => board(p, 0)), runs: [], holds: [], locks: [], project_info: [],
});
const laneOf = (L, project) => L.lanes.find((l) => l.project === project);
const ids = (ts) => ts.map((t) => t.id);

test('UI-R41 the board columns are the Queued rail, Running, Gate & merge and the Done rail', () => {
  assert.deepStrictEqual(Pipeline.COLUMNS.map((c) => c.label), ['Queued', 'Running', 'Gate & merge', 'Done']);
  assert.deepStrictEqual(Pipeline.COLUMNS.map((c) => c.rail), [true, false, false, true]);
  assert.deepStrictEqual(Pipeline.COLUMNS.filter((c) => c.rail).map((c) => c.w), [QUEUED_RAIL_W, DONE_RAIL_W]);
  assert.deepStrictEqual(['running', 'gating', 'merging', 'owner', 'queued'].map(Pipeline.cellOf), ['running', 'gate', 'gate', '', '']);
});

// The state-to-column rules live in Go (internal/api/attention_test.go, UI-R13); the browser reads the stage.
test('UI-12 a task lands in the column its stage names', () => {
  for (const col of Pipeline.STAGES) assert.strictEqual(Pipeline.stageOf({ state: 'x', stage: col }), col, col);
});

test('UI-12 one lane per project in snapshot order, a project with nothing has none', () => {
  const L = Pipeline.layout(snapOf(['b', 'a', 'idle'], [task('a1', 'a', 'running'), task('b1', 'b', 'queued')]));
  assert.deepStrictEqual(L.lanes.map((l) => l.project), ['b', 'a']);
});

test('UI-R12 layout reports the projects without a lane as idle, in snapshot order', () => {
  const L = Pipeline.layout(snapOf(['x', 'a', 'y', 'z'], [task('a1', 'a', 'running')]));
  assert.deepStrictEqual(L.lanes.map((l) => l.project), ['a']);
  assert.deepStrictEqual(L.idle, ['x', 'y', 'z']);
  assert.deepStrictEqual(Pipeline.layout(snapOf(['a'], [task('a1', 'a', 'running')])).idle, []);
});

test('UI-R41 owner tasks form the band, running and gate tasks their cells, queued and done only count', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('q', 'p', 'queued'), task('o', 'p', 'needs_owner'), task('r', 'p', 'running'),
    task('g', 'p', 'gating'), task('m', 'p', 'post_merge')], [board('p', 4, ['d1'])]));
  const lane = laneOf(L, 'p');
  assert.deepStrictEqual(ids(lane.band), ['o']);
  assert.deepStrictEqual(ids(lane.cells.running), ['r']);
  assert.deepStrictEqual(ids(lane.cells.gate), ['g', 'm']);
  assert.deepStrictEqual([lane.queued.count, lane.queued.next.id, lane.done.count, lane.done.newest.id], [1, 'q', 4, 'd1']);
  assert.deepStrictEqual(L.cols.map((c) => c.count), [1, 1, 2, 4]);
});

test('UI-12 a chain reads upstream first inside a cell; chains are ordered by their earliest stage, then by creation', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('late', 'p', 'running', [], 5), task('b', 'p', 'running', ['a'], 2), task('a', 'p', 'running', [], 3)]));
  assert.deepStrictEqual(ids(laneOf(L, 'p').cells.running), ['a', 'b', 'late']);
});

test('UI-12 the layout is the same for the same snapshot', () => {
  const s = snapOf(['p'], [task('a', 'p', 'running'), task('b', 'p', 'gating', ['a'], 1), task('c', 'p', 'queued', [], 2)]);
  assert.deepStrictEqual(JSON.stringify(Pipeline.layout(s).lanes), JSON.stringify(Pipeline.layout(s).lanes));
});

test('UI-12 edges join the cards on the board, from the waiting task to its dependency; stuck and dead waits are marked', () => {
  const tasks = [task('ok', 'p', 'running'), task('w1', 'p', 'gating', ['ok'], 1),
    task('bad', 'p', 'failed', [], 2), task('w2', 'p', 'running', ['bad'], 3),
    task('ask', 'p', 'needs_owner', [], 4), task('w3', 'p', 'running', ['ask'], 5), task('q', 'p', 'queued', ['ok'], 6)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  const edge = (from) => L.edges.find((e) => e.from === from);
  assert.deepStrictEqual([edge('w1').to, edge('w1').cls], ['ok', '']);
  assert.deepStrictEqual([edge('w2').to, edge('w2').cls], ['bad', 'dead']);
  assert.deepStrictEqual([edge('w3').to, edge('w3').cls], ['ask', 'hot']);
  assert.strictEqual(edge('q'), undefined, 'a queued task is no card, so it has no edge');
  assert.strictEqual(L.edges.length, 3);
  const dead = Pipeline.layout(snapOf(['p'], [{ ...task('x', 'p', 'canceled'), stage: 'owner' }, task('y', 'p', 'running', ['x'], 1)]));
  assert.strictEqual(dead.edges[0].cls, 'dead');
});

test('UI-12 a wait on a task outside the snapshot draws no edge and does not block', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('w', 'p', 'queued', ['gone'])]));
  assert.strictEqual(L.edges.length, 0);
  assert.strictEqual(Pipeline.pillState(L.byId.get('w'), L.byId), 'queued');
});

test('UI-12 a stuck task counts the open tasks it drags along', () => {
  const tasks = [task('bad', 'p', 'failed'), task('b', 'p', 'queued', ['bad'], 1), task('c', 'p', 'queued', ['b'], 2),
    task('d', 'p', 'queued', [], 3)];
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.deepStrictEqual(Pipeline.openDownstream('bad', L.byId).sort(), ['b', 'c']);
  assert.deepStrictEqual(Pipeline.openDownstream('d', L.byId), []);
  assert.strictEqual(Pipeline.pillState(L.byId.get('b'), L.byId), 'blocked');
});

test('UI-12 UI-R41 the Done rail counts the lane\'s done tasks and names the newest; the column head sums the lanes', () => {
  const L = Pipeline.layout(snapOf(['p', 'q'], [task('a', 'p', 'running'), task('b', 'q', 'queued')], [board('p', 7, ['d1', 'd2']), board('q', 0)]));
  assert.deepStrictEqual(L.lanes.map((l) => [l.project, l.done.count, l.done.newest && l.done.newest.id]), [['p', 7, 'd1'], ['q', 0, null]]);
  assert.strictEqual(L.cols.find((c) => c.key === 'done').count, 7);
  assert.strictEqual(L.byId.get('d2').stage, 'done', 'the newest done tasks are known by id for the task page');
});

test('UI-12 gating shows ready for go and CI red; an empty snapshot lays out nothing', () => {
  const ready = { ...task('r', 'p', 'gating'), gate_verdict: { state: 'green', ready: true }, attention: { kind: 'go', owner: true } };
  const red = { ...task('x', 'p', 'gating'), gate_verdict: { state: 'red', ready: false }, attention: { kind: 'ci_red', owner: false } };
  const L = Pipeline.layout(snapOf(['p'], [ready, red]));
  assert.strictEqual(Pipeline.pillState(L.byId.get('r'), L.byId), 'ready');
  assert.strictEqual(Pipeline.pillState(L.byId.get('x'), L.byId), 'fixing');
  const empty = Pipeline.layout({ projects: [], tasks: [], board: [] });
  assert.deepStrictEqual([empty.lanes.length, empty.edges.length], [0, 0]);
});

test('UI-12 a dependency cycle still lays out', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'running', ['b']), task('b', 'p', 'running', ['a'], 1)]));
  assert.strictEqual(laneOf(L, 'p').cells.running.length, 2);
});

test('UI-12 a task the daemon staged as owner sits in the Needs-you band', () => {
  const L = Pipeline.layout(snapOf(['p'], [{ ...task('d', 'p', 'queued'), stage: 'owner' }]));
  assert.deepStrictEqual(ids(laneOf(L, 'p').band), ['d']);
  assert.strictEqual(laneOf(L, 'p').queued.count, 0);
});

test('UI-R12 a lane without open work is one compact row with its last merge, and expands on request', () => {
  const s = snapOf(['busy', 'idle'], [task('a', 'busy', 'running')], [board('busy', 0),
    { project: 'idle', done: { count: 4, newest: [{ id: 'd1', title: 'd1', state: 'done', updated_at: '2026-11-30T08:00:00Z' },
      { id: 'd2', title: 'd2', state: 'done', updated_at: '2026-11-29T08:00:00Z' }] } }]);
  const idle = laneOf(Pipeline.layout(s), 'idle');
  assert.strictEqual(idle.compact, true);
  assert.strictEqual(idle.lastMerge, '2026-11-30T08:00:00Z');
  const open = laneOf(Pipeline.layout(s, { idleOpen: new Set(['idle']) }), 'idle');
  assert.strictEqual(open.compact, false);
  assert.strictEqual(open.done.count, 4);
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

test('UI-R12 the large fixture keeps its 120 queued tasks in one rail card and the idle projects compact', () => {
  const fx = require('../../internal/api/testdata/render/large.json');
  const tasks = fx.tasks.map((t) => ({ id: t.ID, project: t.Project, title: t.Title, state: t.State, after: t.After || [],
    stage: STAGE[t.State] || 'queued', created_at: t.CreatedAt }));
  const boards = fx.projects.map((p) => {
    const d = fx.done.filter((t) => t.Project === p);
    return { project: p, done: { count: d.length * 3, newest: d.map((t) => ({ id: t.ID, title: t.Title, state: 'done', updated_at: t.UpdatedAt })) } };
  });
  const L = Pipeline.layout(snapOf(fx.projects, tasks, boards));
  assert.strictEqual(L.lanes.length, 8);
  assert.ok(L.lanes.filter((l) => l.compact).length >= 4, 'the projects without open work are compact');
  const harbor = laneOf(L, 'harbor');
  assert.ok(harbor.queued.count >= 100, 'harbor queued ' + harbor.queued.count);
  const cards = harbor.band.length + harbor.cells.running.length + harbor.cells.gate.length;
  assert.ok(cards < 20, 'harbor draws ' + cards + ' cards, not one per queued task');
});

test('CH-16 backlog is counted in the queued rail of its project, never a card, and is not in the queued count', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('p1', 'p', 'backlog'), task('p2', 'p', 'backlog'), task('p3', 'p', 'queued')]));
  const lane = laneOf(L, 'p');
  assert.deepStrictEqual([lane.queued.backlog, lane.queued.count], [2, 1]);
  assert.strictEqual(L.cols.find((c) => c.key === 'queued').count, 1);
});

test('CH-16 a project with only backlog still gets a lane', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('p1', 'p', 'backlog')]));
  assert.strictEqual(L.lanes[0].compact, false);
  assert.strictEqual(L.lanes[0].queued.backlog, 1);
});

test('UI-R13 queued tasks with an owner attention sit in the band, never in the queued count', () => {
  const ask = { kind: 'question', owner: true, reason: 'Which table?' };
  const tasks = Array.from({ length: 8 }, (_, i) => task('t' + i, 'p', 'queued', [], i));
  for (const t of tasks.slice(0, 2)) Object.assign(t, { stage: 'owner', attention: ask });
  const L = Pipeline.layout(snapOf(['p'], tasks));
  assert.strictEqual(laneOf(L, 'p').queued.count, 6);
  assert.strictEqual(laneOf(L, 'p').band.length, 2);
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
    { review_open: ['review open', 'gating'], conflict: ['conflict', 'paused'], ci_red: ['CI red', 'failed'], gate_red: ['checks red', 'failed'] });
});

const startOf = (d) => d.match(/^M([\d.]+) ([\d.]+)/).slice(1).map(Number);
const endOf = (d) => d.trim().split(/[ L]+/).slice(-2).map(Number);

test('UI-R04 two tasks of one chain in one column are joined vertically, whichever sits higher', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'running', [], 0), task('b', 'p', 'running', ['a'], 1)]));
  const e = L.edges[0];
  assert.strictEqual(e.sameCol, true);
  const a = { x: 10, y: 10, w: 200, h: 70 };
  const b = { x: 10, y: 90, w: 200, h: 70 };
  const d = Pipeline.edgePath(e, new Map([['a', a], ['b', b]]));
  assert.strictEqual(startOf(d)[0], endOf(d)[0], 'the edge is vertical');
  assert.deepStrictEqual([startOf(d)[1], endOf(d)[1]], [b.y, a.y + a.h], 'top of the waiting card to the bottom of its predecessor');
  const up = Pipeline.edgePath(e, new Map([['a', b], ['b', a]]));
  assert.deepStrictEqual([startOf(up)[1], endOf(up)[1]], [a.y + a.h, b.y], 'bottom of the waiting card to the top of its predecessor');
});

test('UI-R04 an edge between columns keeps its side-to-side path', () => {
  const L = Pipeline.layout(snapOf(['p'], [task('a', 'p', 'running', [], 0), task('b', 'p', 'gating', ['a'], 1)]));
  assert.strictEqual(L.edges[0].sameCol, false);
  const pos = new Map([['a', { x: 10, y: 10, w: 200, h: 70 }], ['b', { x: 230, y: 10, w: 200, h: 70 }]]);
  const d = Pipeline.edgePath(L.edges[0], pos);
  assert.deepStrictEqual(startOf(d), [230, 45]);
  assert.deepStrictEqual(endOf(d), [210, 45]);
  const right = Pipeline.edgePath({ from: 'a', to: 'b', sameCol: false }, pos);
  assert.deepStrictEqual([startOf(right), endOf(right)], [[210, 45], [230, 45]]);
});

test('UI-R23 the queued rail names the daemon\'s next task, else the oldest one without a wait, and why the rest waits', () => {
  const wait = (t) => ({ ...t, waiting: { kind: 'active_pr', short: 'PR limit' } });
  const tasks = [wait(task('old', 'p', 'queued', [], 0)), task('mid', 'p', 'queued', [], 1), task('new', 'p', 'queued', [], 2)];
  assert.strictEqual(laneOf(Pipeline.layout(snapOf(['p'], tasks)), 'p').queued.next.id, 'mid');
  const L = Pipeline.layout(snapOf(['p'], tasks, [board('p', 0, [], ['gone', 'new'])]));
  const q = laneOf(L, 'p').queued;
  assert.strictEqual(q.next.id, 'new');
  assert.deepStrictEqual(q.why.map((g) => [g.label, g.count]), [['ready', 2], ['wait on PR limit', 1]]);
  assert.strictEqual(laneOf(Pipeline.layout(snapOf(['p'], [task('r', 'p', 'running')])), 'p').queued.next, null);
});
