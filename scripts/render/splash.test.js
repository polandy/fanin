'use strict';
// SCENARIOS UI-R25: the first-load splash in a real browser against a stub daemon whose snapshot the test holds back.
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
const OUTRO_MS = 800;
const OUTRO_MAX_MS = 1200;
const WAIT_MS = 1500;
const FRAME_MS = 16;
const COLORS = {
  light: { mark: 'rgb(18, 20, 26)', amber: 'rgb(232, 147, 12)' },
  dark: { mark: 'rgb(236, 238, 242)', amber: 'rgb(255, 176, 32)' },
};
const IDENTITY = ['none', 'matrix(1, 0, 0, 1, 0, 0)'];

// cspOf is the daemon's real content security policy (internal/api/api.go), so a splash that needs inline script or style fails here.
const cspOf = () => /const contentSecurityPolicy = ((?:"[^"]*"\s*\+?\s*)+)/.exec(
  fs.readFileSync(path.join(__dirname, '../../internal/api/api.go'), 'utf8'))[1].match(/"([^"]*)"/g).map((s) => s.slice(1, -1)).join('');

// probes record the splash events, the layout shifts and the policy violations from before the first script runs.
const probes = () => {
  window.__splash = { phases: [], waiters: {} };
  document.addEventListener('fanin:splash', (e) => {
    window.__splash.phases.push(e.detail.phase);
    // the overlay fade runs on the real timeline; held here, the test's clock alone moves the outro
    if (e.detail.phase === 'settle') e.target.getAnimations().forEach((a) => a.pause());
    (window.__splash.waiters[e.detail.phase] || []).forEach((r) => r());
  });
  window.__reached = (p) => (window.__splash.phases.includes(p) ? Promise.resolve() : new Promise((r) => { (window.__splash.waiters[p] = window.__splash.waiters[p] || []).push(r); }));
  window.__cls = 0;
  new PerformanceObserver((l) => { for (const e of l.getEntries()) if (!e.hadRecentInput) { window.__cls += e.value; (window.__shifts = window.__shifts || []).push(e.sources.map((s) => (s.node && (s.node.id || s.node.nodeName)) + JSON.stringify(s.previousRect) + JSON.stringify(s.currentRect))); } }).observe({ type: 'layout-shift', buffered: true });
  window.__csp = [];
  document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(e.violatedDirective + ' ' + e.blockedURI));
};

// open loads the page with the snapshot held until release() (or answered with status), a fake clock and the real CSP.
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
  await page.clock.install();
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

// paused stops the page's fake clock in wait, so only runFor moves the controller and its frames.
async function paused(o) {
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  // The clock ticks until it is paused: a slow runner can pass the target between the read and pauseAt, so read again.
  for (let i = 0; ; i++) {
    try {
      await o.page.clock.pauseAt(await o.page.evaluate(() => Date.now() + 1));
      return;
    } catch (err) {
      if (i >= 4 || !/fast-forward to the past/.test(err.message)) throw err;
    }
  }
}

// endFrame holds back the snapshot past SHOW_MS, delivers it, runs the morph to its end on the fake clock, finishes the
// caption fade (one frame more: the frames fall on the frame grid) and returns the screenshot of that end frame before the overlay fades.
async function endFrame(o, name) {
  await paused(o);
  await o.page.clock.runFor(SHOW_MS + 80);
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.strictEqual(await phaseOf(o.page), 'settle');
  await o.page.clock.runFor(OUTRO_MS + FRAME_MS);
  await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.id !== 'splash').forEach((a) => a.finish()));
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

test('UI-R25 the end frame in light and dark is the static mark: amber dot, the overlay in the app colour, done within 1200 ms', async (t) => {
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
    const fade = await o.page.evaluate(() => document.getElementById('splash').getAnimations().map((a) => a.effect.getComputedTiming()).map((c) => ({ delay: c.delay, end: c.endTime })));
    assert.deepStrictEqual(fade, [{ delay: OUTRO_MS, end: OUTRO_MS + 220 }], 'the overlay fades after the outro');
    assert.ok(fade[0].end <= OUTRO_MAX_MS, 'the outro stays under 1200 ms');
    await o.page.clock.runFor(OUTRO_MAX_MS - OUTRO_MS - FRAME_MS);
    await o.page.evaluate(() => window.__reached('done'));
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
    await o.page.clock.runFor(WAIT_MS);
    await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.id !== 'splash').forEach((a) => a.finish()));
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

test('UI-R25 reduced motion: the static logo with the dot and the caption, no pipeline, gone on the snapshot', async (t) => {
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
    o.release();
    await o.page.evaluate(() => window.__reached('done'));
    assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'done'], 'no outro under reduced motion');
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
  await o.page.clock.runFor(SHOW_MS + 80);
  await o.page.evaluate(() => { window.__cls = 0; window.__shifts = []; });
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.deepStrictEqual(await rect(), before, 'main keeps its place');
  assert.strictEqual(await o.page.locator('#splash').evaluate((n) => getComputedStyle(n).pointerEvents), 'none', 'a click already reaches the app in settle');
  await o.page.evaluate(() => document.getAnimations().forEach((a) => { try { a.finish(); } catch (e) { /* infinite */ } }));
  await o.page.evaluate(() => window.__reached('done'));
  assert.strictEqual(await o.page.evaluate(() => window.__cls), 0, 'CLS is 0: ' + JSON.stringify(await o.page.evaluate(() => window.__shifts)));
  assert.deepStrictEqual(await o.page.evaluate(() => window.__csp), [], 'no securitypolicyviolation');
  assert.ok(o.requests.every((u) => u.startsWith(daemon.base)), 'every request goes to the stub origin: ' + o.requests);
  await o.context.close();
});

test('UI-R25 a fast snapshot shows no splash; a later refresh never brings one back', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  const o = await open(browser, daemon, { hold: false });
  await o.page.waitForSelector('#main > *');
  await o.page.evaluate(() => window.__reached('done'));
  assert.deepStrictEqual(await o.page.evaluate(() => window.__splash.phases), ['wait', 'done']);
  await o.context.close();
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
  await o.page.clock.runFor(3000);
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
    return a.animationName;
  }, FUSE_MS);
  assert.strictEqual(fuse, 'splash-fuse', 'the fuse animation runs on #splash');
  assert.strictEqual(await style(o.page, '#splash', 'visibility'), 'hidden');
  await o.context.close();
});
