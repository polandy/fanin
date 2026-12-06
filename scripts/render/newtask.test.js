'use strict';
// SCENARIOS UI-R23: the "new task" form posts POST /api/v1/tasks and shows the API's refusals at the field, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const TOUCH_MIN = 44;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { width: 390, height: 844 };

const snapshotOf = () => H.snapshotOf({
  projects: ['p', 'q'],
  tasks: [H.task('dep-1', 'p', 'running'), H.task('dep-2', 'p', 'queued')],
  board: [H.emptyBoard('p'), H.emptyBoard('q')],
});

const created = (id) => ({ status: 201, body: H.task(id, 'p', 'queued') });

async function setup(t, command, viewport = DESKTOP) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf, command });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page } = await H.openPage(browser, daemon.base, { hash: '#new', ready: '#newtask', viewport });
  t.after(() => context.close());
  return { daemon, page };
}

const fieldError = (page, field) => page.locator('.field-err[data-field="' + field + '"]');

test('UI-R23 a successful add posts the task, shows its id and opens the task page', async (t) => {
  const { daemon, page } = await setup(t, () => created('p-new'));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('add the thing');
  await page.locator('#newtask [name=priority]').selectOption('high');
  await page.locator('#nt-after').fill('dep-1');
  await page.locator('#nt-after').press('Enter');
  await page.locator('#nt-after').fill('dep-2');
  await page.locator('#newtask button[type=submit]').click();
  await page.waitForFunction(() => location.hash === '#task/p-new');
  assert.deepStrictEqual(daemon.posts.map((p) => [p.url, p.body]), [['/api/v1/tasks',
    { project: 'p', task: 'add the thing', priority: 'high', after: ['dep-1', 'dep-2'] }]]);
  await page.locator('#done').getByText('p-new').waitFor();
});

test('UI-R23 the shape picks the body key and the after field suggests the snapshot tasks', async (t) => {
  const { daemon, page } = await setup(t, () => created('p-ask'));
  const options = await page.locator('#nt-after-list option').evaluateAll((os) => os.map((o) => o.value));
  assert.deepStrictEqual(options, ['dep-1', 'dep-2']);
  assert.deepStrictEqual(await page.locator('#newtask [name=shape]').evaluateAll((rs) => rs.map((r) => r.value)), ['pr', 'analyze', 'plan']);
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=shape][value=analyze]').check();
  await page.locator('#newtask [name=text]').fill('why is it slow?');
  await page.locator('#newtask button[type=submit]').click();
  await page.waitForFunction(() => location.hash === '#task/p-ask');
  assert.deepStrictEqual(daemon.posts.map((p) => p.body), [{ project: 'q', analyze: 'why is it slow?', priority: 'normal' }]);
});

test('UI-R23 an unknown project is shown at the project field and keeps the text', async (t) => {
  const msg = 'intake: unknown project: "p"; configured: z';
  const { page } = await setup(t, () => ({ status: 404, body: H.apiError('not_found', msg) }));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('keep me');
  await page.locator('#newtask button[type=submit]').click();
  await fieldError(page, 'project').getByText(msg).waitFor();
  assert.strictEqual(await page.locator('#newtask [name=text]').inputValue(), 'keep me');
  assert.strictEqual(await page.evaluate(() => location.hash), '#new');
  assert.strictEqual(await page.locator('#newtask [name=project]').getAttribute('aria-invalid'), 'true');
});

test('UI-R23 a bad after id is shown at the after field and the form stays', async (t) => {
  const msg = 'intake: invalid task request: after "nope" is no task; list the tasks with \'fanin task list\'';
  const { page } = await setup(t, () => ({ status: 400, body: H.apiError('bad_request', msg) }));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('x');
  await page.locator('#nt-after').fill('nope');
  await page.locator('#newtask button[type=submit]').click();
  await fieldError(page, 'after').getByText(msg).waitFor();
  assert.strictEqual(await fieldError(page, 'text').count(), 0);
  assert.strictEqual(await page.locator('.nt-chip').count(), 1);
});

test('UI-R23 an empty text is refused by the API at the text field', async (t) => {
  const msg = 'intake: invalid task request: no task text; give the task, the analysis question or the plan goal';
  const { page } = await setup(t, () => ({ status: 400, body: H.apiError('bad_request', msg) }));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask button[type=submit]').click();
  await fieldError(page, 'text').getByText(msg).waitFor();
});

test('UI-R23 the form works on the phone layout', async (t) => {
  const { daemon, page } = await setup(t, () => created('p-ph'), PHONE);
  assert.strictEqual(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true);
  for (const sel of ['[name=project]', '[name=text]', '[name=priority]', '#nt-after', 'button[type=submit]']) {
    const box = await page.locator('#newtask ' + sel).boundingBox();
    assert.ok(box.height >= TOUCH_MIN, sel + ' is ' + box.height + ' px high');
    assert.ok(box.x >= 0 && box.x + box.width <= PHONE.width, sel + ' sits inside the screen');
  }
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('from the phone');
  await page.locator('#newtask button[type=submit]').click();
  await page.waitForFunction(() => location.hash === '#task/p-ph');
  assert.strictEqual(daemon.posts[0].body.task, 'from the phone');
  await page.goto(page.url().split('#')[0] + '#now');
  await page.locator('#more').click();
  await page.locator('#more-menu a[href="#new"]').click();
  await page.locator('#newtask').waitFor();
});
