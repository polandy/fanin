'use strict';
// SCENARIOS UI-R30: the read-only Queue view (#queue) in a real browser at 1400 px and on a 390 px phone.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1400, height: 900 };
const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const READY = '#queue[data-ready]';
const TARGET_PX = 44;

const tasks = () => [
  H.task('r1', 'p', 'running', { title: 'Running one' }),
  H.task('g1', 'p', 'gating', { title: 'In the gate', pr: 7 }),
  H.task('q1', 'p', 'queued', { title: 'Base of the chain' }),
  H.task('q2', 'p', 'queued', { title: 'Urgent fix', priority: 'high' }),
  H.task('q3', 'p', 'queued', { title: 'Asks first' }),
  H.task('w1', 'p', 'queued', { title: 'Second link', after: ['q1'] }),
  H.task('w2', 'p', 'queued', { title: 'Third link', after: ['w1'] }),
  H.task('w3', 'p', 'queued', { title: 'After the runner', after: ['r1'] }),
  H.task('w4', 'p', 'queued', { title: 'Waits on a gone task', after: ['old9'] }),
  H.task('x1', 'q', 'queued', { title: 'Paused project task' }),
];
const snapshot = () => H.snapshotOf({ projects: ['p', 'q', 'idle'], tasks: tasks() });

const wait = (kind, short, extra = {}) => ({ kind, class: 'self', short, text: short + ' (detail)', ...extra });
const entry = (id, title, position, extra = {}) => ({ id, title, priority: 'normal', rank: 1024, position, ...extra });
const queue = () => ({ projects: [
  { project: 'p', paused: false, slots: 2, max_parallel: 2, entries: [
    entry('q2', 'Urgent fix', 1, { priority: 'high', wait: wait('slots_busy', 'slot full') }),
    entry('q1', 'Base of the chain', 2, { wait: wait('slots_busy', 'slot full') }),
    entry('q3', 'Asks first', 3, { wait: wait('owner_question', 'needs your go', { class: 'owner' }) }),
    entry('w1', 'Second link', 0, { after: ['q1'], wait: wait('predecessor', 'blocked by q1', { blocked_by: 'q1' }) }),
    entry('w2', 'Third link', 0, { after: ['w1'], wait: wait('predecessor', 'blocked by q1', { blocked_by: 'q1' }) }),
    entry('w3', 'After the runner', 0, { after: ['r1'], wait: wait('predecessor', 'blocked by r1', { blocked_by: 'r1' }) }),
    entry('w4', 'Waits on a gone task', 0, { after: ['old9'], wait: wait('predecessor', 'blocked by old9', { blocked_by: 'old9' }) }),
  ] },
  { project: 'q', paused: true, slots: 0, max_parallel: 1, entries: [entry('x1', 'Paused project task', 1, { wait: wait('project_paused', 'project paused') })] },
  { project: 'idle', paused: false, slots: 0, max_parallel: 1, entries: [] },
] });

// shown lists the ids of the rows a viewer sees, in document order.
const shown = (page) => page.locator('.qv-row[data-id]').evaluateAll((rs) => rs.filter((r) => r.getClientRects().length).map((r) => r.dataset.id));
const box = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height }; });
const noSideScroll = (page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

test('UI-R30 the Queue view', async (t) => {
  const daemon = await H.startDaemon({ snapshot, queue });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const desk = (hash, fn) => H.withPage(browser, daemon.base, { hash, ready: READY, viewport: DESKTOP }, fn);
  const phone = (hash, fn, ready = READY) => H.withPage(browser, daemon.base, { hash, ready, ...PHONE }, fn);

  await t.test('1400: the nav has Queue after Pipeline and it opens the view', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page, errors }) => {
      const nav = await page.locator('header nav a').evaluateAll((as) => as.filter((a) => !a.hidden).map((a) => a.textContent.trim().split(/\s/)[0]));
      assert.deepStrictEqual(nav.slice(0, 2), ['Pipeline', 'Queue']);
      await page.locator('header nav a[data-view="queue"]').click();
      await page.waitForSelector(READY);
      assert.strictEqual(await page.locator('header nav a[data-view="queue"]').getAttribute('aria-current'), 'page');
      assert.strictEqual(await page.title(), 'Queue · fanin');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: per project the running and gated tasks first, then next up in pick order with its position and reason', async () => {
    await desk('#queue', async ({ page, errors }) => {
      assert.deepStrictEqual(await page.locator('.qv-proj').evaluateAll((s) => s.map((x) => x.dataset.project)), ['p', 'q']);
      assert.deepStrictEqual(await shown(page), ['r1', 'g1', 'q2', 'q1', 'q3', 'old9', 'x1']);
      const row = (id) => page.locator('.qv-row[data-id="' + id + '"]');
      assert.strictEqual(await row('q2').locator('.qv-pos').innerText(), '#1');
      assert.strictEqual(await row('q3').locator('.qv-pos').innerText(), '#3');
      assert.match(await row('q1').locator('.qv-why').innerText(), /slot full/);
      assert.match(await row('q3').locator('.qv-why').innerText(), /needs your go/);
      assert.match(await row('x1').locator('.qv-why').innerText(), /project paused/);
      assert.match(await row('q2').innerText(), /high/);
      assert.match(await page.locator('.qv-proj[data-project="q"] .qv-ph').innerText(), /paused/);
      assert.strictEqual(await row('r1').getAttribute('data-state'), 'running');
      assert.strictEqual(await row('q1').locator('a.qv-title').getAttribute('href'), '#task/q1');
      assert.ok(await noSideScroll(page));
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('1400: waiting tasks fold under what they wait for, and fold or open all at once', async () => {
    await desk('#queue', async ({ page }) => {
      const fold = page.locator('.qv-fold[data-for="q1"]');
      assert.strictEqual(await fold.innerText(), '2 waiting behind');
      assert.strictEqual(await fold.getAttribute('aria-expanded'), 'false');
      assert.strictEqual(await page.locator('.qv-fold[data-for="r1"]').innerText(), '1 waiting behind');
      await fold.click();
      assert.strictEqual(await fold.getAttribute('aria-expanded'), 'true');
      assert.deepStrictEqual(await shown(page), ['r1', 'g1', 'q2', 'q1', 'w1', 'w2', 'q3', 'old9', 'x1']);
      const parent = await box(page, '.qv-row[data-id="q1"]');
      const kid = await box(page, '.qv-row[data-id="w1"]');
      assert.ok(kid.x > parent.x, `the waiting row is indented: ${kid.x} > ${parent.x}`);
      assert.ok(kid.y >= parent.y + parent.h - 1, 'the waiting row follows its dependency');
      assert.match(await page.locator('.qv-row[data-id="w1"] .qv-why').innerText(), /blocked by q1/);
      await page.locator('#qv-open-all').click();
      assert.deepStrictEqual(await shown(page), ['r1', 'w3', 'g1', 'q2', 'q1', 'w1', 'w2', 'q3', 'old9', 'w4', 'x1']);
      await page.locator('#qv-fold-all').click();
      assert.deepStrictEqual(await shown(page), ['r1', 'g1', 'q2', 'q1', 'q3', 'old9', 'x1']);
    });
  });

  await t.test('1400: the filters narrow the list and live in the URL', async () => {
    await desk('#queue', async ({ page }) => {
      await page.locator('#qv-state').selectOption('waiting');
      await page.waitForFunction(() => location.hash.includes('state=waiting'));
      assert.deepStrictEqual(await shown(page), ['r1', 'w3', 'q1', 'w1', 'w2', 'old9', 'w4']);
      assert.ok(await page.locator('.qv-row[data-id="q1"]').evaluate((r) => r.classList.contains('ctx')), 'the dependency is context');
      await page.locator('#qv-state').selectOption('');
      await page.locator('#qv-priority').selectOption('high');
      assert.deepStrictEqual(await shown(page), ['q2']);
      assert.deepStrictEqual(await page.locator('#qv-priority option').evaluateAll((os) => os.map((o) => o.value)), ['', 'normal', 'high']);
      await page.locator('#qv-priority').selectOption('');
      await page.locator('#qv-project').selectOption('q');
      assert.deepStrictEqual(await shown(page), ['x1']);
    });
    await desk('#queue?state=running', async ({ page }) => {
      assert.deepStrictEqual(await shown(page), ['r1', 'g1']);
      assert.strictEqual(await page.locator('#qv-state').inputValue(), 'running');
    });
  });

  await t.test('1400: search finds id and title, opens the chain and dims its context; / focuses it', async () => {
    await desk('#queue', async ({ page }) => {
      await page.locator('main').click({ position: { x: 5, y: 5 } });
      await page.keyboard.press('/');
      assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'qv-search');
      await page.keyboard.type('third');
      await page.waitForFunction(() => document.querySelectorAll('.qv-row.ctx').length > 0);
      assert.deepStrictEqual(await shown(page), ['q1', 'w2']);
      const dim = await page.locator('.qv-row[data-id="q1"]').evaluate((r) => Number(getComputedStyle(r).opacity));
      assert.ok(dim < 1, 'the context row is dimmed: ' + dim);
      assert.strictEqual(await page.locator('.qv-fold[data-for="q1"]').getAttribute('aria-expanded'), 'true');
      await page.locator('#qv-search').fill('x1');
      assert.deepStrictEqual(await shown(page), ['x1']);
      await page.locator('#qv-search').fill('nothing-like-this');
      assert.match(await page.locator('#queue').innerText(), /No queued task matches/);
    });
  });

  await t.test('1400: the Pipeline queued rail and the task page lead here', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      const link = page.locator('.lane[data-project="p"] .rail-card[data-rail="queued"] a.rail-go');
      assert.strictEqual(await link.getAttribute('href'), '#queue?project=p');
      await link.click();
      await page.waitForSelector(READY);
      assert.deepStrictEqual(await shown(page), ['r1', 'g1', 'q2', 'q1', 'q3', 'old9']);
    });
    await H.withPage(browser, daemon.base, { hash: '#task/q1', ready: '.tp-pick', viewport: DESKTOP }, async ({ page }) => {
      const pick = page.locator('.tp-pick');
      assert.strictEqual(await pick.innerText(), 'pick #2');
      assert.strictEqual(await pick.getAttribute('href'), '#queue?project=p');
    });
  });

  await t.test('390 phone: a Queue tab, filters behind a disclosure, 44 px targets, no sideways scroll', async () => {
    await phone('#queue', async ({ page, errors }) => {
      const tab = page.locator('#tabbar a[data-view="queue"]');
      assert.ok(await tab.isVisible());
      assert.strictEqual(await tab.getAttribute('aria-current'), 'page');
      assert.ok(!(await page.locator('#qv-state').isVisible()), 'the filters are folded');
      await page.locator('.qv-filters > summary').tap();
      assert.ok(await page.locator('#qv-state').isVisible());
      await page.locator('#qv-open-all').tap();
      const small = await page.evaluate((min) => [...document.querySelectorAll('.qv-row, .qv-fold, .qv-filters > summary, #qv-search, .qv-filters select, .qv-tools button, a.qv-title')]
        .filter((n) => n.getClientRects().length).map((n) => [n.id || n.className, n.getBoundingClientRect().height]).filter(([, h]) => h < min), TARGET_PX);
      assert.deepStrictEqual(small, []);
      assert.ok(await noSideScroll(page), 'no sideways page scroll');
      const out = await page.locator('.qv-row').evaluateAll((rs) => rs.filter((r) => r.getClientRects().length && r.getBoundingClientRect().right > innerWidth).map((r) => r.dataset.id));
      assert.deepStrictEqual(out, []);
      const last = await box(page, '.qv-proj:last-child');
      const bar = await box(page, '#tabbar');
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      assert.ok((await box(page, '.qv-proj:last-child')).y + last.h <= bar.y + 1, 'the last project is not under the tab bar');
      assert.deepStrictEqual(errors, []);
    });
    await phone('#projects', async ({ page }) => {
      await page.locator('.mproj[data-project="p"] .mstub[aria-expanded]').first().tap();
      assert.strictEqual(await page.locator('.mproj[data-project="p"] a.qv-link').getAttribute('href'), '#queue?project=p');
    }, '.mproj');
  });

  await t.test('UI-R14a axe-core finds no violation in the open queue, desktop and phone', async () => {
    const axe = async ({ page }) => {
      await page.locator('#qv-open-all').click();
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') });
      return page.evaluate(async () => (await window.axe.run(document, { resultTypes: ['violations'] })).violations
        .map((v) => v.id + ': ' + v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')));
    };
    assert.deepStrictEqual(await desk('#queue', axe), []);
    assert.deepStrictEqual(await phone('#queue', axe), []);
  });

  await t.test('CH-68 1400: a lanes project shows the lane of each row and the busy lane it waits on', async () => {
    daemon.state.queue = () => {
      const q = queue();
      q.projects[0].entries[2] = entry('q3', 'Asks first', 3, { lane: 'ui', wait: { ...wait('active_pr', 'lane ui busy'), text: 'waits on r1: lane ui busy' } });
      return q;
    };
    await desk('#queue', async ({ page, errors }) => {
      const row = page.locator('.qv-row[data-id="q3"]');
      assert.match(await row.locator('.qv-marks').innerText(), /lane ui/);
      assert.match(await row.locator('.qv-why').innerText(), /lane ui busy/);
      assert.strictEqual(await row.locator('.qv-why').getAttribute('title'), 'waits on r1: lane ui busy');
      assert.doesNotMatch(await page.locator('.qv-row[data-id="q1"] .qv-marks').innerText(), /lane/);
      assert.deepStrictEqual(errors, []);
    });
    daemon.state.queue = queue;
  });

  await t.test('an unreadable queue is an error with retry, never an empty list', async () => {
    daemon.state.queue = () => ({ status: 500, body: H.apiError('internal', 'fanind runs without a scheduler') });
    await desk('#queue', async ({ page }) => {
      assert.match(await page.locator('#queue .qerr').innerText(), /could not be read.*without a scheduler/);
      daemon.state.queue = queue;
      await page.locator('#queue .qv-retry').click();
      await page.waitForSelector('.qv-row[data-id="q1"]');
    });
  });
});
