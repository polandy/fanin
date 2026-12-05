'use strict';
// SCENARIOS UI-R05: the failure paths of app.js in a real browser. The fixture server answers the owner commands'
// errors (its next-answer switch, armed for this page only); the browser intercepts only a network error.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const CDN = '#review .rcard';
const LOADER = '#review .rcard';
const ANSWER_PATH = '/api/v1/tasks/stella-cdn-1/answer';
const isCommand = (r) => r.request().method() === 'POST' && r.url().includes('/api/v1/tasks/');

// foreignCommand is an owner command of another client, as the test files that run at the same time send them.
const foreignCommand = () => fetch(`${H.fixtureBase()}${ANSWER_PATH}`, { method: 'POST', body: '{}' });
const answerCdn = (page) => Promise.all([page.waitForResponse(isCommand), page.locator(`${CDN} button`, { hasText: 'Cloudflare Images' }).click()]);
const refreshed = (page) => Promise.all([page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot')), page.evaluate(async () => (await import('./app.js')).refresh())]);

test('UI-R05 a refused command is shown where the owner looks', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('a stale answer is shown at its question and the inbox is read again', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page, errors, client }) => {
      await H.reviewTo(page, 'images are 40 %');
      await H.armNextAnswer('stale', client);
      const snapshot = page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot'));
      const [resp] = await answerCdn(page);
      await snapshot;
      assert.strictEqual(resp.status(), 409);
      assert.match(await page.locator(`${CDN} .qerr`).innerText(), /no longer open/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('a command of another client does not take the answer armed for this page', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page, client }) => {
      await H.reviewTo(page, 'images are 40 %');
      await H.armNextAnswer('stale', client);
      const foreign = await foreignCommand();
      assert.notStrictEqual(foreign.status, 409, 'the other client gets its own answer');
      const [resp] = await answerCdn(page);
      assert.strictEqual(resp.status(), 409);
      assert.match(await page.locator(`${CDN} .qerr`).innerText(), /no longer open/);
    });
  });

  for (const [answer, status, want] of [['409', 409, /cannot take this command/], ['503', 503, /daemon is busy/]]) {
    await t.test(`a ${answer} answer is shown at the question and the options stay usable`, async () => {
      await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page, client }) => {
        await H.reviewTo(page, 'images are 40 %');
        await H.armNextAnswer(answer, client);
        const [resp] = await answerCdn(page);
        assert.strictEqual(resp.status(), status);
        assert.match(await page.locator(`${CDN} .qerr`).innerText(), want);
        assert.ok(await page.locator(`${CDN} button`, { hasText: 'Cloudflare Images' }).isEnabled(), 'the option can be pressed again');
      });
    });
  }

  await t.test('an unreachable daemon is a notice that says to check fanind', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ context, page }) => {
      await H.reviewTo(page, 'images are 40 %');
      await context.route('**/api/v1/tasks/**', (route) => route.abort('connectionrefused'));
      await page.locator(`${CDN} button`, { hasText: 'Cloudflare Images' }).click();
      await page.locator(`${CDN} .qerr`).waitFor();
      assert.match(await page.locator(`${CDN} .qerr`).innerText(), /daemon is unreachable.*fanind runs/);
    });
  });
});

test('UI-R05 the first load fails', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  daemon.state.snapshotStatus = 503;

  await t.test('a refused snapshot is an empty state with a retry, not a notice', async () => {
    const context = await browser.newContext();
    try {
      const page = await context.newPage();
      const errors = [];
      page.on('pageerror', (e) => errors.push(e.message));
      await page.goto(daemon.base + '/#pipeline');
      await page.locator('#main', { hasText: 'fanind does not answer.' }).waitFor();
      assert.strictEqual(await page.locator('#notice').isHidden(), true, 'a load message is not an action message');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('the next good read clears the notice and shows the view', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '' }, async ({ page }) => {
      await page.locator('#main', { hasText: 'fanind does not answer.' }).waitFor();
      daemon.state.snapshotStatus = 200;
      await page.evaluate(async () => (await import('./app.js')).refresh());
      await page.locator('#main', { hasText: 'Nothing is in the pipeline' }).waitFor();
    });
  });

  await t.test('an unreachable daemon on the first load is the same empty state', async () => {
    const context = await browser.newContext();
    try {
      await context.route('**/api/v1/snapshot', (route) => route.abort('connectionrefused'));
      const page = await context.newPage();
      await page.goto(daemon.base + '/#pipeline');
      await page.locator('#main', { hasText: 'fanind does not answer.' }).waitFor();
    } finally { await context.close(); }
  });
});

test('UI-R05 what the owner sees survives a refresh', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('a command message stays through a good refresh until dismissed', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page, client }) => {
      await H.reviewTo(page, 'images are 40 %');
      await H.armNextAnswer('503', client);
      await page.evaluate(async () => (await import('./app.js')).post('/tasks/stella-cdn-1/go', {}));
      await page.locator('#notice:not([hidden])').waitFor();
      assert.match(await page.locator('#notice').innerText(), /Not done: .*daemon is busy/);
      await refreshed(page);
      assert.match(await page.locator('#notice').innerText(), /daemon is busy/, 'a good read does not wipe a command message');
      await page.locator('#notice .dismiss').click();
      await page.locator('#notice').waitFor({ state: 'hidden' });
    });
  });

  await t.test('a read error clears on the next good read', async () => {
    const daemon = await H.startDaemon();
    try {
      await H.withPage(browser, daemon.base, { hash: '#pipeline' }, async ({ page }) => {
        daemon.state.snapshotStatus = 503;
        await page.evaluate(async () => (await import('./app.js')).refresh());
        await page.locator('#loadnote:not([hidden])').waitFor();
        assert.match(await page.locator('#loadnote').innerText(), /Cannot read the snapshot.*shows the last state/);
        daemon.state.snapshotStatus = 200;
        await page.evaluate(async () => (await import('./app.js')).refresh());
        await page.locator('#loadnote').waitFor({ state: 'hidden' });
      });
    } finally { daemon.close(); }
  });

  await t.test('a typed free-text draft survives a refresh', async () => {
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page }) => {
      await H.reviewTo(page, 'cold start');
      const input = page.locator(`${LOADER} textarea[name="text"]`);
      await input.fill('ship it, but measure first');
      await input.focus();
      await refreshed(page);
      assert.strictEqual(await page.locator(`${LOADER} textarea[name="text"]`).inputValue(), 'ship it, but measure first');
      assert.ok(await page.locator(`${LOADER} textarea[name="text"]`).evaluate((n) => n === document.activeElement), 'the field keeps focus');
    });
  });
});

test('UI-R05 the event stream drops', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('the live mark says reconnecting and the view keeps its data', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline' }, async ({ page, errors }) => {
      await page.locator('#live.on').waitFor();
      assert.match(await page.locator('#live').innerText(), /^live/);
      daemon.state.eventsStatus = 503;
      daemon.dropStreams();
      await page.locator('#live:not(.on)').waitFor();
      assert.match(await page.locator('#live').innerText(), /^reconnecting/);
      assert.match(await page.locator('#main').innerText(), /Nothing is in the pipeline/);
      await page.evaluate(async () => (await import('./app.js')).refresh());
      assert.strictEqual(await page.locator('#notice').isHidden(), true, 'a read still works without the stream');
      assert.deepStrictEqual(errors, []);
    });
  });
});

test('UI-R11 an unexpected error shows in the message line', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page }) => {
    await page.evaluate(() => { setTimeout(() => { throw new Error('boom from a timer'); }, 0); });
    await page.locator('#notice:not([hidden])').waitFor();
    assert.match(await page.locator('#notice').innerText(), /Unexpected error: boom from a timer/);
  });
});
