'use strict';
// SCENARIOS UI-R25: the splash controller is a state machine; every transition is checked with a manual clock.
const test = require('node:test');
const assert = require('node:assert');

const load = () => import('../../internal/api/web/splash.js');

// fixture is a fake overlay root, a fake main and a manual clock; phases records every fanin:splash event.
function fixture(reduced = false) {
  const listeners = {};
  const attrs = {};
  const phases = [];
  const root = {
    dataset: {},
    dispatchEvent(e) { phases.push(e.detail.phase); return true; },
    addEventListener(type, fn) { (listeners[type] = listeners[type] || []).push(fn); },
  };
  const main = { setAttribute(k, v) { attrs[k] = v; }, removeAttribute(k) { delete attrs[k]; } };
  let now = 0;
  let timers = [];
  const clock = {
    now: () => now,
    after(ms, fn) {
      const t = { at: now + ms, fn, live: true };
      timers.push(t);
      return () => { t.live = false; };
    },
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
    now = end;
  };
  const animationEnd = (target) => (listeners.animationend || []).forEach((fn) => fn({ target }));
  return { root, main, attrs, phases, clock, advance, animationEnd, reducedMotion: { matches: reduced } };
}

async function started(reduced = false) {
  const { createSplash } = await load();
  const f = fixture(reduced);
  const splash = createSplash({ root: f.root, main: f.main, clock: f.clock, reducedMotion: f.reducedMotion });
  splash.start();
  return { ...f, splash };
}

test('UI-R25 start enters wait and fires fanin:splash', async () => {
  const s = await started();
  assert.strictEqual(s.root.dataset.phase, 'wait');
  assert.deepStrictEqual(s.phases, ['wait']);
});

test('UI-R25 a snapshot under SPLASH_SHOW_MS shows no splash, one after it settles', async () => {
  const { SPLASH_SHOW_MS } = await load();
  const fast = await started();
  fast.advance(SPLASH_SHOW_MS - 1);
  fast.splash.snapshot();
  assert.strictEqual(fast.root.dataset.phase, 'done');
  const slow = await started();
  slow.advance(SPLASH_SHOW_MS + 1);
  slow.splash.snapshot();
  assert.strictEqual(slow.root.dataset.phase, 'settle');
  assert.deepStrictEqual(slow.phases, ['wait', 'settle']);
});

test('UI-R25 reduced motion skips settle', async () => {
  const s = await started(true);
  s.advance(500);
  s.splash.snapshot();
  assert.strictEqual(s.root.dataset.phase, 'done');
});

test('UI-R25 settle ends on the animationend of the root, not on a child', async () => {
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  s.animationEnd({});
  assert.strictEqual(s.root.dataset.phase, 'settle');
  s.animationEnd(s.root);
  assert.strictEqual(s.root.dataset.phase, 'done');
});

test('UI-R25 settle ends after SPLASH_OUTRO_MAX_MS without animationend', async () => {
  const { SPLASH_OUTRO_MAX_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  s.advance(SPLASH_OUTRO_MAX_MS - 1);
  assert.strictEqual(s.root.dataset.phase, 'settle');
  s.advance(1);
  assert.strictEqual(s.root.dataset.phase, 'done');
});

test('UI-R25 a hanging snapshot hands over to main[aria-busy] after SPLASH_WAIT_MAX_MS', async () => {
  const { SPLASH_WAIT_MAX_MS } = await load();
  const s = await started();
  s.advance(SPLASH_WAIT_MAX_MS - 1);
  assert.strictEqual(s.root.dataset.phase, 'wait');
  assert.strictEqual(s.attrs['aria-busy'], undefined);
  s.advance(1);
  assert.strictEqual(s.root.dataset.phase, 'done');
  assert.strictEqual(s.attrs['aria-busy'], 'true');
});

test('UI-R25 a snapshot after the hand-over changes nothing', async () => {
  const { SPLASH_WAIT_MAX_MS } = await load();
  const s = await started();
  s.advance(SPLASH_WAIT_MAX_MS);
  s.splash.snapshot();
  assert.deepStrictEqual(s.phases, ['wait', 'done']);
});

test('UI-R25 error and skip end the splash in the same tick', async () => {
  const err = await started();
  err.splash.error();
  assert.strictEqual(err.root.dataset.phase, 'done');
  const skipWait = await started();
  skipWait.splash.skip();
  assert.strictEqual(skipWait.root.dataset.phase, 'done');
  const skipSettle = await started();
  skipSettle.advance(500);
  skipSettle.splash.snapshot();
  skipSettle.splash.skip();
  assert.strictEqual(skipSettle.root.dataset.phase, 'done');
});

test('UI-R25 done is final and fires once', async () => {
  const s = await started();
  s.splash.skip();
  s.splash.snapshot();
  s.splash.error();
  s.splash.skip();
  s.advance(10000);
  assert.deepStrictEqual(s.phases, ['wait', 'done']);
  assert.strictEqual(s.attrs['aria-busy'], undefined);
});

test('UI-R25 an error or snapshot cancels the pending timers', async () => {
  const s = await started();
  s.splash.error();
  s.advance(10000);
  assert.strictEqual(s.attrs['aria-busy'], undefined, 'the hand-over timer is gone');
});
