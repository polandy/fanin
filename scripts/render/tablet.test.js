'use strict';
// SCENARIOS UI-R18: the tablet two-column layout (700 to 1099 px), in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const LIST_W = 360;
const TABLETS = [{ width: 768, height: 1024 }, { width: 820, height: 1180 }, { width: 1024, height: 768 }];
const SCHEMES = { light: 'rgb(250, 250, 250)', dark: 'rgb(20, 22, 26)' };
const run = (task) => ({ id: task + '-r1', task_id: task, number: 1, state: 'running', started_at: at(0) });

// A question, a failed run and two running tasks: Needs you is not empty.
function snapshotOf() {
  return H.snapshotOf({
    projects: ['p'],
    tasks: [H.task('ask', 'p', 'needs_owner', { created_at: at(1) }), H.task('bad', 'p', 'failed', { created_at: at(2) }),
      H.task('run1', 'p', 'running', { created_at: at(3) }), H.task('run2', 'p', 'running', { created_at: at(4) })],
    runs: [run('run1'), run('run2')],
    questions: [H.question('q1', 'ask')],
  });
}

// quiet has nothing for the owner: one running task.
const quiet = () => H.snapshotOf({ projects: ['p'], tasks: [H.task('run1', 'p', 'running')], runs: [run('run1')] });

// layout measures the two columns and the page's sideways scroll.
const layout = (page) => page.evaluate(() => {
  const box = (sel) => {
    const n = document.querySelector(sel);
    if (!n || !n.getClientRects().length) return null;
    const r = n.getBoundingClientRect();
    return { left: r.left, right: r.right, width: r.width, height: r.height };
  };
  return {
    list: box('.split-list'), detail: box('.split-detail'), inner: window.innerWidth,
    scroll: Math.max(document.documentElement.scrollWidth, document.body.scrollWidth),
    bg: getComputedStyle(document.body).backgroundColor,
  };
});

const detailTitle = (page) => page.locator('.split-detail #taskpage[data-ready] .tp-title').innerText();

test('UI-R18 tablet two-column layout', async (t) => {
  const live = { snap: snapshotOf };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (viewport, extra = {}) => H.openPage(browser, daemon.base, { hash: '#now', ready: '.split-detail #taskpage[data-ready]', viewport, ...extra });

  for (const vp of TABLETS) {
    for (const [scheme, bg] of Object.entries(SCHEMES)) {
      await t.test(`${vp.width}x${vp.height} ${scheme}: Now on the left at 360 px, the first Needs-you task on the right, no sideways scroll`, async () => {
        const { context, page, errors } = await open(vp, { colorScheme: scheme });
        try {
          const m = await layout(page);
          assert.ok(m.list && m.detail, 'both columns are visible');
          assert.strictEqual(m.list.width, LIST_W);
          assert.ok(m.detail.left >= m.list.right, 'the detail sits right of the list');
          assert.ok(m.detail.right <= m.inner, `detail right edge ${m.detail.right} > ${m.inner}`);
          assert.ok(m.detail.width >= m.inner - LIST_W - 1, `the detail takes the rest, got ${m.detail.width}`);
          assert.ok(m.scroll <= m.inner, `scrollWidth ${m.scroll} > innerWidth ${m.inner}`);
          assert.strictEqual(m.bg, bg);
          assert.strictEqual(await detailTitle(page), 'Task ask');
          assert.strictEqual(await page.locator('.split-list .now-sec > h2').first().innerText(), 'Needs you');
          assert.strictEqual(await page.locator('#tabbar').isVisible(), true, 'the tab bar stays');
          assert.deepStrictEqual(errors, []);
        } finally { await context.close(); }
      });
    }
  }

  await t.test('1100x800 shows the desktop pipeline', async () => {
    await H.withPage(browser, daemon.base, { ready: '#pipe[data-ready]', viewport: { width: 1100, height: 800 } }, async ({ page }) => {
      assert.strictEqual(await page.locator('#pipe').isVisible(), true);
      assert.strictEqual(await page.locator('.split-list').count(), 0);
      assert.strictEqual(await page.locator('#tabbar').isVisible(), false);
    });
  });

  await t.test('699 px keeps the phone layout: Now alone', async () => {
    await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', viewport: { width: 699, height: 900 } }, async ({ page }) => {
      assert.strictEqual(await page.locator('.split-list').count(), 0);
      assert.strictEqual(await page.locator('#taskpage').count(), 0);
    });
  });

  await t.test('selecting a row updates the right column, the route and the focus; back returns', async () => {
    const { context, page } = await open({ width: 1024, height: 768 });
    try {
      await page.locator('.split-list #now-running .now-row button', { hasText: 'Task run2' }).click();
      await page.waitForFunction(() => location.hash === '#task/run2');
      await page.locator('.split-detail #taskpage[data-ready] .tp-title', { hasText: 'Task run2' }).waitFor();
      assert.strictEqual(await page.locator('.split-list').isVisible(), true, 'the list stays');
      await page.waitForFunction(() => document.activeElement && document.activeElement.matches('.split-detail .tp-title'));
      assert.strictEqual(await page.locator('.split-list .now-row.sel').innerText().then((s) => s.includes('Task run2')), true, 'the row is marked');
      assert.strictEqual(await page.locator('#needs-tab').getAttribute('aria-current'), 'page', 'Now stays the active tab');

      await page.locator('.split-list #now-needs .now-row button', { hasText: 'Task bad' }).click();
      await page.waitForFunction(() => location.hash === '#task/bad');
      await page.locator('.split-detail #taskpage[data-ready] .tp-title', { hasText: 'Task bad' }).waitFor();

      await page.goBack();
      await page.waitForFunction(() => location.hash === '#task/run2');
      await page.locator('.split-detail .tp-title', { hasText: 'Task run2' }).waitFor();
      await page.goBack();
      await page.waitForFunction(() => location.hash === '#now');
      await page.locator('.split-detail .tp-title', { hasText: 'Task ask' }).waitFor();
      assert.strictEqual(await page.locator('.split-list').isVisible(), true);
    } finally { await context.close(); }
  });

  await t.test('a task link opens both columns', async () => {
    await H.withPage(browser, daemon.base, { hash: '#task/run1', ready: '.split-detail #taskpage[data-ready]', viewport: { width: 768, height: 1024 } }, async ({ page }) => {
      assert.strictEqual(await detailTitle(page), 'Task run1');
      assert.strictEqual(await page.locator('.split-list').isVisible(), true);
    });
  });

  await t.test('Projects fills both columns', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', viewport: { width: 1024, height: 768 } }, async ({ page }) => {
      assert.strictEqual(await page.locator('.split-list').count(), 0);
      const w = await page.locator('.mlist').evaluate((n) => n.getBoundingClientRect().width);
      assert.ok(w > LIST_W * 2, 'the project cards are not squeezed into a column, got ' + w);
    });
  });

  await t.test('nothing needs you: the right column is a one-line hint', async () => {
    live.snap = quiet;
    try {
      await H.withPage(browser, daemon.base, { hash: '#now', ready: '.split-detail .split-hint', viewport: { width: 1024, height: 768 } }, async ({ page }) => {
        assert.strictEqual(await page.locator('.split-detail .split-hint').innerText(), 'Nothing needs you. Pick a task on the left.');
        assert.strictEqual(await page.locator('#taskpage').count(), 0);
      });
    } finally { live.snap = snapshotOf; }
  });
});
