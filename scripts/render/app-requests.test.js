'use strict';
// SCENARIOS UI-R05: what the page sends and wires up, checked in a real browser against the render fixture server
// instead of by searching app.js for strings.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const CDN = '#review .rcard';
const opts = { hash: '#pipeline' };

test('UI-R05 the request the inbox sends', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('an answer carries the question id and revision it shows, and no token of its own', async () => {
    await H.withPage(browser, FIXTURE_UI, opts, async ({ page }) => {
      await H.reviewTo(page, 'images are 40 %');
      const [req] = await Promise.all([
        page.waitForRequest((r) => r.method() === 'POST'),
        page.locator(`${CDN} button`, { hasText: 'Self-hosted imgproxy' }).click(),
      ]);
      assert.strictEqual(new URL(req.url()).pathname, '/api/v1/tasks/stella-cdn-1/answer');
      assert.deepStrictEqual(req.postDataJSON(), { answer: '2', question_id: 'q-cdn-1', revision: 3 });
      assert.strictEqual(req.headers().authorization, undefined, 'the page signs in with its cookie and never holds the token');
    });
  });
});

test('UI-R05 UI-R28 the streams listen to the event types the server names', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const all = await (await fetch(H.fixtureBase() + H.EVENT_TYPES_PATH)).json();
  // Records the types each EventSource gets a listener for.
  const record = () => {
    window.__listened = [];
    const add = EventSource.prototype.addEventListener;
    EventSource.prototype.addEventListener = function (type, ...rest) { window.__listened.push(type); return add.call(this, type, ...rest); };
  };
  const open = async (hash, until, fn) => {
    const context = await browser.newContext();
    try {
      await context.addInitScript(record);
      const page = await context.newPage();
      await page.goto(`${FIXTURE_UI}/${hash}`);
      await page.waitForSelector('#main > *');
      await page.waitForFunction((type) => window.__listened.includes(type), until);
      const stream = await page.evaluate(async () => (await import('./app.js')).snap.stream);
      await fn(new Set(await page.evaluate(() => window.__listened)), stream);
    } finally { await context.close(); }
  };

  await t.test('the board stream refreshes on the refresh types and the heartbeat, never on a quiet type', async () => {
    await open('#pipeline', 'heartbeat', async (listened, stream) => {
      assert.deepStrictEqual(stream.event_types, all, 'the server names every Go event type');
      assert.deepStrictEqual(stream.refresh_types.filter((type) => !listened.has(type)), [], 'refresh types the board would miss');
      assert.ok(listened.has(stream.heartbeat_event), 'the board listens to the heartbeat');
      const quiet = all.filter((type) => !stream.refresh_types.includes(type));
      assert.deepStrictEqual(quiet, ['progress', 'token_usage']);
      assert.deepStrictEqual(quiet.filter((type) => listened.has(type)), [], 'quiet types the board would refresh on');
    });
  });

  await t.test('the task stream listens to every event type', async () => {
    await open('#task/stella-cdn-1', 'progress', async (listened) => {
      assert.deepStrictEqual(all.filter((type) => !listened.has(type)), [], 'event types the task page would miss');
    });
  });
});

test('UI-R05 the page is one ES module and has the phone layout elements', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('the page loads app.js as its one module besides theme-init.js, every import resolves, with no page error', async () => {
    const failed = [];
    await H.withPage(browser, FIXTURE_UI, { hash: '#pipeline' }, async ({ page, errors }) => {
      page.on('response', (r) => { if (r.status() >= 400) failed.push(r.url()); });
      await page.reload();
      await page.waitForSelector('#main > *');
      const scripts = await page.evaluate(() => [...document.scripts].map((s) => [s.type, new URL(s.src).pathname.split('/').pop()]));
      assert.deepStrictEqual(scripts, [['', 'theme-init.js'], ['module', 'app.js']]);
      assert.deepStrictEqual(await page.evaluate(() => typeof snap + typeof render), 'undefinedundefined', 'no module leaks a global');
      assert.deepStrictEqual(failed, []);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('the tab bar, needs-you link and the pipeline link exist', async () => {
    await H.withPage(browser, FIXTURE_UI, opts, async ({ page }) => {
      for (const sel of ['#tabbar', '#needs-tab', '#needs-btn', 'a[href="#pipeline"]']) {
        assert.ok(await page.locator(sel).count() >= 1, `${sel} is missing from the page`);
      }
    });
  });
});
