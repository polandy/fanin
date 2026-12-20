'use strict';
// SCENARIOS UI-R14c: wording, relative times, the unknown-route hint, the theme toggle and the install files.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const THEME_KEY = 'fanin.theme';

const snapshotOf = () => H.snapshotOf({
  projects: ['p'],
  tasks: [H.task('p-1', 'p', 'queued', { created_at: at(1) }), H.task('p-2', 'p', 'running', { created_at: at(2) })],
  merged_today: [{ id: 'm1', project: 'p', title: 'Shipped', merged_at: new Date(Date.now() - 3 * 3600 * 1000).toISOString() }],
});

async function setup(t) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, browser };
}

test('UI-R14c an unknown route shows a short hint, then the start view', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#nonsense', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page, errors }) => {
    assert.strictEqual(new URL(page.url()).hash, '#pipeline');
    assert.match(await page.locator('#notice').innerText(), /There is no page "nonsense"\. This is the start view\./);
    assert.deepStrictEqual(errors, []);
  });
  await H.withPage(browser, daemon.base, { hash: '#nonsense', ready: '.now', ...PHONE }, async ({ page }) => {
    assert.strictEqual(new URL(page.url()).hash, '#now');
    assert.match(await page.locator('#notice').innerText(), /There is no page "nonsense"/);
  });
  await H.withPage(browser, daemon.base, { hash: '#inbox', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
    assert.strictEqual(await page.locator('#notice').isHidden(), true, 'a retired view redirects without a hint');
  });
});

test('UI-R14c no daemon jargon and empty states name the next step', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
    assert.doesNotMatch(await page.locator('#main').innerText(), /next tick/);
  });
  daemon.state.snapshot = () => H.snapshotOf({ projects: [] });
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#main > *', viewport: DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('#main').innerText(), /Nothing is in the pipeline\. No project has an open task; add one with fanin task add\./);
  });
});

test('UI-R14c relative times carry the absolute time as tooltip', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
    const time = page.locator('#now-merged .now-row time');
    assert.strictEqual((await time.innerText()).trim(), '3 h ago');
    const iso = await time.getAttribute('datetime');
    assert.strictEqual(await time.getAttribute('title'), await page.evaluate((v) => new Date(v).toLocaleString(), iso));
  });
});

test('UI-R14c the theme toggle sets data-theme, remembers it and the page follows', async (t) => {
  const { daemon, browser } = await setup(t);
  const bg = (page) => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP, colorScheme: 'light' }, async ({ page }) => {
    const btn = page.locator('#theme');
    assert.strictEqual(await btn.isVisible(), true, 'the desktop header holds the toggle');
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), null, 'the system scheme is the default');
    const light = await bg(page);
    await btn.click(); // system -> dark
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), 'dark');
    assert.notStrictEqual(await bg(page), light);
    assert.strictEqual(await page.evaluate((k) => localStorage.getItem(k), THEME_KEY), 'dark');
    await page.reload();
    await page.waitForSelector('#pipe[data-ready]');
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), 'dark', 'the choice survives a reload');
    await page.locator('#theme').click(); // dark -> light
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), 'light');
    await page.locator('#theme').click(); // light -> system
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), null);
    assert.strictEqual(await page.evaluate((k) => localStorage.getItem(k), THEME_KEY), null);
  });
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP, colorScheme: 'dark' }, async ({ page }) => {
    await page.locator('#theme').click(); // system -> dark
    await page.locator('#theme').click();
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), 'light');
    assert.match(await bg(page), /rgb\(250, 250, 250\)/, 'an explicit light choice wins over a dark system');
  });
});

test('UI-R14c on the phone the toggle sits behind the ⋯ menu', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
    const more = page.locator('#more');
    assert.strictEqual(await more.isVisible(), true);
    assert.strictEqual(await page.locator('#theme').isVisible(), false);
    await more.click();
    assert.strictEqual(await more.getAttribute('aria-expanded'), 'true');
    await page.locator('#theme').click();
    assert.strictEqual(await page.locator('html').getAttribute('data-theme'), 'dark');
    await page.keyboard.press('Escape');
    assert.strictEqual(await more.getAttribute('aria-expanded'), 'false');
    const box = await more.boundingBox();
    assert.ok(box.height >= 44 && box.width >= 44, `⋯ is ${box.width}x${box.height}`);
  });
});

test('UI-R14c in the dark scheme an overlay is a lighter step than the page', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP, colorScheme: 'dark' }, async ({ page }) => {
    await page.locator('.node[data-id="p-2"]').click();
    await page.waitForSelector('dialog#drawer[open]');
    const lum = await page.evaluate(() => {
      const l = (c) => { const [r, g, b] = c.match(/\d+/g).map(Number); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
      return { page: l(getComputedStyle(document.body).backgroundColor), card: l(getComputedStyle(document.querySelector('.pipe')).backgroundColor),
        overlay: l(getComputedStyle(document.getElementById('drawer')).backgroundColor) };
    });
    assert.ok(lum.overlay > lum.card && lum.card > lum.page, JSON.stringify(lum));
  });
});

test('UI-R14c the install files: manifest, icons, safe areas, no service worker', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page, context }) => {
    const head = await page.evaluate(() => ({
      viewport: document.querySelector('meta[name=viewport]').content,
      manifest: document.querySelector('link[rel=manifest]').getAttribute('href'),
      touch: document.querySelector('link[rel=apple-touch-icon]').getAttribute('href'),
      themes: [...document.querySelectorAll('meta[name=theme-color]')].map((m) => [m.media, m.content]),
    }));
    const icons = await page.evaluate(() => [...document.querySelectorAll('link[rel=icon]')].map((l) => l.href));
    assert.strictEqual(icons.length, 2);
    for (const href of icons) assert.strictEqual((await context.request.get(href)).status(), 200, href);
    assert.match(head.viewport, /viewport-fit=cover/);
    assert.deepStrictEqual(head.themes.map(([m]) => m).sort(), ['(prefers-color-scheme: dark)', '(prefers-color-scheme: light)']);
    const mf = await (await context.request.get(new URL(head.manifest, page.url()).href)).json();
    assert.strictEqual(mf.display, 'standalone');
    assert.ok(mf.name && mf.short_name && mf.background_color && mf.theme_color && mf.start_url);
    assert.ok(mf.icons.some((i) => i.sizes === '192x192') && mf.icons.some((i) => i.sizes === '512x512'));
    for (const i of mf.icons) assert.strictEqual((await context.request.get(new URL(i.src, page.url()).href)).status(), 200, i.src);
    assert.strictEqual((await context.request.get(new URL(head.touch, page.url()).href)).status(), 200);
    assert.strictEqual(await page.evaluate(() => navigator.serviceWorker.getRegistrations().then((r) => r.length)), 0);
    const css = await (await context.request.get(daemon.base + '/style.css')).text();
    for (const side of ['top', 'right', 'bottom', 'left']) assert.match(css, new RegExp(`env\\(safe-area-inset-${side}`), side);
  });
});
