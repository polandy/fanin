'use strict';
// SCENARIOS UI-R13b: "Needs you" is a routed page like Pipeline and Hosts: the same header, the Hosts container width and
// card style, no overlay on the desktop; the empty state is the Hosts empty line.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const DESKTOP = { viewport: { width: 1440, height: 900 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const host = { name: 'nuc', reachable: true, capacity: 2, used: 1, projects: ['p'], workers: [] };

function busy() {
  return H.snapshotOf({
    tasks: [H.task('ask', 'p', 'needs_owner', { created_at: at(1) })],
    questions: [H.question('q1', 'ask', { question: 'Which?', asked_at: at(1) })],
    hosts: [host],
  });
}
const quiet = () => H.snapshotOf({ hosts: [host] });

// look reads the header, the container and the first card of the open view.
async function look(page, card) {
  return page.evaluate((sel) => {
    const rect = (e) => { const r = e.getBoundingClientRect(); return { x: Math.round(r.x), w: Math.round(r.width), h: Math.round(r.height) }; };
    const c = document.querySelector(sel);
    const cs = c && getComputedStyle(c);
    return {
      header: rect(document.querySelector('header')),
      nav: [...document.querySelectorAll('header nav a')].filter((n) => n.getClientRects().length).map((n) => n.textContent.trim().replace(/\s+\d+$/, '')),
      active: [...document.querySelectorAll('header nav a.active')].map((n) => n.dataset.view),
      main: (({ x, w }) => ({ x, w }))(rect(document.getElementById('main'))),
      card: c && { radius: cs.borderTopLeftRadius, border: cs.borderTopWidth + cs.borderTopColor, bg: cs.backgroundColor, pad: cs.paddingLeft },
      overlay: [...document.querySelectorAll('.review')].some((e) => e.getClientRects().length && getComputedStyle(e).position === 'fixed'),
    };
  }, card);
}

test('UI-R13b Needs you is a page like Pipeline and Hosts', async (t) => {
  const daemon = await H.startDaemon({ snapshot: busy });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('desktop 1440x900: same header, width and card style as Hosts, no overlay, the nav link carries the count', async () => {
    const n = await H.openPage(browser, daemon.base, { hash: '#needs', ready: '#review .rcard', ...DESKTOP });
    const h = await H.openPage(browser, daemon.base, { hash: '#hosts', ready: '#main .card', ...DESKTOP });
    const p = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', ...DESKTOP });
    try {
      const needs = await look(n.page, '#review .rcard');
      const hosts = await look(h.page, '#main .card');
      const pipe = await look(p.page, '#main');
      assert.deepStrictEqual(needs.nav, ['Pipeline', 'Decisions', 'Hosts', 'Needs you']);
      assert.deepStrictEqual(needs.active, ['needs']);
      assert.strictEqual(await n.page.locator('header #needs-btn .count').innerText(), '1');
      assert.strictEqual(await n.page.locator('header button.needs').count(), 0, 'the header button is gone');
      assert.strictEqual(await n.page.locator('#review .rhead, #review .rclose').count(), 0, 'no overlay title bar or close button');
      for (const v of [needs, hosts, pipe]) { assert.strictEqual(v.overlay, false); assert.deepStrictEqual(v.header, hosts.header); assert.deepStrictEqual(v.nav, needs.nav); }
      assert.deepStrictEqual(needs.main, hosts.main, 'one container width');
      assert.deepStrictEqual(needs.card, hosts.card, 'the Hosts card style');
      assert.strictEqual(await n.page.locator('#review .rcard.card').count(), 1);
      assert.strictEqual(await n.page.locator('#review .pos').innerText(), '1 of 1');
      const box = (sel) => n.page.locator(sel).evaluate((e) => { const r = e.getBoundingClientRect(); return [Math.round(r.x), Math.round(r.width)]; });
      assert.deepStrictEqual(await box('#review .bar'), await box('#review .rcard'), 'progress bar as wide as the card');
      assert.deepStrictEqual(await box('#review .rfoot'), await box('#review .rcard'), 'action bar as wide as the card');
      assert.strictEqual(await n.page.locator('#review .rfoot').evaluate((e) => getComputedStyle(e).position), 'static', 'actions follow the content');
      const type = await n.page.evaluate(() => ({
        h2: getComputedStyle(document.querySelector('#review .rcard h2')).fontSize,
        global: getComputedStyle(document.querySelector('#main .card h2') || document.querySelector('#review .rcard h2')).fontSize,
        pill: document.querySelector('#review .rcard .pill').getBoundingClientRect().width,
        card: document.querySelector('#review .rcard').getBoundingClientRect().width,
        small: [...document.querySelectorAll('#review *')].filter((e) => e.children.length === 0 && e.textContent.trim() && getComputedStyle(e).fontSize === '13px').length,
        nested: [...document.querySelectorAll('#review .rcard *')].filter((e) => parseFloat(getComputedStyle(e).borderTopWidth) > 0 && e.matches('section, div, article')).length,
      }));
      assert.strictEqual(type.h2, h.page ? await h.page.locator('#main .card h2').first().evaluate((e) => getComputedStyle(e).fontSize) : type.global);
      assert.ok(type.pill < type.card / 2, 'the kind label is a pill, not a bar');
      assert.strictEqual(type.small, 0, 'no 13px text');
      assert.strictEqual(type.nested, 0, 'no nested bordered boxes');
      assert.deepStrictEqual([n, h, p].map((x) => x.errors), [[], [], []]);
    } finally { for (const x of [n, h, p]) await x.context.close(); }
  });

  await t.test('desktop: the nav link opens the view, the other links leave it', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', ...DESKTOP });
    try {
      await page.locator('#needs-btn').click();
      await page.locator('#review .rcard').waitFor();
      assert.strictEqual(await page.evaluate(() => location.hash), '#needs');
      await page.locator('header nav a[data-view=hosts]').click();
      await page.locator('#main h2', { hasText: 'nuc' }).waitFor();
      assert.strictEqual(await page.locator('#review').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('phone 390x844: the Now tab, the same card style, the sticky action bar', async () => {
    const n = await H.openPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE });
    const h = await H.openPage(browser, daemon.base, { hash: '#hosts', ready: '#main .card', ...PHONE });
    try {
      assert.match(await n.page.locator('#needs-tab').innerText(), /^Now/);
      await n.page.locator('#now-needs .now-row button').first().click();
      await n.page.locator('#review .rcard.card').waitFor();
      assert.strictEqual(await n.page.locator('#needs-tab.active').count(), 1);
      const needs = await look(n.page, '#review .rcard');
      const hosts = await look(h.page, '#main .card');
      assert.deepStrictEqual(needs.card, hosts.card);
      assert.deepStrictEqual(needs.header, hosts.header);
      assert.deepStrictEqual(needs.main, hosts.main);
      assert.strictEqual(await n.page.locator('#review .rfoot').evaluate((e) => getComputedStyle(e).position), 'sticky');
    } finally { await n.context.close(); await h.context.close(); }
  });

  await t.test('empty state: the Hosts empty line on desktop and phone', async () => {
    const q = await H.startDaemon({ snapshot: quiet });
    try {
      for (const [opts, ready] of [[DESKTOP, '#review .rend'], [PHONE, '#review .rend']]) {
        const { context, page } = await H.openPage(browser, q.base, { hash: '#needs', ready, ...opts });
        try {
          const empty = await page.locator('#review .rend p').evaluate((e) => ({ text: e.textContent, cls: e.className, color: getComputedStyle(e).color }));
          assert.strictEqual(empty.text, 'Nothing needs you');
          assert.strictEqual(empty.cls, 'muted');
        } finally { await context.close(); }
      }
    } finally { q.close(); }
  });
});
