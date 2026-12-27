'use strict';
// SCENARIOS UI-R10: the task page (a page route on the phone), in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const NOW = new Date('2026-12-05T11:00:00Z');
const iso = (s) => new Date(s).toISOString();
const PHONE = { width: 390, height: 844 };
const TOUCH = { viewport: PHONE, hasTouch: true, isMobile: true };
const LONG_TITLE = 'Make the task page load through the task read so that done tasks show their pull request, runs and history without an error';

const ev = (seq, type, at, detail = '', extra = {}) => ({ seq, type, project: 'p', task_id: 'run1', run_id: 'r1', at: iso(at), detail, ...extra });

function snapshotOf() {
  const tasks = [
    H.task('run1', 'p', 'running', { title: LONG_TITLE, prompt: 'First line of the text\nsecond line', branch: 'feat/page', pr: 7, pr_url: 'https://forge.test/p/pulls/7', created_at: H.at(0) }),
    H.task('bad1', 'p', 'failed', { title: 'A failed task', prompt: 'x', branch: 'feat/bad', created_at: H.at(5) }),
    H.task('wait1', 'p', 'queued', { after: ['run1'], created_at: H.at(1) }),
    H.task('ask', 'p', 'needs_owner', { created_at: H.at(2) }),
    H.task('note1', 'p', 'queued', { created_at: H.at(3), warnings: [{ code: 'default_allowed_paths', message: 'default scope applied' }, { code: 'no_tests', message: 'no tests line' }] }),
    H.task('note2', 'p', 'queued', { created_at: H.at(4), warnings: [{ code: 'default_allowed_paths', message: 'default scope applied' }] }), ...H.redGateTasks('p'),
    ...Array.from({ length: 40 }, (_, i) => H.task('bulk' + i, 'p', 'running', { created_at: H.at(10 + i) })),
  ];
  return H.snapshotOf({
    tasks,
    runs: [{ id: 'r1', task_id: 'run1', number: 1, state: 'running', branch: 'feat/page', started_at: iso('2026-12-05T10:22:00Z'), context_pct: 42,
      budget: { total_tokens: 320958 } }],
    questions: [H.question('qq1', 'ask', { allow_text: true, question: 'Which store?', options: [{ label: 'sqlite' }, { label: 'postgres' }] })],
  });
}

const runEvents = () => [
  ev(1, 'task_created', '2026-12-04T09:00:00Z'),
  ev(2, 'run_started', '2026-12-05T10:22:00Z', 'run 1 on host a'),
  ...Array.from({ length: 10 }, (_, i) => ev(3 + i, 'progress', `2026-12-05T10:${23 + i}:00Z`, 'working')),
  ev(14, 'token_usage', '2026-12-05T10:50:00Z', '320958 tokens'),
  ev(15, 'pr_opened', '2026-12-05T10:51:00Z', 'PR #7'),
  ev(16, 'gate_verdict', '2026-12-05T10:52:00Z', 'pending'),
  ev(17, 'worker_nudged', '2026-12-05T10:55:00Z', 'nudge-fix'),
  ev(18, 'progress', '2026-12-05T10:58:00Z', 'tests'),
];

const doneDetail = {
  task: H.task('old1', 'p', 'done', { title: 'An old merged task', prompt: 'old text', branch: 'feat/old', pr: 9, pr_url: 'https://forge.test/p/pulls/9' }),
  runs: [{ id: 'r9', task_id: 'old1', number: 1, state: 'done', branch: 'feat/old', started_at: iso('2026-12-05T10:00:00Z'), ended_at: iso('2026-12-05T10:40:00Z'), result: { pr: 9 } }],
  events: [ev(1, 'task_created', '2026-12-05T09:50:00Z', '', { task_id: 'old1' }), ev(2, 'merged', '2026-12-05T10:41:00Z', 'PR #9', { task_id: 'old1' })],
};

const LINKS = { pr: 'https://forge.test/o/r/pulls/', commit: 'https://forge.test/o/r/commit/', branch: 'https://forge.test/o/r/src/branch/', run: 'https://forge.test/o/r/actions/runs/' };
const HEAD = '0123abc4567def89';
const linkedDetail = (links) => ({
  task: H.task('lnk1', 'p', 'done', { title: 'A linked task', prompt: 'text', branch: 'feat/lnk', pr: 12, forge_links: links, known_shas: [HEAD],
    gate_verdict: { gate: 'gitea', state: 'green', ready: false, pr: 12, head: HEAD, summary: 'ok', at: iso('2026-12-05T10:40:00Z') } }),
  runs: [{ id: 'r12', task_id: 'lnk1', number: 1, state: 'done', branch: 'feat/lnk', started_at: iso('2026-12-05T10:00:00Z'), result: { pr: 12 } }],
  events: [ev(1, 'task_created', '2026-12-05T09:50:00Z', '', { task_id: 'lnk1' }),
    ev(2, 'worker_nudged', '2026-12-05T10:30:00Z', 'rebase onto base at head 0123abc, not deadbeef1234', { task_id: 'lnk1' }),
    ev(3, 'merged', '2026-12-05T10:41:00Z', 'PR #12', { task_id: 'lnk1' })],
});

async function stub() {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.events.run1 = runEvents();
  daemon.state.details.old1 = doneDetail;
  daemon.state.details.lnk1 = linkedDetail(LINKS);
  daemon.state.details.prn1 = { ...doneDetail, task: { ...doneDetail.task, id: 'prn1' }, events: doneDetail.events.slice(1), events_pruned: 14 };
  daemon.state.details.nolnk = linkedDetail(undefined);
  daemon.state.details.nolnk.task.id = 'nolnk';
  return daemon;
}

const open = (browser, daemon, hash, ctx = {}) => H.openPage(browser, daemon.base, { hash, ready: '#taskpage[data-ready]', clock: NOW, timezoneId: 'UTC', ...ctx });
const text = (page, sel) => page.locator(sel).innerText().then((s) => s.replace(/\s+/g, ' ').trim());

test('UI-R10 the task page', async (t) => {
  const daemon = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('a running task: Now box, waiting behind it, timeline, folded reports and text', async () => {
    const { context, page, errors } = await open(browser, daemon, '#task/run1?section=activity');
    try {
      assert.ok(daemon.state.taskReads.includes('run1'), 'the page reads GET /api/v1/tasks/{id}');
      const now = await text(page, '.now');
      assert.match(now, /Running for 38 min · run 1/);
      assert.match(now, /context 42%/);
      assert.match(now, /320 958 tokens/);
      assert.match(now, /last sign of life 2 min ago/);
      assert.match(now, /Waiting behind this/);
      assert.strictEqual(await page.locator('.now a[href="#task/wait1"]').count(), 1);
      assert.strictEqual(await page.locator('.tp-title').innerText(), LONG_TITLE, 'the title is whole');
      assert.ok(await page.locator('.tp-title').evaluate((n) => n.scrollHeight <= n.clientHeight + 1), 'and never cut');

      const rows = page.locator('.tp-recent li');
      assert.strictEqual(await rows.count(), 5, 'the last five events');
      const first = rows.first();
      assert.strictEqual(await first.locator('.pill').innerText(), 'worker nudged');
      assert.strictEqual(await first.locator('.tp-detail').innerText(), 'nudge-fix', 'the detail has its own column');
      assert.match(await first.locator('time').innerText(), /^10:55\b/, 'a 24 h clock, today without a date');
      assert.match(await first.locator('time').innerText(), /5 min ago/);
      assert.match(await first.locator('time').getAttribute('title'), /2026/, 'the absolute time is the tooltip');
      assert.match(await rows.last().locator('time').innerText(), /4 Dec 09:00/, 'an older day names its date');

      assert.match(await text(page, '.tp-reports summary'), /^12 reports, last 320 958 tokens$/);
      assert.strictEqual(await page.locator('.tp-reports').evaluate((d) => d.open), false);
      await page.locator('.tp-reports summary').click();
      assert.strictEqual(await page.locator('.tp-reports li').count(), 12);

      assert.strictEqual(await page.locator('.tp-text').count(), 0, 'the task text is folded');
      await page.locator('.tp-sec[data-sec="text"] .tp-sec-h').click();
      assert.match(await page.locator('.tp-sec[data-sec="text"] .tp-text').innerText(), /First line of the text\s+second line/);
      assert.ok(!/mono/i.test(await page.locator('.tp-text').evaluate((n) => getComputedStyle(n).fontFamily)), 'in body font');

      const meta = await text(page, '.tp-meta');
      assert.match(meta, /feat\/page · PR #7/, 'separators between branch and PR');
      assert.strictEqual(await page.locator('.tp-meta a[href="https://forge.test/p/pulls/7"]').count(), 1, 'the PR is a link');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('IN-22 the default-scope notice is a note, apart from the intake warnings', async () => {
    const { context, page, errors } = await open(browser, daemon, '#task/note1?section=activity');
    try {
      assert.deepStrictEqual(await page.locator('.tp-intake li').allInnerTexts(), ['no tests line']);
      assert.strictEqual(await page.locator('.tp-note li').innerText(), 'default scope applied');
      assert.strictEqual(await page.locator('.tp-note.warn-text').count(), 0, 'a note is not warning-styled');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
    const only = await open(browser, daemon, '#task/note2?section=activity');
    try {
      assert.strictEqual(await only.page.locator('.tp-intake').count(), 0, 'a notice alone draws no warning card');
      assert.strictEqual(await only.page.locator('.tp-note li').count(), 1);
    } finally { await only.context.close(); }
  });

  await t.test('UI-29 the PR, head SHA and branch link to the forge; a SHA of the task in an event is linked, other hex is not', async () => {
    const { context, page, errors } = await open(browser, daemon, '#task/lnk1?section=activity', TOUCH);
    try {
      const a = (sel) => page.locator(sel).evaluateAll((ns) => ns.map((n) => [n.textContent, n.getAttribute('href'), n.getAttribute('target')]));
      assert.deepStrictEqual(await a('.tp-meta a'), [['feat/lnk', LINKS.branch + 'feat/lnk', '_blank'], ['PR #12', LINKS.pr + '12', '_blank'], ['head 0123abc', LINKS.commit + HEAD, '_blank']]);
      assert.deepStrictEqual(await a('.tp-detail a'), [['PR #12', LINKS.pr + '12', '_blank'], ['0123abc', LINKS.commit + '0123abc', '_blank']]);
      assert.match(await text(page, '.tp-detail >> nth=1'), /rebase onto base at head 0123abc, not deadbeef1234/, 'the text is kept, the other hex word is left alone');
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'no sideways scroll on a phone');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('UI-29 a project without a forge URL shows plain text', async () => {
    const { context, page } = await open(browser, daemon, '#task/nolnk?section=activity');
    try {
      assert.strictEqual(await page.locator('.tp-meta a, .tp-detail a').count(), 0);
      assert.match(await text(page, '.tp-meta'), /feat\/lnk · PR #12 · head 0123abc/);
    } finally { await context.close(); }
  });

  await t.test('phone: a red gate names its cause in the pill and the Now sentence', async () => {
    for (const [id, pill, sentence] of [['g-review', 'review open', /Review not ready yet/], ['g-conflict', 'conflict', /Merge conflict: the worker rebases/],
      ['g-ci', 'CI red', /CI red: the worker fixes it/]]) {
      const { context, page } = await open(browser, daemon, '#task/' + id, TOUCH);
      try {
        assert.strictEqual(await page.locator('#taskpage .row .pill').first().innerText(), pill, id);
        assert.match(await text(page, '#taskpage'), sentence, id);
        assert.ok(!/abc1234/.test(await page.locator('.pill').first().innerText()), 'no hash in a pill');
      } finally { await context.close(); }
    }
  });

  await t.test('a done task shows its title, when it merged and the PR link, not an error', async () => {
    const { context, page, errors } = await open(browser, daemon, '#task/old1?section=details');
    try {
      assert.strictEqual(await page.locator('.tp-title').innerText(), 'An old merged task');
      assert.match(await text(page, '.now'), /merged 10:41/);
      assert.strictEqual(await page.locator('.now a[href="https://forge.test/p/pulls/9"]').count(), 1);
      assert.match(await text(page, '#taskpage'), /run 1 · done · feat\/old · PR #9/);
      assert.ok(!/not open|unknown task|error/i.test(await text(page, '#taskpage')));
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('OB-39 a task whose older events were pruned says so under its activity', async () => {
    for (const [id, want] of [['prn1', 'Older events pruned (14)'], ['old1', null]]) {
      const { context, page, errors } = await open(browser, daemon, '#task/' + id + '?section=activity');
      try {
        const n = await page.locator('.tp-pruned').count();
        assert.strictEqual(n, want ? 1 : 0, id);
        if (want) assert.strictEqual(await page.locator('.tp-pruned').innerText(), want);
        assert.deepStrictEqual(errors, []);
      } finally { await context.close(); }
    }
  });

  await t.test('an unknown id says so', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#task/nope', ready: '.tp-missing' });
    try {
      assert.match(await text(page, '.tp-missing'), /unknown task id: nope/);
    } finally { await context.close(); }
  });

  await t.test('phone: a row opens the page route, back returns to the list at its scroll position', async () => {
    const { context, page } = await open(browser, daemon, '#projects?open=p', { ...TOUCH, ready: '.mrow' });
    try {
      await page.locator('.mrow[data-id="bulk30"]').evaluate((n) => n.scrollIntoView({ block: 'center' }));
      const y = await page.evaluate(() => window.scrollY);
      assert.ok(y > 300, 'the list scrolls: ' + y);
      await page.locator('.mrow[data-id="bulk30"] button').tap();
      await page.waitForSelector('#taskpage[data-ready]');
      assert.strictEqual(await page.evaluate(() => location.hash), '#task/bulk30');
      assert.ok(await page.locator('#drawer').isHidden(), 'no sheet on a phone');
      await page.goBack();
      await page.waitForSelector('.mrow');
      assert.strictEqual(await page.evaluate(() => location.hash), '#projects?open=p');
      await page.waitForFunction((want) => Math.abs(window.scrollY - want) < 3, y);
    } finally { await context.close(); }
  });

  await t.test('phone: back from a deep link lands on the list', async () => {
    const { context, page } = await open(browser, daemon, '#task/run1', TOUCH);
    try {
      await page.locator('.tp-back').tap();
      await page.waitForSelector('.now-sec');
      assert.strictEqual(await page.evaluate(() => location.hash), '#now');
    } finally { await context.close(); }
  });

  await t.test('a question is answered on the page', async () => {
    for (const [name, ctx] of [['phone', TOUCH], ['desktop', {}]]) {
      daemon.posts.length = 0;
      const { context, page } = await open(browser, daemon, '#task/ask', ctx);
      try {
        const now = await text(page, '.now');
        assert.match(now, /Which store\?/, name);
        assert.ok(!/inbox|Needs you/.test(now), name + ': no pointer to the inbox');
        const sent = page.waitForResponse((r) => r.request().method() === 'POST');
        if (name === 'phone') {
          await page.locator('.now label', { hasText: 'postgres' }).tap();
          await page.locator('.now .send').tap();
        } else {
          await page.locator('.now button.opt', { hasText: 'postgres' }).click();
        }
        await sent;
        assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask/answer', body: { answer: '2', question_id: 'qq1', revision: 3 } }], name);
      } finally { await context.close(); }
    }
  });

  await t.test('the desktop inspector keeps its scroll to itself and never locks the page beside it (UI-R41)', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    try {
      await page.evaluate(() => document.querySelector('.node[data-id="ask"]').click());
      await page.waitForFunction(() => document.activeElement.id === 'drawer-title');
      assert.strictEqual(await page.locator('#drawer').evaluate((n) => getComputedStyle(n).overscrollBehaviorY), 'contain');
      assert.notStrictEqual(await page.evaluate(() => getComputedStyle(document.documentElement).overflowY), 'hidden');
      await page.keyboard.press('Escape');
      await page.waitForFunction(() => document.getElementById('drawer-title').textContent === 'Overview');
      assert.notStrictEqual(await page.evaluate(() => getComputedStyle(document.documentElement).overflowY), 'hidden');
    } finally { await context.close(); }
  });
});

const STEP_PROPS = ['display', 'border', 'color', 'backgroundColor', 'fontWeight'];
const stepStyles = (page, root) => page.locator(root + ' .stages > div').evaluateAll((ns, props) => ns.map((n) => {
  const cs = getComputedStyle(n);
  return { cls: n.className, ...Object.fromEntries(props.map((p) => [p, cs[p]])), top: n.getBoundingClientRect().top, w: cs.borderTopWidth, bt: cs.borderTopColor };
}), STEP_PROPS);
const cssVar = (page, name) => page.evaluate((n) => {
  const d = document.createElement('i'); d.style.color = 'var(' + n + ')'; document.body.append(d);
  const c = getComputedStyle(d).color; d.remove(); return c;
}, name);

// DRAWER_RUNNING is what main computes for the drawer's bar of a running task (light scheme), written down before the change.
const DRAWER_RUNNING = [
  { cls: 'past', display: 'block', border: '1px solid rgb(216, 216, 216)', color: 'rgb(79, 107, 90)', backgroundColor: 'rgba(0, 0, 0, 0)' },
  { cls: 'on', display: 'block', border: '1px solid rgba(0, 0, 0, 0)', color: 'rgb(29, 95, 209)', backgroundColor: 'rgb(227, 236, 253)' },
  { cls: '', display: 'block', border: '1px solid rgb(216, 216, 216)', color: 'rgb(102, 102, 102)', backgroundColor: 'rgba(0, 0, 0, 0)' },
  { cls: '', display: 'block', border: '1px solid rgb(216, 216, 216)', color: 'rgb(102, 102, 102)', backgroundColor: 'rgba(0, 0, 0, 0)' },
  { cls: '', display: 'block', border: '1px solid rgb(216, 216, 216)', color: 'rgb(102, 102, 102)', backgroundColor: 'rgba(0, 0, 0, 0)' },
  { cls: '', display: 'block', border: '1px solid rgb(216, 216, 216)', color: 'rgb(102, 102, 102)', backgroundColor: 'rgba(0, 0, 0, 0)' },
];

test('UI-T32 the task page step bar', async (t) => {
  const daemon = await stub();
  daemon.state.details.bad1 = { ...doneDetail, task: H.task('bad1', 'p', 'failed', { title: 'A failed task', prompt: 'x', branch: 'feat/bad' }), runs: [], events: [] };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('UI-T32 at 390 px the steps are in one row and the current step differs from a future one in border colour and weight', async () => {
    const { context, page } = await open(browser, daemon, '#task/run1?section=activity', TOUCH);
    try {
      const steps = await stepStyles(page, '#taskpage');
      assert.strictEqual(steps.length, 6);
      assert.strictEqual(new Set(steps.map((s) => s.top)).size, 1, 'one row');
      const cur = steps.find((s) => s.cls === 'on');
      const future = steps[steps.length - 1];
      assert.strictEqual(cur.w, '4px');
      assert.notStrictEqual(cur.bt, future.bt, 'border colour');
      assert.notStrictEqual(cur.fontWeight, future.fontWeight, 'weight');
      assert.strictEqual(cur.bt, await cssVar(page, '--s-running'));
      assert.strictEqual(await page.locator('#taskpage .stages > div.on').getAttribute('aria-current'), 'step');
    } finally { await context.close(); }
  });

  await t.test('UI-T32 a task that waits for the owner has the amber step', async () => {
    const { context, page } = await open(browser, daemon, '#task/ask?section=activity', TOUCH);
    try {
      const cur = (await stepStyles(page, '#taskpage')).find((s) => s.cls === 'on stuck');
      assert.ok(cur, 'the current step is stuck');
      const owner = await cssVar(page, '--s-owner');
      assert.strictEqual(cur.color, owner);
      assert.strictEqual(cur.bt, owner);
    } finally { await context.close(); }
  });

  await t.test('UI-T32 a failed task marks the failed step with the failed colour and its word', async () => {
    const { context, page } = await open(browser, daemon, '#task/bad1?section=activity', TOUCH);
    try {
      assert.match(await text(page, '#taskpage .stage-warn'), /failed/);
      const step = page.locator('#taskpage .stages > div[data-failed]');
      assert.strictEqual(await step.count(), 1);
      const failed = await cssVar(page, '--s-failed');
      assert.strictEqual(await step.evaluate((n) => getComputedStyle(n).color), failed);
      assert.strictEqual(await step.evaluate((n) => getComputedStyle(n).borderTopColor), failed);
      assert.strictEqual(await step.evaluate((n) => getComputedStyle(n, '::before').content), '"✗ "');
    } finally { await context.close(); }
  });

  await t.test('UI-T32 no sideways scroll at 320 px, light and dark', async () => {
    for (const colorScheme of ['light', 'dark']) {
      for (const id of ['run1', 'ask', 'bad1']) {
        const { context, page } = await open(browser, daemon, '#task/' + id + '?section=activity', { ...TOUCH, viewport: { width: 320, height: 640 }, colorScheme });
        try {
          assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth), id + ' ' + colorScheme);
          assert.ok(await page.locator('#taskpage .stages').evaluate((n) => n.scrollWidth <= n.clientWidth), id + ' bar ' + colorScheme);
        } finally { await context.close(); }
      }
    }
  });

  await t.test("UI-T32 the drawer's bar looks as before", async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]' });
    try {
      await page.evaluate(() => document.querySelector('.node[data-id="run1"]').click());
      await page.waitForSelector('#drawer .stages');
      const got = (await stepStyles(page, '#drawer')).map(({ cls, display, border, color, backgroundColor }) => ({ cls, display, border, color, backgroundColor }));
      assert.deepStrictEqual(got, DRAWER_RUNNING);
    } finally { await context.close(); }
  });
});
