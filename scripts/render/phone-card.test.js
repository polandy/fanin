'use strict';
// SCENARIOS UI-28: the phone project card and the tab bar are clean: geometry, not pixels.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1280, height: 900 };
const DOT_MAX_PX = 16;
const EPS = 0.5;

function snapshotOf() {
  const tasks = [
    H.task('run1', 'fanin', 'running', { title: 'ship the relay', created_at: at(1) }),
    H.task('fix1', 'fanin', 'running', { title: 'fix red CI on main: test', fix_lane: true, created_at: at(2) }),
    H.task('ask', 'fanin', 'queued', { title: 'pick a store', created_at: at(3) }),
  ];
  return H.snapshotOf({
    projects: ['fanin'], tasks,
    holds: [{ id: 'h1', project: 'fanin', kind: 'ci', reason: 'main is red', fix_task: 'fix1', created_at: at(0) }],
    project_info: [{ name: 'fanin', max_parallel: 1, slots_used: 2, slots_note: '2 slots in use, limit 1: a fix-lane task passes max_parallel', color: 'blue' }],
    questions: [H.question('q1', 'ask', { project: 'fanin' })],
    worker_decisions: [{ id: 'd1', task_id: 'run1', run_id: 'r-run1', project: 'fanin', question: 'Which?', options: [{ label: 'a', description: '' }],
      chosen: 1, why: 'because', state: 'open', decided_at: '2026-11-28T08:10:00Z' }],
    hosts: [{ name: 'local', reachable: true, capacity: 2, used: 0 }],
  });
}

const rect = (n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, w: r.width, h: r.height }; };
const overlap = (a, b) => a.left < b.right - EPS && b.left < a.right - EPS && a.top < b.bottom - EPS && b.top < a.bottom - EPS;

test('UI-28 the phone project card and the tab bar', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  for (const scheme of ['light', 'dark']) {
    await t.test(`${scheme}: running rows, no overlap, no overflow`, async () => {
      const { context, page, errors } = await H.openPage(browser, daemon.base, { hash: '#projects?open=fanin', ready: '.mrow', viewport: PHONE, hasTouch: true, isMobile: true, colorScheme: scheme });
      try {
        if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/phone-${scheme}.png`, fullPage: true });
        const rows = await page.locator('.mrow.b-' + 'running').count();
        assert.strictEqual(rows, 2, 'two running rows');
        for (const row of await page.locator('.mrow.b-running').all()) {
          const g = await row.evaluate((n, rectSrc) => {
            const rect = eval(rectSrc);
            const q = (s) => n.querySelector(s);
            return { row: rect(n), dot: rect(q('.rail i')), mt: rect(q('.mt')), ms: rect(q('.ms')), pill: rect(q('.pill')), go: rect(q('.mgo')) };
          }, rect.toString());
          assert.ok(g.dot.w <= DOT_MAX_PX && g.dot.h <= DOT_MAX_PX, `status mark keeps its size, got ${g.dot.w}x${g.dot.h}`);
          for (const [name, b] of Object.entries({ dot: g.dot, mt: g.mt, ms: g.ms, pill: g.pill, go: g.go })) {
            assert.ok(b.left >= g.row.left - EPS && b.right <= g.row.right + EPS, `${name} stays inside the row`);
          }
          assert.ok(!overlap(g.mt, g.ms), 'title and meta line do not overlap');
          assert.ok(!overlap(g.mt, g.pill), 'title and pill do not overlap');
          assert.ok(!overlap(g.dot, g.pill) && !overlap(g.dot, g.mt) && !overlap(g.dot, g.ms), 'status mark overlaps no text');
          assert.ok(!overlap(g.ms, g.go), 'meta line and button do not overlap');
        }
        const over = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        assert.ok(over <= 0, `no horizontal overflow, got ${over}px`);
        const acts = await page.locator('.mproj-acts').evaluate((n) => ({ h: n.getBoundingClientRect().height, b: n.querySelector('summary').getBoundingClientRect().height }));
        assert.ok(acts.h <= acts.b + 16, `the action row is as high as its button, got ${acts.h} for ${acts.b}`);
        assert.deepStrictEqual(errors, []);
      } finally { await context.close(); }
    });

    await t.test(`${scheme}: every tab has the same layout with and without a badge`, async () => {
      const { context, page } = await H.openPage(browser, daemon.base, { hash: '#projects?open=fanin', ready: '.mrow', viewport: PHONE, hasTouch: true, isMobile: true, colorScheme: scheme });
      try {
        await page.locator('#tab-hosts:not([hidden])').waitFor();
        await page.locator('#tab-decisions .badge').waitFor();
        await page.locator('#needs-tab .badge').waitFor();
        const tabs = await page.locator('.tab:not([hidden])').evaluateAll((ns, rectSrc) => {
          const rect = eval(rectSrc);
          return ns.map((n) => {
            const label = n.querySelector('.tab-label');
            const range = document.createRange();
            const first = [...label.childNodes].find((c) => c.nodeType === 3 && c.textContent.trim());
            range.selectNodeContents(first);
            const badge = n.querySelector('.badge');
            return { name: label.textContent.trim().split(' ')[0], icon: rect(n.querySelector('.tab-icon')), label: rect(label), text: rect(range), badge: badge ? rect(badge) : null, tab: rect(n) };
          });
        }, rect.toString());
        assert.ok(tabs.length >= 4 && tabs.some((x) => x.badge) && tabs.some((x) => !x.badge));
        for (const x of tabs) {
          assert.ok(Math.abs(x.icon.top - tabs[0].icon.top) <= EPS, `${x.name} icon top ${JSON.stringify(tabs.map((y) => [y.name, y.icon.top, y.label.h]))}`);
          assert.ok(Math.abs(x.text.top - tabs[0].text.top) <= EPS && Math.abs(x.text.bottom - tabs[0].text.bottom) <= EPS, `${x.name} label line`);
          if (x.badge) {
            assert.ok(!overlap(x.badge, x.text), `${x.name} badge does not cover the label`);
            assert.ok(x.badge.right <= x.tab.right + EPS, `${x.name} badge stays in its tab`);
          }
        }
      } finally { await context.close(); }
    });
  }

  await t.test('the slots label does not read as an overrun while a fix-lane task runs', async () => {
    for (const viewport of [PHONE, DESKTOP]) {
      const { context, page } = await H.openPage(browser, daemon.base, { hash: viewport === PHONE ? '#projects' : '#pipeline', ready: viewport === PHONE ? '.mproj' : '#pipe[data-ready]', viewport });
      try {
        if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/${viewport.width}.png`, fullPage: true });
        const txt = await page.locator('.slotlbl, .muted').filter({ hasText: 'slots' }).first().innerText();
        assert.strictEqual(txt, '1 of 1 slots · 1 fix', 'at ' + viewport.width);
      } finally { await context.close(); }
    }
  });
});
