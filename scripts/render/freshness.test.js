'use strict';
// SCENARIOS UI-R16: the first load, the action and load messages, the error body and the freshness of the data, on an
// injected clock (page.clock): no test waits on the wall clock.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const SNAPSHOT = (r) => r.url().endsWith('/api/v1/snapshot');
const EVENTS = (r) => r.url().includes('/api/v1/events');
const START = Date.UTC(2026, 10, 30, 11, 42);
const STALE_MS = 60 * 1000;
const CONFIRM_MS = 4000;
const view = { clock: START, locale: 'en-GB', timezoneId: 'UTC' };

// stepTo moves the injected clock by ms and waits for the snapshot request the step fires.
const stepTo = (page, ms) => Promise.all([page.waitForResponse(SNAPSHOT), page.clock.runFor(ms)]);

test('UI-R16 the first load fails', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  daemon.state.snapshotStatus = 503;

  await t.test('an empty state counts the backoff 1, 2, 5, 10, 10 s and never claims last data', async () => {
    const events = [];
    const opened = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '', ...view });
    const { page, errors, context } = opened;
    try {
      page.on('request', (r) => { if (EVENTS(r)) events.push(r.url()); });
      const empty = page.locator('#main', { hasText: 'fanind does not answer. Next try in 1 s.' });
      await empty.waitFor();
      assert.strictEqual(await page.locator('#main button', { hasText: 'Load now' }).count(), 1);
      for (const [wait, next] of [[1000, 2], [2000, 5], [5000, 10], [10000, 10]]) {
        await stepTo(page, wait);
        await page.locator('#main', { hasText: `Next try in ${next} s.` }).waitFor();
      }
      assert.doesNotMatch(await page.locator('body').innerText(), /last data/);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('the event stream is connected without a snapshot', async () => {
    const seen = [];
    const context = await browser.newContext(view);
    try {
      const page = await context.newPage();
      page.on('request', (r) => { if (EVENTS(r)) seen.push(r.url()); });
      await page.goto(daemon.base + '/#pipeline');
      await page.locator('#live.on').waitFor();
      assert.strictEqual(seen.length >= 1, true);
    } finally { await context.close(); }
  });

  await t.test('Load now reads at once and the view replaces the empty state', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '', ...view }, async ({ page }) => {
      await page.locator('#main button', { hasText: 'Load now' }).waitFor();
      daemon.state.snapshotStatus = 200;
      await Promise.all([page.waitForResponse(SNAPSHOT), page.locator('#main button', { hasText: 'Load now' }).click()]);
      await page.locator('#main', { hasText: 'Nothing is in the pipeline' }).waitFor();
      assert.strictEqual(await page.locator('#main button', { hasText: 'Load now' }).count(), 0);
    });
    daemon.state.snapshotStatus = 503;
  });

  await t.test('a daemon that comes back is found by the next timed try', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '', ...view }, async ({ page }) => {
      await page.locator('#main', { hasText: 'Next try in 1 s.' }).waitFor();
      daemon.state.snapshotStatus = 200;
      await stepTo(page, 1000);
      await page.locator('#main', { hasText: 'Nothing is in the pipeline' }).waitFor();
    });
    daemon.state.snapshotStatus = 503;
  });
});

test('UI-R16 action messages and load messages stay apart', async (t) => {
  const answers = [];
  const daemon = await H.startDaemon({
    snapshot: () => H.snapshotOf({ tasks: [H.task('t1', 'p', 'gating')] }),
    command: () => answers.shift() || null,
  });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const busy = { status: 503, body: H.apiError('busy', 'the daemon is busy; retry in a moment') };
  const go = (page) => page.evaluate(async () => (await import('./app.js')).post('/tasks/t1/go', {}));

  await t.test('an action error is an alert that stays through reads until closed', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
      answers.push(busy);
      await go(page);
      const note = page.locator('#notice');
      assert.strictEqual(await note.getAttribute('role'), 'alert');
      assert.match(await note.innerText(), /Not done: the daemon is busy/);
      await Promise.all([page.waitForResponse(SNAPSHOT), page.evaluate(async () => (await import('./app.js')).refresh())]);
      await page.clock.runFor(CONFIRM_MS * 10);
      assert.match(await note.innerText(), /daemon is busy/, 'a good read and time do not remove it');
      await note.locator('.dismiss').click();
      await note.waitFor({ state: 'hidden' });
    });
  });

  await t.test('the next successful action clears the error and confirms briefly', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
      answers.push(busy);
      await go(page);
      await page.locator('#notice:not([hidden])').waitFor();
      await go(page);
      await page.locator('#notice').waitFor({ state: 'hidden' });
      const done = page.locator('#done');
      assert.strictEqual(await done.getAttribute('role'), 'status');
      assert.strictEqual(await done.innerText(), 'Go asked: approve it');
      await page.clock.runFor(CONFIRM_MS);
      await done.waitFor({ state: 'hidden' });
    });
  });

  await t.test('a load error does not touch the action error and the stale view stays readable', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
      answers.push(busy);
      await go(page);
      daemon.state.snapshotStatus = 503;
      try {
        await Promise.all([page.waitForResponse(SNAPSHOT), page.evaluate(async () => (await import('./app.js')).refresh())]);
        await page.locator('#loadnote:not([hidden])').waitFor();
        assert.match(await page.locator('#loadnote').innerText(), /Cannot read the snapshot: 503/);
        assert.match(await page.locator('#notice').innerText(), /daemon is busy/);
        assert.doesNotMatch(await page.locator('#loadnote').innerText(), /daemon is busy/);
        assert.ok(await page.locator('#main > *').count() > 0, 'the last view stays');
      } finally { daemon.state.snapshotStatus = 200; }
    });
  });
});

test('UI-R16 the error body is read defensively', async (t) => {
  const answers = [];
  const daemon = await H.startDaemon({ command: () => answers.shift() || null });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  for (const [name, answer, want] of [
    ['an error object', { status: 409, body: H.apiError('conflict', 'task is running') }, /Not done: task is running/],
    ['an error string', { status: 400, body: { error: 'plain refusal' } }, /Not done: plain refusal/],
    ['a body that is not JSON', { status: 502, raw: '<html>bad gateway</html>' }, /Not done: 502 Bad Gateway/],
    ['JSON without an error', { status: 500, body: { oops: true } }, /Not done: 500 Internal Server Error/],
  ]) {
    await t.test(`${name} is shown as the message`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#pipeline' }, async ({ page, errors }) => {
        answers.push(answer);
        await page.evaluate(async () => (await import('./app.js')).post('/tasks/t1/go', {}));
        assert.match(await page.locator('#notice').innerText(), want);
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

test('UI-R16 the freshness of the data', async (t) => {
  const daemon = await H.startDaemon({
    snapshot: () => H.snapshotOf({ tasks: [H.task('ask', 'p', 'needs_owner')], questions: [H.question('q1', 'ask')] }),
  });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('the header says live and how old the data is', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      await page.clock.runFor(8000);
      await page.locator('#live', { hasText: 'live · updated 8 s ago' }).waitFor();
    });
  });

  for (const [name, fire] of [
    ['the tab becomes visible', () => document.dispatchEvent(new Event('visibilitychange'))],
    ['the browser comes online', () => window.dispatchEvent(new Event('online'))],
  ]) {
    await t.test(`${name}: the snapshot is read again and the stream reopens`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
        await page.locator('#live.on').waitFor();
        const [snapshot, events] = await Promise.all([page.waitForRequest(SNAPSHOT), page.waitForRequest(EVENTS), page.evaluate(fire)]);
        assert.ok(snapshot && events);
      });
    });
  }

  await t.test('after 60 s without data a band names the state time and the actions are disabled with that reason', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page }) => {
      await page.locator('#live.on').waitFor();
      await H.openNeeds(page);
      daemon.state.eventsStatus = 503;
      daemon.state.snapshotStatus = 503;
      try {
        daemon.dropStreams();
        await page.locator('#live:not(.on)').waitFor();
        await page.clock.runFor(STALE_MS - 5000);
        assert.strictEqual(await page.locator('#band').isHidden(), true, 'not stale before 60 s');
        await page.clock.runFor(10000);
        await page.locator('#band:not([hidden])').waitFor();
        assert.match(await page.locator('#band').innerText(), /State of 11:42, reconnecting/);
        const buttons = page.locator('#review button[data-act]');
        assert.ok(await buttons.count() > 0, 'the view has action buttons');
        for (const b of await buttons.all()) {
          assert.strictEqual(await b.isDisabled(), true);
          assert.match(await b.getAttribute('title'), /State of 11:42/);
        }
        assert.ok(await page.locator('#main > *').count() > 0, 'stale stays readable');
      } finally { daemon.state.eventsStatus = 200; daemon.state.snapshotStatus = 200; }
      await Promise.all([page.waitForResponse(SNAPSHOT), page.evaluate(async () => (await import('./app.js')).refresh())]);
      await page.locator('#band').waitFor({ state: 'hidden' });
      for (const b of await page.locator('#review button[data-act]').all()) assert.strictEqual(await b.isEnabled(), true);
    });
  });
});

test('RP-53 the header notice names the stage of the drain', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  for (const [name, drain, want] of [
    ['the verify hold', { draining: true, stage: 'verify_hold', verifying: ['r9'] }, 'Holding new verify runs; other work goes on.'],
    ['the full drain', { draining: true, stage: 'draining', verifying: [] }, 'Draining: no new runs. Gates and merges continue.'],
    ['no drain', { draining: false, verifying: [] }, ''],
  ]) {
    await t.test(name, async () => {
      daemon.state.snapshot = () => H.snapshotOf({ drain });
      await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ page, errors }) => {
        await page.locator('#live.on').waitFor();
        await page.clock.runFor(1000);
        const note = page.locator('#drainnote');
        assert.strictEqual(await note.textContent(), want);
        assert.strictEqual(await note.isHidden(), want === '');
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

test('UI-R16 a failed send keeps the input and offers Retry', async (t) => {
  const daemon = await H.startDaemon({
    snapshot: () => H.snapshotOf({
      tasks: [H.task('ask', 'p', 'needs_owner')],
      questions: [H.question('q1', 'ask', { allow_text: true })],
    }),
  });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('the text stays, Retry sends it again and the message goes', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...view }, async ({ context, page }) => {
      await H.openNeeds(page);
      const card = page.locator('#review .rcard');
      const input = card.locator('textarea[name="text"]');
      await input.fill('ship it, but measure first');
      await context.route('**/api/v1/tasks/ask/answer', (route) => route.abort('connectionrefused'));
      await card.locator('form.free button[type="submit"]').click();
      const retry = card.locator('.qerr button', { hasText: 'Retry' });
      await retry.waitFor();
      assert.strictEqual(await input.inputValue(), 'ship it, but measure first');
      await context.unroute('**/api/v1/tasks/ask/answer');
      await retry.click();
      await page.locator('#done', { hasText: 'Answer sent' }).waitFor();
      assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body.answer]), [['/api/v1/tasks/ask/answer', 'ship it, but measure first']]);
    });
  });

  await t.test('a refusal that no retry fixes offers Dismiss only', async () => {
    const refused = await H.startDaemon({
      snapshot: daemon.state.snapshot,
      command: () => ({ status: 409, body: H.apiError('conflict', 'task cannot take this command') }),
    });
    try {
      await H.withPage(browser, refused.base, { hash: '#pipeline', ...view }, async ({ page }) => {
        await H.openNeeds(page);
        const card = page.locator('#review .rcard');
        await card.locator('textarea[name="text"]').fill('x');
        await card.locator('form.free button[type="submit"]').click();
        await card.locator('.qerr').waitFor();
        assert.strictEqual(await card.locator('.qerr button', { hasText: 'Retry' }).count(), 0);
      });
    } finally { refused.close(); }
  });
});
