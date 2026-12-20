'use strict';
// SCENARIOS UI-R22: resume, release and project pause as buttons, one primary plus a More menu, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const REFUSED = { status: 409, body: H.apiError('conflict', 'task bad is not resumable: it is done') };
const VIEWPORTS = [[1440, 900], [1024, 768], [390, 844]];

function snapshotOf() {
  return H.snapshotOf({
    projects: ['p'],
    tasks: [H.task('bad', 'p', 'failed'), H.task('gone', 'p', 'canceled'),
      H.task('dw', 'p', 'queued', { after: ['gone'], attention: { kind: 'dead_wait', reason: 'waits for gone', owner: true, dead: ['gone'] } }),
      H.task('run', 'p', 'running')],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    board: [H.emptyBoard('p')],
  });
}

async function setup(t, command, viewport) {
  const flags = { refuse: false };
  const daemon = await H.startDaemon({ snapshot: snapshotOf, command: (e) => (flags.refuse && command ? command(e) : null) });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  return { daemon, flags, browser, viewport };
}

const taskPage = (browser, base, id, viewport) => H.openPage(browser, base, { hash: '#task/' + id, ready: '.now', viewport });

test('UI-R22 a failed task shows one primary Resume and Cancel only in the menu', async (t) => {
  const { daemon, browser } = await setup(t);
  const { context, page } = await taskPage(browser, daemon.base, 'bad', { width: 1280, height: 800 });
  t.after(() => context.close());
  assert.strictEqual(await page.locator('.now .acts > button').count(), 1);
  assert.strictEqual(await page.locator('.now .acts > button.resume').count(), 1);
  assert.strictEqual(await page.locator('.now > .acts button.danger, .now .acts button.danger').count(), 0);
  assert.strictEqual(await page.locator('.now details.more summary').count(), 1);
  await page.locator('.now details.more summary').click();
  assert.strictEqual(await page.locator('.now details.more button.danger').count(), 1);
  assert.strictEqual(await page.getByText('Reason (logged)').count(), 1);
});

test('UI-R22 resume sends the reason only when typed', async (t) => {
  const { daemon, browser } = await setup(t);
  const { context, page } = await taskPage(browser, daemon.base, 'bad', { width: 1280, height: 800 });
  t.after(() => context.close());
  daemon.posts.length = 0;
  await page.locator('input.reason').fill('flaky host');
  const resp = page.waitForResponse((r) => r.request().method() === 'POST');
  await page.locator('.now button.resume').click();
  await resp;
  assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/tasks/bad/resume', { reason: 'flaky host' }]]);
});

test('UI-R22 a refused resume shows the API message', async (t) => {
  const { daemon, flags, browser } = await setup(t, () => REFUSED);
  const { context, page } = await taskPage(browser, daemon.base, 'bad', { width: 1280, height: 800 });
  t.after(() => context.close());
  flags.refuse = true;
  await page.locator('.now button.resume').click();
  await page.getByText('task bad is not resumable: it is done').waitFor();
});

test('UI-R22 a dead wait shows Release with its reason, a running task no action', async (t) => {
  const { daemon, browser } = await setup(t);
  const { context, page } = await taskPage(browser, daemon.base, 'dw', { width: 1280, height: 800 });
  t.after(() => context.close());
  daemon.posts.length = 0;
  await page.locator('input.reason').fill('dep is gone');
  const resp = page.waitForResponse((r) => r.request().method() === 'POST');
  await page.locator('.now button.release').click();
  await resp;
  assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/tasks/dw/release', { drop_after: 'gone', reason: 'dep is gone' }]]);
  const run = await taskPage(browser, daemon.base, 'run', { width: 1280, height: 800 });
  t.after(() => run.context.close());
  assert.strictEqual(await run.page.locator('.now .acts button').count(), 0, 'a running task has no primary action');
  assert.deepStrictEqual((await run.page.locator('.now details.more .menu button').allTextContents()).map((s) => s.trim()), ['Cancel task'], 'only Cancel task, behind the menu (UI-R43)');
});

test('UI-R22 project pause sits behind the lane head menu and sends one request', async (t) => {
  const { daemon, browser } = await setup(t);
  const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: { width: 1440, height: 900 } });
  t.after(() => context.close());
  assert.strictEqual(await page.locator('.lanehead button:visible:has-text("Pause")').count(), 0);
  await page.locator('.lanehead details.project-menu summary').click();
  daemon.posts.length = 0;
  const resp = page.waitForResponse((r) => r.request().method() === 'POST');
  const b = page.locator('.lanehead details.project-menu button');
  await b.click();
  await b.click();
  await resp;
  assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/projects/p/pause', {}]]);
});

for (const [width, height] of VIEWPORTS) {
  test(`UI-R22 the lane head or card keeps its menu on one line at ${width}x${height}`, async (t) => {
    const { daemon, browser } = await setup(t);
    const { context, page } = await H.openPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready], .mproj', viewport: { width, height } });
    t.after(() => context.close());
    const h = page.locator('.mproj .mproj-h').first();
    if (width <= 1099 && (await h.getAttribute('aria-expanded')) !== 'true') await h.click();
    const summary = page.locator('details.project-menu summary').first();
    await summary.waitFor();
    const box = await summary.boundingBox();
    assert.ok(width > 1100 || box.height >= 44, `menu target is ${box.height}px high`);
    const head = await page.locator('.lanehead, .mproj-acts').first().boundingBox();
    assert.ok(head.height <= 44 + 1 || width < 500, `lane head is ${head.height}px high, so it wrapped`);
    assert.ok(box.x + box.width <= width, 'the menu button is inside the viewport');
  });
}
