// The first-load splash P2 "Pipeline": a state machine over #splash[data-phase] that drives the drawing frame by frame
// (docs/dev/spec/web-splash.md). The geometry and easing are the reference mockup's, docs/dev/mockups/web-splash/p2-pipeline.html.
export const SPLASH_SHOW_MS = 120;
export const SPLASH_OUTRO_MAX_MS = 1200;
export const SPLASH_WAIT_MAX_MS = 3000;
export const SPLASH_LOOP_MS = 2600;
export const SPLASH_MORPH_MS = 700;
export const SPLASH_OUTRO_MS = 800;
export const SPLASH_FADE_MS = 220;
export const SPLASH_EVENT = 'fanin:splash';
const PHASE = { wait: 'wait', settle: 'settle', done: 'done' };

// realClock is the page's clock; after and frame return a function that cancels the timer.
export const realClock = {
  now: () => performance.now(),
  after: (ms, fn) => { const id = setTimeout(fn, ms); return () => clearTimeout(id); },
  frame: (fn) => { const id = requestAnimationFrame(() => fn()); return () => cancelAnimationFrame(id); },
};

// createSplash drives root; main gets aria-busy when a hanging snapshot hands over to the plain loading state.
// paint(waitMs, outroMs) draws one frame: outroMs is null in wait, then the time since the snapshot up to SPLASH_OUTRO_MS.
export function createSplash({ root, main, clock, reducedMotion, paint = () => {} }) {
  let phase = '';
  let t0 = 0;
  let tSnap = 0;
  let waited = 0;
  let timers = [];
  let cancelFrame = () => {};
  const set = (p) => {
    phase = p;
    root.dataset.phase = p;
    root.dispatchEvent(new CustomEvent(SPLASH_EVENT, { bubbles: true, detail: { phase: p } }));
  };
  const frame = () => {
    if (phase === PHASE.done) return;
    const now = clock.now();
    if (phase === PHASE.wait) paint(now - t0, null);
    else {
      const outro = Math.min(now - tSnap, SPLASH_OUTRO_MS);
      paint(waited, outro);
      if (outro >= SPLASH_OUTRO_MS) return;
    }
    cancelFrame = clock.frame(frame);
  };
  const done = () => {
    if (phase === PHASE.done) return;
    cancelFrame();
    timers.forEach((cancel) => cancel());
    timers = [];
    set(PHASE.done);
  };
  return {
    start() {
      t0 = clock.now();
      set(PHASE.wait);
      timers.push(clock.after(SPLASH_WAIT_MAX_MS, () => {
        if (phase !== PHASE.wait) return;
        main.setAttribute('aria-busy', 'true');
        done();
      }));
      if (!reducedMotion.matches) frame();
    },
    snapshot() {
      if (phase !== PHASE.wait) return;
      tSnap = clock.now();
      waited = tSnap - t0;
      if (waited < SPLASH_SHOW_MS || reducedMotion.matches) { done(); return; }
      set(PHASE.settle);
      root.addEventListener('animationend', (e) => { if (e.target === root) done(); });
      timers.push(clock.after(SPLASH_OUTRO_MAX_MS, done));
      cancelFrame();
      frame();
    },
    error: done,
    skip: done,
  };
}

// The stage is 640 × 360 user units; the mark sits at P(u, v) in its own 64 × 64 units, scaled by 2.
const S = 2;
const OX = 152;
const OY = 86;
const P = (u, v) => [OX + S * u, OY + S * v];
const APEX = P(46, 32);
const [AX, CY] = APEX;
const HOLE = 11.5 * S;
const DOT_R = 7.5 * S;
const WEDGE = [[P(8, 8), P(8, 21)], [P(8, 25.5), P(8, 38.5)], [P(8, 43), P(8, 56)]];
const QX = 80;
const BX = 212;
const BAR_X = 168;
const BAR_H = 3.2;
const WORKER_R = 5;
const QY = [CY - 70, CY - 35, CY, CY + 35, CY + 70];
const SY = [CY - 35, CY, CY + 35];
// a worker: queue ring, slot, start (s), hold at the gate (s)
const WORKERS = [[0, 0, 0.1, 0], [1, 1, 0.25, 0], [2, 2, 0.4, 0.55], [3, 0, 1.0, 0], [4, 1, 1.2, 0]];
const LABELS = [['QUEUE', QX, CY - 92], ['SLOTS', 190, CY - 70], ['GATE', AX + 18, CY - HOLE - 30], ['MAIN', AX, CY + HOLE + 32]];
/** The wordmark's place in the end frame. */
export const SPLASH_WORDMARK = { x: AX + 40, y: CY - 32 };

const cl = (x, a, b) => (x < a ? a : x > b ? b : x);
const sm = (x) => { x = cl(x, 0, 1); return x * x * (3 - 2 * x); };
const eio = (x) => { x = cl(x, 0, 1); return x < 0.5 ? 4 * x * x * x : 1 - Math.pow(-2 * x + 2, 3) / 2; };
const back = (x) => { x = cl(x, 0, 1); const c1 = 1.70158; const c3 = c1 + 1; return 1 + c3 * Math.pow(x - 1, 3) + c1 * Math.pow(x - 1, 2); };
const lerp = (a, b, s) => (s >= 1 ? b : a + (b - a) * s);
const lp = (a, b, s) => [lerp(a[0], b[0], s), lerp(a[1], b[1], s)];
const popP = (u, a) => cl((u - a) / (1 - a), 0, 1);

// wedgePoly is wedge k as 4 points (top edge left to right, bottom edge right to left), the bar's point count.
const wedgePoly = (k) => [WEDGE[k][0], APEX, APEX, WEDGE[k][1]];
const bar = (y) => [[BAR_X, y - BAR_H], [BX, y - BAR_H], [BX, y + BAR_H], [BAR_X, y + BAR_H]];
const num = (x) => String(+x.toFixed(2));

// pathOf writes a polygon as SVG path data; a repeated point is dropped, so the end frame is the brand's path.
export function pathOf(poly) {
  const pts = poly.filter((p, i) => i === 0 || p[0] !== poly[i - 1][0] || p[1] !== poly[i - 1][1]);
  return 'M' + pts.map((p) => num(p[0]) + ' ' + num(p[1])).join('L') + 'Z';
}

const tracks = WORKERS.map(([qi, si, a, hold]) => {
  const sy = SY[si];
  const b = a + 0.45;
  const cc = b + 0.35;
  const wp = [[a, QX, QY[qi]], [b, BAR_X, sy], [cc, BX, sy]];
  let rel = cc + 0.1;
  if (hold) {
    const dx = BX - AX;
    const dy = sy - CY;
    const n = Math.hypot(dx, dy);
    const ex = AX + dx / n * (HOLE + 6);
    const ey = CY + dy / n * (HOLE + 6);
    wp.push([cc + 0.15, ex, ey], [cc + 0.15 + hold, ex, ey]);
    rel = cc + 0.15 + hold;
  }
  wp.push([wp[wp.length - 1][0] + 0.3, AX, CY]);
  return { qi, a, cc, hold, rel, wp, ta: wp[wp.length - 1][0] };
});

const posAt = (wp, t) => {
  for (let i = 0; i < wp.length - 1; i++) {
    if (t <= wp[i + 1][0]) {
      const s = cl((t - wp[i][0]) / (wp[i + 1][0] - wp[i][0]), 0, 1);
      return [lerp(wp[i][1], wp[i + 1][1], s), lerp(wp[i][2], wp[i + 1][2], s)];
    }
  }
  const e = wp[wp.length - 1];
  return [e[1], e[2]];
};

const LOOP = SPLASH_LOOP_MS / 1000;
const RESET = 0.25;
// loopOut fades the queue back in and the main dot out over the last RESET seconds of a loop.
const loopOut = (t) => sm((t - (LOOP - RESET)) / RESET);
const mainR = (t) => tracks.reduce((r, d) => r + 1.8 * sm((t - (d.ta - 0.15)) / 0.15), 0) * (1 - loopOut(t));

// splashScene is the frame at waitMs into the wait phase and outroMs after the snapshot (null while waiting);
// pure, so the end frame can be checked against the brand mark without a browser.
export function splashScene(waitMs, outroMs) {
  const tw = waitMs / 1000;
  const t = tw % LOOP;
  const out = outroMs === null ? -1 : outroMs / 1000;
  const u = out < 0 ? 0 : eio(out / (SPLASH_MORPH_MS / 1000));
  const fade = 1 - sm(u * 2.5);
  const shown = sm((tw - SPLASH_SHOW_MS / 1000) / 0.2);
  let glow = 0;
  const workers = tracks.map((d) => {
    if (d.hold) glow = sm((t - (d.cc + 0.1)) / 0.15) * (1 - sm((t - d.rel) / 0.15));
    if (t < d.a) return { x: 0, y: 0, r: 0, amber: false };
    const [x, y] = lp(posAt(d.wp, t), APEX, u);
    const r = WORKER_R * (1 - sm((t - (d.ta - 0.1)) / 0.1)) * (1 - sm((u - 0.3) / 0.3));
    return { x, y, r, amber: t >= d.rel || u > 0.3 };
  });
  const r0 = mainR(t);
  const word = sm((out - 0.4) / 0.4);
  return {
    stage: out < 0 ? shown : lerp(shown, 1, sm(out / 0.2)),
    labels: fade,
    rings: tracks.map((d) => Math.max(1 - sm((t - d.a) / 0.2), loopOut(t)) * fade),
    gate: 0.8 * fade,
    glow: 0.9 * glow * fade,
    bars: SY.map((y, k) => ({ d: pathOf(bar(y).map((p, i) => lp(p, wedgePoly(k)[i], u))), opacity: lerp(0.65, 1, u) })),
    hole: out < 0 ? 0 : HOLE * sm(out / 0.5),
    workers,
    dot: out < 0 ? r0 : lerp(r0, DOT_R, back(popP(u, 0.3))),
    word: { opacity: out < 0 ? 0 : word, y: SPLASH_WORDMARK.y + (1 - word) * 5 },
  };
}

const NS = 'http://www.w3.org/2000/svg';
const svgEl = (parent, name, attrs, text) => {
  const e = document.createElementNS(NS, name);
  Object.entries(attrs).forEach(([k, v]) => e.setAttribute(k, v));
  if (text) e.textContent = text;
  parent.appendChild(e);
  return e;
};

// createPainter draws splashScene frames into the stage of root (index.html); the wait-only shapes are built on the
// first frame, so without a frame the markup stays the static logo.
export function createPainter(root) {
  const q = (sel) => root.querySelector(sel);
  const stage = q('.stage');
  const pipe = q('.pipe');
  const over = q('.workers');
  const hole = q('.hole');
  const dot = q('.dot');
  const wm = q('.wm');
  const bars = [...root.querySelectorAll('.w')];
  let labels = [];
  let rings = [];
  let gate = null;
  let glow = null;
  let workers = [];
  const op = (e, v) => e.setAttribute('opacity', num(v));
  return (waitMs, outroMs) => {
    if (!gate) {
      labels = LABELS.map(([s, x, y]) => svgEl(pipe, 'text', { class: 'lab', x, y, 'text-anchor': 'middle' }, s));
      rings = QY.map((y) => svgEl(pipe, 'circle', { class: 'ring', cx: QX, cy: y, r: 6 }));
      gate = svgEl(pipe, 'circle', { class: 'gate', cx: AX, cy: CY, r: HOLE });
      glow = svgEl(pipe, 'circle', { class: 'glow', cx: AX, cy: CY, r: HOLE });
      workers = tracks.map(() => svgEl(over, 'circle', { r: 0 }));
      root.dataset.run = '';
    }
    const f = splashScene(waitMs, outroMs);
    op(stage, f.stage);
    labels.forEach((e) => op(e, f.labels));
    rings.forEach((e, i) => op(e, f.rings[i]));
    op(gate, f.gate);
    op(glow, f.glow);
    bars.forEach((e, i) => { e.setAttribute('d', f.bars[i].d); op(e, f.bars[i].opacity); });
    hole.setAttribute('r', num(f.hole));
    workers.forEach((e, i) => {
      const w = f.workers[i];
      e.setAttribute('class', w.amber ? 'worker amber' : 'worker');
      e.setAttribute('cx', num(w.x));
      e.setAttribute('cy', num(w.y));
      e.setAttribute('r', num(Math.max(w.r, 0)));
    });
    dot.setAttribute('r', num(f.dot));
    op(wm, f.word.opacity);
    wm.setAttribute('y', num(f.word.y));
  };
}
