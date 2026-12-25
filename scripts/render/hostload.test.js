'use strict';
// SCENARIOS UI-38 to UI-42: the words of a host's load block; the views print what the keeper gave.
const test = require('node:test');
const assert = require('node:assert');
let L;
test.before(async () => { L = await import('../../internal/api/web/hostload.js'); });

const num = (value, limit) => ({ value, limit });
const hhmm = () => '14:02';
const GIB = 1024 ** 3;
const full = {
  state: 'full', mode: 'enforce', measure: 'load', sentence: 'Full: load 3.1 per core, limit 1.0', settling: 0,
  load_per_core: num(3.14, 1), memory_available_bytes: num(12 * GIB, 4 * GIB), memory_available_percent: num(12.4, 10),
  disk_free_bytes: num(40 * GIB, 10 * GIB), workers: num(6, 6), reading_age_seconds: 12, held_tasks: ['t1', 't2', 't3', 't4'], held_since: '2026-12-24T14:02:00Z',
};
const host = (load, extra = {}) => ({ name: 'A', reachable: true, load, ...extra });

test('UI-38 a full host: chip, sentence, four numbers each next to its limit, held tasks and the age', () => {
  const v = L.loadView(host(full), hhmm);
  assert.strictEqual(v.chip.text, 'Full');
  assert.strictEqual(v.sentence, 'Full: load 3.1 per core, limit 1.0');
  assert.deepStrictEqual(v.numbers.map((n) => [n.name, n.value, n.limit]), [
    ['Load', '3.1 per core', 'limit 1.0'], ['Memory', '12.0 GiB, 12 %', 'limit 4.0 GiB, 10 %'],
    ['Disk', '40.0 GiB free', 'limit 10.0 GiB'], ['Workers', '6 of 6', 'limit 6']]);
  assert.strictEqual(v.held.text, 'Holds 4 tasks since 14:02');
  assert.deepStrictEqual(v.held.tasks, ['t1', 't2', 't3', 't4']);
  assert.strictEqual(v.age, 'Reading 12 s old');
});

test('UI-39 observe: the held tasks would be held', () => {
  const v = L.loadView(host({ ...full, mode: 'observe', held_tasks: ['t1'] }), hhmm);
  assert.strictEqual(v.held.text, 'Would hold 1 task since 14:02');
});

test('UI-38 a host with room, settling, no reading and unreachable has its own chip', () => {
  const room = { ...full, state: 'room', measure: '', sentence: 'Has room', held_tasks: [], held_since: undefined };
  assert.strictEqual(L.loadView(host(room), hhmm).chip.text, 'Has room');
  assert.strictEqual(L.loadView(host({ ...room, settling: 2 }), hhmm).chip.text, 'Settling');
  assert.strictEqual(L.loadView(host({ ...room, state: 'unknown' }), hhmm).chip.text, 'No reading');
  assert.strictEqual(L.loadView(host(room, { reachable: false }), hhmm).chip.text, 'Unreachable');
  assert.strictEqual(L.loadView(host(room, { state: 'tunnel_down' }), hhmm).chip.text, 'Unreachable');
  assert.strictEqual(L.loadView(host(room, { state: 'up' }), hhmm).chip.text, 'Has room');
  assert.strictEqual(L.loadView(host(room), hhmm).held, null);
});

test('UI-39 no reading: the chip and the age; a missing reading never reads as room', () => {
  const none = { state: 'unknown', mode: 'enforce', measure: 'reading', sentence: 'No reading: the host has given no reading yet', settling: 0, workers: num(0, 6), held_tasks: [] };
  const v = L.loadView(host(none), hhmm);
  assert.strictEqual(v.chip.text, 'No reading');
  assert.strictEqual(v.age, 'No reading yet');
  assert.deepStrictEqual(v.numbers.map((n) => n.name), ['Workers']);
  assert.strictEqual(L.loadView(host({ ...none, reading_age_seconds: 400 }), hhmm).age, 'Reading 6 min old');
});

test('UI-39 a state from a newer daemon reads as No reading, never as room', () => {
  const v = L.loadView(host({ state: 'overheated', mode: 'enforce', settling: 0, workers: num(1, 6), held_tasks: [] }), hhmm);
  assert.strictEqual(v.chip.text, 'No reading');
  assert.match(v.sentence, /No reading/);
});

test('UI-40 without a load block there is no view and no queue chip', () => {
  assert.strictEqual(L.loadView(host(undefined), hhmm), null);
  assert.strictEqual(L.queueChip([host(undefined)], 't1'), null);
  assert.strictEqual(L.queueChip(undefined, 't1'), null);
});

test('UI-41 the queue chip names the host that holds the task, in enforce mode only', () => {
  assert.strictEqual(L.queueChip([host(full)], 't2'), 'host A full');
  assert.strictEqual(L.queueChip([host(full)], 'other'), null);
  assert.strictEqual(L.queueChip([host({ ...full, mode: 'observe' })], 't2'), null);
  assert.strictEqual(L.queueChip([host({ ...full, state: 'unknown' })], 't2'), 'host A no reading');
  assert.strictEqual(L.queueChip([host({ ...full, state: 'room' })], 't2'), null);
});

test('UI-41 the Projects view prints top and nothing for normal', () => {
  assert.strictEqual(L.rankText({ rank: 'top' }), 'top');
  assert.strictEqual(L.rankText({ rank: 'normal' }), '');
  assert.strictEqual(L.rankText({}), '');
});

// see SCENARIOS UI-42
test('UI-42 the idle line links the first whole-word task ID of the sentence and changes no text', () => {
  const s = 'Host far: 3 of 4 places free. 4 stand behind t-1, which is running.';
  assert.deepStrictEqual(L.idleParts({ sentence: s, task: 't-1' }), ['Host far: 3 of 4 places free. 4 stand behind ', 't-1', ', which is running.']);
  assert.deepStrictEqual(L.idleParts({ sentence: 't-12 waits on t-1.', task: 't-1' }), ['t-12 waits on ', 't-1', '.']);
  assert.deepStrictEqual(L.idleParts({ sentence: s }), [s, '', '']);
  assert.deepStrictEqual(L.idleParts({ sentence: s, task: 't-9' }), [s, '', '']);
  assert.strictEqual(L.idleParts(undefined), null);
});
