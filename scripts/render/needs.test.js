'use strict';
// SCENARIOS UI-R13: one owner view. The counter, the card order of Now and the review pass come from one function;
// the old desktop routes land on the pipeline.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const gate = { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' };

function snapshotOf() {
  return H.snapshotOf({
    projects: ['p', 'z'],
    tasks: [H.task('ask', 'p', 'needs_owner', { created_at: at(1) }), H.task('rdy', 'p', 'gating', { pr: 7, gate_verdict: gate, created_at: at(2) }),
      H.task('bad', 'p', 'failed', { created_at: at(3) })],
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'bad', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 2, color: 'blue' }, { name: 'z', max_parallel: 1, paused: true, color: 'red' }],
    questions: [H.question('q1', 'ask', { question: 'Which?', asked_at: at(1) })],
    board: [H.emptyBoard('p')],
  });
}

test('UI-R13 one owner view', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const phone = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };

  await t.test('the counter, the Now cards and the review pass list the same items in the same order', async () => {
    const d = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    const p = await H.openPage(browser, daemon.base, { hash: '#now', ready: '.now', ...phone });
    try {
      const counter = await d.page.locator('#needs-btn .count').innerText();
      const keys = await p.page.evaluate(() => needsItems(snap).map((i) => i.key));
      assert.strictEqual(Number(counter), keys.length);
      assert.strictEqual(await p.page.locator('#needs-tab .count').innerText(), counter);
      assert.strictEqual(await p.page.locator('#now-needs .now-row').count(), keys.length);
      await H.openNeeds(d.page);
      assert.strictEqual(await d.page.locator('#review .pos').innerText(), `1 of ${keys.length}`);
      const seen = [];
      for (let i = 0; i < keys.length; i++) {
        seen.push(await d.page.locator('#review .rcard').getAttribute('data-key'));
        await d.page.keyboard.press('j');
      }
      assert.deepStrictEqual(seen, keys);
    } finally { await d.context.close(); await p.context.close(); }
  });

  await t.test('on the desktop #inbox and #board redirect and #now shows the pipeline', async () => {
    for (const hash of ['#inbox', '#board', '#now']) {
      const { context, page } = await H.openPage(browser, daemon.base, { hash, ready: '#main' });
      try {
        await page.locator('#pipe[data-ready]').waitFor();
        if (hash !== '#now') assert.strictEqual(await page.evaluate(() => location.hash), '#pipeline', hash);
      } finally { await context.close(); }
    }
  });

  await t.test('the desktop nav has Pipeline, Decisions, Hosts and Needs you, no Inbox or Board', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    try {
      const nav = await page.locator('header nav a').evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => n.textContent.trim().replace(/\s+\d+$/, '')));
      assert.deepStrictEqual(nav, ['Pipeline', 'Decisions', 'Hosts', 'Needs you']);
    } finally { await context.close(); }
  });
});
