'use strict';
// SCENARIOS UI-R14a: focus, dialogs and names, and the axe-core gate over every view of the render fixture.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

// The page's CSP forbids inline scripts; the axe pages bypass it to inject axe-core.
const AXE = require.resolve('axe-core/axe.min.js');
const FIXTURE_UI = `${H.fixtureBase()}/ui`;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };

// The axe gate: every view of the render fixture, desktop and phone, with zero violations.
const AXE_VIEWS = [
  { name: 'pipeline', hash: '#pipeline', ready: '#pipe[data-ready]' },
  { name: 'pipeline with the drawer', hash: '#pipeline', ready: '#pipe[data-ready]', open: (p) => p.locator('.node[data-id]').first().click(), done: 'dialog#drawer[open]' },
  { name: 'decisions', hash: '#decisions' },
  { name: 'hosts', hash: '#hosts' },
  { name: 'needs you', hash: '#needs', ready: '#review .rcard' },
  { name: 'task', hash: '#task/fanin-cutover-2', ready: '#taskpage[data-ready]' },
  { name: 'now (phone)', hash: '#now', ready: '.now', ...PHONE },
  { name: 'projects (phone)', hash: '#projects', ready: '.mproj', ...PHONE },
  { name: 'needs you (phone)', hash: '#needs', ready: '#review .rcard', ...PHONE },
  { name: 'task (phone)', hash: '#task/fanin-cutover-2', ready: '#taskpage[data-ready]', ...PHONE },
];

async function axe(page) {
  await page.addScriptTag({ path: AXE });
  return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
    .map((v) => v.id + ' (' + v.impact + '): ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
}

test('UI-R14a axe-core finds no violation in any view', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  for (const v of AXE_VIEWS) {
    await t.test(v.name, async () => {
      const { name, open, done, viewport = DESKTOP, ...opts } = v;
      await H.withPage(browser, FIXTURE_UI, { viewport, bypassCSP: true, ...opts }, async ({ page, errors }) => {
        if (open) { await open(page); await page.waitForSelector(done); }
        assert.deepStrictEqual(await axe(page), [], name);
        assert.deepStrictEqual(errors, []);
      });
    });
  }
});

// snapshotOf has two projects with a chain, singles in several columns and three items that need the owner.
function snapshotOf() {
  const task = (id, project, state, extra) => H.task(id, project, state, { title: 'Title of ' + id, ...extra });
  return H.snapshotOf({
    projects: ['a', 'b'],
    tasks: [
      task('a-run', 'a', 'running'), task('a-q1', 'a', 'queued'), task('a-ask', 'a', 'needs_owner'),
      task('a-dep', 'a', 'queued', { after: ['a-run'] }), task('a-bad', 'a', 'failed'),
      task('b-q', 'b', 'queued'), task('b-run', 'b', 'running'),
      task('b-rdy', 'b', 'gating', { pr: 9, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 9, head: 'abc', summary: 'CI green' } }),
    ],
    project_info: [{ name: 'a', max_parallel: 2, paused: false, color: 'blue' }, { name: 'b', max_parallel: 2, paused: false, color: 'teal' }],
    questions: [H.question('q1', 'a-ask', { project: 'a' })],
  });
}

const focused = (page) => page.evaluate(() => {
  const a = document.activeElement;
  return a ? a.tagName.toLowerCase() + (a.id ? '#' + a.id : '') + (a.dataset.id ? '[' + a.dataset.id + ']' : '') + ' ' + a.textContent.trim().slice(0, 40) : '';
});

test('UI-R14a focus, dialogs and names', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desktop = (fn) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, fn);
  const phone = (fn) => H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, fn);

  await t.test('the drawer is a dialog: focus to its title on open, Escape closes, focus back to the node', async () => {
    await desktop(async ({ page, errors }) => {
      await page.locator('.node[data-id="a-bad"]').focus();
      await page.keyboard.press('Enter');
      await page.waitForSelector('dialog#drawer[open]');
      assert.strictEqual(await focused(page), 'h2#drawer-title Title of a-bad');
      const labelled = await page.evaluate(() => {
        const d = document.getElementById('drawer');
        return document.getElementById(d.getAttribute('aria-labelledby')).textContent;
      });
      assert.strictEqual(labelled, 'Title of a-bad');
      await page.keyboard.press('Escape');
      await page.waitForSelector('#drawer', { state: 'hidden' });
      assert.match(await focused(page), /^a\[a-bad\]/);
      const box = await page.locator('.node[data-id="a-run"]').boundingBox();
      await page.mouse.move(box.x + 10, box.y + 10);
      await page.mouse.down();
      const s = await page.evaluate(() => { const n = document.activeElement; return { node: n.dataset.id, visible: n.matches(':focus-visible'), outline: getComputedStyle(n).outlineStyle }; });
      await page.mouse.up();
      assert.deepStrictEqual(s, { node: 'a-run', visible: false, outline: 'none' });
    });
  });
});

// SCENARIOS UI-R14a: the pipeline's tab order is the visual order and the focus ring is visible on every node.
test('UI-R14a pipeline focus order and focus ring', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const VIEW = { width: 1440, height: 900 };
  const open = (fn, ctx = {}) => H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: VIEW, ...ctx }, fn);

  await t.test('Tab never moves left within a lane and never back to an earlier lane', async () => {
    await open(async ({ page }) => {
      const seen = [];
      for (let i = 0; i < 60; i++) {
        await page.keyboard.press('Tab');
        const at = await page.evaluate(() => {
          const a = document.activeElement;
          if (!a || !a.classList.contains('node')) return null;
          return { id: a.dataset.id };
        });
        if (at && seen.some((x) => x.id === at.id)) break;
        if (at) seen.push(at);
      }
      assert.ok(seen.length >= 6, 'the tab walk reached the nodes: ' + JSON.stringify(seen));
      const lanes = await page.evaluate(() => [...document.querySelectorAll('.node[data-id]')].map((n) => [n.dataset.id, n.offsetLeft]));
      const laneOf = (id) => (id.startsWith('a-') ? 0 : 1);
      const xOf = new Map(lanes);
      for (let i = 1; i < seen.length; i++) {
        const [p, c] = [seen[i - 1].id, seen[i].id];
        if (!xOf.has(p) || !xOf.has(c) || p === c) continue;
        assert.ok(laneOf(c) >= laneOf(p), `${p} -> ${c}: back to an earlier lane`);
        if (laneOf(c) === laneOf(p)) assert.ok(xOf.get(c) >= xOf.get(p), `${p} -> ${c}: left within a lane`);
      }
    });
  });

  await t.test('a keyboard-focused owner node shows a 2px solid outline at 4px and keeps its red ring', async () => {
    await open(async ({ page }) => {
      const ring = await page.locator('.node.stuck').first().evaluate((n) => getComputedStyle(n).boxShadow);
      for (let i = 0; i < 60 && !(await page.evaluate(() => document.activeElement.matches('.node.stuck'))); i++) await page.keyboard.press('Tab');
      const s = await page.evaluate(() => { const c = getComputedStyle(document.activeElement); return { w: c.outlineWidth, st: c.outlineStyle, off: c.outlineOffset, sh: c.boxShadow }; });
      assert.deepStrictEqual([s.w, s.st, s.off], ['2px', 'solid', '4px']);
      assert.strictEqual(s.sh, ring);
      assert.notStrictEqual(ring, 'none');
    });
  });

  for (const scheme of ['light', 'dark']) {
    await t.test(`the outline has 3:1 contrast against the page in the ${scheme} scheme`, async () => {
      await open(async ({ page }) => {
        for (let i = 0; i < 60 && !(await page.evaluate(() => document.activeElement.matches('.node'))); i++) await page.keyboard.press('Tab');
        const ratio = await page.evaluate(() => {
          const rgb = (c) => c.match(/[\d.]+/g).map(Number);
          const lum = ([r, g, b]) => [r, g, b].map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }).reduce((a, v, i) => a + v * [0.2126, 0.7152, 0.0722][i], 0);
          const a = lum(rgb(getComputedStyle(document.activeElement).outlineColor));
          const b = lum(rgb(getComputedStyle(document.body).backgroundColor));
          return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
        });
        assert.ok(ratio >= 3, `${scheme}: outline contrast ${ratio.toFixed(2)}`);
      }, { colorScheme: scheme });
    });
  }

  await t.test('a mouse click shows no ring', async () => {
    await open(async ({ page }) => {
      await page.locator('.node[data-id="a-run"]').click();
      await page.locator('.node[data-id="a-run"]').focus();
      assert.strictEqual(await page.evaluate(() => document.querySelector('.node[data-id="a-run"]').matches(':focus-visible')), false);
    });
  });
});
