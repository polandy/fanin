'use strict';
// SCENARIOS UI-32 to UI-36: the gate phase on the pipeline, the task page, the phone and the undriven repair, in a real
// browser (desktop and phone width) against a stub daemon. The page draws tasks[].gate and derives no phase.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1440, height: 900 };
const PHONE = { width: 390, height: 844 };
const NARROW = { width: 700, height: 900 };
const MIN = 60000;
const ago = (min) => new Date(Date.now() - min * MIN).toISOString();
const HEAD = 'bb8b927aa11bb22cc33';

const gate = (phase, word, over = {}) => ({
  phase, word, sentence: word + ' on bb8b927: sentence of the daemon.', waits_on: 'ci', since: ago(7), head: HEAD,
  base: { state: 'up_to_date' }, ci: { state: 'green', green: 12, total: 12 }, review: { state: 'ready' }, turn: { state: 'none' }, ...over,
});
const ciRuns = () => gate('ci_runs', 'CI runs', { ci: { state: 'running', green: 9, total: 12, open: ['test', 'e2e'], usual_minutes: 13 }, eta: new Date(Date.now() + 6 * MIN + 30000).toISOString() });
const PHASES = [
  ['g-ci', ciRuns(), 'CI runs', false], ['g-rev', gate('review_runs', 'Review runs', { waits_on: 'review', review: { state: 'runs' }, ci: { state: 'running', green: 3, total: 12 } }), 'Review runs', false],
  ['g-up', gate('catching_up', 'Catching up with main', { waits_on: 'fanin', base: { state: 'behind', behind: 2 } }), 'Catching up with main', false],
  ['g-fix', gate('being_fixed', 'Being fixed', { waits_on: 'worker', base: { state: 'conflict' } }), 'Being fixed', true],
  ['g-held', gate('held', 'Held', { waits_on: 'hold' }), 'Held', true],
  ['g-unr', gate('unreadable', 'Gate unreadable', { waits_on: 'forge', ci: { state: 'unknown', green: 0, total: 0 }, review: { state: 'unknown' }, base: { state: 'unknown' }, sentence: 'The forge answers 502.' }), 'Gate unreadable', true],
  ['g-turn', gate('merge_turn', 'Waits for merge turn', { waits_on: 'merge_turn', turn: { state: 'queued', position: 2, ahead: '#605' } }), 'Waits for merge turn', false],
  ['g-merge', gate('merging', 'Merging', { waits_on: 'fanin', turn: { state: 'merging' } }), 'Merging', false],
];

function tasks() {
  const out = PHASES.map(([id, g], i) => H.task(id, 'p', 'gating', { pr: 600 + i, created_at: H.at(i), gate: g }));
  out.push(H.task('g-none', 'p', 'gating', { pr: 650, created_at: H.at(20) }));
  out.push(H.task('g-undr', 'p', 'running', { created_at: H.at(21), undriven: { since: ago(12), repair: 'take_report', detail: 'the worker reported a PR after its question was answered' } }));
  out.push(H.task('g-go', 'p', 'gating', { pr: 660, created_at: H.at(22), stage: 'gating', gate: gate('waits_go', 'Waits for your go', { waits_on: 'owner' }),
    attention: { kind: 'go', owner: true, reason: 'ready for your go' }, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 660, head: HEAD, summary: 'CI green' } }));
  return out;
}

// setup serves tasks() (taskList replaces it) and the events of g-ci, then opens hash at viewport.
async function setup(t, viewport, hash, { taskList = tasks, events = [], command = null } = {}) {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ tasks: taskList() }), command });
  daemon.state.events['g-ci'] = events;
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const opened = await H.openPage(browser, daemon.base, { hash, ready: hash.startsWith('#task') ? '#taskpage[data-ready]' : '#main > *', viewport });
  return { daemon, browser, ...opened };
}

const ev = (seq, at, detail) => ({ seq, type: 'gate_phase', project: 'p', task_id: 'g-ci', run_id: '', at, detail });

test('UI-32 pipeline nodes show the daemon phase word and a sub line from gate', async (t) => {
  const { page, context, errors } = await setup(t, DESKTOP, '#pipeline');
  try {
    await page.waitForSelector('#pipe[data-ready]');
    for (const [id, , word, watch] of PHASES) {
      const node = page.locator(`.node[data-id="${id}"]`);
      assert.strictEqual(await node.locator('.pill').innerText(), word, id);
      assert.strictEqual(/\bwatch\b/.test(await node.getAttribute('class')), watch, id);
      assert.ok(!/\bstuck\b/.test(await node.getAttribute('class')), id + ' amber is for undriven and go only');
    }
    const sub = (id) => page.locator(`.node[data-id="${id}"] .sub`).innerText();
    assert.match(await sub('g-ci'), /^9\/12 · about [67] min · review ready/);
    assert.match(await sub('g-turn'), /in line behind #605/);
    assert.match(await sub('g-unr'), /The forge answers 502/);
    assert.strictEqual(await page.locator('.node[data-id="g-undr"] .pill').innerText(), 'nothing drives this');
    assert.match(await page.locator('.node[data-id="g-undr"]').getAttribute('class'), /\bstuck\b/);
    assert.match(await page.locator('.node[data-id="g-go"]').getAttribute('class'), /\bp-ready\b/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-33 a gating task without a gate object says the gate state is unknown, never waiting or green', async (t) => {
  const { page, context, errors } = await setup(t, DESKTOP, '#pipeline');
  try {
    await page.waitForSelector('#pipe[data-ready]');
    const node = page.locator('.node[data-id="g-none"]');
    assert.strictEqual(await node.locator('.pill').innerText(), 'gate state unknown');
    assert.strictEqual(await node.locator('.sub').innerText(), 'gate state unknown');
    assert.match(await node.getAttribute('class'), /\bwatch\b/);
    const color = await node.locator('.pill').evaluate((n) => n.style.getPropertyValue('--sc'));
    assert.ok(!/ready|done/.test(color), color);
    assert.doesNotMatch(await page.locator('#pipe').innerText(), /waiting for the gate/i);
    await node.click();
    await page.waitForSelector('.drawer .gate-unknown');
    assert.match(await page.locator('.drawer .gate-unknown').innerText(), /Gate state unknown/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-34 the task page shows sentence, condition bar and rows, time split and phase changes', async (t) => {
  const events = [ev(1, ago(60), 'Being fixed #600 at aaa1111'), ev(2, ago(20), 'CI runs #600 at bb8b927'), ev(3, ago(10), 'Review runs #600 at bb8b927'), ev(4, ago(5), 'CI runs #600 at bb8b927')];
  const { page, context, errors } = await setup(t, DESKTOP, '#task/g-ci?section=activity', { events });
  try {
    assert.match(await page.locator('.gate-sentence').innerText(), /CI runs on bb8b927/);
    assert.deepStrictEqual(await page.locator('.gstages li').allInnerTexts(), ['up to date', 'CI', 'review', 'merge turn']);
    assert.deepStrictEqual(await page.locator('.gstages li').evaluateAll((ns) => ns.map((n) => n.className)), ['past', 'on', 'past', '']);
    const rows = await page.locator('.gfacts').innerText();
    assert.match(rows, /9 of 12 green/);
    assert.match(rows, /still: test, e2e/);
    assert.match(rows, /usually 13 min/);
    assert.match(await page.locator('.gate-split').innerText(), /Worker fixes\s+\d+ min/);
    assert.strictEqual(await page.locator('.gsplit i').count(), 3);
    const pills = await page.locator('.tp-ev .tp-type').allInnerTexts();
    assert.deepStrictEqual(pills.slice(0, 2), ['CI runs', 'Review runs']);
    assert.ok(!pills.includes('gate phase'));
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T12 the bar is named What the merge needs', async (t) => {
  const events = [ev(1, ago(20), 'CI runs #600 at bb8b927'), ev(2, ago(10), 'Review runs #600 at bb8b927')];
  const { page, context, errors } = await setup(t, DESKTOP, '#task/g-ci?section=activity', { events });
  try {
    assert.strictEqual(await page.locator('.gstages').getAttribute('aria-label'), 'What the merge needs');
    assert.strictEqual(await page.locator('.gsplit').getAttribute('aria-label'), 'Time in checks, by step');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-35 a long check list wraps inside the container at 700 px and the phone row names the phase', async (t) => {
  const open = Array.from({ length: 30 }, (_, i) => 'integration-suite-shard-' + i + '-linux-amd64-with-a-long-name');
  const g = gate('ci_runs', 'CI runs', { ci: { state: 'running', green: 1, total: 31, open } });
  const taskList = () => tasks().map((x) => (x.id === 'g-ci' ? { ...x, gate: g } : x));
  const { browser, daemon, page, context, errors } = await setup(t, NARROW, '#task/g-ci', { taskList });
  try {
    const sideways = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    assert.ok(sideways[0] <= sideways[1], 'sideways scroll ' + sideways);
    assert.ok(await page.locator('.gfacts').evaluate((n) => n.scrollWidth <= n.clientWidth), 'condition rows overflow their box');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
  const phone = await H.openPage(browser, daemon.base, { hash: '#now', ready: '#main > *', viewport: PHONE });
  try {
    assert.strictEqual(await phone.page.locator('.now-row[data-id="g-ci"] .now-state').innerText(), 'CI runs');
    assert.match(await phone.page.locator('#now-needs').innerText(), /Nothing drives this/);
    assert.deepStrictEqual(phone.errors, []);
  } finally { await phone.context.close(); }
});

test('UI-36 an undriven task page offers the repair the daemon named and posts it', async (t) => {
  const { daemon, page, context, errors } = await setup(t, PHONE, '#task/g-undr');
  try {
    assert.match(await page.locator('.now').innerText(), /Nothing drives this task/);
    assert.match(await page.locator('.now').innerText(), /Quiet for\s+1[12] min|Quiet for\s+12 min/);
    const btn = page.locator('.now .acts button').first();
    assert.match(await btn.innerText(), /Take the report/);
    daemon.posts.length = 0;
    const sent = page.waitForResponse((r) => r.url().endsWith('/repair'));
    await btn.click();
    await btn.click();
    await sent;
    assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/g-undr/repair']);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-36 a refused repair shows the daemon message and leaves the page as it was', async (t) => {
  const refuse = () => ({ status: 409, body: H.apiError('has_driver', 'g-undr has a driver again: an open question exists') });
  const { page, context, errors } = await setup(t, PHONE, '#task/g-undr', { command: refuse });
  try {
    const btn = page.locator('.now .acts button').first();
    await btn.click();
    await btn.click();
    await page.waitForSelector('#notice:not([hidden])');
    assert.match(await page.locator('#notice').innerText(), /has a driver again/);
    assert.match(await page.locator('.now').innerText(), /Nothing drives this task/);
    assert.deepStrictEqual(errors.filter((e) => !/409/.test(e)), []);
  } finally { await context.close(); }
});
