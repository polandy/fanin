// The first-load splash P2 "Pipeline": a state machine over #splash[data-phase] that drives the drawing frame by frame
// (docs/dev/spec/web-splash.md). The geometry and easing are the reference mockup's, docs/dev/mockups/web-splash/p2-pipeline.html.
export const SPLASH_SHOW_MS = 120;
export const SPLASH_FLIGHT_FROM_MS = 400;
export const SPLASH_XFADE_MS = 200;
export const SPLASH_OUTRO_MAX_MS = 1200;
export const SPLASH_WAIT_MAX_MS = 3000;
export const SPLASH_LOOP_MS = 2600;
export const SPLASH_MORPH_MS = 450;
export const SPLASH_OUTRO_MS = 500;
export const SPLASH_HANDOFF_MS = 600;
export const SPLASH_FLIGHT_MS = 420;
export const SPLASH_BG_FADE_MS = 280;
export const SPLASH_POP_MS = 100;
export const SPLASH_POP_SCALE = 1.3;
export const SPLASH_EVENT = 'fanin:splash';
const PHASE = { wait: 'wait', settle: 'settle', handoff: 'handoff', fade: 'fade', done: 'done' };

// realClock is the page's clock; after and frame return a function that cancels the timer.
export const realClock = {
  now: () => performance.now(),
  after: (ms, fn) => { const id = setTimeout(fn, ms); return () => clearTimeout(id); },
  frame: (fn) => { const id = requestAnimationFrame(() => fn()); return () => cancelAnimationFrame(id); },
};

// createSplash drives root; main gets aria-busy when a hanging snapshot hands over to the plain loading state.
// paint(waitMs, outroMs[, handoffMs]) draws one frame: outroMs is null in wait, then the time since the snapshot up to
// SPLASH_OUTRO_MS; handoffMs is the time into the flight to the header logo, up to SPLASH_HANDOFF_MS.
export function createSplash({ root, main, clock, reducedMotion, paint = () => {} }) {
  let phase = '';
  let t0 = 0;
  let tSnap = 0;
  let tHand = 0;
  let waited = 0;
  let timers = [];
  let cancelFrame = () => {};
  const set = (p) => {
    phase = p;
    root.dataset.phase = p;
    root.dispatchEvent(new CustomEvent(SPLASH_EVENT, { bubbles: true, detail: { phase: p } }));
  };
  const done = () => {
    if (phase === PHASE.done) return;
    cancelFrame();
    timers.forEach((cancel) => cancel());
    timers = [];
    set(PHASE.done);
  };
  // fly starts the flight one frame after the end frame, so the end frame stands once.
  const fly = () => {
    tHand = clock.now();
    set(PHASE.handoff);
    frame();
  };
  const frame = () => {
    if (phase === PHASE.done) return;
    const now = clock.now();
    if (phase === PHASE.wait) paint(now - t0, null);
    else if (phase === PHASE.settle) {
      const outro = Math.min(now - tSnap, SPLASH_OUTRO_MS);
      paint(waited, outro);
      if (outro >= SPLASH_OUTRO_MS) { cancelFrame = clock.frame(fly); return; }
    } else {
      const h = Math.min(now - tHand, SPLASH_HANDOFF_MS);
      paint(waited, SPLASH_OUTRO_MS, h);
      if (h >= SPLASH_HANDOFF_MS) { cancelFrame = clock.frame(done); return; }
    }
    cancelFrame = clock.frame(frame);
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
      if (waited < SPLASH_SHOW_MS) { done(); return; }
      cancelFrame();
      if (reducedMotion.matches || waited < SPLASH_FLIGHT_FROM_MS) {
        set(PHASE.fade);
        timers.push(clock.after(SPLASH_XFADE_MS, done));
        return;
      }
      set(PHASE.settle);
      timers.push(clock.after(SPLASH_OUTRO_MAX_MS, done));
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
// settle timings (s after the snapshot): the stage comes to full, the cut-out opens, the wordmark fades in to the end frame
const STAGE_IN = 0.12;
const HOLE_IN = 0.3;
const WORD_FROM = 0.25;
const WORD_IN = (SPLASH_OUTRO_MS / 1000) - WORD_FROM;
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
  const word = sm((out - WORD_FROM) / WORD_IN);
  return {
    stage: out < 0 ? shown : lerp(shown, 1, sm(out / STAGE_IN)),
    labels: fade,
    rings: tracks.map((d) => Math.max(1 - sm((t - d.a) / 0.2), loopOut(t)) * fade),
    gate: 0.8 * fade,
    glow: 0.9 * glow * fade,
    bars: SY.map((y, k) => ({ d: pathOf(bar(y).map((p, i) => lp(p, wedgePoly(k)[i], u))), opacity: lerp(0.65, 1, u) })),
    hole: out < 0 ? 0 : HOLE * sm(out / HOLE_IN),
    workers,
    dot: out < 0 ? r0 : lerp(r0, DOT_R, back(popP(u, 0.3))),
    word: { opacity: out < 0 ? 0 : word, y: SPLASH_WORDMARK.y + (1 - word) * 5 },
  };
}

// The stage's viewBox in index.html and the wordmark's svg box in the stage.
const VIEW_X = 48;
const VIEW_Y = 40;
const VIEW_W = 544;
const MARK = 64 * S;
const WM_W = 189;
const WM_H = 64;

// endFrameBoxes are the viewport boxes of the mark square and the wordmark svg in the end frame, from the art's rect.
export function endFrameBoxes(art) {
  const u = art.width / VIEW_W;
  const at = (x, y, w, h) => ({ x: art.x + (x - VIEW_X) * u, y: art.y + (y - VIEW_Y) * u, w: w * u, h: h * u });
  return { mark: at(OX, OY, MARK, MARK), word: at(SPLASH_WORDMARK.x, SPLASH_WORDMARK.y, WM_W, WM_H) };
}

// The horizontal lockup at the header's 28 px mark: the wordmark 28.5 px right of the mark's left edge and 6.6 px
// below its top, 44.4 × 15 px (docs/brand, fanin-lockup-horizontal).
const HEADER_MARK_PX = 28;
const LOCKUP = { dx: 28.5, dy: 6.6, w: 44.4, h: 15 };

// headerBoxes are the landing boxes from the header logo's rects; without a wordmark (the phone) its flyer aims at the
// lockup place beside the mark and fades out on the way.
export function headerBoxes(mark, word) {
  const m = { x: mark.x, y: mark.y, w: mark.width, h: mark.height };
  const wordShown = Boolean(word && word.width > 0);
  const k = m.w / HEADER_MARK_PX;
  const w = wordShown ? { x: word.x, y: word.y, w: word.width, h: word.height }
    : { x: m.x + LOCKUP.dx * k, y: m.y + LOCKUP.dy * k, w: LOCKUP.w * k, h: LOCKUP.h * k };
  return { mark: m, word: w, wordShown };
}

// bezier is a CSS cubic-bezier timing function, solved by bisection.
const bezier = (x1, y1, x2, y2) => {
  const c = (a, b, s) => 3 * a * s * (1 - s) * (1 - s) + 3 * b * s * s * (1 - s) + s * s * s;
  return (x) => {
    if (x <= 0) return 0;
    if (x >= 1) return 1;
    let lo = 0;
    let hi = 1;
    for (let i = 0; i < 30; i++) { const mid = (lo + hi) / 2; if (c(x1, x2, mid) < x) lo = mid; else hi = mid; }
    return c(y1, y2, (lo + hi) / 2);
  };
};
const emph = bezier(0.2, 0, 0, 1);
// variant C "Merge": the wedges leave 40 ms apart on arcs, the wordmark follows, the merge dot lands last and pops
const WEDGE_DELAY = [0, 40, 80];
const WEDGE_ARC = [-14, 0, 14];
const WORD_DELAY = 60;
const DOT_DELAY = 120;
const WORD_FADE = 0.6;
const DOT_AT = { x: 46 / 64, y: 32 / 64 };
const flight = (t, delay) => emph((t - delay) / SPLASH_FLIGHT_MS);
// along is the box p of the way from a to b; its height keeps b's aspect, so it lands exactly on b.
const along = (a, b, p) => {
  if (p >= 1) return { ...b };
  const w = lerp(a.w, b.w, p);
  return { x: lerp(a.x, b.x, p), y: lerp(a.y, b.y, p), w, h: w * b.h / b.w };
};
const scaleNum = (x) => String(+x.toFixed(4));
const part = (box, base, opacity) => ({
  box, opacity, transform: `translate(${num(box.x - base.x)}px, ${num(box.y - base.y)}px) scale(${scaleNum(box.w / base.w)})`,
});

// handoffScene is the flight at t ms into the handoff from the end frame boxes (from) to the header boxes (to): per part
// its viewport box, its opacity and the CSS transform (origin 0 0) of a flyer laid out on its landing box; bg is the
// overlay ground. Pure, so start and landing are checked without a browser.
export function handoffScene(t, from, to) {
  const out = { bg: 1 - sm(t / SPLASH_BG_FADE_MS) };
  WEDGE_DELAY.forEach((d, k) => {
    const p = flight(t, d);
    const box = along(from.mark, to.mark, p);
    if (p < 1) box.y += WEDGE_ARC[k] * Math.sin(Math.PI * p);
    out['w' + (k + 1)] = part(box, to.mark, 1);
  });
  const pw = flight(t, WORD_DELAY);
  out.word = part(along(from.word, to.word, pw), to.word, to.wordShown ? 1 : 1 - sm(pw / WORD_FADE));
  let dot = along(from.mark, to.mark, flight(t, DOT_DELAY));
  const q = cl((t - (SPLASH_HANDOFF_MS - SPLASH_POP_MS)) / SPLASH_POP_MS, 0, 1);
  if (q > 0 && q < 1) {
    const k = 1 + (SPLASH_POP_SCALE - 1) * Math.sin(Math.PI * q);
    const cx = dot.x + dot.w * DOT_AT.x;
    const cy = dot.y + dot.h * DOT_AT.y;
    dot = { x: cx - dot.w * k * DOT_AT.x, y: cy - dot.h * k * DOT_AT.y, w: dot.w * k, h: dot.h * k };
  }
  out.dot = part(dot, to.mark, 1);
  return out;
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
// first frame, so without a frame the markup stays the static logo. With handoffMs it flies the end frame into the header
// logo brand: the first flight frame lays out one flyer per part (a clone of the header's own svg) on its landing box,
// then every frame writes only transform and opacity through the CSSOM; the landed frame shows whole clones instead.
export function createPainter(root, brand = null) {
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
  let flyers = null;
  const op = (e, v) => e.setAttribute('opacity', num(v));
  const launch = () => {
    const rect = (n) => n.getBoundingClientRect();
    const bm = brand.querySelector('.bm');
    const geo = { from: endFrameBoxes(rect(q('.art'))), to: headerBoxes(rect(bm), rect(brand.querySelector('.bw'))) };
    const box = q('.flyers');
    const fly = (src, key, keep) => {
      const e = src.cloneNode(true);
      e.classList.add('fly');
      [...e.querySelectorAll('path.w, circle.d, mask')].filter((n) => !keep(n)).forEach((n) => n.remove());
      const m = e.querySelector('mask');
      if (m) {
        m.id = 'fly-cut-' + key;
        e.querySelectorAll('[mask]').forEach((n) => n.setAttribute('mask', `url(#${m.id})`));
      }
      const b = key === 'word' ? geo.to.word : geo.to.mark;
      Object.assign(e.style, { left: b.x + 'px', top: b.y + 'px', width: b.w + 'px', height: b.h + 'px' });
      box.appendChild(e);
      return [e, key];
    };
    const parts = [1, 2, 3].map((k) => fly(bm, 'w' + k, (n) => n.tagName === 'mask' || n.classList.contains('w' + k)));
    parts.push(fly(bm, 'dot', (n) => n.tagName === 'circle'), fly(brand.querySelector('.bw'), 'word', () => true));
    const merged = [fly(bm, 'mark', () => true)[0]];
    if (geo.to.wordShown) merged.push(fly(brand.querySelector('.bw'), 'word', () => true)[0]);
    merged.forEach((e) => { e.classList.add('merged'); Object.assign(e.style, { opacity: '0', transform: 'translate(0px, 0px) scale(1)' }); });
    return { geo, parts, merged, bg: q('.bg') };
  };
  const land = (h) => {
    if (!brand) return;
    if (!flyers) flyers = launch();
    const f = handoffScene(h, flyers.geo.from, flyers.geo.to);
    flyers.bg.style.opacity = num(f.bg);
    // landed, the parts give way to whole clones on the page ground, so done swaps them for identical pixels
    const landed = h >= SPLASH_HANDOFF_MS;
    flyers.parts.forEach(([e, key]) => {
      e.style.transform = f[key].transform;
      e.style.opacity = num(landed ? 0 : f[key].opacity);
    });
    flyers.merged.forEach((e) => { e.style.opacity = landed ? '1' : '0'; });
  };
  return (waitMs, outroMs, handoffMs) => {
    if (handoffMs !== undefined) { land(handoffMs); return; }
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
