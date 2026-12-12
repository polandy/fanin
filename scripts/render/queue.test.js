'use strict';
// SCENARIOS UI-R23: the open queue of a lane is a block of compact rows grouped by waiting cause, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const WIDE = { width: 1440, height: 900 };
// NARROW is the narrowest window with the desktop pipeline (PHONE_MAX_W + 1); 1024 px shows the tablet split instead.
const NARROW = { width: 1100, height: 768 };
const READY = '#pipe[data-ready]';
const MAX_DOC_H = 2400;
const PROJECT = 'harbor';

const large = H.largeSnapshot;
const five = () => H.snapshotOf({ tasks: [...Array.from({ length: 5 }, (_, i) => H.task('q' + i, 'p', 'queued', { created_at: H.at(i) })),
  H.task('r', 'p', 'running', { created_at: H.at(9) })] });

// openQueue opens the queued fold of PROJECT and waits for the new render.
async function openQueue(page) {
  await page.locator('.queued-fold[data-fold="' + PROJECT + '"]').click();
  await page.waitForSelector('.qrow');
  await page.waitForSelector(READY);
}

const docHeight = (page) => page.evaluate(() => document.documentElement.scrollHeight);

// edgeEnds is the start and end point of every drawn edge, in canvas coordinates.
const edgeEnds = (page) => page.locator('svg.edges path.edge').evaluateAll((ps) => ps.map((p) => {
  const n = p.getAttribute('d').match(/-?[\d.]+/g).map(Number);
  return { from: p.dataset.from, to: p.dataset.to, start: [n[0], n[1]], end: [n[n.length - 2], n[n.length - 1]] };
}));

const blockBox = (page) => page.locator('.qblock').evaluate((b) => ({ x: b.offsetLeft, y: b.offsetTop, w: b.offsetWidth, h: b.offsetHeight }));
const inside = (p, b) => p[0] >= b.x && p[0] <= b.x + b.w && p[1] >= b.y && p[1] <= b.y + b.h;

test('UI-R23 the open queue is grouped compact rows', async (t) => {
  const live = { snap: large };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (viewport, fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: READY, viewport }, fn);
  const queued = large().tasks.filter((x) => x.project === PROJECT && x.stage === 'queued');

  await t.test('1440x900: the open queue of the large fixture stays under 2400 px, one row per task, no edge into the block', async () => {
    live.snap = large;
    await open(WIDE, async ({ page, errors }) => {
      const before = await docHeight(page);
      await openQueue(page);
      const after = await docHeight(page);
      t.diagnostic(`document height ${before} px folded, ${after} px with the open queue`);
      assert.ok(after < MAX_DOC_H, `document is ${after} px high`);
      assert.ok(queued.length >= 60);
      assert.strictEqual(await page.locator('.qrow').count(), queued.length);
      assert.strictEqual(await page.locator('.qblock .node').count(), 0, 'no full node in the block');
      const fold = page.locator('.queued-fold[data-fold="' + PROJECT + '"]');
      assert.strictEqual(await fold.getAttribute('aria-expanded'), 'true');
      const heads = await page.locator('.qhead').allTextContents();
      assert.deepStrictEqual(heads.map((h) => h.split(' · ')[0]), ['Ready', 'In chains']);
      const box = await blockBox(page);
      const ids = new Set(queued.map((x) => x.id));
      for (const e of await edgeEnds(page)) {
        assert.ok(!ids.has(e.from) && !ids.has(e.to), `edge ${e.from} -> ${e.to} touches a compact row`);
        assert.ok(!inside(e.start, box) && !inside(e.end, box), `edge ${e.from} -> ${e.to} ends inside the queue block`);
      }
      const rowH = await page.locator('.qrow').first().evaluate((r) => r.offsetHeight);
      assert.strictEqual(rowH, 28);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1440x900: selecting a row marks it, opens the drawer and draws its edges', async () => {
    live.snap = large;
    await open(WIDE, async ({ page, errors }) => {
      await openQueue(page);
      const chained = queued.find((x) => x.after.length && x.after.some((a) => queued.some((q) => q.id === a)));
      const row = page.locator('.qrow[data-id="' + chained.id + '"]');
      await row.click();
      await page.waitForSelector('#drawer[open]');
      assert.match(await row.getAttribute('class'), /\bsel\b/);
      const mine = (await edgeEnds(page)).filter((e) => e.from === chained.id || e.to === chained.id);
      assert.ok(mine.some((e) => e.from === chained.id && chained.after.includes(e.to)), 'the edge to its predecessor is drawn');
      const others = (await edgeEnds(page)).filter((e) => e.from !== chained.id && e.to !== chained.id);
      const ids = new Set(queued.map((x) => x.id));
      assert.ok(others.every((e) => !ids.has(e.from) && !ids.has(e.to)), 'no other compact row gets an edge');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1100x768: two columns and no horizontal overflow of the lane', async () => {
    live.snap = large;
    await open(NARROW, async ({ page, errors }) => {
      await openQueue(page);
      const lefts = await page.locator('.qrow').evaluateAll((rs) => [...new Set(rs.map((r) => r.offsetLeft))]);
      assert.strictEqual(lefts.length, 2, `columns at ${lefts.join(', ')}`);
      const box = await blockBox(page);
      const pipe = await page.locator('#pipe').evaluate((p) => ({ client: p.clientWidth, scroll: p.scrollWidth }));
      assert.ok(box.x + box.w <= pipe.client, `the block ends at ${box.x + box.w}, the pipe shows ${pipe.client}`);
      const lane = await page.locator('.lane[data-project="' + PROJECT + '"]').evaluate((l) => ({ client: l.clientWidth, scroll: l.scrollWidth }));
      assert.ok(lane.scroll <= lane.client, `lane scrollWidth ${lane.scroll} > clientWidth ${lane.client}`);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1440x900: five queued tasks keep their full nodes', async () => {
    live.snap = five;
    await open(WIDE, async ({ page, errors }) => {
      assert.strictEqual(await page.locator('.qrow').count(), 0);
      assert.strictEqual(await page.locator('.queued-fold').count(), 0);
      assert.strictEqual(await page.locator('.node[data-id^="q"]').count(), 5);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('keyboard: Tab from the fold reaches the first row of the first group; rows follow group, column, row', async () => {
    live.snap = large;
    await open(WIDE, async ({ page }) => {
      await openQueue(page);
      await page.locator('.queued-fold[data-fold="' + PROJECT + '"]').focus();
      await page.keyboard.press('Tab');
      const focused = await page.evaluate(() => document.activeElement.dataset.id);
      const rows = await page.locator('.qblock .qrow').evaluateAll((rs) => rs.map((r) => ({ id: r.dataset.id, g: r.dataset.group, x: r.offsetLeft, y: r.offsetTop })));
      assert.strictEqual(focused, rows[0].id);
      const groups = [...new Set(rows.map((r) => r.g))];
      const sorted = [...rows].sort((a, b) => groups.indexOf(a.g) - groups.indexOf(b.g) || a.x - b.x || a.y - b.y);
      assert.deepStrictEqual(rows.map((r) => r.id), sorted.map((r) => r.id));
    });
  });
});
