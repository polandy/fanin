'use strict';
// SCENARIOS UI-R31: row actions, the details sheet and Undo in the Queue view, in a real browser at 1400 px and 390 px.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;

const tasks = () => [
  H.task('r1', 'p', 'running', { title: 'Running one' }),
  H.task('q1', 'p', 'queued', { title: 'Base of the chain' }),
  H.task('q2', 'p', 'queued', { title: 'Urgent fix', priority: 'high' }),
  H.task('q3', 'p', 'queued', { title: 'Asks first' }),
  H.task('w1', 'p', 'queued', { title: 'Second link', after: ['q1'] }),
  H.task('x1', 'q', 'queued', { title: 'Other project' }),
];
const snapshot = () => H.snapshotOf({ projects: ['p', 'q'], tasks: tasks() });
const TITLES = { q1: 'Base of the chain', q2: 'Urgent fix', q3: 'Asks first', x1: 'Other project' };

// fresh is a stub queue that applies a queue batch like the API (SCENARIOS OA-61): pick order is high first, then
// rank; the answer carries the revision and the inverse batch, and a batch for an old revision is refused as stale.
function fresh() {
  const s = {
    ready: [{ id: 'q2', priority: 'high', rank: 1024 }, { id: 'q1', priority: 'normal', rank: 2048 }, { id: 'q3', priority: 'normal', rank: 3072 }],
    waiting: [{ id: 'w1', priority: 'normal', rank: 4096 }],
    refuse: null,
    rev: 1,
  };
  const order = () => [...s.ready].sort((a, b) => (a.priority === 'high' ? 0 : 1) - (b.priority === 'high' ? 0 : 1) || a.rank - b.rank);
  s.queue = () => ({ projects: [
    { project: 'p', paused: false, slots: 1, max_parallel: 2, entries: [
      ...order().map((t, i) => ({ id: t.id, title: TITLES[t.id], priority: t.priority, rank: t.rank, position: i + 1,
        wait: { kind: 'slots_busy', class: 'self', short: 'slot full', text: 'slot full (detail)' } })),
      { id: 'w1', title: 'Second link', priority: s.waiting[0].priority, rank: s.waiting[0].rank, position: 0, after: ['q1'],
        wait: { kind: 'predecessor', class: 'self', short: 'blocked by q1', text: 'blocked by q1 (detail)', blocked_by: 'q1' } },
    ] },
    { project: 'q', paused: false, slots: 0, max_parallel: 1, entries: [{ id: 'x1', title: 'Other project', priority: 'normal', rank: 1024, position: 1 }] },
  ] });
  const all = () => [...s.ready, ...s.waiting];
  const byRank = () => all().sort((a, b) => a.rank - b.rank).map((x) => x.id);
  const move = (t, body) => {
    const others = all().filter((x) => x !== t).sort((a, b) => a.rank - b.rank);
    if (body.place === 'top') t.rank = others[0].rank - 1024;
    else if (body.place === 'bottom') t.rank = others[others.length - 1].rank + 1024;
    else {
      const i = others.findIndex((x) => x.id === body.ref);
      const lo = body.place === 'before' ? (others[i - 1] ? others[i - 1].rank : others[i].rank - 2048) : others[i].rank;
      const hi = body.place === 'before' ? others[i].rank : (others[i + 1] ? others[i + 1].rank : others[i].rank + 2048);
      t.rank = (lo + hi) / 2;
    }
  };
  s.command = ({ url, body }) => {
    if (s.refuse) return { status: 409, body: H.apiError('conflict', s.refuse) };
    if (url !== BATCH) return { status: 404, body: H.apiError('not_found', 'no route ' + url) };
    if (body.revision && body.revision !== s.rev) {
      return { status: 409, body: H.apiError('stale', `owner: the queue changed: revision ${s.rev}, the batch was made for ${body.revision}`) };
    }
    const was = byRank();
    const prio = [];
    const moved = new Set();
    for (const op of body.ops) {
      const t = all().find((x) => x.id === op.task);
      if (op.priority) {
        if (op.priority !== t.priority && !prio.some((u) => u.task === t.id)) prio.push({ task: t.id, priority: t.priority });
        t.priority = op.priority;
      }
      if (op.place) { move(t, op); moved.add(t.id); }
    }
    s.rev++;
    const back = was.flatMap((id, i) => (moved.has(id) ? [i ? { task: id, place: 'after', ref: was[i - 1] } : { task: id, place: 'top' }] : []));
    return { status: 200, body: { status: 'ok', revision: s.rev, undo: { revision: s.rev, ops: [...prio, ...back] } } };
  };
  s.ids = () => order().map((t) => t.id);
  return s;
}

const shown = (page) => page.locator('.qv-proj[data-project="p"] .qv-row[data-id]').evaluateAll((rs) => rs.filter((r) => r.getClientRects().length).map((r) => r.dataset.id));
const readyIds = async (page) => (await shown(page)).filter((id) => ['q1', 'q2', 'q3'].includes(id));
const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height, b: r.bottom, r: r.right }; });
const actions = (id) => '.qv-acts[data-for="' + id + '"]';
const open = async (page, id) => {
  const b = page.locator('.qv-row[data-id="' + id + '"] .qv-act');
  if ((await b.getAttribute('aria-expanded')) !== 'true') await b.click();
};
const BATCH = '/api/v1/projects/p/queue/batch';
const op = (task, place, ref) => ({ task, place, ...(ref ? { ref } : {}) });
const settled = (page, ids) => page.waitForFunction((want) => [...document.querySelectorAll('.qv-proj[data-project="p"] .qv-row[data-id]')]
  .map((r) => r.dataset.id).filter((i) => ['q1', 'q2', 'q3'].includes(i)).join() === want, ids.join());

test('UI-R31 row actions, details sheet and Undo in the Queue view', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot, queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desk = (hash, fn, extra = {}) => H.withPage(browser, daemon.base, { hash, ready: READY, viewport: DESKTOP, ...extra }, fn);
  const phone = (hash, fn) => H.withPage(browser, daemon.base, { hash, ready: READY, ...PHONE }, fn);
  const reset = () => { s = fresh(); daemon.posts.length = 0; };

  await t.test('1400: the action bar offers top, up, down, priority and move before, each with the pick position it leads to', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      assert.strictEqual(await page.locator('.qv-row[data-id="r1"] .qv-act').count(), 1);
      await open(page, 'q3');
      const bar = page.locator(actions('q3'));
      assert.match(await bar.locator('.qa-top').innerText(), /Top → #2/, 'a normal task stays behind the high one');
      assert.match(await bar.locator('.qa-up').innerText(), /Up → #2/);
      assert.ok(await bar.locator('.qa-down').isDisabled(), 'the last one cannot go down');
      assert.match(await bar.locator('.qa-prio').innerText(), /High → #2/);
      assert.deepStrictEqual(await bar.locator('.qa-before option').evaluateAll((os) => os.map((o) => o.value)), ['', 'q2', 'q1'], 'only ready tasks of the project');
      await open(page, 'q2');
      assert.match(await page.locator(actions('q2') + ' .qa-prio').innerText(), /Normal · stays #1/);
      assert.ok(await page.locator(actions('q2') + ' .qa-up').isDisabled());
      assert.strictEqual(await page.locator('.qv-acts').count(), 1, 'one bar at a time');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: moving sends the move, shows the effect line and Undo toast, and the row slides (FLIP)', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await page.evaluate(() => { window.__flip = false; new MutationObserver(() => { if (document.querySelector('[data-flip]')) window.__flip = true; }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-flip'] }); });
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-up').click();
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts.map((p) => p), [{ url: BATCH, body: { ops: [op('q3', 'before', 'q1')] } }]);
      assert.match(await page.locator('.qv-effect').innerText(), /q3 moved to pick #2 \(was #3\)/);
      assert.ok(await page.locator('#qv-toast .qv-undo').isVisible());
      assert.ok(await page.evaluate(() => window.__flip), 'the moved row was animated');
      assert.deepStrictEqual(errors, []);
    }, { reducedMotion: 'no-preference' });
    reset();
    await desk('#queue', async ({ page }) => {
      await page.evaluate(() => { window.__flip = false; new MutationObserver(() => { if (document.querySelector('[data-flip]')) window.__flip = true; }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-flip'] }); });
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-top').click();
      await settled(page, ['q2', 'q3', 'q1']);
      assert.ok(!(await page.evaluate(() => window.__flip)), 'no animation under prefers-reduced-motion');
    }, { reducedMotion: 'reduce' });
  });

  await t.test('1400: Undo sends the inverse batch the API answered, guarded by its revision', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-top').click();
      await settled(page, ['q2', 'q3', 'q1']);
      await page.locator('#qv-toast .qv-undo').click();
      await settled(page, ['q2', 'q1', 'q3']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [op('q3', 'top')] }, { revision: 2, ops: [op('q3', 'after', 'q1')] }]);
      await open(page, 'q1');
      await page.locator(actions('q1') + ' .qa-top').click();
      await page.locator('.qv-effect', { hasText: 'q1 keeps pick #2' }).waitFor();
      await page.locator('#qv-toast .qv-undo').click();
      await page.waitForFunction(() => !document.querySelector('#qv-toast'));
      assert.deepStrictEqual(daemon.posts.slice(2).map((p) => p.body), [{ ops: [op('q1', 'top'), op('w1', 'after', 'q1')] },
        { revision: 4, ops: [op('q1', 'after', 'q2'), op('w1', 'after', 'q3')] }], 'q1 moves with its chain and comes back with it');
    });
  });

  await t.test('1400: an Undo after the queue changed is refused with a clear message and changes nothing', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-up').click();
      await settled(page, ['q2', 'q3', 'q1']);
      s.rev++; // a task started meanwhile
      await page.locator('#qv-toast .qv-undo').click();
      await page.locator('.qv-refused').waitFor();
      assert.match(await page.locator('.qv-refused').innerText(), /Not undone: the queue changed since this move.*move again/);
      assert.deepStrictEqual(await readyIds(page), ['q2', 'q3', 'q1']);
      assert.strictEqual(await page.locator('#qv-toast').count(), 0);
      assert.strictEqual(daemon.posts.length, 2);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: priority and move before X', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-prio').click();
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts[0], { url: BATCH, body: { ops: [{ task: 'q3', priority: 'high' }] } });
      await page.locator('.qv-effect', { hasText: 'q3 is now high: pick #2 (was #3)' }).waitFor();
      assert.ok(await page.locator('.qv-row[data-id="q3"] .qv-high').isVisible());
      await page.locator('#qv-toast .qv-undo').click();
      await settled(page, ['q2', 'q1', 'q3']);
      assert.deepStrictEqual(daemon.posts[1], { url: BATCH, body: { revision: 2, ops: [{ task: 'q3', priority: 'normal' }] } });
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-before').selectOption('q1');
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts[2].body, { ops: [op('q3', 'before', 'q1')] });
    });
  });

  await t.test('1400: a refused move says why, the row stays and nothing is undone', async () => {
    reset();
    s.refuse = 'task q3 is not queued';
    await desk('#queue', async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-up').click();
      await page.locator('.qv-refused').waitFor();
      assert.match(await page.locator('.qv-refused').innerText(), /q3.*not queued/);
      assert.deepStrictEqual(await readyIds(page), ['q2', 'q1', 'q3']);
      assert.strictEqual(await page.locator('#qv-toast').count(), 0);
    });
  });

  await t.test('1400: keys move the selection and the task, z undoes', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await page.locator('main').click({ position: { x: 5, y: 5 } });
      for (let i = 0; i < 4; i++) await page.keyboard.press('j');
      assert.strictEqual(await page.locator('.qv-row[aria-current="true"]').getAttribute('data-id'), 'q3');
      await page.keyboard.press('k');
      assert.strictEqual(await page.locator('.qv-row[aria-current="true"]').getAttribute('data-id'), 'q1');
      await page.keyboard.press('Alt+ArrowDown');
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts[0].body, { ops: [op('q1', 'after', 'q3'), op('w1', 'after', 'q1')] }, 'the chain travels along (UI-R36)');
      await page.keyboard.press('z');
      await settled(page, ['q2', 'q1', 'q3']);
      await page.keyboard.press('t');
      await page.locator('.qv-effect', { hasText: 'keeps pick #2' }).waitFor();
      await page.keyboard.press('p');
      await page.waitForFunction(() => document.querySelector('.qv-row[data-id="q1"] .qv-high'));
      assert.deepStrictEqual(daemon.posts.slice(-2).map((p) => p.body), [{ ops: [op('q1', 'top'), op('w1', 'after', 'q1')] }, { ops: [{ task: 'q1', priority: 'high' }] }]);
      await page.keyboard.press('Enter');
      assert.ok(await page.locator('.qv-sheet').isVisible());
    });
  });

  await t.test('1400: the details sheet is a non-modal panel beside the list', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await open(page, 'q1');
      await page.locator(actions('q1') + ' .qa-details').click();
      const sheet = page.locator('.qv-sheet');
      assert.ok(await sheet.isVisible());
      assert.notStrictEqual(await sheet.getAttribute('aria-modal'), 'true');
      assert.strictEqual(await sheet.evaluate((n) => n.tagName), 'ASIDE');
      const text = await sheet.innerText();
      assert.match(text, /q1/);
      assert.match(text, /Base of the chain/);
      assert.match(text, /pick #2/);
      const list = await box(page, '.qv-list');
      const side = await box(page, '.qv-sheet');
      assert.ok(side.x >= list.r - 1, `the sheet is right of the list: ${side.x} >= ${list.r}`);
      assert.ok(side.r <= 1400);
      await page.locator('.qv-row[data-id="q3"] .qv-act').click();
      assert.ok(await sheet.isVisible(), 'the list stays usable with the sheet open');
      await page.locator('.qv-sheet .qv-sheet-close').click();
      assert.strictEqual(await page.locator('.qv-sheet').count(), 0);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('390 phone: 44 px targets, the sheet is in flow at most half the screen, the toast clears the tab bar', async () => {
    reset();
    await phone('#queue', async ({ page, errors }) => {
      await page.locator('.qv-row[data-id="q3"] .qv-act').tap();
      const small = await page.evaluate((min) => [...document.querySelectorAll('.qv-act, .qv-acts button, .qv-acts select')]
        .filter((n) => n.getClientRects().length).map((n) => [n.className, n.getBoundingClientRect().height]).filter(([, h]) => h < min), TARGET_PX);
      assert.deepStrictEqual(small, []);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), 'no sideways scroll');
      const bar = await box(page, actions('q3'));
      assert.ok(bar.r <= 390 + 1, 'the bar fits the screen');
      await page.locator(actions('q3') + ' .qa-up').tap();
      await settled(page, ['q2', 'q3', 'q1']);
      const toast = await box(page, '#qv-toast');
      const tabs = await box(page, '#tabbar');
      assert.ok(toast.b <= tabs.y + 1, `the toast is above the tab bar: ${toast.b} <= ${tabs.y}`);
      assert.ok(toast.r <= 391);
      await page.locator('#qv-toast .qv-dismiss').tap();
      await page.locator(actions('q3') + ' .qa-details').tap();
      const sheet = await box(page, '.qv-sheet');
      const list = await box(page, '.qv-list');
      assert.ok(sheet.h <= 844 / 2 + 1, 'half height at most: ' + sheet.h);
      assert.ok(sheet.y + await page.evaluate(() => scrollY) >= list.y + await page.evaluate(() => scrollY), 'in flow, after the list head');
      assert.ok(sheet.w <= 391);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('UI-R14a axe-core finds no violation with the action bar, sheet and toast open', async () => {
    reset();
    const axe = async ({ page }) => {
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-up').click();
      await settled(page, ['q2', 'q3', 'q1']);
      await open(page, 'q3');
      await page.locator(actions('q3') + ' .qa-details').click();
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
      return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
        .map((v) => v.id + ': ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
    };
    assert.deepStrictEqual(await desk('#queue', axe), []);
    reset();
    assert.deepStrictEqual(await phone('#queue', axe), []);
  });
});
