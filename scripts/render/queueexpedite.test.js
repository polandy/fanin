'use strict';
// SCENARIOS UI-R34, UI-R44: the shared Fix lane… action from the Queue view's action bar with an inline confirm, in a real browser at 1400 px and 390 px.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;
const REASON = 'blocks the release';

const tasks = () => [
  H.task('q1', 'p', 'queued', { title: 'First' }),
  H.task('q2', 'p', 'queued', { title: 'Urgent', priority: 'high' }),
  H.task('q3', 'p', 'queued', { title: 'Third' }),
  H.task('f1', 'p', 'queued', { title: 'Already a fix', fix_lane: true }),
];
const snapshot = () => H.snapshotOf({ projects: ['p'], tasks: tasks() });
const TITLES = { q1: 'First', q2: 'Urgent', q3: 'Third', f1: 'Already a fix' };

// fresh is a stub queue that applies expedite like the API: the task joins the fix lane, behind the lane's tasks.
function fresh() {
  const s = {
    ready: [{ id: 'f1', priority: 'normal', rank: 512, fix_lane: true }, { id: 'q2', priority: 'high', rank: 1024 }, { id: 'q1', priority: 'normal', rank: 2048 }, { id: 'q3', priority: 'normal', rank: 3072 }],
    refuse: null, ack: null,
  };
  const lane = (t) => (t.fix_lane ? 0 : t.priority === 'high' ? 1 : 2);
  const order = () => [...s.ready].sort((a, b) => lane(a) - lane(b) || a.rank - b.rank);
  s.queue = () => ({ projects: [{ project: 'p', paused: false, slots: 0, max_parallel: 2, entries: order().map((t, i) => ({
    id: t.id, title: TITLES[t.id], priority: t.priority, rank: t.rank, position: i + 1, fix_lane: t.fix_lane || undefined })) }] });
  s.command = ({ url, body }) => {
    if (s.refuse) return { status: 409, body: H.apiError('conflict', s.refuse) };
    if (s.ack) return { status: 200, body: s.ack };
    const m = /\/tasks\/([^/]+)\/expedite$/.exec(url);
    if (!body.reason) return { status: 400, body: H.apiError('bad_request', 'reason required') };
    s.ready.find((x) => x.id === m[1]).fix_lane = true;
    return null;
  };
  s.ids = () => order().map((t) => t.id);
  return s;
}

const readyIds = (page) => page.locator('.qv-proj[data-project="p"] .qv-row[data-id]').evaluateAll((rs) => rs.map((r) => r.dataset.id));
const settled = (page, ids) => page.waitForFunction((want) => [...document.querySelectorAll('.qv-proj[data-project="p"] .qv-row[data-id]')]
  .map((r) => r.dataset.id).join() === want, ids.join());
const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height, b: r.bottom, r: r.right }; });
const actions = (id) => '.qv-acts[data-for="' + id + '"]';
const confirmBar = (id) => '.qv-confirm[data-for="' + id + '"]';
const open = async (page, id) => {
  const b = page.locator('.qv-row[data-id="' + id + '"] .qv-act');
  if ((await b.getAttribute('aria-expanded')) !== 'true') await b.click();
};

test('UI-R34 expedite from the Queue view with an inline confirm', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot, queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desk = (hash, fn, extra = {}) => H.withPage(browser, daemon.base, { hash, ready: READY, viewport: DESKTOP, ...extra }, fn);
  const phone = (hash, fn) => H.withPage(browser, daemon.base, { hash, ready: READY, ...PHONE }, fn);
  const reset = () => { s = fresh(); daemon.posts.length = 0; };

  await t.test('1400: Expedite opens an inline confirm that needs a reason and says it cannot be undone', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await open(page, 'f1');
      assert.strictEqual(await page.locator(actions('f1') + ' .qa-expedite').innerText(), 'Start now…', 'a fix lane task that waits offers only Start now');
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      const bar = page.locator(confirmBar('q3'));
      assert.ok(await bar.isVisible());
      assert.match(await bar.innerText(), /cannot be undone/);
      assert.strictEqual(await page.locator('.qv-row[data-id="q3"] + .qv-acts + .qv-confirm').count(), 1, 'directly under the row');
      assert.ok(await bar.locator('.qa-exp-go').isDisabled(), 'no reason, no expedite');
      await bar.locator('#qv-exp-reason').fill('   ');
      assert.ok(await bar.locator('.qa-exp-go').isDisabled(), 'blanks are no reason');
      await bar.locator('.qa-exp-cancel').click();
      assert.strictEqual(await page.locator('.qv-confirm').count(), 0);
      assert.deepStrictEqual(daemon.posts, [], 'cancel sends nothing');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: confirming posts the reason, the row moves into the fix lane band, no Undo is offered', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await page.evaluate(() => { window.__flip = false; new MutationObserver(() => { if (document.querySelector('[data-flip]')) window.__flip = true; }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-flip'] }); });
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator(confirmBar('q3') + ' .qa-exp-go').click();
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/q3/expedite', body: { reason: REASON, now: true } }], 'start now is on by default');
      assert.ok(await page.locator('.qv-row[data-id="q3"]').getByText('fix lane').isVisible(), 'the row carries the fix lane mark');
      assert.match(await page.locator('.qv-effect').innerText(), /q3 expedited into the fix lane: pick #2 \(was #4\).*cannot be undone/);
      assert.strictEqual(await page.locator('#qv-toast').count(), 0, 'an expedite has no Undo');
      assert.strictEqual(await page.locator('.qv-confirm').count(), 0);
      assert.ok(await page.evaluate(() => window.__flip), 'the row slid to its place');
      assert.deepStrictEqual(errors, []);
    }, { reducedMotion: 'no-preference' });
  });

  await t.test('1400: Enter in the reason confirms, a refusal leaves the row and says why', async () => {
    reset();
    s.refuse = 'task q3 is not queued';
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.keyboard.press('Enter');
      await page.locator(confirmBar('q3') + ' .fl-error').waitFor();
      assert.match(await page.locator(confirmBar('q3') + ' .fl-error').innerText(), /q3 was not changed.*not queued/, 'the cause shows in the confirm');
      assert.deepStrictEqual(await readyIds(page), ['f1', 'q2', 'q1', 'q3']);
    });
  });

  await t.test('1400: a duplicate answer keeps the row and names the open fix task', async () => {
    reset();
    s.ack = { status: 'ok', detail: 'duplicate of fix task f1: same cause' };
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator(confirmBar('q3') + ' .qa-exp-go').click();
      await page.locator(confirmBar('q3') + ' .fl-dup').waitFor();
      assert.match(await page.locator(confirmBar('q3') + ' .fl-dup').innerText(), /q3 was not expedited: duplicate of fix task f1/);
      assert.deepStrictEqual(await readyIds(page), ['f1', 'q2', 'q1', 'q3']);
      s.ack = null;
      await page.locator(confirmBar('q3') + ' .qa-exp-force').click();
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.deepStrictEqual(daemon.posts.map((x) => x.body), [{ reason: REASON, now: true }, { reason: REASON, now: true, force: true }], 'the force option resends with force');
    });
  });

  await t.test('1400: a double press or double Enter sends one expedite and the confirm is inert while it runs', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator(confirmBar('q3') + ' .qa-exp-go').dblclick();
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.strictEqual(daemon.posts.length, 1, 'two presses, one POST');
      assert.strictEqual(await page.locator('.fl-error').count(), 0, 'no false refusal');
    });
    reset();
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.evaluate(() => { const i = document.getElementById('qv-exp-reason'); for (let n = 0; n < 2; n++) i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })); });
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.strictEqual(daemon.posts.length, 1, 'two Enters, one POST');
    });
  });

  await t.test('1400: Cancel and a finished expedite return focus to the row\'s Actions button', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator(confirmBar('q3') + ' .qa-exp-cancel').click();
      assert.strictEqual(await page.evaluate(() => document.activeElement.className), 'qv-act', 'cancel');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator(confirmBar('q3') + ' .qa-exp-go').click();
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.strictEqual(await page.evaluate(() => document.activeElement.closest('.qv-row')?.dataset.id + ':' + document.activeElement.className), 'q3:qv-act', 'done');
    });
  });

  await t.test('390 phone: the confirm fits, targets are 44 px, nothing scrolls sideways', async () => {
    reset();
    await phone('#queue', async ({ page, errors }) => {
      await page.locator('.qv-row[data-id="q3"] .qv-act').tap();
      await page.locator(actions('q3') + ' .qa-expedite').tap();
      const small = await page.evaluate((min) => [...document.querySelectorAll('.qv-confirm button, .qv-confirm input:not([type=checkbox]), .qv-confirm .fl-now')]
        .filter((n) => n.getClientRects().length).map((n) => [n.className || n.id, n.getBoundingClientRect().height]).filter(([, h]) => h < min), TARGET_PX);
      assert.deepStrictEqual(small, []);
      const bar = await box(page, confirmBar('q3'));
      assert.ok(bar.r <= 391 && bar.x >= 0, 'the confirm fits the screen');
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), 'no sideways scroll');
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator(confirmBar('q3') + ' .qa-exp-go').tap();
      await settled(page, ['f1', 'q3', 'q2', 'q1']);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('UI-R14a axe-core finds no violation with the confirm open', async () => {
    const axe = async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-expedite').click();
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
      return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
        .map((v) => v.id + ': ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
    };
    reset();
    assert.deepStrictEqual(await desk('#queue', axe), []);
    reset();
    assert.deepStrictEqual(await phone('#queue', axe), []);
  });
});
