'use strict';
// SCENARIOS UI-R13: the phone start page 'Now' and the one owner counter, in a real browser at 390 px.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const PHONE = { width: 390, height: 844 };
const run = (task, number, extra = {}) => ({ id: task + '-r' + number, task_id: task, number, state: 'running', started_at: new Date(Date.now() - 12 * 60000 - 5000).toISOString(), ...extra });

// A live-shaped day: a question, a go, a failed run, running and gating work, a dead wait, a hold, merged work.
function snapshotOf() {
  const tasks = [
    H.task('ask', 'p', 'needs_owner', { created_at: at(1) }), H.task('rdy', 'p', 'gating', { created_at: at(2), pr: 7,
      gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
    H.task('bad', 'p', 'failed', { created_at: at(3) }), H.task('run1', 'z', 'running', { created_at: at(4) }),
    H.task('gate1', 'z', 'gating', { created_at: at(5), gate_verdict: { gate: 'github', state: 'pending', ready: false, pr: 8, head: 'def5678', summary: 'CI runs' } }),
    H.task('down', 'p', 'queued', { after: ['bad'], created_at: at(6) }), H.task('red', 'z', 'gating', { created_at: at(7),
      gate_verdict: { gate: 'github', state: 'red', ready: false, pr: 9, head: '999aaaa', summary: 'RED: failed: build' } }),
    H.task('mrg', 'z', 'post_merge', { created_at: at(8) }), ...H.redGateTasks('z'),
  ];
  return H.snapshotOf({
    projects: ['z', 'p'], tasks,
    runs: [run('run1', 1), run('mrg', 1)],
    questions: [{ id: 'q1', task_id: 'ask', project: 'p', kind: 'choice', allow_text: false, question: 'Which store?', recommended: 1,
      options: [{ label: 'sqlite' }, { label: 'postgres' }], task_revision: 3, asked_at: at(1) }],
    merged_today: [{ id: 'm1', project: 'z', title: 'Shipped one', merged_at: at(10) }, { id: 'm2', project: 'p', title: 'Shipped two', merged_at: at(9) }],
    project_info: [{ name: 'z', max_parallel: 2, color: 'teal' }, { name: 'p', max_parallel: 1, color: 'blue' }],
  });
}

const texts = (page, sel) => page.locator(sel).evaluateAll((ns) => ns.filter((n) => n.getClientRects().length).map((n) => n.innerText.replace(/\s+/g, ' ').trim()));

test('UI-R13 the phone start page Now', async (t) => {
  const live = { snap: snapshotOf };
  const daemon = await H.startDaemon({ snapshot: () => live.snap() });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const open = (hash = '') => H.openPage(browser, daemon.base, { hash, ready: '.now', viewport: PHONE, hasTouch: true, isMobile: true });

  await t.test('the phone opens on Now with its sections in the fixed order, Today above Projects (UI-R20)', async () => {
    const { context, page, errors } = await open();
    try {
      assert.deepStrictEqual(await texts(page, '.now-sec > h2'), ['Needs you', 'Running', 'Gate & merge', 'Being fixed', 'Queued', 'Done', 'Today', 'Projects']);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('Needs you lists the owner items and a review link; the counter is the row count', async () => {
    const { context, page } = await open();
    try {
      const rows = await texts(page, '#now-needs .now-row');
      assert.strictEqual(rows.length, 3, rows.join(' | ')); // question, go, failed
      assert.match(rows[0], /Which store\?/);
      assert.strictEqual(await page.locator('#now-needs a.now-review').count(), 1);
      assert.strictEqual(await page.locator('#needs-tab .count').innerText(), '3');
      assert.strictEqual(await page.locator('#needs-btn').isVisible(), false, 'the phone has the tab, not the header button');
    } finally { await context.close(); }
  });

  await t.test('UI-R41 Running and Gate & merge show project, state and duration; Being fixed holds the non-owner attention', async () => {
    const { context, page } = await open();
    try {
      const running = await texts(page, '#now-running .now-row');
      assert.strictEqual(running.length, 1, running.join(' | '));
      assert.match(running[0], /z .*Task run1 .*running .*12m/);
      const gate = await texts(page, '#now-gate .now-row');
      assert.strictEqual(gate.length, 2, gate.join(' | ')); // gating and merging (red CI is being fixed)
      assert.ok(gate.some((r) => /mrg/.test(r) && /merging/.test(r)));
      assert.ok(gate.some((r) => /gate1/.test(r)));
      const stuck = await texts(page, '#now-watch .now-row');
      assert.ok(stuck.some((r) => /red/.test(r) && /CI red/.test(r)), stuck.join(' | '));
      assert.ok(stuck.some((r) => /down/.test(r) && /will not finish/.test(r)), stuck.join(' | '));
    } finally { await context.close(); }
  });

  await t.test('a red gate names its cause in the Being fixed rows: review open, conflict, CI red', async () => {
    const { context, page } = await open();
    try {
      const stuck = await texts(page, '#now-watch .now-row');
      const row = (id) => stuck.find((r) => r.includes('Task ' + id));
      assert.match(row('g-review'), /review open/);
      assert.match(row('g-review'), /Review not ready yet/);
      assert.match(row('g-conflict'), /conflict/);
      assert.match(row('g-conflict'), /Merge conflict: the worker rebases/);
      assert.match(row('g-ci'), /CI red/);
      assert.deepStrictEqual(stuck.filter((r) => /CI red/.test(r)).map((r) => /Task (\w[\w-]*)/.exec(r)[1]).sort(), ['g-ci', 'red']);
      assert.ok(stuck.every((r) => !/abc1234/.test(r)), 'no commit hash in a row');
    } finally { await context.close(); }
  });

  await t.test('UI-R41 Queued shows the next task and the way to the Queue', async () => {
    live.snap = () => { const s = snapshotOf(); s.tasks.push(H.task('q1', 'p', 'queued', { created_at: at(20) }), H.task('q2', 'p', 'queued', { created_at: at(21) })); return H.snapshotOf(s); };
    const { context, page } = await open();
    try {
      const rows = await texts(page, '#now-queued .now-row');
      assert.strictEqual(rows.length, 1, rows.join(' | '));
      assert.match(rows[0], /Task q1 .*next .*1 more queued/);
      assert.strictEqual(await page.locator('#now-queued a.now-queue').getAttribute('href'), '#queue');
      assert.ok((await page.locator('#now-queued a.now-queue').boundingBox()).height >= 44);
    } finally { live.snap = snapshotOf; await context.close(); }
  });

  await t.test('Done lists the merges of today newest first', async () => {
    const { context, page } = await open();
    try {
      const rows = await texts(page, '#now-merged .now-row');
      assert.strictEqual(rows.length, 2);
      assert.match(rows[0], /Shipped one/);
    } finally { await context.close(); }
  });

  // n merges, deliberately out of order: the page sorts by merged_at, not by snapshot order.
  const mergedSnap = (n) => () => {
    const s = snapshotOf();
    s.merged_today = Array.from({ length: n }, (_, i) => ({ id: 'mm' + i, project: 'z', title: 'Merge ' + i, merged_at: at(100 + ((i * 7) % n)) }));
    return s;
  };
  const feed = async (page, snapFn) => {
    live.snap = snapFn;
    await page.evaluate(async () => (await import('/app.js')).refresh());
  };
  const newest = (n) => 'Merge ' + [...Array(n).keys()].reduce((a, b) => (((b * 7) % n) > ((a * 7) % n) ? b : a));
  const phone = { viewport: PHONE };
  const tablet = { viewport: { width: 820, height: 1180 } };

  for (const [name, vp] of [['390x844', phone], ['820x1180', tablet]]) {
    await t.test('UI-R13 Merged today folds to the newest five at ' + name, async () => {
      live.snap = mergedSnap(8);
      const { context, page } = await H.openPage(browser, daemon.base, { hash: '', ready: '.now', hasTouch: true, isMobile: true, ...vp });
      try {
        const rows = await texts(page, '#now-merged .now-row');
        assert.strictEqual(rows.length, 5, rows.join(' | '));
        assert.match(rows[0], new RegExp(newest(8) + '\\b'));
        const btn = page.locator('#now-merged button.now-more');
        assert.strictEqual(await btn.innerText(), 'Show all 8');
        assert.strictEqual(await btn.getAttribute('aria-expanded'), 'false');
        assert.ok((await btn.boundingBox()).height >= 44);
        assert.deepStrictEqual(await texts(page, '.now-tile[data-section="merged"]'), ['8 Done']);
        await btn.click();
        assert.strictEqual(await page.locator('#now-merged .now-row').count(), 8);
        assert.strictEqual(await btn.getAttribute('aria-expanded'), 'true');
        assert.strictEqual(await btn.innerText(), 'Show newest 5');
        await feed(page, mergedSnap(9));
        await page.waitForFunction(() => document.querySelectorAll('#now-merged .now-row').length === 9);
        assert.strictEqual(await page.locator('#now-merged button.now-more').getAttribute('aria-expanded'), 'true');
        await page.locator('#now-merged button.now-more').click();
        assert.strictEqual(await page.locator('#now-merged .now-row').count(), 5);
      } finally { live.snap = snapshotOf; await context.close(); }
    });
  }

  await t.test('UI-R13 a long day keeps Projects within two screens at 390x844', async () => {
    live.snap = mergedSnap(70);
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '', ready: '.now', viewport: PHONE, hasTouch: true, isMobile: true });
    try {
      const top = await page.evaluate(() => document.getElementById('now-projects').getBoundingClientRect().top + window.scrollY);
      assert.ok(top < 2200, 'projects top ' + top);
    } finally { live.snap = snapshotOf; await context.close(); }
  });

  await t.test('UI-R13 five or fewer merges show no button', async () => {
    for (const n of [3, 5]) {
      live.snap = mergedSnap(n);
      const { context, page } = await H.openPage(browser, daemon.base, { hash: '', ready: '.now', viewport: PHONE, hasTouch: true, isMobile: true });
      try {
        assert.strictEqual(await page.locator('#now-merged .now-row').count(), n);
        assert.strictEqual(await page.locator('#now-merged .now-more').count(), 0);
      } finally { live.snap = snapshotOf; await context.close(); }
    }
  });

  await t.test('an empty section keeps one line instead of vanishing', async () => {
    live.snap = () => H.snapshotOf({ projects: ['p'] });
    const { context, page } = await open();
    try {
      assert.deepStrictEqual(await texts(page, '.now-empty'), [
        'Nothing needs you. A question or a PR waiting for your go shows up here.',
        'Nothing is running. Queued tasks start when a worker slot is free.',
        'Nothing is at the gate. A PR whose run finished shows up here.',
        'Nothing is being fixed. A red PR the worker repairs shows up here.',
        'Nothing is queued. Add a task with fanin task add.',
        'Nothing merged today. Merged PRs are listed here.',
      ]);
    } finally { live.snap = snapshotOf; await context.close(); }
  });

  await t.test('no element says Stuck, the section and tile use the warn tone with 4.5:1 contrast in both schemes', async () => {
    const { context, page } = await open();
    try {
      assert.strictEqual(await page.getByText('Stuck', { exact: true }).count(), 0);
      const warn = await page.evaluate(() => { const p = document.createElement('i'); p.style.color = 'var(--warn)'; document.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; });
      assert.strictEqual(await page.locator('.now-tile[data-section="watch"] b').evaluate((n) => getComputedStyle(n).color), warn);
      assert.strictEqual(await page.locator('#now-watch .now-state').first().evaluate((n) => getComputedStyle(n).color), warn);
      for (const scheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme: scheme });
        for (const sel of ['.now-tile[data-section="watch"] b', '#now-watch .now-state']) {
          const ratio = await H.contrastOf(page, sel);
          assert.ok(ratio >= 4.5, `${sel} ${scheme} ${ratio}`);
        }
      }
    } finally { await context.close(); }
  });

  await t.test('a summary tile jumps to its section', async () => {
    const { context, page } = await open();
    try {
      assert.deepStrictEqual(await texts(page, '.now-tile'), ['3 Needs you', '1 Running', '2 Gate & merge', '5 Being fixed', '0 Queued', '2 Done']);
      await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
      await page.locator('.now-tile[data-section="needs"]').tap();
      await page.waitForFunction(() => document.getElementById('now-needs').getBoundingClientRect().top < 100);
    } finally { await context.close(); }
  });

  await t.test('the tab bar has Now, Projects, Queue, Decisions and Hosts only with host data; 13 px labels, icons', async () => {
    const { context, page } = await open();
    try {
      assert.deepStrictEqual(await texts(page, '.tabbar a'), ['Now 3 need you', 'Projects', 'Queue', 'Decisions']);
      assert.strictEqual(await page.locator('.tabbar a:visible .tab-icon').count(), 4);
      assert.strictEqual(await page.locator('.tabbar a .tab-label').first().evaluate((n) => getComputedStyle(n).fontSize), '13px');
      live.snap = () => H.snapshotOf({ hosts: [{ name: 'h1', state: 'up' }] });
      await page.reload();
      await page.waitForSelector('.now');
      assert.deepStrictEqual(await texts(page, '.tabbar a'), ['Now 0 need you', 'Projects', 'Queue', 'Decisions', 'Hosts']);
    } finally { live.snap = snapshotOf; await context.close(); }
  });

  await t.test('state is colour plus word, the project colour a narrow bar beside the name', async () => {
    const { context, page } = await open();
    try {
      const row = page.locator('#now-running .now-row', { hasText: 'run1' });
      assert.strictEqual(await row.locator('.now-state').innerText(), 'running');
      assert.ok(await row.locator('.now-bar').evaluate((n) => n.getBoundingClientRect().width) <= 6);
      const fit = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
      assert.ok(fit, 'no horizontal scroll at 390 px');
    } finally { await context.close(); }
  });

  await t.test('the old routes #inbox and #board land on Now', async () => {
    for (const hash of ['#inbox', '#board']) {
      const { context, page } = await open(hash);
      try { assert.strictEqual(await page.evaluate(() => location.hash), '#now', hash); } finally { await context.close(); }
    }
  });

  await t.test('UI-R13 U7 the drawer stage bar shows where a failed task stopped, with the failure as its own marker', async () => {
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#projects', ready: '.mproj', viewport: PHONE, hasTouch: true, isMobile: true });
    try {
      await page.locator('.chain-fold').first().tap();
      await page.locator('.mrow[data-id="bad"] button').tap();
      await page.locator('#taskpage .stages').waitFor();
      assert.strictEqual(await page.locator('#taskpage .stages div.on').innerText(), 'queued');
      assert.match(await page.locator('#taskpage .stage-warn').innerText(), /failed/);
    } finally { await context.close(); }
  });

  await t.test('UI-R13 D9 slots over capacity take the warning color and name the reason', async () => {
    live.snap = () => {
      const s = snapshotOf();
      s.project_info[1].slots_note = '2 workers run but max_parallel is 1';
      return s;
    };
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1280, height: 800 } });
    try {
      const over = page.locator('.slots.over, .muted.over').first();
      await over.waitFor();
      assert.strictEqual(await over.getAttribute('title'), '2 workers run but max_parallel is 1');
      const color = await over.evaluate((n) => getComputedStyle(n).color);
      const warn = await page.evaluate(() => { const n = document.createElement('i'); n.style.color = getComputedStyle(document.documentElement).getPropertyValue('--warn'); document.body.append(n); const c = getComputedStyle(n).color; n.remove(); return c; });
      assert.strictEqual(color, warn);
    } finally { live.snap = snapshotOf; await context.close(); }
  });
});
