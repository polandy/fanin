'use strict';
// SCENARIOS UI-R21: the Stats view part 2 (utilisation, quality, cost, autonomy and health cards) and the drill-down from
// each number: a drawer on the desktop, a page with a back link on the phone.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { viewport: { width: 1280, height: 800 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const TABLET = { viewport: { width: 820, height: 1180 }, hasTouch: true, isMobile: true };

const summary = (range, project = '') => H.statsSummary(range, {
  merged: 8,
  cycle_time_p50: { value: 2400, target_max: 2700, status: 'ok', samples: 8 },
  cycle_time_p85: { value: 8400, target_max: 7200, status: 'missed', samples: 8 },
  lead_time_p50: { value: 5400, samples: 8 },
  first_review_ready_ratio: { value: 0.67, target_min: 0.6, status: 'ok', samples: 6 },
  zero_touch_ratio: { value: 0.25, target_min: 0.4, status: 'missed', samples: 8 },
  runs_per_merge: { value: 1.5, samples: 8 },
  tokens_per_merge: { value: 1545000, usd_eq: 3.86, target_max: 1500000, status: 'missed', samples: 8 },
  tokens: { value: 12360000, usd_eq: 30.88, samples: 9 },
  real_questions: { value: 3, samples: 3 },
  ci_red_ratio: { value: 0.2, target_max: 0.1, status: 'regressed', samples: 10 },
  slot_utilisation: { value: 0.61, target_min: 0.35, target_max: 0.8, status: 'ok', samples: 24 },
}, project);

const CYCLE_ROWS = [
  { task_id: 'slow-1', project: 'p', value: 9000, samples: 1 },
  { task_id: 'mid-2', project: 'z', value: 2400, samples: 1 },
  { task_id: 'fast-3', project: 'q', value: 600, samples: 1 },
];
const TOKEN_ROWS = [
  { task_id: 'slow-1', project: 'p', value: 9000000, usd_eq: 22.5, samples: 4 },
  { task_id: '', project: 'p', value: 2000000, usd_eq: 5, samples: 2 },
  { task_id: 'fast-3', project: 'q', value: 1360000, usd_eq: 3.38, samples: 3 },
];

const stats = (route, params) => {
  if (route === 'summary') return summary(params.range, params.project || '');
  if (route === 'health') {
    return H.statsHealth({ last_seq: 90, event_seq: 100, behind: 10,
      gaps: [{ kind: 'events_behind', count: 10 }, { kind: 'unpriced_tokens', count: 4 }],
      coverage: [{ metric: 'first_review_ready_ratio', samples: 6, coverage: 0.75 }, { metric: 'merged', samples: 8, coverage: 1 }] });
  }
  if (route === 'tasks') return H.statsTasks(params.metric, params.metric === 'tokens' ? TOKEN_ROWS : CYCLE_ROWS, params.range);
  const by = {
    'merged/project': { p: 5, z: 2, q: 1 },
    'slot_utilisation/host': { nuc: { value: 0.75, samples: 12 }, mini: { value: 0.47, samples: 12 } },
    'tokens/model': { opus: { value: 9000000, usd_eq: 25 }, sonnet: { value: 3360000, usd_eq: 5.88 } },
    'ci_red_ratio/project': { p: { value: 0.3, samples: 6 }, q: { value: 0.05, samples: 4 } },
    'first_review_ready_ratio/model': { opus: { value: 0.8, samples: 5 }, sonnet: { value: 0.5, samples: 4 } },
    'runs_per_merge/model': { opus: { value: 1.2, samples: 5 }, sonnet: { value: 2, samples: 3 } },
    'tokens_per_merge/model': { opus: { value: 2000000, samples: 5 }, sonnet: { value: 900000, samples: 3 } },
    'first_review_ready_ratio/size': { S: { value: 1, samples: 2 } },
    'runs_per_merge/size': { L: { value: 3, samples: 1 }, S: { value: 1, samples: 2 } },
    'tokens_per_merge/size': { L: { value: 4000000, samples: 1 }, S: { value: 500000, samples: 2 } },
  }[params.metric + '/' + params.by];
  return by ? H.statsBreakdown(by, params.range, params.metric, params.by) : H.emptyStats(route, params);
};

const snap = () => H.snapshotOf({ projects: ['p', 'q', 'z'] });

async function setup(t, opts = {}) {
  const daemon = await H.startDaemon({ snapshot: snap, stats, ...opts });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, browser };
}

const reads = (daemon, route) => daemon.statsReads.filter((r) => r.route === route).map((r) => r.params);
const text = async (loc) => (await loc.innerText()).replace(/\s+/g, ' ').trim();
const drillRows = (page) => page.evaluate(() => [...document.querySelectorAll('.stats-drill-row')].map((r) => ({
  key: r.dataset.task !== undefined ? r.dataset.task : r.dataset.host,
  link: (r.querySelector('a') || { getAttribute: () => null }).getAttribute('href'),
  text: r.innerText.replace(/\s+/g, ' ').trim(),
})));

test('UI-R21 the five cards: utilisation, quality, cost, autonomy and health from the summary, breakdowns and health', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats?range=7d', ready: '.stats-health .stats-gap', ...DESKTOP }, async ({ page, errors }) => {
    const titles = await page.locator('.stats-more > section h2').allInnerTexts();
    assert.deepStrictEqual(titles, ['Utilisation', 'Quality', 'Tokens', 'Routing', 'Autonomy', 'Arbiter', 'Health']);

    const util = page.locator('.stats-util');
    assert.match(await text(util.locator('.stats-stat[data-metric=slot_utilisation]')), /Slot utilisation 61% Target 35–80%/);
    assert.deepStrictEqual(await util.locator('.stats-row').evaluateAll((rs) => rs.map((r) => [r.dataset.key, r.querySelector('.stats-row-value').textContent])),
      [['nuc', '75%'], ['mini', '47%']], 'hosts by busy share');

    const quality = page.locator('.stats-quality');
    assert.match(await text(quality.locator('.stats-stat[data-metric=first_review_ready_ratio]')), /First review ready 67% Target ≥ 60%/);
    assert.match(await text(quality.locator('.stats-stat[data-metric=ci_red_ratio]')), /Red CI on PRs 20% Target ≤ 10%/);
    assert.strictEqual(await quality.locator('.stats-stat[data-metric=ci_red_ratio]').getAttribute('data-status'), 'regressed');
    assert.deepStrictEqual(await quality.locator('.stats-row').evaluateAll((rs) => rs.map((r) => [r.dataset.key, r.querySelector('.stats-row-value').textContent])),
      [['p', '30%'], ['q', '5%']], 'red CI by project, worst first');

    const cost = page.locator('.stats-cost');
    assert.match(await text(cost.locator('.stats-stat[data-metric=tokens]')), /Tokens 12M ≈ \$30\.88/);
    assert.match(await text(cost.locator('.stats-stat[data-metric=tokens_per_merge]')), /Tokens per merged PR 1\.5M ≈ \$3\.86 Target ≤ 1\.5M/);
    assert.deepStrictEqual(await cost.locator('.stats-row').evaluateAll((rs) => rs.map((r) => [r.dataset.key, r.querySelector('.stats-row-value').textContent.replace(/\s+/g, ' ')])),
      [['opus', '9M ≈ $25.00'], ['sonnet', '3.4M ≈ $5.88']], 'tokens by model, largest first');

    const routing = (name) => page.locator('.stats-routing table[data-by=' + name + '] tbody tr')
      .evaluateAll((rs) => rs.map((r) => [...r.children].map((c) => c.textContent)));
    assert.deepStrictEqual(await routing('model'), [['opus', '80%', '1.2', '2M'], ['sonnet', '50%', '2', '900k']], 'SF-62 by worker model');
    assert.deepStrictEqual(await routing('size'), [['S', '100%', '1', '500k'], ['L', '–', '3', '4M']], 'SF-62 by size class, small first');

    const autonomy = page.locator('.stats-autonomy');
    assert.deepStrictEqual(await autonomy.locator('.stats-stat').evaluateAll((s) => s.map((x) => x.dataset.metric)),
      ['zero_touch_ratio', 'real_questions', 'runs_per_merge']);
    assert.match(await text(autonomy.locator('.stats-stat[data-metric=real_questions]')), /Real owner questions 3/);
    assert.match(await text(autonomy.locator('.stats-stat[data-metric=runs_per_merge]')), /Runs per merged PR 1\.5/);

    const health = page.locator('.stats-health');
    assert.match(await text(health), /10 events are not in the stats yet/);
    assert.deepStrictEqual(await health.locator('.stats-gap').evaluateAll((g) => g.map((x) => x.dataset.kind)), ['events_behind', 'unpriced_tokens']);
    assert.match(await text(health.locator('.stats-gap[data-kind=unpriced_tokens]')), /4 token rows have no list price/);
    assert.match(await text(health.locator('.stats-coverage')), /First review ready 75%/);
    assert.strictEqual(await health.locator('.stats-coverage [data-metric=merged]').count(), 0, 'full coverage is not listed');

    assert.deepStrictEqual(reads(daemon, 'view'), [{ range: '7d' }], 'one view read answers every card (SF-44)');
    assert.deepStrictEqual(['summary', 'health', 'breakdown'].flatMap((r) => reads(daemon, r)), []);
    assert.match(await text(page.locator('.stats-arbiter-card')), /No arbiter ruling reached the owner in this range\./);
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R21 health without gaps says the stats are complete', async (t) => {
  const { daemon, browser } = await setup(t, { stats: (route, params) => (route === 'health' ? H.statsHealth() : stats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-health .stats-health-state', ...DESKTOP }, async ({ page }) => {
    assert.match(await text(page.locator('.stats-health')), /Up to date: every event is in the stats\./);
    assert.match(await text(page.locator('.stats-health')), /Nothing limits these numbers\./);
    assert.strictEqual(await page.locator('.stats-gap').count(), 0);
  });
});

test('UI-R21 desktop: a headline number opens the drawer with the tasks behind it; Escape closes it and focus goes back', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats?range=7d', ready: '.stats-kpi', ...DESKTOP }, async ({ page, errors }) => {
    const opener = page.locator('.stats-kpi[data-metric=cycle_time_p50] a.stats-drill-go');
    assert.strictEqual(await opener.getAttribute('href'), '#stats/cycle_time_p50?range=7d');
    await opener.click();
    await page.locator('.stats-drawer .stats-drill-row').first().waitFor();
    assert.strictEqual(new URL(page.url()).hash, '#stats/cycle_time_p50?range=7d');
    assert.strictEqual(await page.locator('#notice').isHidden(), true, 'no unknown-route hint');
    assert.deepStrictEqual(reads(daemon, 'tasks').at(-1), { metric: 'cycle_time_p50', range: '7d' });
    assert.strictEqual(await page.locator('.stats-drawer').getAttribute('role'), 'dialog');
    assert.match(await text(page.locator('#stats-drill-title')), /^Cycle time p50: 40 min$/);
    assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'stats-drill-title');
    assert.deepStrictEqual(await drillRows(page), [
      { key: 'slow-1', link: '#task/slow-1', text: 'slow-1 p 2 h 30 min 1' },
      { key: 'mid-2', link: '#task/mid-2', text: 'mid-2 z 40 min 1' },
      { key: 'fast-3', link: '#task/fast-3', text: 'fast-3 q 10 min 1' },
    ]);
    assert.match(await text(page.locator('.stats-drill-sum')), /3 tasks, 3 samples/);
    assert.ok(await page.locator('.stats-kpi').first().isVisible(), 'the view stays behind the drawer');
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => location.hash === '#stats?range=7d');
    await page.locator('.stats-drawer').waitFor({ state: 'detached' });
    await page.waitForFunction(() => document.activeElement && document.activeElement.matches('.stats-kpi[data-metric=cycle_time_p50] a.stats-drill-go'));
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R21 every number of the cards drills down; tokens show USD and ledger rows without a task', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-cost .stats-stat', ...DESKTOP }, async ({ page }) => {
    const hrefs = await page.locator('#main a.stats-drill-go').evaluateAll((as) => [...new Set(as.map((a) => a.getAttribute('href')))].sort());
    assert.deepStrictEqual(hrefs, ['ci_red_ratio', 'cycle_time_p50', 'cycle_time_p85', 'first_review_ready_ratio', 'lead_time_p50', 'merged',
      'real_questions', 'runs_per_merge', 'slot_utilisation', 'tokens', 'tokens_per_merge', 'zero_touch_ratio'].map((m) => '#stats/' + m + '?range=24h'));
    await page.locator('.stats-cost .stats-stat[data-metric=tokens] a.stats-drill-go').click();
    await page.locator('.stats-drawer .stats-drill-row').first().waitFor();
    assert.deepStrictEqual(await drillRows(page), [
      { key: 'slow-1', link: '#task/slow-1', text: 'slow-1 p 9M ≈ $22.50 4' },
      { key: '', link: null, text: 'No task p 2M ≈ $5.00 2' },
      { key: 'fast-3', link: '#task/fast-3', text: 'fast-3 q 1.4M ≈ $3.38 3' },
    ]);
    assert.match(await text(page.locator('.stats-drill-sum')), /3 tasks, 9 samples/);
    await page.locator('#stats-drill-close').click();
    await page.waitForFunction(() => location.hash === '#stats?range=24h');
  });
});

test('UI-R21 slot utilisation drills down to its hosts', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats/slot_utilisation?range=7d', ready: '.stats-drawer .stats-drill-row', ...DESKTOP }, async ({ page }) => {
    assert.deepStrictEqual((await drillRows(page)).map((r) => [r.key, r.text]), [['nuc', 'nuc 75% 12'], ['mini', 'mini 47% 12']]);
    assert.strictEqual(reads(daemon, 'tasks').length, 0, 'slot utilisation has no task drill-down');
  });
});

test('UI-R21 the drawer: loading, an empty list, an unreadable answer with retry', async (t) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  let mode = 'held';
  const { daemon, browser } = await setup(t, { stats: (route, params) => {
    if (route !== 'tasks') return stats(route, params);
    if (mode === 'held') return held.then(() => H.statsTasks(params.metric, [], params.range));
    if (mode === 'broken') return { status: 500, body: H.apiError('internal', 'drill store unreadable') };
    return H.statsTasks(params.metric, CYCLE_ROWS, params.range);
  } });
  await H.withPage(browser, daemon.base, { hash: '#stats/merged?range=2d', ready: '.stats-drawer .stats-drill-loading', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual(await page.locator('.stats-drawer').getAttribute('aria-busy'), 'true');
    release();
    await page.locator('.stats-drill-empty').waitFor();
    assert.match(await text(page.locator('.stats-drill-empty')), /No task contributed to this number in the range/);
  });
  mode = 'broken';
  await H.withPage(browser, daemon.base, { hash: '#stats/real_questions?range=12h', ready: '.stats-drawer .stats-error', ...DESKTOP }, async ({ page }) => {
    assert.match(await text(page.locator('.stats-drawer .stats-error')), /drill store unreadable/);
    assert.strictEqual(await page.locator('.stats-drill-row').count(), 0);
    mode = 'ok';
    await page.locator('.stats-drawer .stats-error button', { hasText: 'Retry' }).click();
    await page.locator('.stats-drill-row').first().waitFor();
  });
});

test('UI-R21 an unknown card falls back to the view without a drawer', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats/bogus?range=7d', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    await page.waitForFunction(() => location.hash === '#stats?range=7d');
    assert.strictEqual(await page.locator('#notice').isHidden(), true);
    await page.locator('.stats-drawer').waitFor({ state: 'detached' });
  });
});

test('UI-R21 phone: the drill-down is a page with a back link, the cards stack without sideways scroll', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const ctx of [PHONE, TABLET, { ...PHONE, viewport: { width: 360, height: 800 } }]) {
    await H.withPage(browser, daemon.base, { hash: '#stats?range=7d', ready: '.stats-health .stats-gap', ...ctx }, async ({ page }) => {
      const wide = () => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      assert.ok(await wide() <= 0, `the stats page scrolls sideways at ${ctx.viewport.width}`);
      await page.locator('.stats-quality .stats-stat[data-metric=ci_red_ratio] a.stats-drill-go').click();
      await page.locator('.stats-drill-page .stats-drill-row').first().waitFor();
      assert.strictEqual(new URL(page.url()).hash, '#stats/ci_red_ratio?range=7d');
      assert.strictEqual(await page.locator('.stats-drawer').count(), 0, 'no drawer on the phone');
      assert.strictEqual(await page.locator('.stats-kpi').count(), 0, 'the drill-down is a page of its own');
      assert.strictEqual(await page.locator('.stats-drill-page .tp-back').getAttribute('href'), '#stats?range=7d');
      assert.match(await text(page.locator('#stats-drill-title')), /^Red CI on PRs: 20%$/);
      assert.ok(await wide() <= 0, `the drill-down page scrolls sideways at ${ctx.viewport.width}`);
      await page.locator('.stats-drill-page .tp-back').click();
      await page.waitForFunction(() => location.hash === '#stats?range=7d');
      await page.locator('.stats-kpi').first().waitFor();
    });
  }
});

test('SF-62 the Routing card fits a 360, 390 and 1194 px viewport', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const viewport of [{ width: 360, height: 800 }, PHONE.viewport, { width: 1194, height: 834 }]) {
    await H.withPage(browser, daemon.base, { hash: '#stats?range=7d', ready: '.stats-routing table', ...TABLET, viewport }, async ({ page }) => {
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth) <= 0,
        `the stats page scrolls sideways at ${viewport.width}`);
      const past = await page.locator('.stats-routing, .stats-routing *').evaluateAll((els) => els.filter((e) => e.getBoundingClientRect().right > window.innerWidth).length);
      assert.strictEqual(past, 0, `the Routing card reaches past the viewport at ${viewport.width}`);
      const clipped = await page.locator('.stats-routing table').evaluateAll((ts) => ts.filter((t) => t.clientHeight < t.scrollHeight || t.offsetHeight < 40).length);
      assert.strictEqual(clipped, 0, `a Routing table is clipped at ${viewport.width}`);
      const cells = await page.locator('.stats-routing table[data-by=model]').evaluate((t) => ({
        header: getComputedStyle(t.tHead).display !== 'none',
        labels: [...t.tBodies[0].rows[0].cells].map((c) => getComputedStyle(c, '::before').content),
        widths: [...t.tBodies[0].rows[0].cells].map((c) => c.offsetWidth / t.offsetWidth),
      }));
      if (viewport.width < 700) {
        assert.strictEqual(cells.header, false, `header row at ${viewport.width}`);
        assert.deepStrictEqual(cells.labels, ['"Model"', '"First ready"', '"Runs"', '"Tokens"'], `cell labels at ${viewport.width}`);
        assert.ok(cells.widths.every((w) => w > 0.95), `cells stack at ${viewport.width}: ${cells.widths}`);
      } else {
        assert.strictEqual(cells.header, true, `header row at ${viewport.width}`);
      }
    });
  }
});

test('UI-R21 light and dark: card numbers and drawer rows stay readable', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const colorScheme of ['light', 'dark']) {
    for (const ctx of [DESKTOP, PHONE]) {
      await H.withPage(browser, daemon.base, { hash: '#stats/cycle_time_p50', ready: '.stats-drill-row', colorScheme, ...ctx }, async ({ page }) => {
        for (const sel of ['.stats-drill-row td', '#stats-drill-title']) {
          const c = await H.contrastOf(page, sel);
          assert.ok(c >= 4.5, `${sel} contrast ${c.toFixed(2)} in ${colorScheme} at ${ctx.viewport.width}`);
        }
      });
      await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-health .stats-gap', colorScheme, ...ctx }, async ({ page }) => {
        for (const sel of ['.stats-stat-value', '.stats-stat-label', '.stats-row-value', '.stats-gap']) {
          const c = await H.contrastOf(page, sel);
          assert.ok(c >= 4.5, `${sel} contrast ${c.toFixed(2)} in ${colorScheme} at ${ctx.viewport.width}`);
        }
      });
    }
  }
});
