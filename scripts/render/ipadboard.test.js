'use strict';
// SCENARIOS UI-R41: the pipeline board on an iPad in landscape, a flow board with a permanent inspector, measured in
// WebKit with a touch screen against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { webkit } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const IPAD = { width: 1194, height: 834 };
const IPAD_AIR = { width: 1180, height: 820 };
const LAPTOP = { width: 1440, height: 900 };
const PORTRAIT = { width: 834, height: 1194 };
const PHONE = { width: 390, height: 844 };
const BOARDS = [IPAD, IPAD_AIR, LAPTOP];
const VIEWPORTS = [...BOARDS, PORTRAIT, PHONE];
const SCHEMES = ['dark', 'light'];
const TARGET = 44;
const MIN_BOARD_SHARE = 0.5;
const QUEUED = { alpha: 70, beta: 60 };
const DONE = { alpha: 80, beta: 47 };
const LONG_TITLE = 'Let the pipeline board show every title on an iPad held in landscape';

const run = (task, n) => ({ id: task + '-r1', task_id: task, number: 1, state: 'running', agent: 'w' + n, started_at: at(-600) });
const doneOf = (project, n) => Array.from({ length: Math.min(n, 5) }, (_, i) => ({ id: project + '-d' + i, title: 'Shipped ' + project + ' ' + i, state: 'done', updated_at: at(-100 * i) }));

// snapshotOf is two projects with about 130 queued, 3 running and 127 done tasks, one running title long; gate adds a
// gating task so the Gate & merge column fills.
function snapshotOf({ gate = false } = {}) {
  const tasks = [
    H.task('a-run1', 'alpha', 'running', { title: LONG_TITLE, created_at: at(1) }),
    H.task('a-run2', 'alpha', 'running', { title: 'Cut the column head to one line', created_at: at(2), pr: 71 }),
    H.task('b-run1', 'beta', 'running', { title: 'Index the snapshot once', created_at: at(3) }),
  ];
  for (const [project, n] of Object.entries(QUEUED)) {
    for (let i = 0; i < n; i++) tasks.push(H.task(project + '-q' + i, project, 'queued', { title: 'Queued ' + project + ' ' + i, created_at: at(10 + i) }));
  }
  if (gate) {
    tasks.push(H.task('b-gate', 'beta', 'gating', { title: 'Gate this one', created_at: at(5), pr: 72,
      gate: { phase: 'ci_runs', word: 'CI runs', sentence: 'CI runs on the PR head.', waits_on: 'ci', since: at(-420), head: 'bb8b927aa11',
        base: { state: 'up_to_date' }, ci: { state: 'running', green: 2, total: 5, open: ['test'] }, review: { state: 'none' }, turn: { state: 'none' } } }));
  }
  return H.snapshotOf({
    projects: ['alpha', 'beta'],
    tasks,
    runs: [run('a-run1', 1), run('a-run2', 2), run('b-run1', 3)],
    project_info: ['alpha', 'beta'].map((name) => ({ name, max_parallel: 2, paused: false, color: name === 'alpha' ? 'blue' : 'teal' })),
    board: Object.entries(DONE).map(([project, count]) => ({ ...H.emptyBoard(project), done: { count, newest: doneOf(project, count) } })),
    merged_today: [{ id: 'alpha-d0', project: 'alpha', title: 'Shipped alpha 0', merged_at: at(-60) }],
  });
}

const isBoard = (vp) => vp.width >= 1100;
const ready = (vp) => (isBoard(vp) ? '#pipe[data-ready]' : '.now');
const label = (vp) => vp.width + 'x' + vp.height;

// measure reads every number the scenario asserts in one pass.
const measure = (page) => page.evaluate(() => {
  const vis = (n) => n.getClientRects().length > 0 && getComputedStyle(n).visibility !== 'hidden';
  const box = (n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, w: r.width, h: r.height }; };
  const titles = [...document.querySelectorAll('#main .ti, #main .now-title, #drawer .ti')].filter(vis);
  const cut = titles.filter((n) => n.scrollHeight > n.clientHeight + 1 || n.scrollWidth > n.clientWidth + 1).map((n) => n.textContent);
  const pipe = document.getElementById('pipe');
  const heads = pipe ? [...pipe.querySelectorAll('.colhead > div')].map((n) => Math.round(n.getBoundingClientRect().width)) : [];
  const running = pipe ? [...pipe.querySelectorAll('.node.p-running')].map(box) : [];
  const nodes = pipe ? [...pipe.querySelectorAll('.node')].filter(vis).map(box) : [];
  const targets = [...document.querySelectorAll('#pipe a, #pipe button, #pipe summary, #drawer a, #drawer button, #drawer summary')].filter(vis)
    .map((n) => ({ name: (n.getAttribute('aria-label') || n.textContent).trim().slice(0, 40), ...box(n) }));
  const se = document.scrollingElement;
  let share = 0;
  if (pipe) {
    const p = box(pipe);
    const w = Math.max(0, Math.min(p.right, innerWidth) - Math.max(p.left, 0));
    const h = Math.max(0, Math.min(p.bottom, innerHeight) - Math.max(p.top, 0));
    let covered = 0;
    const d = document.getElementById('drawer');
    if (d && vis(d)) {
      const r = box(d);
      const cw = Math.max(0, Math.min(p.right, r.right, innerWidth) - Math.max(p.left, r.left, 0));
      const ch = Math.max(0, Math.min(p.bottom, r.bottom, innerHeight) - Math.max(p.top, r.top, 0));
      covered = cw * ch;
    }
    share = (w * h - covered) / (innerWidth * innerHeight);
  }
  return { titles: titles.length, cut, heads, running, nodes, pipe: pipe ? box(pipe) : null, targets, share,
    scrollW: se.scrollWidth, clientW: se.clientWidth, coarse: matchMedia('(pointer: coarse)').matches, vh: innerHeight };
});

test('UI-R41 the pipeline board on an iPad in landscape', async (t) => {
  const live = { snap: () => snapshotOf() };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await webkit.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (vp, scheme, fn) => H.withPage(browser, daemon.base, { hash: isBoard(vp) ? '#pipeline' : '#now', ready: ready(vp), viewport: vp,
    hasTouch: true, isMobile: true, colorScheme: scheme }, fn);

  for (const vp of VIEWPORTS) {
    for (const scheme of SCHEMES) {
      await t.test(`${label(vp)} ${scheme}: no title is cut and the page never scrolls sideways`, async () => {
        live.snap = () => snapshotOf();
        await open(vp, scheme, async ({ page, errors }) => {
          const m = await measure(page);
          assert.ok(m.titles > 0, 'the view shows card titles');
          assert.deepStrictEqual(m.cut, [], 'titles cut');
          assert.strictEqual(m.scrollW, m.clientW, `scrollWidth ${m.scrollW} != clientWidth ${m.clientW}`);
          assert.deepStrictEqual(errors, []);
        });
      });
    }
  }

  for (const vp of BOARDS) {
    await t.test(`${label(vp)}: the column widths stay the same with the inspector empty and with a task selected, the Gate & merge column empty and filled`, async () => {
      live.snap = () => snapshotOf();
      const empty = await open(vp, 'light', async ({ page }) => {
        const before = (await measure(page)).heads;
        await page.locator('#pipe .node[data-id="b-run1"]').click();
        await page.locator('#pipe .node.sel').waitFor();
        await page.locator('#drawer #drawer-title').waitFor();
        return { before, selected: (await measure(page)).heads };
      });
      live.snap = () => snapshotOf({ gate: true });
      const filled = await open(vp, 'light', async ({ page }) => {
        assert.strictEqual(await page.locator('#pipe .node[data-id="b-gate"]').count(), 1, 'the gating task is on the board');
        return (await measure(page)).heads;
      });
      assert.strictEqual(empty.before.length, 4, 'four columns: ' + empty.before.join(' '));
      assert.deepStrictEqual(empty.selected, empty.before, 'inspector empty vs task selected');
      assert.deepStrictEqual(filled, empty.before, 'Gate & merge empty vs filled');
    });
  }

  await t.test('1194x834: all three running cards are on the first screen, no node lies below the board, the board keeps half the viewport', async () => {
    live.snap = () => snapshotOf();
    await open(IPAD, 'light', async ({ page }) => {
      await page.locator('#pipe .node[data-id="a-run1"]').click();
      await page.locator('#drawer #drawer-title').waitFor();
      await page.evaluate(() => window.scrollTo(0, 0));
      const m = await measure(page);
      assert.strictEqual(m.running.length, 3);
      const inside = m.running.filter((b) => b.top >= 0 && b.left >= 0 && b.bottom <= IPAD.height && b.right <= IPAD.width);
      assert.strictEqual(inside.length, 3, 'running cards inside the viewport: ' + JSON.stringify(m.running));
      const below = m.nodes.filter((b) => b.bottom > m.pipe.bottom + 0.5);
      assert.deepStrictEqual(below, [], 'nodes below the board bottom ' + m.pipe.bottom);
      assert.ok(m.share >= MIN_BOARD_SHARE, `board share ${m.share.toFixed(2)} < ${MIN_BOARD_SHARE}`);
    });
  });

  for (const vp of [IPAD, IPAD_AIR]) {
    await t.test(`${label(vp)}: every button and link of the board and the inspector is at least 44x44 on a touch screen`, async () => {
      live.snap = () => snapshotOf({ gate: true });
      await open(vp, 'light', async ({ page }) => {
        const idle = await measure(page);
        assert.ok(idle.coarse, 'the touch context reports a coarse pointer');
        await page.locator('#pipe .node[data-id="a-run2"]').click();
        await page.locator('#drawer #drawer-title').waitFor();
        const m = await measure(page);
        for (const set of [idle, m]) {
          assert.ok(set.targets.length > 0);
          const small = set.targets.filter((b) => b.w < TARGET - 0.5 || b.h < TARGET - 0.5);
          assert.deepStrictEqual(small, [], 'targets under 44 px');
        }
      });
    });
  }
});
