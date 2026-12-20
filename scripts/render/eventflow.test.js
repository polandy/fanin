'use strict';
// SCENARIOS UI-R08: event flow and snapshot cost, in a real browser against a stub daemon: quiet events, the 304, the
// task stream and the one render shell.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const START = Date.UTC(2026, 11, 5, 11, 0);
const ev = (seq, type, extra = {}) => ({ seq, type, task_id: 'run1', run_id: 'r1', at: new Date(START - 60000).toISOString(), detail: type, ...extra });

const detailEvents = () => [ev(1, 'task_created'), ev(2, 'run_started'), ev(3, 'progress'), ev(4, 'token_usage'), ev(5, 'progress')];

function snapshotOf(title = 'Task wait1') {
  return H.snapshotOf({
    tasks: [H.task('run1', 'p', 'running', { title: 'The running task', created_at: H.at(0) }), H.task('wait1', 'p', 'queued', { title, after: ['run1'], created_at: H.at(1) })],
    runs: [{ id: 'r1', task_id: 'run1', number: 1, state: 'running', branch: 'feat/x', started_at: new Date(START - 3600000).toISOString() }],
  });
}

// settled waits until the stub has served n snapshot reads.
const settled = async (page, daemon, n) => {
  while (daemon.state.snapshotReads.length < n) await page.evaluate(() => new Promise((r) => requestAnimationFrame(r)));
};

test('UI-R08 event flow', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => snapshotOf() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const reset = () => { daemon.state.snapshot = () => snapshotOf(); daemon.state.details = {}; daemon.state.events = { run1: detailEvents() }; daemon.state.snapshotReads.length = 0; daemon.state.streamReqs.length = 0; daemon.state.taskReads.length = 0; };

  await t.test('UI-R08 a token_usage or progress event causes no snapshot request, a task_state event does', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#task/run1?section=activity', ready: '#taskpage[data-ready]', clock: START, ...PHONE }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      const before = daemon.state.snapshotReads.length;
      daemon.push(ev(6, 'token_usage'));
      daemon.push(ev(7, 'progress'));
      // The task page shows both, so they arrived; the refresh delay then passes on the injected clock.
      await page.locator('.tp-reports summary', { hasText: '5 reports' }).waitFor();
      await page.clock.runFor(5000);
      assert.strictEqual(daemon.state.snapshotReads.length, before, 'quiet events read no snapshot');
      daemon.push(ev(8, 'task_state'));
      await Promise.all([page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot')), page.clock.runFor(5000)]);
      assert.strictEqual(daemon.state.snapshotReads.length, before + 1);
    });
  });

  await t.test('UI-R08 a 304 asks with If-None-Match, repaints nothing and counts as fresh', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', clock: START }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      await page.evaluate(() => { document.getElementById('main').firstElementChild.dataset.mark = 'kept'; });
      await page.clock.runFor(30000);
      assert.match(await page.locator('#live').innerText(), /updated (29|30) s ago/);
      const [resp] = await Promise.all([page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot')), page.evaluate(async () => (await import('./app.js')).refresh())]);
      assert.strictEqual(resp.status(), 304);
      const last = daemon.state.snapshotReads.at(-1);
      assert.match(last.ifNoneMatch, /^"/);
      assert.strictEqual(await page.evaluate(() => document.getElementById('main').firstElementChild.dataset.mark), 'kept');
      await page.waitForFunction(() => /updated [0-2] s ago/.test(document.getElementById('live').textContent));
    });
  });

  await t.test('UI-R08 the task page opens one stream per task, appends events and does not read the task again', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#task/run1?section=activity', ready: '#taskpage[data-ready]', ...PHONE }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      await page.locator('.tp-reports summary', { hasText: '3 reports' }).waitFor();
      const mine = () => daemon.state.streamReqs.filter((r) => r.task === 'run1');
      assert.deepStrictEqual(mine().map((r) => r.after), ['5']);
      daemon.push(ev(6, 'progress'));
      await page.locator('.tp-reports summary', { hasText: '4 reports' }).waitFor();
      // A snapshot change repaints the page but neither re-reads the task nor reopens its stream.
      const reads = daemon.state.snapshotReads.length;
      daemon.state.snapshot = () => snapshotOf('Renamed');
      daemon.push({ seq: 7, type: 'task_state', task_id: 'wait1', run_id: '', detail: 'x' });
      await settled(page, daemon, reads + 1);
      assert.deepStrictEqual(daemon.state.taskReads, ['run1']);
      assert.strictEqual(mine().length, 1);
    });
  });

  await t.test('UI-R08 a dropped task stream shows reconnecting and reconnects from its cursor', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#task/run1?section=activity', ready: '#taskpage[data-ready]', ...PHONE }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      daemon.push(ev(6, 'progress'));
      await page.locator('.tp-reports summary', { hasText: '4 reports' }).waitFor();
      daemon.dropStreams();
      await page.waitForFunction(() => document.getElementById('live').textContent.startsWith('reconnecting'));
      await page.waitForFunction(() => document.getElementById('live').textContent.startsWith('live'));
      const again = daemon.state.streamReqs.filter((r) => r.task === 'run1').at(-1);
      assert.strictEqual(again.lastEventId, '6');
    });
  });

  await t.test('UI-R08 the render shell keeps the scroll of the task page across a streamed event', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#task/run1?section=activity', ready: '#taskpage[data-ready]', ...PHONE }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      await page.evaluate(() => { document.body.style.minHeight = '3000px'; window.scrollTo(0, 300); });
      daemon.push(ev(6, 'progress'));
      await page.locator('.tp-reports summary', { hasText: '4 reports' }).waitFor();
      assert.strictEqual(await page.evaluate(() => Math.round(window.scrollY)), 300);
    });
  });
});

test('UI-R28 the live indicator follows the stream heartbeat', async (t) => {
  const BEAT_MS = 5000;
  const beating = () => ({ ...snapshotOf(), stream: { ...H.STREAM, heartbeat_ms: BEAT_MS } });
  const daemon = await H.startDaemon({ snapshot: beating });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('UI-R28 a heartbeat reads no snapshot', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', clock: START }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      const before = daemon.state.snapshotReads.length;
      daemon.beat();
      daemon.push(ev(9, 'task_state'));
      await Promise.all([page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot')), page.clock.runFor(1000)]);
      assert.strictEqual(daemon.state.snapshotReads.length, before + 1, 'only the task_state read the snapshot');
    });
  });

  await t.test('UI-R28 missed heartbeats show reconnecting and reopen the stream', async () => {
    daemon.state.eventsStatus = 200;
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', clock: START }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      daemon.beat();
      await page.clock.runFor(BEAT_MS * 1.5);
      assert.match(await page.locator('#live').innerText(), /^live/, 'a stream that beats stays live');
      daemon.state.eventsStatus = 503;
      const reopened = page.waitForRequest((r) => r.url().includes('/api/v1/events'));
      await page.clock.runFor(BEAT_MS * 2);
      await reopened;
      await page.waitForFunction(() => document.getElementById('live').textContent.startsWith('reconnecting'));
      assert.ok(!(await page.locator('#live.on').count()), 'the indicator is no longer live');
    });
    daemon.state.eventsStatus = 200;
  });
});
