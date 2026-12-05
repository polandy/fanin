'use strict';
// SCENARIOS UI-R13: a red gate names its real cause on the pipeline nodes, in a real browser at desktop size.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1440, height: 900 };
const PILLS = { 'g-review': 'review open', 'g-conflict': 'conflict', 'g-ci': 'CI red' };

test('UI-R13 pipeline nodes of the three red gates', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ tasks: H.redGateTasks('p') }) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page, errors } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP });
  try {
    for (const [id, word] of Object.entries(PILLS)) {
      assert.strictEqual(await page.locator(`.node[data-id="${id}"] .pill`).innerText(), word, id);
    }
    const redNodes = await page.locator('.node:not(.fold)').evaluateAll((ns) => ns.filter((n) => /CI red/.test(n.innerText)).map((n) => n.dataset.id));
    assert.deepStrictEqual(redNodes, ['g-ci']);
    const hashed = await page.locator('.node .pill').evaluateAll((ns) => ns.filter((n) => /abc1234/.test(n.innerText)).length);
    assert.strictEqual(hashed, 0);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R13 a red gate the worker fixes is calm, a task that needs the owner keeps the red ring', async (t) => {
  const tasks = [...H.redGateTasks('p'), H.task('ask', 'p', 'needs_owner', { created_at: H.at(50) }),
    H.task('dep', 'p', 'queued', { after: ['g-ci'], created_at: H.at(51) })];
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ tasks }) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page, errors } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP });
  try {
    const node = (id) => page.locator(`.node[data-id="${id}"]`);
    const shadow = (id) => node(id).evaluate((n) => getComputedStyle(n).boxShadow);
    for (const id of Object.keys(PILLS)) {
      const cls = await node(id).getAttribute('class');
      assert.ok(/\bwatch\b/.test(cls) && !/\bstuck\b/.test(cls), id + ': ' + cls);
      assert.strictEqual(await shadow(id), 'none', id);
    }
    assert.strictEqual(await node('g-ci').locator('.ring').count(), 0);
    assert.match(await node('g-ci').locator('.sub').innerText(), /blocks 1/);
    assert.match(await node('ask').getAttribute('class'), /\bstuck\b/);
    assert.notStrictEqual(await shadow('ask'), 'none');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});
