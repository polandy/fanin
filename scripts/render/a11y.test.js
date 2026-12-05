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
      await page.locator('.node[data-id="a-run"]').click();
      await page.waitForSelector('dialog#drawer[open]');
      await page.locator('#drawer .dclose').click();
      await page.waitForSelector('#drawer', { state: 'hidden' });
      assert.match(await focused(page), /^a\[a-run\]/);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('the drawer moves focus to the new title when another node is picked while it is open', async () => {
    await desktop(async ({ page }) => {
      await page.locator('.node[data-id="a-run"]').click();
      await page.waitForSelector('dialog#drawer[open]');
      await page.locator('.node[data-id="b-run"]').click();
      await page.waitForFunction(() => document.activeElement.textContent === 'Title of b-run');
      await page.keyboard.press('Escape');
      await page.waitForSelector('#drawer', { state: 'hidden' });
      assert.match(await focused(page), /^a\[b-run\]/);
    });
  });

  await t.test('Needs you moves focus to the item heading and Escape gives it back to the opener', async () => {
    await desktop(async ({ page }) => {
      await page.locator('#needs-btn').focus();
      await page.keyboard.press('Enter');
      await page.waitForSelector('#review .rcard');
      await page.waitForFunction(() => document.activeElement.matches('#review h2'));
      await page.keyboard.press('Escape');
      await page.waitForSelector('#pipe[data-ready]');
      await page.waitForFunction(() => document.activeElement.id === 'needs-btn');
    });
  });

  await t.test('on the phone Review all opens the pass at its heading, and closing focuses Review all again', async () => {
    await phone(async ({ page }) => {
      await page.locator('a.now-review').tap();
      await page.waitForSelector('#review .rcard');
      await page.waitForFunction(() => document.activeElement.matches('#review h2'));
      await page.locator('#review .rclose').tap();
      await page.waitForSelector('.now');
      await page.waitForFunction(() => document.activeElement.matches('a.now-review'));
    });
  });

  await t.test('the tab counter reads "3 need you" for a screen reader', async () => {
    await phone(async ({ page }) => {
      assert.strictEqual(await page.locator('#needs-tab .count').innerText(), '3');
      await page.getByRole('link', { name: 'Now 3 need you' }).waitFor();
    });
  });

  await t.test('a node name starts with the visible title, then state and id', async () => {
    await desktop(async ({ page }) => {
      await page.getByRole('link', { name: /^Title of a-bad ?, failed, a-bad(\s|$)/ }).waitFor();
      await page.getByRole('link', { name: /^Title of b-rdy ?, ready for go, b-rdy(\s|$)/ }).waitFor();
      assert.strictEqual(await page.locator('.node[data-id="a-bad"]').getAttribute('aria-label'), null);
    });
  });

  await t.test('nodes follow their lane head in the DOM, in lane and column order', async () => {
    await desktop(async ({ page }) => {
      const order = await page.evaluate(() => {
        const lanes = [...document.querySelectorAll('.lane')];
        const laneOf = (n) => lanes.findIndex((l) => n.offsetTop >= l.offsetTop && n.offsetTop < l.offsetTop + l.offsetHeight);
        return [...document.querySelectorAll('.canvas > .lane, .canvas > .node')].map((n) => (n.classList.contains('lane')
          ? { lane: lanes.indexOf(n), head: true } : { lane: laneOf(n), x: n.offsetLeft, y: n.offsetTop }));
      });
      const sorted = [...order].sort((p, q) => p.lane - q.lane || (q.head ? 1 : 0) - (p.head ? 1 : 0) || p.x - q.x || p.y - q.y);
      assert.ok(order.filter((o) => !o.head).length >= 8, 'every task is a node');
      assert.deepStrictEqual(order, sorted);
    });
  });

  await t.test('the skip link is the first stop and moves focus to the main content without a route change', async () => {
    await desktop(async ({ page }) => {
      await page.keyboard.press('Tab');
      assert.strictEqual(await focused(page), 'a#skip Skip to content');
      await page.keyboard.press('Enter');
      assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'main');
      assert.strictEqual(await page.evaluate(() => location.hash), '#pipeline');
    });
  });

  await t.test('each view names itself and the counter in the title', async () => {
    await desktop(async ({ page }) => {
      assert.strictEqual(await page.title(), '(3) Pipeline · fanin');
      await page.evaluate(() => { location.hash = '#hosts'; });
      await page.waitForFunction(() => document.title === '(3) Hosts · fanin');
      await page.evaluate(() => { location.hash = '#task/a-run'; });
      await page.waitForFunction(() => document.title === '(3) Title of a-run · fanin');
    });
    await phone(async ({ page }) => {
      assert.strictEqual(await page.title(), '(3) Now · fanin');
    });
  });
});
