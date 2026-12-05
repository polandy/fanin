'use strict';
// SCENARIOS UI-15: the pipeline view's "Needs you" review mode, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const { at } = H;
const task = (id, state, extra = {}) => H.task(id, 'p', state, extra);
const question = (id, taskID, n) => H.question(id, taskID, { question: 'Question ' + id + '?', asked_at: at(n) });

// snapshotOf has seven items in queue order: q2 (older), q1, go:rdy, failed:bad, dead:dw, hold:h1, paused:z.
function snapshotOf() {
  const tasks = [
    task('ask1', 'needs_owner'), task('ask2', 'needs_owner'), task('bad', 'failed'), task('fix', 'running'),
    task('blk1', 'queued', { after: ['ask2'] }), task('blk2', 'queued', { after: ['ask2'] }),
    task('gone', 'canceled'), task('dw', 'queued', { after: ['gone'] }), task('down', 'queued', { after: ['bad'] }),
    task('rdy', 'gating', { pr: 7, gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green' } }),
  ];
  return H.snapshotOf({
    projects: ['p', 'z'], tasks,
    holds: [{ id: 'h1', project: 'p', kind: 'ci', reason: 'main is red', fix_task: 'fix', created_at: at(0) }],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }, { name: 'z', max_parallel: 1, paused: true, color: 'red' }],
    questions: [question('q1', 'ask1', 20), question('q2', 'ask2', 10)],
    board: [H.emptyBoard('p')],
  });
}

// stubDaemon applies each owner POST to its snapshot the way fanind would, so a refresh shows the item resolved.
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
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/resume$/))) {
      s.tasks.find((t) => t.id === m[1]).state = 'queued';
    } else if ((m = url.match(/^\/api\/v1\/tasks\/([^/]+)\/release$/))) {
      s.tasks.find((t) => t.id === m[1]).after = [];
    } else if ((m = url.match(/^\/api\/v1\/holds\/([^/]+)\/lift$/))) {
      s.holds = s.holds.filter((h) => h.id !== m[1]);
    } else if ((m = url.match(/^\/api\/v1\/projects\/([^/]+)\/resume$/))) {
      s.project_info.find((p) => p.name === m[1]).paused = false;
    }
    return null;
  };
  return { ...(await H.startDaemon({ snapshot: () => world.snap, command: apply })), world };
}

async function open(browser, daemon, viewport = { width: 1280, height: 700 }, extra = {}) {
  daemon.world.snap = snapshotOf();
  daemon.posts.length = 0;
  const opened = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready], .mproj', viewport, ...extra });
  await opened.page.waitForFunction(() => document.querySelector('#needs-btn .count').textContent === '7');
  return opened;
}

const pos = (page) => page.locator('#review .pos').innerText();
const cardKey = (page) => page.locator('#review .rcard').getAttribute('data-key');
const segs = (page) => page.locator('#review .bar i').evaluateAll((bs) => bs.map((b) => b.className.replace('seg', '').trim()));
const refresh = (page) => page.evaluate(async () => (await import('./app.js')).refresh());
// walk moves the review to item n (0-based) with the keys; the progress dots are no buttons.
const walk = async (page, n) => { while ((await pos(page)) !== (n + 1) + ' of 7') await page.keyboard.press('j'); };

test('UI-15 the Needs you review mode', async (t) => {
  const daemon = await stubDaemon();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('the header count is the queue length and the queue has the fixed order', async () => {
    const { context, page, errors } = await open(browser, daemon);
    try {
      assert.strictEqual(await page.locator('#needs-btn').innerText().then((s) => s.replace(/\s+/g, ' ')), 'Needs you 7');
      await H.openNeeds(page);
      await page.waitForSelector('#review:not([hidden])');
      const keys = [];
      for (let i = 0; i < 7; i++) {
        keys.push(await cardKey(page));
        await page.keyboard.press('j');
      }
      assert.deepStrictEqual(keys, ['q:q2', 'q:q1', 'go:rdy', 'failed:bad', 'dead:dw', 'hold:h1', 'paused:z']);
      assert.match(await page.locator('#review .rend').innerText(), /0 handled/);
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('an answered item resolves and the mode advances to the next pending one', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      assert.strictEqual(await pos(page), '1 of 7');
      await page.locator('#review .now button', { hasText: 'no' }).click();
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 7');
      assert.deepStrictEqual(daemon.posts, [{ url: '/api/v1/tasks/ask2/answer', body: { answer: '2', question_id: 'q2', revision: 3 } }]);
      assert.deepStrictEqual((await segs(page)).slice(0, 3), ['done', 'cur', 'pending']);
      await page.keyboard.press('k');
      assert.match(await page.locator('#review .rcard.resolved').innerText(), /Resolved: answered/);
      assert.strictEqual(await page.locator('#needs-btn .count').innerText(), '6');
    } finally { await context.close(); }
  });

  await t.test('later skips the item, the end offers the later items again', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await page.keyboard.press('l');
      assert.strictEqual(await cardKey(page), 'q:q1');
      assert.strictEqual((await segs(page))[0], 'later');
      // answer q1 (key 1), then everything after it is acted on or put off until the end
      await page.keyboard.press('1');
      await page.keyboard.press('Enter');
      await page.waitForFunction(() => document.querySelector('#review .rcard').dataset.key === 'go:rdy');
      for (let i = 0; i < 4; i++) await page.keyboard.press('l');
      await page.waitForFunction(() => document.querySelector('#review .rcard').dataset.key === 'paused:z');
      await page.keyboard.press('l');
      const end = page.locator('#review .rend');
      await end.waitFor();
      assert.match(await end.innerText(), /Done for now/);
      assert.match(await end.innerText(), /1 handled/);
      assert.match(await end.innerText(), /6 left for later/);
      await end.locator('button', { hasText: /later/i }).click();
      assert.strictEqual(await cardKey(page), 'q:q2');
      assert.strictEqual((await segs(page))[0], 'cur');
    } finally { await context.close(); }
  });

  await t.test('an item resolved elsewhere shows as resolved and does not move the position', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await page.keyboard.press('j');
      assert.strictEqual(await cardKey(page), 'q:q1');
      daemon.world.snap.questions = daemon.world.snap.questions.filter((q) => q.id !== 'q1');
      await refresh(page);
      await page.waitForSelector('#review .rcard.resolved');
      assert.match(await page.locator('#review .rcard').innerText(), /Resolved elsewhere/);
      assert.strictEqual(await pos(page), '2 of 7');
      assert.strictEqual(await page.locator('#needs-btn .count').innerText(), '6');
      assert.deepStrictEqual((await segs(page)).slice(0, 3), ['pending', 'done cur', 'pending']);
      // a new item arriving on a refresh is appended at the end
      daemon.world.snap.holds.push({ id: 'h2', project: 'p', kind: 'merge', reason: 'merge held', created_at: at(1) });
      await refresh(page);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 8');
      assert.strictEqual((await page.locator('#review .bar i').count()), 8);
      assert.strictEqual(await cardKey(page), 'q:q1');
    } finally { await context.close(); }
  });

  await t.test('UI-R11 a task that vanished between snapshots is done, and the walk goes on to the next item', async () => {
    const { context, page, errors } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await walk(page, 4);
      assert.strictEqual(await cardKey(page), 'dead:dw');
      daemon.world.snap.tasks = daemon.world.snap.tasks.filter((x) => x.id !== 'dw' && x.id !== 'gone');
      await refresh(page);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '6 of 7');
      assert.strictEqual(await cardKey(page), 'hold:h1');
      assert.deepStrictEqual(errors, []);
    } finally { await context.close(); }
  });

  await t.test('leaving the page with Esc goes back to the pipeline, and the other nav links leave it too', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await page.keyboard.press('j');
      await page.keyboard.press('Escape');
      await page.waitForSelector('#pipe[data-ready]');
      assert.strictEqual(await page.evaluate(() => location.hash), '#pipeline');
      assert.strictEqual(await page.locator('#review').count(), 0);
    } finally { await context.close(); }
  });

  await t.test('keys: go needs a second press, the keys walk the queue, o shows in the pipeline, Esc restores the view', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await walk(page, 2);
      assert.strictEqual(await cardKey(page), 'go:rdy');
      await page.keyboard.press('g');
      assert.deepStrictEqual(daemon.posts, [], 'the first g sends nothing');
      assert.match(await page.locator('#review .rmain button.go').innerText(), /Confirm/);
      await page.keyboard.press('g');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '4 of 7');
      assert.deepStrictEqual(daemon.posts.map((p) => p.url), ['/api/v1/tasks/rdy/go']);
      // failed item: key 1 resumes it
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '5 of 7');
      assert.deepStrictEqual(daemon.posts.map((p) => p.url).slice(1), ['/api/v1/tasks/bad/resume']);
      await page.keyboard.press('Escape');
      await page.waitForSelector('#review', { state: 'hidden' });

      await H.openNeeds(page);
      await page.keyboard.press('j');
      await page.keyboard.press('j');
      await page.keyboard.press('o');
      await page.waitForSelector('#review', { state: 'hidden' });
      await page.waitForSelector('#drawer[open]');
      assert.match(await page.locator('#drawer h2').innerText(), /Task/);
    } finally { await context.close(); }
  });

  await t.test('lift, resume project and release go through the owner API', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      await H.openNeeds(page);
      await walk(page, 4);
      assert.strictEqual(await cardKey(page), 'dead:dw');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '6 of 7');
      assert.match(await page.locator('#review .now').innerText(), /main is red/);
      await page.keyboard.press('1');
      assert.strictEqual(daemon.posts.length, 1, 'lift needs a second press');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '7 of 7');
      await page.keyboard.press('1');
      assert.strictEqual(daemon.posts.length, 2, 'project resume needs a second press');
      await page.keyboard.press('1');
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '1 of 7');
      assert.deepStrictEqual(daemon.posts, [
        { url: '/api/v1/tasks/dw/release', body: { drop_after: 'gone' } },
        { url: '/api/v1/holds/h1/lift', body: {} },
        { url: '/api/v1/projects/z/resume', body: {} },
      ]);
      assert.deepStrictEqual((await segs(page)).slice(4), ['done', 'done', 'done']);
    } finally { await context.close(); }
  });

  await t.test('phone: swipe moves, the buttons Previous, Later and Next are there', async () => {
    const { context, page } = await open(browser, daemon, { width: 390, height: 800 }, { hasTouch: true, isMobile: true });
    try {
      await page.locator('#needs-tab').tap();
      await page.locator('a.now-review').tap();
      assert.strictEqual(await pos(page), '1 of 7');
      const cdp = await context.newCDPSession(page);
      const flick = async (x0, x1) => {
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x0, y: 400 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x1, y: 405 }] });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      };
      await flick(300, 100);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '2 of 7');
      await flick(100, 300);
      await page.waitForFunction(() => document.querySelector('#review .pos').textContent === '1 of 7');
      await page.locator('#review .rnext').tap();
      assert.strictEqual(await pos(page), '2 of 7');
      await page.locator('#review .rlater').tap();
      assert.strictEqual(await pos(page), '3 of 7');
      await page.locator('#review .rprev').tap();
      assert.strictEqual(await pos(page), '2 of 7');
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
      assert.ok(fits, 'no horizontal overflow at 390 px');
    } finally { await context.close(); }
  });

  // UI-15 question card: the card names what it blocks and keeps its actions next to the options.
  const cardBoxes = (page) => page.evaluate(() => {
    const r = (e) => { const b = e.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, w: b.width, h: b.height }; };
    const opts = [...document.querySelectorAll('#review .rcard .options > *')];
    return {
      pill: r(document.querySelector('#review .rcard .pill')),
      card: r(document.querySelector('#review .rcard')),
      lastOpt: r(opts[opts.length - 1]),
      opts: opts.map(r),
      later: r(document.querySelector('#review .rcard .rlater')),
      acts: [...document.querySelectorAll('#review .rcard .rfoot button, #review .rcard .rfoot a')].map(r),
      show: [...document.querySelectorAll('#review a')].filter((a) => a.textContent === 'Show in the pipeline').length,
      openTask: document.body.innerText.includes('Open task'),
      blocks: [...document.querySelectorAll('#review .rcard .blocks a')].map((a) => [a.textContent, a.getAttribute('href')]),
      heading: document.querySelector('#review .rcard h2').textContent,
      overflow: document.documentElement.scrollWidth,
    };
  });

  for (const vp of [{ width: 1440, height: 900 }, { width: 1024, height: 768 }]) {
    await t.test('question card at ' + vp.width + ': narrow pill, blocks named, Later next to the options', async () => {
      const { context, page } = await open(browser, daemon, vp);
      try {
        await H.openNeeds(page);
        const b = await cardBoxes(page);
        assert.strictEqual(b.heading, 'Question q2?');
        assert.ok(b.pill.w < 160, 'pill width ' + b.pill.w);
        assert.ok(b.card.w <= 720, 'card width ' + b.card.w);
        assert.ok(b.later.top - b.lastOpt.bottom <= 32, 'Later sits ' + (b.later.top - b.lastOpt.bottom) + ' px below the options');
        assert.strictEqual(b.show, 1);
        assert.strictEqual(b.openTask, false);
        assert.deepStrictEqual(b.blocks, [['blk1', '#task/blk1'], ['blk2', '#task/blk2']]);
      } finally { await context.close(); }
    });
  }

  await t.test('question card on a phone: every option and action is 44 px high, nothing overflows', async () => {
    const { context, page } = await open(browser, daemon, { width: 390, height: 844 }, { hasTouch: true, isMobile: true });
    try {
      await page.goto(daemon.base + '/#needs');
      await page.locator('#review .rcard').waitFor();
      const b = await cardBoxes(page);
      assert.ok(b.opts.length >= 2);
      for (const o of [...b.opts, ...b.acts]) assert.ok(o.h >= 44, 'height ' + o.h);
      assert.ok(b.overflow <= 390, 'scrollWidth ' + b.overflow);
      assert.ok(b.later.top - b.lastOpt.bottom <= 32);
      const radio = await page.locator('#review .rcard input[type=radio]').first().evaluate((e) => e.getBoundingClientRect().width);
      assert.ok(radio >= 22, 'radio ' + radio);
    } finally { await context.close(); }
  });

  await t.test('an empty queue says so and the button stays', async () => {
    const { context, page } = await open(browser, daemon);
    try {
      const s = daemon.world.snap;
      s.questions = []; s.holds = []; s.project_info.forEach((p) => { p.paused = false; });
      s.tasks = s.tasks.filter((x) => !['bad', 'rdy', 'dw'].includes(x.id));
      await refresh(page);
      await page.waitForFunction(() => document.querySelector('#needs-btn .count').textContent === '0');
      await H.openNeeds(page);
      assert.match(await page.locator('#review .rend').innerText(), /Nothing needs you/);
      await page.keyboard.press('Enter');
      await page.waitForSelector('#review', { state: 'hidden' });
    } finally { await context.close(); }
  });
});
