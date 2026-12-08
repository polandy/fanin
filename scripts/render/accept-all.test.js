'use strict';
// SCENARIOS OA-57: "Accept all (n)" in the Decisions view confirms exactly the decisions shown when it was pressed,
// after one confirmation that names the count and the projects, then says what happened.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const decision = (id, project, extra) => ({ id, task_id: 't-' + id, run_id: 'r-' + id, project, question: 'Question ' + id + '?',
  options: [{ label: 'A', description: '' }, { label: 'B', description: '' }], chosen: 1, why: 'Simplest.', state: 'open',
  decided_at: '2026-11-28T08:10:00Z', ...extra });
const OPEN = () => [decision('d-1', 'fanin'), decision('d-2', 'honeycomb'), decision('d-3', 'fanin', { decided_at: '2026-11-28T09:00:00Z' })];
const DESKTOP = { viewport: { width: 1440, height: 900 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const DONE = '#done';

// stub serves a mutable decision list; a confirm POST resolves the ids it names and answers per id.
function stub() {
  const state = { decisions: OPEN(), answer: null };
  const confirmAll = (entry) => {
    const results = entry.body.ids.map((id) => {
      const d = state.decisions.find((x) => x.id === id);
      if (state.answer && state.answer[id]) return { id, status: state.answer[id] };
      if (!d) return { id, status: 'not_found' };
      d.state = 'confirmed';
      return { id, status: 'confirmed' };
    });
    const n = (s) => results.filter((r) => r.status === s).length;
    return { status: 200, body: { results, confirmed: n('confirmed'), resolved: n('resolved'), not_found: n('not_found'), failed: n('failed') } };
  };
  const command = (entry) => (entry.url === '/api/v1/decisions/confirm' ? confirmAll(entry) : null);
  return { state, snapshot: () => H.snapshotOf({ projects: ['fanin', 'honeycomb'], worker_decisions: state.decisions }), command };
}

for (const [name, viewport] of [['desktop', DESKTOP], ['phone', PHONE]]) {
  test(`OA-57 ${name}: Accept all asks once, sends the shown ids and empties the list`, async (t) => {
    const s = stub();
    const daemon = await H.startDaemon({ snapshot: s.snapshot, command: s.command });
    const browser = await chromium.launch();
    t.after(async () => { await browser.close(); daemon.close(); });
    await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#main .dcard', ...viewport }, async ({ page }) => {
      const button = page.locator('#main button.accept-all');
      assert.strictEqual((await button.innerText()).trim(), 'Accept all (3)');
      assert.match(await page.locator('#main .dbulk').innerText(), /Owner questions .* one by one/);
      await button.click();
      const sheet = page.locator('dialog.acceptsheet');
      assert.strictEqual((await sheet.locator('.accept-q').innerText()).trim(), 'Accept 3 decisions in fanin and honeycomb?');
      assert.strictEqual(daemon.posts.length, 0, 'asking sends nothing');
      await sheet.locator('.accept-go').click();
      await page.waitForFunction(() => document.querySelectorAll('#main .dsec.open .dcard').length === 0);
      assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/decisions/confirm', { ids: ['d-1', 'd-2', 'd-3'] }]]);
      await page.locator('dialog.acceptsheet').waitFor({ state: 'detached' });
      assert.match(await page.locator(DONE).innerText(), /^3 decisions accepted$/);
      assert.strictEqual(await page.locator('#main button.accept-all').count(), 0);
      assert.strictEqual(await page.locator(viewport === PHONE.viewport ? '#tab-decisions .badge' : '#nav-decisions .badge').count(), 0, 'the badge drops with the list');
    });
  });
}

test('OA-57 a decision that arrives after the button was pressed is not confirmed', async (t) => {
  const s = stub();
  const daemon = await H.startDaemon({ snapshot: s.snapshot, command: s.command });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#main .dcard', ...DESKTOP }, async ({ page }) => {
    await page.locator('#main button.accept-all').click();
    s.state.decisions.push(decision('d-late', 'fanin'));
    await page.locator('dialog.acceptsheet .accept-go').click();
    await page.waitForFunction(() => document.querySelectorAll('#main .dsec.open .dcard').length === 1);
    assert.deepStrictEqual(daemon.posts[0].body, { ids: ['d-1', 'd-2', 'd-3'] });
    assert.deepStrictEqual(await page.locator('#main .dsec.open .dcard').evaluateAll((cs) => cs.map((c) => c.dataset.id)), ['d-late']);
    assert.strictEqual((await page.locator('#main button.accept-all').innerText()).trim(), 'Accept all (1)');
  });
});

test('OA-57 Cancel sends nothing; a resolved or failed item is named in the summary', async (t) => {
  const s = stub();
  const daemon = await H.startDaemon({ snapshot: s.snapshot, command: s.command });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#main .dcard', ...DESKTOP }, async ({ page }) => {
    await page.locator('#main button.accept-all').click();
    await page.locator('dialog.acceptsheet .accept-cancel').click();
    await page.locator('dialog.acceptsheet').waitFor({ state: 'detached' });
    assert.strictEqual(daemon.posts.length, 0);
    s.state.answer = { 'd-2': 'resolved', 'd-3': 'failed' };
    await page.locator('#main button.accept-all').click();
    await page.locator('dialog.acceptsheet .accept-go').click();
    await page.waitForFunction(() => document.querySelectorAll('#main .dsec.open .dcard').length === 2);
    assert.strictEqual((await page.locator(DONE).innerText()).trim(), '1 decision accepted, 1 already resolved, 1 failed');
    assert.match(await page.locator('#notice').innerText(), /1 decision could not be accepted and stays? open/);
  });
});
