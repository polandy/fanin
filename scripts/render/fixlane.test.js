'use strict';
// SCENARIOS UI-R44: the shared "Fix lane…" action on the task page, in the pipeline inspector and on the phone task page
// (the phone pipeline's card sheet), in a real browser at 1440x900, 1194x834 and 390x844, dark and light.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1440, height: 900 };
const TABLET = { width: 1194, height: 834 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const TARGET_PX = 44;
const REASON = 'blocks the release';
const SHOTS = process.env.FIXLANE_SHOTS || '';

// OFFERED are the tasks the action is offered for (queued, paused, blocked, parked, a waiting lane task); HIDDEN the rest.
const OFFERED = { q1: 'Fix lane…', p1: 'Fix lane…', b1: 'Fix lane…', k1: 'Fix lane…', l1: 'Start now…' };
const HIDDEN = ['r1', 'g1', 's1'];

function fresh() {
  const s = { lane: {}, now: {}, refuse: null, ack: null };
  s.tasks = () => [
    H.task('q1', 'p', 'queued', { title: 'Plain queued', created_at: H.at(1) }),
    H.task('p1', 'p', 'paused', { title: 'Paused one', created_at: H.at(2) }),
    H.task('r1', 'p', 'running', { title: 'Running one', created_at: H.at(3) }),
    H.task('b1', 'p', 'queued', { title: 'Blocked one', after: ['r1'], created_at: H.at(4), waiting: { kind: 'predecessor', short: 'after r1', text: 'waits on r1' } }),
    H.task('k1', 'p', 'queued', { title: 'Parked one', created_at: H.at(5), waiting: { kind: 'active_pr', short: 'PR limit', text: 'waits on the PR limit' } }),
    H.task('g1', 'p', 'gating', { title: 'Gating one', pr: 9, created_at: H.at(6) }),
    H.task('l1', 'p', 'queued', { title: 'Waits in the lane', fix_lane: true, created_at: H.at(7) }),
    H.task('s1', 'p', 'queued', { title: 'Starts now', fix_lane: true, start_now: true, created_at: H.at(8) }),
  ].map((t) => ({ ...t, fix_lane: t.fix_lane || !!s.lane[t.id] || undefined, start_now: t.start_now || !!s.now[t.id] || undefined }));
  s.snapshot = () => H.snapshotOf({ projects: ['p'], tasks: s.tasks() });
  s.command = ({ url, body }) => {
    const m = /\/tasks\/([^/]+)\/expedite$/.exec(url);
    if (!m) return null;
    if (s.refuse) return { status: 409, body: H.apiError('conflict', s.refuse) };
    if (s.ack && !body.force) return { status: 200, body: s.ack };
    s.lane[m[1]] = true;
    if (body.now) s.now[m[1]] = true;
    return { status: 200, body: { status: 'ok', detail: body.now ? 'in the fix lane, starts now' : 'in the fix lane' } };
  };
  return s;
}

// inspect shows task id in the inspector (desktop) through the app's own module.
const inspect = (page, id) => page.evaluate(async (i) => (await import('/pipeline-drawer.js')).pipeSelect(i), id);
const now = (scope) => scope + ' .now';

test('UI-R44 the Fix lane… action on every view', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot: () => s.snapshot(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const reset = () => { s = fresh(); daemon.posts.length = 0; };
  const taskPage = (id, fn, ctx = { viewport: DESKTOP }) => H.withPage(browser, daemon.base, { hash: '#task/' + id, ready: '#taskpage[data-ready]', ...ctx }, fn);
  const board = (fn, ctx = { viewport: DESKTOP }) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', ...ctx }, fn);

  await t.test('1440 task page: shown for queued, paused, blocked and parked; Start now only for a waiting lane task; hidden otherwise', async () => {
    reset();
    for (const [id, label] of Object.entries(OFFERED)) {
      await taskPage(id, async ({ page, errors }) => {
        const b = page.locator(now('#taskpage') + ' .qa-expedite');
        assert.strictEqual(await b.innerText(), label, id);
        assert.match(await b.getAttribute('aria-label'), label === 'Start now…' ? /^Start l1 now…$/ : new RegExp('^Take ' + id + ' into the fix lane…$'));
        assert.deepStrictEqual(errors, []);
      });
    }
    for (const id of HIDDEN) {
      await taskPage(id, async ({ page }) => {
        assert.strictEqual(await page.locator('#taskpage .qa-expedite').count(), 0, id + ' has no fix lane action');
      });
    }
  });

  await t.test('1440 inspector: the same action and the same rule', async () => {
    reset();
    await board(async ({ page, errors }) => {
      for (const [id, label] of Object.entries(OFFERED)) {
        await inspect(page, id);
        await page.locator('#drawer .now').waitFor();
        assert.strictEqual(await page.locator(now('#drawer') + ' .qa-expedite').innerText(), label, id);
      }
      for (const id of HIDDEN) {
        await inspect(page, id);
        await page.locator('#drawer .now').waitFor();
        assert.strictEqual(await page.locator('#drawer .qa-expedite').count(), 0, id);
      }
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1440 task page: an empty reason sends nothing, Cancel sends nothing, start now is on by default', async () => {
    reset();
    await taskPage('q1', async ({ page }) => {
      await page.locator('#taskpage .qa-expedite').click();
      const bar = page.locator('#taskpage .fl-bar');
      assert.match(await bar.innerText(), /cannot be undone/);
      assert.ok(await bar.locator('.qa-exp-now').isChecked(), 'start now is checked');
      assert.ok(await bar.locator('.qa-exp-go').isDisabled());
      await bar.locator('#qv-exp-reason').fill('   ');
      await page.keyboard.press('Enter');
      assert.ok(await bar.locator('.qa-exp-go').isDisabled(), 'blanks are no reason');
      await bar.locator('.qa-exp-cancel').click();
      assert.strictEqual(await page.locator('#taskpage .fl-bar').count(), 0);
      assert.deepStrictEqual(daemon.posts, [], 'nothing was sent');
    });
  });

  await t.test('1440 task page: confirming posts reason and start now; the task then offers nothing', async () => {
    reset();
    await taskPage('k1', async ({ page }) => {
      await page.locator('#taskpage .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator('#taskpage .fl-bar .qa-exp-go').click();
      await page.locator('#taskpage .fl-done').waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/tasks/k1/expedite', { reason: REASON, now: true }]]);
      assert.match(await page.locator('#taskpage .fl-done').innerText(), /k1 is in the fix lane and starts at the next pass/);
      await page.waitForFunction(() => !document.querySelector('#taskpage .qa-expedite'));
    });
  });

  await t.test('1440 inspector: unchecked start now sends only the lane; a lane task then offers Start now', async () => {
    reset();
    await board(async ({ page }) => {
      await inspect(page, 'p1');
      await page.locator('#drawer .qa-expedite').click();
      await page.locator('#drawer .qa-exp-now').uncheck();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.keyboard.press('Enter');
      await page.locator('#drawer .fl-done').waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ reason: REASON }]);
      await page.waitForFunction(() => document.querySelector('#drawer .qa-expedite')?.textContent === 'Start now…');
      await page.locator('#drawer .qa-expedite').click();
      assert.match(await page.locator('#drawer .fl-bar').innerText(), /Start p1 now\?/);
      assert.strictEqual(await page.locator('#drawer .qa-exp-now').count(), 0, 'Start now needs no checkbox');
    });
  });

  await t.test('1440: a refusal, an unreachable daemon and a duplicate show in the confirm bar', async () => {
    reset();
    s.refuse = 'task q1 is running; expedite takes a queued or paused task';
    await taskPage('q1', async ({ page }) => {
      await page.locator('#taskpage .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator('#taskpage .qa-exp-go').click();
      const err = page.locator('#taskpage .fl-bar .fl-error');
      await err.waitFor();
      assert.match(await err.innerText(), /q1 was not changed: .*running/);
      assert.strictEqual(await err.getAttribute('role'), 'alert');
      assert.ok(await page.locator('#taskpage .qa-exp-go').isEnabled(), 'the owner can try again');
    });
    reset();
    await taskPage('q1', async ({ page }) => {
      await page.route('**/api/v1/tasks/q1/expedite', (r) => r.abort('connectionrefused'));
      await page.locator('#taskpage .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator('#taskpage .qa-exp-go').click();
      await page.locator('#taskpage .fl-bar .fl-error').waitFor();
      assert.match(await page.locator('#taskpage .fl-bar .fl-error').innerText(), /q1 was not changed: The daemon is unreachable/);
    });
    reset();
    s.ack = { status: 'ok', detail: 'duplicate of fix task l1: same cause; pass force to enter the lane anyway' };
    await taskPage('q1', async ({ page }) => {
      await page.locator('#taskpage .qa-expedite').click();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator('#taskpage .qa-exp-go').click();
      await page.locator('#taskpage .fl-dup').waitFor();
      assert.match(await page.locator('#taskpage .fl-dup').innerText(), /q1 was not expedited: duplicate of fix task l1/);
      await page.locator('#taskpage .qa-exp-force').click();
      await page.locator('#taskpage .fl-done').waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ reason: REASON, now: true }, { reason: REASON, now: true, force: true }]);
    });
  });

  for (const [name, ctx] of [['1440', { viewport: DESKTOP }], ['1194', { viewport: TABLET }], ['390', PHONE]]) {
    for (const scheme of ['light', 'dark']) {
      await t.test(name + ' ' + scheme + ': the confirm fits, targets are 44 px, nothing scrolls sideways, axe finds nothing', async () => {
        reset();
        const check = async ({ page, errors }, scope, shot) => {
          await page.locator(scope + ' .qa-expedite').click();
          await page.locator(scope + ' .fl-bar').waitFor();
          const small = await page.evaluate(([sel, min]) => [...document.querySelectorAll(sel + ' .fl-bar button, ' + sel + ' .fl-bar input:not([type=checkbox]), ' + sel + ' .fl-now, ' + sel + ' .qa-expedite')]
            .filter((n) => n.getClientRects().length).map((n) => [n.className || n.id, Math.round(n.getBoundingClientRect().height)]).filter(([, h]) => h < min), [scope, TARGET_PX]);
          assert.deepStrictEqual(small, [], scope);
          assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), 'no sideways scroll');
          await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
          const v = await page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
            .map((x) => x.id + ': ' + x.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
          assert.deepStrictEqual(v, []);
          if (SHOTS) await page.screenshot({ path: SHOTS + '/fixlane-' + shot + '-' + name + '-' + scheme + '.png' });
          assert.deepStrictEqual(errors, []);
        };
        await taskPage('k1', (o) => check(o, '#taskpage', 'taskpage'), { ...ctx, colorScheme: scheme });
        if (name === '390') return;
        await board(async (o) => {
          await inspect(o.page, 'q1');
          await o.page.locator('#drawer .now').waitFor();
          await check(o, '#drawer', 'inspector');
        }, { ...ctx, colorScheme: scheme });
      });
    }
  }

  await t.test('390 phone: a pipeline row opens the task page, whose Now box has the action', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#main > *', ...PHONE }, async ({ page, errors }) => {
      await page.evaluate(async () => (await import('/pipeline-drawer.js')).pipeSelect('p1'));
      await page.locator('#taskpage[data-ready]').waitFor();
      await page.locator('#taskpage .qa-expedite').tap();
      await page.locator('#qv-exp-reason').fill(REASON);
      await page.locator('#taskpage .qa-exp-go').tap();
      await page.locator('#taskpage .fl-done').waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/p1/expedite']);
      assert.deepStrictEqual(errors, []);
    });
  });
});
