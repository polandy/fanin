'use strict';
// SCENARIOS UI-R59: the deploy status view, read-only: deployed vs main, CI of main, last deploy, drain state, pending merges.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const { at } = H;
const MAIN = 'a81c05e9d3120b77';
const OLD = '3f9a1c2d04b7';
const main = (over = {}) => ({ status: 200, body: { project: 'fanin', head: MAIN, title: 'feat: x', ci: 'green', failing: [], deployed: MAIN.slice(0, 12), behind: false, ...over } });
const deployBlock = (over = {}) => ({ running: MAIN.slice(0, 12), merged: MAIN, deployed: MAIN.slice(0, 12), deployed_at: new Date(Date.now() - 5 * 3600e3).toISOString(), behind: false, pending: [], ...over });
const TITLE = 'feat(ui): the queue has a batch bar';
const LONG_TITLE = 'fix(sched): a very long task title that has to wrap on a phone and_an_unbroken_word_' + 'x'.repeat(80);
const behind = { running: OLD, deployed: OLD, behind: true, pending: [
  { task: 'fanin-1138', title: TITLE, commit: MAIN, live_runs: ['r1'] },
  { task: 'fanin-1131-with-a-rather-long-task-identifier-that-has-to-wrap', title: LONG_TITLE, commit: '7be2f0a91c44', live_runs: [] },
  { task: 'fanin-1127', title: '', commit: '1d0e66b8a2f0', live_runs: [] }] };
const snapWith = (deploy, drain = {}) => () => H.snapshotOf({ projects: ['p'], tasks: [H.task('fanin-1138', 'p', 'done')], deploy, drain: { draining: false, verifying: [], ...drain } });

async function view(browser, { snapshot, deployMain }, opts, fn) {
  const daemon = await H.startDaemon({ snapshot, deployMain });
  try { await H.withPage(browser, daemon.base, { hash: '#deploy', ready: '#main .deploy-view .deploy-row', ...opts }, (h) => fn({ ...h, daemon })); } finally { daemon.close(); }
}
const rows = (page) => page.evaluate(() => Object.fromEntries([...document.querySelectorAll('#main .deploy-row')].map((r) => [r.dataset.row, { text: r.innerText.replace(/\s+/g, ' ').trim(), state: (r.querySelector('[data-state]') || {}).dataset && r.querySelector('[data-state]').dataset.state }])));

test('UI-R59 deploy status view', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('deployed equals main: up to date, green, empty list, no deploy button', async () => {
    await view(browser, { snapshot: snapWith(deployBlock()), deployMain: () => main() }, {}, async ({ page }) => {
      const r = await rows(page);
      assert.match(r.main.text, /a81c05e9d312/);
      assert.strictEqual(r.main.state, 'current');
      assert.strictEqual(r.ci.state, 'green');
      assert.match(r['deployed-at'].text, /5 h ago/);
      assert.match(r.drain.text, /Not draining/);
      assert.strictEqual(await page.locator('#main .deploy-pending li').count(), 0);
      assert.match(await page.locator('#main .deploy-pending').innerText(), /Nothing waits for a deploy/);
      assert.strictEqual(await page.locator('#main button').count(), 0, 'read-only: no button');
    });
  });

  await t.test('deployed behind main: behind chip and the merged-not-deployed list with task links', async () => {
    await view(browser, { snapshot: snapWith(deployBlock(behind)), deployMain: () => main({ deployed: OLD, behind: true }) }, {}, async ({ page }) => {
      const r = await rows(page);
      assert.strictEqual(r.main.state, 'behind');
      assert.match(r.main.text, /3 merges behind/);
      assert.deepStrictEqual(await page.locator('#main .deploy-pending li a').evaluateAll((a) => a.map((x) => x.getAttribute('href'))),
        ['#task/fanin-1138', '#task/fanin-1131-with-a-rather-long-task-identifier-that-has-to-wrap', '#task/fanin-1127']);
      assert.match(await page.locator('#main .deploy-pending li').first().innerText(), /a81c05e9d312.*1 live run/s);
    });
  });

  await t.test('each pending row shows its task title after the link, an empty title adds nothing', async () => {
    for (const viewport of O.VIEWPORTS) {
      await view(browser, { snapshot: snapWith(deployBlock(behind)), deployMain: () => main({ deployed: OLD, behind: true }) },
        { viewport, hasTouch: viewport.width < 700, isMobile: viewport.width < 700 }, async ({ page }) => {
          const items = page.locator('#main .deploy-pending li');
          for (const [i, title] of [TITLE, LONG_TITLE].entries()) {
            const el = items.nth(i).locator('a + .deploy-title');
            assert.strictEqual(await el.innerText(), title);
            assert.strictEqual(await el.isVisible(), true);
          }
          assert.strictEqual(await items.nth(2).locator('.deploy-title').count(), 0);
          if (viewport.width < 700) {
            const [long, short] = await Promise.all([1, 0].map((i) => items.nth(i).locator('.deploy-title').evaluate((n) => n.getBoundingClientRect().height)));
            assert.ok(long > short * 1.5, `the long title wraps at ${viewport.width}px: ${long} vs ${short}`);
          }
          await O.assertNoSidewaysScroll(page, `#deploy titles at ${viewport.width}px`);
        });
    }
  });

  await t.test('red main: names the failing checks', async () => {
    await view(browser, { snapshot: snapWith(deployBlock(behind)), deployMain: () => main({ ci: 'red', failing: ['go test', 'render'], behind: true, deployed: OLD }) }, {}, async ({ page }) => {
      const r = await rows(page);
      assert.strictEqual(r.ci.state, 'red');
      assert.match(r.ci.text, /go test, render/);
    });
  });

  await t.test('drain: draining with work in flight, then ready', async () => {
    const until = at(3600);
    await view(browser, { snapshot: snapWith(deployBlock(), { draining: true, verifying: ['r9'], deploy: { since: at(-60), until } }), deployMain: () => main() }, {}, async ({ page }) => {
      const r = await rows(page);
      assert.strictEqual(r.drain.state, 'draining');
      assert.match(r.drain.text, /waiting on 1 in flight/);
    });
    await view(browser, { snapshot: snapWith(deployBlock(), { draining: true, verifying: [], deploy: { since: at(-60), until } }), deployMain: () => main() }, {}, async ({ page }) => {
      assert.strictEqual((await rows(page)).drain.state, 'ready');
    });
  });

  await t.test('an unreadable forge says so and does not show a verdict; self-deploy off says so', async () => {
    await view(browser, { snapshot: snapWith(deployBlock()), deployMain: () => ({ status: 502, body: { error: { code: 'delivery_failed', message: 'forge down' } } }) }, {}, async ({ page }) => {
      const r = await rows(page);
      assert.strictEqual(r.ci.state, 'unknown');
      assert.match(r.ci.text, /forge down/);
    });
    const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['p'] }) });
    try {
      await H.withPage(browser, daemon.base, { hash: '#deploy', ready: '#main .deploy-view' }, async ({ page }) => {
        const text = await page.locator('#main .deploy-view').innerText();
        assert.ok(text.includes('Self-deploy is off: set self_deploy in fanin.yaml and restart fanind. This view shows nothing until then.'),
          `UI-R59 the off message says restart: ${text}`);
        assert.doesNotMatch(text, /reload it/i, 'UI-R59 the off message says restart');
      });
    } finally { daemon.close(); }
  });

  await t.test('no sideways scroll at 360, 390 and 1194 px', async () => {
    for (const viewport of O.VIEWPORTS) {
      await view(browser, { snapshot: snapWith(deployBlock(behind), { draining: true, verifying: ['r9'], deploy: { since: at(-60), until: at(3600) } }),
        deployMain: () => main({ ci: 'red', failing: ['a-very-long-check-name-that-has-to-wrap-on-a-phone', 'render'], deployed: OLD, behind: true, title: 'feat(ui): a very long commit headline that has to wrap' }) },
      { viewport, hasTouch: viewport.width < 700, isMobile: viewport.width < 700 }, async ({ page }) => {
        await page.waitForLoadState('networkidle');
        await O.assertNoSidewaysScroll(page, `#deploy at ${viewport.width}px`);
      });
    }
  });
});
