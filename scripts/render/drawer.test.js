'use strict';
// SCENARIOS UI-14: the pipeline view's detail drawer, the permanent inspector of UI-R41, in a real browser against a
// stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { T0 } = H;
const task = (id, state, extra = {}) => H.task(id, 'p', state, { created_at: new Date(T0).toISOString(), ...extra });

// snapshotOf has 14 queued tasks (one rail card) and an owner band above the cells, so the gate card sits below a short screen.
function snapshotOf(two) {
  const tasks = [];
  for (let i = 0; i < 14; i++) tasks.push({ ...task('q' + i, 'queued'), created_at: new Date(T0 + i * 1000).toISOString() });
  const later = (n) => new Date(T0 + 100000 + n * 1000).toISOString();
  tasks.push({ ...task('ask', 'needs_owner'), created_at: later(1) });
  tasks.push({ ...task('bad', 'failed'), created_at: later(2) });
  tasks.push({ ...task('fix', 'running'), created_at: later(3) });
  tasks.push({ ...task('rdy', 'gating', { pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234def5678', reviewer: 'claude', summary: 'CI green, review passed' }, pr_url: 'https://forge.test/p/pulls/7' }), created_at: later(4) });
  const snap = H.snapshotOf({
    tasks, holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: later(0) }],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    questions: [{ id: 'qq1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: true, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite', description: 'one file' }, { label: 'postgres', description: 'a server' }], task_revision: 3, asked_at: later(1) }],
  });
  if (two) snap.questions.unshift({ id: 'qq0', task_id: 'ask', project: 'p', kind: 'permission', allow_text: false, question: 'Allow AskUserQuestion?', recommended: 1,
    options: [{ label: 'Allow' }, { label: 'Deny' }], task_revision: 3, asked_at: new Date(T0 + 50000).toISOString() });
  return snap;
}

const STALE = { status: 409, body: H.apiError('stale', 'stale: question qq0 is no longer open; read its open questions again') };

async function stubDaemon() {
  const flags = { two: false, refuse: false };
  const daemon = await H.startDaemon({ snapshot: () => snapshotOf(flags.two), command: () => (flags.refuse ? STALE : null) });
  return { ...daemon, state: flags };
}

async function open(browser, base, height = 600) {
  return H.openPage(browser, base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1280, height } });
}

// emptied waits for the inspector to show its empty state after a close.
const emptied = (page) => page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Overview');
const pick = (page, id) => page.evaluate((i) => document.querySelector(`.node[data-id="${i}"]`).click(), id);
const graph = (page) => page.evaluate(() => {
  const c = document.querySelector('.canvas').getBoundingClientRect();
  return { w: c.width, transform: getComputedStyle(document.querySelector('.canvas')).transform, top: Math.round(c.top + window.scrollY) };
});

test('UI-14 the detail drawer', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('selecting scrolls the node into view without moving the board, closing restores the scroll', async () => {
    const { context, page, errors } = await open(browser, daemon.base, 200);
    try {
      // 120 px into the canvas, below the insight strip (UI-R19)
      const y0 = await page.evaluate(() => { const s = document.querySelector('.insight'); return 120 + (s ? document.getElementById('pipe').offsetTop - s.offsetTop : 0); });
      await page.evaluate((y) => window.scrollTo(0, y), y0);
      const before = await graph(page);
      const sy = await page.evaluate(() => window.scrollY);
      assert.strictEqual(sy, y0);

      await page.waitForSelector('#drawer[open]');
      await pick(page, 'rdy');
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Task rdy');
      const seen = await page.evaluate(() => {
        const n = document.querySelector('.node[data-id="rdy"]').getBoundingClientRect();
        const d = document.getElementById('drawer').getBoundingClientRect();
        return { top: n.top, bottom: n.bottom, right: n.right, innerHeight: window.innerHeight, drawerLeft: d.left, drawerPosition: getComputedStyle(document.getElementById('drawer')).position };
      });
      assert.strictEqual(seen.drawerPosition, 'sticky');
      assert.ok(seen.top >= 0 && seen.bottom <= seen.innerHeight, `node is in the viewport: ${JSON.stringify(seen)}`);
      assert.ok(seen.right <= seen.drawerLeft, 'node is not under the drawer');
      assert.notStrictEqual(await page.evaluate(() => window.scrollY), y0, 'opening scrolled the page');
      assert.deepStrictEqual(await graph(page), before, 'the graph did not move or rescale');

      await page.locator('#drawer .dclose').click();
      await emptied(page);
      assert.strictEqual(await page.evaluate(() => window.scrollY), y0, 'closing restores the exact scroll');
      assert.deepStrictEqual(await graph(page), before);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('UI-17 the gate verdict renders as text: gate, state, PR link, head cut to 7, reviewer', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'rdy');
      await page.locator('#drawer .facts').waitFor();
      const facts = await page.locator('#drawer .facts').evaluate((dl) => [...dl.children].map((n) => n.textContent));
      assert.deepStrictEqual(facts, ['Checks', 'github', 'State', 'green', 'Pull request', '#7', 'Head', 'abc1234', 'Reviewer', 'claude']);
      assert.strictEqual(await page.locator('#drawer .facts a').getAttribute('href'), 'https://forge.test/p/pulls/7');
      assert.ok(!(await page.locator('#drawer').innerText()).includes('[object'));
    } finally { await context.close(); }
  });

  await t.test('UI-17 both task link forms open the task page', async () => {
    for (const hash of ['#task/ask', '#/task/ask']) {
      const context = await browser.newContext({ viewport: { width: 1280, height: 600 } });
      try {
        const page = await context.newPage();
        await page.goto(daemon.base + '/' + hash);
        await page.waitForSelector('main h2');
        assert.strictEqual(await page.locator('main h2').innerText(), 'Task ask', hash);
      } finally { await context.close(); }
    }
  });

  await t.test('a question is answered with its id and revision', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      await pick(page, 'ask');
      await page.locator('#drawer .now').waitFor();
      assert.match(await page.locator('#drawer .now').innerText(), /Which store\?/);
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#drawer .now button', { hasText: 'postgres' }).click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask/answer', body: { answer: '2', question_id: 'qq1', revision: 3 } }]);
      assert.deepStrictEqual(daemon.posts.map((p) => p.auth), ['']);
    } finally { await context.close(); }
  });

  await t.test('a refused answer leaves the options usable', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      daemon.state.refuse = true;
      await pick(page, 'ask');
      const opt = page.locator('#drawer .now button', { hasText: 'postgres' });
      await opt.click();
      await page.locator('#drawer .now .qerr').waitFor();
      await page.waitForFunction(() => !document.querySelector('#drawer .now button.opt').disabled);
      assert.strictEqual(daemon.posts.length, 1);
      assert.ok(await opt.isEnabled(), 'the option can be clicked again');
    } finally { daemon.state.refuse = false; await context.close(); }
  });

  await t.test('OA-31 a refused answer stays readable at the question until dismissed', async () => {
    daemon.state.two = true;
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      daemon.state.refuse = true;
      await page.reload();
      await page.waitForSelector('#pipe[data-ready]');
      await H.openNeeds(page);
      const card = page.locator('#review .rcard');
      await card.waitFor();
      assert.ok(await card.locator('button.opt').count() > 0, 'the older question offers its own answer');
      daemon.state.two = false;
      await page.locator('#review .rnext').click();
      await card.locator('button', { hasText: 'postgres' }).waitFor();
      const refreshed = page.waitForResponse((r) => r.url().endsWith('/snapshot'));
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), card.locator('button', { hasText: 'postgres' }).click()]);
      await refreshed;
      const err = card.locator('.qerr');
      await err.waitFor();
      assert.match(await err.innerText(), /no longer open/);
      assert.ok(await err.isVisible(), 'the refusal survives the refresh that follows');
      await err.locator('.dismiss').click();
      await err.waitFor({ state: 'detached' });
    } finally { daemon.state.refuse = false; daemon.state.two = false; await context.close(); }
  });

  await t.test('OA-53 the drawer offers every open question of a task', async () => {
    daemon.state.two = true;
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'ask');
      await page.locator('#drawer .now').waitFor();
      assert.match(await page.locator('#drawer .now').innerText(), /Which store\?/);
      assert.ok(await page.locator('#drawer .now button.opt').count() > 2, 'both questions have their options');
    } finally { daemon.state.two = false; await context.close(); }
  });

  await t.test('go needs a second click', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      await pick(page, 'rdy');
      await page.locator('#drawer .now').waitFor();
      assert.match(await page.locator('#drawer .now').innerText(), /CI green, review passed/);
      const go = page.locator('#drawer .now button.go');
      await go.click();
      assert.match(await go.innerText(), /Confirm/);
      assert.deepStrictEqual(daemon.posts, [], 'the first click sends nothing');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), go.click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.auth]), [['/api/v1/tasks/rdy/go', '']]);
    } finally { await context.close(); }
  });

  await t.test('lifting a hold needs a second click', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      await pick(page, 'fix');
      await page.locator('#drawer .now').waitFor();
      assert.match(await page.locator('#drawer .now').innerText(), /main is red/);
      const lift = page.locator('#drawer .now button.lift');
      await lift.click();
      assert.match(await lift.innerText(), /Confirm/);
      assert.deepStrictEqual(daemon.posts, [], 'the first click sends nothing');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), lift.click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/holds/h1/lift']);
    } finally { await context.close(); }
  });

  await t.test('a failed task is resumed', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      await pick(page, 'bad');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#drawer .now button.resume').click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/bad/resume']);
    } finally { await context.close(); }
  });

  await t.test('cancelling a failed task needs a second click', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      await pick(page, 'bad');
      await page.locator('#drawer .now details.more summary').click();
      const cancel = page.locator('#drawer .now button.danger');
      await cancel.click();
      assert.match(await cancel.innerText(), /Confirm/);
      assert.deepStrictEqual(daemon.posts, [], 'the first click sends nothing');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), cancel.click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/bad/cancel']);
    } finally { await context.close(); }
  });

  await t.test('Escape empties the inspector; it stays open with Waits for you, Moving now and Merged today', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'fix');
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Task fix');
      await page.keyboard.press('Escape');
      await emptied(page);
      assert.deepStrictEqual(await page.locator('#drawer .insp-sec h3').evaluateAll((ns) => ns.map((n) => n.firstChild.textContent)), ['Waits for you', 'Moving now', 'Merged today']);
      await page.locator('#drawer .insp-sec[data-section="moving"] button', { hasText: 'Task fix' }).click();
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Task fix');
    } finally { await context.close(); }
  });
});

// UI-R04: the drawer head holds a 30-character id on one line, the close button is 44x44 at the top right, and the
// page header is the only banner.
test('UI-R04 the drawer head layout', async (t) => {
  const id = 'long-task-id-0123456789-abcdef';
  assert.strictEqual(id.length, 30);
  const snap = H.snapshotOf({ tasks: [task(id, 'running', { title: 'A title that is long enough to take more than one line in the drawer head' })],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }] });
  const daemon = await H.startDaemon({ snapshot: () => snap });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  // 1024 px is the phone layout (a row opens the task page, no drawer); 1100x768 is the narrowest drawer
  for (const [width, height, ready] of [[1440, 900, '#pipe[data-ready]'], [1100, 768, '#pipe[data-ready]']]) {
    await t.test(`${width}x${height}`, async () => {
      const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready, viewport: { width, height } });
      try {
        await page.evaluate((i) => document.querySelector(`.node[data-id="${i}"], .mrow[data-id="${i}"]`).click(), id);
        await page.waitForSelector('#drawer[open] .dclose');
        const m = await page.evaluate(() => {
          const r = (s) => document.querySelector(s).getBoundingClientRect();
          return { drawer: r('#drawer'), close: r('#drawer .dclose'), title: r('#drawer h2'), tid: r('#drawer .tid'), chips: r('#drawer .chips'), pill: r('#drawer .chips .pill'),
            tidTitle: document.querySelector('#drawer .tid').title, closeLabel: document.querySelector('#drawer .dclose').getAttribute('aria-label'),
            banners: document.querySelectorAll('header, [role="banner"]').length };
        });
        assert.deepStrictEqual([m.close.width, m.close.height], [44, 44]);
        assert.ok(m.drawer.right - m.close.right < 16 && m.close.top - m.drawer.top <= 12, `close sits at the top right: ${JSON.stringify(m)}`);
        assert.ok(m.tid.height <= 20, `the id is one line: ${m.tid.height}`);
        assert.strictEqual(m.tidTitle, id, 'the full id is the tooltip');
        assert.strictEqual(m.closeLabel, 'Close task details');
        assert.ok(m.title.top >= m.tid.bottom, 'the title is below the id');
        assert.ok(m.chips.top >= m.title.bottom, 'the chips are below the title');
        assert.ok(m.pill.left - m.chips.left < 1, 'the state pill starts the chips row');
        assert.strictEqual(m.banners, 1, 'one banner landmark');
      } finally { await context.close(); }
    });
  }
});

// UI-R04b: the drawer takes focus, keeps it across a live re-render and stays clear of the selected node.
test('UI-R04b the drawer focus, live re-render and reveal', async (t) => {
  const mk = (title) => H.snapshotOf({
    tasks: [task('rdy', 'gating', { title: 'Ready one', pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234def5678', reviewer: 'claude', summary: 'ok' } }),
      task('ask', 'needs_owner', { title })],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    questions: [{ id: 'qq1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: false, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite' }, { label: 'postgres' }], task_revision: 3, asked_at: new Date(T0).toISOString() }],
  });
  let snap = mk('Ask one');
  const daemon = await H.startDaemon({ snapshot: () => snap });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const active = (page) => page.evaluate(() => { const a = document.activeElement; return a.id || a.dataset.id || a.textContent.trim(); });

  await t.test('focus to the title, Tab reaches an option within 5 stops, Escape returns to the node', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } });
    try {
      await page.locator('.node[data-id="ask"]').click();
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Ask one');
      assert.strictEqual(await active(page), 'drawer-title');
      assert.strictEqual(await page.evaluate(() => document.getElementById('drawer').getAttribute('aria-modal')), 'false');
      let stops = 0;
      for (; stops < 5; stops++) {
        await page.keyboard.press('Tab');
        if (await page.evaluate(() => document.activeElement.closest('#drawer .now') !== null && document.activeElement.matches('button'))) break;
      }
      assert.ok(stops < 5, 'an option button is within 5 Tab stops');
      await page.keyboard.press('Escape');
      await emptied(page);
      assert.strictEqual(await active(page), 'ask');
    } finally { await context.close(); }
  });

  await t.test('a live re-render keeps focus and the drawer scroll', async () => {
    snap = mk('Ask one');
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 300 } });
    try {
      await page.locator('.node[data-id="ask"]').click();
      await page.waitForSelector('#drawer[open] .now button');
      const label = await page.evaluate(() => { const b = document.querySelector('#drawer .now button'); b.focus(); return b.textContent.trim(); });
      await page.evaluate(() => { const d = document.getElementById('drawer'); d.scrollTop = 50; });
      const top = await page.evaluate(() => document.getElementById('drawer').scrollTop);
      assert.ok(top > 0, 'the drawer scrolls at this height');
      snap = mk('Ask one, renamed');
      daemon.push({ seq: 1, type: 'task_state', task_id: 'ask', run_id: '', detail: 'x' });
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Ask one, renamed');
      assert.strictEqual(await active(page), label);
      assert.strictEqual(await page.evaluate(() => document.getElementById('drawer').scrollTop), top);
    } finally { await context.close(); }
  });

  for (const [width, height, drawerWidth] of [[1100, 768, 360], [1440, 900, 400]]) {
    await t.test(`${width}x${height}: the drawer is ${drawerWidth}px and the selected node is clear of it`, async () => {
      const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width, height } });
      try {
        await page.locator('.node[data-id="rdy"]').click();
        await page.waitForSelector('#drawer[open]');
        await page.waitForFunction(() => { const n = document.querySelector('.node[data-id="rdy"]').getBoundingClientRect(); return n.right <= document.getElementById('drawer').getBoundingClientRect().left - 16; });
        const m = await page.evaluate(() => ({ w: document.getElementById('drawer').getBoundingClientRect().width,
          lane: document.querySelector('.lanehead h2').getBoundingClientRect().left }));
        assert.strictEqual(m.w, drawerWidth);
        assert.ok(m.lane >= 0, 'the lane head stays visible');
      } finally { await context.close(); }
    });
  }
});
