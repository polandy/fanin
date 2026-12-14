'use strict';
// SCENARIOS UI-R06: the page signs in through the daemon's OIDC routes and holds no token.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const { snapshotOf, task, question, startDaemon, openPage } = require('./helpers.js');

const OIDC_USER = { user: 'owner@example.com', oidc: true, session: true };

const stubDaemon = (whoami) => startDaemon({
  snapshot: () => snapshotOf({ tasks: [task('ask', 'p', 'needs_owner')], questions: [question('q1', 'ask')] }),
  whoami,
});

// answerNo opens the review pass and clicks its "no" option.
const answerNo = async (page) => {
  await page.locator('#needs-btn').click();
  await page.locator('#review .rcard').waitFor();
  await page.locator('#review button', { hasText: ') no' }).click();
};

test('UI-R06 the page signs in through OIDC', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('the header shows the user and sign-out; there is no prompt and no token in the tab', async () => {
    const daemon = await stubDaemon(OIDC_USER);
    const { context, page, errors } = await openPage(browser, daemon.base, { hash: '#pipeline' });
    try {
      const prompts = [];
      page.on('dialog', async (d) => { prompts.push(d.message()); await d.dismiss(); });
      await page.waitForFunction(() => document.getElementById('who').textContent !== '');
      assert.strictEqual(await page.locator('#who').innerText(), 'owner@example.com');
      assert.strictEqual(await page.locator('#signout').isVisible(), true);
      await Promise.all([page.waitForResponse((r) => r.request().method() === 'POST'), answerNo(page)]);
      assert.deepStrictEqual(daemon.posts.map((p) => p.auth), ['']);
      assert.deepStrictEqual(prompts, []);
      assert.deepStrictEqual(await page.evaluate(() => Object.keys(sessionStorage)), []);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); daemon.close(); }
  });

  await t.test('sign-out posts to the daemon and reloads', async () => {
    const daemon = await stubDaemon(OIDC_USER);
    const { context, page } = await openPage(browser, daemon.base, { hash: '#pipeline' });
    try {
      await page.locator('#signout:not([hidden])').waitFor();
      await Promise.all([page.waitForNavigation(), page.locator('#signout').click()]);
      assert.strictEqual(daemon.state.logouts, 1);
    } finally { await context.close(); daemon.close(); }
  });

  await t.test('an expired session leads to sign-in and back to the exact route', async () => {
    const daemon = await stubDaemon(OIDC_USER);
    daemon.state.signedIn = false;
    const { context, page } = await openPage(browser, daemon.base, { hash: '#pipeline' });
    try {
      assert.deepStrictEqual(daemon.logins, ['/#pipeline']);
      assert.ok(page.url().endsWith('/#pipeline'), page.url());
      assert.strictEqual(await page.locator('#notice').isHidden(), true);
    } finally { await context.close(); daemon.close(); }
  });

  await t.test('a 401 during an action signs in and repeats the action once', async () => {
    const daemon = await stubDaemon(OIDC_USER);
    const { context, page } = await openPage(browser, daemon.base, { hash: '#pipeline' });
    try {
      daemon.state.signedIn = false;
      const done = page.waitForResponse((r) => r.request().method() === 'POST' && r.status() === 200);
      await answerNo(page);
      await done;
      assert.deepStrictEqual(daemon.logins, ['/#needs']);
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/ask/answer', '/api/v1/tasks/ask/answer']);
      assert.deepStrictEqual(daemon.posts[1].body, daemon.posts[0].body);
    } finally { await context.close(); daemon.close(); }
  });

  await t.test('a sign-in that comes back refused does not loop', async () => {
    const daemon = await stubDaemon(OIDC_USER);
    daemon.state.signedIn = false;
    daemon.state.loginSignsIn = false;
    const { context, page } = await openPage(browser, daemon.base, { hash: '#pipeline', ready: '#notice:not([hidden])' });
    try {
      assert.match(await page.locator('#notice').innerText(), /still refuses/);
      assert.strictEqual(daemon.logins.length, 1);
    } finally { await context.close(); daemon.close(); }
  });

  await t.test('without a configured sign-in a 401 says so and stays put', async () => {
    const daemon = await stubDaemon({});
    daemon.state.signedIn = false;
    const { context, page } = await openPage(browser, daemon.base, { hash: '#pipeline', ready: '#notice:not([hidden])' });
    try {
      assert.match(await page.locator('#notice').innerText(), /no sign-in configured/);
      assert.deepStrictEqual(daemon.logins, []);
    } finally { await context.close(); daemon.close(); }
  });
});
