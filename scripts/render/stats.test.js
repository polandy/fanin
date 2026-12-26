'use strict';
// SCENARIOS UI-R20: the Stats view (headline, range, project filter, throughput, flow, its states) and the phone's Today section.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { viewport: { width: 1280, height: 800 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const TABLET = { viewport: { width: 820, height: 1180 }, hasTouch: true, isMobile: true };
const PROJECTS = ['p', 'q', 'z', 'idle'];

// full is a range with work: 5 merged in p, 2 in z, 1 in q and none in idle.
const full = (range, project = '') => H.statsSummary(range, {
  merged: project ? { p: 5, q: 1, z: 2, idle: 0 }[project] : 8,
  cycle_time_p50: { value: 2400, target_max: 2700, status: 'ok', samples: 8 },
  cycle_time_p85: { value: 8400, target_max: 7200, status: 'missed', samples: 8 },
  lead_time_p50: { value: 5400, samples: 8 },
  first_review_ready_ratio: { value: 0.67, target_min: 0.6, status: 'ok', samples: 8 },
  zero_touch_ratio: { value: 0.25, target_min: 0.4, status: 'missed', samples: 8 },
  tokens_per_merge: { value: 1545000, usd_eq: 3.86, target_max: 1500000, status: 'missed', samples: 8 },
  tokens: { value: 12360000, usd_eq: 30.88, samples: 8 },
  slot_utilisation: { value: 0.61, target_min: 0.35, target_max: 0.8, status: 'ok', samples: 24 },
}, project);
const fullStats = (route, params) => {
  if (route === 'breakdown' && params.metric === 'merged') {
    return H.statsBreakdown(params.project ? { [params.project]: { p: 5, q: 1, z: 2 }[params.project] } : { p: 5, z: 2, q: 1 }, params.range);
  }
  return route === 'summary' ? full(params.range, params.project || '') : H.emptyStats(route, params);
};

const MARKERS = [
  { id: 1, at: H.at(-3 * 24 * 3600), kind: 'release', label: 'fanind 1.0 (abc)' },
  { id: 2, at: H.at(-3600), kind: 'manual', label: 'new review prompt' },
];
const side = (value, samples, usd_eq = null) => ({ value, samples, usd_eq });
const compareOf = (marker, window) => ({
  marker, window, span_seconds: 3600, project: '', min_sample: 20,
  before: { from: H.at(-7200), to: H.at(-3600) }, after: { from: H.at(-3600), to: H.at(0) },
  metrics: [
    { metric: 'cycle_time_p50', unit: 'seconds', lower_is_better: true, before: side(3600, 30), after: side(1800, 28), change: -0.5, too_little_data: false },
    { metric: 'tokens_per_merge', unit: 'tokens', lower_is_better: true, before: side(1000000, 30, 2.5), after: side(1010000, 28, 2.52), change: 0.01, too_little_data: false },
    { metric: 'zero_touch_ratio', unit: 'ratio', lower_is_better: false, before: side(0.5, 4), after: side(0.25, 3), change: null, too_little_data: true },
  ],
  projects: [{ project: 'p', before: 4, after: 3 }],
});
const markerStats = (route, params) => {
  if (route === 'markers') return { markers: MARKERS };
  if (route === 'compare') return compareOf(MARKERS.find((m) => String(m.id) === params.marker), params.window);
  return fullStats(route, params);
};

const snap = (over = {}) => () => H.snapshotOf({
  projects: PROJECTS,
  merged_today: [{ id: 'm1', project: 'p', title: 'Shipped one', merged_at: H.at(-60) }, { id: 'm2', project: 'z', title: 'Shipped two', merged_at: H.at(-30) }],
  ...over,
});

async function setup(t, opts = {}) {
  const daemon = await H.startDaemon({ snapshot: snap(), stats: fullStats, ...opts });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, browser };
}

const navTexts = (page) => page.evaluate(() => [...document.querySelectorAll('body > header nav a')]
  .filter((a) => a.getClientRects().length).map((a) => a.firstChild.textContent.trim()));

const kpis = (page) => page.evaluate(() => Object.fromEntries([...document.querySelectorAll('#main .stats-kpi')].map((k) => [k.dataset.metric, {
  label: k.querySelector('.stats-kpi-label').textContent.trim(),
  value: k.querySelector('.stats-kpi-value').textContent.replace(/\s+/g, ' ').trim(),
  target: (k.querySelector('.stats-kpi-target') || { textContent: '' }).textContent.replace(/\s+/g, ' ').trim(),
  status: k.dataset.status,
}])));

const rows = (page) => page.evaluate(() => [...document.querySelectorAll('#main .stats-tp-row')].map((r) => ({
  project: r.dataset.project,
  count: r.querySelector('.stats-tp-count').textContent.trim(),
  color: r.querySelector('.stats-dot').style.getPropertyValue('--pc'),
})));

const readsOf = (daemon, route) => daemon.statsReads.filter((r) => r.route === route);
const lastRead = (daemon, route) => [...daemon.statsReads].reverse().find((r) => r.route === route);

test('UI-R20 the main nav: Pipeline, Queue, Stats, Hosts and Needs you; Hosts hidden without host data', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#main .insight', ...DESKTOP }, async ({ page }) => {
    assert.deepStrictEqual(await navTexts(page), ['Pipeline', 'Queue', 'Stats', 'Needs you']);
  });
  daemon.state.snapshot = snap({ hosts: [{ name: 'nuc', reachable: true, capacity: 2, used: 0, projects: ['p'], workers: [] }] });
  await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#main .insight', ...DESKTOP }, async ({ page }) => {
    assert.deepStrictEqual(await navTexts(page), ['Pipeline', 'Queue', 'Stats', 'Hosts', 'Needs you']);
  });
});

test('UI-R20 #stats is a known route with its title, active link and the 24h default', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-kpi', ...DESKTOP }, async ({ page, errors }) => {
    assert.strictEqual(new URL(page.url()).hash, '#stats');
    assert.strictEqual(await page.locator('#notice').isHidden(), true, 'no unknown-route hint');
    assert.match(await page.title(), /^(\(\d+\) )?Stats · fanin$/);
    assert.strictEqual(await page.locator('body > header nav a[data-view=stats]').getAttribute('aria-current'), 'page');
    assert.deepStrictEqual(await page.locator('.stats-range button:visible').allInnerTexts(),
      ['Today', '24h', '7d', '30d', 'This month', 'Last month', '90d', 'All', 'Custom']);
    assert.strictEqual(await page.locator('.stats-range button[aria-pressed=true]').innerText(), '24h');
    assert.deepStrictEqual(lastRead(daemon, 'view').params, { range: '24h' });
    assert.strictEqual(await page.locator('.tp-back').count(), 0, 'the desktop has the nav, no back link');
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R20 range and project live in the URL, replace the history entry and narrow the reads', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    const depth = await page.evaluate(() => history.length);
    await page.locator('.stats-range button', { hasText: '7d' }).click();
    await page.waitForFunction(() => location.hash === '#stats?range=7d');
    await page.locator('.stats-range button[aria-pressed=true]', { hasText: '7d' }).waitFor();
    await page.locator('#stats-projects-btn').click();
    await page.locator('.stats-pop-projects input[data-project=q]').check();
    await page.waitForFunction(() => location.hash === '#stats?range=7d&project=q');
    await page.locator('.stats-tp-row[data-project=q]').waitFor();
    assert.strictEqual(await page.evaluate(() => history.length), depth, 'a filter click adds no history entry');
    assert.deepStrictEqual(lastRead(daemon, 'view').params, { range: '7d', project: 'q' });
    assert.deepStrictEqual(['summary', 'health', 'breakdown'].flatMap((r) => readsOf(daemon, r)), [],
      'the full view is one view read, no summary, health or breakdown read (SF-44)');
    assert.deepStrictEqual((await rows(page)).map((r) => r.project), ['q'], 'the project filter narrows the throughput rows');
    await page.locator('#stats-pick-all').check();
    await page.waitForFunction(() => location.hash === '#stats?range=7d');
  });
  await H.withPage(browser, daemon.base, { hash: '#stats?range=2d&project=z', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual(await page.locator('#notice').isHidden(), true);
    assert.strictEqual(await page.locator('.stats-range button[aria-pressed=true]:visible').count(), 0, '2d has no chip but stays valid');
    assert.strictEqual(await page.locator('.stats-projects-label').innerText(), 'z');
    assert.deepStrictEqual(lastRead(daemon, 'view').params, { range: '2d', project: 'z' });
  });
  await H.withPage(browser, daemon.base, { hash: '#stats?range=1y', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual(await page.locator('.stats-range button[aria-pressed=true]').innerText(), '24h', 'an unknown range falls back to 24h');
  });
});

test('UI-R20 the headline: values, units, targets and status from the summary', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    const k = await kpis(page);
    assert.deepStrictEqual(Object.keys(k), ['merged', 'cycle_time_p50', 'first_review_ready_ratio', 'zero_touch_ratio', 'tokens_per_merge', 'slot_utilisation']);
    assert.deepStrictEqual(k.merged, { label: 'Merged PRs', value: '8', target: '', status: 'too_little_data' });
    assert.deepStrictEqual(k.cycle_time_p50, { label: 'Cycle time p50', value: '40 min', target: 'Target ≤ 45 min', status: 'ok' });
    assert.deepStrictEqual(k.first_review_ready_ratio, { label: 'First review ready', value: '67%', target: 'Target ≥ 60%', status: 'ok' });
    assert.deepStrictEqual(k.zero_touch_ratio, { label: 'Zero-touch merges', value: '25%', target: 'Target ≥ 40%', status: 'missed' });
    assert.deepStrictEqual(k.tokens_per_merge, { label: 'Tokens per merged PR', value: '1.5M ≈ $3.86', target: 'Target ≤ 1.5M', status: 'missed' });
    assert.deepStrictEqual(k.slot_utilisation, { label: 'Slot utilisation', value: '61%', target: 'Target 35–80%', status: 'ok' });
    assert.match(await page.locator('.stats-kpi[data-metric=cycle_time_p50]').innerText(), /p85 2 h 20 min/);
  });
});

test('SF-72 a card without a target says not judged and has no dot', async (t) => {
  const stats = (route, params) => (route === 'summary' ? H.statsSummary(params.range, {
    merged: { value: 8, status: 'not_judged', samples: 8 },
    cycle_time_p50: { value: 2400, target_max: 2700, status: 'ok', samples: 8 },
  }) : H.emptyStats(route, params));
  const { daemon, browser } = await setup(t, { stats });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-kpi', ...DESKTOP }, async ({ page }) => {
    const merged = page.locator('.stats-kpi[data-metric=merged]');
    assert.strictEqual(await merged.locator('.stats-kpi-state').innerText(), 'not judged');
    assert.strictEqual(await merged.locator('.stats-state-dot').count(), 0);
    assert.strictEqual(await page.locator('.stats-kpi[data-metric=cycle_time_p50] .stats-state-dot').count(), 1);
    const borders = await page.evaluate(() => ['merged', 'tokens_per_merge', 'cycle_time_p50'].map((m) =>
      getComputedStyle(document.querySelector('.stats-kpi[data-metric=' + m + ']')).borderTopColor));
    assert.strictEqual(borders[0], borders[1], 'not judged has the neutral border of an unjudged card');
    assert.notStrictEqual(borders[0], borders[2]);
  });
});

test('SF-72 health names no prices and busy unknown in words', async (t) => {
  const gaps = [{ kind: 'no_prices', count: 41 }, { kind: 'busy_unknown', count: 720 }];
  const stats = (route, params) => (route === 'health' ? H.statsHealth({ gaps }) : fullStats(route, params));
  const { daemon, browser } = await setup(t, { stats });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-gap', ...DESKTOP }, async ({ page }) => {
    assert.deepStrictEqual(await page.locator('.stats-gap').allInnerTexts(), [
      'no token row of the last 30 days has a list price, so USD figures are missing or $0: check prices in fanin.yaml',
      'the busy time of the workers is not recorded, so Slot utilisation shows 0 %',
    ]);
  });
  for (const viewport of [{ width: 360, height: 800 }, PHONE.viewport, { width: 1194, height: 834 }]) {
    await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-gap', ...PHONE, viewport }, async ({ page }) => {
      const wide = await page.evaluate(() => {
        const limit = document.documentElement.clientWidth;
        return [document.documentElement.scrollWidth - limit,
          [...document.querySelectorAll('#main .stats-health *, #main .stats-kpi *')].filter((e) => e.getBoundingClientRect().right > limit + 0.5).length];
      });
      assert.deepStrictEqual(wide, [0, 0], 'no sideways scroll at ' + viewport.width);
    });
  }
});

test('UI-R20 throughput: total and one row per project with its colour, by count, zero-merge projects last', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-tp-row', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual((await page.locator('.stats-throughput .stats-total').innerText()).trim(), '8');
    const r = await rows(page);
    assert.deepStrictEqual(r.map((x) => [x.project, x.count]), [['p', '5'], ['z', '2'], ['q', '1'], ['idle', '0']]);
    assert.strictEqual(r[0].color, 'var(--pal-blue)');
  });
});

test('SF-50 the cost card lists tokens per merged PR by project and model, and the opus merges a sonnet likely solves', async (t) => {
  const cost = {
    range: '24h', project: '', overall: { prs: 3, total: 3600000, median: 1000000, p90: 2000000 }, no_tokens: 1,
    by_project: [{ key: 'p', prs: 2, total: 3000000, median: 1500000, p90: 2000000 }],
    by_model: [{ key: 'claude-opus', prs: 2, total: 3000000, median: 1500000, p90: 2000000 }],
    sonnet_max_diff_lines: 100,
    candidates: [{ task_id: 'p-7', project: 'p', model: 'claude-opus', tokens: 2000000, diff_lines: 40 }],
  };
  const { daemon, browser } = await setup(t, { stats: (route, params) => (route === 'token-cost' ? cost : fullStats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-tokencost', ...DESKTOP }, async ({ page }) => {
    const rowTexts = await page.locator('.stats-tokencost tbody tr').allInnerTexts();
    assert.deepStrictEqual(rowTexts.map((x) => x.split(/\s+/).join(' ')),
      ['all 3 1M 2M', 'project p 2 1.5M 2M', 'model claude-opus 2 1.5M 2M']);
    assert.match(await page.locator('.stats-cost').innerText(), /1 merged PR without token data left out/);
    const flagged = await page.locator('.stats-sonnet .stats-row').allInnerTexts();
    assert.deepStrictEqual(flagged.map((x) => x.split(/\s+/).join(' ')), ['p p-7 2M, 40 lines']);
  });
});

test('SF-50 the cost card without a merged PR with token data says so', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-cost', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-cost').innerText(), /No merged PR with token data in this range/);
  });
});

test('UI-R20 flow: lead and cycle time with the service level expectation', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-flow', ...DESKTOP }, async ({ page }) => {
    const text = await page.locator('.stats-flow').innerText();
    assert.match(text, /Lead time p50\s*1 h 30 min/);
    assert.match(text, /Cycle time p50\s*40 min/);
    assert.match(text, /Cycle time p85\s*2 h 20 min/);
  });
});

test('UI-R20 loading shows skeletons until the answer, then the numbers', async (t) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  const { daemon, browser } = await setup(t, { stats: (route, params) => held.then(() => fullStats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-loading', ...DESKTOP }, async ({ page }) => {
    assert.strictEqual(await page.locator('.stats').getAttribute('aria-busy'), 'true');
    assert.strictEqual(await page.locator('.stats-kpi').count(), 0);
    release();
    await page.locator('.stats-kpi').first().waitFor();
    assert.strictEqual(await page.locator('.stats-loading').count(), 0);
    assert.strictEqual(await page.locator('.stats').getAttribute('aria-busy'), 'false');
  });
});

test('UI-R20 an empty range names it and offers 30 days of all projects', async (t) => {
  const { daemon, browser } = await setup(t, { stats: H.emptyStats });
  await H.withPage(browser, daemon.base, { hash: '#stats?range=1h&project=q', ready: '.stats-empty', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-empty').innerText(), /No finished work in this range/);
    assert.strictEqual(await page.locator('.stats-kpi').count(), 0);
    await page.locator('.stats-empty button', { hasText: 'Show 30 days, all projects' }).click();
    await page.waitForFunction(() => location.hash === '#stats?range=30d');
  });
});

test('UI-R20 an unreadable answer is an error with retry, never numbers', async (t) => {
  let broken = true;
  const { daemon, browser } = await setup(t, { stats: (route, params) => (broken ? { status: 500, body: H.apiError('internal', 'stats store unreadable') } : fullStats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-error', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-error').innerText(), /stats store unreadable/);
    assert.strictEqual(await page.locator('.stats-kpi, .stats-tp-row').count(), 0);
    broken = false;
    await page.locator('.stats-error button', { hasText: 'Retry' }).click();
    await page.locator('.stats-kpi').first().waitFor();
  });
});

test('UI-R20 phone: no Stats tab; Now has Today above Projects and a link to the full view', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const ctx of [PHONE, TABLET]) {
    await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now-today .now-today-cycle', ...ctx }, async ({ page }) => {
      assert.strictEqual(await page.locator('#tabbar a[data-view=stats]').count(), 0);
      const today = page.locator('.now-today');
      const text = await today.innerText();
      assert.match(text, /^Today/);
      assert.match(await today.locator('.now-today-merged').innerText(), /^2\s*merged today$/);
      assert.match(await today.locator('.now-today-cycle').innerText(), /40 min/);
      assert.match(await today.locator('.now-today-tokens').innerText(), /12M\s*≈ \$30.88/);
      assert.deepStrictEqual(lastRead(daemon, 'summary').params, { range: 'today' });
      const order = await page.evaluate(() => {
        const t = document.querySelector('.now-today');
        const p = [...document.querySelectorAll('.now h2')].find((h) => /^Projects/.test(h.textContent));
        return !!p && (t.compareDocumentPosition(p) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
      });
      assert.ok(order, 'Today comes before Projects');
      const box = await today.boundingBox();
      assert.ok(box.height <= ctx.viewport.height, `Today is ${box.height}px, higher than the screen ${ctx.viewport.height}px`);
      await today.locator('a', { hasText: 'All stats' }).click();
      await page.locator('.stats-kpi').first().waitFor();
      assert.strictEqual(new URL(page.url()).hash, '#stats');
      assert.strictEqual(await page.locator('.tp-back').getAttribute('href'), '#now');
      const wide = await page.evaluate(() => ({ root: document.documentElement.scrollWidth, inner: window.innerWidth }));
      assert.ok(wide.root <= wide.inner, `the stats page scrolls sideways: ${wide.root} > ${wide.inner}`);
      assert.strictEqual(await page.locator('.stats-range').evaluate((n) => getComputedStyle(n).overflowX), 'visible', 'the range switch never scrolls');
    });
  }
});

test('UI-R20 light and dark: the headline stays readable', async (t) => {
  const { daemon, browser } = await setup(t);
  for (const colorScheme of ['light', 'dark']) {
    for (const ctx of [DESKTOP, PHONE]) {
      await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-kpi', colorScheme, ...ctx }, async ({ page }) => {
        for (const sel of ['.stats-kpi-value', '.stats-kpi-label', '.stats-tp-count']) {
          const c = await H.contrastOf(page, sel);
          assert.ok(c >= 4.5, `${sel} contrast ${c.toFixed(2)} in ${colorScheme} at ${ctx.viewport.width}`);
        }
      });
    }
  }
});

test('UI-R24 the compare card: marker and window pick, pills, before/after with n, change, noise and too few runs', async (t) => {
  const { daemon, browser } = await setup(t, { stats: markerStats });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-compare-table', ...DESKTOP }, async ({ page, errors }) => {
    assert.deepStrictEqual(lastRead(daemon, 'compare').params, { marker: '2', window: '7d' }, 'the newest marker is the default');
    assert.deepStrictEqual(await page.locator('.stats-pill').allInnerTexts(), ['1 h before', '1 h after']);
    const row = (m) => page.locator('.stats-compare-table tr[data-metric=' + m + ']').innerText().then((x) => x.replace(/\s+/g, ' ').trim());
    assert.match(await row('cycle_time_p50'), /Cycle time p50 1 h n=30 30 min n=28 -50%/);
    assert.match(await row('tokens_per_merge'), /≈ \$2\.50.*≈ \$2\.52.*within noise/);
    assert.match(await row('zero_touch_ratio'), /n=4.*n=3 too few runs/);
    assert.match(await page.locator('.stats-compare-mix').innerText(), /p 4\/3/);
    await page.locator('select[aria-label="Change marker"]').selectOption('1');
    await page.locator('select[aria-label="Compare window"]').selectOption('24h');
    await page.waitForFunction(() => document.querySelector('.stats-compare-table'));
    assert.deepStrictEqual(lastRead(daemon, 'compare').params, { marker: '1', window: '24h' });
    assert.deepStrictEqual(errors, []);
  });
});

test('UI-R24 the compare card without a marker says so, and a failed read stays inside the card', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-compare', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-compare').innerText(), /No change marker yet/);
  });
  const failing = await setup(t, { stats: (route, params) => (route === 'markers' ? { status: 500, body: { error: 'down' } } : fullStats(route, params)) });
  await H.withPage(failing.browser, failing.daemon.base, { hash: '#stats', ready: '.stats-compare .stats-none', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-compare').innerText(), /could not be read/);
    assert.ok(await page.locator('.stats-kpi').count() > 0, 'the rest of the page still shows');
  });
});

const LEARN = [
  { task: 'p-9', project: 'p', cause: 'lint', state: 'done', pr: 12, before: 6, threshold: 5, window_seconds: 604800, after: 1, dropped: 0, created_at: H.at(-7200), merge_commit: 'abc', merged_at: H.at(-3600), kind: 'fix', verdict: 'effective' },
  { task: 'p-3', project: 'p', cause: 'test', state: 'queued', pr: 0, before: 5, threshold: 5, window_seconds: 604800, after: null, dropped: 0, created_at: H.at(-600) },
];
const learnStats = (route, params) => (route === 'learn' ? { tasks: LEARN.filter((l) => !params.project || l.project === params.project) } : fullStats(route, params));

test('LR-9 the learning card lists each learn task with its cause, PR and the reds before and after its merge', async (t) => {
  const { daemon, browser } = await setup(t, { stats: learnStats });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-learn-table', ...DESKTOP }, async ({ page, errors }) => {
    const row = (id) => page.locator('.stats-learn-table tr[data-task="' + id + '"]').innerText().then((x) => x.replace(/\s+/g, ' ').trim());
    assert.strictEqual(await row('p-9'), 'lint p · p-9 done #12 6 1 effective');
    assert.strictEqual(await row('p-3'), 'test p · p-3 queued – 5 not merged –');
    assert.match(await page.locator('.stats-learn-table tr[data-task="p-9"] .stats-change').getAttribute('class'), /better/);
    assert.deepStrictEqual(errors, []);
  });
  await H.withPage(browser, daemon.base, { hash: '#stats?project=q', ready: '.stats-learn .stats-none', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-learn').innerText(), /No learn task yet/);
    assert.deepStrictEqual(lastRead(daemon, 'learn').params, { project: 'q' });
  });
});

test('LR-9 a failed learn read stays inside the learning card', async (t) => {
  const { daemon, browser } = await setup(t, { stats: (route, params) => (route === 'learn' ? { status: 500, body: { error: 'down' } } : fullStats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-learn [role=alert]', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-learn').innerText(), /could not be read/);
    assert.ok(await page.locator('.stats-kpis').count(), 'the rest of the view still renders');
  });
});

const LESSONS = {
  project: '',
  projects: [{
    project: 'p', chars: 412, counts: { added: 2, strengthened: 1, rejected: 1 },
    entries: [
      { id: 7, cause: 'lint', rule: 'Wrap errors with %w.', why: 'errorlint flags %v.', trigger: 'non-wrapping format verb',
        bad: 'fmt.Errorf("%v", err)', good: 'fmt.Errorf("%w", err)', check: 'golangci-lint run', task_id: 'p-3', pr: 12,
        merged_at: H.at(-3600), hits: 3, last_hit: H.at(-60) },
      { id: 8, cause: 'test', rule: 'Run every package.', task_id: 'p-4', pr: 13, merged_at: H.at(-60), hits: 1, last_hit: H.at(-60) },
    ],
  }],
};

test('RC-14 the lessons card lists each project memory with counts, fields and provenance', async (t) => {
  const { daemon, browser } = await setup(t, { stats: (route, params) => (route === 'lessons' ? LESSONS : fullStats(route, params)) });
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-lesson', ...DESKTOP }, async ({ page, errors }) => {
    const card = await page.locator('.stats-lessons').innerText();
    assert.match(card, /p · 412 chars/);
    assert.match(card, /added 2 · strengthened 1 · malformed 0 · rejected 1 · evicted 0/);
    const first = await page.locator('.stats-lesson[data-id="7"]').innerText();
    for (const want of ['Wrap errors with %w.', '3 hits', 'PR #12', 'p-3', 'id 7', 'errorlint flags', 'non-wrapping', 'golangci-lint run']) {
      assert.ok(first.includes(want), 'entry lacks ' + want + ': ' + first);
    }
    assert.strictEqual(await page.locator('.stats-lesson[data-id="8"] dl').count(), 0, 'an entry without fields shows only its rule');
    assert.deepStrictEqual(errors, []);
  });
  await H.withPage(browser, daemon.base, { hash: '#stats?range=24h&project=p', ready: '.stats-lesson', ...DESKTOP }, async () => {
    assert.deepStrictEqual(lastRead(daemon, 'lessons').params, { project: 'p' });
  });
});

test('RC-14 the lessons card without a memory says so, and a failed read stays inside the card', async (t) => {
  const { daemon, browser } = await setup(t);
  await H.withPage(browser, daemon.base, { hash: '#stats', ready: '.stats-lessons .stats-none', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-lessons').innerText(), /No lesson stored yet/);
  });
  const failing = await setup(t, { stats: (route, params) => (route === 'lessons' ? { status: 500, body: { error: 'down' } } : fullStats(route, params)) });
  await H.withPage(failing.browser, failing.daemon.base, { hash: '#stats', ready: '.stats-lessons [role=alert]', ...DESKTOP }, async ({ page }) => {
    assert.match(await page.locator('.stats-lessons').innerText(), /could not be read/);
    assert.ok(await page.locator('.stats-kpi').count() > 0, 'the rest of the page still shows');
  });
});
