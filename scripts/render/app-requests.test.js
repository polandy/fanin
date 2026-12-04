'use strict';
// SCENARIOS UI-R05: what the page sends and wires up, checked in a real browser against the render fixture server
// instead of by searching app.js for strings.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const CDN = 'section.card:has-text("images are 40 %")';
const opts = { hash: '#inbox', token: H.FIXTURE_TOKEN };

test('UI-R05 the request the inbox sends', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('an answer carries the question id and revision it shows, with the owner token', async () => {
    await H.withPage(browser, FIXTURE_UI, opts, async ({ page }) => {
      await page.locator(CDN).waitFor();
      const [req] = await Promise.all([
        page.waitForRequest((r) => r.method() === 'POST'),
        page.locator(`${CDN} button`, { hasText: 'Self-hosted imgproxy' }).click(),
      ]);
      assert.strictEqual(new URL(req.url()).pathname, '/api/v1/tasks/stella-cdn-1/answer');
      assert.deepStrictEqual(req.postDataJSON(), { answer: '2', question_id: 'q-cdn-1', revision: 3 });
      assert.strictEqual(req.headers().authorization, 'Bearer ' + H.FIXTURE_TOKEN);
    });
  });
});

test('UI-R05 the page asks for proxy auth before it would prompt for the token', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('whoami is read before the first command, and the token prompt never shows', async () => {
    const order = [];
    await H.withPage(browser, FIXTURE_UI, { hash: '#inbox', token: '' }, async ({ page }) => {
      const prompts = [];
      page.on('dialog', async (d) => { prompts.push(d.message()); await d.dismiss(); });
      page.on('request', (r) => { if (r.url().endsWith('/whoami') || r.method() === 'POST') order.push(new URL(r.url()).pathname); });
      await page.locator(CDN).waitFor();
      await page.locator(`${CDN} button`, { hasText: 'Cloudflare Images' }).click();
      await page.locator('#notice:not([hidden]), .qerr').first().waitFor();
      assert.strictEqual(order[0], '/api/v1/whoami');
      assert.strictEqual(prompts.length, 1, 'the fixture has no proxy, so the token prompt follows the whoami read');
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

  for (const [name, hash] of [['the board stream', '#inbox'], ['the task stream', '#task/stella-cdn-1']]) {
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

test('UI-R05 the page loads its scripts in order and has the phone layout elements', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());

  await t.test('every script loads, pipeline.js first and app.js last, with no page error', async () => {
    const failed = [];
    await H.withPage(browser, FIXTURE_UI, { hash: '#inbox', token: H.FIXTURE_TOKEN }, async ({ page, errors }) => {
      page.on('response', (r) => { if (r.status() >= 400) failed.push(r.url()); });
      await page.reload();
      await page.waitForSelector('#main > *');
      const scripts = await page.evaluate(() => [...document.scripts].map((s) => new URL(s.src).pathname.split('/').pop()));
      assert.deepStrictEqual(scripts, ['pipeline.js', 'pipeline-view.js', 'pipeline-phone.js', 'pipeline-drawer.js', 'pipeline-review.js', 'app.js']);
      assert.deepStrictEqual(failed, []);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('the tab bar, needs-you button, review overlay and the pipeline link exist', async () => {
    await H.withPage(browser, FIXTURE_UI, opts, async ({ page }) => {
      for (const sel of ['#tabbar', '#needs-tab', '#sheet-bg', '#needs-btn', '#review', 'a[href="#pipeline"]']) {
        assert.ok(await page.locator(sel).count() >= 1, `${sel} is missing from the page`);
      }
    });
  });
});
