'use strict';
// SCENARIOS UI-38 to UI-44: the Hosts view, the queue chip and the project rank print the keeper's blocks.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const GIB = 1024 ** 3;
const num = (value, limit) => ({ value, limit });
const full = (extra = {}) => ({
  state: 'full', mode: 'enforce', measure: 'load', sentence: 'Full: load 3.1 per core, limit 1.0', settling: 0,
  load_per_core: num(3.14, 1), memory_available_bytes: num(12 * GIB, 4 * GIB), memory_available_percent: num(12.4, 10),
  disk_free_bytes: num(40 * GIB, 10 * GIB), workers: num(6, 6), reading_age_seconds: 12, held_tasks: ['q1', 'q2'], held_since: H.at(-600), ...extra,
});
const host = (load, extra = {}) => ({ name: 'A', reachable: true, capacity: 6, used: 6, projects: ['p'], workers: [], ...(load ? { load } : {}), ...extra });
const tasks = () => [H.task('q1', 'p', 'queued', { title: 'First' }), H.task('q2', 'p', 'queued', { title: 'Second' }), H.task('q3', 'p', 'queued', { title: 'Third' })];
const snapWith = (hosts, info = {}) => () => H.snapshotOf({ projects: ['p'], tasks: tasks(), hosts, project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'teal', ...info }] });
const entry = (id, position) => ({ id, title: id, priority: 'normal', rank: 1024, position, wait: { kind: 'host_full', class: 'self', short: 'host full', text: 'host A is full' } });
const queue = () => ({ projects: [{ project: 'p', paused: false, slots: 2, max_parallel: 2, entries: [entry('q1', 1), entry('q2', 2), entry('q3', 3)] }] });

async function open(browser, snapshot, hash, viewport, fn) {
  const daemon = await H.startDaemon({ snapshot, queue });
  try {
    await H.withPage(browser, daemon.base, { hash, ready: '#main > *', viewport, hasTouch: viewport.width < 700, isMobile: viewport.width < 700 }, fn);
  } finally { daemon.close(); }
}

test('UI-38 the Hosts view prints chip, sentence, numbers with limits, held tasks and age; no sideways scroll', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  for (const viewport of O.VIEWPORTS) {
    await open(browser, snapWith([host(full())]), '#hosts', viewport, async ({ page }) => {
      const text = await page.locator('.host-card').innerText();
      assert.strictEqual(await page.locator('.host-chip').innerText(), 'Full');
      assert.match(text, /Full: load 3\.1 per core, limit 1\.0/);
      assert.match(text, /Load\s+3\.1 per core\s+\(limit 1\.0\)/);
      assert.match(text, /Memory\s+12\.0 GiB, 12 %\s+\(limit 4\.0 GiB, 10 %\)/);
      assert.match(text, /Disk\s+40\.0 GiB free\s+\(limit 10\.0 GiB\)/);
      assert.match(text, /Workers\s+6 of 6\s+\(limit 6\)/);
      assert.match(text, /Holds 2 tasks since \d\d:\d\d/);
      assert.match(text, /Reading 12 s old/);
      assert.deepStrictEqual(await page.locator('.host-held a').evaluateAll((as) => as.map((a) => a.getAttribute('href'))), ['#task/q1', '#task/q2']);
      await O.assertNoSidewaysScroll(page, `#hosts at ${viewport.width}px`);
    });
  }
});

test('UI-39 observe: would hold and no queue chip; no reading and a newer state read as No reading', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const phone = O.VIEWPORTS[1];
  await open(browser, snapWith([host(full({ mode: 'observe' }))]), '#hosts', phone, async ({ page }) => {
    assert.match(await page.locator('.host-card').innerText(), /Would hold 2 tasks/);
  });
  await open(browser, snapWith([host(full({ mode: 'observe' }))]), '#queue', phone, async ({ page }) => {
    await page.waitForSelector('.qv-row');
    assert.strictEqual(await page.locator('.host-held-chip').count(), 0);
  });
  const none = { state: 'unknown', mode: 'enforce', measure: 'reading', sentence: 'No reading: the host has given no reading yet', settling: 0, workers: num(0, 6), held_tasks: [] };
  await open(browser, snapWith([host(none)]), '#hosts', phone, async ({ page }) => {
    assert.strictEqual(await page.locator('.host-chip').innerText(), 'No reading');
    assert.match(await page.locator('.host-card').innerText(), /No reading yet/);
  });
  await open(browser, snapWith([host({ ...none, state: 'overheated' })]), '#hosts', phone, async ({ page }) => {
    assert.strictEqual(await page.locator('.host-chip').innerText(), 'No reading');
  });
  await open(browser, snapWith([host(full({ state: 'room', held_tasks: [] }), { reachable: false, warning: 'ssh down' })]), '#hosts', phone, async ({ page }) => {
    assert.strictEqual(await page.locator('.host-chip').innerText(), 'Unreachable');
  });
});

test('UI-40 without a load block the host card has no chip and no load block', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  await open(browser, snapWith([host(null)]), '#hosts', O.VIEWPORTS[1], async ({ page }) => {
    assert.strictEqual(await page.locator('.host-chip, .host-load').count(), 0);
  });
});

test('UI-41 the queue chip names the holding host; the project shows its rank', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  for (const viewport of O.VIEWPORTS) {
    await open(browser, snapWith([host(full())], { rank: 'top' }), '#queue', viewport, async ({ page }) => {
      await page.waitForSelector('.qv-row');
      assert.deepStrictEqual(await page.locator('.qv-row .host-held-chip').allInnerTexts(), ['host A full', 'host A full']);
      assert.strictEqual(await page.locator('.qv-row[data-id=q3] .host-held-chip').count(), 0);
      await O.assertNoSidewaysScroll(page, `#queue at ${viewport.width}px`);
    });
  }
  await open(browser, snapWith([host(null)], { rank: 'top' }), '#projects', O.VIEWPORTS[2], async ({ page }) => {
    assert.strictEqual(await page.locator('.chip.rank').first().innerText(), 'top');
  });
  await open(browser, snapWith([host(null)], { rank: 'top' }), '#projects', O.VIEWPORTS[1], async ({ page }) => {
    assert.strictEqual(await page.locator('.mproj .chip.rank').first().innerText(), 'top');
  });
  await open(browser, snapWith([host(null)]), '#projects', O.VIEWPORTS[2], async ({ page }) => {
    assert.strictEqual(await page.locator('.chip.rank').count(), 0);
  });
});

const SENTENCE = 'Host A: 3 of 4 places free for 15 min while 5 tasks wait. 4 stand behind q1 in other, which is running.';
const idle = (sentence = SENTENCE) => ({ since: H.at(-900), free: 3, waiting: 5, kind: 'predecessor', task: 'q1', project: 'other', sentence });

// see SCENARIOS UI-42
test('UI-42 an idle host shows the sentence with the task link; a host without idle shows neither', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  await open(browser, snapWith([host(null, { idle: idle() }), host(null, { name: 'B' })]), '#hosts', O.VIEWPORTS[1], async ({ page }) => {
    const lines = page.locator('.host-idle');
    assert.strictEqual(await lines.count(), 1);
    assert.strictEqual(await lines.innerText(), SENTENCE);
    assert.strictEqual(await lines.locator('a').getAttribute('href'), '#task/q1');
    assert.strictEqual(await lines.locator('a').innerText(), 'q1');
    assert.match(await lines.getAttribute('class'), /warn-text/);
  });
});

// see SCENARIOS UI-43
test('UI-43 a host_idle event changes and removes the line without a reload', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  let current = idle();
  const daemon = await H.startDaemon({ snapshot: () => snapWith([host(null, current ? { idle: current } : {})])() });
  t.after(() => daemon.close());
  await H.withPage(browser, daemon.base, { hash: '#hosts', ready: '.host-idle', clock: true, viewport: O.VIEWPORTS[1] }, async ({ page }) => {
    await page.locator('#live.on').waitFor();
    for (const [seq, next] of [[101, idle('Host A: 1 of 4 places free.')], [102, null]]) {
      current = next;
      daemon.push({ seq, type: 'host_idle', task_id: '' });
      await Promise.all([page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot')), page.clock.runFor(5000)]);
      if (next) await page.locator('.host-idle', { hasText: '1 of 4' }).waitFor();
      else await page.locator('.host-idle').waitFor({ state: 'detached' });
    }
  });
});

// see SCENARIOS UI-44
test('UI-44 a 200 character sentence wraps at every width in both schemes; the link is 44 px high', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const long = (SENTENCE + ' ' + 'waiting'.repeat(20)).slice(0, 200);
  for (const colorScheme of ['light', 'dark']) {
    for (const width of [360, 412, 744, 768, 1280]) {
      const daemon = await H.startDaemon({ snapshot: snapWith([host(null, { idle: idle(long) })]) });
      try {
        await H.withPage(browser, daemon.base, { hash: '#hosts', ready: '.host-idle', viewport: { width, height: 800 }, colorScheme }, async ({ page }) => {
          assert.ok((await page.locator('.host-idle a').boundingBox()).height >= 44, `link height at ${width}px`);
          await O.assertNoSidewaysScroll(page, `#hosts ${colorScheme} at ${width}px`);
        });
      } finally { daemon.close(); }
    }
  }
});
