'use strict';
// SCENARIOS UI-R13: a project the owner paused on purpose is not a Needs-you item; an automatic pause or a passed resume_at is.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const HOUR_MS = 3600 * 1000;
const iso = (offsetMs) => new Date(Date.now() + offsetMs).toISOString();

function snapshotWith(info) {
  return () => H.snapshotOf({
    projects: ['p'],
    tasks: [],
    project_info: [{ name: 'p', max_parallel: 1, paused: true, paused_since: iso(-HOUR_MS), color: 'blue', ...info }],
    board: [H.emptyBoard('p')],
  });
}

const CASES = [
  { name: 'an owner pause with no deadline', info: { pause_source: 'owner' }, items: 0 },
  { name: 'an owner pause with a deadline ahead', info: { pause_source: 'owner', resume_at: iso(HOUR_MS) }, items: 0 },
  { name: 'an automatic pause', info: { pause_source: 'auto' }, items: 1 },
  { name: 'an owner pause whose resume_at has passed', info: { pause_source: 'owner', resume_at: iso(-HOUR_MS) }, items: 1 },
];

for (const c of CASES) {
  test('UI-R13 ' + c.name + ' gives ' + c.items + ' Needs-you item', async (t) => {
    const daemon = await H.startDaemon({ snapshot: snapshotWith(c.info) });
    const browser = await chromium.launch();
    t.after(async () => { await browser.close(); daemon.close(); });
    const d = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    const keys = await d.page.evaluate(async () => { const a = await import('./app.js'); return (await import('./pipeline-review.js')).needsItems(a.snap).map((i) => i.key); });
    assert.strictEqual(keys.length, c.items);
    const badge = await d.page.locator('#needs-btn .count').count() ? await d.page.locator('#needs-btn .count').innerText() : '0';
    assert.strictEqual(Number(badge), c.items, 'the Needs you badge');
  });
}
