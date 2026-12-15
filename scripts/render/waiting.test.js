'use strict';
// SCENARIOS UI-R15: a waiting task shows its reason in the detail, the queued rail names the next task; the project says why nothing starts.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const PR_TEXT = 'waits on open PR #159 of p-206: one open PR per project';
const WHY = '2 ready tasks wait, none starts: ' + PR_TEXT;

function snapshotOf() {
  const queued = (id, extra) => H.task(id, 'p', 'queued', { created_at: H.at(1), ...extra });
  const snap = H.snapshotOf({
    tasks: [
      H.task('p-206', 'p', 'gating', { pr: 159, created_at: H.at(0) }),
      queued('p-1', { waiting: { kind: 'active_pr', short: 'waits on PR #159 of p-206', text: PR_TEXT } }),
      queued('p-2', { after: ['p-1'], waiting: { kind: 'predecessor', root: 'p-1', short: 'after p-1',
        text: 'waits for p-1, which ' + PR_TEXT } }),
      queued('p-3'),
    ],
  });
  snap.project_info[0].why_nothing = WHY;
  return snap;
}

test('UI-R15 a waiting task shows its reason', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page, errors } = await H.openPage(browser, daemon.base,
    { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1280, height: 700 } });
  try {
    // UI-R41: queued tasks are a rail count; the rail names the next task and the reasons of the rest
    const rail = page.locator('.rail-card[data-rail="queued"]');
    assert.strictEqual(await rail.locator('.rail-next').getAttribute('data-id'), 'p-3', 'the next task is the oldest without a reason');
    assert.strictEqual(await page.locator('.node[data-id="p-1"]').count(), 0, 'a queued task has no card');
    assert.strictEqual(await page.locator('.lanehead .why-nothing').innerText(), WHY);

    await rail.locator('.rail-next').click();
    await page.locator('.now.why', { hasText: 'Starts when a worker slot is free' }).waitFor();

    await page.evaluate(() => { location.hash = '#task/p-2'; });
    const why = page.locator('.now.why p.waiting');
    await why.waitFor();
    assert.strictEqual(await why.getAttribute('data-kind'), 'predecessor');
    assert.match(await why.innerText(), /waits for p-1, which waits on open PR #159 of p-206/);
    assert.doesNotMatch(await page.locator('.now.why').innerText(), /next tick/);

    assert.deepStrictEqual(errors, []);
  } finally {
    await context.close();
  }
});
