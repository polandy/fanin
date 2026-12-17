'use strict';
// SCENARIOS UI-R35, UI-R36: drag and drop in the Queue view (real mouse drag, CDP touch drag, auto-scroll, ghost and
// pill, gap, bands, live numbers, refused targets, reduced motion) and chains that travel as one block.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;
const BATCH = '/api/v1/projects/p/queue/batch';

// SEED is project p (r1 running; f1 fix lane; h1, h2 high; n1..n7 and c1 normal; w1..w3 wait in n1's chain, w2 behind
// w1; k1..k5 in c1's chain) and project o with x1.
const SEED = [
  ['f1', 'p', { fix_lane: true, seq: 1 }], ['h1', 'p', { priority: 'high' }], ['h2', 'p', { priority: 'high' }],
  ['n1', 'p'], ['w1', 'p', { after: ['n1'] }], ['w2', 'p', { after: ['w1'] }], ['w3', 'p', { after: ['n1'] }],
  ['n2', 'p'], ['n3', 'p'], ['n4', 'p'], ['n5', 'p'], ['n6', 'p'], ['n7', 'p'],
  ['c1', 'p'], ['k1', 'p', { after: ['c1'] }], ['k2', 'p', { after: ['k1'] }], ['k3', 'p', { after: ['k2'] }],
  ['k4', 'p', { after: ['k3'] }], ['k5', 'p', { after: ['k4'] }], ['x1', 'o'],
];
const title = (id) => 'Task ' + id;
const snapshot = () => H.snapshotOf({ projects: ['p', 'o'], tasks: [H.task('r1', 'p', 'running', { title: 'Running one' }),
  ...SEED.map(([id, p, x = {}]) => H.task(id, p, 'queued', { title: title(id), priority: x.priority || 'normal', ...(x.after ? { after: x.after } : {}) }))] });

// fresh is a stub queue that applies a queue batch and an expedite like the API (SCENARIOS OA-61, OA-62): ready tasks
// pick fix lane, high, then rank; a move places by rank among all queued tasks of the project; the answer carries the
// revision and the inverse batch.
function fresh() {
  const s = { rev: 1, tasks: SEED.map(([id, project, x = {}], i) => ({ id, project, priority: x.priority || 'normal', rank: (i + 1) * 1024,
    fix_lane: !!x.fix_lane, seq: x.seq || 0, after: x.after || [] })) };
  const lane = (t) => (t.fix_lane ? 0 : t.priority === 'high' ? 1 : 2);
  const byRank = (p) => s.tasks.filter((t) => t.project === p).sort((a, b) => a.rank - b.rank);
  const root = (t) => { let r = t; while (r.after.length) r = s.tasks.find((x) => x.id === r.after[0]); return r.id; };
  s.queue = () => ({ projects: ['o', 'p'].map((p) => {
    const ready = byRank(p).filter((t) => !t.after.length).sort((a, b) => lane(a) - lane(b) || a.seq - b.seq || a.rank - b.rank);
    const waiting = byRank(p).filter((t) => t.after.length).sort((a, b) => lane(a) - lane(b) || a.rank - b.rank);
    const entry = (t, position) => ({ id: t.id, title: title(t.id), priority: t.priority, rank: t.rank, position, fix_lane: t.fix_lane, after: t.after,
      wait: position ? { kind: 'slots_busy', class: 'self', short: 'slot full', text: 'slot full (detail)' }
        : { kind: 'predecessor', class: 'self', short: 'blocked by ' + t.after[0], text: 'blocked by ' + t.after[0], blocked_by: root(t) } });
    return { project: p, paused: false, slots: 1, max_parallel: 2, entries: [...ready.map((t, i) => entry(t, i + 1)), ...waiting.map((t) => entry(t, 0))] };
  }) });
  const move = (t, op) => {
    const others = byRank(t.project).filter((x) => x !== t);
    if (op.place === 'top') t.rank = others[0].rank - 1024;
    else if (op.place === 'bottom') t.rank = others.at(-1).rank + 1024;
    else {
      const i = others.findIndex((x) => x.id === op.ref);
      const lo = op.place === 'before' ? (others[i - 1] ? others[i - 1].rank : others[i].rank - 2048) : others[i].rank;
      const hi = op.place === 'before' ? others[i].rank : (others[i + 1] ? others[i + 1].rank : others[i].rank + 2048);
      t.rank = (lo + hi) / 2;
    }
  };
  s.command = ({ url, body }) => {
    const exp = /^\/api\/v1\/tasks\/([^/]+)\/expedite$/.exec(url);
    if (exp) {
      const t = s.tasks.find((x) => x.id === exp[1]);
      t.fix_lane = true;
      t.seq = 9;
      s.rev++;
      return { status: 200, body: { status: 'ok' } };
    }
    if (url !== BATCH) return { status: 404, body: H.apiError('not_found', 'no route ' + url) };
    if (body.revision && body.revision !== s.rev) return { status: 409, body: H.apiError('stale', 'owner: the queue changed') };
    const was = byRank('p').map((t) => t.id);
    const prio = [];
    const moved = new Set();
    for (const op of body.ops) {
      const t = s.tasks.find((x) => x.id === op.task);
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
  return s;
}

const row = (id) => '.qv-row[data-id="' + id + '"]';
const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height, b: r.bottom, r: r.right, cx: r.x + r.width / 2, cy: r.y + r.height / 2 }; });
const readyIds = (page) => page.locator('.qv-proj[data-project="p"] .qv-row[data-state="ready"]').evaluateAll((rs) => rs.map((r) => r.dataset.id));
const settled = (page, ids) => page.waitForFunction((want) => [...document.querySelectorAll('.qv-proj[data-project="p"] .qv-row[data-state="ready"]')]
  .map((r) => r.dataset.id).join() === want, ids.join());
// open opens a row's action bar unless it is open already.
const open = async (page, id) => {
  const b = page.locator(row(id) + ' .qv-act');
  if ((await b.getAttribute('aria-expanded')) !== 'true') await b.click();
};
const pillText = (page) => page.locator('.qv-ghost .qv-ghost-pill').innerText();
const START = ['f1', 'h1', 'h2', 'n1', 'n2', 'n3', 'n4', 'n5', 'n6', 'n7', 'c1'];
const op = (task, place, ref, extra = {}) => ({ task, ...extra, place, ...(ref ? { ref } : {}) });

// grab presses the mouse on a row's grip and moves it past the drag threshold.
async function grab(page, id) {
  const g = await box(page, row(id) + ' .qv-grip');
  await page.mouse.move(g.cx, g.cy);
  await page.mouse.down();
  await page.mouse.move(g.cx, g.cy + 8, { steps: 2 });
  await page.locator('.qv-ghost').waitFor();
  return g;
}

// over moves the held mouse to just inside the top of a row (the gap opens before it) or onto its middle.
async function over(page, id, where = 'top') {
  const b = await box(page, row(id));
  await page.mouse.move(b.x + 40, where === 'top' ? b.y + 3 : b.cy, { steps: 6 });
}

// touchDrag drags with a real touch through CDP: start on (x, y), move to each point, lift.
async function touchDrag(page, from, points) {
  const cdp = await page.context().newCDPSession(page);
  const send = (type, p) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: p ? [{ x: p.x, y: p.y }] : [] });
  await send('touchStart', from);
  for (const p of points) await send('touchMove', p);
  await send('touchEnd');
  await cdp.detach();
}

const watchSnap = (page) => page.evaluate(() => {
  window.__snap = false;
  new MutationObserver(() => { if (document.querySelector('.qv-ghost[data-snap]')) window.__snap = true; })
    .observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['data-snap'] });
});

test('UI-R35 drag and drop in the Queue view', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot, queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desk = (fn, extra = {}) => H.withPage(browser, daemon.base, { hash: '#queue', ready: READY, viewport: DESKTOP, ...extra }, fn);
  const phone = (fn, extra = {}) => H.withPage(browser, daemon.base, { hash: '#queue', ready: READY, ...PHONE, ...extra }, fn);
  const reset = () => { s = fresh(); daemon.posts.length = 0; };

  await t.test('1400 mouse: the ghost names the effect, the gap opens, numbers and bands update live, the drop sends one batch', async () => {
    reset();
    await desk(async ({ page, errors }) => {
      assert.strictEqual(await page.locator(row('r1') + ' .qv-grip').count(), 0, 'a running row has no grip');
      assert.ok(!(await page.evaluate(() => [...document.getElementById('queue').childNodes].some((n) => n.nodeType === 3 && n.textContent === 'null'))), 'no toast, no stray text');
      assert.strictEqual(await page.locator(row('f1') + ' .qv-grip').count(), 0, 'the fix lane keeps its own order');
      assert.deepStrictEqual(await page.locator('.qv-proj[data-project="p"] .qv-row[data-band-start]').evaluateAll((rs) => rs.map((r) => r.dataset.id + ':' + r.dataset.band)),
        ['f1:fix', 'h1:high', 'n1:normal']);
      const h1 = await box(page, row('h1'));
      const n3 = await box(page, row('n3'));
      await grab(page, 'n3');
      assert.ok(await page.locator('#queue.qv-dragging').count());
      await over(page, 'h1');
      assert.strictEqual(await pillText(page), '#6 → #2 · normal → high · passes 4');
      assert.ok(!(await page.locator('.qv-ghost').evaluate((n) => n.classList.contains('no'))));
      assert.deepStrictEqual(await page.locator(['h1', 'h2', 'n1', 'n2', 'n4'].map((i) => row(i) + ' .qv-pos').join(','))
        .evaluateAll((ns) => ns.map((n) => n.textContent)), ['#3', '#4', '#5', '#6', '#7'], 'live pick numbers');
      const h1now = await box(page, row('h1'));
      assert.ok(Math.abs(h1now.y - h1.y - n3.h) <= 2, `the gap opens above h1: ${h1now.y} - ${h1.y} = ${n3.h}`);
      assert.strictEqual(await page.locator(row('n3')).evaluate((n) => getComputedStyle(n).visibility), 'hidden', 'the lifted row leaves its place');
      assert.strictEqual(await page.locator('.qv-proj[data-project="p"] .qv-rows').getAttribute('data-drop-band'), 'high');
      const ghost = await box(page, '.qv-ghost');
      assert.ok(Math.abs(ghost.w - n3.w) <= 2 && ghost.y < h1now.y + 10, 'the ghost is the row, under the pointer');
      await page.mouse.up();
      await settled(page, ['f1', 'n3', 'h1', 'h2', 'n1', 'n2', 'n4', 'n5', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(daemon.posts, [{ url: BATCH, body: { ops: [{ task: 'n3', priority: 'high', place: 'before', ref: 'h1' }] } }]);
      assert.match(await page.locator('.qv-effect').innerText(), /^n3 is now high: pick #2 \(was #6\)\.$/);
      assert.strictEqual(await page.locator('.qv-ghost').count(), 0);
      assert.strictEqual(await page.locator('#queue.qv-dragging').count(), 0);
      await page.locator('#qv-toast .qv-undo').click();
      await settled(page, START);
      assert.deepStrictEqual(daemon.posts[1].body, { revision: 2, ops: [{ task: 'n3', priority: 'normal' }, op('n3', 'after', 'n2')] });
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400 mouse: a drop inside the own lane moves only, a drop at the old place sends nothing', async () => {
    reset();
    await desk(async ({ page }) => {
      await grab(page, 'n5');
      await over(page, 'n2');
      assert.strictEqual(await pillText(page), '#8 → #5 · passes 3');
      await page.mouse.up();
      await settled(page, ['f1', 'h1', 'h2', 'n1', 'n5', 'n2', 'n3', 'n4', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [op('n5', 'before', 'n2')] }]);
      await page.locator('#qv-toast .qv-dismiss').click();
      await grab(page, 'n4');
      await over(page, 'n4', 'mid');
      await page.mouse.up();
      assert.strictEqual(await page.locator('.qv-ghost').count(), 0);
      assert.strictEqual(daemon.posts.length, 1, 'no move, no batch');
    });
  });

  await t.test('1400 refused targets: another project and the running rows turn the ghost red with the reason, the row snaps back', async () => {
    reset();
    await desk(async ({ page, errors }) => {
      await grab(page, 'n2');
      await over(page, 'x1', 'mid');
      assert.ok(await page.locator('.qv-ghost.no').count(), 'red ghost');
      assert.strictEqual(await pillText(page), '✕ the order is per project and o is another one');
      assert.deepStrictEqual(await page.locator(row('h1') + ' .qv-pos').innerText(), '#2', 'the numbers return');
      await over(page, 'r1', 'mid');
      assert.strictEqual(await pillText(page), '✕ running and gated tasks stay on top');
      await page.mouse.up();
      await page.locator('.qv-refused').waitFor();
      assert.strictEqual(await page.locator('.qv-refused').innerText(), 'n2 stays where it was: running and gated tasks stay on top.');
      assert.deepStrictEqual(await readyIds(page), START);
      assert.deepStrictEqual(daemon.posts, []);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400 chain: a waiting task moves inside its chain only, never before what it waits for', async () => {
    reset();
    await desk(async ({ page }) => {
      await page.locator('.qv-fold[data-for="n1"]').click();
      await grab(page, 'w2');
      await over(page, 'w1');
      assert.strictEqual(await pillText(page), '✕ it waits for w1, so it cannot go before it');
      await over(page, 'h2', 'mid');
      assert.strictEqual(await pillText(page), '✕ it waits in the chain of n1 and stays there');
      await page.mouse.up();
      assert.strictEqual(await page.locator('.qv-refused').innerText(), 'w2 stays where it was: it waits in the chain of n1 and stays there.');
      assert.deepStrictEqual(daemon.posts, []);
      await grab(page, 'w3');
      await over(page, 'w1');
      assert.strictEqual(await pillText(page), '#3 → #1 in the chain of n1');
      await page.mouse.up();
      await page.waitForFunction(() => [...document.querySelectorAll('.qv-kids[data-for="n1"] .qv-row')].map((r) => r.dataset.id).join() === 'w3,w1,w2');
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [op('w3', 'before', 'w1')] }]);
    });
  });

  await t.test('1400 auto-scroll: holding the ghost near the bottom edge scrolls the page; Escape cancels', async () => {
    reset();
    await desk(async ({ page }) => {
      const y0 = await page.evaluate(() => { document.querySelector('.qv-row[data-id="h1"]').scrollIntoView({ block: 'center' }); return scrollY; });
      await grab(page, 'h1');
      await page.mouse.move(700, 395, { steps: 4 });
      await page.waitForFunction((y) => window.scrollY > y + 100, y0);
      await page.mouse.move(700, 200, { steps: 2 });
      await page.keyboard.press('Escape');
      await page.waitForFunction(() => !document.querySelector('.qv-ghost'));
      await page.mouse.up();
      assert.deepStrictEqual(daemon.posts, []);
      assert.strictEqual(await page.locator('.qv-refused').count(), 0, 'a cancel is no refusal');
    }, { viewport: { width: 1400, height: 400 } });
  });

  await t.test('reduced motion: the gap and the snap back animate only without prefers-reduced-motion', async () => {
    for (const [motion, animated] of [['no-preference', true], ['reduce', false]]) {
      reset();
      await desk(async ({ page }) => {
        await watchSnap(page);
        await grab(page, 'n2');
        await over(page, 'n1');
        const dur = await page.locator(row('n1')).evaluate((n) => getComputedStyle(n).transitionDuration);
        assert.strictEqual(dur !== '0s', animated, motion + ': rows shift with a transition: ' + dur);
        await over(page, 'x1', 'mid');
        await page.mouse.up();
        if (!animated) assert.strictEqual(await page.locator('.qv-ghost').count(), 0, 'the ghost is gone at once');
        await page.waitForFunction(() => !document.querySelector('.qv-ghost'));
        assert.strictEqual(await page.evaluate(() => window.__snap), animated, motion + ': the ghost slides back');
        assert.deepStrictEqual(daemon.posts, []);
      }, { reducedMotion: motion });
    }
  });

  await t.test('390 touch: only the grip starts a drag (CDP touch), the rest of the row scrolls the page', async () => {
    reset();
    await phone(async ({ page, errors }) => {
      const small = await page.locator('.qv-grip').evaluateAll((ns, min) => ns.filter((n) => n.getClientRects().length)
        .map((n) => n.getBoundingClientRect()).filter((r) => r.width < min || r.height < min).length, TARGET_PX);
      assert.strictEqual(small, 0, 'grips are 44 px targets');
      const t5 = await box(page, row('n5') + ' .qv-title');
      const flung = page.evaluate(() => new Promise((r) => window.addEventListener('scrollend', r, { once: true })));
      await touchDrag(page, { x: t5.cx, y: 700 }, [400, 300, 200].map((y) => ({ x: t5.cx, y })));
      await page.waitForFunction(() => window.scrollY > 100);
      await flung; // the swipe's momentum scroll must end before the grip is measured
      assert.strictEqual(await page.locator('.qv-ghost').count(), 0, 'a swipe on the row is no drag');
      await page.evaluate(() => { document.querySelector('.qv-row[data-id="h1"]').scrollIntoView({ block: 'start' }); window.scrollBy(0, -60); });
      const g = await box(page, row('n3') + ' .qv-grip');
      const h1 = await box(page, row('h1'));
      await touchDrag(page, { x: g.cx, y: g.cy }, [g.cy + 6, g.cy - 40, h1.y + 30, h1.y + 3].map((y) => ({ x: g.cx, y })));
      await settled(page, ['f1', 'n3', 'h1', 'h2', 'n1', 'n2', 'n4', 'n5', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [{ task: 'n3', priority: 'high', place: 'before', ref: 'h1' }] }]);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), 'no sideways scroll');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('UI-R35 a repaint between the press and the lift does not lose the row', async () => {
    reset();
    await desk(async ({ page, errors }) => {
      const g = await box(page, row('n3') + ' .qv-grip');
      await page.mouse.move(g.cx, g.cy);
      await page.mouse.down();
      await page.evaluate(() => window.dispatchEvent(new HashChangeEvent('hashchange')));
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
      await page.mouse.move(g.cx, g.cy + 8, { steps: 2 });
      await page.locator('.qv-ghost').waitFor();
      await over(page, 'h1');
      await page.mouse.up();
      await settled(page, ['f1', 'n3', 'h1', 'h2', 'n1', 'n2', 'n4', 'n5', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('UI-R14a axe-core finds no violation with grips, bands and the chain toggle', async () => {
    reset();
    const axe = async ({ page }) => {
      await page.locator('.qv-fold[data-for="n1"]').click();
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
      return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
        .map((v) => v.id + ': ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
    };
    assert.deepStrictEqual(await desk(axe), []);
    assert.deepStrictEqual(await phone(axe), []);
  });
});

test('UI-R36 chains travel as one block; 6+ tasks and a drop into the fix lane wait for an inline confirm', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot, queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desk = (fn) => H.withPage(browser, daemon.base, { hash: '#queue', ready: READY, viewport: DESKTOP }, fn);
  const reset = () => { s = fresh(); daemon.posts.length = 0; };
  const chained = [op('w1', 'after', 'n1'), op('w2', 'after', 'w1'), op('w3', 'after', 'w2')];

  await t.test('1400: "Chains travel along" is on by default, a move takes the chain, off it moves the task alone', async () => {
    reset();
    await desk(async ({ page, errors }) => {
      assert.ok(await page.locator('#qv-travel').isChecked());
      await open(page, 'n1');
      await page.locator('.qv-acts[data-for="n1"] .qa-down').click();
      await settled(page, ['f1', 'h1', 'h2', 'n2', 'n1', 'n3', 'n4', 'n5', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [op('n1', 'after', 'n2'), ...chained] }]);
      assert.strictEqual(await page.locator('.qv-effect').innerText(), 'n1 moved to pick #5 (was #4) with its 3 chained tasks.');
      await page.locator('#qv-toast .qv-undo').click();
      await settled(page, START);
      assert.strictEqual(daemon.posts[1].body.ops.length, 4, 'Undo puts all four back');
      await page.locator('#qv-travel').uncheck();
      await open(page, 'n1');
      await page.locator('.qv-acts[data-for="n1"] .qa-down').click();
      await settled(page, ['f1', 'h1', 'h2', 'n2', 'n1', 'n3', 'n4', 'n5', 'n6', 'n7', 'c1']);
      assert.deepStrictEqual(daemon.posts[2].body, { ops: [op('n1', 'after', 'n2')] });
      await page.locator('#qv-travel').check();
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: a chain of 6 or more waits for an inline confirm on the dropped row, by drag and by key', async () => {
    reset();
    await desk(async ({ page, errors }) => {
      await grab(page, 'c1');
      await over(page, 'n1');
      assert.strictEqual(await pillText(page), '#11 → #4 · passes 7 · +5 chained');
      await page.mouse.up();
      const bar = page.locator('.qv-chain-confirm[data-for="c1"]');
      await bar.waitFor();
      assert.strictEqual(await bar.locator('p').innerText(), 'Move c1 and the 5 tasks chained to it (6 in all) to pick #4?');
      assert.deepStrictEqual(daemon.posts, [], 'nothing is sent before the confirm');
      await bar.locator('.qa-chain-cancel').click();
      assert.strictEqual(await page.locator('.qv-chain-confirm').count(), 0);
      assert.deepStrictEqual(daemon.posts, []);
      await open(page, 'c1');
      await page.locator('main').click({ position: { x: 5, y: 5 } });
      await page.keyboard.press('t');
      await bar.waitFor();
      assert.match(await bar.locator('.qa-chain-go').innerText(), /Move 6 tasks/);
      await bar.locator('.qa-chain-go').click();
      await settled(page, ['f1', 'h1', 'h2', 'c1', 'n1', 'n2', 'n3', 'n4', 'n5', 'n6', 'n7']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [op('c1', 'top'), op('k1', 'after', 'c1'), op('k2', 'after', 'k1'),
        op('k3', 'after', 'k2'), op('k4', 'after', 'k3'), op('k5', 'after', 'k4')] }]);
      assert.ok(await page.locator('#qv-toast .qv-undo').isVisible(), 'a confirmed chain move has an Undo');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('390 phone: the chain confirm fits the screen with 44 px targets; axe finds nothing', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#queue', ready: READY, ...PHONE }, async ({ page, errors }) => {
      await page.locator(row('c1') + ' .qv-act').tap();
      await page.locator('.qv-acts[data-for="c1"] .qa-top').tap();
      const bar = page.locator('.qv-chain-confirm[data-for="c1"]');
      await bar.waitFor();
      const b = await box(page, '.qv-chain-confirm');
      assert.ok(b.x >= 0 && b.r <= 391, 'the confirm fits the screen: ' + JSON.stringify(b));
      const small = await bar.locator('button').evaluateAll((ns, min) => ns.filter((n) => n.getBoundingClientRect().height < min).length, TARGET_PX);
      assert.strictEqual(small, 0, 'confirm buttons are 44 px targets');
      const travel = await box(page, '.qv-travel');
      assert.ok(travel.h >= TARGET_PX && travel.r <= 391, 'the toggle is a 44 px target inside the screen');
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), 'no sideways scroll');
      assert.deepStrictEqual(daemon.posts, []);
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
      const v = await page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations.map((x) => x.id));
      assert.deepStrictEqual(v, []);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: a drop above the fix lane opens the expedite confirm on the row and sends nothing yet', async () => {
    reset();
    await desk(async ({ page }) => {
      await grab(page, 'n3');
      await over(page, 'f1');
      assert.strictEqual(await pillText(page), '#6 → fix lane · expedite, needs a reason');
      await page.mouse.up();
      await page.locator('.qv-confirm[data-for="n3"] #qv-exp-reason').waitFor();
      assert.ok(await page.locator('#qv-exp-reason').evaluate((n) => n === document.activeElement));
      assert.deepStrictEqual(daemon.posts, []);
      await page.locator('#qv-exp-reason').fill('prod is down');
      await page.locator('.qa-exp-go').click();
      await page.locator('.qv-effect', { hasText: 'expedited into the fix lane' }).waitFor();
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/n3/expedite', body: { reason: 'prod is down', now: true } }]);
    });
  });
});
