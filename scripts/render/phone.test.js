'use strict';
// SCENARIOS UI-16: the pipeline view's phone layout, in a real browser at a phone viewport against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { width: 390, height: 844 };
const TOUCH_MIN = 44;

const task = (id, project, state, extra = {}) => H.task(id, project, state, extra);

// snapshotOf lists the calm project z first: the phone must still put p, which needs the owner, on top.
function snapshotOf() {
  const tasks = [
    task('r1', 'z', 'running', { created_at: at(1) }), task('r2', 'z', 'gating', { created_at: at(2) }), task('z4', 'z', 'queued', { created_at: at(3) }),
    task('ask', 'p', 'needs_owner', { created_at: at(4) }), task('bad', 'p', 'failed', { created_at: at(5) }),
    task('down', 'p', 'queued', { after: ['bad'], created_at: at(6) }), task('fix', 'p', 'running', { created_at: at(7) }),
    task('rdy', 'p', 'gating', { pr: 7, created_at: at(8), gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
  ];
  return H.snapshotOf({
    projects: ['z', 'p'], tasks,
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: at(0) }],
    project_info: [{ name: 'z', max_parallel: 2, color: 'teal' }, { name: 'p', max_parallel: 2, color: 'blue' }],
    questions: [{ id: 'qq1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: true, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite' }, { label: 'postgres' }], task_revision: 3, asked_at: at(4) }],
    board: [H.emptyBoard('z'),
      { project: 'p', done: { count: 3, newest: [{ id: 'd1', title: 'Old one', state: 'done' }, { id: 'd2', title: 'Old two', state: 'done' }] },
        next: [], waiting: [], ready: [], holds: [], decisions: [] }],
  });
}

async function stubDaemon() {
  const live = { snap: snapshotOf };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  return { ...daemon, live };
}

// open shows the cards with p's open through its deep link (UI-R51); '#pipeline' shows them all closed.
async function open(browser, daemon, hash = '#pipeline?open=p', ready = '.mproj') {
  daemon.posts.length = 0;
  return H.openPage(browser, daemon.base, { hash, ready, viewport: PHONE, hasTouch: true, isMobile: true });
}

const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, w: r.width, h: r.height }; });
const summary = (page, project) => page.locator(`.mproj[data-project="${project}"] .msum`).innerText().then((s) => s.replace(/\s+/g, ' ').trim());

test('UI-16 the phone layout of the pipeline view', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('one card per project, the most urgent first, all closed at first, with summary counts', async () => {
    const { context, page, errors } = await open(browser, daemon, '#pipeline');
    try {
      assert.deepStrictEqual(await page.locator('.mproj').evaluateAll((ns) => ns.map((n) => n.dataset.project)), ['p', 'z']);
      assert.deepStrictEqual(await page.locator('.mproj-h').evaluateAll((ns) => ns.map((n) => n.getAttribute('aria-expanded'))), ['false', 'false']);
      assert.strictEqual(await summary(page, 'p'), '3 need you 1 being fixed 1 running 3 done');
      assert.strictEqual(await summary(page, 'z'), '1 running 1 in gate 1 queued');
      assert.strictEqual(await page.locator('.canvas').count(), 0, 'no zoomable canvas on a phone');
      assert.strictEqual(await page.locator('.mproj[data-project="z"] .mrow').count(), 0, 'a collapsed card lists no row');
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'the page does not scroll sideways');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('a worker-owned problem reads being fixed in the warn colour with 4.5:1 contrast in both schemes', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const mc = '.mproj[data-project="p"] .mc.stuck';
      assert.strictEqual(await page.locator(mc).innerText(), '1 being fixed');
      const warn = await page.evaluate(() => { const p = document.createElement('i'); p.style.color = 'var(--warn)'; document.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; });
      const style = await page.locator(mc).evaluate((n) => { const s = getComputedStyle(n); return { color: s.color, weight: s.fontWeight }; });
      assert.deepStrictEqual(style, { color: warn, weight: '600' });
      for (const scheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme: scheme });
        const ratio = await H.contrastOf(page, mc);
        assert.ok(ratio >= 4.5, `${scheme} ${ratio}`);
      }
    } finally { await context.close(); }
  });

  await t.test('a task without an owner action is listed as being fixed above the lists, never folded', async () => {
    daemon.live.snap = () => H.snapshotOf({ projects: ['p'], tasks: [...H.redGateTasks('p').slice(2), task('x', 'p', 'queued', { after: ['g-ci'], created_at: at(60) })] });
    const { context, page } = await open(browser, daemon);
    try {
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mattn .mrow.b-stuck[data-id="g-ci"]').count(), 1);
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mc.stuck').innerText(), '1 being fixed');
    } finally { daemon.live.snap = snapshotOf; await context.close(); }
  });

  await t.test('an open card shows rows with the action only on rows that wait for the owner, done tasks fold', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const rows = await page.locator('.mproj[data-project="p"] .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id));
      assert.deepStrictEqual([...rows].sort(), ['ask', 'bad', 'down', 'fix', 'rdy']);
      assert.deepStrictEqual((await page.locator('.mproj[data-project="p"] .mattn .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id))).sort(), ['ask', 'bad', 'down', 'rdy'], 'what needs the owner or is being fixed stands above the lists');
      assert.strictEqual(await page.locator('.mrow[data-id="ask"] button').innerText(), 'Answer');
      assert.strictEqual(await page.locator('.mrow[data-id="rdy"] button').innerText(), 'Review');
      assert.strictEqual(await page.locator('.mrow[data-id="bad"] button').innerText(), 'Review');
      assert.match(await page.locator('.mrow[data-id="down"] .ms').innerText(), /blocked/);
      assert.strictEqual(await page.locator('.mrow[data-id="fix"] .why').count(), 0);
      assert.match(await page.locator('.mrow[data-id="bad"] .ms').innerText(), /blocks 1/);
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mbanner').count(), 1, 'the CI hold has a banner');
      assert.strictEqual(await page.locator('.mrow.b-done').count(), 0, 'Done is closed');
      await page.locator('.mproj[data-project="p"] .msec[data-sec="done"] .msec-h').tap();
      assert.deepStrictEqual(await page.locator('.mrow.b-done').evaluateAll((ns) => ns.map((n) => n.dataset.id)), ['d1', 'd2']);
    } finally { await context.close(); }
  });

  await t.test('tapping a card header opens it and closes the other one; a second tap closes it', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mproj[data-project="z"] .mproj-h').tap();
      assert.strictEqual(await page.locator('.mproj[data-project="z"] .mrow').count(), 1, 'Running is open: r1');
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mrow').count(), 0, 'p closed');
      await page.locator('.mproj[data-project="z"] .mproj-h').tap();
      assert.strictEqual(await page.locator('.mproj .mrow').count(), 0);
      await page.locator('.mproj[data-project="p"] .mproj-h').tap();
      assert.ok(await page.locator('.mproj[data-project="p"] .mrow').count() > 0);
    } finally { await context.close(); }
  });

  await t.test('a row opens the task page, not a sheet; go is a button of its Now box and needs a second tap', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id="rdy"] button').tap();
      await page.waitForSelector('#taskpage[data-ready] .now');
      assert.strictEqual(await page.evaluate(() => location.hash), '#task/rdy');
      assert.ok(await page.locator('#drawer').isHidden(), 'no sheet on a phone');
      const go = await box(page, '#taskpage .now .go');
      assert.ok(go.h >= TOUCH_MIN);
      await page.locator('#taskpage .now .go').tap();
      assert.deepStrictEqual(daemon.posts, [], 'the first tap only arms go');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#taskpage .now .go').tap()]);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/rdy/go', body: {} }]);
    } finally { await context.close(); }
  });

  await t.test('a question is answered on the task page', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id="ask"] button').tap();
      await page.waitForSelector('#taskpage[data-ready] .now');
      assert.match(await page.locator('#taskpage .now').innerText(), /Which store\?/);
      await page.locator('#taskpage label', { hasText: 'postgres' }).tap();
      assert.deepStrictEqual(daemon.posts, [], 'a tap on an option only selects it');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#taskpage .send').tap()]);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask/answer', body: { answer: '2', question_id: 'qq1', revision: 3 } }]);
    } finally { await context.close(); }
  });

  await t.test('the tab bar is fixed at the bottom with Now, Projects, Queue and Decisions, the header nav is gone', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const bar = await box(page, '#tabbar');
      assert.strictEqual(await page.evaluate(() => getComputedStyle(document.getElementById('tabbar')).position), 'fixed');
      assert.strictEqual(Math.round(bar.bottom), PHONE.height);
      assert.deepStrictEqual(await page.locator('#tabbar > *').evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => n.textContent.replace(/\s+/g, ' ').trim())),
        ['Now 4 need you', 'Projects', 'Queue', 'Decisions']);
      assert.strictEqual(await page.locator('#tabbar a[data-view="projects"]').getAttribute('aria-current'), 'page');
      assert.ok(!(await page.locator('body > header nav').isVisible()), 'the header nav is hidden');
      await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
      assert.ok((await box(page, '.mproj:last-child')).bottom <= bar.top, 'the last card is not hidden behind the tab bar');
      await page.locator('#tabbar a[data-view="now"]').tap();
      await page.waitForFunction(() => location.hash === '#now');
    } finally { await context.close(); }
  });

  await t.test('every touch target is at least 44 px high', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id=\"ask\"] button').tap();
      const small = await page.evaluate((min) => [...document.querySelectorAll('.mproj-h, .msec-h, .disc-chip, .disc-back, .disc-collapse, .mrow button, #tabbar > *, #drawer button, .mbanner button')]
        .filter((n) => n.offsetParent !== null || getComputedStyle(n).position === 'fixed')
        .filter((n) => n.getBoundingClientRect().height < min)
        .map((n) => n.className + ' ' + n.getBoundingClientRect().height), TOUCH_MIN);
      assert.deepStrictEqual(small, []);
    } finally { await context.close(); }
  });

  await t.test('the review link in Needs you opens the review mode, its buttons are big and walk the queue', async () => {
    const { context, page } = await open(browser, daemon, '#now', '.now');
    try {
      await page.locator('a.now-review').tap();
      await page.waitForSelector('#review:not([hidden])');
      assert.strictEqual(await page.locator('#review .pos').innerText(), '1 of 4');
      for (const b of ['.rprev', '.rlater', '.rnext']) {
        const r = await box(page, '#review ' + b);
        assert.ok(r.h >= TOUCH_MIN, `${b} is ${r.h} px high`);
        assert.ok(r.bottom <= PHONE.height);
      }
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'q:qq1');
      await page.locator('#review .rnext').tap();
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'go:rdy');
      await page.locator('#review .rlater').tap();
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'failed:bad');
      await page.locator('#review .rprev').tap();
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'go:rdy');
      await page.locator('#review .rmain button.go').tap();
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#review .rmain button.go', { hasText: 'Confirm go' }).tap()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/rdy/go', body: {} }]);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'the review does not scroll sideways');
      await page.locator('#review .rclose').tap();
      await page.waitForSelector('#review', { state: 'hidden' });
      assert.ok(await page.locator('.now').count() > 0, 'leaving shows Now again');
    } finally { await context.close(); }
  });

  await t.test('UI-17 the phone opens on Now, the desktop on the pipeline', async () => {
    const phone = await open(browser, daemon, '', '.now');
    try {
      assert.strictEqual(await phone.page.locator('nav a.active, #tabbar .active').first().getAttribute('data-view'), 'now');
    } finally { await phone.context.close(); }
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    try {
      const page = await context.newPage();
      await page.goto(daemon.base + '/');
      await page.waitForSelector('#pipe');
      assert.strictEqual(await page.locator('.mproj, .now').count(), 0);
      assert.strictEqual(await page.evaluate(() => document.querySelector('nav a.active').dataset.view), 'pipeline');
    } finally { await context.close(); }
  });

  await t.test('UI-17 nothing needs you only when the Needs you count is zero', async () => {
    const calm = () => ({ ...snapshotOf(), questions: [], holds: [], tasks: [task('r1', 'z', 'running')] });
    const noQuestion = () => ({ ...snapshotOf(), questions: [], tasks: snapshotOf().tasks.filter((x) => x.id !== 'ask') });
    for (const [name, snap, quiet] of [['holds and failures but no question', noQuestion, false], ['nothing at all', calm, true]]) {
      daemon.live.snap = snap;
      const { context, page } = await open(browser, daemon, '#now', '.now');
      try {
        const badge = await page.locator('#needs-tab .count').innerText();
        const text = await page.locator('#now-needs').innerText();
        assert.strictEqual(/Nothing needs you/.test(text), quiet, `${name}: ${text}`);
        assert.strictEqual(badge === '0', quiet, `${name}: badge ${badge}`);
        if (!quiet) assert.strictEqual(await page.locator('#now-needs .now-row').count(), Number(badge));
      } finally { await context.close(); daemon.live.snap = snapshotOf; }
    }
  });

  await t.test('UI-17 form fields stay at 16 px or more so iOS does not zoom on focus', async () => {
    const { context, page } = await open(browser, daemon, '#now', '.now');
    try {
      await page.locator('a.now-review').tap();
      await page.waitForSelector('#review textarea[name=text]');
      const sizes = await page.evaluate(() => [...document.querySelectorAll('input, textarea, select')].map((n) => parseFloat(getComputedStyle(n).fontSize)));
      assert.ok(sizes.length > 0);
      assert.deepStrictEqual(sizes.filter((n) => n < 16), []);
    } finally { await context.close(); }
  });

  await t.test('UI-R12 a waiting chain folds into one row and the fold is remembered per project', async () => {
    daemon.live.snap = () => H.snapshotOf({ projects: ['p'], tasks: [task('c1', 'p', 'running', { created_at: at(1) }),
      task('c2', 'p', 'queued', { after: ['c1'], created_at: at(2) }), task('c3', 'p', 'queued', { after: ['c2'], created_at: at(3) })] });
    const { context, page } = await open(browser, daemon, '#pipeline?open=p&section=waiting');
    try {
      const fold = page.locator('.mproj[data-project="p"] .chain-fold');
      assert.strictEqual((await fold.locator('span').first().innerText()).trim(), 'Chain · 2 tasks · next: Task c2');
      assert.strictEqual(await page.locator('.mrow[data-id="c2"]').count(), 0, 'a folded chain lists no member');
      await fold.click();
      assert.deepStrictEqual(await page.locator('.msec[data-sec="waiting"] .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id)), ['c3', 'c2'], 'the task that waits sits above the task it waits for');
      await page.reload();
      await page.waitForSelector('.mproj');
      assert.strictEqual(await page.locator('.mrow[data-id="c2"]').count(), 1, 'the fold state survives a reload');
    } finally { daemon.live.snap = snapshotOf; await context.close(); }
  });

  await t.test('UI-17 an open card lists its tasks in Running, In gate, Waiting and Done, one list at a time', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mproj[data-project="z"] .mproj-h').tap();
      const ids = () => page.locator('.mproj[data-project="z"] .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id));
      assert.deepStrictEqual(await ids(), ['r1']);
      const heads = page.locator('.mproj[data-project="z"] .msec-h');
      assert.deepStrictEqual((await heads.allInnerTexts()).map((x) => x.split('\n')[0].trim()), ['Running · 1', 'In gate · 1', 'Waiting · 1', 'Done · 0']);
      const waiting = page.locator('.mproj[data-project="z"] .msec[data-sec="waiting"] .msec-h');
      assert.strictEqual(await waiting.locator('.fold-why').innerText(), '1 ready');
      await waiting.tap();
      assert.deepStrictEqual(await ids(), ['z4']);
      assert.strictEqual(await page.locator('.mproj[data-project="z"] a.qv-link').innerText(), 'Open in Queue →');
    } finally { await context.close(); }
  });

  await t.test('widening the window switches to the desktop graph and back', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.setViewportSize({ width: 1280, height: 800 });
      await page.waitForSelector('#pipe[data-ready]');
      assert.strictEqual(await page.locator('.mproj').count(), 0);
      assert.ok(!(await page.locator('#tabbar').isVisible()), 'no tab bar on the desktop');
      await page.setViewportSize(PHONE);
      await page.waitForSelector('.mproj');
      assert.strictEqual(await page.locator('.canvas').count(), 0);
    } finally { await context.close(); }
  });
});
