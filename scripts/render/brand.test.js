'use strict';
// SCENARIOS UI-R50: the brand logo in the header: its size, the wordmark from 700 px, its name and the reconnect pulse.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const VIEWPORTS = [
  { width: 1440, height: 900 }, { width: 1194, height: 834 }, { width: 700, height: 800 },
  { width: 699, height: 800 }, { width: 390, height: 844 }, { width: 360, height: 800 }, { width: 320, height: 800 },
];
const WORDMARK_FROM = 700;
const NARROW = 320;

// headerOf measures the header and the logo, then the header with the plain text "fanin" in the h1 as it was before the logo.
const headerOf = (page) => page.evaluate(() => {
  const header = document.querySelector('body > header');
  const h1 = header.querySelector('h1');
  const box = (n) => { const r = n.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height }; };
  const out = { header: box(header), mark: box(h1.querySelector('.bm')), word: box(h1.querySelector('.bw')) };
  const [cls, html] = [h1.className, h1.innerHTML];
  h1.className = '';
  h1.textContent = 'fanin';
  out.plain = box(header);
  h1.className = cls;
  h1.innerHTML = html;
  return out;
});

test('UI-R50 the logo fits the header without changing its height; the wordmark from 700 px; no sideways scroll', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const viewport of VIEWPORTS) {
    await t.test(`${viewport.width}x${viewport.height}`, async () => {
      const phone = viewport.width < WORDMARK_FROM;
      await H.withPage(browser, daemon.base, { viewport, hasTouch: phone, isMobile: phone }, async ({ page }) => {
        const m = await headerOf(page);
        // At 320 px the text "fanin" wrapped the header to a second row; the narrower mark keeps it on one.
        if (viewport.width > NARROW) assert.strictEqual(m.header.h, m.plain.h, 'the header keeps the height it had with the text "fanin"');
        else assert.ok(m.header.h <= m.plain.h, `the header is never taller than with the text "fanin": ${m.header.h} > ${m.plain.h}`);
        assert.deepStrictEqual([m.mark.w, m.mark.h], [28, 28], 'the mark box is 28 x 28 px');
        assert.ok(m.mark.y >= m.header.y && m.mark.y + m.mark.h <= m.header.y + m.header.h, 'the mark sits inside the header');
        if (phone) assert.deepStrictEqual([m.word.w, m.word.h], [0, 0], 'mark only below 700 px');
        else {
          assert.deepStrictEqual([Math.round(m.word.w * 10) / 10, m.word.h], [44.4, 15], 'the wordmark at the lockup size');
          assert.ok(Math.abs(m.word.x - (m.mark.x + 28.5)) < 0.01, 'the lockup spacing: the wordmark 0.5 px after the mark box');
          assert.ok(Math.abs(m.word.y - (m.mark.y + 6.6)) < 0.2, 'the lockup spacing: the wordmark 6.6 px below the mark top');
        }
        assert.strictEqual(await page.getByRole('heading', { level: 1, name: 'fanin', exact: true }).count(), 1, 'the h1 is read as "fanin"');
        assert.strictEqual(await page.locator('h1 a').count(), 0, 'the logo is no link');
        await O.assertNoSidewaysScroll(page, `the header at ${viewport.width}px`);
      });
    });
  }
});

// pulse lists the running animations on the header mark's parts.
const pulse = (page) => page.evaluate(() => [...document.querySelectorAll('header .brand .w, header .brand .d')].map((n) => n.getAnimations()
  .filter((a) => a.playState === 'running').map((a) => ({ cls: n.getAttribute('class'), name: a.animationName, delay: a.effect.getTiming().delay, ms: a.effect.getTiming().duration, it: a.effect.getTiming().iterations }))).flat());

test('UI-R50 the wedges pulse in turn while the stream is not live; the dot stays still; reduced motion dims them without a loop', async (t) => {
  const daemon = await H.startDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const reducedMotion of ['no-preference', 'reduce']) {
    await t.test(reducedMotion, async () => {
      await H.withPage(browser, daemon.base, { reducedMotion }, async ({ page }) => {
        const brand = page.locator('header .brand');
        await page.locator('#live.on').waitFor();
        assert.doesNotMatch(await brand.getAttribute('class'), /reconnect/, 'live: no pulse');
        assert.deepStrictEqual(await pulse(page), []);
        daemon.dropStreams();
        await page.waitForFunction(() => document.getElementById('live').textContent.startsWith('reconnecting'));
        assert.match(await brand.getAttribute('class'), /\breconnect\b/);
        const opacities = await page.locator('header .brand .w').evaluateAll((ns) => ns.map((n) => getComputedStyle(n).opacity));
        if (reducedMotion === 'reduce') {
          assert.deepStrictEqual(await pulse(page), [], 'no running animation on the header mark');
          assert.deepStrictEqual(opacities, ['0.45', '0.45', '0.45'], 'the wedges stand dimmed');
        } else {
          assert.deepStrictEqual(await pulse(page), [0, 150, 300].map((delay, i) => ({ cls: `w w${i + 1}`, name: 'brand-pulse', delay, ms: 1200, it: Infinity })), 'three wedges, 150 ms apart, no dot');
        }
        await page.waitForFunction(() => document.getElementById('live').textContent.startsWith('live'));
        assert.doesNotMatch(await brand.getAttribute('class'), /reconnect/, 'live again: the pulse stops');
        assert.deepStrictEqual(await pulse(page), []);
      });
    });
  }
});
