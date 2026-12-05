'use strict';
// SCENARIOS UI-R15: PR capacity in the project head and the reason line of the queued fold.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const WAIT_PR = { kind: 'active_pr', short: 'waits on PR #1 of f-0', text: 'waits on open PR #1 of f-0: at most 4 open PRs per project' };

function snapshotOf() {
  const queued = (id, project, extra = {}) => H.task(id, project, 'queued', { created_at: H.at(1), ...extra });
  const tasks = [H.task('f-0', 'full', 'gating', { pr: 1, created_at: H.at(0) }), H.task('n-0', 'nolimit', 'running', { created_at: H.at(0) }), queued('n-1', 'nolimit', { waiting: WAIT_PR })];
  for (let i = 1; i <= 7; i++) tasks.push(queued('f-' + i, 'full', { waiting: WAIT_PR }));
  tasks.push(queued('f-8', 'full', { after: ['f-1'], waiting: { kind: 'predecessor', root: 'f-1', short: 'after f-1', text: 'waits for f-1' } }));
  tasks.push(queued('f-9', 'full', { after: ['f-1'], waiting: { kind: 'predecessor', root: 'f-1', short: 'after f-1', text: 'waits for f-1' } }));
  const snap = H.snapshotOf({ projects: ['full', 'nolimit'], tasks });
  snap.project_info[0] = { ...snap.project_info[0], max_parallel: 3, active_prs: 4, max_active_prs: 4, parked_prs: 1, max_parked_prs: 2 };
  snap.project_info[1] = { ...snap.project_info[1], max_active_prs: 0, active_prs: 0 };
  return snap;
}

test('UI-R15 PR capacity and the queued reason', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('1440x900: full chip in the lane head, reason line in the fold', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } }, async ({ page, errors }) => {
      const chip = page.locator('.lane[data-project="full"] .lanehead .chip.prs.full');
      assert.strictEqual((await chip.innerText()).replace(/\s+/g, ' '), 'PRs 4/4 · 1 parked');
      assert.match(await chip.getAttribute('title'), /PR limit reached/);
      assert.strictEqual(await page.locator('.lane[data-project="nolimit"] .lanehead .chip.prs').count(), 0, 'max_active_prs 0 shows no chip');
      const fold = page.locator('.node.queued-fold[data-fold="full"]');
      assert.strictEqual(await fold.locator('.fold-why').innerText(), '7 wait on PR limit · 2 in chains');
      assert.match(await fold.getAttribute('aria-label'), /^9 queued tasks hidden: 7 wait on PR limit, 2 in chains\. Show$/);
      assert.match(await fold.innerText(), /\+9 queued/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1024x768: the lane head does not overflow or wrap', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1024, height: 768 } }, async ({ page }) => {
      const m = await page.locator('.lane[data-project="full"] .lanehead').evaluate((n) => ({ sw: n.scrollWidth, cw: n.clientWidth, meta: n.querySelector('.meta').offsetHeight }));
      assert.ok(m.sw <= m.cw, `scrollWidth ${m.sw} > clientWidth ${m.cw}`);
      assert.ok(m.meta <= 26, 'the chips stay on one line, got height ' + m.meta);
    });
  });

  await t.test('390x844: the card shows PRs and the fold reason line', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '.mproj', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }, async ({ page }) => {
      const card = page.locator('.mproj[data-project="full"]');
      assert.match(await card.locator('.mproj-h').innerText(), /PRs 4\/4/);
      assert.strictEqual(await page.locator('.mproj[data-project="nolimit"] .mproj-h').innerText().then((s) => /PRs/.test(s)), false);
      assert.strictEqual(await card.locator('.mstub .fold-why').first().innerText(), '7 wait on PR limit · 2 in chains');
    });
  });

  await t.test('Now page: PRs after the slots label, warn when full', async () => {
    await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now-proj', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }, async ({ page }) => {
      const full = page.locator('.now-proj', { hasText: 'full' }).locator('.prslbl');
      assert.strictEqual(await full.innerText(), 'PRs 4/4');
      assert.ok(await full.evaluate((n) => n.classList.contains('full')));
      assert.strictEqual(await page.locator('.now-proj', { hasText: 'nolimit' }).locator('.prslbl').count(), 0);
    });
  });
});
