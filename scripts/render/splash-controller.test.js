'use strict';
// SCENARIOS UI-R25: the splash controller is a state machine; every transition is checked with a manual clock.
// The P2 scene is pure: its end frame is checked against the brand mark here, without a browser.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const load = () => import('../../internal/api/web/splash.js');

const FRAME_MS = 16;

// fixture is a fake overlay root, a fake main and a manual clock whose frames come every FRAME_MS; phases records
// every fanin:splash event, paints every frame drawn as [waitMs, outroMs].
function fixture(reduced = false) {
  const listeners = {};
  const attrs = {};
  const phases = [];
  const paints = [];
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
    frame(fn) { return clock.after(FRAME_MS, fn); },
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
  const paint = (waitMs, outroMs) => paints.push([waitMs, outroMs]);
  return { root, main, attrs, phases, paints, paint, clock, advance, animationEnd, reducedMotion: { matches: reduced } };
}

async function started(reduced = false) {
  const { createSplash } = await load();
  const f = fixture(reduced);
  const splash = createSplash({ root: f.root, main: f.main, clock: f.clock, reducedMotion: f.reducedMotion, paint: f.paint });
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

test('UI-R25 start paints the first wait frame at once, then one per clock frame', async () => {
  const s = await started();
  assert.deepStrictEqual(s.paints, [[0, null]]);
  s.advance(FRAME_MS * 3);
  assert.deepStrictEqual(s.paints, [[0, null], [FRAME_MS, null], [FRAME_MS * 2, null], [FRAME_MS * 3, null]]);
});

test('UI-R25 the snapshot starts the morph where the wait phase stands and the frames stop at SPLASH_OUTRO_MS', async () => {
  const { SPLASH_OUTRO_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  assert.deepStrictEqual(s.paints[s.paints.length - 1], [500, 0], 'the morph starts at once from the wait frame at 500 ms');
  s.advance(SPLASH_OUTRO_MS + FRAME_MS);
  assert.deepStrictEqual(s.paints[s.paints.length - 1], [500, SPLASH_OUTRO_MS], 'the last frame is the end frame');
  const n = s.paints.length;
  s.advance(FRAME_MS * 5);
  assert.strictEqual(s.root.dataset.phase, 'settle', 'the overlay fade still runs');
  assert.strictEqual(s.paints.length, n, 'no frame after the end frame');
});

test('UI-R25 reduced motion paints no frame: the markup is the static logo', async () => {
  const s = await started(true);
  s.advance(500);
  s.splash.snapshot();
  assert.strictEqual(s.root.dataset.phase, 'done');
  assert.deepStrictEqual(s.paints, []);
});

test('UI-R25 done stops the frames', async () => {
  const s = await started();
  s.advance(FRAME_MS);
  s.splash.skip();
  const n = s.paints.length;
  s.advance(FRAME_MS * 10);
  assert.strictEqual(s.root.dataset.phase, 'done');
  assert.strictEqual(s.paints.length, n);
});

test('UI-R25 the outro (morph, wordmark, overlay fade) stays under SPLASH_OUTRO_MAX_MS and the CSS fade starts at its end', async () => {
  const m = await load();
  assert.ok(m.SPLASH_MORPH_MS < m.SPLASH_OUTRO_MS);
  assert.ok(m.SPLASH_OUTRO_MS + m.SPLASH_FADE_MS < m.SPLASH_OUTRO_MAX_MS, 'outro plus fade under the cap');
  const css = fs.readFileSync(path.join(__dirname, '../../internal/api/web/style.css'), 'utf8');
  const fade = /\.splash\[data-phase="settle"\] \{[^}]*animation: spFade ([.\d]+)s ease ([.\d]+)s forwards/.exec(css);
  assert.ok(fade, 'the settle rule fades the overlay');
  assert.strictEqual(Math.round(fade[1] * 1000), m.SPLASH_FADE_MS);
  assert.strictEqual(Math.round(fade[2] * 1000), m.SPLASH_OUTRO_MS);
});

// brand is the mark of docs/brand at the stage's place: P(u, v) = (152 + 2u, 86 + 2v).
function brand() {
  const svg = fs.readFileSync(path.join(__dirname, '../../docs/brand/logo/fanin-mark-light.svg'), 'utf8');
  const P = (u, v) => [152 + 2 * u, 86 + 2 * v];
  const d = /<path d="([^"]+)"/.exec(svg)[1];
  const wedges = d.split('Z').filter(Boolean).map((w) => 'M' + w.slice(1).split('L').map((pt) => P(...pt.split(' ').map(Number)).join(' ')).join('L') + 'Z');
  const [hole, dot] = [...svg.matchAll(/<circle cx="46" cy="32" r="([\d.]+)"/g)].map((x) => 2 * Number(x[1]));
  return { wedges, hole, dot };
}

test('UI-R25 the end frame is the brand mark, whatever the wait phase stood at', async () => {
  const { splashScene, SPLASH_OUTRO_MS, SPLASH_WORDMARK } = await load();
  const b = brand();
  for (const waitMs of [121, 700, 1500, 2450, 2999]) {
    const f = splashScene(waitMs, SPLASH_OUTRO_MS);
    assert.deepStrictEqual(f.bars.map((x) => x.d), b.wedges, `wedges after a wait of ${waitMs} ms`);
    assert.deepStrictEqual(f.bars.map((x) => x.opacity), [1, 1, 1]);
    assert.strictEqual(f.hole, b.hole);
    assert.strictEqual(f.dot, b.dot);
    assert.deepStrictEqual(f.word, { opacity: 1, y: SPLASH_WORDMARK.y });
    assert.strictEqual(f.stage, 1);
    assert.deepStrictEqual([f.labels, f.gate, f.glow, ...f.rings, ...f.workers.map((w) => w.r)].filter((x) => x !== 0), [], 'the pipeline is gone');
  }
});

test('UI-R25 the static markup is the brand mark, so reduced motion and the end frame are one picture', async () => {
  const b = brand();
  const html = fs.readFileSync(path.join(__dirname, '../../internal/api/web/index.html'), 'utf8');
  const { SPLASH_WORDMARK } = await load();
  assert.deepStrictEqual([1, 2, 3].map((k) => new RegExp(`class="w w${k}" d="([^"]+)"`).exec(html)[1]), b.wedges);
  assert.strictEqual(Number(/class="hole" cx="244" cy="150" r="([\d.]+)"/.exec(html)[1]), b.hole);
  assert.strictEqual(Number(/class="dot" cx="244" cy="150" r="([\d.]+)"/.exec(html)[1]), b.dot);
  assert.match(html, new RegExp(`class="wm" x="${SPLASH_WORDMARK.x}" y="${SPLASH_WORDMARK.y}"`));
});

test('UI-R25 the wait phase: hidden under SPLASH_SHOW_MS, then queue, slot bars and workers, no wedge, no hole, no wordmark', async () => {
  const { splashScene, SPLASH_SHOW_MS } = await load();
  assert.strictEqual(splashScene(SPLASH_SHOW_MS - 20, null).stage, 0, 'a fast snapshot shows nothing');
  const f = splashScene(1500, null);
  assert.strictEqual(f.stage, 1);
  assert.strictEqual(f.labels, 1);
  assert.strictEqual(f.hole, 0);
  assert.strictEqual(f.word.opacity, 0);
  assert.deepStrictEqual(f.bars.map((x) => x.d), ['M168 111.8L212 111.8L212 118.2L168 118.2Z', 'M168 146.8L212 146.8L212 153.2L168 153.2Z', 'M168 181.8L212 181.8L212 188.2L168 188.2Z']);
  assert.ok(f.workers.some((w) => w.r > 0), 'a worker is under way');
  assert.ok(f.dot > 0, 'main has grown with the merges');
});

test('UI-R25 the wait phase loops every SPLASH_LOOP_MS', async () => {
  const { splashScene, SPLASH_LOOP_MS } = await load();
  const round = (f) => JSON.stringify(f, (k, v) => (typeof v === 'number' ? Math.round(v * 100) / 100 : v));
  assert.strictEqual(round(splashScene(SPLASH_LOOP_MS + 900, null)), round(splashScene(900, null)));
  assert.ok(splashScene(SPLASH_LOOP_MS - 1, null).dot < 0.1, 'main empties before the loop starts again');
});

test('UI-R25 mid morph: the bars widen, the hole opens, in-flight workers fly to the apex', async () => {
  const { splashScene } = await load();
  const f = splashScene(700, 350);
  assert.ok(f.hole > 0 && f.hole < 23);
  assert.ok(f.labels < 1);
  assert.ok(f.bars[1].opacity > 0.65 && f.bars[1].opacity < 1);
  const w = splashScene(700, 0).workers.filter((x) => x.r > 0);
  assert.ok(w.length > 0, 'workers are in flight at the snapshot');
  assert.ok(splashScene(700, 600).workers.every((x) => x.r === 0), 'they have popped into the dot');
});
