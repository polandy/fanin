'use strict';
// SCENARIOS UI-R14b: one type scale, 44 px targets (coarse pointer or width up to 1100 px), hints and header on a short screen.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const DESKTOP = { viewport: { width: 1280, height: 800 } };
const TABLET = { viewport: { width: 1024, height: 768 } };
// NARROW_DESKTOP is the narrowest window with the pipeline graph (UI-R18).
const NARROW_DESKTOP = { viewport: { width: 1100, height: 800 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const SHORT = { viewport: { width: 844, height: 390 }, hasTouch: true, isMobile: true };
const DECISION = { id: 'd-1', task_id: 'p-1', run_id: 'r-1', project: 'p', question: 'Which?', options: [{ label: 'A', description: 'one' }, { label: 'B', description: '' }],
  chosen: 1, why: 'Because.', state: 'open', decided_at: '2026-11-28T08:10:00Z' };
const DESKTOP_SIZES = [12, 13, 15, 18];
const PHONE_SIZES = [13, 14, 16, 20];
const MIN_TARGET = 44;
const MAIN_TARGET = 52;
const TARGET_GAP = 8;

// sizesOf lists the computed font sizes of every element that has text of its own, with one example selector each.
const sizesOf = async (page) => {
  // The splash has sizes of its own (web-splash.md): measure the page once it is done.
  await page.waitForSelector('#splash[data-phase="done"]', { state: 'attached' });
  return page.evaluate(() => {
    const found = {};
    for (const e of document.body.querySelectorAll('*')) {
      if (!e.getClientRects().length || e.closest('svg') || e.matches('input, textarea, select')) continue; // fields stay at 16 px against iOS zoom
      if (![...e.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) continue;
      const px = parseFloat(getComputedStyle(e).fontSize);
      found[px] = found[px] || e.tagName.toLowerCase() + (e.className && typeof e.className === 'string' ? '.' + e.className.split(' ')[0] : '');
    }
    return found;
  });
};

// sizesOutside returns the sizes that are not on the scale.
const sizesOutside = async (page, scale) => Object.entries(await sizesOf(page)).filter(([px]) => !scale.includes(Number(px)));

// small lists the visible elements of selector under min px high, as "text: height".
const small = (page, selector, min = MIN_TARGET) => page.evaluate(([sel, m]) => [...document.querySelectorAll(sel)]
  .filter((e) => e.getClientRects().length)
  .map((e) => [(e.textContent || e.type).trim().slice(0, 24), Math.round(e.getBoundingClientRect().height)]).filter(([, h]) => h < m), [selector, min]);

const count = (page, selector) => page.locator(selector).count();

test('UI-R14b the desktop views use only 12, 13, 15 and 18 px, and the pipeline is not zoomed', async (t) => {
  const browser = await chromium.launch();
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['p'] }) });
  daemon.state.decisions = [DECISION];
  t.after(async () => { await browser.close(); daemon.close(); });
  await t.test('decisions with a card', async () => {
    await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#dlog-body .drow', ...DESKTOP }, async ({ page }) => {
      assert.deepStrictEqual(await sizesOutside(page, DESKTOP_SIZES), []);
    });
  });
  for (const [name, hash, ready] of [['pipeline', '#pipeline', '#pipe[data-ready]'], ['decisions', '#decisions'], ['hosts', '#hosts'], ['needs', '#needs', '#review .rcard'], ['task', '#task/fanin-cutover-2', '#taskpage[data-ready]']]) {
    await t.test(name, async () => {
      await H.withPage(browser, FIXTURE_UI, { hash, ready, ...DESKTOP }, async ({ page }) => {
        assert.deepStrictEqual(await sizesOutside(page, DESKTOP_SIZES), []);
        if (name === 'pipeline') assert.strictEqual(await page.locator('.canvas').evaluate((e) => getComputedStyle(e).transform), 'none');
      });
    });
  }
});

test('UI-R14b the phone views use only 13, 14, 16 and 20 px, in rem so the system size applies', async (t) => {
  const browser = await chromium.launch();
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['p'] }) });
  daemon.state.decisions = [DECISION];
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const [name, hash, ready] of [['now', '#now', '.now'], ['projects', '#projects', '.mproj'], ['needs', '#needs', '#review .rcard'], ['task', '#task/fanin-cutover-2', '#taskpage[data-ready]']]) {
    await t.test(name, async () => {
      await H.withPage(browser, FIXTURE_UI, { hash, ready, ...PHONE }, async ({ page }) => {
        assert.deepStrictEqual(await sizesOutside(page, PHONE_SIZES), []);
        await page.evaluate(() => { document.documentElement.style.fontSize = '20px'; });
        const grown = Object.keys(await sizesOf(page)).map(Number);
        assert.ok(grown.every((px) => px > 16), 'every size follows the system font size, got ' + grown);
      });
    });
  }
  await t.test('decisions with a card', async () => {
    await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#dlog-body .drow', ...PHONE }, async ({ page }) => {
      assert.deepStrictEqual(await sizesOutside(page, PHONE_SIZES), []);
    });
  });
});

test('UI-R14b every button, list link and field is 44 px high on a phone, the main action 52 px, targets 8 px apart', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const targets = 'button, summary, select, textarea, input:not([type=hidden]), .now-row > a, .drow a, .tp-back, .now-review, .tab';
  for (const [name, hash, ready] of [['now', '#now', '.now'], ['projects', '#projects', '.mproj'], ['needs', '#needs', '#review .rcard'], ['task', '#task/fanin-cutover-2', '#taskpage[data-ready]'], ['decisions', '#decisions']]) {
    await t.test(name, async () => {
      await H.withPage(browser, FIXTURE_UI, { hash, ready, ...PHONE }, async ({ page }) => {
        assert.deepStrictEqual(await small(page, targets), []);
      });
    });
  }
  await t.test('the main action of the review is 52 px, the radio inputs 44 px, 8 px between the footer buttons', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#needs', ready: '#review .rcard', ...PHONE }, async ({ page }) => {
      assert.deepStrictEqual(await small(page, '.review .rmain button, button.send', MAIN_TARGET), []);
      if (await count(page, 'label.opt.radio input')) assert.deepStrictEqual(await small(page, 'label.opt.radio input'), []);
      const gap = await page.evaluate(() => {
        const r = [...document.querySelectorAll('.review .rfoot button')].map((b) => b.getBoundingClientRect());
        if (r.length < 2) return null;
        return r[1].top >= r[0].bottom ? r[1].top - r[0].bottom : r[1].left - r[0].right;
      });
      if (gap !== null) assert.ok(gap >= TARGET_GAP, 'gap ' + gap);
    });
  });
});

test('UI-R14b the 44 px rule also holds by width: a 1024 or 1100 px window without a coarse pointer', async (t) => {
  const browser = await chromium.launch();
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['p'] }) });
  daemon.state.decisions = [DECISION];
  t.after(async () => { await browser.close(); daemon.close(); });
  await t.test('decisions: task id links, buttons and fields', async () => {
    await H.withPage(browser, daemon.base, { ready: '#dlog-body .drow', hash: '#decisions', ...TABLET }, async ({ page }) => {
      assert.ok(await count(page, '.drow a') > 0, 'the fixture has decision cards with task links');
      assert.deepStrictEqual(await small(page, '.drow a, .dchip, .dmore'), []);
    });
  });
  await t.test('task page: Back', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#task/fanin-cutover-2', ready: '#taskpage[data-ready]', ...TABLET }, async ({ page }) => {
      assert.deepStrictEqual(await small(page, '.tp-back, #taskpage summary'), []);
    });
  });
  await t.test('pipeline: the links of the queued and done rails (UI-R41)', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline', ready: '#pipe[data-ready]', ...NARROW_DESKTOP }, async ({ page }) => {
      assert.ok(await count(page, '.rail-go') > 0, 'the fixture has rail links');
      assert.deepStrictEqual(await small(page, '.rail-go, .rail-next'), []);
    });
  });
  await t.test('review: radio inputs of question options', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#needs', ready: '#review .rcard', ...TABLET }, async ({ page }) => {
      assert.deepStrictEqual(await small(page, '.review button, .review label.opt.radio input'), []);
    });
  });
});

test('UI-R14b the Review all link on Now is 44 px high', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  await H.withPage(browser, FIXTURE_UI, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
    assert.ok(await count(page, '.now-review') > 0, 'the fixture has a review link');
    assert.deepStrictEqual(await small(page, '.now-review'), []);
  });
});

test('UI-R14b on a short phone screen the keyboard hints are gone and header and tab bar are compact', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  await H.withPage(browser, FIXTURE_UI, { hash: '#needs', ready: '#review .rcard', ...SHORT }, async ({ page }) => {
    const hints = await page.evaluate(() => [...document.querySelectorAll('kbd')].filter((k) => k.getClientRects().length).length);
    assert.strictEqual(hints, 0, 'no visible keyboard hint');
    const box = await page.evaluate(() => ({ header: document.querySelector('header').getBoundingClientRect().height, tabs: document.querySelector('.tabbar').getBoundingClientRect().height }));
    assert.ok(box.header <= MIN_TARGET, 'header ' + box.header);
    assert.ok(box.tabs < MAIN_TARGET, 'tab bar ' + box.tabs);
    assert.deepStrictEqual(await small(page, '.tab, .review .rfoot button'), []);
    const lines = await page.evaluate(() => { const f = document.querySelector('.review .rfoot'); return f.getBoundingClientRect().height; });
    assert.ok(lines <= 2 * MAIN_TARGET, 'review footer on one line, height ' + lines);
  });
  await H.withPage(browser, FIXTURE_UI, { hash: '#needs', ready: '#review .rcard', ...DESKTOP }, async ({ page }) => {
    assert.ok(await page.evaluate(() => [...document.querySelectorAll('kbd')].some((k) => k.getClientRects().length)), 'a desktop keeps its hints');
  });
});
