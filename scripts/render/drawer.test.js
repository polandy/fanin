'use strict';
// SCENARIOS UI-14: the pipeline view's detail drawer, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const WEB = path.join(__dirname, '../../internal/api/web');
const TOKEN = 'drawer-test-token';
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
const T0 = Date.UTC(2026, 10, 30, 12);

const task = (id, state, extra = {}) => ({
  id, project: 'p', title: 'Task ' + id, prompt: 'do ' + id, shape: 'pr', state, after: [], model: 'sonnet', revision: 3,
  created_at: new Date(T0).toISOString(), ...extra,
});

// snapshotOf has 14 queued tasks, so the lower chains sit below the first screen.
function snapshotOf(two) {
  const tasks = [];
  for (let i = 0; i < 14; i++) tasks.push({ ...task('q' + i, 'queued'), created_at: new Date(T0 + i * 1000).toISOString() });
  const later = (n) => new Date(T0 + 100000 + n * 1000).toISOString();
  tasks.push({ ...task('ask', 'needs_owner'), created_at: later(1) });
  tasks.push({ ...task('bad', 'failed'), created_at: later(2) });
  tasks.push({ ...task('fix', 'running'), created_at: later(3) });
  tasks.push({ ...task('rdy', 'gating', { pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234def5678', reviewer: 'claude', summary: 'CI green, review passed' }, pr_url: 'https://forge.test/p/pulls/7' }), created_at: later(4) });
  const snap = {
    version: 'test', last_seq: 1, projects: ['p'], tasks, runs: [], holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: later(0) }],
    locks: [], hosts: [], project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    questions: [{ id: 'qq1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: true, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite', description: 'one file' }, { label: 'postgres', description: 'a server' }], task_revision: 3, asked_at: later(1) }],
    board: [{ project: 'p', done: { count: 0, newest: [] }, next: [], waiting: [], ready: [], holds: [], decisions: [] }],
  };
  if (two) snap.questions.unshift({ id: 'qq0', task_id: 'ask', project: 'p', kind: 'permission', allow_text: false, question: 'Allow AskUserQuestion?', recommended: 1,
    options: [{ label: 'Allow' }, { label: 'Deny' }], task_revision: 3, asked_at: new Date(T0 + 50000).toISOString() });
  return snap;
}

async function stubDaemon() {
  const posts = [];
  const state = { status: 200 };
  const sockets = new Set();
  const server = http.createServer((req, res) => {
    if (req.url === '/api/v1/snapshot') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(snapshotOf(state.two)));
    } else if (req.url.startsWith('/api/v1/events')) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
    } else if (req.method === 'POST') {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        posts.push({ url: req.url, auth: req.headers.authorization, body: body ? JSON.parse(body) : null });
        res.writeHead(state.status, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(state.status === 200 ? { status: 'ok' } : { error: { code: 'stale', message: 'stale: question qq0 is not its newest open one qq1; answer that one' } }));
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
  return { base: `http://127.0.0.1:${server.address().port}`, posts, state, close };
}

async function open(browser, base) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 600 }, reducedMotion: 'reduce' });
  await context.addInitScript(([k, v]) => sessionStorage.setItem(k, v), ['fanin-owner-token', TOKEN]);
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(base + '/#pipeline');
  await page.waitForSelector('#pipe[data-ready]');
  return { context, page, errors };
}

const pick = (page, id) => page.evaluate((i) => document.querySelector(`.node[data-id="${i}"]`).click(), id);
const graph = (page) => page.evaluate(() => {
  const c = document.querySelector('.canvas').getBoundingClientRect();
  return { w: c.width, transform: document.querySelector('.scaler').style.transform, top: Math.round(c.top + window.scrollY) };
});

test('UI-14 the detail drawer', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('opening scrolls the node into view without moving the graph, closing restores the scroll', async () => {
    const { context, page, errors } = await open(browser, daemon.base);
    try {
      await page.evaluate(() => window.scrollTo(0, 120));
      const before = await graph(page);
      const sy = await page.evaluate(() => window.scrollY);
      assert.strictEqual(sy, 120);

      await pick(page, 'rdy');
      await page.waitForSelector('#drawer:not([hidden])');
      const seen = await page.evaluate(() => {
        const n = document.querySelector('.node[data-id="rdy"]').getBoundingClientRect();
        const d = document.getElementById('drawer').getBoundingClientRect();
        return { top: n.top, bottom: n.bottom, right: n.right, innerHeight: window.innerHeight, drawerLeft: d.left, drawerPosition: getComputedStyle(document.getElementById('drawer')).position };
      });
      assert.strictEqual(seen.drawerPosition, 'fixed');
      assert.ok(seen.top >= 0 && seen.bottom <= seen.innerHeight, `node is in the viewport: ${JSON.stringify(seen)}`);
      assert.ok(seen.right <= seen.drawerLeft, 'node is not under the drawer');
      assert.notStrictEqual(await page.evaluate(() => window.scrollY), 120, 'opening scrolled the page');
      assert.deepStrictEqual(await graph(page), before, 'the graph did not move or rescale');

      await page.locator('#drawer .dclose').click();
      await page.waitForSelector('#drawer', { state: 'hidden' });
      assert.strictEqual(await page.evaluate(() => window.scrollY), 120, 'closing restores the exact scroll');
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
      assert.deepStrictEqual(facts, ['Gate', 'github', 'State', 'green', 'PR', '#7', 'Head', 'abc1234', 'Reviewer', 'claude']);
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
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask/answer', auth: 'Bearer ' + TOKEN,
        body: { answer: '2', question_id: 'qq1', revision: 3 } }]);
    } finally { await context.close(); }
  });

  await t.test('a refused answer leaves the options usable', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      daemon.state.status = 409;
      await pick(page, 'ask');
      const opt = page.locator('#drawer .now button', { hasText: 'postgres' });
      await opt.click();
      await page.locator('#drawer .now .qerr').waitFor();
      await page.waitForFunction(() => !document.querySelector('#drawer .now button.opt').disabled);
      assert.strictEqual(daemon.posts.length, 1);
      assert.ok(await opt.isEnabled(), 'the option can be clicked again');
    } finally { daemon.state.status = 200; await context.close(); }
  });

  await t.test('OA-31 a refused answer stays readable at the question until dismissed', async () => {
    daemon.state.two = true;
    const { context, page } = await open(browser, daemon.base);
    try {
      daemon.posts.length = 0;
      daemon.state.status = 409;
      await page.goto(daemon.base + '/#inbox');
      await page.locator('section.card', { hasText: 'Which store?' }).waitFor();
      const old = page.locator('section.card', { hasText: 'Allow AskUserQuestion?' });
      assert.strictEqual(await old.locator('button').count(), 0, 'the older question offers no answer');
      assert.match(await old.innerText(), /Superseded/);
      daemon.state.two = false;
      const card = page.locator('section.card', { hasText: 'Which store?' });
      const refreshed = page.waitForResponse((r) => r.url().endsWith('/snapshot'));
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), card.locator('button', { hasText: 'postgres' }).click()]);
      await refreshed;
      const err = card.locator('.qerr');
      await err.waitFor();
      assert.match(await err.innerText(), /not its newest open one/);
      assert.ok(await err.isVisible(), 'the refusal survives the refresh that follows');
      await err.locator('.dismiss').click();
      await err.waitFor({ state: 'detached' });
    } finally { daemon.state.status = 200; daemon.state.two = false; await context.close(); }
  });

  await t.test('OA-31 the drawer answers the newest open question of a task', async () => {
    daemon.state.two = true;
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'ask');
      await page.locator('#drawer .now').waitFor();
      assert.match(await page.locator('#drawer .now').innerText(), /Which store\?/);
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
      assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.auth]), [['/api/v1/tasks/rdy/go', 'Bearer ' + TOKEN]]);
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
      const cancel = page.locator('#drawer .now button.danger');
      await cancel.click();
      assert.match(await cancel.innerText(), /Confirm/);
      assert.deepStrictEqual(daemon.posts, [], 'the first click sends nothing');
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), cancel.click()]);
      await page.waitForFunction(() => document.getElementById('notice').hidden);
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/bad/cancel']);
    } finally { await context.close(); }
  });

  await t.test('Escape closes the drawer', async () => {
    const { context, page } = await open(browser, daemon.base);
    try {
      await pick(page, 'q0');
      await page.waitForSelector('#drawer:not([hidden])');
      await page.keyboard.press('Escape');
      await page.waitForSelector('#drawer', { state: 'hidden' });
    } finally { await context.close(); }
  });
});
