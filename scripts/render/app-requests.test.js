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

test('UI-R05 the page listens to every event type', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const wanted = await (await fetch(H.fixtureBase() + H.EVENT_TYPES_PATH)).json();
  // Records the types each EventSource gets a listener for.
  const record = () => {
    window.__listened = [];
    const add = EventSource.prototype.addEventListener;
    EventSource.prototype.addEventListener = function (type, ...rest) { window.__listened.push(type); return add.call(this, type, ...rest); };
  };

  for (const [name, hash] of [['the board stream', '#pipeline'], ['the task stream', '#task/stella-cdn-1']]) {
    await t.test(name, async () => {
      const context = await browser.newContext();
      try {
        await context.addInitScript(record);
        const page = await context.newPage();
        await page.goto(`${FIXTURE_UI}/${hash}`);
        await page.waitForSelector('#main > *');
        await page.waitForFunction(() => window.__listened.length > 0);
        const listened = new Set(await page.evaluate(() => window.__listened));
        assert.deepStrictEqual(wanted.filter((type) => !listened.has(type)), [], 'event types the page would miss');
      } finally { await context.close(); }
    });
  }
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
