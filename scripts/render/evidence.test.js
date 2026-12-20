'use strict';
// SCENARIOS VF-40: the Evidence panel and the verify stage on the task page, against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const NOW = new Date('2026-12-05T11:00:00Z');
const base = (run) => `/api/v1/tasks/ev1/evidence/${run}/`;
const file = (run, name, kind, feature, type) => ({ name, kind, feature, bytes: 10, sha256: 'x', content_type: type, url: base(run) + encodeURIComponent(name) });

const list = {
  task_id: 'ev1', current_head: 'bbbbbbb2222',
  runs: [
    { run: 'r2', number: 2, attempt: 2, head: 'bbbbbbb2222', verdict: 'fail', reasons: ['login button does not respond'], stale: false, files: [
      file('r2', 'login/shot.png', 'screenshot', 'login', 'image/png'), file('r2', 'login/term.txt', 'terminal', 'login', 'text/plain'),
      file('r2', 'login/db.json', 'side-effect', 'login', 'application/json')] },
    { run: 'r2', number: 2, attempt: 1, head: 'bbbbbbb2222', verdict: 'skill_broken', reasons: ['helper missing'], stale: false, files: [] },
    { run: 'r1', number: 1, head: 'aaaaaaa1111', verdict: 'pass', reasons: [], stale: true, files: [] },
  ],
};

test('VF-40 the task page shows the evidence panel and the verify stage', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ tasks: [H.task('ev1', 'p', 'running', { created_at: H.at(0) }), H.task('none', 'p', 'running', { created_at: H.at(1) })] }) });
  daemon.state.evidence.ev1 = list;
  daemon.state.evidence.texts = { 'login/term.txt': '$ app login\nerror: 500' };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (hash) => H.openPage(browser, daemon.base, { hash, ready: '#taskpage[data-ready]', clock: NOW, timezoneId: 'UTC' });

  await t.test('verdict, reasons, screenshot, terminal text, side effects, newest head first, stale note', async () => {
    const { context, page } = await open('#task/ev1?section=checks');
    try {
      const panel = page.locator('.tp-evidence');
      await panel.locator('pre.ev-term').filter({ hasText: 'error: 500' }).waitFor();
      const runs = await panel.locator('.ev-run').evaluateAll((n) => n.map((x) => x.dataset.run + '/' + x.dataset.attempt));
      assert.deepStrictEqual(runs, ['r2/2', 'r2/1', 'r1/0'], 'VF-49 each attempt is its own entry, newest first');
      assert.match(await panel.locator('.ev-run[data-attempt="1"]').innerText(), /run 2, attempt 1/);
      assert.match(await panel.locator('.ev-badge').first().innerText(), /verify failed/);
      assert.match(await panel.innerText(), /login button does not respond/);
      assert.match(await panel.innerText(), /Features driven: login/);
      assert.match(await panel.innerText(), /side effect: login\/db\.json/);
      assert.match(await panel.locator('.ev-stale').innerText(), /older than the head/);
      assert.strictEqual(await panel.locator('.ev-run[data-run="r2"] .ev-stale').count(), 0);
      await page.waitForFunction(() => document.querySelector('img.ev-shot') && document.querySelector('img.ev-shot').complete);
      assert.ok(await panel.locator('img.ev-shot').evaluate((i) => i.naturalWidth > 0), 'the screenshot loads inline');
      assert.strictEqual(await page.locator('.stages div[data-verify="fail"]').innerText(), 'verify');
    } finally { await context.close(); }
  });

  await t.test('a task without evidence says so', async () => {
    const { context, page } = await open('#task/none?section=checks');
    try {
      await page.locator('.tp-evidence', { hasText: 'No verify evidence yet.' }).waitFor();
      assert.strictEqual(await page.locator('.stages div[data-verify]').count(), 0);
    } finally { await context.close(); }
  });
});
