'use strict';
// SCENARIOS UI-R27: the age in a task's state, with 'over' and the warn colour past its budget, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const HOUR = 3600000;
const WARN = { light: 'rgb(180, 83, 9)', dark: 'rgb(240, 160, 75)' };
const ago = (ms) => new Date(Date.now() - ms).toISOString();

// slow ran 3h against a 1h budget, fast 20 min; both belong to a project that budgets a running task at 1h.
function snapshotOf() {
  const tasks = [
    H.task('slow', 'p', 'running', { created_at: H.at(1), state_since: ago(3 * HOUR) }),
    H.task('fast', 'p', 'running', { created_at: H.at(2), state_since: ago(20 * 60000) }),
    H.task('wait', 'p', 'queued', { created_at: H.at(3), state_since: ago(5 * HOUR) }),
  ];
  return H.snapshotOf({
    tasks, project_info: [{ name: 'p', max_parallel: 2, color: 'blue', state_budgets: { running: 3600 } }],
  });
}

const warnOf = (loc) => loc.evaluate((n) => getComputedStyle(n).color);
const isWarn = (c) => Object.values(WARN).includes(c);

async function withBrowser(t) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, browser };
}

test('UI-R27 the pipeline node and the drawer at 1440x900', async (t) => {
  const { daemon, browser } = await withBrowser(t);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } }, async ({ page, errors }) => {
    const nodes = page.locator('#pipe .node');
    const slow = nodes.filter({ hasText: 'Task slow' }).locator('time.state-age');
    const fast = nodes.filter({ hasText: 'Task fast' }).locator('time.state-age');
    assert.match(await slow.innerText(), /^over 3h$/);
    assert.ok(isWarn(await warnOf(slow)), 'over budget reads in the warn colour');
    assert.match(await slow.getAttribute('title'), /\d{4}/, 'the absolute time is the title');
    assert.match(await fast.innerText(), /^\d+m$/);
    assert.ok(!isWarn(await warnOf(fast)), 'within budget is the plain colour');
    assert.strictEqual(await nodes.filter({ hasText: 'Task wait' }).locator('time.state-age').count(), 0, 'a queued node shows no age');
    const cls = await nodes.filter({ hasText: 'Task slow' }).getAttribute('class');
    assert.ok(!/stuck|watch/.test(cls) && !/p-needs_owner/.test(cls), 'over budget does not mark the node: ' + cls);
    assert.strictEqual(await nodes.filter({ hasText: 'Task slow' }).locator('.ring').count(), 0);
    await nodes.filter({ hasText: 'Task slow' }).click();
    const since = page.locator('.now.why dt', { hasText: 'In this state since' });
    await since.waitFor();
    assert.match(await page.locator('.now.why time.state-age').innerText(), /^over 3h$/);
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R27 the Now rows at 390x844', async (t) => {
  const { daemon, browser } = await withBrowser(t);
  await H.withPage(browser, daemon.base, { hash: '', ready: '.now', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }, async ({ page, errors }) => {
    const rows = page.locator('.now-row');
    const slow = rows.filter({ hasText: 'Task slow' }).locator('time.state-age');
    const fast = rows.filter({ hasText: 'Task fast' }).locator('time.state-age');
    assert.match(await slow.innerText(), /^over 3h$/);
    assert.ok(isWarn(await warnOf(slow)));
    assert.match(await fast.innerText(), /^\d+m$/);
    assert.ok(!isWarn(await warnOf(fast)));
    assert.deepStrictEqual(errors, []);
  });
});
