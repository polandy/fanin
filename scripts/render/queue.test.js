'use strict';
// SCENARIOS UI-R23: the queued tasks of a lane are one card in the Queued rail, with the next task and the way to the
// Queue view, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const WIDE = { width: 1440, height: 900 };
const NARROW = { width: 1100, height: 768 };
const READY = '#pipe[data-ready]';
const MAX_DOC_H = 2400;
const PROJECT = 'harbor';

const large = H.largeSnapshot;
const rail = (project) => '.lane[data-project="' + project + '"] .rail-card[data-rail="queued"]';

test('UI-R23 the queued rail of a lane', async (t) => {
  const live = { snap: large };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (viewport, fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: READY, viewport }, fn);
  const queued = large().tasks.filter((x) => x.project === PROJECT && x.stage === 'queued');

  await t.test('1440x900: the large fixture\'s queue is one card with its count, no card per queued task, the page under 2400 px', async () => {
    await open(WIDE, async ({ page, errors }) => {
      assert.ok(queued.length >= 100);
      assert.match(await page.locator(rail(PROJECT) + ' .rail-n').innerText(), new RegExp('^' + queued.length + '\\s+queued'));
      const ids = new Set(queued.map((q) => q.id));
      const cards = await page.locator('#pipe .node').evaluateAll((ns) => ns.map((n) => n.dataset.id));
      assert.deepStrictEqual(cards.filter((id) => ids.has(id)), [], 'no queued task is a card');
      assert.strictEqual(await page.locator('svg.edges path.edge').evaluateAll((ps, s) => ps.filter((p) => s.includes(p.dataset.from) || s.includes(p.dataset.to)).length, [...ids]), 0);
      assert.ok(await page.evaluate(() => document.documentElement.scrollHeight) < MAX_DOC_H);
      assert.match(await page.locator(rail(PROJECT) + ' .fold-why').first().innerText(), /in chains|ready/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1440x900: the next task selects it in the inspector, the link opens the project\'s Queue view', async () => {
    await open(WIDE, async ({ page }) => {
      const next = page.locator(rail(PROJECT) + ' .rail-next');
      const id = await next.getAttribute('data-id');
      assert.ok(queued.some((q) => q.id === id), id + ' is a queued task of ' + PROJECT);
      await next.click();
      await page.waitForFunction((t) => document.getElementById('drawer-title').textContent === t, queued.find((q) => q.id === id).title);
      assert.match(await next.getAttribute('class'), /\bsel\b/);
      assert.match(await page.locator(rail(PROJECT) + ' .rail-go').getAttribute('href'), new RegExp('^#queue.*' + PROJECT));
    });
  });

  await t.test('1100x768: the rail card does not overflow its column', async () => {
    await open(NARROW, async ({ page }) => {
      const b = await page.locator(rail(PROJECT)).evaluate((n) => ({ sw: n.scrollWidth, cw: n.clientWidth }));
      assert.ok(b.sw <= b.cw, `rail scrollWidth ${b.sw} > ${b.cw}`);
    });
  });
});
