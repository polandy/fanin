'use strict';
// SCENARIOS UI-R35, UI-R36: the drop planning of the Queue view (lanes, the batch a drop sends, the ghost's pill and
// the refused targets), without a browser.
const test = require('node:test');
const assert = require('node:assert');
let P;
test.before(async () => { P = await import('../../internal/api/web/queueplan.js'); });

const e = (id, position, extra = {}) => ({ id, position, priority: 'normal', rank: position * 1024, ...extra });
// ready is f1 (fix lane), h1 and h2 (high), then n1 to n4 (normal), in pick order.
const ready = () => [e('f1', 1, { fix_lane: true }), e('h1', 2, { priority: 'high' }), e('h2', 3, { priority: 'high' }),
  e('n1', 4), e('n2', 5), e('n3', 6), e('n4', 7)];

test('UI-R35 dropLane keeps the own lane next to it, else the less urgent neighbour', () => {
  const rest = ready().filter((x) => x.id !== 'n3');
  assert.strictEqual(P.dropLane(rest, 3, P.LANE_NORMAL), P.LANE_NORMAL, 'between h2 and n1: own lane');
  assert.strictEqual(P.dropLane(rest, 2, P.LANE_NORMAL), P.LANE_HIGH, 'between two high tasks');
  assert.strictEqual(P.dropLane(rest, 1, P.LANE_NORMAL), P.LANE_HIGH, 'between fix lane and high: the less urgent');
  assert.strictEqual(P.dropLane(rest, 0, P.LANE_NORMAL), P.LANE_FIX, 'above the fix lane task');
  assert.strictEqual(P.dropLane(rest, rest.length, P.LANE_HIGH), P.LANE_NORMAL, 'the end of the normal lane');
  assert.strictEqual(P.dropLane([], 0, P.LANE_HIGH), P.LANE_HIGH, 'an empty queue keeps the lane');
});

test('UI-R35 planDrop into the high lane changes the priority and places it before the next high task', () => {
  const p = P.planDrop(ready(), 'n3', 1);
  assert.strictEqual(P.pill(p), '#6 → #2 · normal → high · passes 4');
  assert.deepStrictEqual(p.ops, [{ task: 'n3', priority: 'high', place: 'before', ref: 'h1' }]);
  assert.deepStrictEqual(p.order, ['f1', 'n3', 'h1', 'h2', 'n1', 'n2', 'n4']);
  assert.strictEqual(p.block, 1);
});

test('UI-R35 planDrop inside the own lane moves only; down it lets tasks pass; at its place it is a noop', () => {
  const up = P.planDrop(ready(), 'n3', 3);
  assert.deepStrictEqual(up.ops, [{ task: 'n3', place: 'before', ref: 'n1' }]);
  assert.strictEqual(P.pill(up), '#6 → #4 · passes 2');
  const down = P.planDrop(ready(), 'n1', 6);
  assert.deepStrictEqual(down.ops, [{ task: 'n1', place: 'after', ref: 'n4' }]);
  assert.strictEqual(P.pill(down), '#4 → #7 · lets 3 pass');
  assert.ok(P.planDrop(ready(), 'n3', 5).noop);
});

test('UI-R35 planDrop into the last place of a lane goes after its last task; a lone task changes only its priority', () => {
  const p = P.planDrop(ready(), 'h1', 6);
  assert.deepStrictEqual(p.ops, [{ task: 'h1', priority: 'normal', place: 'after', ref: 'n4' }]);
  assert.deepStrictEqual(P.planDrop([e('h1', 1, { priority: 'high' }), e('n1', 2)], 'n1', 0).ops, [{ task: 'n1', priority: 'high', place: 'before', ref: 'h1' }]);
  assert.deepStrictEqual(P.planDrop([e('h1', 1, { priority: 'high' }), e('n1', 2)], 'n1', 1).ops, [{ task: 'n1', priority: 'high', place: 'after', ref: 'h1' }]);
  assert.ok(P.planDrop([e('n1', 1)], 'n1', 0).noop);
});

test('UI-R35 planDrop above the fix lane asks for an expedite; a fix lane task keeps its order', () => {
  const p = P.planDrop(ready(), 'n3', 0);
  assert.ok(p.expedite);
  assert.deepStrictEqual(p.ops, []);
  assert.strictEqual(P.pill(p), '#6 → fix lane · expedite, needs a reason');
  const f = P.planDrop(ready(), 'f1', 3);
  assert.strictEqual(f.refused, P.REFUSE.fixLane);
  assert.strictEqual(P.pill(f), '✕ the fix lane keeps its own order');
  assert.ok(P.planDrop(ready(), 'f1', 0).noop);
});

test('UI-R36 a chain travels right behind its head and takes the new priority along', () => {
  const kids = [{ id: 'w1' }, { id: 'w2' }];
  const p = P.planDrop(ready(), 'n1', 2, kids);
  assert.deepStrictEqual(p.ops, [
    { task: 'n1', priority: 'high', place: 'before', ref: 'h2' },
    { task: 'w1', place: 'after', ref: 'n1', priority: 'high' },
    { task: 'w2', place: 'after', ref: 'w1', priority: 'high' },
  ]);
  assert.strictEqual(p.block, 3);
  assert.strictEqual(P.pill(p), '#4 → #3 · normal → high · passes 1 · +2 chained');
  assert.deepStrictEqual(P.chainOps('n1', kids, ''), [{ task: 'w1', place: 'after', ref: 'n1' }, { task: 'w2', place: 'after', ref: 'w1' }]);
  assert.strictEqual(P.chainNote(0), '');
  assert.strictEqual(P.chainNote(1), ' with its 1 chained task');
  assert.strictEqual(P.chainNote(5), ' with its 5 chained tasks');
  assert.strictEqual(P.CHAIN_CONFIRM_MIN, 6);
});

test('UI-R36 Up and Down, by button or key, offer no neighbour across the fix lane edge', () => {
  const ready = [{ id: 'f1', fix_lane: true }, { id: 'n1' }, { id: 'n2' }];
  const ids = (i) => P.neighbours(ready[i], ready, i).map((x) => x && x.id);
  assert.deepStrictEqual(ids(0), [undefined, undefined]);
  assert.deepStrictEqual(ids(1), [undefined, 'n2']);
  assert.deepStrictEqual(ids(2), ['n1', undefined]);
});

test('UI-R36 Up and Down step past a task of the other side', () => {
  const ready = [{ id: 'n1' }, { id: 'f1', fix_lane: true }, { id: 'n2' }];
  const ids = (i) => P.neighbours(ready[i], ready, i).map((x) => x && x.id);
  assert.deepStrictEqual(ids(0), [undefined, 'n2']);
  assert.deepStrictEqual(ids(2), ['n1', undefined]);
  assert.deepStrictEqual(ids(1), [undefined, undefined]);
});

test('UI-R35 a waiting task moves inside its chain, never before what it waits for or behind what waits for it', () => {
  // w1 and w3 wait for the head n1, w2 waits for w1.
  const kids = [{ id: 'w1', after: ['n1'] }, { id: 'w2', after: ['w1'] }, { id: 'w3', after: ['n1'] }];
  const ok = P.planKidDrop(kids, 'w3', 0, 'n1');
  assert.deepStrictEqual(ok.ops, [{ task: 'w3', place: 'before', ref: 'w1' }]);
  assert.strictEqual(P.pill(ok), '#3 → #1 in the chain of n1');
  assert.deepStrictEqual(P.planKidDrop(kids, 'w1', 2, 'n1').refused, P.REFUSE.dependent('w2'));
  assert.strictEqual(P.REFUSE.dependent('w2'), 'w2 waits for it, so it cannot go behind w2');
  assert.deepStrictEqual(P.planKidDrop(kids, 'w2', 0, 'n1').refused, P.REFUSE.prereq('w1'));
  assert.ok(P.planKidDrop(kids, 'w2', 1, 'n1').noop);
  assert.deepStrictEqual(P.planKidDrop(kids, 'w1', 1, 'n1').refused, P.REFUSE.dependent('w2'));
  assert.deepStrictEqual(P.planKidDrop([...kids, { id: 'w4', after: ['n1'] }], 'w3', 3, 'n1').ops, [{ task: 'w3', place: 'after', ref: 'w4' }]);
});

test('UI-R35 the refusal texts name the cause', () => {
  assert.strictEqual(P.REFUSE.project('o'), 'the order is per project and o is another one');
  assert.strictEqual(P.REFUSE.chain('n1'), 'it waits in the chain of n1 and stays there');
  assert.strictEqual(P.REFUSE.running, 'running and gated tasks stay on top');
  assert.deepStrictEqual(P.LANE_KEYS.map((_, i) => P.LANE_LABELS[i]), ['fix lane', 'high', 'normal']);
  assert.strictEqual(P.pill({ refused: P.REFUSE.running }), '✕ running and gated tasks stay on top');
});

test('UI-R36 a chain takes along only the kids on the head\'s side of the fix lane', () => {
  const lane = { id: 'f1', fix_lane: true };
  const kids = [{ id: 'w1' }, { id: 'w2', fix_lane: true }, { id: 'w3' }];
  assert.deepStrictEqual(P.sameSide({ id: 'n1' }, kids).map((k) => k.id), ['w1', 'w3']);
  assert.deepStrictEqual(P.sameSide(lane, kids).map((k) => k.id), ['w2']);
  const ready = [lane, { id: 'n1', priority: 'normal', position: 2 }, { id: 'n2', priority: 'normal', position: 3 }];
  const plan = P.planDrop(ready, 'n2', 1, kids);
  assert.deepStrictEqual(plan.ops.map((o) => o.task), ['n2', 'w1', 'w3']);
  assert.strictEqual(plan.chained, 2);
  assert.strictEqual(plan.block, 3);
});

test('UI-R35 a waiting task is placed only by tasks on its side of the fix lane', () => {
  const kids = [{ id: 'w1' }, { id: 'f1', fix_lane: true }, { id: 'w2' }];
  assert.deepStrictEqual(P.planKidDrop(kids, 'w2', 1, 'n1').ops, [{ task: 'w2', place: 'after', ref: 'w1' }]);
  assert.deepStrictEqual(P.planKidDrop(kids, 'f1', 0, 'n1').refused, P.REFUSE.laneEdge);
});
