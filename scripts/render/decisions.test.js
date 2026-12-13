'use strict';
// SCENARIOS UI-R17: the Decisions view puts the open decisions first, as structured cards, against a stub daemon
// (2 open, one important; 2 confirmed, 1 overturned; projects fanin and Stella).
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const decision = (id, taskId, project, question, options, why, extra) => ({ id, task_id: taskId, run_id: 'r-' + taskId, project, question,
  options: options.map(([label, description]) => ({ label, description })), chosen: 1, why, state: 'open', ...extra });
const DECISIONS = [
  decision('d-relay-1', 'fanin-relay-7', 'fanin', 'Where does the relay keep its retry state between restarts?',
    [['SQLite table next to the events', ''], ['A JSON file per relay', 'Simpler, but no transactions.']],
    'The store already owns every other durable state, and a table gets the atomic writes for free.', { decided_at: '2026-11-28T08:10:00Z' }),
  decision('d-cdn-2', 'stella-cdn-1', 'Stella', 'Should the image pipeline drop the legacy srcset sizes that no template uses any more?',
    [['Drop them now', 'Changes the public image URLs of old posts.'], ['Keep them for one release', '']],
    'No template references them, but old posts link the URLs, so the owner should confirm the break.', { important: true, decided_at: '2026-11-28T10:40:00Z' }),
  decision('d-cutover-1', 'fanin-cutover-2', 'fanin', 'Which name does the cutover flag get in the config?', [['cutover.enabled', ''], ['orchestrator.legacy', '']],
    'Matches the other feature switches.', { state: 'confirmed', decided_at: '2026-11-27T15:00:00Z', resolved_at: '2026-11-27T18:00:00Z' }),
  decision('d-a11y-1', 'stella-a11y-4', 'Stella', 'Which contrast ratio does the a11y check enforce for body text?',
    [['4.5:1 (WCAG AA)', 'The common baseline.'], ['7:1 (WCAG AAA)', '']],
    'AA is what the audit asked for.', { state: 'confirmed', decided_at: '2026-11-26T09:00:00Z', resolved_at: '2026-11-26T20:00:00Z' }),
  decision('d-cutover-2', 'fanin-cutover-3', 'fanin', "Does the cutover keep the bash orchestrator's log format?", [['Keep the old format', ''], ['Switch to slog JSON', '']],
    'The existing dashboards parse it.', { state: 'overturned', text: 'Switch to slog JSON; the dashboards move with it.',
      decided_at: '2026-11-27T11:00:00Z', resolved_at: '2026-11-27T13:00:00Z' }),
];
const snapshotOf = () => H.snapshotOf({ projects: ['fanin', 'Stella'], worker_decisions: DECISIONS });
const DESKTOP = { viewport: { width: 1440, height: 900 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const READY = '#main .dcard';
const open = (viewport) => ({ hash: '#decisions', ready: READY, ...viewport });

test('UI-R17 the Decisions view shows open decisions first, as structured cards', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('1440x900: Open (2) first with the important one on top, Reviewed (3) is a closed details', async () => {
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const heads = await page.locator('#main .dsec > h3, #main .dsec > summary').allInnerTexts();
      assert.deepStrictEqual(heads.map((s) => s.trim()), ['Open (2)', 'Reviewed (3)']);
      assert.deepStrictEqual(await page.locator('#main .dsec.open .dcard').evaluateAll((cs) => cs.map((c) => c.dataset.id)), ['d-cdn-2', 'd-relay-1']);
      assert.match(await page.locator('#main .dtitle').innerText(), /^Decisions\s*2$/);
      const details = page.locator('#main details.dsec.reviewed');
      assert.strictEqual(await details.evaluate((d) => d.open), false);
      assert.deepStrictEqual(await details.locator('.dcard').evaluateAll((cs) => cs.map((c) => c.dataset.id)), ['d-cutover-1', 'd-cutover-2', 'd-a11y-1']);
      await details.locator('summary').click();
      const cards = await page.locator('#main .dcard').evaluateAll((cs) => cs.map((c) => ({
        mono: [c, ...c.querySelectorAll('*')].filter((e) => /mono/i.test(getComputedStyle(e).fontFamily)).map((e) => e.outerHTML.slice(0, 60)),
        text: c.innerText,
      })));
      assert.strictEqual(cards.length, 5);
      for (const c of cards) {
        assert.deepStrictEqual(c.mono, [], 'no monospace text in a card');
        assert.doesNotMatch(c.text, / -> /);
      }
    });
  });

  await t.test('1440x900: each card shows its state as a word in a pill and a relative time with the absolute one as title', async () => {
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const cards = await page.locator('#main .dcard').evaluateAll((cs) => cs.map((c) => ({
        id: c.dataset.id,
        pills: [...c.querySelectorAll('.dmeta .pill')].map((p) => p.textContent.trim()),
        time: (({ textContent, title }) => ({ text: textContent.trim(), title }))(c.querySelector('.dmeta time')),
        question: getComputedStyle(c.querySelector('.dq')).fontWeight,
        chose: c.querySelector('.dchose').textContent,
        size: getComputedStyle(c).fontSize,
        meta: getComputedStyle(c.querySelector('.dmeta')).fontSize,
        link: c.querySelector('.dmeta a').getAttribute('href'),
      })));
      const state = Object.fromEntries(cards.map((c) => [c.id, c.pills]));
      assert.deepStrictEqual(state, {
        'd-cdn-2': ['open', 'important'], 'd-relay-1': ['open'], 'd-cutover-1': ['confirmed'], 'd-cutover-2': ['overturned'], 'd-a11y-1': ['confirmed'],
      });
      for (const c of cards) {
        assert.match(c.time.text, /ago$|just now/, c.id);
        assert.ok(c.time.title, `${c.id}: the absolute time is the title`);
        assert.strictEqual(c.question, '600');
        assert.match(c.chose, /^Chose: /);
        assert.strictEqual(c.size, '15px');
        assert.strictEqual(c.meta, '13px');
        assert.match(c.link, /^#task\//);
      }
      const cdn = cards.find((c) => c.id === 'd-cdn-2');
      assert.match(cdn.chose, /Chose: Drop them now\s+Changes the public image URLs of old posts\./);
      assert.match(await page.locator('.dcard[data-id="d-cdn-2"] .dwhy').innerText(), /^Why: No template references them/);
    });
  });

  await t.test('390x844: every link and button in the open section is at least 44 px high, nothing scrolls sideways', async () => {
    await H.withPage(browser, daemon.base, open(PHONE), async ({ page }) => {
      const low = await page.locator('#main .dsec.open').evaluate((s) => [...s.querySelectorAll('a, button')]
        .map((e) => [e.textContent.trim(), Math.round(e.getBoundingClientRect().height)]).filter(([, h]) => h < 44));
      assert.deepStrictEqual(low, []);
      const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      assert.ok(wide <= 0, `the page scrolls ${wide} px sideways`);
    });
  });

  await t.test('Confirm and Overturn send the same requests as before', async () => {
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const card = page.locator('.dcard[data-id="d-cdn-2"]');
      const send = async (act) => {
        const [req] = await Promise.all([page.waitForRequest((r) => r.method() === 'POST'), act()]);
        return [new URL(req.url()).pathname, req.postDataJSON()];
      };
      assert.deepStrictEqual(await send(() => card.locator('button', { hasText: 'Confirm' }).click()), ['/api/v1/decisions/d-cdn-2/confirm', {}]);
      await card.locator('textarea[name=text]').fill('keep them one more release');
      assert.deepStrictEqual(await send(() => card.locator('button', { hasText: 'Overturn' }).click()),
        ['/api/v1/decisions/d-cdn-2/overturn', { text: 'keep them one more release' }]);
    });
  });
});

test('UI-R17 without worker decisions the view says so and has no Reviewed section', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ worker_decisions: [] }) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#main .dsec', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual((await page.locator('#main .dsec.open .muted').innerText()).trim(), 'No open decisions. A worker records one here when it decides a question itself.');
    assert.strictEqual(await page.locator('#main details').count(), 0);
  });
});

// SCENARIOS UI-R19: the open-decision count in the nav, the phone tab bar and the heading.
const ALL_REVIEWED = () => DECISIONS.map((d) => ({ ...d, state: 'confirmed', resolved_at: '2026-11-29T10:00:00Z' }));
const WITH_HOST = { name: 'h1', reachable: true, capacity: 2, used: 0, projects: ['fanin'], workers: [] };
const BADGE_MIN_CONTRAST = 4.5;
const TAB_MIN_HEIGHT = 44;
const TAB_MIN_WIDTH = 64;
const TAB_MIN_FONT = 12;

test('UI-R19 the desktop nav counts the open decisions', async (t) => {
  let snap = snapshotOf;
  const daemon = await H.startDaemon({ snapshot: () => snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('1440x900: the link shows the badge 2 and its aria-label says so', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...DESKTOP }, async ({ page }) => {
      const link = page.locator('body > header nav a[data-view="decisions"]');
      assert.strictEqual(await link.getAttribute('aria-label'), 'Decisions, 2 open');
      assert.strictEqual((await link.locator('.badge').innerText()).trim(), '2');
      assert.strictEqual(await link.locator('.badge').getAttribute('aria-hidden'), 'true');
    });
  });

  await t.test('1440x900: no badge when every decision is reviewed; a live snapshot updates it without a nav rebuild', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ...DESKTOP }, async ({ page }) => {
      const link = page.locator('body > header nav a[data-view="decisions"]');
      await link.focus();
      await link.evaluate((a) => { a.dataset.mark = 'same'; });
      snap = () => H.snapshotOf({ projects: ['fanin', 'Stella'], worker_decisions: ALL_REVIEWED() });
      await page.evaluate(() => window.dispatchEvent(new Event('online')));
      await page.waitForFunction(() => !document.querySelector('nav a[data-view="decisions"] .badge'));
      assert.strictEqual(await link.getAttribute('aria-label'), null);
      assert.strictEqual(await link.getAttribute('data-mark'), 'same', 'the link node is the same one');
      assert.ok(await link.evaluate((a) => a === document.activeElement), 'the nav keeps its focus');
      snap = snapshotOf;
      await page.evaluate(() => window.dispatchEvent(new Event('online')));
      await page.waitForFunction(() => document.querySelector('nav a[data-view="decisions"] .badge'));
      assert.strictEqual((await link.locator('.badge').innerText()).trim(), '2');
    });
  });

  await t.test('the badge text has at least 4.5:1 contrast in the light and the dark scheme', async () => {
    for (const colorScheme of ['light', 'dark']) {
      await H.withPage(browser, daemon.base, { hash: '#pipeline', colorScheme, ...DESKTOP }, async ({ page }) => {
        const ratio = await H.contrastOf(page, 'body > header nav a[data-view="decisions"] .badge');
        assert.ok(ratio >= BADGE_MIN_CONTRAST, `${colorScheme}: badge contrast ${ratio.toFixed(2)}`);
      });
    }
  });
});

for (const [name, viewport] of [['390x844', PHONE], ['820x1180', { viewport: { width: 820, height: 1180 }, hasTouch: true }]]) {
  test(`UI-R19 ${name}: the phone tab bar has a Decisions tab with the count`, async (t) => {
    const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['fanin', 'Stella'], worker_decisions: DECISIONS, hosts: [WITH_HOST] }) });
    const browser = await chromium.launch();
    t.after(async () => { await browser.close(); daemon.close(); });

    await t.test('the tab sits after Projects and Queue, shows 2 and opens the Open (2) section', async () => {
      await H.withPage(browser, daemon.base, { hash: '#projects', ...viewport }, async ({ page }) => {
        const tabs = await page.locator('#tabbar > *').evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => n.dataset.view));
        assert.deepStrictEqual(tabs, ['now', 'projects', 'queue', 'decisions', 'hosts']);
        const tab = page.locator('#tabbar a[data-view="decisions"]');
        assert.strictEqual((await tab.locator('.badge').innerText()).trim(), '2');
        assert.strictEqual(await tab.getAttribute('aria-label'), 'Decisions, 2 open');
        assert.strictEqual(await page.locator('#main .dcard').count(), 0, 'Projects holds no decision cards');
        await tab.tap();
        await page.waitForFunction(() => location.hash === '#decisions');
        await page.waitForSelector('#main .dsec.open');
        assert.strictEqual((await page.locator('#main .dsec.open h3').innerText()).trim(), 'Open (2)');
        assert.strictEqual(await tab.getAttribute('aria-current'), 'page');
      });
    });

    await t.test('every tab is at least 44 px high and 64 px wide, one line of at least 12 px, and nothing overflows', async () => {
      await H.withPage(browser, daemon.base, { hash: '#projects', ...viewport }, async ({ page }) => {
        const tabs = await page.locator('#tabbar > *').evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => {
          const r = n.getBoundingClientRect();
          const label = n.querySelector('.tab-label');
          const lh = parseFloat(getComputedStyle(label).lineHeight) || parseFloat(getComputedStyle(label).fontSize) * 1.2;
          return { view: n.dataset.view, h: r.height, w: r.width, font: parseFloat(getComputedStyle(label).fontSize), lines: Math.round(label.getBoundingClientRect().height / lh) };
        }));
        assert.strictEqual(tabs.length, 5);
        for (const x of tabs) assert.ok(x.h >= TAB_MIN_HEIGHT && x.w >= TAB_MIN_WIDTH && x.font >= TAB_MIN_FONT && x.lines === 1, JSON.stringify(x));
        assert.ok(await page.locator('#tabbar').evaluate((b) => b.scrollWidth <= b.clientWidth), 'the tab bar does not overflow');
      });
    });

    await t.test('the badge text has at least 4.5:1 contrast in both schemes', async () => {
      for (const colorScheme of ['light', 'dark']) {
        await H.withPage(browser, daemon.base, { hash: '#projects', colorScheme, ...viewport }, async ({ page }) => {
          const ratio = await H.contrastOf(page, '#tabbar a[data-view="decisions"] .badge');
          assert.ok(ratio >= BADGE_MIN_CONTRAST, `${colorScheme}: ${ratio.toFixed(2)}`);
        });
      }
    });
  });
}
