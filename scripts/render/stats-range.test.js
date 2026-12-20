'use strict';
// SCENARIOS UI-R46 to UI-R49: the Stats range control with Custom days, the Projects multiselect, the Cost section and
// no sideways scroll at 1440, 1194, 390 and 360 px in dark and light, closed and with each panel open.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const TZ = 'Europe/Zurich';
// NOW is 20 Dec 2026, 22:00 in Zurich; the ledger starts on 10 Nov.
const NOW = new Date('2026-12-20T21:00:00Z');
const DATA_FROM = '2026-11-10T00:00:00Z';
const PROJECTS = ['p', 'q', 'z', 'idle'];
const DESKTOP = { viewport: { width: 1440, height: 900 } };
const TABLET = { viewport: { width: 1194, height: 834 }, hasTouch: true, isMobile: true };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const SMALL = { viewport: { width: 360, height: 780 }, hasTouch: true, isMobile: true };
const SIZES = [DESKTOP, TABLET, PHONE, SMALL];

const kinds = (i, cw, cr, o) => [['input', i], ['cache_write', cw], ['cache_read', cr], ['output', o]]
  .map(([kind, api_usd]) => ({ kind, tokens: Math.round(api_usd * 1e5), api_usd }));
const COST = H.statsCost({
  range: '30d', tz: TZ, bucket: 'day', data_from: DATA_FROM, paid_usd: 150, api_usd: 600, factor: 4, tokens: 90000000,
  unpriced_tokens: 1200000, rows: 140, unpriced_rows: 3, merged: 12, paid_per_merge: 12.5, api_per_merge: 50,
  by_project: [{ key: 'p', api_usd: 400, paid_usd: 100, tokens: 60000000, unpriced_tokens: 0, kinds: kinds(40, 60, 100, 200), merged: 8 },
    { key: 'q', api_usd: 200, paid_usd: 50, tokens: 30000000, unpriced_tokens: 1200000, kinds: kinds(20, 30, 50, 100), merged: 4 }],
  by_model: [{ key: 'claude-opus-5-5', api_usd: 500, paid_usd: 125, tokens: 70000000, unpriced_tokens: 0, kinds: kinds(50, 75, 125, 250), merged: 0 },
    { key: 'claude-sonnet-5-5', api_usd: 100, paid_usd: 25, tokens: 20000000, unpriced_tokens: 1200000, kinds: kinds(10, 15, 25, 50), merged: 0 }],
  by_kind: kinds(60, 90, 150, 300),
  top: [{ task_id: 'p-41', project: 'p', url: '/ui/#task/p-41', api_usd: 80, paid_usd: 20, tokens: 9000000, runs: 3, outcome: 'merged' },
    { task_id: 'q-7', project: 'q', url: '/ui/#task/q-7', api_usd: 40, paid_usd: 10, tokens: 5000000, runs: 1, outcome: '' }],
  series: [0, 1, 2].map((d) => ({ start: new Date(Date.UTC(2026, 11, 18 + d) - 3600e3).toISOString(), api_usd: 20 + d * 10, paid_usd: 5,
    by_model: [{ model: 'claude-opus-5-5', api_usd: 15 + d * 10 }, { model: 'claude-sonnet-5-5', api_usd: 5 }] })),
  prices: [{ model: 'claude-opus-5-5', from: '2026-11-01', input: 4, cache_write: 5, cache_read: 0.2, output: 20, checked: '2026-12-05' }],
  subscription: [{ from: '2026-11-01', monthly_usd: 200 }],
  every_project: [{ project: 'p', tokens: 60000000 }, { project: 'q', tokens: 30000000 }],
  limits: [{ kind: 'claude', at: NOW.toISOString(), unknown: false, windows: [{ name: '5h', used_pct: 62, resets_at: '2026-12-20T22:40:00Z' }, { name: 'weekly', used_pct: 41, resets_at: '2026-12-25T08:00:00Z' }] },
    { kind: 'codex', at: NOW.toISOString(), unknown: true, windows: [] }],
});
const summary = (params) => H.statsSummary(params.range || 'custom', { merged: 12, tokens: { value: 90000000, usd_eq: 600, samples: 12 } }, params.project || '');
const stats = (cost = COST) => (route, params) => {
  if (route === 'cost') return cost;
  if (route === 'summary') return summary(params);
  return H.emptyStats(route, params);
};

async function setup(t, opts = {}) {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: PROJECTS }), stats: stats(), ...opts });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, browser };
}
const open = (browser, daemon, hash, ctx, fn, extra = {}) => H.withPage(browser, daemon.base,
  { hash, ready: '.stats-kpi', clock: NOW, timezoneId: TZ, ...ctx, ...extra }, fn);
const lastView = (daemon) => [...daemon.statsReads].reverse().find((r) => r.route === 'view');
const visible = (page, sel) => page.locator(sel + ':visible').allInnerTexts();

test('UI-R46 the chips: calendar presets read whole local days, rolling ones the range, and the URL keeps them', async (t) => {
  const { daemon, browser } = await setup(t);
  await open(browser, daemon, '#stats', DESKTOP, async ({ page, errors }) => {
    await page.locator('.stats-range button', { hasText: 'Last month' }).click();
    await page.waitForFunction(() => location.hash === '#stats?range=lastmonth');
    await page.locator('.stats-range button[aria-pressed=true]:visible', { hasText: 'Last month' }).waitFor();
    assert.deepStrictEqual(lastView(daemon).params, { from: '2026-11-01T00:00:00+01:00', to: '2026-12-01T00:00:00+01:00', tz: TZ });
    await page.locator('.stats-range button', { hasText: '90d' }).click();
    await page.waitForFunction(() => location.hash === '#stats?range=90d');
    assert.deepStrictEqual(lastView(daemon).params, { range: '90d', tz: TZ });
    await page.locator('.stats-notice').waitFor();
    assert.match(await page.locator('.stats-notice').innerText(), /No tokens were recorded before 10\.11\.2026|No tokens were recorded before 11\/10\/2026/);
    await page.locator('.stats-range button', { hasText: 'All' }).click();
    await page.waitForFunction(() => location.hash === '#stats?range=all');
    await page.waitForFunction(() => !document.querySelector('.stats-notice'));
    assert.deepStrictEqual(lastView(daemon).params, { from: '2026-11-10T00:00:00+01:00', tz: TZ }, 'All starts at data_from');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R46 Custom: two days in the calendar, the typed fields, Esc and the focus back on the opener', async (t) => {
  const { daemon, browser } = await setup(t);
  await open(browser, daemon, '#stats?range=30d', DESKTOP, async ({ page, errors }) => {
    await page.locator('#stats-custom').click();
    const pop = page.locator('#stats-range-pop');
    await pop.waitFor();
    assert.strictEqual(await page.locator('#stats-custom').getAttribute('aria-expanded'), 'true');
    assert.deepStrictEqual(await pop.locator('.stats-month-title').allInnerTexts(), ['November 2026', 'December 2026']);
    assert.strictEqual(await pop.locator('[data-day="2026-11-09"]').isDisabled(), true, 'before the first recorded day');
    assert.strictEqual(await pop.locator('[data-day="2026-12-21"]').isDisabled(), true, 'after today');
    assert.strictEqual(await page.locator('#stats-month-prev').isDisabled(), true, 'nothing to page back to');
    await pop.locator('[data-day="2026-11-20"]').click();
    await page.locator('[data-day="2026-12-02"]').click();
    assert.match(await page.locator('#stats-range-pop .stats-hint').innerText(), /13 days selected/);
    assert.strictEqual(await page.locator('#stats-apply').innerText(), 'Show 20 Nov – 2 Dec 2026');
    await page.locator('#stats-apply').click();
    await page.waitForFunction(() => location.hash === '#stats?from=2026-11-20&to=2026-12-02');
    assert.deepStrictEqual(lastView(daemon).params, { from: '2026-11-20T00:00:00+01:00', to: '2026-12-03T00:00:00+01:00', tz: TZ });
    assert.strictEqual(await page.locator('#stats-custom').innerText(), '20 Nov – 2 Dec 2026');
    await page.waitForFunction(() => document.activeElement && document.activeElement.id === 'stats-custom');

    await page.keyboard.press('Enter');
    await page.locator('#stats-range-pop').waitFor();
    await page.locator('#stats-from').fill('2026-12-01');
    await page.locator('#stats-to').fill('2026-12-05');
    await page.locator('#stats-to').dispatchEvent('change');
    assert.match(await page.locator('#stats-range-pop .stats-hint').innerText(), /5 days selected/);
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => !document.querySelector('#stats-range-pop'));
    await page.waitForFunction(() => document.activeElement && document.activeElement.id === 'stats-custom');
    assert.strictEqual(new URL(page.url()).hash, '#stats?from=2026-11-20&to=2026-12-02', 'Esc changes nothing');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R46 the phone: 24h, 7d, 30d and More in one row; More is a sheet with every preset and one month', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const ctx of [PHONE, SMALL]) {
    await open(browser, daemon, '#stats', ctx, async ({ page }) => {
      assert.deepStrictEqual(await visible(page, '.stats-range button'), ['24h', '7d', '30d', 'More']);
      const tops = await page.locator('.stats-range button:visible').evaluateAll((bs) => bs.map((b) => Math.round(b.getBoundingClientRect().top)));
      assert.strictEqual(new Set(tops).size, 1, 'one row');
      await page.locator('#stats-more').click();
      const sheet = page.locator('#stats-range-sheet');
      await sheet.waitFor();
      assert.strictEqual(await sheet.locator('.stats-month').count(), 1);
      assert.deepStrictEqual(await sheet.locator('.stats-chips button').allInnerTexts(), ['Today', '24h', '7d', '30d', 'This month', 'Last month', '90d', 'All']);
      const small = await sheet.locator('button:visible').evaluateAll((bs) => bs.filter((b) => b.getBoundingClientRect().height < 44).map((b) => b.textContent));
      assert.deepStrictEqual(small, [], 'every target in the sheet is at least 44 px high');
      await O.assertNoSidewaysScroll(page, `range sheet at ${ctx.viewport.width}`);
      await sheet.locator('.stats-chips button', { hasText: 'This month' }).click();
      await page.waitForFunction(() => location.hash === '#stats?range=month');
      assert.strictEqual(await page.locator('#stats-more').innerText(), 'This month');
    });
  }
});

test('UI-R47 the Projects checklist: ticks apply at once, the last one stays, All resets, keyboard and Esc', async (t) => {
  const { daemon, browser } = await setup(t);
  await open(browser, daemon, '#stats?range=7d', DESKTOP, async ({ page, errors }) => {
    assert.strictEqual(await page.locator('.stats-projects-label').innerText(), 'All projects');
    await page.locator('#stats-projects-btn').click();
    const pop = page.locator('.stats-pop-projects');
    await pop.waitFor();
    assert.deepStrictEqual((await pop.locator('.stats-check').allInnerTexts()).map((x) => x.replace(/\s+/g, ' ').trim()),
      ['All projects 90.0 M', 'p 60.0 M', 'q 30.0 M', 'z', 'idle'], 'every project with its tokens in range');
    await pop.locator('input[data-project=q]').check();
    await page.waitForFunction(() => location.hash === '#stats?range=7d&project=q');
    await page.locator('#stats-pick-z').focus();
    await page.keyboard.press('Space');
    await page.waitForFunction(() => location.hash === '#stats?range=7d&project=q&project=z');
    assert.deepStrictEqual(lastView(daemon).projects, ['q', 'z']);
    assert.strictEqual(await page.locator('.stats-projects-label').innerText(), '2 projects');
    assert.strictEqual(await page.locator('#stats-projects-btn .stats-count').innerText(), '2');
    assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'stats-pick-z', 'focus stays on the tick');
    await page.keyboard.press('Space');
    await page.waitForFunction(() => location.hash === '#stats?range=7d&project=q');
    await page.locator('#stats-pick-q').click();
    assert.strictEqual(await page.locator('#stats-pick-q').isChecked(), true, 'the last ticked project cannot be cleared');
    assert.strictEqual(new URL(page.url()).hash, '#stats?range=7d&project=q');
    await page.locator('#stats-pick-all').check();
    await page.waitForFunction(() => location.hash === '#stats?range=7d');
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => !document.querySelector('.stats-pop-projects'));
    await page.waitForFunction(() => document.activeElement && document.activeElement.id === 'stats-projects-btn');
    assert.deepStrictEqual(errors, []);
  });
  await open(browser, daemon, '#stats?project=p&project=nope&project=z', PHONE, async ({ page }) => {
    assert.deepStrictEqual(lastView(daemon).projects, ['p', 'z'], 'an unknown project in the URL is dropped');
    await page.locator('#stats-projects-btn').click();
    const sheet = page.locator('#stats-projects-sheet');
    await sheet.waitFor();
    const rows = await sheet.locator('.stats-check').evaluateAll((ls) => ls.map((l) => l.getBoundingClientRect().height));
    assert.ok(rows.every((h) => h >= 44), 'checklist rows are 44 px: ' + rows);
    assert.strictEqual(await sheet.locator('.stats-acts button').innerText(), 'Show 2 projects');
    await sheet.locator('.stats-acts button').click();
    await page.waitForFunction(() => !document.querySelector('#stats-projects-sheet'));
  });
});

test('UI-R48 the Cost section: real paid beside the hypothetical API equivalent, splits, top tasks, limits and prices', async (t) => {
  const { daemon, browser } = await setup(t);
  await open(browser, daemon, '#stats?range=30d', DESKTOP, async ({ page, errors }) => {
    const tile = (k) => page.locator('.stats-cost-tile[data-tile=' + k + ']').innerText().then((x) => x.replace(/\s+/g, ' ').trim());
    assert.strictEqual(await tile('paid'), 'Paid real spend $150 $200 / month, prorated');
    assert.strictEqual(await tile('api'), 'API equivalent hypothetical $600 at list prices, not charged');
    assert.strictEqual(await tile('value'), 'Value ×4.0 $450 not paid');
    assert.match(await page.locator('.stats-cost-line').first().innerText(), /12 merged PRs .* per merged PR \$12\.50 paid, \$50\.00 at API prices/);
    const row = (cls, key) => page.locator(cls + ' .stats-cost-row[data-key="' + key + '"]').innerText().then((x) => x.replace(/\s+/g, ' ').trim());
    assert.strictEqual(await row('.stats-cost-projects', 'p'), 'p $400 $100 $12.50');
    assert.strictEqual(await row('.stats-cost-models', 'claude-opus-5-5'), 'claude-opus-5-5 70.0 M $500 $125');
    assert.deepStrictEqual(await page.locator('.stats-cost-top tbody tr').evaluateAll((rs) => rs.map((r) => r.dataset.task)), ['p-41', 'q-7']);
    assert.match(await page.locator('.stats-cost-top tr[data-task=q-7]').innerText(), /not finished/);
    assert.match(await page.locator('.stats-cost-limits').innerText(), /5h[\s\S]*62%[\s\S]*weekly[\s\S]*41%/);
    assert.match(await page.locator('.stats-limit[data-kind=codex]').innerText(), /unknown; no meter/);
    assert.strictEqual(await page.locator('.stats-limit[data-kind=codex] [role=meter]').count(), 0);
    assert.match(await page.locator('.stats-cost-prices').innerText(), /claude-opus-5-5[\s\S]*2026-12-05[\s\S]*\$200 \/ month from 2026-11-01/);
    assert.match(await page.locator('.stats-cost-foot').innerText(), /3 ledger rows \(1\.2 M tokens\) had no price/);
    assert.strictEqual(await page.locator('.stats-bar').count(), 3);
    await page.locator('.stats-bar').nth(2).click();
    assert.match(await page.locator('.stats-readout').innerText(), /API \$40\.00 \(claude-opus-5-5 \$35\.00, claude-sonnet-5-5 \$5\.00\)\s+paid \$5\.00/);
    await page.keyboard.press('Enter');
    assert.match(await page.locator('.stats-readout').innerText(), /Pick a bar/, 'Enter on the focused bar clears it again');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R48 without a subscription paid is absent, never $0, and the value says so', async (t) => {
  const none = { ...COST, paid_usd: undefined, factor: undefined, paid_per_merge: undefined, subscription: [],
    by_project: COST.by_project.map((g) => ({ ...g, paid_usd: undefined })), series: [] };
  const { daemon, browser } = await setup(t, { stats: stats(none) });
  await open(browser, daemon, '#stats?range=30d', DESKTOP, async ({ page }) => {
    assert.match(await page.locator('.stats-cost-tile[data-tile=paid]').innerText(), /–\s*no subscription in this range/);
    assert.match(await page.locator('.stats-cost-tile[data-tile=value]').innerText(), /–\s*no fee in this range/);
    assert.match(await page.locator('.stats-cost-prices').innerText(), /No subscription configured/);
    assert.ok(!(await page.locator('.stats-costs').innerText()).includes('$0.00 / month'));
  });
});

test('UI-R49 no sideways scroll at 1440, 1194, 390 and 360 px, dark and light, closed and with each panel open', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const ctx of SIZES) {
    for (const colorScheme of ['dark', 'light']) {
      await open(browser, daemon, '#stats?range=30d&project=p&project=q', ctx, async ({ page }) => {
        const where = `${ctx.viewport.width} ${colorScheme}`;
        await page.locator('.stats-costs').waitFor();
        await O.assertNoSidewaysScroll(page, where + ' closed');
        const phone = ctx.viewport.width < 700;
        if (phone) {
          assert.strictEqual(await page.locator('.stats-cost-top thead').isVisible(), false, 'the table is a list on the phone');
          assert.strictEqual(await page.locator('.stats-cost-top td[data-l=Tokens]').first().evaluate((n) => getComputedStyle(n, '::before').content), '"Tokens"');
        }
        await page.locator(phone ? '#stats-more' : '#stats-custom').click();
        await page.locator(phone ? '#stats-range-sheet' : '#stats-range-pop').waitFor();
        await O.assertNoSidewaysScroll(page, where + ' range open');
        await page.keyboard.press('Escape');
        await page.locator('#stats-projects-btn').click();
        await page.locator(phone ? '#stats-projects-sheet' : '.stats-pop-projects').waitFor();
        await O.assertNoSidewaysScroll(page, where + ' projects open');
        await page.keyboard.press('Escape');
        if (ctx.hasTouch) {
          const small = await page.locator('.stats-tools button:visible').evaluateAll((bs) => bs.filter((b) => b.getBoundingClientRect().height < 44).map((b) => b.id || b.textContent));
          assert.deepStrictEqual(small, [], where + ': toolbar targets under 44 px');
        }
        for (const sel of ['.stats-cost-val', '.stats-cost-lab', '.stats-projects-label', '.stats-cost-row .num']) {
          const c = await H.contrastOf(page, sel);
          assert.ok(c >= 4.5, `${sel} contrast ${c.toFixed(2)} at ${where}`);
        }
      }, { colorScheme });
    }
  }
});
