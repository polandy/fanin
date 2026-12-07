'use strict';
// SCENARIOS UI-R12: projects without a lane are listed as one idle row, desktop and phone, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1440, height: 900 };
const PROJECTS = ['busy', 'idle1', 'idle2', 'idle3'];

function snapshotOf(projects = PROJECTS, active = ['busy']) {
  return H.snapshotOf({
    projects, tasks: active.map((p, i) => H.task('t' + i, p, 'running', { created_at: at(i) })),
    project_info: projects.map((name, i) => ({ name, max_parallel: 2, color: ['blue', 'teal', 'amber', 'green'][i % 4] })),
  });
}

test('UI-R12 idle projects are one row, never silently absent', async (t) => {
  const live = { snap: snapshotOf() };
  const daemon = await H.startDaemon({ snapshot: () => live.snap });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('1440x900: lanes plus idle chips account for every project', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.lane', viewport: DESKTOP });
    try {
      const names = await page.locator('.idle-projects .idle-chip').evaluateAll((ns) => ns.map((n) => n.textContent.trim()));
      assert.deepStrictEqual(names, ['idle1', 'idle2', 'idle3']);
      assert.strictEqual(await page.locator('.lane').count() + names.length, PROJECTS.length);
      assert.match(await page.locator('.idle-projects').innerText(), /^Idle:/);
      assert.strictEqual(await page.locator('.idle-chip').first().getAttribute('title'), '0 of 2 slots');
      const h = await page.locator('.idle-projects').evaluate((n) => n.getBoundingClientRect().height);
      assert.strictEqual(h, 32);
    } finally { await context.close(); }
  });

  await t.test('a project that becomes active leaves the idle row and gets its lane', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.lane', viewport: DESKTOP });
    try {
      live.snap = snapshotOf(PROJECTS, ['busy', 'idle2']);
      await page.reload();
      await page.waitForSelector('.lane[data-project="idle2"]');
      const names = await page.locator('.idle-chip').evaluateAll((ns) => ns.map((n) => n.textContent.trim()));
      assert.deepStrictEqual(names, ['idle1', 'idle3']);
    } finally { live.snap = snapshotOf(); await context.close(); }
  });

  await t.test('390x844: the Projects tab shows the Idle line without overflow', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.mproj', viewport: PHONE, hasTouch: true, isMobile: true });
    try {
      assert.strictEqual((await page.locator('.idle-line').innerText()).trim(), 'Idle: idle1, idle2, idle3');
      assert.strictEqual(await page.locator('.mproj').count(), 1);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'no horizontal overflow');
    } finally { await context.close(); }
  });

  await t.test('1440x900: every project with a lane renders no idle row', async () => {
    live.snap = snapshotOf(PROJECTS, PROJECTS);
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.lane', viewport: DESKTOP });
    try {
      assert.strictEqual(await page.locator('.lane').count(), PROJECTS.length);
      assert.strictEqual(await page.locator('.idle-projects').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('every project idle: both layouts still list them all', async () => {
    live.snap = snapshotOf(PROJECTS, []);
    const d = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.idle-projects', viewport: DESKTOP });
    try {
      assert.deepStrictEqual(await d.page.locator('.idle-chip').evaluateAll((ns) => ns.map((n) => n.textContent.trim())), PROJECTS);
    } finally { await d.context.close(); }
    const m = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '.idle-line', viewport: PHONE, hasTouch: true, isMobile: true });
    try {
      assert.strictEqual((await m.page.locator('.idle-line').innerText()).trim(), 'Idle: ' + PROJECTS.join(', '));
    } finally { await m.context.close(); }
  });
});
