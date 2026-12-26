'use strict';
// SCENARIOS UI-T3: typed links as buttons on a question and on the task page, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const AXE = require.resolve('axe-core/axe.min.js');
const VIEWPORTS = [{ width: 320, height: 700 }, { width: 390, height: 844 }, { width: 1440, height: 900 }];
const MOCKUP = { kind: 'mockup', label: 'Mockup: pricing page', url: 'https://forge.test/files/pricing.html' };
const PR = { kind: 'pull_request', label: 'Pull request #34', url: 'https://forge.test/o/r/pulls/34' };

const snapshotOf = () => H.snapshotOf({
  tasks: [H.task('mk1', 'p', 'needs_owner', { created_at: H.at(1) }), H.task('pl1', 'p', 'needs_owner', { created_at: H.at(2) }), H.task('lk1', 'p', 'done', { created_at: H.at(3) })],
  questions: [
    H.question('qm', 'mk1', { kind: 'mockup', question: 'Approve the mockup?', options: [{ label: 'Approve' }, { label: 'Reject' }], links: [MOCKUP, PR] }),
    H.question('qp', 'pl1', { question: 'Plain question?', options: [{ label: 'Yes' }, { label: 'No' }] }),
  ],
});

const detail = (id, extra) => ({ task: H.task(id, 'p', 'done', { created_at: H.at(3), ...extra }), runs: [], questions: [], verdicts: [], events: [] });

async function stub() {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.details.lk1 = detail('lk1', { links: [PR,
    { kind: 'result', label: 'Result', url: 'https://forge.test/results/1' },
    { kind: 'file', label: 'File: notes.txt', url: 'https://forge.test/files/notes.txt' },
    { kind: 'file', label: 'File: broken', url: '' }], result_url: 'https://forge.test/results/1', attachments: [{ name: 'notes.txt', url: 'https://forge.test/files/notes.txt' }] });
  return daemon;
}
const open = (browser, daemon, hash, viewport = VIEWPORTS[2]) => H.openPage(browser, daemon.base, { hash, ready: '#taskpage[data-ready]', viewport, bypassCSP: true });

test('UI-T3 typed links', async (t) => {
  const daemon = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('UI-T3 a mockup question shows the mockup button as primary with Look at it first', async () => {
    const { context, page, errors } = await open(browser, daemon, '#task/mk1');
    try {
      const btn = page.locator('.links a.btn.primary');
      assert.strictEqual(await btn.innerText(), 'Mockup: pricing page ↗');
      assert.strictEqual(await btn.getAttribute('aria-label'), 'Mockup: pricing page (opens in a new tab)');
      assert.deepStrictEqual([await btn.getAttribute('target'), await btn.getAttribute('rel'), await btn.getAttribute('href')], ['_blank', 'noopener', MOCKUP.url]);
      assert.match(await page.locator('.links').innerText(), /Look at it first\./);
      assert.strictEqual(await page.locator('.links a.btn').count(), 2);
      assert.strictEqual(await page.locator('.links a.btn.primary').count(), 1);
      assert.ok((await page.locator('.options .opt').count()) >= 2, 'the options are not blocked');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('UI-T3 after one press it reads opened and is no longer primary', async () => {
    const { context, page } = await open(browser, daemon, '#task/mk1');
    try {
      await page.route('https://forge.test/**', (r) => r.fulfill({ status: 200, body: 'x' }));
      await page.locator('.links a.btn.primary').evaluate((a) => a.addEventListener('click', (e) => e.preventDefault()));
      await page.locator('.links a.btn.primary').click();
      await page.waitForSelector('.links .opened');
      assert.strictEqual(await page.locator('.links a.btn.primary').count(), 0);
      assert.match(await page.locator('.links').innerText(), /opened/);
      assert.doesNotMatch(await page.locator('.links').innerText(), /Look at it first/);
    } finally { await context.close(); }
  });

  await t.test('UI-T3 the task page lists pull request, result and file buttons with the new-tab name', async () => {
    const { context, page } = await open(browser, daemon, '#task/lk1');
    try {
      const row = page.locator('.tp-links');
      assert.match(await row.innerText(), /^Links/);
      const got = await row.locator('a.btn').evaluateAll((as) => as.map((a) => [a.textContent, a.getAttribute('aria-label'), a.getAttribute('target')]));
      assert.deepStrictEqual(got, [['Pull request #34 ↗', 'Pull request #34 (opens in a new tab)', '_blank'],
        ['Result ↗', 'Result (opens in a new tab)', '_blank'], ['File: notes.txt ↗', 'File: notes.txt (opens in a new tab)', '_blank']]);
      assert.strictEqual(await page.locator('.tp-meta a[href="https://forge.test/results/1"], .tp-meta a[href$="notes.txt"]').count(), 0, 'no second result or file link');
    } finally { await context.close(); }
  });

  await t.test('UI-T3 a question without links draws no row and no empty box', async () => {
    const { context, page } = await open(browser, daemon, '#task/pl1');
    try {
      await page.waitForSelector('.options .opt');
      assert.strictEqual(await page.locator('.links').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('UI-T3 a link with an empty url is not drawn', async () => {
    const { context, page } = await open(browser, daemon, '#task/lk1');
    try {
      await page.waitForSelector('.tp-links a.btn');
      assert.strictEqual(await page.locator('.tp-links a.btn', { hasText: 'broken' }).count(), 0);
    } finally { await context.close(); }
  });

  await t.test('UI-T3 no sideways scroll at 320, 390 and 1440 px, and axe finds nothing', async () => {
    for (const viewport of VIEWPORTS) {
      for (const hash of ['#task/mk1', '#task/lk1']) {
        const { context, page } = await open(browser, daemon, hash, viewport);
        try {
          await page.waitForSelector('.links a.btn, .tp-links a.btn');
          await O.assertNoSidewaysScroll(page, `${hash} at ${viewport.width}px`);
          if (viewport.width < 1100) assert.ok((await page.locator('a.btn').evaluateAll((as) => Math.min(...as.map((a) => a.getBoundingClientRect().height)))) >= 44, 'buttons are 44 px high');
          if (viewport.width === 390) {
            await page.addScriptTag({ path: AXE });
            const bad = await page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations.map((v) => v.id));
            assert.deepStrictEqual(bad, [], hash);
          }
        } finally { await context.close(); }
      }
    }
  });
});
