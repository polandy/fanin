'use strict';
// SCENARIOS UI-R25 UI-R50: the first-load splash in a real browser against a stub daemon whose snapshot the test holds back.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1280, height: 700 };
const OUT = path.join(__dirname, '../../render');
const FUSE_MS = 4000;
const SHOW_MS = 120;
const OUTRO_MS = 500;
const OUTRO_MAX_MS = 1200;
const HANDOFF_MS = 600;
const FLIGHT_FROM_MS = 400;
const XFADE_MS = 200;
const STEP_MS = 4;
const PAINT_MS = 50;
const DRAIN_STEPS = 40;
const SHOTS_MS = [0, 150, 300, 450, 600];
const VIEWS = { desktop: { width: 1440, height: 900 }, ipad: { width: 1194, height: 834 }, phone: PHONE };
const WAIT_MS = 1500;
const FRAME_MS = 16;
const COLORS = {
  light: { mark: 'rgb(18, 20, 26)', amber: 'rgb(232, 147, 12)' },
  dark: { mark: 'rgb(236, 238, 242)', amber: 'rgb(255, 176, 32)' },
};
const IDENTITY = ['none', 'matrix(1, 0, 0, 1, 0, 0)'];
const CLOCK_AT = new Date(H.at());

// cspOf is the daemon's real content security policy (internal/api/api.go), so a splash that needs inline script or style fails here.
const cspOf = () => /const contentSecurityPolicy = ((?:"[^"]*"\s*\+?\s*)+)/.exec(
  fs.readFileSync(path.join(__dirname, '../../internal/api/api.go'), 'utf8'))[1].match(/"([^"]*)"/g).map((s) => s.slice(1, -1)).join('');

// probes record the splash events, the layout shifts and the policy violations from before the first script runs.
const probes = () => {
  window.__splash = { phases: [], waiters: {}, at: {} };
  // __tag notes the page-clock start of each new CSS animation; __css moves them all to the page clock (the CSS timeline is held).
  window.__tag = () => document.getAnimations().forEach((a) => { if (a.__t0 === undefined) a.__t0 = performance.now() - (a.currentTime || 0); });
  window.__css = () => {
    window.__tag();
    return document.getAnimations().map((a) => { a.currentTime = performance.now() - a.__t0; const c = a.effect.getComputedTiming(); return a.playState === 'running' && c.progress !== null && Number.isFinite(c.endTime); }).some(Boolean);
  };
  document.addEventListener('fanin:splash', (e) => {
    window.__tag();
    window.__splash.phases.push(e.detail.phase);
    window.__splash.at[e.detail.phase] = performance.now();
    (window.__splash.waiters[e.detail.phase] || []).forEach((r) => r());
  });
  window.__reached = (p) => (window.__splash.phases.includes(p) ? Promise.resolve() : new Promise((r) => { (window.__splash.waiters[p] = window.__splash.waiters[p] || []).push(r); }));
  window.__cls = 0;
  const shifted = (es) => { for (const e of es) if (!e.hadRecentInput) { window.__cls += e.value; (window.__shifts = window.__shifts || []).push(e.sources.map((s) => (s.node && (s.node.id || s.node.nodeName)) + JSON.stringify(s.previousRect) + JSON.stringify(s.currentRect))); } };
  const lso = new PerformanceObserver((l) => shifted(l.getEntries()));
  lso.observe({ type: 'layout-shift', buffered: true });
  window.__lsFlush = () => shifted(lso.takeRecords());
  window.__csp = [];
  document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(e.violatedDirective + ' ' + e.blockedURI));
};

// open loads the page with the snapshot held until release() (or answered with status), the real CSP, and clock and CSS timeline held.
async function open(browser, daemon, { hash = '', scheme = 'light', reduced = false, viewport = DESKTOP, status = 200, blockJS = false, hold = true } = {}) {
  const context = await browser.newContext({ viewport, colorScheme: scheme, reducedMotion: reduced ? 'reduce' : 'no-preference' });
  const page = await context.newPage();
  const requests = [];
  const errors = [];
  page.on('request', (r) => { if (!r.url().startsWith('data:')) requests.push(r.url()); });
  page.on('pageerror', (e) => errors.push(e.message));
  let release = () => {};
  const gate = hold ? new Promise((r) => { release = r; }) : Promise.resolve();
  await context.route(daemon.base + '/', async (route) => {
    const resp = await route.fetch();
    await route.fulfill({ response: resp, headers: { ...resp.headers(), 'content-security-policy': cspOf() } });
  });
  await context.route('**/api/v1/snapshot', async (route) => {
    await gate;
    if (status !== 200) return route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(H.apiError('internal', 'bad gateway')) });
    return route.continue();
  });
  if (blockJS) await context.route('**/app.js', (route) => route.abort());
  await page.addInitScript(probes);
  const cdp = await context.newCDPSession(page);
  await cdp.send('Animation.enable');
  await cdp.send('Animation.setPlaybackRate', { playbackRate: 0 });
  await page.clock.pauseAt(CLOCK_AT);
  await page.goto(daemon.base + '/' + hash);
  return { page, context, release, requests, errors };
}

const phaseOf = (page) => page.locator('#splash').getAttribute('data-phase');
const style = (page, sel, prop) => page.locator(sel).first().evaluate((n, p) => getComputedStyle(n)[p], prop);

// pixelAt reads one pixel of a png in a blank page of the same context (the app page's CSP is not in the way).
async function pixelAt(context, png, x, y) {
  const page = await context.newPage();
  try {
    return await page.evaluate(async ([b64, px, py]) => {
      const img = new Image();
      img.src = 'data:image/png;base64,' + b64;
      await img.decode();
      const c = document.createElement('canvas');
      c.width = img.width; c.height = img.height;
      const g = c.getContext('2d');
      g.drawImage(img, 0, 0);
      const d = g.getImageData(px, py, 1, 1).data;
      return `rgb(${d[0]}, ${d[1]}, ${d[2]})`;
    }, [png.toString('base64'), Math.round(x), Math.round(y)]);
  } finally { await page.close(); }
}

const centerOf = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2, w: r.width, h: r.height }; });

// paused waits for wait at the clock's start: open holds the clock, so only runFor moves the controller and its frames.
async function paused(o) {
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  assert.strictEqual(await o.page.evaluate(() => performance.now() - window.__splash.at.wait), 0, 'no time passed since wait');
}

// runFor moves the page clock and the CSS animations with it in PAINT_MS steps, rendering a frame while one is in motion,
// so a layout shift an animation causes is painted and counted.
async function runFor(page, ms) {
  await page.evaluate(() => window.__tag());
  for (let left = ms; left > 0; left -= PAINT_MS) {
    await page.clock.runFor(Math.min(PAINT_MS, left));
    if (await page.evaluate(() => window.__css())) await page.screenshot();
  }
}

// drain runs the clock until no finite CSS animation is in motion.
async function drain(page) {
  for (let i = 0; i < DRAIN_STEPS && await page.evaluate(() => window.__css()); i++) await runFor(page, PAINT_MS);
  assert.strictEqual(await page.evaluate(() => window.__css()), false, 'every finite CSS animation has ended');
}

// cls renders a frame and returns the layout shifts recorded up to it.
async function cls(page) {
  await page.screenshot();
  return page.evaluate(() => { window.__lsFlush(); return { cls: window.__cls, shifts: window.__shifts || [] }; });
}

// stepUntil moves the fake clock STEP_MS at a time until cond holds in the page (at most limit steps); the frames fall on
// the clock's frame grid, so a state that stands for one frame is caught without a wall-clock wait.
async function stepUntil(page, cond, arg, limit = 40) {
  for (let i = 0; i < limit; i++) {
    if (await page.evaluate(cond, arg)) return true;
    await runFor(page, STEP_MS);
  }
  return page.evaluate(cond, arg);
}

// endFrame holds back the snapshot past FLIGHT_FROM_MS, delivers it, runs the morph to its end frame on the fake clock
// (it stands one frame before the flight), finishes the caption fade and returns the screenshot of that end frame.
async function endFrame(o, name) {
  await paused(o);
  await runFor(o.page, FLIGHT_FROM_MS + 100);
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.strictEqual(await phaseOf(o.page), 'settle');
  await runFor(o.page, OUTRO_MS - FRAME_MS);
  const end = () => { const q = (sel, a) => document.querySelector('#splash ' + sel).getAttribute(a); return document.getElementById('splash').dataset.phase === 'settle' && q('.wm', 'opacity') === '1' && q('.wm', 'y') === '118' && q('.hole', 'r') === '23'; };
  assert.ok(await stepUntil(o.page, end), 'the end frame stands before the flight');
  await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.closest('#splash') && a.effect.target.id !== 'splash').forEach((a) => a.finish()));
  fs.mkdirSync(OUT, { recursive: true });
  return o.page.screenshot({ path: path.join(OUT, name) });
}

// diffPixels counts the pixels that differ between two pngs of the same size, in a blank page of the context.
async function diffPixels(context, a, b) {
  const page = await context.newPage();
  try {
    return await page.evaluate(async ([x, y]) => {
      const data = async (b64) => {
        const img = new Image();
        img.src = 'data:image/png;base64,' + b64;
        await img.decode();
        const c = document.createElement('canvas');
        c.width = img.width; c.height = img.height;
        const g = c.getContext('2d');
        g.drawImage(img, 0, 0);
        return g.getImageData(0, 0, c.width, c.height).data;
      };
      const [da, db] = [await data(x), await data(y)];
      if (da.length !== db.length) return -1;
      let n = 0;
      for (let i = 0; i < da.length; i += 4) if (da[i] !== db[i] || da[i + 1] !== db[i + 1] || da[i + 2] !== db[i + 2]) n++;
      return n;
    }, [a.toString('base64'), b.toString('base64')]);
  } finally { await page.close(); }
}

// lockup is the box around the wedges, the dot and the wordmark.
const lockup = (page) => page.evaluate(() => {
  const rs = [...document.querySelectorAll('#splash .w, #splash .dot, #splash .wm')].map((n) => n.getBoundingClientRect());
  const x = Math.floor(Math.min(...rs.map((r) => r.left))) - 2;
  const y = Math.floor(Math.min(...rs.map((r) => r.top))) - 2;
  return { x, y, width: Math.ceil(Math.max(...rs.map((r) => r.right))) + 2 - x, height: Math.ceil(Math.max(...rs.map((r) => r.bottom))) + 2 - y };
});

// markAttrs are the attributes that make the mark and the wordmark.
const markAttrs = (page) => page.evaluate(() => {
  const q = (s) => document.querySelector('#splash ' + s);
  return {
    wedges: [...document.querySelectorAll('#splash .w')].map((n) => n.getAttribute('d')),
    hole: q('.hole').getAttribute('r'),
    dot: q('.dot').getAttribute('r'),
    word: [q('.wm').getAttribute('x'), q('.wm').getAttribute('y'), getComputedStyle(q('.wm')).opacity],
  };
});

async function assertMarkPixels(o, png, scheme) {
  const dot = await centerOf(o.page, '#splash .dot');
  const wedge = await centerOf(o.page, '#splash .w2');
  assert.ok(dot.w > 4 && wedge.w > 4, 'the dot and the middle wedge have a size');
  assert.strictEqual(await pixelAt(o.context, png, dot.x, dot.y), COLORS[scheme].amber, `${scheme}: the dot pixel is amber`);
  assert.strictEqual(await pixelAt(o.context, png, wedge.x, wedge.y), COLORS[scheme].mark, `${scheme}: the wedge pixel is the mark colour`);
  assert.deepStrictEqual(await style(o.page, '#splash .w', 'fill'), COLORS[scheme].mark);
  assert.ok(IDENTITY.includes(await style(o.page, '#splash .dot', 'transform')), 'the dot rests at scale 1');
}

test('UI-R25 UI-R50 the end frame in light and dark is the static mark: amber dot, the overlay in the app colour, done within 1200 ms', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  for (const scheme of ['light', 'dark']) {
    const still = await open(browser, daemon, { scheme, reduced: true });
    await still.page.locator('#splash[data-phase="wait"]').waitFor();
    const box = await lockup(still.page);
    const stillPng = await still.page.screenshot({ clip: box });
    const stillAttrs = await markAttrs(still.page);
    still.release();
    await still.context.close();

    const o = await open(browser, daemon, { scheme });
    const png = await endFrame(o, `splash-end-${scheme}.png`);
    await assertMarkPixels(o, png, scheme);
    assert.deepStrictEqual(await markAttrs(o.page), stillAttrs, 'the end frame draws the markup of the static logo');
    assert.deepStrictEqual(await lockup(o.page), box);
    assert.strictEqual(await diffPixels(o.context, await o.page.screenshot({ clip: box }), stillPng), 0, `${scheme}: the end frame equals the static mark pixel for pixel`);
    assert.strictEqual(await style(o.page, '#splash .pipe', 'opacity'), '1');
    assert.deepStrictEqual(await o.page.evaluate(() => [...document.querySelectorAll('#splash .pipe > *')].map((n) => n.getAttribute('opacity')).filter((v) => v !== '0')), [], 'labels, rings and gate are gone');
    assert.strictEqual(await style(o.page, '#splash .cap', 'opacity'), '0', 'the caption has faded');
    assert.strictEqual(await style(o.page, '#splash', 'backgroundColor'), await style(o.page, 'body', 'backgroundColor'), 'no colour jump to the app');
    assert.strictEqual(await style(o.page, '#splash', 'position'), 'fixed');
    await runFor(o.page, OUTRO_MAX_MS);
    await o.page.evaluate(() => window.__reached('done'));
    const at = await o.page.evaluate(() => window.__splash.at);
    assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'settle', 'handoff', 'done']);
    assert.ok(at.done - at.settle <= OUTRO_MAX_MS, 'settle and handoff end within 1200 ms: ' + (at.done - at.settle));
    assert.strictEqual(await style(o.page, '#splash', 'display'), 'none');
    assert.deepStrictEqual(o.errors, []);
    await o.context.close();
  }
});

test('UI-R25 the wait phase: queue, slots, gate and main with workers under way, no wedge, no wordmark', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  for (const scheme of ['light', 'dark']) {
    const o = await open(browser, daemon, { scheme });
    await paused(o);
    await runFor(o.page, WAIT_MS);
    await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.closest('#splash') && a.effect.target.id !== 'splash').forEach((a) => a.finish()));
    fs.mkdirSync(OUT, { recursive: true });
    await o.page.screenshot({ path: path.join(OUT, `splash-wait-${scheme}.png`) });
    const f = await o.page.evaluate(() => {
      const q = (s) => document.querySelector('#splash ' + s);
      return {
        labels: [...document.querySelectorAll('#splash .lab')].map((n) => n.textContent),
        workers: [...document.querySelectorAll('#splash .worker')].filter((n) => Number(n.getAttribute('r')) > 0).length,
        hole: q('.hole').getAttribute('r'),
        word: q('.wm').getAttribute('opacity'),
        stage: getComputedStyle(q('.stage')).opacity,
        bar: q('.w2').getBBox().height,
      };
    });
    assert.deepStrictEqual(f.labels, ['QUEUE', 'SLOTS', 'GATE', 'MAIN']);
    assert.ok(f.workers > 0, 'a worker is under way');
    assert.strictEqual(f.hole, '0');
    assert.strictEqual(f.word, '0');
    assert.strictEqual(f.stage, '1');
    assert.ok(Math.abs(f.bar - 6.4) < 0.01, 'a slot is a thin bar, not a wedge: ' + f.bar);
    assert.strictEqual(await phaseOf(o.page), 'wait');
    o.release();
    await o.context.close();
  }
});

test('UI-R25 the end frame on the phone', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon, { viewport: PHONE });
  const png = await endFrame(o, 'splash-end-phone.png');
  await assertMarkPixels(o, png, 'light');
  const mark = await centerOf(o.page, '#splash .w2');
  const word = await centerOf(o.page, '#splash .wm');
  const art = await o.page.locator('#splash .art').evaluate((n) => n.getBoundingClientRect().toJSON());
  assert.ok(mark.x < word.x, 'the mark stands left of the wordmark');
  assert.ok(art.left >= 0 && art.right <= PHONE.width, 'the stage fits the phone');
  await o.context.close();
});

test('UI-R25 UI-R50 reduced motion: the static logo with the dot and the caption, no pipeline, a cross-fade on the snapshot', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  for (const scheme of ['light', 'dark']) {
    const o = await open(browser, daemon, { scheme, reduced: true });
    await o.page.locator('#splash[data-phase="wait"]').waitFor();
    assert.strictEqual(await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.closest && a.effect.target.closest('#splash') && a.effect.target.id !== 'splash').length), 0, 'no splash animation runs');
    fs.mkdirSync(OUT, { recursive: true });
    const png = await o.page.screenshot({ path: path.join(OUT, `splash-reduce-${scheme}.png`) });
    await assertMarkPixels(o, png, scheme);
    assert.strictEqual(await style(o.page, '#splash .cap', 'opacity'), '1');
    assert.strictEqual(await o.page.locator('#splash .pipe > *, #splash .worker').count(), 0, 'no pipeline is drawn');
    assert.strictEqual(await style(o.page, '#splash .stage', 'opacity'), '1');
    assert.match(await o.page.locator('#splash .cap').innerText(), /Loading the snapshot/);
    await paused(o);
    await runFor(o.page, FLIGHT_FROM_MS + 100);
    o.release();
    await o.page.evaluate(() => window.__reached('fade'));
    assert.strictEqual(await o.page.locator('#splash .flyers > *').count(), 0, 'no flight');
    assert.deepStrictEqual(await o.page.evaluate(() => document.getElementById('splash').getAnimations().map((a) => [a.animationName, a.effect.getTiming().duration])), [['spFade', XFADE_MS]], 'only the cross-fade');
    assert.doesNotMatch(await o.page.locator('header .brand').getAttribute('class'), /handoff/, 'the header logo stands under the fade');
    await runFor(o.page, XFADE_MS);
    await o.page.evaluate(() => window.__reached('done'));
    assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'fade', 'done'], 'no outro under reduced motion');
    await o.context.close();
  }
});

test('UI-R25 no layout shift, no foreign request, no policy violation; the app stands in place under the overlay', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon, { hash: '#decisions' });
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  const rect = () => o.page.locator('main').evaluate((n) => { const r = n.getBoundingClientRect(); return { top: r.top, left: r.left, width: r.width }; });
  const before = await rect();
  await runFor(o.page, SHOW_MS + 80);
  await cls(o.page);
  await o.page.evaluate(() => { window.__cls = 0; window.__shifts = []; });
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.deepStrictEqual(await rect(), before, 'main keeps its place');
  assert.strictEqual(await o.page.locator('#splash').evaluate((n) => getComputedStyle(n).pointerEvents), 'none', 'a click already reaches the app in settle');
  await runFor(o.page, OUTRO_MAX_MS);
  await o.page.evaluate(() => window.__reached('done'));
  await drain(o.page);
  const shift = await cls(o.page);
  assert.strictEqual(shift.cls, 0, 'CLS is 0: ' + JSON.stringify(shift.shifts));
  assert.deepStrictEqual(await o.page.evaluate(() => window.__csp), [], 'no securitypolicyviolation');
  assert.ok(o.requests.every((u) => u.startsWith(daemon.base)), 'every request goes to the stub origin: ' + o.requests);
  await o.context.close();
});

test('UI-R25 a fast snapshot shows no splash; a later refresh never brings one back', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  // the snapshot lands just below and just above SPLASH_SHOW_MS on the held clock
  for (const [ms, phases] of [[SHOW_MS - 1, ['wait', 'done']], [SHOW_MS + 1, ['wait', 'fade']]]) {
    const o = await open(browser, daemon);
    await paused(o);
    await runFor(o.page, ms);
    o.release();
    await o.page.waitForSelector('#main > *');
    await o.page.evaluate(() => window.__splash.phases.length > 1 || new Promise((r) => document.addEventListener('fanin:splash', r, { once: true })));
    assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), phases, `snapshot at ${ms} ms`);
    await o.context.close();
  }
});

test('UI-R25 a key in wait ends the splash in the same tick', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon);
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  const phase = await o.page.evaluate(() => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'a' })); return document.getElementById('splash').dataset.phase; });
  assert.strictEqual(phase, 'done');
  o.release();
  await o.context.close();
});

test('UI-R25 a click in wait ends the splash in the same tick', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon);
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  await o.page.mouse.click(300, 300);
  assert.strictEqual(await phaseOf(o.page), 'done');
  o.release();
  await o.context.close();
});

test('UI-R25 a snapshot error ends the splash at once and the first-load notice shows', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon, { status: 502 });
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  o.release();
  await o.page.evaluate(() => window.__reached('done'));
  assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'done']);
  assert.match(await o.page.locator('#firstload').innerText(), /fanind does not answer/);
  await o.context.close();
});

test('UI-R25 a hanging snapshot hands over to the plain loading state after SPLASH_WAIT_MAX_MS', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon);
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  await runFor(o.page, 3000);
  await o.page.evaluate(() => window.__reached('done'));
  assert.strictEqual(await o.page.locator('main').getAttribute('aria-busy'), 'true');
  assert.match(await o.page.locator('main').evaluate((n) => getComputedStyle(n, '::after').content), /Loading the snapshot/);
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.strictEqual(await o.page.locator('main').getAttribute('aria-busy'), null, 'the data clears the loading state');
  await o.context.close();
});

test('UI-R25 without app.js the CSS fuse hides the splash after 4 s', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon, { blockJS: true, hold: false });
  const fuse = await o.page.evaluate((ms) => {
    const a = document.getAnimations().find((x) => x.animationName === 'splash-fuse');
    if (!a) return null;
    a.currentTime = ms;
    return [a.animationName, a.effect.getTiming().delay];
  }, FUSE_MS);
  assert.deepStrictEqual(fuse, ['splash-fuse', FUSE_MS], 'the fuse animation runs on #splash after 4 s');
  assert.strictEqual(await style(o.page, '#splash', 'visibility'), 'hidden');
  await o.context.close();
});

// headerSlot is the box around the visible parts of the header logo.
const headerSlot = (page) => page.evaluate(() => {
  const rs = [...document.querySelectorAll('header .brand .bm, header .brand .bw')].map((n) => n.getBoundingClientRect()).filter((r) => r.width > 0);
  const x = Math.floor(Math.min(...rs.map((r) => r.left))) - 2;
  const y = Math.floor(Math.min(...rs.map((r) => r.top))) - 2;
  return { x, y, width: Math.ceil(Math.max(...rs.map((r) => r.right))) + 2 - x, height: Math.ceil(Math.max(...rs.map((r) => r.bottom))) + 2 - y };
});
const headerRect = (page) => page.locator('body > header').evaluate((n) => n.getBoundingClientRect().toJSON());
const landed = () => document.getElementById('splash').dataset.phase === 'handoff' &&
  [...document.querySelectorAll('#splash .flyers > svg')].every((n) => n.style.transform === 'translate(0px, 0px) scale(1)') &&
  [...document.querySelectorAll('#splash .flyers > svg.merged')].every((n) => n.style.opacity === '1');

test('UI-R50 the handoff flies the end frame into the header logo: CLS 0, the header in place, the landing equals the header logo pixel for pixel', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  for (const [view, viewport] of Object.entries(VIEWS)) {
    for (const scheme of ['light', 'dark']) {
      await t.test(`${view} ${scheme}`, async () => {
        // #decisions fits main's reserved height, so the footer stays put while the snapshot fills main (UI-R25)
        const o = await open(browser, daemon, { scheme, viewport, hash: '#decisions' });
        await paused(o);
        const before = await headerRect(o.page);
        await endFrame(o, `splash-handoff-${view}-${scheme}-end.png`);
        assert.ok(await stepUntil(o.page, () => window.__splash.phases.includes('handoff')), 'the flight starts a frame after the end frame');
        assert.strictEqual(await o.page.locator('#splash .flyers > svg:not(.merged)').count(), 5, 'three wedges, the dot and the wordmark fly');
        const opaque = (ns) => ns.map((n) => { let v = 1; for (let e = n; e; e = e.parentElement) v *= Number(getComputedStyle(e).opacity); return v; });
        assert.deepStrictEqual(await o.page.locator('#splash .flyers > svg:not(.merged)').evaluateAll(opaque), [1, 1, 1, 1, 1], 'the flight starts opaque from the end frame');
        assert.deepStrictEqual(await o.page.locator('#splash .flyers > svg.merged').evaluateAll((ns) => ns.map((n) => n.style.opacity)), view === 'phone' ? ['0'] : ['0', '0'], 'the whole clones wait for the landing');
        assert.strictEqual(await style(o.page, 'header .brand', 'opacity'), '0', 'the header logo waits for the flight');
        assert.strictEqual(await style(o.page, 'header .brand', 'display'), 'flex', 'hidden by opacity, never display none');
        const t0 = await o.page.evaluate(() => window.__splash.at.handoff);
        for (const ms of SHOTS_MS.slice(0, -1)) {
          const now = await o.page.evaluate(() => performance.now());
          if (t0 + ms > now) await runFor(o.page, t0 + ms - now);
          await o.page.screenshot({ path: path.join(OUT, `splash-handoff-${view}-${scheme}-${ms}.png`) });
        }
        await runFor(o.page, t0 + HANDOFF_MS - FRAME_MS - (await o.page.evaluate(() => performance.now())));
        assert.ok(await stepUntil(o.page, landed), 'the landed frame stands before done');
        const slot = await headerSlot(o.page);
        const flown = await o.page.screenshot({ clip: slot, path: path.join(OUT, `splash-handoff-${view}-${scheme}-slot-landed.png`) });
        await o.page.screenshot({ path: path.join(OUT, `splash-handoff-${view}-${scheme}-${HANDOFF_MS}.png`) });
        assert.ok(await stepUntil(o.page, () => window.__splash.phases.includes('done')), 'done a frame after the landing');
        await drain(o.page);
        assert.strictEqual(await style(o.page, 'header .brand', 'opacity'), '1', 'the header logo shows after the flight');
        const still = await o.page.screenshot({ clip: slot, path: path.join(OUT, `splash-handoff-${view}-${scheme}-slot-rest.png`) });
        await o.page.screenshot({ path: path.join(OUT, `splash-handoff-${view}-${scheme}-rest.png`) });
        assert.strictEqual(await diffPixels(o.context, flown, still), 0, 'the last flyer frame is the static header logo');
        assert.deepStrictEqual(await headerRect(o.page), before, 'the header keeps its place and size');
        const shift = await cls(o.page);
        assert.strictEqual(shift.cls, 0, 'CLS is 0 from load to done: ' + JSON.stringify(shift.shifts));
        assert.deepStrictEqual(await o.page.evaluate(() => window.__csp), [], 'the flyers are styled through the CSSOM, no policy violation');
        assert.deepStrictEqual(o.errors, []);
        await o.context.close();
      });
    }
  }
});

test('UI-R50 a snapshot between 120 and 400 ms: no morph, no flight, the overlay cross-fades over the header logo', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon);
  await paused(o);
  await runFor(o.page, SHOW_MS + 130);
  o.release();
  await o.page.evaluate(() => window.__reached('fade'));
  assert.strictEqual(await o.page.locator('#splash .flyers > *').count(), 0, 'no flight');
  assert.strictEqual(await o.page.locator('#splash .hole').getAttribute('r'), '0', 'no morph');
  assert.strictEqual(await style(o.page, 'header .brand', 'opacity'), '1', 'the header logo stands under the fade');
  assert.deepStrictEqual(await o.page.evaluate(() => document.getElementById('splash').getAnimations().map((a) => [a.animationName, a.effect.getTiming().duration])), [['spFade', XFADE_MS]]);
  await runFor(o.page, XFADE_MS);
  await o.page.evaluate(() => window.__reached('done'));
  assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'fade', 'done']);
  await o.context.close();
});

test('UI-R50 a key during the handoff ends it in the same tick with the header logo shown', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon);
  await endFrame(o, 'splash-skip-end.png');
  assert.ok(await stepUntil(o.page, () => window.__splash.phases.includes('handoff')), 'the flight runs');
  await runFor(o.page, FRAME_MS * 4);
  assert.strictEqual(await phaseOf(o.page), 'handoff');
  const after = await o.page.evaluate(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'a' }));
    return [document.getElementById('splash').dataset.phase, getComputedStyle(document.querySelector('header .brand')).opacity];
  });
  assert.deepStrictEqual(after, ['done', '1']);
  await o.context.close();
});
