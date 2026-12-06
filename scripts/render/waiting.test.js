'use strict';
// SCENARIOS UI-R15: a waiting task shows its reason in the row and in the detail; the project says why nothing starts.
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
    const sub = (id) => page.locator(`.node[data-id="${id}"] .sub`).innerText();
    assert.strictEqual(await sub('p-1'), 'waits on PR #159 of p-206');
    assert.strictEqual(await sub('p-2'), 'after p-1');
    assert.strictEqual(await sub('p-3'), 'starts when a worker slot is free', 'no reason, so the slot sentence');
    assert.strictEqual(await page.locator('.lanehead .why-nothing').innerText(), WHY);

    await page.evaluate(() => document.querySelector('.node[data-id="p-2"]').click());
    const why = page.locator('.now.why p.waiting');
    await why.waitFor();
    assert.strictEqual(await why.getAttribute('data-kind'), 'predecessor');
    assert.match(await why.innerText(), /waits for p-1, which waits on open PR #159 of p-206/);
    assert.doesNotMatch(await page.locator('.now.why').innerText(), /next tick/);

    await page.evaluate(() => document.querySelector('.node[data-id="p-3"]').click());
    await page.locator('.now.why', { hasText: 'Starts when a worker slot is free' }).waitFor();
    assert.deepStrictEqual(errors, []);
  } finally {
    await context.close();
  }
});
