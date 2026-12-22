'use strict';
// SCENARIOS UI-R32: keyboard shortcuts of the Queue view and their help, in a real browser at 1400 px and 390 px.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;
const BATCH = '/api/v1/projects/p/queue/batch';
// W1 is the op that keeps the waiting w1 behind q1 when q1 moves (SCENARIOS UI-R36).
const W1 = { task: 'w1', place: 'after', ref: 'q1' };
const WAIT = { kind: 'slots_busy', class: 'self', short: 'slot full', text: 'slot full (detail)' };

const snapshot = () => H.snapshotOf({ projects: ['p'], tasks: [
  H.task('r1', 'p', 'running', { title: 'Running one' }),
  H.task('q1', 'p', 'queued', { title: 'Base of the chain' }),
  H.task('q2', 'p', 'queued', { title: 'Urgent fix', priority: 'high' }),
  H.task('q3', 'p', 'queued', { title: 'Asks first' }),
  H.task('w1', 'p', 'queued', { title: 'Second link', after: ['q1'] }),
] });

// fresh is a stub queue that applies a queue batch like the API (SCENARIOS OA-61): pick order is high first, then
// rank; the answer carries the revision and the inverse batch.
function fresh() {
  const s = { rev: 1, ready: [{ id: 'q2', priority: 'high', rank: 1024 }, { id: 'q1', priority: 'normal', rank: 2048 }, { id: 'q3', priority: 'normal', rank: 3072 }],
    waiting: [{ id: 'w1', priority: 'normal', rank: 4096 }] };
  const order = () => [...s.ready].sort((a, b) => (a.priority === 'high' ? 0 : 1) - (b.priority === 'high' ? 0 : 1) || a.rank - b.rank);
  s.queue = () => ({ projects: [{ project: 'p', paused: false, slots: 1, max_parallel: 2, entries: [
    ...order().map((t, i) => ({ id: t.id, title: t.id, priority: t.priority, rank: t.rank, position: i + 1, wait: WAIT, fix_lane: t.fix_lane })),
    { id: 'w1', title: 'Second link', priority: s.waiting[0].priority, rank: s.waiting[0].rank, position: 0, after: ['q1'],
      wait: { kind: 'predecessor', class: 'self', short: 'blocked by q1', text: 'blocked by q1 (detail)', blocked_by: 'q1' } },
  ] }] });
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
    if (url !== BATCH) return { status: 404, body: H.apiError('not_found', 'no route ' + url) };
    const was = byRank();
    const prio = [];
    const moved = new Set();
    for (const op of body.ops) {
      const t = all().find((x) => x.id === op.task);
      if (op.priority) {
        if (op.priority !== t.priority) prio.push({ task: t.id, priority: t.priority });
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

const ids = (page) => page.locator('.qv-row[data-id]').evaluateAll((rs) => rs.filter((r) => r.getClientRects().length).map((r) => r.dataset.id).filter((i) => /^q/.test(i)));
const selected = (page) => page.locator('.qv-row[aria-current="true"]').evaluateAll((rs) => rs.map((r) => r.dataset.id));
const settled = (page, want) => page.waitForFunction((w) => [...document.querySelectorAll('.qv-row[data-id]')].map((r) => r.dataset.id).filter((i) => /^q/.test(i)).join() === w, want.join());
const kidsShown = (page) => page.locator('.qv-kids[data-for="q1"]').evaluate((n) => !n.hidden);

test('UI-R32 Queue view keyboard shortcuts and their help', async (t) => {
  let s = fresh();
  const daemon = await H.startDaemon({ snapshot, queue: () => s.queue(), command: (e) => s.command(e) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const VIEWPORTS = [['1400', { viewport: DESKTOP }], ['390', PHONE]];
  const desk = (hash, fn, vp = { viewport: DESKTOP }) => H.withPage(browser, daemon.base, { hash, ready: READY, ...vp }, fn);
  const reset = () => { s = fresh(); daemon.posts.length = 0; };
  const focusBody = (page) => page.locator('main').click({ position: { x: 5, y: 5 } });

  for (const [w, vp] of VIEWPORTS) await t.test(w + ': j and k select, Alt+Down and Alt+Up move, t tops, p toggles, z undoes', async () => {
    reset();
    await desk('#queue', async ({ page, errors }) => {
      await focusBody(page);
      await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['r1'], 'the first key selects the first row');
      await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['q2']);
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['q3']);
      await page.keyboard.press('k');
      assert.deepStrictEqual(await selected(page), ['q1']);
      await page.keyboard.press('Alt+ArrowDown');
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts[0], { url: BATCH, body: { ops: [{ task: 'q1', place: 'after', ref: 'q3' }, W1] } }, 'the chain travels along (UI-R36)');
      await page.keyboard.press('Alt+ArrowUp');
      await settled(page, ['q2', 'q1', 'q3']);
      assert.deepStrictEqual(daemon.posts[1].body, { ops: [{ task: 'q1', place: 'before', ref: 'q3' }, W1] });
      await page.keyboard.press('j');
      await page.keyboard.press('t');
      await settled(page, ['q2', 'q3', 'q1']);
      assert.deepStrictEqual(daemon.posts[2].body, { ops: [{ task: 'q3', place: 'top' }] });
      await page.keyboard.press('z');
      await settled(page, ['q2', 'q1', 'q3']);
      await page.keyboard.press('p');
      await page.locator('.qv-effect', { hasText: 'is now high' }).waitFor();
      assert.deepStrictEqual(daemon.posts.at(-1), { url: BATCH, body: { ops: [{ task: 'q3', priority: 'high' }] } });
      await page.keyboard.press('p');
      await page.locator('.qv-effect', { hasText: 'is now normal' }).waitFor();
      assert.deepStrictEqual(daemon.posts.at(-1).body, { ops: [{ task: 'q3', priority: 'normal' }] });
      assert.deepStrictEqual(errors, []);
    }, vp);
  });

  await t.test('UI-R36 Alt+Up and Alt+Down send nothing across the fix lane edge', async () => {
    reset();
    s.ready.find((x) => x.id === 'q3').fix_lane = true;
    await desk('#queue', async ({ page, errors }) => {
      await focusBody(page);
      for (let i = 0; i < 3; i++) await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['q1']);
      await page.keyboard.press('Alt+ArrowDown');
      await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['q3']);
      await page.keyboard.press('Alt+ArrowUp');
      await page.keyboard.press('k');
      await page.keyboard.press('Alt+ArrowUp');
      await page.locator('.qv-effect').waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ ops: [{ task: 'q1', place: 'before', ref: 'q2' }, W1] }]);
      assert.deepStrictEqual(errors, []);
    });
  });

  for (const [w, vp] of VIEWPORTS) await t.test(w + ': Right opens and Left folds the chain, Left on a waiting row folds its head', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await focusBody(page);
      for (let i = 0; i < 3; i++) await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['q1']);
      assert.ok(!(await kidsShown(page)));
      await page.keyboard.press('ArrowRight');
      assert.ok(await kidsShown(page), 'Right opens the chain');
      assert.strictEqual(await page.locator('.qv-fold[data-for="q1"]').getAttribute('aria-expanded'), 'true');
      await page.keyboard.press('ArrowLeft');
      assert.ok(!(await kidsShown(page)), 'Left folds it');
      await page.keyboard.press('ArrowLeft');
      assert.ok(!(await kidsShown(page)), 'Left on a folded chain stays folded');
      await page.keyboard.press('ArrowRight');
      await page.keyboard.press('j');
      assert.deepStrictEqual(await selected(page), ['w1']);
      await page.keyboard.press('ArrowLeft');
      assert.ok(!(await kidsShown(page)));
      assert.deepStrictEqual(await selected(page), ['q1'], 'the head keeps the selection');
      assert.deepStrictEqual(daemon.posts, [], 'folding sends no command');
    }, vp);
  });

  for (const [w, vp] of VIEWPORTS) await t.test(w + ': Enter opens the details, / focuses the search, ? shows the help', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await focusBody(page);
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      await page.keyboard.press('Enter');
      await page.locator('.qv-sheet').waitFor();
      assert.match(await page.locator('.qv-sheet').innerText(), /q2/);
      await page.keyboard.press('/');
      assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'qv-search');
      await page.keyboard.type('j/k');
      assert.strictEqual(await page.locator('#qv-search').inputValue(), 'j/k', 'typed keys reach the field');
      assert.deepStrictEqual(daemon.posts, [], 'and send nothing');
      await page.keyboard.press('Escape');
      await page.locator('#qv-search').fill('');
      await focusBody(page);
      assert.ok(!(await page.locator('#qv-keys').evaluate((n) => n.open)));
      await page.keyboard.press('?');
      assert.ok(await page.locator('#qv-keys').evaluate((n) => n.open), '? opens the help');
      const text = await page.locator('#qv-keys').innerText();
      for (const k of ['j', 'k', 'Alt+↑', 'Alt+↓', 't', 'p', '←', '→', 'Enter', 'z', '/', '?']) assert.ok(text.includes(k), 'the help lists ' + k);
      await page.keyboard.press('?');
      assert.ok(!(await page.locator('#qv-keys').evaluate((n) => n.open)), '? again closes it');
    }, vp);
  });

  for (const [w, vp] of VIEWPORTS) await t.test(w + ': no clash — the keys do nothing on other views or with a modifier', async () => {
    reset();
    await desk('#queue', async ({ page }) => {
      await focusBody(page);
      await page.keyboard.press('Control+j');
      await page.keyboard.press('Meta+t');
      assert.deepStrictEqual(await selected(page), []);
      assert.deepStrictEqual(daemon.posts, []);
      await page.evaluate(() => { location.hash = '#now'; });
      await page.waitForSelector('#queue', { state: 'detached' });
      for (const k of ['j', 't', 'p', 'z', '?', 'ArrowRight']) await page.keyboard.press(k);
      assert.deepStrictEqual(daemon.posts, []);
      assert.strictEqual(await page.locator('#qv-keys').count(), 0);
    }, vp);
  });

  await t.test('390: the help is a disclosure with a 44 px target and stays inside the screen', async () => {
    reset();
    await H.withPage(browser, daemon.base, { hash: '#queue', ready: READY, ...PHONE }, async ({ page }) => {
      const sum = page.locator('#qv-keys > summary');
      const b = await sum.evaluate((n) => { const r = n.getBoundingClientRect(); return { h: r.height, r: r.right }; });
      assert.ok(b.h >= TARGET_PX, 'summary height ' + b.h);
      await sum.click();
      assert.ok(await page.locator('#qv-keys').evaluate((n) => n.open));
      const w = await page.evaluate(() => ({ sx: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }));
      assert.ok(w.sx <= w.cw, 'nothing scrolls sideways');
      assert.deepStrictEqual(await ids(page), ['q2', 'q1', 'q3']);
    });
  });
});
