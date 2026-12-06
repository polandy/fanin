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
