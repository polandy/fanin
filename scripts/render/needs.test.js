'use strict';
// SCENARIOS UI-R13: one owner view. The counter, the card order of Now and the review pass come from one function;
// the old desktop routes land on the pipeline. OA-14: a stuck question shows each option's description and its recommendation.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const RELEASE = 'Start it without waiting for up';
const gate = { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' };

function snapshotOf() {
  return H.snapshotOf({
    projects: ['p', 'z'],
    tasks: [H.task('ask', 'p', 'needs_owner', { created_at: at(1) }), H.task('rdy', 'p', 'gating', { pr: 7, gate_verdict: gate, created_at: at(2) }),
      H.task('bad', 'p', 'failed', { created_at: at(3) })],
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'bad', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 2, color: 'blue' }, { name: 'z', max_parallel: 1, paused: true, pause_source: 'auto', color: 'red' }],
    questions: [H.question('q1', 'ask', { kind: 'stuck', question: 'ask waits on canceled up', asked_at: at(1), recommended: 1,
      options: [{ label: 'release', description: RELEASE }, { label: 'cancel', description: 'Cancel this task; nothing else waits on it' }] })],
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
      const keys = await p.page.evaluate(async () => { const a = await import('./app.js'); return (await import('./pipeline-review.js')).needsItems(a.snap).map((i) => i.key); });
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

  await t.test('OA-14 a stuck question marks its recommended option and explains each option', async () => {
    const d = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } });
    const p = await H.openPage(browser, daemon.base, { hash: '#pipeline?open=p', ready: '.mproj', ...phone });
    try {
      const card = await H.reviewTo(d.page, 'ask waits on canceled up');
      const first = card.locator('button.opt').first();
      assert.match(await first.innerText(), /^1\) release \(recommended\)/);
      assert.strictEqual(await first.locator('small').innerText(), RELEASE);
      await p.page.locator('.mrow[data-id="ask"] button').tap();
      const radios = p.page.locator('#taskpage[data-ready] .now input[type=radio]');
      await radios.first().waitFor();
      assert.deepStrictEqual(await radios.evaluateAll((rs) => rs.map((r) => r.checked)), [true, false]);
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

  await t.test('the desktop nav has Pipeline, Queue, Stats and Needs you, no Inbox or Board; Hosts only with host data (UI-R20)', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    try {
      const nav = await page.locator('header nav a').evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => n.textContent.trim().replace(/\s+\d+$/, '')));
      assert.deepStrictEqual(nav, ['Pipeline', 'Queue', 'Stats', 'Needs you']);
    } finally { await context.close(); }
  });
});

// UI-R13: a queued task with an open question is in the Needs you column, visible without opening a fold.
function askSnapshot() {
  const queued = Array.from({ length: 6 }, (_, i) => H.task('w' + i, 'p', 'queued', { created_at: at(10 + i) }));
  return H.snapshotOf({
    projects: ['p'],
    tasks: [H.task('ask', 'p', 'queued', { created_at: at(1) }), H.task('run', 'p', 'running', { created_at: at(0) }),
      H.task('bad', 'p', 'failed', { created_at: at(3) }), H.task('rdy', 'p', 'gating', { pr: 7, gate_verdict: gate, created_at: at(2) }), ...queued],
    project_info: [{ name: 'p', max_parallel: 2, color: 'blue' }],
    questions: [H.question('q1', 'ask', { question: 'Which table?', asked_at: at(1) })],
    board: [H.emptyBoard('p')],
  });
}

test('UI-R13 a queued task with an open question is in the Needs you band', async (t) => {
  const daemon = await H.startDaemon({ snapshot: askSnapshot });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('desktop 1440x900: in the lane\'s Needs-you band, pill "asks you", the band counts the owner-stage tasks', async () => {
    const d = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } });
    try {
      const node = d.page.locator('.node[data-id="ask"]');
      await node.waitFor();
      assert.ok(await node.isVisible());
      assert.strictEqual(await node.locator('.pill').innerText(), 'waits for you');
      assert.strictEqual(await node.locator('.sub').innerText(), 'Which table?');
      const header = Number(await d.page.locator('#needs-btn .count').innerText());
      const items = await d.page.evaluate(async () => { const a = await import('./app.js'); return (await import('./pipeline-review.js')).needsItems(a.snap).map((i) => i.kind); });
      assert.ok(await d.page.locator('.band-row .node[data-id="ask"]').isVisible(), 'the card sits in the band');
      assert.match(await d.page.locator('.lane[data-project="p"] .band-h').innerText(), /^waits for you/i, 'UI-T12 the band header');
      const band = Number((await d.page.locator('.lane[data-project="p"] .band-h .c').innerText()).trim());
      assert.strictEqual(header, items.length);
      assert.strictEqual(band, items.filter((k) => ['question', 'failed', 'paused', 'needs_owner'].includes(k)).length);
    } finally { await d.context.close(); }
  });

  await t.test('phone 390x844: the task row is on the Projects tab without tapping show', async () => {
    const p = await H.openPage(browser, daemon.base, { hash: '#pipeline?open=p', ready: '.mproj', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    try {
      const row = p.page.locator('.mproj [data-id="ask"]').first();
      await row.waitFor();
      assert.ok(await row.isVisible());
      assert.match(await row.innerText(), /waits for you/);
    } finally { await p.context.close(); }
  });
});
