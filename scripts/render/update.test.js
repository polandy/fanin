'use strict';
// SCENARIOS UI-R61 to UI-R63: the update banner of a page older than the daemon, against a stub daemon and the page clock.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const MINUTE_MS = 60 * 1000;
// PAST_MINUTE_MS also covers the real time the page clock lets pass between the load and the first tick.
const PAST_MINUTE_MS = MINUTE_MS + 2000;
const AXE = require.resolve('axe-core/axe.min.js');
const DESKTOP = { width: 1280, height: 800 };
const OVERFLOW_VIEWPORTS = [{ width: 360, height: 800 }, { width: 390, height: 844 }, { width: 1194, height: 834 }];

const health = (commit, version = 'v1') => ({ status: 200, body: { status: 'ok', version, commit } });

// NO_DETAIL is a fanind without the owner route; TRIMMED is the public answer next to it.
const NO_DETAIL = { status: 404, body: { error: { code: 'not_found', message: 'no such route' } } };
const TRIMMED = { status: 200, body: { status: 'ok', version: 'v1' } };

const snapshotOf = () => H.snapshotOf({
  tasks: [H.task('ask', 'p', 'needs_owner')],
  questions: [H.question('qq1', 'ask', { allow_text: true })],
});

async function setup(t) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  // stub is GET /api/v1/health (answer) and /health/detail (detail) of the pages: {status, body} or {abort: true};
  // reads and detailReads count the requests for each.
  const stub = { answer: health('aaa'), detail: NO_DETAIL, reads: 0, detailReads: 0 };
  return { daemon, browser, stub, serve: (a) => { stub.answer = a; }, serveDetail: (a) => { stub.detail = a; } };
}

// withHealthPage opens a page with the health stub in place before its first read and a controlled clock.
async function withHealthPage(browser, daemon, stub, { hash, ready, ...ctx }, fn) {
  const context = await browser.newContext({ reducedMotion: 'reduce', ...ctx });
  try {
    const reply = (route, a) => (a.abort ? route.abort() : route.fulfill({ status: a.status, json: a.body }));
    await context.route('**/api/v1/health', (route) => { stub.reads++; return reply(route, stub.answer); });
    await context.route('**/api/v1/health/detail', (route) => { stub.detailReads++; return reply(route, stub.detail); });
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await page.clock.install();
    await page.goto(daemon.base + '/' + hash);
    await page.waitForSelector(ready);
    await fn({ page, errors });
  } finally { await context.close(); }
}

// checked waits until the page has handled its n-th build read, so an absent banner is a real answer.
const checked = (page, n) => page.locator(`#update[data-checks="${n}"]`).waitFor({ state: 'attached' });

// nextCheck lets a minute pass and waits for the n-th build read.
async function nextCheck(page, n) {
  await page.clock.runFor(PAST_MINUTE_MS);
  await checked(page, n);
}

// open loads the pipeline and waits for the first build read.
async function open(browser, daemon, stub, fn, opts = {}) {
  await withHealthPage(browser, daemon, stub, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP, ...opts }, async (p) => {
    await checked(p.page, 1);
    await fn(p);
  });
}

test('UI-R61 the same build shows no banner, a different one offers Reload and never reloads by itself', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  await open(browser, daemon, stub, async ({ page, errors }) => {
    const banner = page.locator('#update');
    await nextCheck(page, 2);
    assert.strictEqual(await banner.isHidden(), true, 'the same build offers nothing');
    assert.strictEqual(await page.locator('#build-id').textContent(), 'build v1 aaa');
    await page.evaluate(() => { window.loadedOnce = true; });
    serve(health('bbb'));
    await nextCheck(page, 3);
    assert.strictEqual(await banner.isVisible(), true);
    assert.match(await banner.innerText(), /^Update\s+A new version is available/);
    assert.strictEqual(await page.locator('#build-id').textContent(), 'build v1 aaa', 'the footer keeps the build of this page');
    await nextCheck(page, 4);
    assert.strictEqual(await page.evaluate(() => window.loadedOnce), true, 'the page did not reload by itself');
    await Promise.all([page.waitForEvent('load'), banner.getByRole('button', { name: 'Reload' }).click()]);
    assert.strictEqual(await page.evaluate(() => window.loadedOnce), undefined, 'Reload loads the page again');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R61 an open dialog stays open with its half-written answer when the banner appears', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  await open(browser, daemon, stub, async ({ page }) => {
    await page.evaluate(() => document.querySelector('.node[data-id="ask"]').click());
    const text = page.locator('#drawer form.free textarea');
    await text.fill('half an ans');
    serve(health('bbb'));
    await nextCheck(page, 2);
    assert.strictEqual(await page.locator('#update').isVisible(), true);
    assert.strictEqual(await page.locator('#drawer').evaluate((d) => d.open), true);
    assert.strictEqual(await text.inputValue(), 'half an ans');
    assert.strictEqual(await text.evaluate((n) => n === document.activeElement), true, 'the caret stays in the answer');
  }, { viewport: { width: 1194, height: 834 } });
});

test('UI-R61 the banner fits the phone and tablet widths and its buttons are reachable', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  for (const viewport of OVERFLOW_VIEWPORTS) {
    serve(health('aaa'));
    await withHealthPage(browser, daemon, stub, { hash: '#queue', ready: '#main > *', viewport, hasTouch: true }, async ({ page }) => {
      await checked(page, 1);
      serve(health('bbb'));
      await nextCheck(page, 2);
      const fit = await page.evaluate(() => {
        const root = document.documentElement;
        const nodes = [...document.querySelectorAll('#update, #update *')];
        return { scroll: root.scrollWidth - root.clientWidth, past: nodes.filter((n) => n.getBoundingClientRect().right > root.clientWidth).length };
      });
      assert.deepStrictEqual(fit, { scroll: 0, past: 0 }, `${viewport.width}px`);
      for (const name of ['Reload', 'Dismiss']) {
        const button = page.locator('#update').getByRole('button', { name });
        const box = await button.boundingBox();
        assert.ok(box.height >= 44 && box.width >= 44, `${name} at ${viewport.width}px is a 44 px target, is ${box.width}x${box.height}`);
        await button.click({ trial: true });
      }
    });
  }
});

test('UI-R61 axe-core finds no violation with the banner shown, at desktop and phone width', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  for (const viewport of [DESKTOP, OVERFLOW_VIEWPORTS[1]]) {
    serve(health('aaa'));
    await withHealthPage(browser, daemon, stub, { hash: '#queue', ready: '#main > *', viewport, bypassCSP: true }, async ({ page }) => {
      await checked(page, 1);
      serve(health('bbb'));
      await nextCheck(page, 2);
      assert.strictEqual(await page.locator('#update').isVisible(), true);
      await page.addScriptTag({ path: AXE });
      // the page clock is faked, and axe yields through timers.
      await page.clock.resume();
      const violations = await page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
        .map((v) => v.id + ': ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
      assert.deepStrictEqual(violations, [], `${viewport.width}px`);
    });
  }
});

// toneOfIn reads the computed ground, text colour and b colour of a notice, and the tint variables, in the page's theme.
const toneOfIn = (doc, s) => {
  const resolve = (v) => { const p = doc.createElement('i'); p.style.color = `var(${v})`; doc.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; };
  const el = doc.querySelector(s);
  const b = el.querySelector('b') || el;
  const cs = getComputedStyle(el);
  return { bg: cs.backgroundColor, fg: cs.color, b: getComputedStyle(b).color, vars: Object.fromEntries(['--fg', '--s-ready', '--s-ready-bg', '--s-owner', '--s-owner-bg', '--s-failed', '--s-failed-bg', '--s-queued', '--s-queued-bg'].map((v) => [v, resolve(v)])) };
};
const toneOf = (page, sel) => page.evaluate(`(${toneOfIn})(document, ${JSON.stringify(sel)})`);

const THEMES = ['light', 'dark'];

test('UI-R61 the update notice has the info tone', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  for (const theme of THEMES) {
    serve(health('aaa'));
    await withHealthPage(browser, daemon, stub, { hash: '#queue', ready: '#main > *', viewport: DESKTOP, colorScheme: theme }, async ({ page }) => {
      await checked(page, 1);
      serve(health('bbb'));
      await nextCheck(page, 2);
      const tone = await toneOf(page, '#update');
      assert.strictEqual(tone.bg, tone.vars['--s-queued-bg'], `${theme} ground`);
      assert.strictEqual(tone.fg, tone.vars['--fg'], `${theme} text`);
      assert.strictEqual(tone.b, tone.vars['--s-queued'], `${theme} lead word`);
    });
  }
});

test('UI-R61 each notice bar has the tone of its kind', async (t) => {
  const { daemon, browser, stub } = await setup(t);
  const kinds = { '#band': 'warn', '#drainnote': 'info', '#notice': 'bad', '#loadnote': 'info', '#done': 'ok' };
  const pair = { ok: ['--s-ready-bg', '--s-ready'], warn: ['--s-owner-bg', '--s-owner'], bad: ['--s-failed-bg', '--s-failed'], info: ['--s-queued-bg', '--s-queued'] };
  for (const theme of THEMES) {
    await withHealthPage(browser, daemon, stub, { hash: '#queue', ready: '#main > *', viewport: DESKTOP, colorScheme: theme }, async ({ page }) => {
      // Inject and read in one evaluate: the 1 s repaint resets the bars' text.
      const tones = await page.evaluate(`((read, kinds) => {
        const out = {};
        for (const id of kinds) {
          const n = document.querySelector(id);
          n.hidden = false;
          n.innerHTML = '<b>Lead</b> text';
          out[id] = read(document, id);
        }
        return out;
      })(${toneOfIn}, ${JSON.stringify(Object.keys(kinds))})`);
      for (const [sel, kind] of Object.entries(kinds)) {
        const tone = tones[sel];
        assert.strictEqual(tone.bg, tone.vars[pair[kind][0]], `${theme} ${sel} ground`);
        assert.strictEqual(tone.fg, tone.vars['--fg'], `${theme} ${sel} text`);
        assert.strictEqual(tone.b, tone.vars[pair[kind][1]], `${theme} ${sel} lead word`);
      }
    });
  }
});

test('UI-R62 Dismiss hides the banner until the build changes again', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  await open(browser, daemon, stub, async ({ page }) => {
    const banner = page.locator('#update');
    serve(health('bbb'));
    await nextCheck(page, 2);
    await banner.getByRole('button', { name: 'Dismiss' }).click();
    assert.strictEqual(await banner.isHidden(), true);
    assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'main', 'focus leaves the hidden button');
    await nextCheck(page, 3);
    assert.strictEqual(await banner.isHidden(), true, 'the dismissed build stays dismissed');
    serve(health('ccc'));
    await nextCheck(page, 4);
    assert.strictEqual(await banner.isVisible(), true);
    serve(health('aaa'));
    await nextCheck(page, 5);
    assert.strictEqual(await banner.isHidden(), true, 'a rollback to the build of this page needs no reload');
    serve(health('ddd'));
    await nextCheck(page, 6);
    await banner.getByRole('button', { name: 'Reload' }).focus();
    serve(health('aaa'));
    await nextCheck(page, 7);
    assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'main', 'a rollback moves the focus too');
  });
});

test('UI-R63 an unreadable or unknown build shows no banner and no error', async (t) => {
  const { daemon, browser, stub, serve } = await setup(t);
  await open(browser, daemon, stub, async ({ page, errors }) => {
    const banner = page.locator('#update');
    const unreadable = [
      { status: 500, body: H.apiError('internal', 'broken') },
      { abort: true },
      { status: 200, body: { status: 'ok' } },
      health(''),
      health('unknown', 'dev'),
    ];
    let n = 1;
    for (const a of unreadable) {
      serve(a);
      await nextCheck(page, ++n);
      assert.strictEqual(await banner.isHidden(), true, JSON.stringify(a));
      assert.strictEqual(await page.locator('#notice').isHidden(), true, JSON.stringify(a));
    }
    serve(health('bbb'));
    await nextCheck(page, ++n);
    assert.strictEqual(await banner.isVisible(), true, 'the next readable build still counts');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R63 reconnects read the build at most once a minute and a hidden tab does not read it', async (t) => {
  const { daemon, browser, stub } = await setup(t);
  await open(browser, daemon, stub, async ({ page }) => {
    // reconnect reopens the event stream the way the network coming back does, and waits until it is open.
    const reconnect = async () => {
      const opens = daemon.state.streamReqs.length;
      const answered = page.waitForResponse((r) => r.url().includes('/api/v1/events'));
      await page.evaluate(() => window.dispatchEvent(new Event('online')));
      await answered;
      assert.ok(daemon.state.streamReqs.length > opens);
    };
    // a paused clock fires no tick on its own, so each read below has one cause.
    await page.clock.pauseAt(await page.evaluate(() => Date.now()) + 1000);
    for (let i = 0; i < 5; i++) await reconnect();
    assert.strictEqual(stub.reads, 1);
    // setSystemTime moves the clock without firing the page's timers, so only the reconnect can ask.
    await page.clock.setSystemTime(await page.evaluate(() => Date.now()) + PAST_MINUTE_MS);
    await reconnect();
    await checked(page, 2);
    const visibility = (state) => page.evaluate((s) => Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => s }), state);
    await visibility('hidden');
    await page.clock.runFor(3 * PAST_MINUTE_MS);
    await reconnect();
    assert.strictEqual(stub.reads, 2);
    await visibility('visible');
    await page.clock.runFor(1000);
    await checked(page, 3);
    assert.strictEqual(stub.reads, 3);
  });
});

const footerOf = (page) => page.locator('#build-id').textContent();

test('UI-R64 the footer shows the commit of the owner health route', async (t) => {
  const { daemon, browser, stub, serve, serveDetail } = await setup(t);
  serve(TRIMMED);
  serveDetail(health('own'));
  await open(browser, daemon, stub, async ({ page, errors }) => {
    assert.strictEqual(await footerOf(page), 'build v1 own');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R64 a build without a commit shows the version alone', async (t) => {
  const { daemon, browser, stub, serve, serveDetail } = await setup(t);
  serve(TRIMMED);
  for (const detail of [TRIMMED, NO_DETAIL]) {
    serveDetail(detail);
    await open(browser, daemon, stub, async ({ page, errors }) => {
      assert.strictEqual(await footerOf(page), 'build v1', `owner route ${detail.status}`);
      assert.strictEqual(await page.locator('#update').isHidden(), true);
      assert.deepStrictEqual(errors, []);
    });
  }
});

test('UI-R64 a failing owner route keeps the footer and shows no error', async (t) => {
  const { daemon, browser, stub, serve, serveDetail } = await setup(t);
  serve(TRIMMED);
  serveDetail(health('own'));
  await open(browser, daemon, stub, async ({ page, errors }) => {
    let n = 1;
    for (const fail of [{ status: 500, body: {} }, { abort: true }]) {
      serveDetail(fail);
      await nextCheck(page, ++n);
      assert.strictEqual(await footerOf(page), 'build v1 own');
      assert.strictEqual(await page.locator('#update').isHidden(), true);
      assert.strictEqual(await page.locator('#loadnote').isHidden(), true);
    }
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R64 a public answer with a commit causes no owner read', async (t) => {
  const { daemon, browser, stub, serveDetail } = await setup(t);
  serveDetail(health('own'));
  await open(browser, daemon, stub, async ({ page }) => {
    await nextCheck(page, 2);
    assert.strictEqual(stub.reads, 2);
    assert.strictEqual(stub.detailReads, 0);
    assert.strictEqual(await footerOf(page), 'build v1 aaa');
  });
});

test('UI-R64 a failed first owner read leaves the footer empty until a read succeeds', async (t) => {
  const { daemon, browser, stub, serve, serveDetail } = await setup(t);
  serve(TRIMMED);
  for (const fail of [{ status: 500, body: {} }, { abort: true }]) {
    serveDetail(fail);
    await open(browser, daemon, stub, async ({ page, errors }) => {
      assert.strictEqual(await footerOf(page), '');
      assert.strictEqual(await page.locator('#update').isHidden(), true);
      assert.strictEqual(await page.locator('#loadnote').isHidden(), true);
      serveDetail(health('own'));
      await nextCheck(page, 2);
      assert.strictEqual(await footerOf(page), 'build v1 own');
      assert.deepStrictEqual(errors, []);
    });
  }
});
