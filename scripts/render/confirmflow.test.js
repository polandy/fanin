'use strict';
// SCENARIOS UI-R42, UI-R43: a pending go or cancel confirmation is an owner item of the web UI (Needs you count and
// tile, the review between go PRs and holds, the "asks you" pill, the card on the task page and in the drawer) with
// Approve and Deny (UI-T1: the card names action, task, effect and a ticking countdown), in a real browser at 1440x900 and 390x844 against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { width: 1440, height: 900 };
const PHONE = { width: 390, height: 844 };
const TOKEN = 'confirm-secret-typed';
const SESSION = '/api/v1/confirmations/session';
const APPROVE = '/api/v1/confirmations/cf-1/approve';
const inMin = (n) => new Date(Date.now() + n * 60000).toISOString();

// fixture: c1 gating with a pending cancel that four open tasks wait on, a question, a go PR and a hold.
function fixture(state) {
  const tasks = [
    H.task('a-q', 'p', 'needs_owner', { created_at: H.at(1) }),
    H.task('g1', 'p', 'gating', { pr: 61, created_at: H.at(2), gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 61, head: 'abc1234', summary: 'CI green' } }),
    H.task('c1', 'p', 'gating', { pr: 70, created_at: H.at(3) }),
    H.task('w1', 'p', 'queued', { after: ['c1'], created_at: H.at(4) }),
    H.task('w2', 'p', 'queued', { after: ['w1'], created_at: H.at(5) }),
    H.task('w3', 'p', 'queued', { after: ['c1'], created_at: H.at(6) }),
    H.task('w4', 'p', 'queued', { after: ['w3'], created_at: H.at(7) }),
    H.task('r1', 'p', 'running', { created_at: H.at(8) }),
  ];
  return H.snapshotOf({
    tasks: tasks.concat(state.extra || []),
    questions: [H.question('q1', 'a-q', { question: 'Which table?', asked_at: H.at(1) })],
    holds: [{ id: 'h1', project: 'p', kind: 'merge', reason: 'hook broke', since: H.at(0) }],
    confirmations: state.confirmations,
  });
}

const cancelC1 = () => ({ id: 'cf-1', action: 'cancel', task: 'c1', expires_at: inMin(12) });

// setup serves fixture(state) and answers each command with answer(entry, state), else 200.
async function setup(t, viewport, hash, { answer = null, confirmations = [cancelC1()], extra = [], ctx = {} } = {}) {
  const state = { confirmations, extra };
  const daemon = await H.startDaemon({ snapshot: () => fixture(state), command: answer ? (e) => answer(e, state) : null });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const ready = hash.startsWith('#task') ? '#taskpage[data-ready]' : '#main > *';
  const opened = await H.openPage(browser, daemon.base, { hash, ready, viewport, ...ctx });
  return { daemon, state, ...opened };
}

const urls = (daemon) => daemon.posts.map((p) => p.url);

test('UI-R42 at 1440x900 the confirmation counts in Needs you and is a review item after the go PR and before the hold', async (t) => {
  const { page, context, errors } = await setup(t, DESKTOP, '#pipeline');
  try {
    await page.waitForSelector('#pipe[data-ready]');
    assert.strictEqual(await page.locator('#needs-btn .count').innerText(), '4');
    await H.openNeeds(page);
    const kinds = [];
    for (let i = 0; i < 4; i++) {
      kinds.push(await page.locator('#review .rcard .rmeta .pill').innerText());
      await page.locator('#review .rnext').click();
    }
    assert.deepStrictEqual(kinds, ['Question', 'Ready for go', 'Approval', 'Hold']);
    await page.locator('#review .rprev').click();
    await page.locator('#review .rprev').click();
    const card = page.locator('#review .rcard');
    assert.match(await card.innerText(), /Cancel c1\?[\s\S]*Cancelled alone\. The 4 tasks that wait for it stay in the queue\./);
    const approve = page.locator('#review .rmain button.cf-approve');
    const deny = page.locator('#review .rmain button.cf-deny');
    assert.match(await approve.innerText(), /^Approve/);
    assert.match(await deny.innerText(), /^Deny/);
    assert.strictEqual(await approve.getAttribute('data-n'), '1');
    assert.strictEqual(await deny.getAttribute('data-n'), '2');
    assert.strictEqual(await page.locator('nav a[href="#confirmations"], #confirmations').count(), 0, 'no own view or nav entry');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R42 key 1 approves: the request carries no Authorization header', async (t) => {
  const { daemon, state, page, context, errors } = await setup(t, DESKTOP, '#pipeline', {
    answer: (e, s) => { if (e.url === APPROVE) s.confirmations = []; return null; },
  });
  try {
    await page.waitForSelector('#pipe[data-ready]');
    await H.reviewTo(page, 'Cancel c1?');
    daemon.posts.length = 0;
    const sent = page.waitForResponse((r) => r.url().endsWith('/approve'));
    await page.keyboard.press('1');
    await sent;
    assert.deepStrictEqual(urls(daemon), [APPROVE]);
    assert.strictEqual(daemon.posts[0].auth, '');
    assert.deepStrictEqual(state.confirmations, []);
    await page.waitForFunction(() => document.querySelector('#needs-btn .count').textContent === '3');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R42 a 401 opens Unlock approvals; the token goes once to the session route and the approval is sent again', async (t) => {
  let unlocked = false;
  const { daemon, page, context, errors } = await setup(t, DESKTOP, '#task/c1', {
    answer: (e) => {
      if (e.url === SESSION) { unlocked = e.body && e.body.token === TOKEN; return unlocked ? null : { status: 401, body: H.apiError('unauthorized', 'that is not the confirm token') }; }
      if (e.url === APPROVE && !unlocked) return { status: 401, body: H.apiError('unauthorized', 'approving or denying needs the confirm token') };
      return null;
    },
  });
  try {
    const card = page.locator('#taskpage .cf-card');
    await card.waitFor();
    daemon.posts.length = 0;
    await card.locator('button.cf-approve').click();
    const dlg = page.locator('dialog.unlock');
    await dlg.waitFor();
    await dlg.locator('input[type="password"]').fill(TOKEN);
    const retried = page.waitForResponse((r) => r.url().endsWith('/approve') && r.status() === 200);
    await dlg.locator('button.unlock-go').click();
    await retried;
    assert.deepStrictEqual(daemon.posts.map((p) => ({ url: p.url, body: p.body })),
      [{ url: APPROVE, body: {} }, { url: SESSION, body: { token: TOKEN } }, { url: APPROVE, body: {} }]);
    assert.ok(daemon.posts.every((p) => p.auth === ''));
    const stored = await page.evaluate(() => JSON.stringify({ ...sessionStorage }) + JSON.stringify({ ...localStorage }) + location.href);
    assert.ok(!stored.includes(TOKEN), 'the token is never stored or put in the URL');
    await page.waitForSelector('dialog.unlock', { state: 'detached' });
    assert.deepStrictEqual(errors.filter((e) => !/401/.test(e)), []);
  } finally { await context.close(); }
});

test('UI-R42 approving one that is no longer pending shows the API message in the notice', async (t) => {
  const { page, context } = await setup(t, DESKTOP, '#task/c1', {
    answer: (e) => (e.url === APPROVE ? { status: 409, body: H.apiError('conflict', 'confirmation cf-1 is no longer pending (expired)') } : null),
  });
  try {
    await page.locator('#taskpage .cf-card button.cf-approve').click();
    await page.waitForSelector('#notice:not([hidden])');
    assert.match(await page.locator('#notice').innerText(), /no longer pending \(expired\)/);
  } finally { await context.close(); }
});

test('UI-R42 the task shows asks you in the Needs you band, and the drawer and task page show the card at the top', async (t) => {
  const { page, context, errors } = await setup(t, DESKTOP, '#pipeline');
  try {
    await page.waitForSelector('#pipe[data-ready]');
    const node = page.locator('.band-cards .node[data-id="c1"]');
    assert.strictEqual(await node.locator('.pill').innerText(), 'asks you');
    await node.click();
    const body = page.locator('#drawer .body');
    await body.locator('.cf-card').waitFor();
    assert.strictEqual(await body.evaluate((b) => b.firstElementChild.classList.contains('cf-card')), true);
    assert.match(await body.locator('.cf-card').innerText(), /Cancel c1\?[\s\S]*Cancelled alone\. The 4 tasks that wait for it stay in the queue\.[\s\S]*Approve[\s\S]*Deny/);
    await page.goto(page.url().replace(/#.*$/, '#task/c1'));
    await page.waitForSelector('#taskpage[data-ready] .cf-card');
    const order = await page.evaluate(() => [...document.querySelectorAll('#taskpage .cf-card, #taskpage .now')].map((n) => n.className));
    assert.match(order[0], /cf-card/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R42 at 390x844 the Needs you tile counts it and the review buttons are 52 px on touch', async (t) => {
  const { page, context, errors } = await setup(t, PHONE, '#now', { ctx: { hasTouch: true, isMobile: true } });
  try {
    await page.waitForSelector('.now-tile[data-section="needs"]');
    assert.match(await page.locator('.now-tile[data-section="needs"]').innerText(), /^4\s*Needs you/);
    await page.goto(page.url().replace(/#.*$/, '#needs'));
    await page.locator('#review .rcard').waitFor();
    const card = page.locator('#review .rcard');
    for (let i = 0; i < 8 && !(await card.innerText()).includes('Cancel c1?'); i++) await page.locator('#review .rnext').click();
    for (const sel of ['button.cf-approve', 'button.cf-deny']) {
      const box = await page.locator('#review ' + sel).boundingBox();
      assert.ok(box && box.height >= 52, sel + ' height ' + (box && box.height));
    }
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth));
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 an expired confirmation draws no Approve button (UT-4)', async (t) => {
  // The page clock is behind: only the status says the row expired.
  const expired = { id: 'cf-0', action: 'go', task: 'r1', expires_at: inMin(5), status: 'expired' };
  const { page, context, errors } = await setup(t, DESKTOP, '#task/c1', { confirmations: [{ ...cancelC1(), status: 'pending' }, expired] });
  try {
    await page.waitForSelector('#taskpage[data-ready] .cf-card button.cf-approve');
    await page.goto(page.url().replace(/#.*$/, '#task/r1'));
    await page.waitForFunction(() => document.querySelector('#taskpage[data-ready]') && document.querySelector('#taskpage').innerText.includes('r1'));
    assert.strictEqual(await page.locator('#taskpage .cf-card, #taskpage button.cf-approve').count(), 0);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R42 the review walks pending confirmations oldest first as the snapshot lists them', async (t) => {
  const older = { ...cancelC1(), expires_at: inMin(5), status: 'pending' };
  const newer = { id: 'cf-2', action: 'go', task: 'r1', expires_at: inMin(12), status: 'pending' };
  const { page, context, errors } = await setup(t, DESKTOP, '#pipeline', { confirmations: [older, newer] });
  try {
    await page.waitForSelector('#pipe[data-ready]');
    await H.openNeeds(page);
    const seen = [];
    for (let i = 0; i < 5; i++) {
      const found = /Cancel task c1|Go for task r1/.exec(await page.locator('#review .rcard').innerText());
      if (found) seen.push(found[0]);
      if (i < 4) await page.locator('#review .rnext').click();
    }
    assert.deepStrictEqual(seen, ['Cancel task c1', 'Go for task r1']);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R43 Go on the task page requests the go and the card with Approve and Deny appears', async (t) => {
  const { daemon, page, context, errors } = await setup(t, DESKTOP, '#task/g1', {
    confirmations: [],
    answer: (e, s) => {
      if (e.url !== '/api/v1/tasks/g1/go') return null;
      const c = { id: 'cf-2', action: 'go', task: 'g1', expires_at: inMin(15) };
      s.confirmations = [c];
      return { status: 202, body: c };
    },
  });
  try {
    const go = page.locator('#taskpage .now .acts button.go');
    await go.click();
    await go.click();
    await page.waitForSelector('#taskpage .cf-card');
    assert.deepStrictEqual(urls(daemon), ['/api/v1/tasks/g1/go']);
    assert.match(await page.locator('#taskpage .cf-card').innerText(), /Merge p #61\?[\s\S]*Approve[\s\S]*Deny/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-R43 Cancel task in the drawer of a running task requests the cancel and shows the card', async (t) => {
  const { daemon, page, context, errors } = await setup(t, DESKTOP, '#pipeline', {
    confirmations: [],
    answer: (e, s) => {
      if (e.url !== '/api/v1/tasks/r1/cancel') return null;
      const c = { id: 'cf-3', action: 'cancel', task: 'r1', expires_at: inMin(15) };
      s.confirmations = [c];
      return { status: 202, body: c };
    },
  });
  try {
    await page.waitForSelector('#pipe[data-ready]');
    await page.locator('.node[data-id="r1"]').click();
    await page.locator('#drawer details.more summary').click();
    const cancel = page.locator('#drawer details.more button.danger');
    await cancel.click();
    await cancel.click();
    await page.waitForSelector('#drawer .cf-card');
    assert.deepStrictEqual(urls(daemon), ['/api/v1/tasks/r1/cancel']);
    assert.match(await page.locator('#drawer .cf-card').innerText(), /Cancel r1\?/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

// The UI-T1 cases run on the test's clock: the page is paused at NOW, one minute after T0.
const T0 = Date.parse('2026-12-26T12:00:00Z');
const NOW = T0 + 60000;
const fromNow = (ms) => new Date(NOW + ms).toISOString();
const confirmation = (extra = {}) => ({ id: 'cf-1', action: 'cancel', task: 'c1', expires_at: fromNow(12 * 60000), ...extra });
const CARD = '#taskpage .cf-card';

// card opens the task page of task with one confirmation on the paused clock.
async function card(t, c, { viewport = DESKTOP, hash = '#task/' + c.task, extra = [], ...ctx } = {}) {
  const opened = await setup(t, viewport, hash, { confirmations: [c], extra, ctx: { clock: T0, ...ctx } });
  await opened.page.clock.pauseAt(NOW);
  return opened;
}

// rows are the card's definition list, label to text.
const rows = (page, sel = CARD) => page.locator(sel + ' dl').evaluate((dl) => Object.fromEntries(
  [...dl.querySelectorAll('dt')].map((dt) => [dt.textContent, dt.nextElementSibling.innerText.replace(/\s+/g, ' ').trim()])));
const heading = (page, sel = CARD) => page.locator(sel + ' .cf-title').innerText();
const items = (page) => page.locator(CARD + ' li').allInnerTexts();
const metas = (page) => page.locator(CARD + ' .cf-meta').allInnerTexts();

test('UI-T1 a cascade cancel names action, task, title, the dependents and Replaced by: no task', async (t) => {
  const { page, context, errors } = await card(t, confirmation({ cascade: true }));
  try {
    assert.match(await page.locator(CARD + ' h3').textContent(), /^Approval$/);
    assert.strictEqual(await heading(page), 'Cancel c1 and the 4 tasks that wait for it?');
    const got = await rows(page);
    assert.deepStrictEqual(Object.keys(got), ['Action', 'Task', 'Effect']);
    assert.strictEqual(got.Action, 'Cancel');
    assert.strictEqual(got.Task, 'c1 Task c1');
    assert.match(got.Effect, /^Cancelled together with the 4 tasks that wait for it /);
    assert.deepStrictEqual((await items(page)).map((x) => x.replace(/\s+/g, ' ')).sort(), ['w1 Task w1', 'w2 Task w2', 'w3 Task w3', 'w4 Task w4']);
    assert.deepStrictEqual(await metas(page), ['Replaced by: no task']);
    assert.strictEqual(await page.locator(CARD + ' dl a[href="#task/c1"]').innerText(), 'c1');
    assert.strictEqual(await page.locator(CARD + ' dl dd b').innerText(), 'Cancel');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 a cascade cancel lists at most five dependents, and one dependent is singular', async (t) => {
  const extra = [5, 6, 7].map((n) => H.task('w' + n, 'p', 'queued', { after: ['c1'] }));
  const many = await card(t, confirmation({ cascade: true }), { extra });
  try {
    assert.strictEqual((await items(many.page)).length, 5);
    assert.match((await rows(many.page)).Effect, /and 2 more/);
  } finally { await many.context.close(); }
  const one = await card(t, confirmation({ task: 'w3', cascade: true, reason: 'superseded' }));
  try {
    assert.strictEqual(await heading(one.page), 'Cancel w3 and the 1 task that waits for it?');
    assert.match((await rows(one.page)).Effect, /^Cancelled together with the 1 task that waits for it /);
    assert.deepStrictEqual(await metas(one.page), ['Replaced by: no task', 'superseded']);
  } finally { await one.context.close(); }
});

test('UI-T1 a replacement cancel names the replacement', async (t) => {
  const free = await card(t, confirmation({ task: 'r1', replacement: 'g1' }));
  try {
    assert.strictEqual(await heading(free.page), 'Cancel r1 and replace it with g1?');
    assert.match((await rows(free.page)).Effect, /^Cancelled and replaced /);
    assert.deepStrictEqual((await items(free.page)).map((x) => x.replace(/\s+/g, ' ')), ['g1 Task g1']);
    assert.deepStrictEqual(await metas(free.page), ['Nothing waits for it, so no other task is cancelled']);
  } finally { await free.context.close(); }
  const many = await card(t, confirmation({ replacement: 'g1' }));
  try {
    assert.deepStrictEqual(await metas(many.page), ['4 tasks wait for g1 instead']);
  } finally { await many.context.close(); }
  const one = await card(t, confirmation({ task: 'w3', replacement: 'gone-1' }));
  try {
    assert.deepStrictEqual(await items(one.page), ['gone-1']);
    assert.deepStrictEqual(await metas(one.page), ['1 task waits for gone-1 instead']);
  } finally { await one.context.close(); }
});

test('UI-T1 a plain cancel says whether tasks wait for it', async (t) => {
  for (const [c, want] of [
    [confirmation({ task: 'r1' }), 'Cancelled. Nothing waits for it.'],
    [confirmation({ task: 'r1', cascade: true }), 'Cancelled. Nothing waits for it.'],
    [confirmation({ task: 'w3' }), 'Cancelled alone. The 1 task that waits for it stays in the queue.'],
  ]) {
    const { page, context } = await card(t, c);
    try {
      assert.strictEqual((await rows(page)).Effect, want);
      assert.strictEqual(await heading(page), 'Cancel ' + c.task + '?');
    } finally { await context.close(); }
  }
});

test('UI-T1 a go names the pull request', async (t) => {
  const withPR = await card(t, confirmation({ action: 'go', task: 'g1' }));
  try {
    assert.strictEqual(await heading(withPR.page), 'Merge p #61?');
    const got = await rows(withPR.page);
    assert.strictEqual(got.Action, 'Merge');
    assert.strictEqual(got.Task, 'g1 Task g1');
    assert.match(got.Effect, /^Pull request p #61 merges /);
    assert.deepStrictEqual(await metas(withPR.page), ['No task is cancelled or replaced']);
  } finally { await withPR.context.close(); }
  const without = await card(t, confirmation({ action: 'go', task: 'r1' }));
  try {
    assert.strictEqual(await heading(without.page), 'Merge r1?');
    assert.match((await rows(without.page)).Effect, /^It merges /);
  } finally { await without.context.close(); }
});

test("UI-T1 an assistant's request says who asked", async (t) => {
  const asked = new Date(T0 - 9 * 60000).toISOString(); // 9m at the first paint, before the pause
  for (const [by, who] of [['mcp', 'an assistant (owner MCP)'], ['web', 'you, in the web UI'], ['cli', 'you, on the command line'], ['api', 'the API']]) {
    const { page, context } = await card(t, confirmation({ requested_by: by, requested_at: asked }));
    try {
      assert.strictEqual((await rows(page))['Asked by'], 'Asked 9m ago by ' + who + '.');
    } finally { await context.close(); }
  }
  const { page, context } = await card(t, confirmation());
  try {
    assert.deepStrictEqual(Object.keys(await rows(page)), ['Action', 'Task', 'Effect']);
  } finally { await context.close(); }
});

test('UI-T1 the countdown ticks every second and turns red below 2 minutes', async (t) => {
  const { page, context, errors } = await card(t, confirmation({ expires_at: fromNow(122000) }));
  try {
    const pill = page.locator(CARD + ' [data-exp]');
    const colour = () => pill.evaluate((p) => getComputedStyle(p).color);
    assert.strictEqual(await pill.getAttribute('data-exp'), String(NOW + 122000));
    assert.strictEqual(await pill.innerText(), 'expires in 2:02');
    const amber = await colour();
    await page.clock.runFor(1000);
    assert.strictEqual(await pill.innerText(), 'expires in 2:01');
    await page.clock.runFor(1000);
    assert.strictEqual(await pill.innerText(), 'expires in 2:00');
    assert.strictEqual(await colour(), amber);
    await page.clock.runFor(1000);
    assert.strictEqual(await pill.innerText(), 'expires in 1:59');
    assert.strictEqual(await colour(), 'rgb(180, 35, 42)');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 at 0:00 Approve and Deny are off and no request is sent', async (t) => {
  const { daemon, page, context, errors } = await card(t, confirmation({ expires_at: fromNow(2000) }));
  try {
    const approve = page.locator(CARD + ' button.cf-approve');
    const deny = page.locator(CARD + ' button.cf-deny');
    assert.strictEqual(await approve.isEnabled(), true);
    await page.clock.runFor(3000);
    assert.strictEqual(await page.locator(CARD + ' [data-exp]').innerText(), 'expired');
    assert.strictEqual(await approve.isDisabled(), true);
    assert.strictEqual(await deny.isDisabled(), true);
    await approve.evaluate((b) => b.click());
    await deny.evaluate((b) => b.click());
    await page.evaluate(() => fetch('/api/v1/snapshot').then((r) => r.text()));
    assert.strictEqual(daemon.posts.length, 0);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 a click after the expiry but before the next tick sends nothing', async (t) => {
  const { daemon, page, context } = await card(t, confirmation({ expires_at: fromNow(60000) }));
  try {
    await page.clock.setSystemTime(NOW + 61000);
    await page.locator(CARD + ' button.cf-approve').click();
    assert.strictEqual(await page.locator(CARD + ' [data-exp]').innerText(), 'expired');
    await page.evaluate(() => fetch('/api/v1/snapshot').then((r) => r.text()));
    assert.strictEqual(daemon.posts.length, 0);
  } finally { await context.close(); }
});

test('UI-T1 a button that expired while the view was stale stays off after the thaw', async (t) => {
  const { daemon, page, context } = await card(t, confirmation({ expires_at: fromNow(90000) }));
  try {
    const approve = page.locator(CARD + ' button.cf-approve');
    await page.locator('#live.on').waitFor();
    daemon.state.eventsStatus = 503;
    daemon.state.snapshotStatus = 503;
    daemon.dropStreams();
    await page.locator('#live:not(.on)').waitFor();
    await page.clock.runFor(70000);
    await page.locator('#band:not([hidden])').waitFor();
    assert.match(await approve.getAttribute('title'), /reconnecting/);
    await page.clock.runFor(30000);
    assert.strictEqual(await page.locator(CARD + ' [data-exp]').innerText(), 'expired');
    daemon.state.eventsStatus = 200;
    daemon.state.snapshotStatus = 200;
    await page.evaluate(async () => (await import('/app.js')).refresh());
    await page.locator('#band').waitFor({ state: 'hidden' });
    assert.strictEqual(await approve.isDisabled(), true);
    assert.strictEqual(await approve.getAttribute('title'), null);
  } finally { await context.close(); }
});

test('UI-T1 a confirmation whose task is not in the snapshot shows the id alone', async (t) => {
  const { page, context, errors } = await card(t, confirmation({ task: 'gone-9' }), { hash: '#needs' });
  try {
    const sel = '#review .cf';
    for (let i = 0; i < 8 && !(await page.locator('#review .rcard').innerText()).includes('Cancel gone-9?'); i++) await page.locator('#review .rnext').click();
    assert.strictEqual(await heading(page, sel), 'Cancel gone-9?');
    assert.strictEqual((await rows(page, sel)).Task, 'gone-9');
    assert.strictEqual(await page.locator('#review .rh h2').innerText(), 'gone-9 · cancelled');
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 the sentence of a confirmation is id, title and the first effect', async (t) => {
  const { page, context } = await card(t, confirmation({ action: 'go', task: 'g1' }));
  try {
    const got = await page.evaluate(async (list) => {
      const { confirmSentence } = await import('/confirmcard.js');
      return list.map(confirmSentence);
    }, [{ action: 'go', task: 'g1' }, { action: 'cancel', task: 'c1' }, { action: 'cancel', task: 'c1', cascade: true }]);
    assert.deepStrictEqual(got, ['g1 · Task g1 · pull request p #61 merges', 'c1 · Task c1 · cancelled alone',
      'c1 · Task c1 · cancelled together with the 4 tasks that wait for it']);
  } finally { await context.close(); }
});

test('UI-T1 no sideways scroll at 320, 390 and 1440 px, light and dark', async (t) => {
  const long = 'Retention-' + 'x'.repeat(60); // unbroken, drawn by the card only
  const extra = [H.task('retention-policy-rollout-phase-two', 'p', 'queued', { title: 'Retention rules: move every table to the new schedule', after: ['c1'] })];
  for (const [width, height] of [[320, 700], [360, 800], [390, 844], [1194, 834], [1440, 900]]) {
    for (const colorScheme of ['light', 'dark']) {
      for (const hash of ['#task/c1', '#needs']) {
        const { page, context } = await card(t, confirmation({ cascade: true, requested_by: 'mcp', requested_at: fromNow(-60000), reason: long }),
          { viewport: { width, height }, hash, extra, colorScheme });
        try {
          if (hash === '#needs') {
            for (let i = 0; i < 8 && !(await page.locator('#review .rcard').innerText()).includes('Cancel c1'); i++) await page.locator('#review .rnext').click();
          }
          await page.locator('.cf dl').waitFor();
          const bad = await page.evaluate(() => {
            const w = document.documentElement.clientWidth;
            const out = [...document.querySelectorAll('.cf, .cf *')].filter((n) => n.getBoundingClientRect().right > w + 0.5).map((n) => n.tagName + '.' + n.className);
            if (document.documentElement.scrollWidth <= w) return out;
            const wide = [...document.querySelectorAll('body *')].filter((n) => n.getBoundingClientRect().right > w + 0.5).map((n) => n.outerHTML.slice(0, 120));
            return out.concat('page scrolls', wide);
          });
          assert.deepStrictEqual(bad, [], hash + ' ' + width + ' ' + colorScheme);
        } finally { await context.close(); }
      }
    }
  }
});
