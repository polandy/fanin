'use strict';
// SCENARIOS UI-16: the pipeline view's phone layout, in a real browser at a phone viewport against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const WEB = path.join(__dirname, '../../internal/api/web');
const TOKEN = 'phone-test-token';
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
const T0 = Date.UTC(2026, 10, 30, 12);
const at = (n) => new Date(T0 + n * 1000).toISOString();
const PHONE = { width: 390, height: 844 };
const TOUCH_MIN = 44;

const task = (id, project, state, extra = {}) => ({
  id, project, title: 'Task ' + id, prompt: 'do ' + id, shape: 'pr', state, after: [], model: 'sonnet', revision: 3, created_at: at(0), ...extra,
});

// snapshotOf lists the calm project z first: the phone must still put p, which needs the owner, on top.
function snapshotOf() {
  const tasks = [
    task('r1', 'z', 'running', { created_at: at(1) }), task('r2', 'z', 'gating', { created_at: at(2) }), task('z4', 'z', 'queued', { created_at: at(3) }),
    task('ask', 'p', 'needs_owner', { created_at: at(4) }), task('bad', 'p', 'failed', { created_at: at(5) }),
    task('down', 'p', 'queued', { after: ['bad'], created_at: at(6) }), task('fix', 'p', 'running', { created_at: at(7) }),
    task('rdy', 'p', 'gating', { pr: 7, created_at: at(8), gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
  ];
  return {
    version: 'test', last_seq: 1, projects: ['z', 'p'], tasks, runs: [], locks: [], hosts: [],
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: at(0) }],
    project_info: [{ name: 'z', max_parallel: 2, color: 'teal' }, { name: 'p', max_parallel: 2, color: 'blue' }],
    questions: [{ id: 'qq1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: true, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite' }, { label: 'postgres' }], task_revision: 3, asked_at: at(4) }],
    board: [{ project: 'z', done: { count: 0, newest: [] }, next: [], waiting: [], ready: [], holds: [], decisions: [] },
      { project: 'p', done: { count: 3, newest: [{ id: 'd1', title: 'Old one', state: 'done' }, { id: 'd2', title: 'Old two', state: 'done' }] },
        next: [], waiting: [], ready: [], holds: [], decisions: [] }],
  };
}

async function stubDaemon() {
  const posts = [];
  const live = { snap: snapshotOf };
  const sockets = new Set();
  const server = http.createServer((req, res) => {
    if (req.url === '/api/v1/snapshot') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(live.snap()));
    } else if (req.url.startsWith('/api/v1/events')) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
    } else if (req.method === 'POST') {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        posts.push({ url: req.url, body: body ? JSON.parse(body) : null });
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end('{"status":"ok"}');
      });
    } else {
      const file = path.join(WEB, req.url === '/' ? 'index.html' : req.url.split('?')[0]);
      if (!file.startsWith(WEB) || !fs.existsSync(file)) { res.writeHead(404); res.end(); return; }
      res.writeHead(200, { 'Content-Type': TYPES[path.extname(file)] || 'application/octet-stream' });
      res.end(fs.readFileSync(file));
    }
  });
  server.on('connection', (s) => { sockets.add(s); s.on('close', () => sockets.delete(s)); });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  return { base: `http://127.0.0.1:${server.address().port}`, posts, live, close: () => { for (const s of sockets) s.destroy(); server.close(); } };
}

async function open(browser, daemon, hash = '#pipeline', ready = '.mproj') {
  const context = await browser.newContext({ viewport: PHONE, hasTouch: true, isMobile: true, reducedMotion: 'reduce' });
  await context.addInitScript(([k, v]) => sessionStorage.setItem(k, v), ['fanin-owner-token', TOKEN]);
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  daemon.posts.length = 0;
  await page.goto(daemon.base + '/' + hash);
  await page.waitForSelector(ready);
  return { context, page, errors };
}

const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, w: r.width, h: r.height }; });
const summary = (page, project) => page.locator(`.mproj[data-project="${project}"] .msum`).innerText().then((s) => s.replace(/\s+/g, ' ').trim());

test('UI-16 the phone layout of the pipeline view', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('one card per project, the most urgent first and the only one open, with summary counts', async () => {
    const { context, page, errors } = await open(browser, daemon);
    try {
      assert.deepStrictEqual(await page.locator('.mproj').evaluateAll((ns) => ns.map((n) => n.dataset.project)), ['p', 'z']);
      assert.deepStrictEqual(await page.locator('.mproj-h').evaluateAll((ns) => ns.map((n) => n.getAttribute('aria-expanded'))), ['true', 'false']);
      assert.strictEqual(await summary(page, 'p'), '3 need you 1 stuck 1 moving 3 done');
      assert.strictEqual(await summary(page, 'z'), '2 moving 1 queued');
      assert.strictEqual(await page.locator('.canvas').count(), 0, 'no zoomable canvas on a phone');
      assert.strictEqual(await page.locator('.mproj[data-project="z"] .mrow').count(), 0, 'a collapsed card lists no row');
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'the page does not scroll sideways');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('an open card shows rows with the action only on rows that wait for the owner, done tasks fold', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const rows = await page.locator('.mproj[data-project="p"] .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id));
      assert.deepStrictEqual([...rows].sort(), ['ask', 'bad', 'down', 'fix', 'rdy']);
      assert.ok(rows.indexOf('down') < rows.indexOf('bad'), 'the task that waits sits above the task it waits for');
      assert.match(await page.locator('.mrow[data-id="ask"] .act').innerText(), /Answer/);
      assert.match(await page.locator('.mrow[data-id="rdy"] .act').innerText(), /Review & go/);
      assert.match(await page.locator('.mrow[data-id="bad"] .act').innerText(), /Resume/);
      assert.match(await page.locator('.mrow[data-id="down"] .ms').innerText(), /blocked/);
      assert.strictEqual(await page.locator('.mrow[data-id="fix"] .act').count(), 0);
      assert.match(await page.locator('.mrow[data-id="bad"] .ms').innerText(), /blocks 1/);
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mbanner').count(), 1, 'the CI hold has a banner');
      await page.locator('.mstub').tap();
      assert.deepStrictEqual(await page.locator('.mrow.b-done').evaluateAll((ns) => ns.map((n) => n.dataset.id)), ['d1', 'd2']);
    } finally { await context.close(); }
  });

  await t.test('tapping a card header opens and closes it', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mproj[data-project="z"] .mproj-h').tap();
      assert.strictEqual(await page.locator('.mproj[data-project="z"] .mrow').count(), 2);
      await page.locator('.mproj[data-project="p"] .mproj-h').tap();
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mrow').count(), 0);
      await page.locator('.mproj[data-project="p"] .mproj-h').tap();
      assert.ok(await page.locator('.mproj[data-project="p"] .mrow').count() > 0);
    } finally { await context.close(); }
  });

  await t.test('a row opens a bottom sheet with the primary action pinned, the backdrop closes it', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id="ask"]').tap();
      await page.waitForSelector('#drawer:not([hidden])');
      const sheet = await box(page, '#drawer');
      assert.strictEqual(await page.evaluate(() => getComputedStyle(document.getElementById('drawer')).position), 'fixed');
      assert.deepStrictEqual([sheet.left, sheet.right, Math.round(sheet.bottom)], [0, PHONE.width, PHONE.height], 'the sheet spans the width at the bottom');
      assert.ok(sheet.top > 0, 'the sheet leaves the page visible above it');
      assert.ok(await page.locator('#sheet-bg').isVisible(), 'a backdrop dims the page');
      assert.match(await page.locator('#drawer').innerText(), /Which store\?/);

      await page.locator('#sheet-bg').tap({ position: { x: 10, y: 10 } });
      await page.waitForSelector('#drawer', { state: 'hidden' });

      await page.locator('.mrow[data-id="rdy"]').tap();
      await page.waitForSelector('#drawer:not([hidden])');
      const go = await box(page, '#drawer .sheet-acts .go');
      const sheet2 = await box(page, '#drawer');
      assert.ok(go.bottom <= sheet2.bottom && go.bottom > sheet2.bottom - 40, 'the go button is pinned at the bottom of the sheet');
      assert.ok(go.w > PHONE.width - 48, 'the go button is full width');
      assert.ok(go.h >= TOUCH_MIN);
      await page.locator('#drawer .go').tap();
      assert.deepStrictEqual(daemon.posts, [], 'the first tap only arms go');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#drawer .go').tap()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/rdy/go', body: {} }]);
    } finally { await context.close(); }
  });

  await t.test('a question is answered from the sheet', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id="ask"]').tap();
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#drawer button', { hasText: 'postgres' }).tap()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask/answer', body: { answer: '2', question_id: 'qq1', revision: 3 } }]);
    } finally { await context.close(); }
  });

  await t.test('the tab bar is fixed at the bottom with Needs you first, the header nav is gone', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const bar = await box(page, '#tabbar');
      assert.strictEqual(await page.evaluate(() => getComputedStyle(document.getElementById('tabbar')).position), 'fixed');
      assert.strictEqual(Math.round(bar.bottom), PHONE.height);
      assert.deepStrictEqual(await page.locator('#tabbar > *').evaluateAll((ns) => ns.map((n) => n.textContent.replace(/\s+/g, ' ').trim())),
        ['Needs you 4', 'Inbox 1', 'Board', 'Pipeline', 'Hosts']);
      assert.strictEqual(await page.locator('#tabbar a[data-view="pipeline"]').getAttribute('aria-current'), 'page');
      assert.ok(!(await page.locator('body > header nav').isVisible()), 'the header nav is hidden');
      await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
      assert.ok((await box(page, '.mproj:last-child')).bottom <= bar.top, 'the last card is not hidden behind the tab bar');
      await page.locator('#tabbar a[data-view="board"]').tap();
      await page.waitForFunction(() => location.hash === '#board');
    } finally { await context.close(); }
  });

  await t.test('every touch target is at least 44 px high', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mrow[data-id="ask"]').tap();
      const small = await page.evaluate((min) => [...document.querySelectorAll('.mproj-h, .mrow, .mstub, #tabbar > *, #drawer button, .mbanner button')]
        .filter((n) => n.offsetParent !== null || getComputedStyle(n).position === 'fixed')
        .filter((n) => n.getBoundingClientRect().height < min)
        .map((n) => n.className + ' ' + n.getBoundingClientRect().height), TOUCH_MIN);
      assert.deepStrictEqual(small, []);
    } finally { await context.close(); }
  });

  await t.test('the Needs you tab opens the review mode, its buttons are big and walk the queue', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-tab').tap();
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
      await page.locator('#review .now button', { hasText: 'Go' }).first().tap();
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), page.locator('#review .now button', { hasText: 'Confirm go' }).tap()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/rdy/go', body: {} }]);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'the review does not scroll sideways');
      await page.locator('#review .rclose').tap();
      await page.waitForSelector('#review', { state: 'hidden' });
      assert.ok(await page.locator('.mproj').count() > 0, 'leaving shows the phone view again');
    } finally { await context.close(); }
  });

  await t.test('UI-17 the phone opens on the pipeline, the desktop on the inbox', async () => {
    const phone = await open(browser, daemon, '', '.mproj');
    try {
      assert.strictEqual(await phone.page.locator('nav a.active, #tabbar .active').first().getAttribute('data-view'), 'pipeline');
    } finally { await phone.context.close(); }
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    try {
      const page = await context.newPage();
      await page.goto(daemon.base + '/');
      await page.waitForSelector('main .card, main .muted');
      assert.strictEqual(await page.locator('.mproj').count(), 0);
      assert.strictEqual(await page.locator('.card .options').count(), 1, 'the inbox lists the question');
    } finally { await context.close(); }
  });

  await t.test('UI-17 nothing waits for you only when the Needs you count is zero', async () => {
    const calm = () => ({ ...snapshotOf(), questions: [], holds: [], tasks: [task('r1', 'z', 'running')] });
    const noQuestion = () => ({ ...snapshotOf(), questions: [], tasks: snapshotOf().tasks.filter((x) => x.id !== 'ask') });
    for (const [name, snap, quiet] of [['holds and failures but no question', noQuestion, false], ['nothing at all', calm, true]]) {
      daemon.live.snap = snap;
      const { context, page } = await open(browser, daemon, '#inbox', 'main');
      try {
        const badge = await page.locator('#needs-tab .badge').innerText();
        const text = await page.locator('main').innerText();
        assert.strictEqual(/Nothing waits for you/.test(text), quiet, `${name}: ${text}`);
        assert.strictEqual(badge === '0', quiet, `${name}: badge ${badge}`);
        if (!quiet) assert.match(text, new RegExp(badge + ' item'));
      } finally { await context.close(); daemon.live.snap = snapshotOf; }
    }
  });

  await t.test('UI-17 form fields stay at 16 px or more so iOS does not zoom on focus', async () => {
    const { context, page } = await open(browser, daemon, '#inbox', '.card input[name=text]');
    try {
      const sizes = await page.evaluate(() => [...document.querySelectorAll('input, textarea, select')].map((n) => parseFloat(getComputedStyle(n).fontSize)));
      assert.ok(sizes.length > 0);
      assert.deepStrictEqual(sizes.filter((n) => n < 16), []);
    } finally { await context.close(); }
  });

  await t.test('UI-17 an open card lists the tasks that move or need the owner, the queued ones fold', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('.mproj[data-project="z"] .mproj-h').tap();
      const ids = () => page.locator('.mproj[data-project="z"] .mrow').evaluateAll((ns) => ns.map((n) => n.dataset.id));
      assert.deepStrictEqual((await ids()).sort(), ['r1', 'r2']);
      const stub = page.locator('.mproj[data-project="z"] .mstub');
      assert.strictEqual((await stub.innerText()).trim(), '1 queued · show');
      await stub.tap();
      assert.deepStrictEqual((await ids()).sort(), ['r1', 'r2', 'z4']);
      assert.strictEqual((await page.locator('.mproj[data-project="z"] .mstub').innerText()).trim(), '1 queued · hide');
      assert.strictEqual(await page.locator('.mproj[data-project="p"] .mstub').count(), 1, 'p has only the done fold: nothing queued');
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
