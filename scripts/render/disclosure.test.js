'use strict';
// SCENARIOS UI-R51, UI-R52, UI-R53: the anchored accordion (disclosure.js) on the Projects cards and the task page
// sections, in a real browser against a stub daemon. No wall-clock wait: every step waits on the DOM or the scroll.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const PROJECTS = Array.from({ length: 12 }, (_, i) => 'p' + String(i).padStart(2, '0'));
const NO_GATE = 'p03';
const EPS = 1.5;
const CARD_HEAD_MIN = 64;
const SECTION_HEAD_MIN = 48;
const ROW_MIN = 58;
const CHIP_MIN = 44;
const GAP_MIN = 8;

// projectTasks gives every project one running, one gating (but NO_GATE) and six queued tasks.
const projectTasks = (p, extra = 0) => [
  ...Array.from({ length: 1 + extra }, (_, i) => H.task(p + '-run' + i, p, 'running', { title: 'Run ' + i + ' of ' + p, created_at: at(1 + i) })),
  ...(p === NO_GATE ? [] : [H.task(p + '-gate', p, 'gating', { title: 'Gate of ' + p, pr: 7, created_at: at(10) })]),
  ...Array.from({ length: 6 }, (_, i) => H.task(p + '-q' + i, p, 'queued', { title: 'Queued ' + i + ' of ' + p, created_at: at(20 + i) })),
];

// snapshotOf is twelve calm projects; more adds running tasks to a project, drop leaves projects out.
function snapshotOf({ more = {}, drop = [] } = {}) {
  const projects = PROJECTS.filter((p) => !drop.includes(p));
  return H.snapshotOf({
    projects,
    tasks: projects.flatMap((p) => projectTasks(p, more[p] || 0)),
    project_info: projects.map((name) => ({ name, max_parallel: 4, paused: false, color: 'teal' })),
    board: projects.map((p) => ({ ...H.emptyBoard(p), done: { count: 3, newest: [1, 2, 3].map((i) => ({ id: p + '-d' + i, title: 'Done ' + i + ' of ' + p, state: 'done', updated_at: at(-i) })) } })),
  });
}

const iso = (s) => new Date(s).toISOString();
const taskEvents = (id) => [
  { seq: 1, type: 'task_created', project: 'p00', task_id: id, run_id: '', at: iso('2026-12-05T09:00:00Z'), detail: '' },
  { seq: 2, type: 'run_started', project: 'p00', task_id: id, run_id: 'r1', at: iso('2026-12-05T10:00:00Z'), detail: 'run 1' },
];

async function stub() {
  const live = { opts: {} };
  const daemon = await H.startDaemon({ snapshot: () => snapshotOf(live.opts) });
  daemon.state.events['p00-run0'] = taskEvents('p00-run0');
  let seq = 100;
  // update changes the snapshot and pushes an event, so the page reads it again.
  const update = (opts) => { live.opts = opts; daemon.push({ seq: ++seq, type: 'task_state', task_id: 'p00-run0', project: 'p00' }); };
  return { daemon, live, update };
}

const card = (p) => `.mproj[data-project="${p}"]`;
const head = (p) => `${card(p)} .mproj-h`;
const sec = (p, s) => `${card(p)} .msec[data-sec="${s}"]`;
const secHead = (p, s) => `${sec(p, s)} .msec-h`;
const expanded = (page, sel) => page.locator(sel).getAttribute('aria-expanded');
const scrollY = (page) => page.evaluate(() => Math.round(window.scrollY));
const activeId = (page) => page.evaluate(() => document.activeElement && document.activeElement.id);
const rectOf = (page, sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, w: r.width, h: r.height }; });
const order = (page) => page.locator('.mproj').evaluateAll((ns) => ns.map((n) => n.dataset.project));
const openProjects = (browser, daemon, extra = {}) => H.openPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE, ...extra });

// scrollHeadDown puts the head of p near the bottom of the view, outside the top 40 %, and answers the scroll.
async function scrollHeadDown(page, p) {
  await page.locator(head(p)).evaluate((n) => { n.scrollIntoView({ block: 'end' }); window.scrollBy(0, 40); });
  return scrollY(page);
}

// openCard taps the head of p and waits for the context bar.
async function openCard(page, p) {
  await page.locator(head(p)).click();
  await page.locator(`${head(p)}[aria-expanded="true"]`).waitFor();
  await page.locator('.disc-bar').waitFor();
}

test('UI-R51 the anchored accordion on the Projects cards', async (t) => {
  const { daemon, live, update } = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  t.beforeEach(() => { live.opts = {}; });

  await t.test('nothing is open at first and every closed card shows its summary line', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page, errors }) => {
      const heads = await page.locator('.mproj-h').evaluateAll((ns) => ns.map((n) => n.getAttribute('aria-expanded')));
      assert.strictEqual(heads.length, PROJECTS.length);
      assert.ok(heads.every((e) => e === 'false'), 'no card is open: ' + heads);
      assert.strictEqual(await page.locator('.mproj .mrow').count(), 0, 'no row of a closed card');
      for (const s of await page.locator('.mproj .msum').allInnerTexts()) assert.match(s, /running/, 'a summary line with the counts');
      assert.strictEqual(await page.locator('.disc-bar').count(), 0, 'no context bar while nothing is open');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('opening a second card closes the first; the card opens on its first list with entries', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const [a, b] = await order(page);
      await openCard(page, a);
      assert.strictEqual(await expanded(page, secHead(a, 'running')), 'true', 'Running is the first list with entries');
      assert.strictEqual(await page.locator('.msec-h[aria-expanded="true"]').count(), 1, 'one section open');
      await page.locator(head(b)).click();
      await page.locator(`${head(b)}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await expanded(page, head(a)), 'false');
      assert.strictEqual(await page.locator('.mproj.open').count(), 1, 'one card open');
      await page.locator(secHead(b, 'waiting')).click();
      await page.locator(`${secHead(b, 'waiting')}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await expanded(page, secHead(b, 'running')), 'false', 'one section open per card');
    });
  });

  await t.test('open scrolls the head under the context bar and keeps focus on it', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[8];
      await scrollHeadDown(page, p);
      await openCard(page, p);
      const bar = await rectOf(page, '.disc-bar');
      const hdr = await rectOf(page, 'body > header');
      const h = await rectOf(page, head(p));
      assert.ok(Math.abs(bar.top - hdr.bottom) <= EPS, `the bar sticks under the header: ${bar.top} vs ${hdr.bottom}`);
      assert.ok(Math.abs(h.top - bar.bottom) <= EPS, `the head sits under the bar: ${h.top} vs ${bar.bottom}`);
      assert.strictEqual(await activeId(page), await page.locator(head(p)).getAttribute('id'), 'focus stays on the head');
      assert.match(await page.locator('.disc-bar .disc-name').innerText(), new RegExp(p));
      assert.strictEqual(await page.locator('.disc-bar .disc-pos').getAttribute('aria-live'), 'polite');
      assert.strictEqual(await page.locator('.disc-bar .disc-pos').innerText(), p + ' · Running');
    });
  });

  await t.test('a head inside the top 40 % opens without a scroll', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[0];
      await openCard(page, p);
      assert.strictEqual(await scrollY(page), 0);
    });
  });

  for (const [how, close] of [
    ['Back', (page) => page.locator('.disc-bar .disc-back').click()],
    ['Collapse', (page, p) => page.locator(`${card(p)} .disc-collapse`).click()],
    // Esc closes the innermost item first: the open section, then the card.
    ['Esc', async (page, p) => {
      await page.keyboard.press('Escape');
      await page.locator(`${card(p)} .msec-h[aria-expanded="true"]`).waitFor({ state: 'detached' });
      assert.strictEqual(await expanded(page, head(p)), 'true', 'the first Esc closes the section only');
      await page.keyboard.press('Escape');
    }],
  ]) {
    await t.test(`${how} restores the saved scroll and focuses the head with the "you were here" ring`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
        const p = (await order(page))[7];
        const saved = await scrollHeadDown(page, p);
        await openCard(page, p);
        await page.evaluate(() => window.scrollBy(0, 120));
        await close(page, p);
        await page.locator(`${head(p)}[aria-expanded="false"]`).waitFor();
        await page.waitForFunction((y) => Math.round(window.scrollY) === y, saved);
        assert.strictEqual(await activeId(page), await page.locator(head(p)).getAttribute('id'));
        assert.strictEqual(await page.locator(`${head(p)}.disc-here`).count(), 1, 'the ring marks the head');
        assert.strictEqual(await page.locator('.disc-bar').count(), 0, 'the bar goes with the open card');
        await page.locator('#live').click();
        await page.locator(`${head(p)}.disc-here`).waitFor({ state: 'detached' });
      });
    });
  }

  await t.test('a second tap on the head closes in place, without a ring', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[0];
      await openCard(page, p);
      await page.locator(head(p)).click();
      await page.locator(`${head(p)}[aria-expanded="false"]`).waitFor();
      assert.strictEqual(await scrollY(page), 0);
      assert.strictEqual(await activeId(page), await page.locator(head(p)).getAttribute('id'));
      assert.strictEqual(await page.locator('.disc-here').count(), 0);
    });
  });

  await t.test('browser back closes the open card, a second back leaves the view', async () => {
    await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
      await page.evaluate(() => { location.hash = '#projects'; });
      await page.locator('.mproj').first().waitFor();
      const p = (await order(page))[6];
      const saved = await scrollHeadDown(page, p);
      await openCard(page, p);
      await page.goBack();
      await page.locator(`${head(p)}[aria-expanded="false"]`).waitFor();
      await page.waitForFunction((y) => Math.round(window.scrollY) === y, saved);
      assert.strictEqual(await page.evaluate(() => location.hash), '#projects');
      await page.goBack();
      await page.locator('.now').waitFor();
      assert.strictEqual(await page.evaluate(() => location.hash), '#now');
    });
  });

  await t.test('a chip opens its section and carries aria-current; the position line follows', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[2];
      await openCard(page, p);
      const chips = page.locator('.disc-bar nav .disc-chip, .disc-bar .disc-chip');
      assert.deepStrictEqual((await chips.allInnerTexts()).map((s) => s.replace(/\s+/g, ' ').trim()), ['Running 1', 'In gate 1', 'Waiting 6', 'Done 3']);
      await chips.filter({ hasText: 'Waiting' }).click();
      await page.locator(`${secHead(p, 'waiting')}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await chips.filter({ hasText: 'Waiting' }).getAttribute('aria-current'), 'true');
      assert.strictEqual(await page.locator('.disc-bar .disc-chip[aria-current="true"]').count(), 1);
      assert.strictEqual(await expanded(page, secHead(p, 'running')), 'false');
      assert.strictEqual(await page.locator('.disc-bar .disc-pos').innerText(), p + ' · Waiting');
      assert.strictEqual(await page.locator(`${sec(p, 'waiting')} .mrow`).count(), 5, 'the first five waiting tasks');
      assert.strictEqual(await page.locator(`${sec(p, 'waiting')} a.qv-link`).innerText(), '1 more · Open in Queue →');
    });
  });

  await t.test('a live snapshot keeps the open card, its section, the scroll and the focus', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[3];
      await openCard(page, p);
      await page.locator('.disc-bar .disc-chip', { hasText: 'Done' }).click();
      await page.locator(`${secHead(p, 'done')}[aria-expanded="true"]`).waitFor();
      await page.locator(secHead(p, 'done')).focus();
      await page.evaluate(() => window.scrollBy(0, 30));
      const y = await scrollY(page);
      update({ more: { [p]: 2 } });
      await page.locator(secHead(p, 'running'), { hasText: '3' }).waitFor();
      assert.strictEqual(await expanded(page, head(p)), 'true');
      assert.strictEqual(await expanded(page, secHead(p, 'done')), 'true');
      assert.strictEqual(await scrollY(page), y);
      assert.strictEqual(await activeId(page), await page.locator(secHead(p, 'done')).getAttribute('id'));
    });
  });

  await t.test('a closed card whose counts changed shows the marker, which clears on open', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[5];
      assert.strictEqual(await page.locator('.disc-mark').count(), 0, 'no marker on the first look');
      update({ more: { [p]: 1 } });
      const mark = page.locator(`${card(p)} .disc-mark`);
      await mark.waitFor();
      assert.match(await mark.innerText(), /Changed/);
      assert.strictEqual(await mark.locator('i').getAttribute('aria-hidden'), 'true', 'the dot is decoration, the words are text');
      assert.strictEqual(await page.locator('.disc-mark').count(), 1, 'only the changed card');
      await openCard(page, p);
      assert.strictEqual(await page.locator(`${card(p)} .disc-mark`).count(), 0, 'opening clears it');
      await page.locator(head(p)).click();
      await page.locator(`${head(p)}[aria-expanded="false"]`).waitFor();
      assert.strictEqual(await page.locator(`${card(p)} .disc-mark`).count(), 0, 'and it stays clear after close');
    });
  });

  await t.test('an open card that vanishes from the snapshot closes and focus goes to main', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[4];
      await openCard(page, p);
      update({ drop: [p] });
      await page.locator(card(p)).waitFor({ state: 'detached' });
      assert.strictEqual(await page.locator('.disc-bar').count(), 0);
      assert.strictEqual(await page.locator('.mproj.open').count(), 0);
      assert.strictEqual(await activeId(page), 'main');
    });
  });

  await t.test('an empty section says so in one line', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      await openCard(page, NO_GATE);
      assert.match(await page.locator(secHead(NO_GATE, 'gate')).innerText(), /In gate · 0/);
      await page.locator(secHead(NO_GATE, 'gate')).click();
      await page.locator(`${secHead(NO_GATE, 'gate')}[aria-expanded="true"]`).waitFor();
      const body = page.locator(`${sec(NO_GATE, 'gate')} .msec-b`);
      assert.strictEqual(await body.locator('.mrow').count(), 0);
      assert.strictEqual((await body.innerText()).trim(), 'No PR is in the gate.');
    });
  });

  await t.test('a deep link opens the card and section it names; an unknown section opens nothing and shows no error', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects?open=p01&section=done', ready: '.mproj', ...PHONE }, async ({ page }) => {
      await page.locator(`${secHead('p01', 'done')}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await expanded(page, head('p01')), 'true');
    });
    await H.withPage(browser, daemon.base, { hash: '#projects?open=p01&section=nosuch', ready: '.mproj', ...PHONE }, async ({ page, errors }) => {
      assert.strictEqual(await page.locator('.mproj.open').count(), 0);
      assert.strictEqual(await page.locator('[role="alert"]:not(:empty), .qerr').count(), 0);
      assert.strictEqual(await page.locator('#notice').innerText().then((s) => s.trim()), '');
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('an unreadable snapshot keeps the last data marked stale, the open card, and turns its actions off (P6)', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE, clock: Date.UTC(2026, 10, 30, 11, 42) }, async ({ page }) => {
      const p = (await order(page))[1];
      await openCard(page, p);
      await page.locator(`${card(p)} .project-menu summary`).click();
      daemon.state.eventsStatus = 503;
      daemon.state.snapshotStatus = 503;
      try {
        daemon.dropStreams();
        await page.locator('#live:not(.on)').waitFor();
        await page.clock.runFor(65000);
        await page.locator('#band:not([hidden])').waitFor();
        assert.strictEqual(await expanded(page, head(p)), 'true', 'the open card stays open');
        assert.strictEqual(await page.locator('.disc-bar').count(), 1);
        const acts = page.locator(`${card(p)} [data-act]`);
        assert.ok(await acts.count() > 0, 'the card has actions');
        for (const b of await acts.all()) assert.strictEqual(await b.isDisabled(), true);
      } finally { daemon.state.eventsStatus = 200; daemon.state.snapshotStatus = 200; }
    });
  });
});

const TASK = 'p00-run0';
const taskSec = (s) => `.tp-sec[data-sec="${s}"]`;
const taskHead = (s) => `${taskSec(s)} .tp-sec-h`;

test('UI-R52 the task page sections are an anchored accordion', async (t) => {
  const { daemon } = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const openTask = (extra = {}) => H.openPage(browser, daemon.base, { hash: '#task/' + TASK, ready: '#taskpage[data-ready] .tp-sec', ...PHONE, ...extra });

  await t.test('the Now card is never folded; Activity, Checks and evidence, Task text and Details start closed', async () => {
    const { context, page, errors } = await openTask();
    try {
      assert.strictEqual(await page.locator('#taskpage .now').count(), 1, 'the Now card is shown');
      assert.strictEqual(await page.locator('#taskpage .now').evaluate((n) => !n.closest('.tp-sec')), true, 'and in no section');
      const heads = await page.locator('.tp-sec-h').evaluateAll((ns) => ns.map((n) => [n.textContent.trim().split(/\s{2,}|\n/)[0], n.getAttribute('aria-expanded'), n.parentElement.tagName]));
      assert.deepStrictEqual(heads.map((h) => h[1]), ['false', 'false', 'false', 'false']);
      assert.deepStrictEqual(heads.map((h) => h[2]), ['H3', 'H3', 'H3', 'H3']);
      assert.deepStrictEqual(await page.locator('.tp-sec').evaluateAll((ns) => ns.map((n) => n.dataset.sec)), ['activity', 'checks', 'text', 'details']);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('one section open at a time; Esc closes it and focuses its head', async () => {
    const { context, page } = await openTask();
    try {
      await page.locator(taskHead('activity')).click();
      await page.locator(`${taskHead('activity')}[aria-expanded="true"]`).waitFor();
      assert.ok(await page.locator(`${taskSec('activity')} .tp-recent li`).count() > 0, 'the open section shows its events');
      await page.locator(taskHead('text')).click();
      await page.locator(`${taskHead('text')}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await expanded(page, taskHead('activity')), 'false');
      assert.match(await page.locator(`${taskSec('text')} .tp-text`).innerText(), /do p00-run0/);
      assert.strictEqual(await page.locator('.disc-bar .disc-chip[aria-current="true"]').innerText(), 'Task text');
      await page.keyboard.press('Escape');
      await page.locator(`${taskHead('text')}[aria-expanded="false"]`).waitFor();
      assert.strictEqual(await activeId(page), await page.locator(taskHead('text')).getAttribute('id'));
    } finally { await context.close(); }
  });

  await t.test('browser back closes the open section and stays on the task', async () => {
    const { context, page } = await openTask();
    try {
      await page.locator(taskHead('details')).click();
      await page.locator(`${taskHead('details')}[aria-expanded="true"]`).waitFor();
      await page.goBack();
      await page.locator(`${taskHead('details')}[aria-expanded="false"]`).waitFor();
      assert.strictEqual(await page.evaluate(() => location.hash), '#task/' + TASK);
    } finally { await context.close(); }
  });

  await t.test('from 1100 px one section is open at a time and there is no context bar', async () => {
    const { context, page } = await openTask({ viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false });
    try {
      await page.locator(taskHead('activity')).click();
      await page.locator(`${taskHead('activity')}[aria-expanded="true"]`).waitFor();
      await page.locator(taskHead('checks')).click();
      await page.locator(`${taskHead('checks')}[aria-expanded="true"]`).waitFor();
      assert.strictEqual(await expanded(page, taskHead('activity')), 'false');
      assert.strictEqual(await page.locator('.disc-bar').count(), 0);
    } finally { await context.close(); }
  });
});

test('UI-R53 targets, width and reduced motion of the anchored accordion', async (t) => {
  const { daemon } = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('card heads 64 px, section heads 48 px, rows 58 px, chips 44 px and 8 px apart', async () => {
    await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE }, async ({ page }) => {
      const p = (await order(page))[0];
      await openCard(page, p);
      await page.locator('.disc-bar .disc-chip', { hasText: 'Waiting' }).click();
      await page.locator(`${secHead(p, 'waiting')}[aria-expanded="true"]`).waitFor();
      for (const h of await page.locator('.mproj-h').all()) assert.ok((await h.boundingBox()).height >= CARD_HEAD_MIN - EPS, 'card head');
      for (const h of await page.locator('.msec-h').all()) assert.ok((await h.boundingBox()).height >= SECTION_HEAD_MIN - EPS, 'section head');
      for (const r of await page.locator(`${sec(p, 'waiting')} .mrow`).all()) assert.ok((await r.boundingBox()).height >= ROW_MIN - EPS, 'row');
      const chips = await page.locator('.disc-bar .disc-chip, .disc-bar .disc-back').evaluateAll((ns) => ns.map((n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, h: r.height }; }));
      for (const c of chips) assert.ok(c.h >= CHIP_MIN - EPS, `chip ${c.h}`);
      for (let i = 0; i < chips.length; i++) {
        for (let j = i + 1; j < chips.length; j++) {
          const a = chips[i];
          const b = chips[j];
          const dx = Math.max(b.left - a.right, a.left - b.right);
          const dy = Math.max(b.top - a.bottom, a.top - b.bottom);
          assert.ok(Math.max(dx, dy) >= GAP_MIN - EPS, `targets ${i} and ${j} are ${Math.max(dx, dy)} px apart`);
        }
      }
    });
    await H.withPage(browser, daemon.base, { hash: '#task/' + TASK, ready: '#taskpage[data-ready] .tp-sec', ...PHONE }, async ({ page }) => {
      for (const h of await page.locator('.tp-sec-h').all()) assert.ok((await h.boundingBox()).height >= SECTION_HEAD_MIN - EPS, 'task section head');
    });
  });

  for (const width of [320, 360, 390]) {
    await t.test(`nothing scrolls sideways at ${width} px, closed and open`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE, viewport: { width, height: 780 } }, async ({ page }) => {
        const wide = () => page.evaluate(() => {
          const over = [...document.querySelectorAll('body *')].filter((n) => n.getBoundingClientRect().right > window.innerWidth + 1 && n.getClientRects().length);
          return { scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth, over: over.map((n) => n.className).slice(0, 3) };
        });
        assert.deepStrictEqual(await wide(), { scroll: 0, over: [] }, 'closed');
        await openCard(page, (await order(page))[0]);
        await page.locator('.disc-bar .disc-chip', { hasText: 'Waiting' }).click();
        assert.deepStrictEqual(await wide(), { scroll: 0, over: [] }, 'open');
      });
      await H.withPage(browser, daemon.base, { hash: '#task/' + TASK, ready: '#taskpage[data-ready] .tp-sec', ...PHONE, viewport: { width, height: 780 } }, async ({ page }) => {
        await page.locator(taskHead('activity')).click();
        await page.locator('.disc-bar').waitFor();
        assert.strictEqual(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), 0, 'task section open');
      });
    });
  }

  for (const motion of ['reduce', 'no-preference']) {
    await t.test(`prefers-reduced-motion: ${motion}`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', ...PHONE, reducedMotion: motion }, async ({ page }) => {
        await page.evaluate(() => {
          window.scrollCalls = [];
          const orig = window.scrollTo.bind(window);
          window.scrollTo = (...a) => { window.scrollCalls.push(typeof a[0] === 'object' ? a[0].behavior || 'auto' : 'auto'); orig(...a); };
        });
        const p = (await order(page))[8];
        await scrollHeadDown(page, p);
        await openCard(page, p);
        const calls = await page.evaluate(() => window.scrollCalls);
        assert.ok(calls.length > 0, 'open scrolled the head into place');
        if (motion === 'reduce') assert.ok(calls.every((b) => b !== 'smooth'), 'no smooth scroll: ' + calls);
        else assert.ok(calls.includes('smooth'), 'smooth scroll without the setting: ' + calls);
        const dur = await page.locator(`${head(p)} .chev`).evaluate((n) => getComputedStyle(n).transitionDuration);
        if (motion === 'reduce') assert.match(dur, /^0s(, 0s)*$/, 'no transition under reduced motion');
      });
    });
  }
});
