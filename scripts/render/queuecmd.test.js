'use strict';
// SCENARIOS UI-R58: the owner queue commands (priority incl. low, move top/bottom/before/after, lane) behind one inline
// confirm on the task page and in the Queue view, in a real browser at 1400, 1194 and 390 px, with the refused cases.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const TABLET = { width: 1194, height: 834 };
const SMALL = { viewport: { width: 360, height: 800 }, isMobile: true, hasTouch: true };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;
const RANK = { high: 0, normal: 1, low: 2 };

function fresh() {
  const s = { tasks: [
    { id: 'q1', priority: 'normal', rank: 1024, lane: 'web' }, { id: 'q2', priority: 'high', rank: 2048, lane: 'web' },
    { id: 'q3', priority: 'normal', rank: 3072, lane: 'web' }], refuse: null };
  const order = () => [...s.tasks].sort((a, b) => RANK[a.priority] - RANK[b.priority] || a.rank - b.rank);
  s.ids = () => order().map((t) => t.id);
  s.snapshot = () => H.snapshotOf({ projects: ['p'], tasks: [...s.tasks.map((t) => H.task(t.id, 'p', 'queued', { title: 'T ' + t.id, priority: t.priority, lane: t.lane, fix_lane: t.fix_lane })),
    H.task('r1', 'p', 'running', { title: 'Runs' })],
  project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue', lanes: ['web', 'api'], default_lane: 'web' }] });
  s.queue = () => ({ projects: [{ project: 'p', paused: false, slots: 0, max_parallel: 2, entries: order().map((t, i) => ({
    id: t.id, title: 'T ' + t.id, priority: t.priority, rank: t.rank, position: i + 1, fix_lane: t.fix_lane })) }] });
  s.command = ({ url, body }) => {
    const m = /\/tasks\/([^/]+)\/(priority|move|lane)$/.exec(url);
    if (!m) return null;
    if (s.refuse) return { status: s.refuse[0], body: H.apiError(s.refuse[1], s.refuse[2]) };
    const t = s.tasks.find((x) => x.id === m[1]);
    if (m[2] === 'priority') t.priority = body.priority;
    if (m[2] === 'lane') t.lane = body.lane;
    if (m[2] === 'move') {
      const rest = order().filter((x) => x.id !== t.id);
      const ref = rest.findIndex((x) => x.id === body.ref);
      const at = { top: 0, bottom: rest.length, before: ref, after: ref + 1 }[body.place];
      t.rank = at === 0 ? rest[0].rank - 1 : at >= rest.length ? rest[rest.length - 1].rank + 1 : (rest[at - 1].rank + rest[at].rank) / 2;
    }
    return { status: 200, body: { status: 'ok', detail: m[2] + ' ' + (body.priority || body.place || body.lane) } };
  };
  return s;
}

const ids = (page) => page.locator('.qv-proj[data-project="p"] .qv-row[data-id]').evaluateAll((rs) => rs.map((r) => r.dataset.id).filter((i) => i !== 'r1'));
const settled = (page, want) => page.waitForFunction((w) => [...document.querySelectorAll('.qv-proj[data-project="p"] .qv-row[data-id]')]
  .map((r) => r.dataset.id).filter((i) => i !== 'r1').join() === w, want.join());
const bar = (id) => '.qc-bar[data-for="' + id + '"]';
const openBar = async (page, id) => {
  const b = page.locator('.qv-row[data-id="' + id + '"] .qv-act');
  if ((await b.getAttribute('aria-expanded')) !== 'true') await b.click();
  await page.locator('.qv-acts[data-for="' + id + '"] .qa-queue').click();
  await page.locator(bar(id)).waitFor();
};
const pick = (page, id, cmd) => page.locator(bar(id) + ' [data-cmd="' + cmd + '"]').click();
const noSideways = (page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth
  && ![...document.querySelectorAll('body *')].some((n) => n.getClientRects().length && n.getBoundingClientRect().right > document.documentElement.clientWidth + 1));

test('UI-R58 queue commands behind one confirm', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot: () => s.snapshot(), queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const reset = () => { s = fresh(); daemon.posts.length = 0; };
  const view = (hash, ready, ctx, fn) => H.withPage(browser, daemon.base, { hash, ready, ...ctx }, fn);
  const queue = (fn, ctx = { viewport: DESKTOP }) => view('#queue', READY, ctx, fn);
  const taskPage = (id, fn, ctx = { viewport: DESKTOP }) => view('#task/' + id, '#taskpage[data-ready]', ctx, fn);

  await t.test('1400 Queue view: priority low names the change and sends nothing until Apply', async () => {
    reset();
    await queue(async ({ page, errors }) => {
      await openBar(page, 'q1');
      await pick(page, 'q1', 'priority');
      await page.locator(bar('q1') + ' .qc-priority').selectOption('low');
      assert.match(await page.locator(bar('q1') + ' .qc-sum').innerText(), /Set q1 from normal to low\?.*after every high and normal task/);
      assert.deepStrictEqual(daemon.posts, [], 'choosing sends nothing');
      await page.locator(bar('q1') + ' .qa-qc-go').click();
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/q1/priority', body: { priority: 'low' } }]);
      assert.match(await page.locator('.qv-effect').innerText(), /q1 changed: priority low/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400 Queue view: move bottom, top, before and after', async () => {
    reset();
    s.tasks[1].priority = 'normal';
    await queue(async ({ page }) => {
      await openBar(page, 'q1');
      await pick(page, 'q1', 'move');
      await page.locator(bar('q1') + ' .qc-place').selectOption('bottom');
      await page.locator(bar('q1') + ' .qa-qc-go').click();
      await settled(page, ['q2', 'q3', 'q1']);
      await openBar(page, 'q2');
      await pick(page, 'q2', 'move');
      await page.locator(bar('q2') + ' .qc-place').selectOption('after');
      await page.locator(bar('q2') + ' .qc-ref').selectOption('q3');
      assert.match(await page.locator(bar('q2') + ' .qc-sum').innerText(), /Move q2 after q3 of its priority lane/);
      await page.locator(bar('q2') + ' .qa-qc-go').click();
      await settled(page, ['q3', 'q2', 'q1']);
      await openBar(page, 'q1');
      await pick(page, 'q1', 'move');
      await page.locator(bar('q1') + ' .qc-place').selectOption('before');
      await page.locator(bar('q1') + ' .qc-ref').selectOption('q3');
      await page.locator(bar('q1') + ' .qa-qc-go').click();
      await settled(page, ['q1', 'q3', 'q2']);
      await openBar(page, 'q3');
      await pick(page, 'q3', 'move');
      await page.locator(bar('q3') + ' .qa-qc-go').click();
      await settled(page, ['q3', 'q1', 'q2']);
      assert.deepStrictEqual(daemon.posts.map((x) => x.body), [{ place: 'bottom' }, { place: 'after', ref: 'q3' }, { place: 'before', ref: 'q3' }, { place: 'top' }]);
    });
  });

  await t.test('1400 Queue view: lane changes, an unchanged choice cannot be applied', async () => {
    reset();
    await queue(async ({ page }) => {
      await openBar(page, 'q3');
      await pick(page, 'q3', 'lane');
      assert.ok(await page.locator(bar('q3') + ' .qa-qc-go').isDisabled(), 'no lane chosen');
      await page.locator(bar('q3') + ' .qc-lane').selectOption('web');
      assert.ok(await page.locator(bar('q3') + ' .qa-qc-go').isDisabled(), 'the lane it is in already');
      await page.locator(bar('q3') + ' .qc-lane').selectOption('api');
      assert.match(await page.locator(bar('q3') + ' .qc-sum').innerText(), /Move q3 to lane api \(now web\)/);
      await page.locator(bar('q3') + ' .qa-qc-go').click();
      await page.locator('.qv-effect').waitFor();
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/q3/lane', body: { lane: 'api' } }]);
    });
  });

  await t.test('1400 Queue view: a refusal (owner only, invalid lane) stays in the bar and the order is kept', async () => {
    reset();
    for (const [status, code, msg, want] of [[403, 'forbidden', 'owner only', /q3 was not changed.*owner only/], [400, 'bad_request', 'lane "zz" is not a lane of p', /q3 was not changed.*lane "zz"/]]) {
      s.refuse = [status, code, msg];
      await queue(async ({ page }) => {
        await openBar(page, 'q3');
        await pick(page, 'q3', 'lane');
        await page.locator(bar('q3') + ' .qc-lane').selectOption('api');
        await page.locator(bar('q3') + ' .qa-qc-go').click();
        await page.locator(bar('q3') + ' .fl-error').waitFor();
        assert.match(await page.locator(bar('q3') + ' .fl-error').innerText(), want);
        assert.deepStrictEqual(await ids(page), ['q2', 'q1', 'q3']);
        assert.ok(await page.locator(bar('q3') + ' .qa-qc-go').isEnabled(), 'the owner can send again');
      });
    }
  });

  for (const [side, lane, want] of [['fix lane', true, 'No other ready task of p in the fix lane to place it by.'],
    ['normal', false, 'No other ready task of p outside the fix lane to place it by.']]) {
    await t.test('UI-R58 before with no other task on its side names the cause and Apply is off: ' + side + ' task', async () => {
      reset();
      // q3 is alone on its side of the fix lane edge.
      s.tasks.forEach((x) => { x.fix_lane = x.id === 'q3' ? lane : !lane; });
      const why = bar('q3') + ' .qc-sum[role="status"]';
      const openMove = async (page) => {
        await page.locator('#taskpage .now .qa-queue').click();
        await pick(page, 'q3', 'move');
        await page.locator(bar('q3') + ' .qc-place').selectOption('before');
      };
      const off = async (page) => {
        assert.strictEqual(await page.locator(bar('q3') + ' .qc-ref').count(), 0, 'no empty select');
        assert.ok(await page.locator(bar('q3') + ' .qa-qc-go').isDisabled());
      };
      await taskPage('q3', async ({ page, errors }) => {
        let release;
        const held = new Promise((resolve) => { release = resolve; });
        await page.route('**/api/v1/queue', async (route) => { await held; await route.continue(); });
        await openMove(page);
        assert.strictEqual(await page.locator(why).innerText(), 'Reading the queue…');
        await off(page);
        release();
        await page.locator(why).filter({ hasText: 'No other ready task' }).waitFor();
        for (const place of ['before', 'after']) {
          await page.locator(bar('q3') + ' .qc-place').selectOption(place);
          assert.strictEqual(await page.locator(why).innerText(), want);
          assert.strictEqual(await page.locator(bar('q3') + ' .qc-sum').count(), 1, 'no sentence about a move that cannot be');
          await off(page);
        }
        assert.deepStrictEqual(daemon.posts, []);
        assert.deepStrictEqual(errors, []);
      });
      await taskPage('q3', async ({ page }) => {
        await page.route('**/api/v1/queue', (route) => route.fulfill({ status: 500, body: '' }));
        const failed = page.waitForResponse('**/api/v1/queue');
        await page.locator('#taskpage .now .qa-queue').click();
        await failed;
        await page.locator(bar('q3') + ' .fl-error').waitFor();
        await pick(page, 'q3', 'move');
        await page.locator(bar('q3') + ' .qc-place').selectOption('before');
        assert.match(await page.locator(bar('q3') + ' .fl-error').innerText(), /q3 cannot be placed: the queue could not be read \(the queue answered 500\)/);
        assert.strictEqual(await page.locator(why).count(), 0, 'no sentence after a failed read');
        await off(page);
      });
    });
  }

  await t.test('1400 task page: Queue… sets low, hidden for a running task, refusal shows in the bar', async () => {
    reset();
    await taskPage('q3', async ({ page, errors }) => {
      await page.locator('#taskpage .now .qa-queue').click();
      await page.locator('#taskpage ' + bar('q3')).waitFor();
      await pick(page, 'q3', 'priority');
      await page.locator(bar('q3') + ' .qc-priority').selectOption('low');
      await page.locator(bar('q3') + ' .qa-qc-go').click();
      await page.locator('#taskpage .qc-done').waitFor();
      assert.match(await page.locator('#taskpage .qc-done').innerText(), /q3 changed: priority low/);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/q3/priority', body: { priority: 'low' } }]);
      assert.deepStrictEqual(errors, []);
    });
    await taskPage('r1', async ({ page }) => {
      assert.strictEqual(await page.locator('#taskpage .qa-queue').count(), 0, 'a running task has no queue commands');
    });
    reset();
    s.refuse = [409, 'conflict', 'task q3 is not queued'];
    await taskPage('q3', async ({ page }) => {
      await page.locator('#taskpage .now .qa-queue').click();
      await pick(page, 'q3', 'move');
      await page.locator(bar('q3') + ' .qa-qc-go').click();
      await page.locator('#taskpage .fl-error').waitFor();
      assert.match(await page.locator('#taskpage .fl-error').innerText(), /q3 was not changed.*not queued/);
    });
  });

  for (const [name, ctx] of [['1194', { viewport: TABLET }], ['390', PHONE], ['360', SMALL]]) {
    await t.test(name + ': the bar fits, targets are 44 px, nothing scrolls sideways, task page and Queue view', async () => {
      reset();
      const check = async (page) => {
        await pick(page, 'q3', 'move');
        await page.locator(bar('q3') + ' .qc-place').selectOption('before');
        const small = await page.evaluate((min) => [...document.querySelectorAll('.qc-bar button, .qc-bar select')]
          .filter((n) => n.getClientRects().length).map((n) => [n.className, n.getBoundingClientRect().height]).filter(([, h]) => h < min), TARGET_PX);
        assert.deepStrictEqual(small, []);
        assert.ok(await noSideways(page), 'no sideways scroll');
      };
      await taskPage('q3', async ({ page, errors }) => {
        await page.locator('#taskpage .now .qa-queue').click();
        await check(page);
        assert.deepStrictEqual(errors, []);
      }, ctx);
      await queue(async ({ page }) => {
        await page.locator('.qv-row[data-id="q3"] .qv-act').click();
        await page.locator('.qv-acts[data-for="q3"] .qa-queue').click();
        await check(page);
      }, ctx);
    });
  }
});
