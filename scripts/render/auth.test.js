'use strict';
// SCENARIOS PA-5: behind a trusted proxy the UI sends commands without a token and never prompts; otherwise the token flow stays.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const WEB = path.join(__dirname, '../../internal/api/web');
const TOKEN = 'auth-test-token';
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css' };
const AT = new Date(Date.UTC(2026, 10, 30, 12)).toISOString();

function snapshotOf() {
  return {
    version: 'test', last_seq: 1, projects: ['p'], runs: [], locks: [], hosts: [], holds: [],
    tasks: [{ id: 'ask', project: 'p', title: 'Task ask', prompt: 'do ask', shape: 'pr', state: 'needs_owner', after: [],
      model: 'sonnet', revision: 3, created_at: AT }],
    project_info: [{ name: 'p', max_parallel: 1, paused: false, color: 'blue' }],
    questions: [{ id: 'q1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: false, question: 'Ship it?',
      recommended: 1, options: [{ label: 'yes' }, { label: 'no' }], task_revision: 3, asked_at: AT }],
    board: [{ project: 'p', done: { count: 0, newest: [] }, next: [], waiting: [], ready: [], holds: [], decisions: [] }],
  };
}

// stubDaemon answers whoami with world.user (empty: no proxy auth) and refuses a POST the way fanind's guard would.
async function stubDaemon() {
  const world = { user: '', whoami: 0, posts: [] };
  const sockets = new Set();
  const server = http.createServer((req, res) => {
    const json = (status, v) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)); };
    if (req.url === '/api/v1/snapshot') {
      json(200, snapshotOf());
    } else if (req.url === '/api/v1/whoami') {
      world.whoami++;
      json(200, world.user ? { proxy_user: world.user } : {});
    } else if (req.url.startsWith('/api/v1/events')) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write(': open\n\n');
    } else if (req.method === 'POST') {
      req.resume();
      req.on('end', () => {
        const auth = req.headers.authorization || '';
        world.posts.push({ url: req.url, auth });
        if (auth === 'Bearer ' + TOKEN || (!auth && world.user)) json(200, { status: 'ok' });
        else json(401, { error: { code: 'unauthorized', message: 'command endpoints need the owner token' } });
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
  return { base: `http://127.0.0.1:${server.address().port}`, world, close };
}

// open loads the inbox; every token prompt is recorded and answered with reply.
async function open(browser, daemon, user, reply) {
  Object.assign(daemon.world, { user, whoami: 0, posts: [] });
  const context = await browser.newContext({ viewport: { width: 1280, height: 700 } });
  const page = await context.newPage();
  const prompts = [];
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('dialog', async (d) => { prompts.push(d.message()); await (reply ? d.accept(reply) : d.dismiss()); });
  await page.goto(daemon.base + '/#inbox');
  await page.waitForSelector('#main button');
  return { context, page, prompts, errors };
}

// answerNo clicks the inbox's "no" option and waits for the command's answer.
const answerNo = (page) => Promise.all([
  page.waitForResponse((r) => r.request().method() === 'POST'),
  page.locator('#main button', { hasText: ') no' }).click(),
]);

test('PA-5 the UI behind a trusted proxy', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('behind the proxy a command goes without a token and without a prompt', async () => {
    const { context, page, prompts, errors } = await open(browser, daemon, 'alice', null);
    try {
      await answerNo(page);
      assert.deepStrictEqual(daemon.world.posts.map((p) => p.auth), ['']);
      assert.deepStrictEqual(prompts, []);
      assert.strictEqual(await page.locator('#notice').isHidden(), true);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('without proxy auth the token prompt and the bearer token stay', async () => {
    const { context, page, prompts, errors } = await open(browser, daemon, '', TOKEN);
    try {
      await answerNo(page);
      assert.deepStrictEqual(daemon.world.posts.map((p) => p.auth), ['Bearer ' + TOKEN]);
      assert.strictEqual(prompts.length, 1);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('a refused proxy command asks whoami again before the next command', async () => {
    const { context, page, prompts } = await open(browser, daemon, 'alice', TOKEN);
    try {
      await page.evaluate(() => post('/tasks/ask/go', {}));
      daemon.world.user = '';
      await page.evaluate(() => post('/tasks/ask/go', {}));
      assert.match(await page.locator('#notice').innerText(), /owner token/);
      await page.evaluate(() => post('/tasks/ask/go', {}));
      assert.deepStrictEqual(daemon.world.posts.map((p) => p.auth), ['', '', 'Bearer ' + TOKEN]);
      assert.strictEqual(daemon.world.whoami, 2);
      assert.strictEqual(prompts.length, 1);
    } finally { await context.close(); }
  });
});
