'use strict';
// SCENARIOS PA-5: behind a trusted proxy the UI sends commands without a token and never prompts; otherwise the token flow stays.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const { snapshotOf, task, question, startDaemon } = require('./helpers.js');

const TOKEN = 'auth-test-token';

const world = { user: '' };
const stubDaemon = () => startDaemon({
  snapshot: () => snapshotOf({ tasks: [task('ask', 'p', 'needs_owner')], questions: [question('q1', 'ask')] }),
  whoami: () => world.user,
  command: ({ auth }) => (auth === 'Bearer ' + TOKEN || (!auth && world.user) ? null
    : { status: 401, body: { error: { code: 'unauthorized', message: 'command endpoints need the owner token' } } }),
});

// open loads the inbox; every token prompt is recorded and answered with reply.
async function open(browser, daemon, user, reply) {
  world.user = user;
  daemon.state.whoamiCalls = 0;
  daemon.posts.length = 0;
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
      assert.deepStrictEqual(daemon.posts.map((p) => p.auth), ['']);
      assert.deepStrictEqual(prompts, []);
      assert.strictEqual(await page.locator('#notice').isHidden(), true);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('without proxy auth the token prompt and the bearer token stay', async () => {
    const { context, page, prompts, errors } = await open(browser, daemon, '', TOKEN);
    try {
      await answerNo(page);
      assert.deepStrictEqual(daemon.posts.map((p) => p.auth), ['Bearer ' + TOKEN]);
      assert.strictEqual(prompts.length, 1);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('a refused proxy command asks whoami again before the next command', async () => {
    const { context, page, prompts } = await open(browser, daemon, 'alice', TOKEN);
    try {
      await page.evaluate(() => post('/tasks/ask/go', {}));
      world.user = '';
      await page.evaluate(() => post('/tasks/ask/go', {}));
      assert.match(await page.locator('#notice').innerText(), /owner token/);
      await page.evaluate(() => post('/tasks/ask/go', {}));
      assert.deepStrictEqual(daemon.posts.map((p) => p.auth), ['', '', 'Bearer ' + TOKEN]);
      assert.strictEqual(daemon.state.whoamiCalls, 2);
      assert.strictEqual(prompts.length, 1);
    } finally { await context.close(); }
  });
});
