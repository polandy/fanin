'use strict';
// SCENARIOS IN-13: a queued task that never started is edited on its page, with a diff preview before Save, on the phone
// and the desktop, in a real browser against a stub daemon.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const DESKTOP = { viewport: { width: 1280, height: 800 } };
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const OLD_TEXT = 'add the edit command\nwith tests for the queued task';
const NEW_TEXT = 'add the edit command\nwith tests for the queued and the started task';
const STARTED = 'intake: edit task "q1": intake: task is not editable: task "q1" has started its first run; queue a replacement and cancel this one with --replacement';

const snapshotOf = () => H.snapshotOf({
  tasks: [
    H.task('q1', 'p', 'queued', { title: 'Edit me', prompt: OLD_TEXT, priority: 'normal', editable: true }),
    H.task('r1', 'p', 'running'),
  ],
});

const edits = [{ seq: 1, at: '2026-12-05T10:00:00Z', actor: 'owner', fields: ['text', 'model'],
  before: { title: 'Edit me', text: 'the first text', model: 'opus', priority: 'normal', after: [] } }];

async function setup(t, ctx, command) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf, command });
  daemon.state.details.q1 = { task: snapshotOf().tasks[0], edits };
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page } = await H.openPage(browser, daemon.base, { hash: '#task/q1?section=text', ready: '#taskpage[data-ready]', ...ctx });
  t.after(() => context.close());
  return { daemon, page };
}

const noSideScroll = (page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);

for (const [name, ctx] of [['desktop', DESKTOP], ['phone', PHONE]]) {
  test(`IN-13 ${name}: Edit opens the editor, Preview shows the diff and Save sends only the changed fields`, async (t) => {
    const { daemon, page } = await setup(t, ctx, () => ({ status: 200, body: { task: snapshotOf().tasks[0], fields: ['text', 'priority'], warnings: [] } }));
    await page.locator('#taskpage .now button.edit').click();
    await page.locator('#te-text').fill(NEW_TEXT);
    await page.locator('#te-priority').selectOption('high');
    await page.locator('.te-form button[type=submit]').click();
    const ins = await page.locator('.te-diff .ins').allInnerTexts();
    const del = await page.locator('.te-diff .del').allInnerTexts();
    assert.deepStrictEqual([ins.map((s) => s.trim()), del.map((s) => s.trim())],
      [['+ with tests for the queued and the started task'], ['- with tests for the queued task']]);
    assert.strictEqual(await page.locator('.te-change[data-field=priority]').innerText().then((s) => s.replace(/\s+/g, ' ')), 'Priority normal → high');
    assert.ok(await noSideScroll(page), 'the preview fits the viewport');
    await page.locator('.te button.send').click();
    await page.locator('.te').waitFor({ state: 'detached' });
    assert.deepStrictEqual(daemon.posts.map((p) => [p.method, p.url, p.body]),
      [['PATCH', '/api/v1/tasks/q1', { task: NEW_TEXT, priority: 'high' }]]);
  });

  test(`IN-13 ${name}: a refusal keeps the edit and shows the API's reason`, async (t) => {
    const { page } = await setup(t, ctx, () => ({ status: 409, body: H.apiError('conflict', STARTED) }));
    await page.locator('#taskpage .now button.edit').click();
    await page.locator('#te-title').fill('A new title');
    await page.locator('.te-form button[type=submit]').click();
    await page.locator('.te button.send').click();
    await page.locator('.te .field-err').getByText('--replacement').waitFor();
    assert.strictEqual(await page.locator('#te-title').inputValue(), 'A new title');
    assert.ok(await noSideScroll(page), 'the editor fits the viewport');
  });
}

test('IN-13 the history lists the edits with the text before, and a started task offers no Edit', async (t) => {
  const { page } = await setup(t, PHONE);
  await page.locator('.tp-edits > summary').click();
  assert.match(await page.locator('.te-entry > p').innerText(), /owner changed text, model/);
  await page.locator('.te-entry details > summary').click();
  assert.match(await page.locator('.te-before').innerText(), /the first text/);
  await page.evaluate(() => { location.hash = '#task/r1'; });
  await page.locator('#taskpage[data-ready] .tp-title').getByText('Task r1').waitFor();
  assert.strictEqual(await page.locator('#taskpage button.edit').count(), 0);
});

// The real API of the render fixture: a queued task that never started is editable and shows its edit history.
for (const [name, ctx] of [['desktop', DESKTOP], ['phone', PHONE]]) {
  test(`IN-13 ${name}: the fixture fanind renders the Edit action, the preview and the history`, async (t) => {
    const browser = await chromium.launch();
    t.after(() => browser.close());
    const { context, page } = await H.openPage(browser, H.fixtureBase(), { hash: '#task/fanin-cutover-3?section=text', ready: '#taskpage[data-ready]', ...ctx });
    t.after(() => context.close());
    assert.match(await page.locator('.tp-edits > summary').innerText(), /Edits \(1\)/);
    assert.ok(!(await page.locator('#taskpage').innerText()).split('\n').includes('null'), 'an empty section draws nothing');
    await page.locator('#taskpage .now button.edit').click();
    await page.locator('#te-text').fill('post_merge_fail: hold_merges or stop_all per project.\nA test per mode.');
    await page.locator('.te-form button[type=submit]').click();
    assert.deepStrictEqual(await page.locator('.te-diff .ins').allInnerTexts().then((l) => l.map((s) => s.trim())), ['+ A test per mode.']);
    assert.ok(await noSideScroll(page), 'the preview fits the viewport');
    await page.locator('.te button.te-close').click();
    await page.locator('.te').waitFor({ state: 'detached' });
  });
}
