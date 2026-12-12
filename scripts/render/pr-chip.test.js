'use strict';
// SCENARIOS UI-30: a task shows its PR as a linked "#<n>" wherever its id shows, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1280, height: 900 };
const EPS = 0.5;
const PR_URL = 'https://forge.test/p/pulls/7';
const HEAD = '0123abc4567def89';

const decision = { id: 'd1', task_id: 'withpr', run_id: 'r-withpr', project: 'p', question: 'Which?', options: [{ label: 'a', description: '' }],
  chosen: 1, why: 'because', state: 'open', decided_at: '2026-11-28T08:10:00Z' };

function snapshotOf() {
  const tasks = [
    H.task('withpr', 'p', 'running', { title: 'has a pr', pr: 7, pr_url: PR_URL, created_at: at(1) }),
    H.task('nopr', 'p', 'running', { title: 'has none', created_at: at(2) }),
    H.task('qpr', 'p', 'queued', { title: 'queued with pr', pr: 8, pr_url: 'https://forge.test/p/pulls/8', created_at: at(3) }),
    H.task('qno', 'p', 'queued', { title: 'queued without', created_at: at(4) }),
    ...[5, 6, 7, 8].map((i) => H.task('qf' + i, 'p', 'queued', { created_at: at(i) })),
  ];
  return H.snapshotOf({ projects: ['p'], tasks, worker_decisions: [decision], hosts: [{ name: 'local', reachable: true, capacity: 2, used: 0 }] });
}

const detail = (id, over) => ({ task: H.task(id, 'p', 'done', { title: 'detail ' + id, prompt: 'x', ...over }), runs: [], events: [] });

const rect = (n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right }; };
const overlap = (a, b) => a.left < b.right - EPS && b.left < a.right - EPS && a.top < b.bottom - EPS && b.top < a.bottom - EPS;

// chip reads the PR chip inside selector: its text and href, or null when there is none.
const chip = (page, sel) => page.locator(sel + ' .prchip').evaluateAll((ns) => ns.map((n) => ({ text: n.textContent, href: n.getAttribute('href'), target: n.getAttribute('target') })));

test('UI-30 every task shows its PR', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.details.withpr = detail('withpr', { state: 'done', pr: 7, pr_url: PR_URL, gate_verdict: { gate: 'github', state: 'green', ready: false, pr: 7, head: HEAD, summary: 'ok', at: '2026-12-05T10:40:00Z' } });
  daemon.state.details.nopr = detail('nopr', {});
  daemon.state.details.fixr = detail('fixr', { title: 'fix red CI on main', fix_origin: { pr: 41, pr_url: 'https://forge.test/p/pulls/41', head: HEAD, detail: 'fixes red main after #41' } });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('desktop board node and queue row link the PR; a task without one shows none', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      assert.deepStrictEqual(await chip(page, '.node[data-id="withpr"]'), [{ text: '#7', href: PR_URL, target: '_blank' }]);
      assert.deepStrictEqual(await chip(page, '.node[data-id="nopr"]'), []);
      await page.locator('.queued-fold[data-fold="p"]').click();
      await page.waitForSelector('.qrow');
      assert.deepStrictEqual((await chip(page, '.qrow[data-id="qpr"]')).map((c) => c.text), ['#8']);
      assert.deepStrictEqual(await chip(page, '.qrow[data-id="qno"]'), []);
    });
  });

  await t.test('task page header: PR number, state and short head; no chip without a PR; fix origin', async () => {
    await H.withPage(browser, daemon.base, { hash: '#task/withpr', ready: '#taskpage[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      assert.deepStrictEqual((await chip(page, '.tp-head')).map((c) => c.text + c.href), ['#7' + PR_URL]);
      assert.strictEqual(await page.locator('.tp-head .pr-state').innerText(), 'open');
      assert.match(await page.locator('.tp-head').innerText(), /0123abc\b/);
    });
    await H.withPage(browser, daemon.base, { hash: '#task/nopr', ready: '#taskpage[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      assert.deepStrictEqual(await chip(page, '.tp-head'), []);
      assert.strictEqual(await page.locator('.tp-head .pr-state').count(), 0);
    });
    await H.withPage(browser, daemon.base, { hash: '#task/fixr', ready: '#taskpage[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      assert.strictEqual(await page.locator('.tp-head .fix-origin').innerText(), 'fixes red main after #41');
      assert.strictEqual(await page.locator('.tp-head .fix-origin a').getAttribute('href'), 'https://forge.test/p/pulls/41');
    });
  });

  await t.test('decision item links the PR of its task', async () => {
    await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '.dcard', viewport: DESKTOP }, async ({ page }) => {
      assert.deepStrictEqual((await chip(page, '.dcard')).map((c) => c.text), ['#7']);
    });
  });

  for (const [name, viewport] of [['phone', PHONE], ['desktop', DESKTOP]]) {
    await t.test(name + ': the chip fits its row without wrapping or overlap', async () => {
      const opts = { hash: '#projects', ready: viewport === PHONE ? '.mrow' : '#pipe[data-ready]', viewport, ...(viewport === PHONE ? { hasTouch: true, isMobile: true } : {}) };
      await H.withPage(browser, daemon.base, opts, async ({ page }) => {
        const row = viewport === PHONE ? '.mrow[data-id="withpr"]' : '.node[data-id="withpr"]';
        const g = await page.locator(row).evaluate((n, rectSrc) => {
          const rect = eval(rectSrc);
          const c = n.querySelector('.prchip');
          const range = document.createRange();
          range.selectNodeContents(c);
          return { row: rect(n), chip: rect(c), lines: range.getClientRects().length, pill: rect(n.querySelector('.pill')), title: rect(n.querySelector('.mt, .ti')) };
        }, rect.toString());
        assert.ok(g.chip.left >= g.row.left - EPS && g.chip.right <= g.row.right + EPS, 'the chip stays inside the row');
        assert.strictEqual(g.lines, 1, 'the chip does not wrap');
        assert.ok(!overlap(g.chip, g.pill), 'the chip overlaps no pill');
        assert.ok(!overlap(g.chip, g.title), 'the chip overlaps no title');
        const over = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        assert.ok(over <= 0, 'no horizontal overflow, got ' + over);
      });
    });
  }
});
