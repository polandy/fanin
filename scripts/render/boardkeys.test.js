'use strict';
// SCENARIOS UI-R39, UI-R40: the desktop pipeline renders its rows keyed by task id in a real browser: a refresh that
// changes one task replaces that node only; a removed task disappears; a task that changes project moves lanes.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const DESKTOP = { width: 1440, height: 900 };
const SNAPSHOT = (r) => r.url().endsWith('/api/v1/snapshot');
const PROJECTS = ['alpha', 'beta', 'gamma'];
const STATES = ['running', 'gating', 'queued', 'queued'];

// tasksOf is four open tasks per project; over replaces fields of a task by id, drop leaves tasks out.
function tasksOf(over = {}, drop = []) {
  const out = [];
  PROJECTS.forEach((p, pi) => STATES.forEach((s, i) => {
    const id = p.slice(0, 2) + '-' + i;
    if (!drop.includes(id)) out.push(H.task(id, p, s, { created_at: at(pi * 10 + i), title: 'Task ' + id, ...over[id] }));
  }));
  return out;
}

const snapshotOf = (tasks) => H.snapshotOf({ projects: PROJECTS, tasks,
  project_info: PROJECTS.map((name) => ({ name, max_parallel: 2, color: 'blue' })) });

// mark tags the pipe and every task node with an expando that only the same DOM node keeps.
const mark = (page) => page.evaluate(() => {
  document.getElementById('pipe').keyedMark = true;
  for (const n of document.querySelectorAll('#pipe .node[data-id]')) n.keyedMark = n.dataset.id;
});

// redraw serves tasks on the next read, refreshes and waits until the pipeline is laid out again.
async function redraw(page, live, tasks) {
  live.snap = snapshotOf(tasks);
  await Promise.all([page.waitForResponse(SNAPSHOT), page.evaluate(async () => (await import('./app.js')).refresh())]);
  await page.waitForSelector('#pipe[data-ready]');
}

// nodes is each task node by id: whether it is the marked node, and the lane it sits in.
const nodes = (page) => page.evaluate(() => {
  const lanes = [...document.querySelectorAll('#pipe .lane[data-project]')].map((l) => ({ p: l.dataset.project, top: l.offsetTop, bottom: l.offsetTop + l.offsetHeight }));
  return [...document.querySelectorAll('#pipe .node[data-id]')].map((n) => ({
    id: n.dataset.id, kept: n.keyedMark === n.dataset.id, lane: (lanes.find((l) => n.offsetTop >= l.top && n.offsetTop < l.bottom) || {}).p,
  }));
});

test('UI-R39 UI-R40 the pipeline keeps the DOM nodes of unchanged tasks across a refresh', async (t) => {
  const live = { snap: snapshotOf(tasksOf()) };
  const daemon = await H.startDaemon({ snapshot: () => live.snap });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page, errors }) => {
    live.snap = snapshotOf(tasksOf());
    await page.evaluate(async () => (await import('./app.js')).refresh());
    await page.waitForSelector('#pipe[data-ready]');
    await mark(page);
    await fn(page);
    assert.deepStrictEqual(errors, []);
  });

  await t.test('UI-R39 one changed task: only its node is new, the pipe and every other node are kept', async () => {
    await open(async (page) => {
      await redraw(page, live, tasksOf({ 'be-0': { title: 'Task be-X' } }));
      const all = await nodes(page);
      assert.strictEqual(all.length, PROJECTS.length * STATES.length);
      assert.deepStrictEqual(all.filter((n) => !n.kept).map((n) => n.id), ['be-0']);
      assert.strictEqual(await page.evaluate(() => document.getElementById('pipe').keyedMark), true, 'the pipe is the same element');
      assert.match(await page.locator('#pipe .node[data-id="be-0"]').innerText(), /Task be-X/);
    });
  });

  await t.test('UI-R40 a removed task\'s node disappears; the others are kept', async () => {
    await open(async (page) => {
      await redraw(page, live, tasksOf({}, ['ga-1']));
      const all = await nodes(page);
      assert.ok(!all.some((n) => n.id === 'ga-1'), 'ga-1 is gone');
      assert.strictEqual(await page.locator('[data-id="ga-1"]').count(), 0, 'no stale copy anywhere');
      assert.deepStrictEqual(all.filter((n) => !n.kept && !n.id.startsWith('ga-')).map((n) => n.id), [], 'the other lanes keep their nodes');
    });
  });

  await t.test('UI-R40 a task that changes project is drawn once, in its new lane', async () => {
    await open(async (page) => {
      await redraw(page, live, tasksOf({ 'al-0': { project: 'gamma' } }));
      const all = await nodes(page);
      const moved = all.filter((n) => n.id === 'al-0');
      assert.strictEqual(moved.length, 1, 'drawn once');
      assert.strictEqual(moved[0].lane, 'gamma');
      assert.strictEqual(moved[0].kept, false, 'a moved node is a new node');
      const kept = all.filter((n) => n.kept).map((n) => n.id);
      for (const id of ['be-0', 'be-1', 'be-2', 'be-3']) assert.ok(kept.includes(id), id + ' keeps its node: ' + kept);
    });
  });
});
