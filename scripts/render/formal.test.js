'use strict';
// SCENARIOS FV-14 to FV-16: the formal views against a stub daemon (properties, run results, state chart, XSS).
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const NOW = new Date('2026-12-06T15:00:00Z');
const XSS = '<img src=x onerror=window.__pwned=1>';
const prop = (over = {}) => ({ area: 'gate-loop', property: 'gate_loop_liveness', statement: 'gating leads to a read ' + XSS, harm: 'a run hangs', tool: 'tla',
  tool_version: '1.7.4', bounds: '1 run, 2 results', sync_commit: 'abc1234def', coverage: ['internal/gate/*.go'], functions: ['fireGate'],
  outcome: 'violation', stale: false, checked_at: '2026-12-06T14:00:00Z', run_id: 'r1', ...over });
const graph = (n) => ({ nodes: Array.from({ length: n }, (_, i) => ({ id: 's' + i, label: 'state ' + i })),
  edges: Array.from({ length: n - 1 }, (_, i) => ({ from: 's' + i, to: 's' + (i + 1), label: 'Tick' })) });
const result = (over = {}) => ({ area: 'gate-loop', outcome: 'violation', tool: 'tla', tool_version: '1.7.4', bounds: '1 run',
  counterexample: ['tick ' + XSS, 'second step'], sync_commit: 'abc1234def', head_sha: 'fff0000aaa', checked_at: '2026-12-06T14:00:00Z', ...over });

test('FV-14 to FV-16 the formal views', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['shop'], board: [H.emptyBoard('shop')] }) });
  daemon.state.formal.projects.shop = { project: 'shop', properties: [prop(), prop({ area: 'sched', property: 'p2', outcome: 'stale', stale: true, functions: [] }),
    prop({ area: 'new', property: 'p3', outcome: '', checked_at: undefined, run_id: undefined })] };
  daemon.state.formal.runs.r1 = { run_id: 'r1', results: [result({ state_graph: graph(3) })] };
  daemon.state.formal.runs.big = { run_id: 'big', results: [result({ counterexample: [], state_graph: graph(60) })] };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (hash, ready) => H.openPage(browser, daemon.base, { hash, ready, clock: NOW, timezoneId: 'UTC' });

  await t.test('FV-14 the project panel lists each property with its facts and a staleness badge', async () => {
    const { context, page } = await open('#formal/shop', '.fm-prop');
    try {
      const cards = page.locator('.fm-prop');
      assert.strictEqual(await cards.count(), 3);
      const first = await cards.nth(0).innerText();
      assert.match(first, /gate_loop_liveness[\s\S]*violation/);
      assert.match(first, /tla 1\.7\.4[\s\S]*1 run, 2 results[\s\S]*internal\/gate\/\*\.go[\s\S]*fireGate[\s\S]*abc1234/);
      assert.strictEqual(await cards.nth(0).locator('a[href="#formal-run/r1"]').count(), 1);
      assert.strictEqual(await cards.nth(1).locator('.fm-badge.stale').count(), 1);
      assert.match(await cards.nth(2).innerText(), /never checked/);
      assert.strictEqual(await page.locator('.fm-prop img').count(), 0, 'the statement is text, not markup');
      assert.match(first, /<img src=x onerror=window\.__pwned=1>/);
    } finally { await context.close(); }
  });

  await t.test('FV-14 an unknown project shows the API message', async () => {
    const { context, page } = await open('#formal/nope', '#verifypage .qerr');
    try { assert.match(await page.locator('.qerr').innerText(), /no such formal view/); } finally { await context.close(); }
  });

  await t.test('FV-16 the run view numbers the counterexample and escapes its text', async () => {
    const { context, page } = await open('#formal-run/r1', '.fm-steps');
    try {
      const steps = await page.locator('.fm-steps > li').allInnerTexts();
      assert.deepStrictEqual(steps, ['tick ' + XSS, 'second step']);
      assert.strictEqual(await page.locator('.fm-steps img, .fm-result img').count(), 0);
      assert.strictEqual(await page.evaluate(() => window.__pwned), undefined, 'no script ran');
      assert.strictEqual(await page.locator('svg.fm-svg .fm-node').count(), 3);
      assert.strictEqual(await page.locator('.fm-truncated').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('FV-15 a state graph above the cap is drawn truncated with a note', async () => {
    const { context, page } = await open('#formal-run/big', 'svg.fm-svg');
    try {
      assert.strictEqual(await page.locator('svg.fm-svg .fm-node').count(), 40);
      assert.match(await page.locator('.fm-truncated').innerText(), /Truncated: showing the first 40 of 60 states/);
    } finally { await context.close(); }
  });
});
