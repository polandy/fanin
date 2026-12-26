'use strict';
// SCENARIOS UI-R42, UI-R43: a pending go or cancel confirmation is an owner item of the web UI (Needs you count and
// tile, the review between go PRs and holds, the "asks you" pill, the card on the task page and in the drawer) with
// Approve and Deny, in a real browser at 1440x900 and 390x844 against a stub daemon.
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
    tasks,
    questions: [H.question('q1', 'a-q', { question: 'Which table?', asked_at: H.at(1) })],
    holds: [{ id: 'h1', project: 'p', kind: 'merge', reason: 'hook broke', since: H.at(0) }],
    confirmations: state.confirmations,
  });
}

const cancelC1 = () => ({ id: 'cf-1', action: 'cancel', task: 'c1', expires_at: inMin(12) });

// setup serves fixture(state) and answers each command with answer(entry, state), else 200.
async function setup(t, viewport, hash, { answer = null, confirmations = [cancelC1()], ctx = {} } = {}) {
  const state = { confirmations };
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
    assert.deepStrictEqual(kinds, ['Question', 'Ready for go', 'Confirm', 'Hold']);
    await page.locator('#review .rprev').click();
    await page.locator('#review .rprev').click();
    const card = page.locator('#review .rcard');
    assert.match(await card.innerText(), /Cancel task c1: 4 open tasks wait on it/);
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
    await H.reviewTo(page, 'Cancel task c1');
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
    assert.match(await body.locator('.cf-card').innerText(), /Cancel task c1: 4 open tasks wait on it[\s\S]*Approve[\s\S]*Deny/);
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
    for (let i = 0; i < 8 && !(await card.innerText()).includes('Cancel task c1'); i++) await page.locator('#review .rnext').click();
    for (const sel of ['button.cf-approve', 'button.cf-deny']) {
      const box = await page.locator('#review ' + sel).boundingBox();
      assert.ok(box && box.height >= 52, sel + ' height ' + (box && box.height));
    }
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth));
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});

test('UI-T1 an expired confirmation draws no Approve button', async (t) => {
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
    for (let i = 0; i < 6; i++) {
      const text = await page.locator('#review .rcard').innerText();
      if (/Cancel task c1|Go for task r1/.test(text)) seen.push(/Cancel task c1|Go for task r1/.exec(text)[0]);
      await page.locator('#review .rnext').click();
    }
    assert.deepStrictEqual([...new Set(seen)], ['Cancel task c1', 'Go for task r1']);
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
    assert.match(await page.locator('#taskpage .cf-card').innerText(), /Go for task g1: PR #61 merges[\s\S]*Approve[\s\S]*Deny/);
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
    assert.match(await page.locator('#drawer .cf-card').innerText(), /Cancel task r1/);
    assert.deepStrictEqual(errors, []);
  } finally { await context.close(); }
});
