'use strict';
// SCENARIOS UI-15: the pipeline view's "Needs you" review mode, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const WEB = path.join(__dirname, '../../internal/api/web');
const TOKEN = 'review-test-token';
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
const T0 = Date.UTC(2026, 10, 30, 12);
const at = (n) => new Date(T0 + n * 1000).toISOString();

const task = (id, state, extra = {}) => ({
  id, project: 'p', title: 'Task ' + id, prompt: 'do ' + id, shape: 'pr', state, after: [], model: 'sonnet', revision: 3,
  created_at: at(0), ...extra,
});
const question = (id, taskID, n) => ({ id, task_id: taskID, project: 'p', kind: 'choice', allow_text: false, question: 'Question ' + id + '?',
  recommended: 1, options: [{ label: 'yes' }, { label: 'no' }], task_revision: 3, asked_at: at(n) });

// snapshotOf has seven items in queue order: q2 (older), q1, go:rdy, failed:bad, dead:dw, hold:h1, paused:z.
function snapshotOf() {
  const tasks = [
    task('ask1', 'needs_owner'), task('ask2', 'needs_owner'), task('bad', 'failed'), task('fix', 'running'),
    task('gone', 'canceled'), task('dw', 'queued', { after: ['gone'] }), task('down', 'queued', { after: ['bad'] }),
    task('rdy', 'gating', { pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
  ];
  return {
    version: 'test', last_seq: 1, projects: ['p', 'z'], tasks, runs: [], locks: [], hosts: [],
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }, { name: 'z', max_parallel: 1, paused: true, color: 'red' }],
    questions: [question('q1', 'ask1', 20), question('q2', 'ask2', 10)],
    board: [{ project: 'p', done: { count: 0, newest: [] }, next: [], waiting: [], ready: [], holds: [], decisions: [] }],
  };
}

// stubDaemon applies each owner POST to its snapshot the way fanind would, so a refresh shows the item resolved.
async function stubDaemon() {
  const posts = [];
  const world = { snap: snapshotOf() };
  const apply = (url, body) => {
    const s = world.snap;
    let m;
    if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/answer$/))) {
      s.questions = s.questions.filter((q) => q.id !== body.question_id);
      s.tasks.find((t) => t.id === m[1]).state = 'running';
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/go$/))) {
      s.tasks = s.tasks.filter((t) => t.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/resume$/))) {
      s.tasks.find((t) => t.id === m[1]).state = 'queued';
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/release$/))) {
      s.tasks.find((t) => t.id === m[1]).after = [];
    } else if ((m = url.match(/^\/api\/v1\/holds\/([^/]+)\/lift$/))) {
      s.holds = s.holds.filter((h) => h.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/projects\/([^/]+)\/resume$/))) {
      s.project_info.find((p) => p.name === m[1]).paused = false;
    }
  };
  const sockets = new Set();
  const server = http.createServer((req, res) => {
    if (req.url === '/api/v1/snapshot') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(world.snap));
    } else if (req.url.startsWith('/api/v1/events')) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
    } else if (req.method === 'POST') {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        const parsed = body ? JSON.parse(body) : null;
        posts.push({ url: req.url, body: parsed });
        apply(req.url, parsed || {});
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ status: 'ok' }));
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
  const close = () => { for (const s of sockets) s.destroy(); server.close(); };
  return { base: `http://127.0.0.1:${server.address().port}`, posts, world, close };
}

async function open(browser, daemon, viewport = { width: 1280, height: 700 }, extra = {}) {
  daemon.world.snap = snapshotOf();
  daemon.posts.length = 0;
  const context = await browser.newContext({ viewport, reducedMotion: 'reduce', ...extra });
  await context.addInitScript(([k, v]) => sessionStorage.setItem(k, v), ['fanin-owner-token', TOKEN]);
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(daemon.base + '/#pipeline');
  await page.waitForSelector('#pipe[data-ready], .mproj');
  await page.waitForFunction(() => document.querySelector('#needs-btn .badge').textContent === '7');
  return { context, page, errors };
}

const pos = (page) => page.locator('#review .pos').innerText();
const cardKey = (page) => page.locator('#review .rcard').getAttribute('data-key');
const segs = (page) => page.locator('#review .bar button').evaluateAll((bs) => bs.map((b) => b.className.replace('seg', '').trim()));
const refresh = (page) => page.evaluate(() => refresh());

test('UI-15 the Needs you review mode', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('the header count is the queue length and the queue has the fixed order', async () => {
    const { context, page, errors } = await open(browser, daemon);
    try {
      assert.strictEqual(await page.locator('#needs-btn').innerText().then((s) => s.replace(/\s+/g, ' ')), 'Needs you 7');
      await page.locator('#needs-btn').click();
      await page.waitForSelector('#review:not([hidden])');
      const keys = [];
      for (let i = 0; i < 7; i++) {
        keys.push(await cardKey(page));
        await page.keyboard.press('j');
      }
      assert.deepStrictEqual(keys, ['q:q2', 'q:q1', 'go:rdy', 'failed:bad', 'dead:dw', 'hold:h1', 'paused:z']);
      assert.match(await page.locator('#review .rend').innerText(), /0 handled/);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('an answered item resolves and the mode advances to the next pending one', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-btn').click();
      assert.strictEqual(await pos(page), '1 of 7');
      await page.locator('#review .now button', { hasText: 'no' }).click();
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 7');
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask2/answer', body: { answer: '2', question_id: 'q2', revision: 3 } }]);
      assert.deepStrictEqual((await segs(page)).slice(0, 3), ['done', 'cur', 'pending']);
      await page.keyboard.press('k');
      assert.match(await page.locator('#review .rcard.resolved').innerText(), /Resolved: answered/);
      assert.strictEqual(await page.locator('#needs-btn .badge').innerText(), '6');
    } finally { await context.close(); }
  });

  await t.test('later skips the item, the end offers the later items again', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-btn').click();
      await page.keyboard.press('l');
      assert.strictEqual(await cardKey(page), 'q:q1');
      assert.strictEqual((await segs(page))[0], 'later');
      // answer q1 (key 1), then everything after it is acted on or put off until the end
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .rcard').dataset.key === 'go:rdy');
      for (let i = 0; i < 4; i++) await page.keyboard.press('l');
      await page.waitForFunction(() => document.querySelector('#review .rcard').dataset.key === 'paused:z');
      await page.keyboard.press('l');
      const end = page.locator('#review .rend');
      await end.waitFor();
      assert.match(await end.innerText(), /Done for now/);
      assert.match(await end.innerText(), /1 handled/);
      assert.match(await end.innerText(), /6 left for later/);
      await end.locator('button', { hasText: /later/i }).click();
      assert.strictEqual(await cardKey(page), 'q:q2');
      assert.strictEqual((await segs(page))[0], 'cur');
    } finally { await context.close(); }
  });

  await t.test('an item resolved elsewhere shows as resolved and does not move the position', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-btn').click();
      await page.keyboard.press('j');
      assert.strictEqual(await cardKey(page), 'q:q1');
      daemon.world.snap.questions = daemon.world.snap.questions.filter((q) => q.id !== 'q1');
      await refresh(page);
      await page.waitForSelector('#review .rcard.resolved');
      assert.match(await page.locator('#review .rcard').innerText(), /Resolved elsewhere/);
      assert.strictEqual(await pos(page), '2 of 7');
      assert.strictEqual(await page.locator('#needs-btn .badge').innerText(), '6');
      assert.deepStrictEqual((await segs(page)).slice(0, 3), ['pending', 'done cur', 'pending']);
      // a new item arriving on a refresh is appended at the end
      daemon.world.snap.holds.push({ id: 'h2', project: 'p', kind: 'merge', reason: 'merge held', created_at: at(1) });
      await refresh(page);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 8');
      assert.strictEqual((await page.locator('#review .bar button').count()), 8);
      assert.strictEqual(await cardKey(page), 'q:q1');
    } finally { await context.close(); }
  });

  await t.test('leaving restores the exact view: scroll, hash and drawer selection', async () => {
    const { context, page } = await open(browser, daemon, { width: 1280, height: 300 });
    try {
      await page.evaluate(() => window.scrollTo(0, 40));
      await page.evaluate(() => document.querySelector('.node[data-id="down"]').click());
      await page.waitForSelector('#drawer:not([hidden])');
      const before = await page.evaluate(() => ({ y: window.scrollY, left: document.getElementById('pipe').scrollLeft, hash: location.hash, sel: document.querySelector('.node.sel').dataset.id }));
      await page.locator('#needs-btn').click();
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      await page.keyboard.press('Escape');
      await page.waitForSelector('#review', { state: 'hidden' });
      assert.deepStrictEqual(await page.evaluate(() => ({ y: window.scrollY, left: document.getElementById('pipe').scrollLeft, hash: location.hash, sel: document.querySelector('.node.sel').dataset.id })), before);
      assert.ok(before.y > 0, 'the page was scrolled');
    } finally { await context.close(); }
  });

  await t.test('keys: go needs a second press, the progress bar jumps, o shows in the pipeline, Esc restores the view', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-btn').click();
      await page.locator('#review .bar button').nth(2).click();
      assert.strictEqual(await cardKey(page), 'go:rdy');
      await page.keyboard.press('g');
      assert.deepStrictEqual(daemon.posts, [], 'the first g sends nothing');
      assert.match(await page.locator('#review .now button.go').innerText(), /Confirm/);
      await page.keyboard.press('g');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '4 of 7');
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/rdy/go']);
      // failed item: key 1 resumes it
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '5 of 7');
      assert.deepStrictEqual(daemon.posts.map((p) => p.url).slice(1), ['/api/v1/tasks/bad/resume']);
      await page.keyboard.press('Escape');
      await page.waitForSelector('#review', { state: 'hidden' });

      await page.locator('#needs-btn').click();
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      await page.keyboard.press('o');
      await page.waitForSelector('#review', { state: 'hidden' });
      await page.waitForSelector('#drawer:not([hidden])');
      assert.match(await page.locator('#drawer h2').innerText(), /Task/);
    } finally { await context.close(); }
  });

  await t.test('lift, resume project and release go through the owner API', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await page.locator('#needs-btn').click();
      await page.locator('#review .bar button').nth(4).click();
      assert.strictEqual(await cardKey(page), 'dead:dw');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '6 of 7');
      assert.match(await page.locator('#review .now').innerText(), /main is red/);
      await page.keyboard.press('1');
      assert.strictEqual(daemon.posts.length, 1, 'lift needs a second press');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '7 of 7');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '1 of 7');
      assert.deepStrictEqual(daemon.posts, [
        { url: '/api/v1/tasks/dw/release', body: { drop_after: 'gone' } },
        { url: '/api/v1/holds/h1/lift', body: {} },
        { url: '/api/v1/projects/z/resume', body: {} },
      ]);
      assert.deepStrictEqual((await segs(page)).slice(4), ['done', 'done', 'done']);
    } finally { await context.close(); }
  });

  await t.test('phone: swipe moves, the buttons Previous, Later and Next are there', async () => {
    const { context, page } = await open(browser, daemon, { width: 390, height: 800 }, { hasTouch: true, isMobile: true });
    try {
      await page.locator('#needs-tab').tap();
      assert.strictEqual(await pos(page), '1 of 7');
      const cdp = await context.newCDPSession(page);
      const flick = async (x0, x1) => {
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x0, y: 400 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x1, y: 405 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      };
      await flick(300, 100);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 7');
      await flick(100, 300);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '1 of 7');
      await page.locator('#review .rnext').tap();
      assert.strictEqual(await pos(page), '2 of 7');
      await page.locator('#review .rlater').tap();
      assert.strictEqual(await pos(page), '3 of 7');
      await page.locator('#review .rprev').tap();
      assert.strictEqual(await pos(page), '2 of 7');
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
      assert.ok(fits, 'no horizontal overflow at 390 px');
    } finally { await context.close(); }
  });

  await t.test('an empty queue says so and the button stays', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const s = daemon.world.snap;
      s.questions = []; s.holds = []; s.project_info.forEach((p) => { p.paused = false; });
      s.tasks = s.tasks.filter((x) => !['bad', 'rdy', 'dw'].includes(x.id));
      await refresh(page);
      await page.waitForFunction(() => document.querySelector('#needs-btn .badge').textContent === '0');
      await page.locator('#needs-btn').click();
      assert.match(await page.locator('#review .rend').innerText(), /Nothing needs you/);
      await page.keyboard.press('Enter');
      await page.waitForSelector('#review', { state: 'hidden' });
    } finally { await context.close(); }
  });
});
