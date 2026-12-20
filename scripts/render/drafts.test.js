'use strict';
// SCENARIOS UI-R03: a half-typed free-text answer keeps its text and focus, stays with its question and survives a
// dropped connection and a reload, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { T0 } = H;
const FIELD = '#drawer textarea[name=text]';

function snapshotOf(extra = {}) {
  const ask = (id, n) => ({ id: 'q-' + id, task_id: id, project: 'p', kind: 'choice', allow_text: true, question: 'Which store for ' + id + '?',
    recommended: 1, options: [{ label: 'sqlite' }, { label: 'postgres' }], task_revision: 3, asked_at: new Date(T0 + n * 1000).toISOString() });
  return H.snapshotOf({
    tasks: [H.task('one', 'p', 'needs_owner'), H.task('two', 'p', 'needs_owner')],
    questions: [ask('one', 1), ask('two', 2)],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    ...extra,
  });
}

const open = (browser, base) => H.openPage(browser, base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
const pick = (page, id) => page.evaluate((i) => document.querySelector(`.node[data-id="${i}"]`).click(), id);
const focused = (page) => page.locator(FIELD).evaluate((n) => n === document.activeElement);

test('UI-R03 drafts survive rendering', async (t) => {
  const flags = { rev: 0 };
  const daemon = await H.startDaemon({ snapshot: () => snapshotOf({ version: 'test-' + flags.rev }) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('UI-R03 free text is a textarea of 16 px', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'one');
      const size = await page.locator(FIELD).evaluate((n) => getComputedStyle(n).fontSize);
      assert.strictEqual(size, '16px');
    } finally { await context.close(); }
  });

  await t.test('UI-R03 a draft and its focus survive an event that changes the view', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'one');
      await page.locator(FIELD).fill('sqlite, but measure first');
      await page.locator(FIELD).focus();
      flags.rev++;
      daemon.state.snapshot = () => snapshotOf({ tasks: [H.task('one', 'p', 'needs_owner', { title: 'Renamed' }), H.task('two', 'p', 'needs_owner')] });
      await page.evaluate(async () => (await import('./app.js')).refresh());
      await page.locator('#drawer h2', { hasText: 'Renamed' }).waitFor();
      assert.strictEqual(await page.locator(FIELD).inputValue(), 'sqlite, but measure first');
      assert.ok(await focused(page), 'the field keeps focus');
    } finally { await context.close(); daemon.state.snapshot = () => snapshotOf(); }
  });

  await t.test('UI-R03 a snapshot that shows the same does not repaint the view', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await page.evaluate(() => { document.getElementById('main').firstElementChild.dataset.mark = 'kept'; });
      await page.evaluate(async () => (await import('./app.js')).refresh());
      assert.strictEqual(await page.evaluate(() => document.getElementById('main').firstElementChild.dataset.mark), 'kept');
    } finally { await context.close(); }
  });

  await t.test('UI-R03 a draft stays with its question when the selection changes', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'one');
      await page.locator(FIELD).fill('draft for one');
      await pick(page, 'two');
      await page.locator('#drawer h2', { hasText: 'Task two' }).waitFor();
      assert.strictEqual(await page.locator(FIELD).inputValue(), '', 'the other question starts empty');
      await page.locator(FIELD).fill('draft for two');
      await pick(page, 'one');
      await page.locator('#drawer h2', { hasText: 'Task one' }).waitFor();
      assert.strictEqual(await page.locator(FIELD).inputValue(), 'draft for one');
      await pick(page, 'two');
      assert.strictEqual(await page.locator(FIELD).inputValue(), 'draft for two');
    } finally { await context.close(); }
  });

  await t.test('UI-R03 a draft survives a dropped connection and a reload', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'one');
      await page.locator(FIELD).fill('survives the drop');
      daemon.state.eventsStatus = 503;
      daemon.dropStreams();
      await page.locator('#live:not(.on)').waitFor();
      daemon.state.eventsStatus = 200;
      await page.evaluate(async () => (await import('./app.js')).resync());
      await page.locator('#live.on').waitFor();
      assert.strictEqual(await page.locator(FIELD).inputValue(), 'survives the drop');
      await page.reload();
      await page.waitForSelector('#pipe[data-ready]');
      await pick(page, 'one');
      assert.strictEqual(await page.locator(FIELD).inputValue(), 'survives the drop', 'a reload keeps the draft');
    } finally { await context.close(); }
  });

  await t.test('UI-R03 an overturn correction draft survives a changed snapshot and a reload', async () => {
    const one = { id: 'd1', project: 'p', task_id: 'one', state: 'confirmed', question: 'Which store?', options: [{ label: 'sqlite' }, { label: 'postgres' }],
      chosen: 1, why: 'simple', decided_at: new Date(T0).toISOString() };
    daemon.state.details.one = { task: snapshotOf().tasks.find((x) => x.id === 'one'), runs: [], events: [], decisions: [one], decisions_summary: '1 decided' };
    daemon.state.snapshot = () => snapshotOf({ version: 'a' });
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#task/one?section=decisions', ready: '.dtask' });
    try {
      await page.locator('[data-overturn]').click();
      const field = page.locator('#taskpage .dov textarea[name=text]');
      await field.fill('use postgres');
      daemon.state.snapshot = () => snapshotOf({ version: 'b' });
      await page.evaluate(async () => (await import('./app.js')).refresh());
      await page.waitForFunction(() => document.getElementById('live').textContent.includes('updated'));
      assert.strictEqual(await field.inputValue(), 'use postgres');
      await page.reload();
      await page.waitForSelector('.dtask');
      await page.locator('[data-overturn]').click();
      assert.strictEqual(await field.inputValue(), 'use postgres', 'a reload keeps it');
    } finally { await context.close(); daemon.state.snapshot = () => snapshotOf(); }
  });
});
