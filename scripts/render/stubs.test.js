'use strict';
// SCENARIOS UI-R12: empty pipeline columns collapse to stubs, the graph is never zoomed, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
// NARROW is the narrowest window with the pipeline graph (UI-R18); below it the cards replace the graph.
const NARROW = { width: 1100, height: 768 };
const WIDE = { width: 1440, height: 900 };
const READY = '#pipe[data-ready]';
const STUB_COLS = ['Needs you', 'Merging'];

// sparse has no owner-stage and no merging task: two stub columns.
const sparse = () => H.snapshotOf({
  tasks: [H.task('q', 'p', 'queued', { created_at: at(1) }), H.task('r', 'p', 'running', { created_at: at(2) }),
    H.task('g', 'p', 'gating', { after: ['r'], created_at: at(3) })],
  board: [{ ...H.emptyBoard('p'), done: { count: 2, newest: [{ id: 'd1', title: 'd1', state: 'done' }, { id: 'd2', title: 'd2', state: 'done' }] } }],
});

// full uses every column.
const full = () => {
  const s = sparse();
  s.tasks.push(H.task('o', 'p', 'needs_owner', { created_at: at(4) }), H.task('m', 'p', 'post_merge', { created_at: at(5) }));
  return s;
};

const pipeBox = (page) => page.locator('#pipe').evaluate((e) => ({ scroll: e.scrollWidth, client: e.clientWidth }));

test('UI-R12 empty columns collapse to stubs', async (t) => {
  const live = { snap: sparse };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (viewport, fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: READY, viewport }, fn);
  const feed = async (page, snapFn) => {
    live.snap = snapFn;
    await page.evaluate(async () => (await import('/app.js')).refresh());
  };

  await t.test('narrow window, two empty columns: the graph fits without scrolling and is not zoomed', async () => {
    live.snap = sparse;
    await open(NARROW, async ({ page, errors }) => {
      const box = await pipeBox(page);
      assert.ok(box.scroll <= box.client, `scrollWidth ${box.scroll} > clientWidth ${box.client}`);
      assert.strictEqual(await page.locator('.canvas').evaluate((e) => getComputedStyle(e).width), '942px');
      const zoomed = await page.locator('.node .ti').first().evaluate((e) => {
        const out = [];
        for (let n = e; n; n = n.parentElement) if (getComputedStyle(n).transform !== 'none') out.push(n.className);
        return out;
      });
      assert.deepStrictEqual(zoomed, [], 'no ancestor of a node title is transformed');
      const ti = page.locator('.node .ti').first();
      assert.strictEqual(await ti.evaluate((e) => getComputedStyle(e).fontSize), '12px');
      assert.strictEqual(await ti.evaluate((e) => e.getBoundingClientRect().width === e.offsetWidth), true, 'rendered at its CSS size');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('wide window: stub heads carry the class and edges end on their nodes', async () => {
    live.snap = sparse;
    await open(WIDE, async ({ page }) => {
      const heads = await page.locator('.colhead > div').evaluateAll((ds) => ds.map((d) => ({
        name: d.firstChild.textContent, stub: d.classList.contains('stub'), title: d.title, count: d.querySelector('.c').offsetParent !== null,
        mode: getComputedStyle(d).writingMode })));
      assert.deepStrictEqual(heads.filter((h) => h.stub).map((h) => h.name), STUB_COLS);
      for (const h of heads.filter((x) => x.stub)) {
        assert.strictEqual(h.title, h.name + ': empty');
        assert.strictEqual(h.count, false, h.name + ' hides its zero count');
        assert.strictEqual(h.mode, 'vertical-rl');
      }
      await page.waitForSelector('path.edge[data-from="g"][data-to="r"]', { state: 'attached' });
      const hit = await page.evaluate(() => {
        const p = document.querySelector('path.edge[data-from="g"][data-to="r"]');
        const end = p.getPointAtLength(p.getTotalLength());
        const n = document.querySelector('.node[data-id="r"]');
        return { x: end.x, y: end.y, l: n.offsetLeft, t: n.offsetTop, r: n.offsetLeft + n.offsetWidth, b: n.offsetTop + n.offsetHeight };
      });
      assert.ok(hit.x >= hit.l && hit.x <= hit.r && hit.y >= hit.t && hit.y <= hit.b, 'edge end inside r: ' + JSON.stringify(hit));
    });
  });

  await t.test('narrow window, every column used: the graph scrolls sideways under a visible lane name', async () => {
    live.snap = full;
    await open(NARROW, async ({ page }) => {
      const box = await pipeBox(page);
      assert.ok(box.scroll > box.client, `scrollWidth ${box.scroll} <= clientWidth ${box.client}`);
      assert.strictEqual(await page.locator('.colhead .stub').count(), 0);
      await page.locator('#pipe').evaluate((e) => { e.scrollLeft = e.scrollWidth; });
      const name = await page.locator('.lane[data-project="p"] .lanehead h2').boundingBox();
      const pipe = await page.locator('#pipe').boundingBox();
      assert.ok(name.x >= 0 && name.x >= pipe.x, `lane name at ${name.x}`);
    });
  });

  await t.test('a stub that gets its first node expands; the selected node stays selected and in view', async () => {
    live.snap = sparse;
    await open(NARROW, async ({ page }) => {
      await page.locator('.node[data-id="g"]').click();
      await page.waitForSelector('#drawer');
      const before = await page.locator('.node[data-id="g"]').evaluate((e) => e.offsetLeft);
      await feed(page, full);
      await page.waitForFunction(() => document.querySelectorAll('.colhead .stub').length === 0);
      await page.waitForSelector(READY);
      const g = page.locator('.node[data-id="g"]');
      assert.strictEqual(await g.evaluate((e) => e.offsetLeft) - before, 158, 'g moves right by the expanded owner column');
      assert.match(await g.getAttribute('class'), /\bsel\b/);
      const nb = await g.boundingBox();
      const db = await page.locator('#drawer').boundingBox();
      assert.ok(nb.x >= 0 && nb.x + nb.width <= db.x, `g ${nb.x}..${nb.x + nb.width} is left of the drawer at ${db.x}`);
    });
  });
});
