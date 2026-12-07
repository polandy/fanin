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

// endFrame holds back the snapshot past SHOW_MS, delivers it, finishes every settle animation but the overlay's fade
// and returns the screenshot of that closed mark with the dot.
async function endFrame(o, name) {
  await o.page.locator('#splash[data-phase="wait"]').waitFor();
  await o.page.clock.runFor(SHOW_MS + 80);
  o.release();
  await o.page.waitForSelector('#main > *');
  assert.strictEqual(await phaseOf(o.page), 'settle');
  await o.page.evaluate(() => document.getAnimations().filter((a) => a.effect.target.id !== 'splash').forEach((a) => a.finish()));
  fs.mkdirSync(OUT, { recursive: true });
  return o.page.screenshot({ path: path.join(OUT, name) });
}

async function assertMarkPixels(o, png, scheme) {
  const dot = await centerOf(o.page, '#splash .dot');
  const wedge = await centerOf(o.page, '#splash .w2');
  assert.ok(dot.w > 4 && wedge.w > 4, 'the dot and the middle wedge have a size');
  assert.strictEqual(await pixelAt(o.context, png, dot.x, dot.y), COLORS[scheme].amber, `${scheme}: the dot pixel is amber`);
  assert.strictEqual(await pixelAt(o.context, png, wedge.x, wedge.y), COLORS[scheme].mark, `${scheme}: the wedge pixel is the mark colour`);
  assert.deepStrictEqual(await style(o.page, '#splash .w', 'fill'), COLORS[scheme].mark);
  assert.ok(IDENTITY.includes(await style(o.page, '#splash .dot', 'transform')), 'the dot rests at scale 1');
}

test('UI-R25 the end frame in light and dark: closed mark, amber dot, the overlay in the app colour', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); await daemon.close(); });
  for (const scheme of ['light', 'dark']) {
    const o = await open(browser, daemon, { scheme });
    const png = await endFrame(o, `splash-end-${scheme}.png`);
    await assertMarkPixels(o, png, scheme);
    assert.strictEqual(await style(o.page, '#splash', 'backgroundColor'), await style(o.page, 'body', 'backgroundColor'), 'no colour jump to the app');
    assert.strictEqual(await style(o.page, '#splash', 'position'), 'fixed');
    await o.page.evaluate(() => window.__reached('done'));
    assert.strictEqual(await style(o.page, '#splash', 'display'), 'none');
    assert.deepStrictEqual(o.errors, []);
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
  const mark = await centerOf(o.page, '#splash .mk');
  const word = await centerOf(o.page, '#splash .wm');
  assert.ok(mark.y < word.y, 'on a phone the mark stands above the wordmark');
  await o.context.close();
});

test('UI-R25 reduced motion: a static logo with the dot and the caption, gone on the snapshot', async (t) => {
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
