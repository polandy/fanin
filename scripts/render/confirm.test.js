'use strict';
// SCENARIOS UI-R07: one confirmation for go, cancel, hold lift and project resume in every view, and the answer
// patterns (mouse one click, keyboard select then Enter, touch radio then Send), in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { width: 390, height: 844 };
const TOUCH = { hasTouch: true, isMobile: true };
const ARM_MS = 4000;
const TOUCH_MIN = 44;

const task = (id, project, state, extra = {}) => H.task(id, project, state, { created_at: at(0), ...extra });
const ask = (id, taskId, n, extra = {}) => H.question(id, taskId, { question: 'Question ' + id + '?', recommended: 1, asked_at: at(n),
  options: [{ label: 'sqlite' }, { label: 'postgres' }], ...extra });

// snapshotOf queue order: q1, q2, go:rdy, failed:bad, hold:h1, paused:z. Three queued tasks start when h1 lifts, one when z resumes.
function snapshotOf() {
  const tasks = [
    task('ask1', 'p', 'needs_owner'), task('ask2', 'p', 'needs_owner'), task('bad', 'p', 'failed'), task('fix', 'p', 'running'),
    task('qa', 'p', 'queued'), task('qb', 'p', 'queued'), task('qc', 'p', 'queued'), task('zq', 'z', 'queued'),
    task('rdy', 'p', 'gating', { pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
  ];
  return H.snapshotOf({
    projects: ['p', 'z'], tasks,
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 3, paused: false, color: 'blue' }, { name: 'z', max_parallel: 1, paused: true, color: 'red' }],
    questions: [ask('q1', 'ask1', 20), ask('q2', 'ask2', 10)],
    board: [{ ...H.emptyBoard('p'), holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix' }] }, H.emptyBoard('z')],
  });
}

// stubDaemon applies each owner POST to its snapshot the way fanind would.
async function stubDaemon() {
  const world = { snap: snapshotOf() };
  const apply = ({ url, body }) => {
    const s = world.snap;
    let m;
    if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/answer$/))) {
      s.questions = s.questions.filter((q) => q.id !== body.question_id);
      s.tasks.find((t) => t.id === m[1]).state = 'running';
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/go$/))) {
      s.tasks = s.tasks.filter((t) => t.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/cancel$/))) {
      s.tasks = s.tasks.filter((t) => t.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/holds\/([^/]+)\/lift$/))) {
      s.holds = s.holds.filter((h) => h.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/projects\/([^/]+)\/resume$/))) {
      s.project_info.find((p) => p.name === m[1]).paused = false;
    }
    return null;
  };
  return { ...(await H.startDaemon({ snapshot: () => world.snap, command: apply })), world };
}

// open starts on the pipeline; on a phone project p's card is open through its deep link (UI-R51).
async function open(browser, daemon, { viewport = DESKTOP, hash = viewport === PHONE ? PHONE_HASH : '#pipeline', ready = '#pipe[data-ready], .mproj', ...ctx } = {}) {
  daemon.world.snap = snapshotOf();
  daemon.posts.length = 0;
  return H.openPage(browser, daemon.base, { hash, ready, viewport, clock: true, ...ctx });
}

const PHONE_HASH = '#pipeline?open=p';
const urls = (daemon) => daemon.posts.map((p) => p.url);
const text = (loc) => loc.innerText().then((s) => s.replace(/\s+/g, ' ').trim());
const isArmed = (loc) => loc.evaluate((b) => b.classList.contains('armed'));
const posted = (page) => page.waitForResponse((r) => r.request().method() === 'POST');

// confirms walks one button through arm, countdown, disarm after 4 s, a re-arm and the confirming click.
async function confirms(page, daemon, button, { label, armed, url }) {
  assert.match(await text(button), new RegExp('^' + label));
  assert.ok(!(await isArmed(button)));
  await button.click();
  assert.strictEqual(await text(button), armed + ' · 4s', 'the first click arms with a countdown');
  assert.ok(await isArmed(button));
  assert.deepStrictEqual(daemon.posts, [], 'the first click sends nothing');
  await page.clock.runFor(ARM_MS - 1000);
  assert.strictEqual(await text(button), armed + ' · 1s', 'the countdown ticks');
  await page.clock.runFor(1000);
  assert.match(await text(button), new RegExp('^' + label), 'the button disarms after 4 s');
  assert.ok(!(await isArmed(button)));
  await button.click();
  assert.deepStrictEqual(daemon.posts, [], 'a click after the disarm arms again and sends nothing');
  await Promise.all([posted(page), button.click()]);
  assert.deepStrictEqual(urls(daemon), [url]);
}

test('UI-R07 one confirmation for every action that needs one', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  const openReview = async (page) => {
    if (await page.locator('#needs-tab').isVisible()) { await page.locator('#needs-tab').tap(); await page.locator('a.now-review').tap(); } else await page.locator('#needs-btn').click();
    await page.locator('#review .rcard').waitFor();
  };
  const pick = (page, id) => page.evaluate((i) => document.querySelector(`.node[data-id="${i}"]`).click(), id);
  const review = async (page, key) => {
    await openReview(page);
    for (let i = 0; i < 7 && (await page.locator('#review .rcard').getAttribute('data-key')) !== key; i++) await page.keyboard.press('j');
    assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), key);
  };

  await t.test('drawer: go, cancel and lift arm, count down, disarm after 4 s and confirm on the second click', async () => {
    for (const [id, button, spec] of [
      ['rdy', 'button.go', { label: 'Go', armed: 'Confirm go', url: '/api/v1/tasks/rdy/go' }],
      ['bad', 'button.danger', { label: 'Cancel task', armed: 'Confirm cancel', url: '/api/v1/tasks/bad/cancel' }],
      ['fix', 'button.lift', { label: 'Lift hold · 3 tasks start', armed: 'Confirm lift', url: '/api/v1/holds/h1/lift' }],
    ]) {
      const { context, page, errors } = await open(browser, daemon);
      try {
        await pick(page, id);
        await page.locator('#drawer .now').waitFor();
        if (id === 'bad') await page.locator('#drawer .now details.more summary').click();
        await confirms(page, daemon, page.locator('#drawer ' + button), spec);
        assert.deepStrictEqual(errors, []);
      } finally { await context.close(); }
    }
  });

  await t.test('drawer: arming another action disarms the first', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await pick(page, 'bad');
      await page.locator('#drawer .now details.more summary').click();
      const cancel = page.locator('#drawer button.danger');
      await cancel.click();
      assert.ok(await isArmed(cancel));
      await page.evaluate(() => { document.querySelector('.node[data-id="rdy"]').click(); });
      await page.locator('#drawer button.go').click();
      await page.evaluate(() => { document.querySelector('.node[data-id="bad"]').click(); });
      await page.locator('#drawer .now details.more').evaluate((d) => { d.open = true; });
      assert.ok(!(await isArmed(page.locator('#drawer button.danger'))), 'opening another task cleared the arm');
      assert.deepStrictEqual(daemon.posts, []);
    } finally { await context.close(); }
  });

  await t.test('review: go, lift and project resume confirm like the drawer, from the footer', async () => {
    for (const [key, button, spec] of [
      ['go:rdy', 'button.go', { label: 'Go', armed: 'Confirm go', url: '/api/v1/tasks/rdy/go' }],
      ['hold:h1', 'button.lift', { label: 'Lift hold · 3 tasks start', armed: 'Confirm lift', url: '/api/v1/holds/h1/lift' }],
      ['paused:z', 'button.resume', { label: 'Resume project · 1 task starts', armed: 'Confirm resume', url: '/api/v1/projects/z/resume' }],
    ]) {
      const { context, page } = await open(browser, daemon);
      try {
        await review(page, key);
        await confirms(page, daemon, page.locator('#review .rmain ' + button), spec);
      } finally { await context.close(); }
    }
  });

  await t.test('review: cancel of a failed run confirms and never sits next to Resume', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await review(page, 'failed:bad');
      assert.strictEqual(await page.locator('#review .rmain button.resume').count(), 1);
      assert.strictEqual(await page.locator('#review .rmain button.danger').count(), 0, 'cancel is not in the action row');
      await page.locator('#review .rbody details.more summary').click();
      await confirms(page, daemon, page.locator('#review .rbody button.danger'),
        { label: 'Cancel task', armed: 'Confirm cancel', url: '/api/v1/tasks/bad/cancel' });
    } finally { await context.close(); }
  });

  await t.test('phone: the task page confirms go, cancel and lift from its Now box; cancel is not beside Resume', async () => {
    for (const [id, button, spec] of [
      ['rdy', '.now .acts button.go', { label: 'Go', armed: 'Confirm go', url: '/api/v1/tasks/rdy/go' }],
      ['bad', '.now button.danger', { label: 'Cancel task', armed: 'Confirm cancel', url: '/api/v1/tasks/bad/cancel' }],
      ['fix', '.now .acts button.lift', { label: 'Lift hold · 3 tasks start', armed: 'Confirm lift', url: '/api/v1/holds/h1/lift' }],
    ]) {
      const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
      try {
        await page.locator(`.mrow[data-id="${id}"] button`).tap();
        await page.locator('#taskpage[data-ready] .now').waitFor();
        if (id === 'bad') {
          assert.strictEqual(await page.locator('#taskpage .now .acts button.resume').count(), 1);
          assert.strictEqual(await page.locator('#taskpage .now .acts button.danger').count(), 0, 'cancel never sits next to resume');
        }
        if (id === 'bad') await page.locator('#taskpage .now details.more summary').tap();
        await confirms(page, daemon, page.locator('#taskpage ' + button), spec);
      } finally { await context.close(); }
    }
  });

  await t.test('phone: hold and paused banners only navigate; the detail footer lifts and resumes', async () => {
    const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      const banner = page.locator('.mproj[data-project="p"] .mbanner.hold');
      assert.deepStrictEqual(await banner.locator('button').allInnerTexts(), ['Open']);
      await banner.locator('button').tap();
      await page.waitForSelector('#review:not([hidden])');
      assert.deepStrictEqual(daemon.posts, [], 'the banner button sent nothing');
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'hold:h1');
      const fix = page.locator('#review .rcard .now a[href="#task/fix"]');
      assert.strictEqual(await fix.innerText(), 'fix');
      assert.match(await text(page.locator('#review .rcard .now')), /running · \d+[smhd] old/, 'the fix task shows its state and age');
      await confirms(page, daemon, page.locator('#review .rmain button.lift'),
        { label: 'Lift hold · 3 tasks start', armed: 'Confirm lift', url: '/api/v1/holds/h1/lift' });
    } finally { await context.close(); }
    const z = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      await z.page.locator('.mproj[data-project="z"] .mproj-h').tap();
      const banner = z.page.locator('.mproj[data-project="z"] .mbanner.paused');
      assert.deepStrictEqual(await banner.locator('button').allInnerTexts(), ['Open']);
      await banner.locator('button').tap();
      await z.page.waitForSelector('#review:not([hidden])');
      assert.strictEqual(await z.page.locator('#review .rcard').getAttribute('data-key'), 'paused:z');
      await confirms(z.page, daemon, z.page.locator('#review .rmain button.resume'),
        { label: 'Resume project · 1 task starts', armed: 'Confirm resume', url: '/api/v1/projects/z/resume' });
    } finally { await z.context.close(); }
  });

  await t.test('keyboard: a digit only selects, Enter sends', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await review(page, 'q:q2');
      await page.keyboard.press('2');
      assert.deepStrictEqual(daemon.posts, [], 'a digit alone sends nothing');
      assert.strictEqual(await page.locator('#review .now .opt.picked').count(), 1);
      assert.match(await text(page.locator('#review .now .opt.picked')), /postgres/);
      await page.keyboard.press('1');
      assert.match(await text(page.locator('#review .now .opt.picked')), /sqlite/, 'the last digit wins');
      await page.keyboard.press('2');
      await Promise.all([posted(page), page.keyboard.press('Enter')]);
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask2/answer', body: { answer: '2', question_id: 'q2', revision: 3 } }]);
    } finally { await context.close(); }
  });

  await t.test('mouse: an option is still one click', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await review(page, 'q:q2');
      await Promise.all([posted(page), page.locator('#review .now button.opt', { hasText: 'postgres' }).click()]);
      assert.deepStrictEqual(urls(daemon), ['/api/v1/tasks/ask2/answer']);
    } finally { await context.close(); }
  });

  await t.test('touch: an option is a radio, the recommended one is preselected, and a tap sends nothing until Send', async () => {
    const where = {
      sheet: { hash: PHONE_HASH, ready: '.mproj', scope: '#taskpage', send: '.now .acts .send',
        open: async (page) => { await page.locator('.mrow[data-id="ask1"] button').tap(); await page.locator('#taskpage[data-ready] .now').waitFor(); } },
      review: { hash: '#pipeline', ready: '.mproj', scope: '#review', send: '.rmain .send',
        open: async (page) => { await openReview(page); await page.keyboard.press('j'); } },
    };
    for (const [view, w] of Object.entries(where)) {
      const { context, page } = await open(browser, daemon, { hash: w.hash, ready: w.ready, viewport: PHONE, ...TOUCH });
      try {
        await w.open(page);
        const scope = page.locator(w.scope).first();
        const radios = scope.locator('input[type=radio]');
        assert.strictEqual(await radios.count(), 2, view + ': one radio per option');
        assert.deepStrictEqual(await radios.evaluateAll((rs) => rs.map((r) => r.checked)), [true, false], view + ': the recommended option is preselected');
        assert.match(await text(scope.locator('label', { hasText: 'sqlite' })), /recommended/, view + ': and labelled');
        const send = page.locator(`${w.scope} ${w.send}`).first();
        assert.strictEqual(await text(send), 'Send: sqlite');
        await scope.locator('label', { hasText: 'postgres' }).tap();
        assert.deepStrictEqual(daemon.posts, [], view + ': a tap on an option sends nothing');
        assert.strictEqual(await text(send), 'Send: postgres');
        await Promise.all([posted(page), send.tap()]);
        assert.deepStrictEqual(daemon.posts.map((p) => p.body.answer), ['2'], view);
        daemon.posts.length = 0;
      } finally { await context.close(); }
    }
  });

  await t.test('touch: after sending, the page stays on its task and the answered question is gone', async () => {
    const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      await page.locator('.mrow[data-id="ask2"] button').tap();
      await Promise.all([posted(page), page.locator('#taskpage .now .acts .send').tap()]);
      await page.waitForFunction(() => !document.querySelector('#taskpage .now .acts .send'));
      assert.strictEqual(await page.evaluate(() => location.hash), '#task/ask2');
    } finally { await context.close(); }
  });

  await t.test('phone: a row has one real button on the right that only navigates and says where', async () => {
    const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      const rows = page.locator('.mproj[data-project="p"] .mrow');
      const names = await rows.evaluateAll((ns) => ns.map((n) => [n.dataset.id, n.querySelectorAll('button').length, n.querySelector('button').textContent.trim()]));
      const byId = Object.fromEntries(names.map(([id, n, label]) => [id, [n, label]]));
      assert.deepStrictEqual(byId.ask1, [1, 'Answer']);
      assert.deepStrictEqual(byId.rdy, [1, 'Review']);
      assert.deepStrictEqual(byId.bad, [1, 'Review']);
      assert.deepStrictEqual(byId.fix, [1, 'Open']);
      assert.strictEqual(await page.locator('.mrow .act').count(), 0, 'no filled Resume, Answer or Review & go area');
      const btn = await page.locator('.mrow[data-id="ask1"] button').evaluate((b) => { const r = b.getBoundingClientRect(); const p = b.closest('.mrow').getBoundingClientRect(); return { h: r.height, right: p.right - r.right }; });
      assert.ok(btn.h >= TOUCH_MIN, `the button is ${btn.h} px high`);
      assert.ok(btn.right < 24, 'the button sits on the right');
      await page.locator('.mrow[data-id="ask1"] .mt').tap();
      assert.strictEqual(await page.evaluate(() => location.hash), PHONE_HASH, 'the row text is no control');
      await page.locator('.mrow[data-id="ask1"] button').tap();
      await page.locator('#taskpage[data-ready]').waitFor();
      assert.deepStrictEqual(daemon.posts, []);
    } finally { await context.close(); }
  });

  await t.test('review footer: one row in the card: the main action, Later, Show in the pipeline; progress is text and dots, not buttons', async () => {
    const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      await openReview(page);
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      assert.strictEqual(await page.locator('#review .pos').innerText(), '3 of 6');
      assert.strictEqual(await page.locator('#review .bar button').count(), 0, 'the dots are no buttons');
      assert.strictEqual(await page.locator('#review .bar i').count(), 6);
      const box = (sel) => page.locator(sel).first().evaluate((n) => { const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, w: r.width, h: r.height }; });
      const main = await box('#review .rfoot button.go');
      const later = await box('#review .rfoot .rlater');
      const show = await box('#review .rfoot .rshow');
      assert.ok(main.h >= TOUCH_MIN && later.h >= TOUCH_MIN && show.h >= TOUCH_MIN);
      assert.strictEqual(await text(page.locator('#review .rfoot .rshow')), 'Show in the pipeline');
      assert.strictEqual(await page.locator('#review .rfoot').evaluate((e) => getComputedStyle(e).position), 'static');
    } finally { await context.close(); }
  });

  await t.test('review: a swipe that starts closer than 30 px to the screen edge pages nothing', async () => {
    const { context, page } = await open(browser, daemon, { viewport: PHONE, ...TOUCH });
    try {
      await openReview(page);
      const cdp = await context.newCDPSession(page);
      const flick = async (x0, x1) => {
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x0, y: 400 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x1, y: 405 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      };
      await flick(10, 200);
      await flick(PHONE.width - 10, 100);
      await flick(300, 100);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 6');
      assert.strictEqual(await page.locator('#review .rcard').getAttribute('data-key'), 'q:q1', 'only the inner swipe moved on');
    } finally { await context.close(); }
  });
});
