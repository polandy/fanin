'use strict';
// SCENARIOS UI-R25 UI-R50: the splash controller is a state machine; every transition is checked with a manual clock.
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
  const attrs = {};
  const phases = [];
  const paints = [];
  const root = {
    dataset: {},
    dispatchEvent(e) { phases.push(e.detail.phase); return true; },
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
    frame(fn) {
      if (stalled) return () => {};
      const cancel = clock.after(FRAME_MS, fn);
      timers[timers.length - 1].frame = true;
      return cancel;
    },
  };
  let stalled = false;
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
  const paint = (...args) => paints.push(args);
  const stallFrames = () => { stalled = true; timers.filter((t) => t.frame).forEach((t) => { t.live = false; }); };
  return { root, main, attrs, phases, paints, paint, clock, advance, stallFrames, reducedMotion: { matches: reduced } };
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
  slow.advance(500);
  slow.splash.snapshot();
  assert.strictEqual(slow.root.dataset.phase, 'settle');
  assert.deepStrictEqual(slow.phases, ['wait', 'settle']);
});

test('UI-R25 UI-R50 reduced motion skips settle and the flight: the overlay only cross-fades', async () => {
  const { SPLASH_XFADE_MS } = await load();
  const s = await started(true);
  s.advance(500);
  s.splash.snapshot();
  assert.strictEqual(s.root.dataset.phase, 'fade');
  s.advance(SPLASH_XFADE_MS - 1);
  assert.strictEqual(s.root.dataset.phase, 'fade');
  s.advance(1);
  assert.deepStrictEqual(s.phases, ['wait', 'fade', 'done']);
});

test('UI-R25 settle and handoff end after SPLASH_OUTRO_MAX_MS even without frames', async () => {
  const { SPLASH_OUTRO_MAX_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  s.stallFrames();
  s.advance(SPLASH_OUTRO_MAX_MS - 1);
  assert.notStrictEqual(s.root.dataset.phase, 'done');
  s.advance(1);
  assert.strictEqual(s.root.dataset.phase, 'done');
});

test('UI-R25 UI-R50 the cap ends a handoff whose frames stall', async () => {
  const { SPLASH_OUTRO_MAX_MS, SPLASH_OUTRO_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  s.advance(SPLASH_OUTRO_MS + FRAME_MS * 2);
  assert.strictEqual(s.root.dataset.phase, 'handoff');
  s.stallFrames();
  s.advance(SPLASH_OUTRO_MAX_MS - SPLASH_OUTRO_MS - FRAME_MS * 2 - 1);
  assert.strictEqual(s.root.dataset.phase, 'handoff');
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

// stepTo advances frame by frame until the last paint satisfies ok, at most limit frames.
function stepTo(s, ok, limit = 80) {
  for (let i = 0; i < limit && !ok(s.paints[s.paints.length - 1]); i++) s.advance(FRAME_MS);
  return ok(s.paints[s.paints.length - 1]);
}

test('UI-R25 UI-R50 the snapshot starts the morph where the wait phase stands; the end frame stands one frame, then the flight', async () => {
  const { SPLASH_OUTRO_MS, SPLASH_HANDOFF_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  assert.deepStrictEqual(s.paints[s.paints.length - 1], [500, 0], 'the morph starts at once from the wait frame at 500 ms');
  assert.ok(stepTo(s, (p) => p[1] === SPLASH_OUTRO_MS), 'the end frame is painted');
  assert.deepStrictEqual(s.paints[s.paints.length - 1], [500, SPLASH_OUTRO_MS]);
  assert.strictEqual(s.root.dataset.phase, 'settle', 'the end frame stands');
  s.advance(FRAME_MS);
  assert.deepStrictEqual(s.paints[s.paints.length - 1], [500, SPLASH_OUTRO_MS, 0], 'the next frame starts the flight from the end frame');
  assert.deepStrictEqual(s.phases, ['wait', 'settle', 'handoff']);
  assert.ok(stepTo(s, (p) => p[2] === SPLASH_HANDOFF_MS), 'the flight lands');
  assert.strictEqual(s.root.dataset.phase, 'handoff', 'the landed frame stands for one frame');
  const n = s.paints.length;
  s.advance(FRAME_MS);
  assert.strictEqual(s.root.dataset.phase, 'done');
  assert.strictEqual(s.paints.length, n, 'no frame after the landing');
  const flight = s.paints.filter((p) => p.length === 3).map((p) => p[2]);
  assert.ok(flight.every((h, i) => i === 0 || h > flight[i - 1]), 'the flight time only grows');
});

test('UI-R25 UI-R50 reduced motion paints no frame: the markup is the static logo', async () => {
  const s = await started(true);
  s.advance(500);
  s.splash.snapshot();
  s.advance(1000);
  assert.deepStrictEqual(s.phases, ['wait', 'fade', 'done']);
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

test('UI-R25 UI-R50 settle plus handoff stay under SPLASH_OUTRO_MAX_MS; the cross-fade is the --dur-2 token', async () => {
  const m = await load();
  assert.strictEqual(m.SPLASH_OUTRO_MS, 500);
  assert.strictEqual(m.SPLASH_MORPH_MS, 450);
  assert.strictEqual(m.SPLASH_HANDOFF_MS, 600);
  assert.ok(m.SPLASH_OUTRO_MS + 2 * FRAME_MS + m.SPLASH_HANDOFF_MS + 2 * FRAME_MS < m.SPLASH_OUTRO_MAX_MS, 'settle, the standing end frame, the flight and the landed frame under the cap');
  const css = fs.readFileSync(path.join(__dirname, '../../internal/api/web/style.css'), 'utf8');
  assert.strictEqual(Number(/--dur-2: (\d+)ms/.exec(css)[1]), m.SPLASH_XFADE_MS);
  assert.match(css, /\.splash\[data-phase="fade"\] \{[^}]*animation: spFade var\(--dur-2\) ease forwards/);
  assert.doesNotMatch(css, /\.splash\[data-phase="settle"\] \{[^}]*spFade/, 'settle no longer fades the overlay: the handoff does');
});

test('UI-R50 the fast paths: under 120 ms no splash, 120 to 400 ms a cross-fade, from 400 ms settle and handoff', async () => {
  const { SPLASH_SHOW_MS, SPLASH_FLIGHT_FROM_MS, SPLASH_XFADE_MS } = await load();
  assert.strictEqual(SPLASH_FLIGHT_FROM_MS, 400);
  const at = async (ms) => { const s = await started(); s.advance(ms); s.splash.snapshot(); return s; };
  assert.strictEqual((await at(SPLASH_SHOW_MS - 1)).root.dataset.phase, 'done');
  assert.strictEqual((await at(SPLASH_SHOW_MS + 1)).root.dataset.phase, 'fade');
  const short = await at(SPLASH_FLIGHT_FROM_MS - 1);
  assert.strictEqual(short.root.dataset.phase, 'fade');
  const n = short.paints.length;
  short.advance(SPLASH_XFADE_MS);
  assert.deepStrictEqual(short.phases, ['wait', 'fade', 'done'], 'no morph, no flight');
  assert.strictEqual(short.paints.length, n, 'the cross-fade paints no frame');
  assert.strictEqual((await at(SPLASH_FLIGHT_FROM_MS + 1)).root.dataset.phase, 'settle');
});

test('UI-R50 a skip during the handoff ends it in the same tick', async () => {
  const { SPLASH_OUTRO_MS } = await load();
  const s = await started();
  s.advance(500);
  s.splash.snapshot();
  s.advance(SPLASH_OUTRO_MS + FRAME_MS * 3);
  assert.strictEqual(s.root.dataset.phase, 'handoff');
  s.splash.skip();
  assert.deepStrictEqual(s.phases, ['wait', 'settle', 'handoff', 'done']);
  const n = s.paints.length;
  s.advance(2000);
  assert.strictEqual(s.paints.length, n);
});

test('UI-R50 a skip or an error in the cross-fade ends it at once', async () => {
  for (const end of ['skip', 'error']) {
    const s = await started();
    s.advance(200);
    s.splash.snapshot();
    s.splash[end]();
    assert.deepStrictEqual(s.phases, ['wait', 'fade', 'done']);
  }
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
  const f = splashScene(700, 200);
  assert.ok(f.hole > 0 && f.hole < 23);
  assert.ok(f.labels < 1);
  assert.ok(f.bars[1].opacity > 0.65 && f.bars[1].opacity < 1);
  const w = splashScene(700, 0).workers.filter((x) => x.r > 0);
  assert.ok(w.length > 0, 'workers are in flight at the snapshot');
  assert.ok(splashScene(700, 450).workers.every((x) => x.r === 0), 'they have popped into the dot');
});

// The two header geometries of UI-R50: the desktop lockup (mark and wordmark) and the phone (mark only), each with the
// splash art centred in the viewport as style.css lays it out.
const GEOMETRY = {
  desktop: { art: { x: 440, y: 336.765, width: 560, height: 226.471 }, mark: { x: 16, y: 9.6, width: 28, height: 28 }, word: { x: 44.5, y: 16.3, width: 44.4, height: 15 } },
  phone: { art: { x: 15.6, y: 343.1, width: 358.8, height: 145.1 }, mark: { x: 16, y: 9.6, width: 28, height: 28 }, word: null },
};
const PARTS = ['w1', 'w2', 'w3', 'dot', 'word'];

async function geometry(name) {
  const { endFrameBoxes, headerBoxes } = await load();
  const g = GEOMETRY[name];
  return { from: endFrameBoxes(g.art), to: headerBoxes(g.mark, g.word) };
}

test('UI-R50 the end frame boxes: the mark is the stage square P(0, 0) to P(64, 64), the wordmark its svg', async () => {
  const { endFrameBoxes } = await load();
  const u = 560 / 544;
  const b = endFrameBoxes(GEOMETRY.desktop.art);
  assert.deepStrictEqual(b.mark, { x: 440 + (152 - 48) * u, y: 336.765 + (86 - 40) * u, w: 128 * u, h: 128 * u });
  assert.deepStrictEqual(b.word, { x: 440 + (284 - 48) * u, y: 336.765 + (118 - 40) * u, w: 189 * u, h: 64 * u });
});

test('UI-R50 the phone header has no wordmark: its flyer aims at the lockup place beside the mark and fades', async () => {
  const { headerBoxes } = await load();
  const to = headerBoxes(GEOMETRY.phone.mark, null);
  assert.strictEqual(to.wordShown, false);
  assert.deepStrictEqual(to.word, { x: 16 + 28.5, y: 9.6 + 6.6, w: 44.4, h: 15 });
  assert.strictEqual(headerBoxes(GEOMETRY.desktop.mark, { x: 1, y: 2, width: 0, height: 0 }).wordShown, false, 'a hidden wordmark has no box');
  assert.strictEqual(headerBoxes(GEOMETRY.desktop.mark, GEOMETRY.desktop.word).wordShown, true);
});

for (const name of Object.keys(GEOMETRY)) {
  test(`UI-R50 handoffScene starts on the end frame and lands on the header logo (${name})`, async () => {
    const { handoffScene, SPLASH_HANDOFF_MS } = await load();
    const { from, to } = await geometry(name);
    const start = handoffScene(0, from, to);
    const end = handoffScene(SPLASH_HANDOFF_MS, from, to);
    for (const k of PARTS) {
      const src = k === 'word' ? from.word : from.mark;
      const dst = k === 'word' ? to.word : to.mark;
      assert.deepStrictEqual([start[k].box.x, start[k].box.y, start[k].box.w], [src.x, src.y, src.w], `${k} starts on the end frame`);
      assert.deepStrictEqual(end[k].box, dst, `${k} lands on the header box`);
      assert.strictEqual(end[k].transform, 'translate(0px, 0px) scale(1)', `${k} lands untransformed`);
      assert.strictEqual(start[k].opacity, 1);
    }
    assert.strictEqual(end.word.opacity, to.wordShown ? 1 : 0, 'the wordmark lands visible only where the header shows it');
    assert.strictEqual(start.bg, 1);
    assert.strictEqual(end.bg, 0);
  });

  test(`UI-R50 handoffScene moves every part one way only, the merge dot last with its pop (${name})`, async () => {
    const m = await load();
    const { from, to } = await geometry(name);
    const frames = [];
    for (let t = 0; t <= m.SPLASH_HANDOFF_MS; t += 4) frames.push([t, m.handoffScene(t, from, to)]);
    const oneWay = (vals, label) => {
      const d = vals.slice(1).map((v, i) => v - vals[i]);
      assert.ok(d.every((x) => x <= 1e-9) || d.every((x) => x >= -1e-9), label + ' moves one way');
    };
    for (const k of ['w1', 'w2', 'w3', 'word']) {
      oneWay(frames.map(([, f]) => f[k].box.x), k + ' x');
      oneWay(frames.map(([, f]) => f[k].box.w), k + ' size');
    }
    oneWay(frames.map(([, f]) => f.bg), 'the overlay ground');
    oneWay(frames.map(([, f]) => f.word.opacity), 'the wordmark opacity');
    const pop = m.SPLASH_HANDOFF_MS - m.SPLASH_POP_MS;
    oneWay(frames.filter(([t]) => t <= pop).map(([, f]) => f.dot.box.w), 'the dot before its pop');
    assert.ok(frames.filter(([t]) => t > pop && t < m.SPLASH_HANDOFF_MS).some(([, f]) => f.dot.box.w > to.mark.w * 1.25), 'the dot pops towards 1.3');
    assert.ok(frames.every(([, f]) => f.dot.box.w <= Math.max(from.mark.w, to.mark.w * m.SPLASH_POP_SCALE) + 1e-9));
    assert.ok(frames.every(([, f]) => f.bg >= 0 && f.bg <= 1));
    assert.ok(frames.filter(([t]) => t >= m.SPLASH_BG_FADE_MS).every(([, f]) => f.bg === 0), 'the ground is gone after its fade');
    const landed = (k) => frames.find(([, f]) => f[k].box.x === (k === 'word' ? to.word : to.mark).x && f[k].box.w === (k === 'word' ? to.word : to.mark).w)[0];
    assert.ok(landed('w1') < landed('w2') && landed('w2') < landed('w3'), 'the wedges land 40 ms apart');
    assert.ok(landed('w3') < landed('dot'), 'the merge dot lands last');
  });
}

test('UI-R50 the static header logo is the brand mark: three masked wedges, the cut-out, the amber dot, a unique mask id', async () => {
  const html = fs.readFileSync(path.join(__dirname, '../../internal/api/web/index.html'), 'utf8');
  const h1 = /<h1 class="brand">([\s\S]*?)<\/h1>/.exec(html)[1];
  const svg = fs.readFileSync(path.join(__dirname, '../../docs/brand/logo/fanin-mark-light.svg'), 'utf8');
  const wedges = /<path d="([^"]+)"/.exec(svg)[1].split('Z').filter(Boolean).map((w) => w + 'Z');
  assert.deepStrictEqual([...h1.matchAll(/class="w w\d" mask="url\(#([^)]+)\)" d="([^"]+)"/g)].map((x) => x[2]), wedges);
  assert.match(h1, /<circle cx="46" cy="32" r="11.5" fill="#000"\/>/);
  assert.match(h1, /<circle class="d" cx="46" cy="32" r="7.5"\/>/);
  assert.match(h1, /<svg class="bw" viewBox="80 10 142 48"/);
  assert.match(h1, /<span class="sr-only">fanin<\/span>/);
  assert.doesNotMatch(h1, /<a /, 'not a link');
  const ids = [...html.matchAll(/ id="([^"]+)"/g)].map((x) => x[1]);
  assert.deepStrictEqual(ids.filter((id, i) => ids.indexOf(id) !== i), [], 'ids are unique on the page');
});
