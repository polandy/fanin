'use strict';
// SCENARIOS UI-R17, UI-R19, UI-R54..UI-R57: worker decisions are read-only. The log at #decisions has no nav link, tab or
// badge; the task page holds a Decisions section; the owner's one action is Overturn, on the task only.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { viewport: { width: 1440, height: 900 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const PR_URL = 'https://forge.test/fanin/pulls/812';
const LINKS = { pr: 'https://forge.test/fanin/pulls/', commit: 'https://forge.test/fanin/commit/', branch: 'https://forge.test/fanin/tree/', run: '' };

const decision = (id, task, project, question, choice, state, extra = {}) => ({ id, task_id: task, run_id: 'r-' + task, project, question,
  options: [{ label: 'other', description: '' }, { label: choice, description: '' }], chosen: 2, why: 'because ' + id, state,
  decided_at: '2026-11-28T08:10:00Z', ...extra });
const DECISIONS = [
  decision('d-open', 'fanin-relay-7', 'fanin', 'Where does the relay keep its retry state?', 'SQLite table', 'pending', { pr: 813, decided_at: '2026-11-28T09:00:00Z' }),
  decision('d-merged', 'fanin-relay-7', 'fanin', 'Which name does the cutover flag get?', 'cutover.enabled', 'confirmed',
    { pr: 812, resolved_by: 'merge', spec_path: 'docs/dev/spec/ui.md', spec_anchor: 'decisions', decided_at: '2026-11-28T08:00:00Z' }),
  decision('d-void', 'fanin-gone-1', 'fanin', 'Keep the legacy sizes?', 'Keep them', 'void', { resolved_by: 'task_end', decided_at: '2026-11-27T10:00:00Z' }),
  decision('d-over', 'stella-cdn-1', 'Stella', 'Drop the srcset sizes?', 'Drop now', 'overturned',
    { text: 'Keep them one release', follow_up: 'stella-cdn-2', decided_at: '2026-11-26T10:00:00Z' }),
  decision('d-missing', 'fanin-blocked-3', 'fanin', 'Which retry limit?', 'five', 'pending', { pr: 820, spec_missing: true, decided_at: '2026-11-25T10:00:00Z' }),
];
const MANY = Array.from({ length: 60 }, (_, i) => decision('m' + i, 'many-' + i, 'fanin', 'Question ' + i + '?', 'choice ' + i, 'confirmed',
  { pr: 100 + i, decided_at: new Date(Date.UTC(2026, 10, 1, 0, i)).toISOString() }));

function snapshotOf(over = {}) {
  const tasks = [H.task('fanin-relay-7', 'fanin', 'gating', { title: 'relay', pr: 813, pr_url: PR_URL, forge_links: LINKS }),
    H.task('fanin-blocked-3', 'fanin', 'gating', { title: 'blocked on spec', pr: 820, gate_verdict: { gate: 'github', state: 'red', ready: false, pr: 820, head: 'abc1234def5678', summary: 'RED: review: not ready' } })];
  return H.snapshotOf({ projects: ['fanin', 'Stella'], tasks, hosts: [{ name: 'local', reachable: true, capacity: 2, used: 0 }], ...over });
}
const detailOf = (id, decisions, over = {}) => ({ task: { ...snapshotOf().tasks.find((t) => t.id === id) || H.task(id, 'fanin', 'done'), forge_links: LINKS },
  runs: [], events: [], decisions, ...over });

async function daemonWith(decisions, details = {}) {
  const daemon = await H.startDaemon({ snapshot: () => snapshotOf() });
  daemon.state.decisions = decisions;
  Object.assign(daemon.state.details, details);
  return daemon;
}
// dotsOf reads the state mark of every row on screen: its word, the dot colour and the colour the state is meant to have.
const dotsOf = (page) => page.evaluate(() => {
  const color = (v) => { const e = document.createElement('i'); e.style.color = 'var(' + v + ')'; document.body.append(e); const c = getComputedStyle(e).color; e.remove(); return c; };
  return [...document.querySelectorAll('.drow')].map((r) => ({ id: r.dataset.id, word: r.querySelector('.dstate').textContent, dot: getComputedStyle(r.querySelector('.dstate i')).backgroundColor,
    want: { 'd-open': color('--s-queued'), 'd-merged': color('--s-done'), 'd-missing': color('--warn') }[r.dataset.id] }));
});
const merged = (d) => d.filter((x) => x.task_id === 'fanin-relay-7');
const relayDetail = (over) => detailOf('fanin-relay-7', merged(DECISIONS), { decisions_summary: '2 decided · in the spec · 1 confirmed on merge #812 · 1 confirmed when PR #813 merges', ...over });

test('UI-R19 no Decisions nav link, tab or badge; the log hangs off the ⋯ menu', async (t) => {
  const daemon = await daemonWith(DECISIONS);
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  await t.test('1440x900: the nav has no Decisions link or badge, the menu link opens the log', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', ...DESKTOP }, async ({ page }) => {
      assert.strictEqual(await page.locator('#nav-decisions, #tab-decisions').count(), 0);
      assert.deepStrictEqual((await page.locator('header nav a').allInnerTexts()).map((s) => s.replace(/\s+/g, ' ')), ['Pipeline', 'Queue', 'Stats', 'Hosts', 'Needs you 0']);
      assert.strictEqual(await page.locator('[aria-label^="Decisions,"]').count(), 0);
      await page.locator('#decisions-link').click();
      await page.waitForSelector('#dlog-body .drow');
      assert.strictEqual(new URL(page.url()).hash, '#decisions');
    });
  });
  await t.test('390x844: the tab bar has Now, Projects, Queue, Hosts; the ⋯ menu holds Decisions log', async () => {
    await H.withPage(browser, daemon.base, { hash: '#now', ready: '.now', ...PHONE }, async ({ page }) => {
      assert.deepStrictEqual((await page.locator('.tabbar a').allInnerTexts()).map((s) => s.replace(/\s+/g, ' ').trim()), ['Now 0 need you', 'Projects', 'Queue', 'Hosts']);
      assert.strictEqual(await page.locator('.badge[aria-hidden="true"]').count(), 0);
      await page.locator('#more').click();
      await page.locator('#decisions-link').click();
      await page.waitForSelector('#dlog-body .drow');
      assert.match(await page.locator('#main h2').innerText(), /^Decisions log$/);
    });
  });
});

test('UI-R17 the Decisions log is read-only: filters, search, status line, rows, Show more', async (t) => {
  const daemon = await daemonWith([...DECISIONS, ...MANY]);
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const ready = { hash: '#decisions', ready: '#dlog-body .drow' };
  await t.test('1440x900: title, line, groups, status and one row per decision with its state word and Open', async () => {
    await H.withPage(browser, daemon.base, { ...ready, ...DESKTOP }, async ({ page }) => {
      assert.strictEqual((await page.locator('#main h2').innerText()).trim(), 'Decisions log');
      assert.match(await page.locator('#main > p.muted').first().innerText(), /^What workers decided, as written into the specs\. Read-only: to overturn one, open its task\.$/);
      assert.deepStrictEqual(await page.locator('.dgroup[aria-label="Project"] .dchip').allInnerTexts(), ['All', 'fanin', 'Stella']);
      assert.deepStrictEqual(await page.locator('.dgroup[aria-label="State"] .dchip').allInnerTexts(), ['All', 'confirmed', 'pending', 'void', 'overturned']);
      assert.strictEqual(await page.locator('.dgroup[aria-label="State"] .dchip[aria-pressed="true"]').innerText(), 'All');
      assert.strictEqual(await page.locator('#dlog-status').getAttribute('role'), 'status');
      assert.strictEqual((await page.locator('#dlog-status').innerText()).trim(), '50 of 65 decisions · newest first');
      assert.strictEqual(await page.locator('#dlog-body .drow').count(), 50);
      assert.strictEqual(await page.locator('#main .drow button').count(), 0);
      const row = page.locator('.drow[data-id="d-open"]');
      assert.match(await row.innerText(), /fanin-relay-7[\s\S]*Where does the relay keep its retry state\?[\s\S]*→ SQLite table[\s\S]*goes in with PR #813 · confirmed when it merges/);
      assert.strictEqual(await row.locator('.dopen').getAttribute('href'), '#task/fanin-relay-7?section=decisions');
    });
  });
  await t.test('1440x900: each state word has its colour, and no amber but the warn one', async () => {
    await H.withPage(browser, daemon.base, { hash: '#decisions?project=Stella', ready: '#dlog-body .drow', ...DESKTOP }, async ({ page }) => {
      assert.strictEqual(await page.locator('.dgroup[aria-label="Project"] .dchip[aria-pressed="true"]').innerText(), 'Stella');
      await page.locator('.dgroup[aria-label="Project"] .dchip', { hasText: 'All' }).click();
      await page.locator('#dlog-search').fill('fanin-relay-7');
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 2);
      const first = await dotsOf(page);
      await page.locator('#dlog-search').fill('fanin-blocked-3');
      await page.waitForFunction(() => document.querySelector('#dlog-body .drow')?.dataset.id === 'd-missing');
      const dots = [...first, ...await dotsOf(page)];
      assert.deepStrictEqual(dots.map((d) => d.dot === d.want), [true, true, true], JSON.stringify(dots));
      assert.deepStrictEqual(dots.map((d) => d.word).sort(), ['Not in the spec yet: the review blocks PR #820 until it is', 'confirmed on merge', 'goes in with PR #813 · confirmed when it merges']);
    });
  });
  await t.test('filters narrow the rows and the status line, Clear filters returns', async () => {
    await H.withPage(browser, daemon.base, { ...ready, ...DESKTOP }, async ({ page }) => {
      await page.locator('.dgroup[aria-label="State"] .dchip', { hasText: 'void' }).click();
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 1);
      assert.strictEqual((await page.locator('#dlog-status').innerText()).trim(), '1 of 1 decisions · newest first');
      assert.strictEqual(await page.locator('.dgroup[aria-label="State"] .dchip[aria-pressed="true"]').innerText(), 'void');
      await page.locator('.dgroup[aria-label="Project"] .dchip', { hasText: 'Stella' }).click();
      await page.waitForSelector('#dlog-body .dclear');
      assert.match(await page.locator('#dlog-body').innerText(), /^No decisions match project Stella, state void\./);
      await page.locator('.dclear').click();
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 50);
    });
  });
  await t.test('search finds a choice and a task id; Show more adds the next page', async () => {
    await H.withPage(browser, daemon.base, { ...ready, ...DESKTOP }, async ({ page }) => {
      await page.locator('#dlog-search').fill('cutover.enabled');
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 1);
      await page.locator('#dlog-search').fill('stella-cdn');
      await page.waitForFunction(() => document.querySelector('#dlog-body .drow')?.dataset.id === 'd-over');
      await page.locator('#dlog-search').fill('');
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 50);
      await page.locator('.dmore').click();
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 65);
      assert.strictEqual((await page.locator('#dlog-status').innerText()).trim(), '65 of 65 decisions · newest first');
      assert.strictEqual(await page.locator('.dmore').count(), 0);
    });
  });
  await t.test('Open lands on the task with the Decisions section open', async () => {
    daemon.state.details['fanin-relay-7'] = relayDetail();
    await H.withPage(browser, daemon.base, { hash: '#decisions?project=fanin&x', ready: '#dlog-body .drow', ...DESKTOP }, async ({ page }) => {
      await page.locator('#dlog-search').fill('retry state');
      await page.waitForFunction(() => document.querySelectorAll('#dlog-body .drow').length === 1);
      await page.locator('.drow .dopen').click();
      await page.waitForSelector('#taskpage .tp-sec[data-sec="decisions"].open');
      assert.strictEqual(await page.locator('#dh-task_fanin-relay-7-decisions').getAttribute('aria-expanded'), 'true');
    });
  });
  await t.test('390x844 and 1440: every control is 44 px on a phone, nothing scrolls sideways at 320, 390, 1194 and 1440', async () => {
    await H.withPage(browser, daemon.base, { ...ready, ...PHONE }, async ({ page }) => {
      const low = await page.locator('#main').evaluate((m) => [...m.querySelectorAll('a, button, input')]
        .map((e) => [e.textContent.trim() || e.name, Math.round(e.getBoundingClientRect().height)]).filter(([, h]) => h < 44));
      assert.deepStrictEqual(low, []);
    });
    for (const width of [320, 390, 1194, 1440]) {
      await H.withPage(browser, daemon.base, { ...ready, viewport: { width, height: 800 } }, async ({ page }) => {
        const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        assert.ok(wide <= 0, `scrolls ${wide} px sideways at ${width}`);
      });
    }
  });
});

test('UI-R17 an unreadable log is an error with Retry and stale rows, never "No decisions"', async (t) => {
  const daemon = await daemonWith(DECISIONS);
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  await H.withPage(browser, daemon.base, { hash: '#decisions', ready: '#dlog-body .drow', ...DESKTOP }, async ({ page }) => {
    daemon.state.decisionsAnswer = () => ({ status: 500, body: H.apiError('internal', 'store unreadable') });
    await page.locator('.dgroup[aria-label="State"] .dchip', { hasText: 'confirmed' }).click();
    await page.waitForSelector('#dlog-body [role="alert"]');
    assert.match(await page.locator('#dlog-body [role="alert"]').innerText(), /The decisions could not be read: 500/);
    assert.strictEqual(await page.locator('#dlog-body .dlist.stale').count(), 1);
    assert.doesNotMatch(await page.locator('#dlog-body').innerText(), /No decisions/);
    daemon.state.decisionsAnswer = null;
    await page.locator('.dretry').click();
    await page.waitForFunction(() => !document.querySelector('#dlog-body [role="alert"]'));
    assert.strictEqual(await page.locator('#dlog-body .dlist.stale').count(), 0);
  });
});

test('UI-R54 the task page holds a Decisions section: closed with its summary, opens, state words, spec link', async (t) => {
  const daemon = await daemonWith(DECISIONS, {
    'fanin-relay-7': relayDetail(),
    'fanin-gone-1': detailOf('fanin-gone-1', [DECISIONS[2]], { decisions_summary: '1 decided · void' }),
    'stella-cdn-1': detailOf('stella-cdn-1', [DECISIONS[3]], { decisions_summary: '1 decided · overturned' }),
    plain: detailOf('plain', undefined),
    'fanin-blocked-3': detailOf('fanin-blocked-3', [DECISIONS[4]], { decisions_summary: '1 decided · not in the spec yet' }),
  });
  delete daemon.state.details.plain.decisions;
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const [name, view] of [['1440', DESKTOP], ['390', PHONE]]) {
    await t.test(`${name}: first after the Now box, closed with the API's summary, opens with aria-expanded and aria-controls`, async () => {
      await H.withPage(browser, daemon.base, { hash: '#task/fanin-relay-7', ready: '#taskpage[data-ready]', ...view }, async ({ page }) => {
        const head = page.locator('#taskpage .tp-sec[data-sec="decisions"] .tp-sec-h');
        assert.strictEqual(await page.locator('#taskpage .tp-sec').first().getAttribute('data-sec'), 'decisions');
        assert.match(await head.innerText(), /^Decisions \(2\)\s*2 decided · in the spec · 1 confirmed on merge #812/);
        assert.strictEqual(await head.getAttribute('aria-expanded'), 'false');
        const body = await head.getAttribute('aria-controls');
        await head.click();
        assert.strictEqual(await head.getAttribute('aria-expanded'), 'true');
        assert.strictEqual(await page.locator('#' + body).isVisible(), true);
        const text = await page.locator('#' + body).innerText();
        assert.match(text, /Which name does the cutover flag get\?[\s\S]*Decided: cutover\.enabled[\s\S]*Why: because d-merged[\s\S]*confirmed on merge[\s\S]*In spec: docs\/dev\/spec\/ui\.md · decisions/);
        assert.match(text, /goes in with PR #813 · confirmed when it merges[\s\S]*In spec · PR #813/);
        assert.strictEqual(await page.locator('#' + body + ' a:has-text("docs/dev/spec/ui.md")').getAttribute('href'), 'https://forge.test/fanin/tree/HEAD/docs/dev/spec/ui.md#decisions');
        assert.strictEqual(await page.locator('#' + body + ' a:has-text("PR #813")').getAttribute('href'), PR_URL + '/files');
        assert.strictEqual(await page.locator('#' + body + ' .dall').getAttribute('href'), '#decisions?project=fanin');
        assert.strictEqual(await page.locator('#' + body + ' .dall').innerText(), 'All decisions in fanin →');
        assert.strictEqual(await page.locator('#' + body + ' .dq').first().evaluate((n) => getComputedStyle(n).fontWeight), '600');
      });
    });
  }
  await t.test('void, overturned and not-in-spec words; no Overturn on void or overturned', async () => {
    for (const [id, want, over] of [['fanin-gone-1', 'void · the task ended without a merge', 0], ['stella-cdn-1', 'overturned · follow-up stella-cdn-2', 0],
      ['fanin-blocked-3', 'Not in the spec yet: the review blocks PR #820 until it is', 1]]) {
      await H.withPage(browser, daemon.base, { hash: '#task/' + id + '?section=decisions', ready: '#taskpage .tp-sec.open', ...DESKTOP }, async ({ page }) => {
        const body = page.locator('#taskpage .tp-sec.open .tp-sec-b');
        assert.match(await body.innerText(), new RegExp(want.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        assert.strictEqual(await body.locator('[data-overturn]').count(), over);
      });
    }
    await H.withPage(browser, daemon.base, { hash: '#task/stella-cdn-1?section=decisions', ready: '#taskpage .tp-sec.open', ...DESKTOP }, async ({ page }) => {
      assert.match(await page.locator('.dcorr').innerText(), /^Your correction: Keep them one release/);
      assert.strictEqual(await page.locator('.dtask a:has-text("stella-cdn-2")').getAttribute('href'), '#task/stella-cdn-2');
    });
  });
  await t.test('a task read without decisions[] has no section and Details says "Decisions: none"', async () => {
    await H.withPage(browser, daemon.base, { hash: '#task/plain', ready: '#taskpage[data-ready]', ...DESKTOP }, async ({ page }) => {
      assert.strictEqual(await page.locator('#taskpage .tp-sec[data-sec="decisions"]').count(), 0);
      assert.strictEqual(await page.locator('#taskpage .qerr').count(), 0);
      await page.locator('#taskpage .tp-sec[data-sec="details"] .tp-sec-h').click();
      assert.match(await page.locator('#taskpage .tp-sec.open').innerText(), /Decisions: none/);
    });
  });
  await t.test('a gating task the review holds for the spec shows its attention in Now and stays out of Needs you', async () => {
    await H.withPage(browser, daemon.base, { hash: '#task/fanin-blocked-3', ready: '#taskpage[data-ready]', ...DESKTOP }, async ({ page }) => {
      assert.match(await page.locator('#taskpage .now').innerText(), /Review not ready|review/i);
      assert.strictEqual(await page.locator('#needs-btn .badge').innerText(), '0');
    });
  });
});

test('UI-R55 Overturn on the task: form, confirm card, the request, the notice and the failure paths', async (t) => {
  const daemon = await daemonWith(DECISIONS, { 'fanin-relay-7': relayDetail() });
  daemon.state.command = (e) => {
    if (e.url === '/api/v1/decisions/d-merged/overturn') return { status: 200, body: { status: 'ok', detail: 'overturned: follow-up task fanin-relay-9' } };
    if (e.url === '/api/v1/decisions/d-open/overturn') return { status: 200, body: { status: 'ok', detail: 'overturned: correction sent to the running worker' } };
    return null;
  };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (view) => { daemon.state.details['fanin-relay-7'] = relayDetail(); return { hash: '#task/fanin-relay-7?section=decisions', ready: '#taskpage .tp-sec.open .dtask', ...view }; };
  const card = (page, id) => page.locator('.dtask[data-decision="' + id + '"]');
  await t.test('merged: form, disabled Next with its reason, confirm card, POST body, notice, correction and follow-up link', async () => {
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const c = card(page, 'd-merged');
      assert.strictEqual(await c.locator('[data-overturn]').innerText(), 'Overturn…');
      await c.locator('[data-overturn]').click();
      assert.strictEqual(await page.evaluate(() => document.activeElement.name), 'text');
      assert.match(await c.innerText(), /What should it be instead\?[\s\S]*Queues a follow-up task in fanin that changes this decision\./);
      assert.strictEqual(await c.locator('.dov-next').isDisabled(), true);
      assert.match(await c.locator('.dov-need').innerText(), /^Write the correction first\.$/);
      await c.locator('.dov-cancel').click();
      assert.strictEqual(await page.evaluate(() => document.activeElement.dataset.overturn), 'd-merged');
      await c.locator('[data-overturn]').click();
      await c.locator('textarea').fill('use cutover.on');
      assert.strictEqual(await c.locator('.dov-next').isDisabled(), false);
      await c.locator('.dov-next').click();
      assert.match(await c.locator('.dov-card').innerText(), /^confirm[\s\S]*Overturn this decision and queue a follow-up task in fanin\?[\s\S]*Follow-up task[\s\S]*Correction: use cutover\.on/i);
      assert.strictEqual(Math.round((await c.locator('.dov-go').boundingBox()).height) >= 52, true);
      await c.locator('.dov-back').click();
      assert.strictEqual(await c.locator('textarea').inputValue(), 'use cutover.on');
      await c.locator('.dov-next').click();
      daemon.state.details['fanin-relay-7'] = relayDetail({ decisions: merged(DECISIONS).map((d) => (d.id === 'd-merged'
        ? { ...d, state: 'overturned', text: 'use cutover.on', follow_up: 'fanin-relay-9' } : d)) });
      assert.strictEqual(await c.locator('.dov-go').innerText(), 'Overturn and queue task');
      await c.locator('.dov-go').click();
      await page.waitForSelector('#done:not([hidden])');
      assert.strictEqual((await page.locator('#done').innerText()).trim(), 'Overturned: follow-up fanin-relay-9 queued in fanin.');
      assert.deepStrictEqual(daemon.posts.filter((p) => p.url.endsWith('/overturn')).map((p) => [p.url, p.body]), [['/api/v1/decisions/d-merged/overturn', { text: 'use cutover.on' }]]);
      await page.waitForFunction(() => document.querySelector('.dcorr'));
      assert.match(await card(page, 'd-merged').innerText(), /Your correction: use cutover\.on/);
      assert.strictEqual(await card(page, 'd-merged').locator('[data-overturn]').count(), 0);
      assert.strictEqual(await card(page, 'd-merged').locator('a:has-text("fanin-relay-9")').getAttribute('href'), '#task/fanin-relay-9');
    });
  });
  await t.test('pending: the card tells the worker, notice names the PR', async () => {
    daemon.posts.length = 0;
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const c = card(page, 'd-open');
      await c.locator('[data-overturn]').click();
      await c.locator('textarea').fill('a json file');
      assert.match(await c.innerText(), /Tells the worker to change it on PR #813 before it merges\./);
      await c.locator('.dov-next').click();
      assert.match(await c.locator('.dov-card').innerText(), /tell the worker on PR #813\?[\s\S]*Message to the worker/);
      await c.locator('.dov-go').click();
      await page.waitForSelector('#done:not([hidden])');
      assert.strictEqual((await page.locator('#done').innerText()).trim(), 'Overturned: the correction went to the worker on PR #813.');
    });
  });
  await t.test('a 409 shows the API message as "Not done: …" and keeps the text', async () => {
    const was = daemon.state.command;
    daemon.state.command = () => ({ status: 409, body: H.apiError('conflict', 'decision "d-merged" is overturned already') });
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const c = card(page, 'd-merged');
      await c.locator('[data-overturn]').click();
      await c.locator('textarea').fill('keep my words');
      await c.locator('.dov-next').click();
      await c.locator('.dov-go').click();
      await page.waitForSelector('.dov-card [role="alert"]');
      assert.match(await c.locator('.dov-card [role="alert"]').innerText(), /^Not done: decision "d-merged" is overturned already/);
      assert.strictEqual(await c.locator('.dov-go').isDisabled(), false);
      await c.locator('.dov-back').click();
      assert.strictEqual(await c.locator('textarea').inputValue(), 'keep my words');
    });
    daemon.state.command = was;
  });
  await t.test('a 401 opens the Unlock dialog and sends again after unlock', async () => {
    let locked = true;
    const was = daemon.state.command;
    daemon.state.command = (e) => {
      if (e.url === '/api/v1/confirmations/session') { locked = false; return { status: 200, body: { status: 'ok' } }; }
      if (locked) return { status: 401, body: H.apiError('unauthorized', 'unlock') };
      return was(e);
    };
    daemon.posts.length = 0;
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const c = card(page, 'd-merged');
      await c.locator('[data-overturn]').click();
      await c.locator('textarea').fill('later');
      await c.locator('.dov-next').click();
      await c.locator('.dov-go').click();
      await page.waitForSelector('dialog.unlock[open]');
      await page.locator('dialog.unlock input').fill('tok');
      await page.locator('.unlock-go').click();
      await page.waitForSelector('#done:not([hidden])');
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/decisions/d-merged/overturn', '/api/v1/confirmations/session', '/api/v1/decisions/d-merged/overturn']);
    });
    daemon.state.command = was;
  });
  await t.test('a network error keeps the draft and turns the button back on; the draft survives a live update', async () => {
    await H.withPage(browser, daemon.base, open(DESKTOP), async ({ page }) => {
      const c = card(page, 'd-merged');
      await c.locator('[data-overturn]').click();
      await c.locator('textarea').fill('half typed');
      daemon.state.snapshot = () => snapshotOf({ version: 'newer' });
      const read = page.waitForResponse((r) => r.url().endsWith('/api/v1/snapshot'));
      await page.evaluate(() => window.dispatchEvent(new Event('online')));
      await read;
      assert.strictEqual(await c.locator('textarea').inputValue(), 'half typed');
      await c.locator('.dov-next').click();
      await page.route('**/api/v1/decisions/d-merged/overturn', (r) => r.abort());
      await c.locator('.dov-go').click();
      await page.waitForSelector('.dov-card [role="alert"]');
      assert.match(await c.locator('.dov-card [role="alert"]').innerText(), /unreachable/);
      assert.strictEqual(await c.locator('.dov-go').isDisabled(), false);
      await c.locator('.dov-back').click();
      assert.strictEqual(await c.locator('textarea').inputValue(), 'half typed');
      daemon.state.snapshot = () => snapshotOf();
    });
  });
  await t.test('390x844: Overturn, Next, Back, Cancel and the send are at least 44 px; nothing scrolls sideways', async () => {
    await H.withPage(browser, daemon.base, open(PHONE), async ({ page }) => {
      const c = card(page, 'd-merged');
      const tall = (sel) => c.locator(sel).evaluate((n) => Math.round(n.getBoundingClientRect().height));
      assert.ok(await tall('[data-overturn]') >= 44);
      await c.locator('[data-overturn]').click();
      assert.ok(await tall('.dov-cancel') >= 44 && await tall('.dov-next') >= 44);
      await c.locator('textarea').fill('x');
      await c.locator('.dov-next').click();
      assert.ok(await tall('.dov-back') >= 44 && await tall('.dov-go') >= 52);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth) <= 0);
    });
  });
});
