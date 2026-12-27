'use strict';
// SCENARIOS VU-22 to VU-29: the verify views against a stub daemon; the mockup is docs/dev/mockups/verify-ui.html.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const NOW = new Date('2026-12-06T15:00:00Z');
const feat = (name, over = {}) => ({ name, file: name + '.md', paths: ['src/' + name + '/**'], sub_features: [], user_path: '', gotchas: [], last: null, ...over });
const last = (verdict, head = 'c77f0a5aaaa') => ({ verdict, head, run: 'r1', at: '2026-12-06T14:22:00Z' });
const project = {
  project: 'shop', configured: true, skill: 'verify-shop', base: 'main', base_sha: 'a41c9e2bbbb',
  features: [
    feat('Checkout', { sub_features: ['Payment', 'Cart'], last: last('fail') }),
    feat('Payment', { user_path: 'Open the cart\nClick pay', gotchas: ['sandbox only'], last: last('fail') }),
    feat('Cart', { last: last('pass') }),
    feat('Admin', { sub_features: ['Refunds'] }),
    feat('Refunds'),
    feat('Search', { last: last('skill_broken') }),
  ],
  gaps: { never_verified: ['Refunds'], unmapped: ['internal/<b>x</b>.go'], unmapped_total: 3 },
  last_run: { run: 'r1', task: 'fanin-231', pr: 231, head: 'c77f0a5aaaa', verdict: 'fail', at: '2026-12-06T14:22:00Z' },
};
const png = (name, feature) => ({ name, kind: 'screenshot', feature, bytes: 90, sha256: 'x', content_type: 'image/png', url: '/api/v1/verify/runs/r1/evidence/' + name });
const taskView = (over = {}) => ({
  task_id: 'fanin-231', project: 'shop', configured: true, state: 'verified', mode: 'run', run: 'r-8812', pr: 231, head: 'c77f0a5aaaa', at: '2026-12-06T14:22:00Z',
  verdict: 'fail', reasons: ['order stayed <img src=x onerror=alert(1)>'], touched: ['Payment', 'Cart'],
  driven: [{ name: 'Payment', verdict: 'fail', reasons: ['webhook answered 500'] }, { name: 'Cart', verdict: 'pass', reasons: [] }],
  evidence: { swept: false, files: [png('p1.png', 'Payment'),
    { name: 'webhook.txt', kind: 'terminal', feature: 'Payment', bytes: 20, sha256: 'x', content_type: 'text/plain', url: '/api/v1/verify/runs/r1/evidence/webhook.txt' },
    { name: 'db.json', kind: 'side-effect', feature: 'Payment', bytes: 2048, sha256: 'x', content_type: 'application/json', url: '/api/v1/verify/runs/r1/evidence/db.json' }] },
  ...over,
});
const hist = (runs, regression) => ({ project: 'shop', feature: 'Payment', configured: true, regression, runs });
const run = (n, verdict, regression = false) => ({ run: 'r' + n, task: 'fanin-' + n, head: 'h' + n + 'aaaaaaa', verdict, reasons: [verdict + ' ' + n], at: '2026-12-0' + n + 'T10:00:00Z', regression });

test('VU-22 to VU-29 the verify views', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => H.snapshotOf({ projects: ['shop', 'bare'], tasks: [H.task('fanin-231', 'shop', 'gating', { created_at: H.at(0), pr: 231 })],
    board: [{ ...H.emptyBoard('shop'), verify: { failing: 1, last: project.last_run } }, H.emptyBoard('bare')] }) });
  const v = daemon.state.verify;
  v.projects.shop = project;
  v.projects.bare = { project: 'bare', configured: false, message: 'not configured: the project has no verify_run block; add one to its project file' };
  v.tasks['fanin-231'] = taskView();
  v.history['shop/Payment'] = hist([run(5, 'fail', true), run(4, 'pass'), run(3, 'pass')], true);
  v.history['shop/Broken'] = hist([run(5, 'skill_broken'), run(4, 'skill_broken'), run(3, 'pass')], false);
  daemon.state.evidence.texts = { 'webhook.txt': '500 <b>boom</b>' };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (hash, ready) => H.openPage(browser, daemon.base, { hash, ready, clock: NOW, timezoneId: 'UTC' });

  await t.test('VU-22 the board links to the project view', async () => {
    const { context, page } = await open('#pipeline', '.lanehead');
    try {
      const chip = page.locator('.lanehead a.vf-chip');
      assert.match(await chip.innerText(), /1 failing/);
      assert.strictEqual(await chip.getAttribute('href'), '#verify/shop');
      assert.strictEqual(await page.locator('.lanehead a.vf-chip').count(), 1, 'a project without a summary has no chip');
    } finally { await context.close(); }
  });

  await t.test('VU-23 project view: counts, tree, details, gaps, skill_broken banner, text never markup', async () => {
    const { context, page } = await open('#verify/shop', '#verifypage .vf-kpis');
    try {
      const kpis = await page.locator('.vf-kpi').evaluateAll((n) => n.map((x) => x.innerText.replace('\n', ' ')));
      assert.deepStrictEqual(kpis, ['6 features', '1 pass', '2 fail', '1 skill_broken', '2 never verified']);
      assert.match(await page.locator('.vf-banner.skill').innerText(), /Search/);
      const roots = await page.locator('.vf-tree > li > details > summary .vf-name, .vf-tree > li > .vf-leafrow .vf-name').allInnerTexts();
      assert.deepStrictEqual(roots, ['Checkout', 'Admin', 'Search']);
      assert.strictEqual(await page.locator('details[data-feature="Checkout"]').evaluate((d) => d.open), true, 'a group starts open');
      const pay = page.locator('details[data-feature="Payment"]');
      await pay.locator('summary').click();
      assert.match(await pay.innerText(), /Click pay[\s\S]*sandbox only[\s\S]*src\/Payment\/\*\*/);
      assert.strictEqual(await pay.locator('a[href="#verify/shop/Payment"]').count(), 1);
      assert.strictEqual(await page.locator('.vf-pill.never', { hasText: 'never verified' }).count() >= 2, true);
      assert.match(await page.locator('.card.warn').innerText(), /Admin › Refunds/);
      assert.match(await page.locator('.card.warn').innerText(), /internal\/<b>x<\/b>\.go/, 'a file name is text, not markup');
      assert.match(await page.locator('.card.warn').innerText(), /and 2 more/);
      assert.strictEqual(await page.locator('#verifypage b', { hasText: 'x' }).count(), 0);
      assert.strictEqual(await page.locator('button').filter({ hasText: /bootstrap|rerun/i }).count(), 0, 'read-only: no command buttons');
    } finally { await context.close(); }
  });

  await t.test('VU-24 project view: unconfigured', async () => {
    const { context, page } = await open('#verify/bare', '#verifypage .vf-empty');
    try {
      assert.match(await page.locator('.vf-empty').innerText(), /not configured for bare[\s\S]*verify_run:[\s\S]*fanin verify init bare/);
    } finally { await context.close(); }
  });

  await t.test('VU-24 project view: an unknown project says so', async () => {
    const { context, page } = await open('#verify/nope', '#verifypage .qerr');
    try { assert.match(await page.locator('.qerr').innerText(), /no such verify view/); } finally { await context.close(); }
  });

  await t.test('VU-25 task page: verdict, features, reasons as text, lazy screenshot with alt, terminal in pre, side-effect table', async () => {
    const { context, page } = await open('#task/fanin-231?section=checks', '#taskpage[data-ready]');
    try {
      const b = page.locator('.tp-verify');
      await b.locator('pre.ev-term', { hasText: '500 <b>boom</b>' }).waitFor();
      assert.match(await b.locator('.vf-pill').first().innerText(), /fail/);
      assert.match(await b.innerText(), /PR #231[\s\S]*c77f0a5[\s\S]*2026-12-06 14:22[\s\S]*r-8812/);
      assert.match(await b.innerText(), /order stayed <img src=x onerror=alert\(1\)>/);
      assert.strictEqual(await b.locator('.vf-reasons img').count(), 0);
      const img = b.locator('.vf-shot img');
      assert.strictEqual(await img.getAttribute('loading'), 'lazy');
      assert.strictEqual(await img.getAttribute('alt'), 'Payment: p1.png');
      const rows = await b.locator('table.vf-table tbody tr').allInnerTexts();
      assert.strictEqual(rows.length, 1);
      assert.match(rows[0], /Payment\s+db\.json\s+application\/json\s+2\.0 KB/);
    } finally { await context.close(); }
  });

  for (const [name, over, want] of [
    ['evidence swept', { verdict: 'pass', evidence: { swept: true, files: [] } }, /pass · evidence swept[\s\S]*Evidence swept/],
    ['bootstrap-exempt', { mode: 'bootstrap', verdict: 'pass', touched: [], driven: [], reasons: [] }, /bootstrap-exempt[\s\S]*creates the feature map/],
    ['UI-T12 bootstrap-exempt says only CI and the review decide, no gate word', { mode: 'bootstrap', verdict: 'pass', touched: [], driven: [], reasons: [] }, /Only CI and the review decide\./],
    ['skill_broken', { verdict: 'skill_broken' }, /skill_broken[\s\S]*neither passed nor failed/],
  ]) {
    await t.test('VU-26 task page: ' + name, async () => {
      v.tasks['fanin-231'] = taskView(over);
      const { context, page } = await open('#task/fanin-231?section=checks', '#taskpage[data-ready]');
      try {
        await page.locator('.tp-verify .vf-banner').first().waitFor();
        assert.match(await page.locator('.tp-verify').innerText(), want);
        if (name.startsWith('UI-T12')) assert.doesNotMatch(await page.locator('.tp-verify').innerText(), /\bgate\b/i);
        if (name !== 'skill_broken') assert.strictEqual(await page.locator('.tp-verify .vf-gallery').count(), 0);
      } finally { await context.close(); v.tasks['fanin-231'] = taskView(); }
    });
  }

  await t.test('VU-27 history: strip oldest left, regression outline, run list newest first, task links', async () => {
    const { context, page } = await open('#verify/shop/Payment', '#verifypage .vf-strip');
    try {
      const cells = await page.locator('.vf-cell').evaluateAll((n) => n.map((x) => x.className.replace('vf-cell ', '')));
      assert.deepStrictEqual(cells, ['pass', 'pass', 'fail regression']);
      assert.match(await page.locator('.card.bad').innerText(), /Regression introduced between h4aaaaa and h5aaaaa[\s\S]*fanin-5/);
      const dates = await page.locator('.vf-table tbody tr td:first-child').allInnerTexts();
      assert.deepStrictEqual(dates, ['2026-12-05', '2026-12-04', '2026-12-03']);
      assert.strictEqual(await page.locator('.vf-table a[href="#task/fanin-5"]').count(), 1);
    } finally { await context.close(); }
  });

  await t.test('VU-28 history: skill_broken', async () => {
    const { context, page } = await open('#verify/shop/Broken', '#verifypage .vf-strip');
    try {
      assert.match(await page.locator('.card.skill').innerText(), /last 2 runs[\s\S]*h3aaaaa[\s\S]*pass/);
      assert.strictEqual(await page.locator('.card.bad').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('VU-29 live update: a new snapshot sequence reads the view again', async () => {
    const { context, page } = await open('#verify/shop', '#verifypage .vf-kpis');
    try {
      v.projects.shop = { ...project, features: project.features.map((f) => (f.name === 'Cart' ? { ...f, last: last('fail') } : f)) };
      daemon.state.snapshot = () => H.snapshotOf({ projects: ['shop'], last_seq: 2 });
      await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
      await page.locator('.vf-kpi', { hasText: 'fail' }).filter({ hasText: '3' }).waitFor();
    } finally { await context.close(); v.projects.shop = project; }
  });
});
