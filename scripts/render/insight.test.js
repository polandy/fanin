'use strict';
// SCENARIOS UI-R19: the insight strip above the desktop pipeline, against the render fixture and a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const WIDE = { width: 1440, height: 900 };
const NARROW = { width: 1100, height: 768 };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const PIPE = { hash: '#pipeline', ready: '#pipe[data-ready]' };
const KEYS = ['needs', 'watch', 'running', 'gate', 'merged'];

const stripNumbers = (page) => page.locator('.insight .ins[data-key]').evaluateAll((ns, keys) =>
  Object.fromEntries(ns.filter((n) => keys.includes(n.dataset.key)).map((n) => [n.dataset.key, n.querySelector('b').textContent])), KEYS);
const box = (page, sel) => page.locator(sel).evaluate((n) => {
  const r = n.getBoundingClientRect();
  return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, h: r.height, sw: n.scrollWidth, cw: n.clientWidth };
});
const inViewport = (b, vp) => b.top >= 0 && b.left >= 0 && b.bottom <= vp.height && b.right <= vp.width;

// full sets the projects of snap at their PR limit.
const full = (snap, names) => {
  snap.project_info = snap.project_info.map((p) => (names.includes(p.name) ? { ...p, active_prs: 4, max_active_prs: 4 } : { ...p, active_prs: 0, max_active_prs: 4 }));
  return snap;
};

// A queued task waits on a failed one: it is being fixed and, being queued, has no card on the board.
function foldedSnapshot(extra = []) {
  const tasks = [H.task('bad', 'p', 'failed', { created_at: H.at(0) }), H.task('dead', 'p', 'queued', { after: ['bad'], created_at: H.at(1) })];
  for (let i = 0; i < 6; i++) tasks.push(H.task('q' + i, 'p', 'queued', { created_at: H.at(2 + i) }));
  tasks.push(H.task('run', 'p', 'running', { created_at: H.at(9) }), ...extra);
  return H.snapshotOf({ tasks, merged_today: [{ id: 'm1', project: 'p', title: 'Shipped one', merged_at: H.at(10) }] });
}

test('UI-R19 the insight strip against the render fixture', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('1440x900: one row of 40-52 px with the numbers of the phone tiles', async () => {
    const tiles = await H.withPage(browser, FIXTURE_UI, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
      assert.strictEqual(await page.locator('.insight').count(), 0, 'the phone keeps its tiles');
      return page.locator('.now-tile').evaluateAll((ns) => Object.fromEntries(ns.map((n) => [n.dataset.section, n.querySelector('b').textContent])));
    });
    await H.withPage(browser, FIXTURE_UI, { ...PIPE, viewport: WIDE }, async ({ page, errors }) => {
      const b = await box(page, '.insight');
      assert.ok(b.h >= 40 && b.h <= 52, 'strip height ' + b.h);
      const { queued, ...counted } = tiles;
      assert.ok(queued !== undefined, 'the phone has a Queued tile; the strip leaves the queue to the rails');
      assert.deepStrictEqual(await stripNumbers(page), counted);
      assert.ok(Number(tiles.needs) > 0 && Number(tiles.running) > 0, 'the fixture has owner and running work');
      const pipe = await box(page, '#pipe');
      assert.ok(b.bottom <= pipe.top, 'the strip sits above the canvas');
      assert.deepStrictEqual(await page.locator('.insight .ins').evaluateAll((ns) => ns.map((n) => n.dataset.key)).then((k) => k.slice(0, 5)), KEYS);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1440x900: need you opens the review, running selects a visible node', async () => {
    await H.withPage(browser, FIXTURE_UI, { ...PIPE, viewport: WIDE }, async ({ page }) => {
      const needs = page.locator('.insight .ins[data-key="needs"]');
      assert.match(await needs.getAttribute('aria-label'), /^\d+ need you\. Open the review$/);
      await needs.click();
      await page.locator('#review .rcard').waitFor();
      assert.strictEqual(await page.evaluate(() => location.hash), '#needs');
    });
    await H.withPage(browser, FIXTURE_UI, { ...PIPE, viewport: WIDE }, async ({ page }) => {
      await page.locator('.insight .ins[data-key="running"]').click();
      const sel = page.locator('#pipe .node.sel');
      await sel.waitFor();
      assert.ok(inViewport(await box(page, '#pipe .node.sel'), WIDE), 'the selected node is in the viewport');
      assert.strictEqual(await page.locator('#pipe .node.sel .pill').innerText().then((s) => s.toLowerCase()), 'running');
    });
  });

  await t.test('1100x768: one row, no horizontal overflow', async () => {
    await H.withPage(browser, FIXTURE_UI, { ...PIPE, viewport: NARROW }, async ({ page }) => {
      const b = await box(page, '.insight');
      assert.ok(b.h <= 52, 'strip height ' + b.h);
      assert.ok(b.sw <= b.cw, `scrollWidth ${b.sw} > clientWidth ${b.cw}`);
    });
  });
});

test('UI-R19 the insight strip against a stub daemon', async (t) => {
  const live = { snap: () => foldedSnapshot() };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desktop = (fn, viewport = WIDE) => H.withPage(browser, daemon.base, { ...PIPE, viewport }, fn);

  await t.test('no project is full: no PR limit item; a zero item stays, muted', async () => {
    await desktop(async ({ page }) => {
      assert.strictEqual(await page.locator('.insight .ins[data-key^="prs"]').count(), 0);
      const merged = page.locator('.insight .ins[data-key="merged"]');
      assert.match(await merged.getAttribute('title'), /Shipped one/);
      assert.strictEqual(await page.locator('.insight .ins[data-key="needs"] b').innerText(), '1');
    });
    live.snap = () => H.snapshotOf({ tasks: [H.task('q', 'p', 'queued')] });
    try {
      await desktop(async ({ page }) => {
        const zero = page.locator('.insight .ins[data-key="running"]');
        assert.strictEqual(await zero.locator('b').innerText(), '0');
        assert.ok(await zero.evaluate((n) => n.classList.contains('zero')), 'a zero item is muted');
      });
    } finally { live.snap = () => foldedSnapshot(); }
  });

  await t.test('a full project shows as "PR limit: <project> a/m" and scrolls to its lane', async () => {
    const names = ['p0', 'p1', 'p2', 'p3', 'p4', 'p5', 'p6', 'p7'];
    live.snap = () => full(H.snapshotOf({ projects: names, tasks: names.map((p, i) => H.task('r' + i, p, 'running')) }), ['p7']);
    try {
      await desktop(async ({ page }) => {
        const prs = page.locator('.insight .ins[data-key^="prs:"]');
        assert.strictEqual(await prs.count(), 1);
        assert.strictEqual((await prs.innerText()).replace(/\s+/g, ' ').trim(), 'PR limit: p7 4/4');
        await prs.click();
        assert.ok(inViewport(await box(page, '.lane[data-project="p7"] .lanehead'), WIDE), 'the lane is scrolled into view');
      }, { width: 1440, height: 400 });
    } finally { live.snap = () => foldedSnapshot(); }
  });

  await t.test('being fixed selects a task without a card in the inspector', async () => {
    await desktop(async ({ page }) => {
      assert.strictEqual(await page.locator('#pipe .node[data-id="dead"]').count(), 0, 'a queued task has no card');
      await page.locator('.insight .ins[data-key="watch"]').click();
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Task dead');
      assert.ok(inViewport(await box(page, '#drawer #drawer-title'), WIDE));
    });
  });

  await t.test('focus on a strip button survives a live re-render', async () => {
    await desktop(async ({ page }) => {
      await page.locator('.insight .ins[data-key="running"]').focus();
      live.snap = () => foldedSnapshot([H.task('run2', 'p', 'running', { created_at: H.at(11) })]);
      await page.evaluate(async () => (await import('./app.js')).refresh());
      await page.locator('.insight .ins[data-key="running"] b', { hasText: '2' }).waitFor();
      assert.strictEqual(await page.evaluate(() => document.activeElement.dataset.key), 'running');
    });
    live.snap = () => foldedSnapshot();
  });

  await t.test('1100x768: many full projects collapse into one item and stay on one row', async () => {
    const names = ['a-very-long-project-name-one', 'another-long-project-name-two', 'third-long-project-name-three', 'fourth-project', 'fifth-project'];
    live.snap = () => full(H.snapshotOf({ projects: names, tasks: names.map((p, i) => H.task('r' + i, p, 'running')) }), names);
    try {
      await desktop(async ({ page }) => {
        const b = await box(page, '.insight');
        assert.ok(b.h <= 52, 'strip height ' + b.h);
        assert.ok(b.sw <= b.cw, `scrollWidth ${b.sw} > clientWidth ${b.cw}`);
        assert.strictEqual((await page.locator('.insight .ins[data-key="prs-all"]').innerText()).replace(/\s+/g, ' ').trim(), 'PR limit: 5 projects');
      }, NARROW);
      await desktop(async ({ page }) => {
        assert.strictEqual(await page.locator('.insight .ins[data-key^="prs:"]').count(), 3, 'at most three projects by name');
        assert.strictEqual((await page.locator('.insight .ins[data-key="prs-more"]').innerText()).trim(), '+2 more');
      }, { width: 2400, height: 900 });
    } finally { live.snap = () => foldedSnapshot(); }
  });

  await t.test('390x844: no strip', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      assert.strictEqual(await page.locator('.insight').count(), 0);
    });
  });
});
