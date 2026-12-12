'use strict';
// SCENARIOS UI-R28: the board stream refreshes only on the event types the server names as changing the snapshot;
// a heartbeat or a quiet event fetches nothing, and missed heartbeats mark the stream stale. Manual clock, no browser.
const test = require('node:test');
const assert = require('node:assert');
const stream = require('./stream-types.json');

const load = () => import('../../internal/api/web/livestream.js');

const BEAT_MS = 25000;

// fixture is a fake EventSource, a manual clock and a fetch counter the refresh calls.
function fixture() {
  const listeners = {};
  const es = {
    addEventListener(type, fn) { (listeners[type] = listeners[type] || []).push(fn); },
    emit(type, data = '') { for (const fn of listeners[type] || []) fn({ type, data }); },
    count(type) { return (listeners[type] || []).length; },
  };
  let now = 0;
  let timers = [];
  const after = (ms, fn) => {
    const t = { at: now + ms, fn, live: true };
    timers.push(t);
    return () => { t.live = false; };
  };
  const advance = (ms) => {
    const end = now + ms;
    for (;;) {
      const next = timers.filter((t) => t.live && t.at <= end).sort((a, b) => a.at - b.at)[0];
      if (!next) break;
      now = next.at;
      next.live = false;
      next.fn();
    }
    timers = timers.filter((t) => t.live);
    now = end;
  };
  const calls = { fetches: [], stale: 0 };
  return { es, advance, calls, after };
}

async function started(info = { ...stream, heartbeat_ms: BEAT_MS }) {
  const { liveStream } = await load();
  const f = fixture();
  const live = liveStream(f.es, { after: f.after, onRefresh: (type) => f.calls.fetches.push(type), onStale: () => { f.calls.stale++; } });
  live.listen(info);
  return { ...f, live };
}

test('UI-R28 a heartbeat triggers no fetch', async () => {
  const f = await started();
  f.es.emit(stream.heartbeat_event);
  f.advance(1000);
  assert.deepStrictEqual(f.calls.fetches, []);
});

test('UI-R28 a domain event the server names triggers a refresh; a quiet one has no listener', async () => {
  const f = await started();
  for (const quiet of ['progress', 'token_usage']) {
    assert.ok(!stream.refresh_types.includes(quiet), quiet + ' is quiet');
    assert.strictEqual(f.es.count(quiet), 0, 'no listener for ' + quiet);
  }
  f.es.emit('task_state');
  f.es.emit('question_asked');
  assert.deepStrictEqual(f.calls.fetches, ['task_state', 'question_asked']);
});

test('UI-R28 every refresh type gets one listener, however often the snapshot names it', async () => {
  const f = await started();
  f.live.listen({ ...stream, heartbeat_ms: BEAT_MS });
  for (const type of stream.refresh_types) assert.strictEqual(f.es.count(type), 1, type);
});

test('UI-R28 two missed heartbeats mark the stream stale once; a heartbeat in time keeps it live', async () => {
  const f = await started();
  f.advance(BEAT_MS * 1.5);
  f.es.emit(stream.heartbeat_event);
  f.advance(BEAT_MS * 1.5);
  assert.strictEqual(f.calls.stale, 0, 'a heartbeat re-arms the watchdog');
  f.advance(BEAT_MS);
  assert.strictEqual(f.calls.stale, 1);
  f.advance(BEAT_MS * 4);
  assert.strictEqual(f.calls.stale, 1, 'stale fires once until the next beat');
});

test('UI-R28 a domain event also counts as a beat', async () => {
  const f = await started();
  f.advance(BEAT_MS * 1.5);
  f.es.emit('task_state');
  f.advance(BEAT_MS * 1.5);
  assert.strictEqual(f.calls.stale, 0);
});

test('UI-R28 without a heartbeat interval there is no watchdog; stop ends it', async () => {
  const f = await started({ ...stream, heartbeat_ms: 0 });
  f.advance(BEAT_MS * 10);
  assert.strictEqual(f.calls.stale, 0);
  const g = await started();
  g.live.stop();
  g.advance(BEAT_MS * 10);
  assert.strictEqual(g.calls.stale, 0);
});
