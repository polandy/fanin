'use strict';
// SCENARIOS UI-R23, UI-R60: the "new task" form checks the request live through POST /api/v1/tasks/check, picks paths
// from the repo tree and queues through POST /api/v1/tasks only when intake accepts it or the owner confirms its
// warnings, in a real browser.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const TOUCH_MIN = 44;
const DESKTOP = { width: 1280, height: 800 };
const PHONE = { width: 390, height: 844 };
const ADD = '/api/v1/tasks';
const CHECK = '/api/v1/tasks/check';
const FULL = 'Add the thing.\nTests: e2e.\nDocs: ui.md.\nRecommended model: opus';
const TREE = {
  '': [{ path: 'docs/', dir: true, files: 3 }, { path: 'internal/', dir: true, files: 9 }, { path: 'README.md' }],
  'internal/api/w': [{ path: 'internal/api/web/', dir: true, files: 2 }, { path: 'internal/api/waiting.go' }],
  'internal/api/web/': [{ path: 'internal/api/web/app.js' }, { path: 'internal/api/web/newtask.js' }],
};

const snapshotOf = () => H.snapshotOf({
  projects: ['p', 'q', 'remote'],
  project_info: [
    { name: 'p', max_parallel: 1, paused: false, color: 'blue', models: ['opus', 'sonnet'], serial_parallel: 'lanes', lanes: ['ui', 'core'] },
    { name: 'q', max_parallel: 1, paused: false, color: 'teal', models: ['sonnet'] },
    { name: 'remote', max_parallel: 1, paused: false, color: 'teal', host: 'nuc' },
  ],
  tasks: [H.task('dep-1', 'p', 'running'), H.task('dep-2', 'p', 'queued')],
  board: [H.emptyBoard('p'), H.emptyBoard('q'), H.emptyBoard('remote')],
});

const created = (id) => ({ status: 201, body: H.task(id, 'p', 'queued') });
const warn = (code) => ({ code, message: code + ' message' });

// thinOf is a fake intake check: no allowed_paths and a text without a Tests: line warn, a strict project refuses.
const thinOf = (body, strict = false) => {
  const warnings = [];
  if (!(body.allowed_paths || []).length) warnings.push(warn('no_allowed_paths'));
  if (!/Tests:/.test(body.task || '')) warnings.push(warn('no_tests'));
  return { status: 200, body: { warnings, strict, ...(body.project === 'p' ? { lane: (body.allowed_paths || []).length ? 'ui' : 'core' } : {}) } };
};

// answer routes the fake daemon's POSTs: the check to check(body), the add to add(body).
const answer = ({ check = thinOf, add = () => created('p-new') } = {}) => (e) => (e.url === CHECK ? check(e.body) : add(e.body));

async function setup(t, command, viewport = DESKTOP) {
  const daemon = await H.startDaemon({ snapshot: snapshotOf, command });
  daemon.state.paths = (project, prefix) => (project === 'remote'
    ? { status: 409, body: H.apiError('conflict', 'intake: no repo tree: project remote runs on host nuc; type the paths') }
    : { entries: TREE[prefix] || [], prefix, truncated: false });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page } = await H.openPage(browser, daemon.base, { hash: '#new', ready: '#newtask', viewport, hasTouch: viewport.width < 700, isMobile: viewport.width < 700 });
  t.after(() => context.close());
  return { daemon, page };
}

const fieldError = (page, field) => page.locator('.field-err[data-field="' + field + '"]');
const adds = (daemon) => daemon.posts.filter((p) => p.url === ADD).map((p) => p.body);
const submit = (page) => page.locator('#newtask button[type=submit]');
const checked = (page, state) => page.locator('#nt-check[data-state="' + state + '"]').waitFor();
const codes = (page) => page.locator('#nt-check li[data-code]').evaluateAll((ls) => ls.map((l) => l.dataset.code));

async function addPath(page, value) {
  await page.locator('#nt-paths').fill(value);
  await page.locator('#nt-paths').press('Enter');
}

test('UI-R60 a task intake accepts queues with model, paths, lane and waits', async (t) => {
  const { daemon, page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('p');
  assert.deepStrictEqual(await page.locator('#newtask [name=model] option').evaluateAll((os) => os.map((o) => o.value)), ['', 'opus', 'sonnet']);
  await page.locator('#newtask [name=model]').selectOption('opus');
  await page.locator('#newtask [name=text]').fill(FULL);
  await page.locator('#newtask [name=priority]').selectOption('high');
  await addPath(page, 'internal/api/web/');
  await page.locator('#nt-after').fill('dep-1');
  await page.locator('#nt-after').press('Enter');
  await page.locator('#newtask [name=lane]').selectOption('ui');
  await checked(page, 'ok');
  await page.locator('#nt-check').getByText('Intake accepts this task.').waitFor();
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0);
  assert.strictEqual(await submit(page).innerText(), 'Queue task');
  await submit(page).click();
  await page.waitForFunction(() => location.hash === '#task/p-new');
  assert.deepStrictEqual(adds(daemon), [{ project: 'p', task: FULL, priority: 'high', model: 'opus',
    allowed_paths: ['internal/api/web/'], lane: 'ui', after: ['dep-1'] }]);
  const last = daemon.posts.filter((p) => p.url === CHECK).pop().body;
  assert.deepStrictEqual(last, adds(daemon)[0], 'the last check saw the request that was queued');
  await page.locator('#done').getByText('p-new').waitFor();
});

test('UI-R60 IN-26 the warnings show live while typing and queue only after the owner confirms them, with accept_warnings', async (t) => {
  const { daemon, page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill('do it');
  await checked(page, 'warn');
  assert.deepStrictEqual(await codes(page), ['no_allowed_paths', 'no_tests']);
  assert.strictEqual(await submit(page).isDisabled(), true);
  await page.locator('#newtask [name=text]').fill('do it\nTests: e2e');
  await page.waitForFunction(() => document.querySelectorAll('#nt-check li[data-code]').length === 1);
  assert.deepStrictEqual(await codes(page), ['no_allowed_paths']);
  await page.locator('#nt-confirm').check();
  assert.strictEqual(await submit(page).innerText(), 'Queue with 1 warning');
  await addPath(page, 'docs/');
  await checked(page, 'ok');
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0, 'a changed finding list drops the confirm');
  await page.locator('#newtask .nt-chip button[aria-label="Remove docs/"]').click();
  await checked(page, 'warn');
  assert.strictEqual(await page.locator('#nt-confirm').isChecked(), false, 'the confirm is asked again');
  assert.strictEqual(adds(daemon).length, 0);
  await page.locator('#nt-confirm').check();
  await submit(page).click();
  await page.waitForFunction(() => location.hash === '#task/p-new');
  assert.deepStrictEqual(adds(daemon), [{ project: 'q', task: 'do it\nTests: e2e', priority: 'normal', accept_warnings: true }]);
});

test('UI-R60 a strict project shows the findings as refusals with nothing to confirm', async (t) => {
  const { daemon, page } = await setup(t, answer({ check: (b) => thinOf(b, true) }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill('do it');
  await checked(page, 'strict');
  assert.deepStrictEqual(await codes(page), ['no_allowed_paths', 'no_tests']);
  await page.locator('#nt-check').getByText('refuses thin tasks').waitFor();
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0);
  assert.strictEqual(await submit(page).isDisabled(), true);
  assert.strictEqual(adds(daemon).length, 0);
});

test('UI-R60 IN-32 a rerouted task queues without a confirm and shows what moved it', async (t) => {
  const check = () => ({ status: 200, body: { strict: true, queues: true,
    warnings: [warn('too_wide'), warn('weak_rerouted')] } });
  const { daemon, page } = await setup(t, answer({ check }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'ok');
  assert.deepStrictEqual(await codes(page), ['too_wide']);
  await page.locator('#nt-check').getByText('weak_rerouted message').waitFor();
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0);
  await submit(page).click();
  await page.waitForFunction(() => location.hash !== '#new');
  assert.strictEqual(adds(daemon)[0].accept_warnings, undefined);
});

test('UI-R60 IN-32 a rerouted task with thin findings asks for the confirm', async (t) => {
  const check = () => ({ status: 200, body: { strict: false,
    warnings: [warn('no_docs'), warn('too_wide'), warn('weak_rerouted')] } });
  const { page } = await setup(t, answer({ check }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'warn');
  assert.strictEqual(await page.locator('#nt-confirm').count(), 1);
  assert.strictEqual(await submit(page).isDisabled(), true);
});

test('UI-R60 IN-31 a task that is not ready for a weak worker names the worker and offers no confirm', async (t) => {
  const check = (b) => { const r = thinOf(b, true); r.body.weak_kind = 'local'; return r; };
  const { page } = await setup(t, answer({ check }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill('do it');
  await checked(page, 'strict');
  await page.locator('#nt-check').getByText('not ready for the weak worker kind local; fix the findings or split the task').waitFor();
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0);
  assert.strictEqual(await submit(page).isDisabled(), true);
});

test('UI-R60 an invalid scope path is refused at the paths field and nothing is queued', async (t) => {
  const msg = 'intake: invalid task request: allowed_paths: scope: invalid allowed_paths: entry "../secrets/key" has a .. segment; name a path inside the repo';
  const check = (b) => ((b.allowed_paths || []).some((p) => p.startsWith('../')) ? { status: 400, body: H.apiError('bad_request', msg) } : thinOf(b));
  const { daemon, page } = await setup(t, answer({ check }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await addPath(page, '../secrets/key');
  await fieldError(page, 'paths').getByText(msg).waitFor();
  await checked(page, 'refused');
  assert.strictEqual(await page.locator('#nt-paths').getAttribute('aria-invalid'), 'true');
  assert.strictEqual(await submit(page).isDisabled(), true);
  assert.strictEqual(await page.locator('#nt-confirm').count(), 0);
  await page.locator('#newtask .nt-chip button[aria-label="Remove ../secrets/key"]').click();
  await checked(page, 'warn');
  assert.strictEqual(await fieldError(page, 'paths').count(), 0);
  assert.strictEqual(adds(daemon).length, 0);
});

test('UI-R60 the path picker browses the repo tree', async (t) => {
  const { daemon, page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#nt-paths').focus();
  await page.locator('#nt-paths-list [role=option]').first().waitFor();
  assert.deepStrictEqual(await page.locator('#nt-paths-list [role=option]').evaluateAll((os) => os.map((o) => o.dataset.path)), ['docs/', 'internal/', 'README.md']);
  await page.locator('#nt-paths').fill('internal/api/w');
  await page.locator('#nt-paths-list [data-path="internal/api/web/"]').waitFor();
  assert.strictEqual(await page.locator('#nt-paths').getAttribute('aria-expanded'), 'true');
  await page.locator('#nt-paths').press('ArrowDown');
  assert.strictEqual(await page.locator('#nt-paths').getAttribute('aria-activedescendant'), await page.locator('#nt-paths-list [data-path="internal/api/web/"]').getAttribute('id'));
  await page.locator('#nt-paths').press('Enter');
  assert.strictEqual(await page.locator('#nt-paths').inputValue(), 'internal/api/web/', 'Enter on a folder opens it');
  await page.locator('#nt-paths-list [data-path="internal/api/web/newtask.js"]').click();
  await page.locator('#newtask .nt-chip').getByText('internal/api/web/newtask.js').waitFor();
  assert.strictEqual(await page.locator('#nt-paths').inputValue(), '');
  await page.locator('#nt-paths').fill('docs/**');
  await page.locator('#nt-paths-add').click();
  await page.locator('#newtask .nt-chip').getByText('docs/**').waitFor();
  await page.locator('#nt-paths').press('Escape');
  assert.strictEqual(await page.locator('#nt-paths').getAttribute('aria-expanded'), 'false');
  const reads = daemon.state.pathReads.map((r) => r.prefix);
  assert.ok(reads.includes('') && reads.includes('internal/api/w') && reads.includes('internal/api/web/'), JSON.stringify(reads));
  assert.ok(daemon.state.pathReads.every((r) => r.project === 'p'));
});

test('UI-R60 a remote project has no tree: the paths field says so and takes typed paths', async (t) => {
  const { page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('remote');
  await page.locator('#nt-paths').focus();
  await page.locator('#nt-paths-note').getByText('runs on host nuc').waitFor();
  assert.strictEqual(await page.locator('#nt-paths-list [role=option]').count(), 0);
  await addPath(page, 'internal/gate/');
  await page.locator('#newtask .nt-chip').getByText('internal/gate/').waitFor();
});

test('UI-R60 lane and model follow the chosen project', async (t) => {
  const { page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'warn');
  assert.deepStrictEqual(await page.locator('#newtask [name=lane] option').evaluateAll((os) => os.map((o) => o.value)), ['', 'ui', 'core']);
  await page.locator('#newtask [name=lane] option[value=""]').getByText('From the paths (core)').waitFor({ state: 'attached' });
  await page.locator('#newtask [name=project]').selectOption('remote');
  assert.strictEqual(await page.locator('#newtask [name=lane]').count(), 0, 'a project without lanes has no lane field');
  assert.deepStrictEqual(await page.locator('#newtask [name=model] option').evaluateAll((os) => os.map((o) => o.value)), ['']);
});

test('UI-R23 the shape picks the body key and the after field suggests the snapshot tasks', async (t) => {
  const { daemon, page } = await setup(t, answer({ add: () => created('p-ask') }));
  const options = await page.locator('#nt-after-list option').evaluateAll((os) => os.map((o) => o.value));
  assert.deepStrictEqual(options, ['dep-1', 'dep-2']);
  assert.deepStrictEqual(await page.locator('#newtask [name=shape]').evaluateAll((rs) => rs.map((r) => r.value)), ['pr', 'analyze', 'plan']);
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=shape][value=analyze]').check();
  await page.locator('#newtask [name=text]').fill('why is it slow?');
  await checked(page, 'warn');
  await page.locator('#nt-confirm').check();
  await submit(page).click();
  await page.waitForFunction(() => location.hash === '#task/p-ask');
  assert.deepStrictEqual(adds(daemon), [{ project: 'q', analyze: 'why is it slow?', priority: 'normal', accept_warnings: true }]);
});

test('UI-R23 an unknown project is shown at the project field and keeps the text', async (t) => {
  const msg = 'intake: unknown project: "p"; configured: z';
  const { page } = await setup(t, answer({ check: () => ({ status: 404, body: H.apiError('not_found', msg) }) }));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('keep me');
  await fieldError(page, 'project').getByText(msg).waitFor();
  assert.strictEqual(await page.locator('#newtask [name=text]').inputValue(), 'keep me');
  assert.strictEqual(await page.evaluate(() => location.hash), '#new');
  assert.strictEqual(await page.locator('#newtask [name=project]').getAttribute('aria-invalid'), 'true');
  assert.strictEqual(await submit(page).isDisabled(), true);
});

test('UI-R23 a bad after id is shown at the after field and the form stays', async (t) => {
  const msg = 'intake: invalid task request: after "nope" is no task; list the tasks with \'fanin task list\'';
  const check = (b) => ((b.after || []).includes('nope') ? { status: 400, body: H.apiError('bad_request', msg) } : thinOf(b));
  const { page } = await setup(t, answer({ check }));
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('x');
  await page.locator('#nt-after').fill('nope');
  await page.locator('#nt-after').press('Enter');
  await fieldError(page, 'after').getByText(msg).waitFor();
  assert.strictEqual(await fieldError(page, 'text').count(), 0);
  assert.strictEqual(await page.locator('.nt-chip').count(), 1);
});

test('UI-R60 a refusal of the add itself stays on the form', async (t) => {
  const msg = 'intake: invalid task request: more than one of task, analyze and plan; give exactly one';
  const { daemon, page } = await setup(t, answer({ check: () => ({ status: 200, body: { warnings: [] } }), add: () => ({ status: 400, body: H.apiError('bad_request', msg) }) }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'ok');
  await submit(page).click();
  await fieldError(page, 'text').getByText(msg).waitFor();
  assert.strictEqual(adds(daemon).length, 1);
  assert.strictEqual(await page.evaluate(() => location.hash), '#new');
});

test('UI-R60 a failed check keeps Queue closed and says why', async (t) => {
  const { page } = await setup(t, answer({ check: () => ({ status: 500, body: H.apiError('internal', 'store unreadable') }) }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'failed');
  await page.locator('#nt-check').getByText('store unreadable').waitFor();
  assert.strictEqual(await submit(page).isDisabled(), true);
});

test('UI-R23 Queue stays closed without a project and a text, and no check is sent', async (t) => {
  const { daemon, page } = await setup(t, answer());
  assert.strictEqual(await submit(page).isDisabled(), true);
  await page.locator('#newtask [name=project]').selectOption('p');
  await checked(page, 'idle');
  assert.strictEqual(await submit(page).isDisabled(), true);
  assert.strictEqual(daemon.posts.length, 0);
});

test('UI-R60 the form works on the phone layout', async (t) => {
  const { daemon, page } = await setup(t, answer({ add: () => created('p-ph') }), PHONE);
  await page.locator('#newtask [name=project]').selectOption('p');
  await page.locator('#newtask [name=text]').fill('from the phone');
  await checked(page, 'warn');
  await page.locator('#nt-paths').fill('internal/api/w');
  await page.locator('#nt-paths-list [role=option]').first().waitFor();
  for (const sel of ['[name=project]', '[name=model]', '[name=text]', '[name=priority]', '[name=lane]', '#nt-paths', '#nt-paths-add', '#nt-paths-list [role=option]', '#nt-after', '#nt-confirm-label', 'button[type=submit]']) {
    const box = await page.locator('#newtask ' + sel).first().boundingBox();
    assert.ok(box.height >= TOUCH_MIN, sel + ' is ' + box.height + ' px high');
    assert.ok(box.x >= 0 && box.x + box.width <= PHONE.width, sel + ' sits inside the screen');
  }
  await page.locator('#nt-paths').fill('');
  await page.locator('#nt-confirm').check();
  await submit(page).click();
  await page.waitForFunction(() => location.hash === '#task/p-ph');
  assert.strictEqual(adds(daemon)[0].task, 'from the phone');
  await page.goto(page.url().split('#')[0] + '#now');
  await page.locator('#more').click();
  await page.locator('#more-menu a[href="#new"]').click();
  await page.locator('#newtask').waitFor();
});

test('UI-R60 the filled form with warnings, chips and the open picker never scrolls sideways', async (t) => {
  const long = 'internal/a-very-long-directory-name-that-goes-on/and-on-and-on/with-a-file-name-to-match.go';
  for (const viewport of O.VIEWPORTS) {
    await t.test(`${viewport.width}x${viewport.height}`, async (t2) => {
      const { page } = await setup(t2, answer({ check: () => ({ status: 200, body: { warnings: [warn('short_text'), { code: 'no_recommended_model', message: 'no ' + long + ' line; add one so the model fits the task' }] } }) }), viewport);
      await page.locator('#newtask [name=project]').selectOption('p');
      await page.locator('#newtask [name=text]').fill('x');
      await addPath(page, long);
      await checked(page, 'warn');
      await page.locator('#nt-paths').fill('internal/api/w');
      await page.locator('#nt-paths-list [role=option]').first().waitFor();
      await O.assertNoSidewaysScroll(page, `#new at ${viewport.width}px`);
    });
  }
});

test('UI-R60 a pending check is painted while typing and keeps focus and caret', async (t) => {
  let release;
  const held = new Promise((r) => { release = r; });
  const { daemon, page } = await setup(t, answer({ check: (b) => (b.task === FULL + ' more' ? held.then(() => thinOf(b)) : thinOf(b)) }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await addPath(page, 'docs/');
  await checked(page, 'ok');
  assert.strictEqual(await submit(page).isDisabled(), false);
  await page.locator('#newtask [name=text]').focus();
  await page.keyboard.press('End');
  await page.keyboard.press('Control+End');
  await page.keyboard.type(' more');
  await page.locator('#nt-check[data-pending="true"]').waitFor();
  await page.locator('#nt-check h3').getByText('checking…').waitFor();
  assert.strictEqual(await submit(page).isDisabled(), true, 'Queue waits for the pending check');
  assert.strictEqual(await page.locator('#newtask [name=text]').inputValue(), FULL + ' more', 'every key landed in the text');
  assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'nt-text');
  release();
  await page.locator('#nt-check[data-state="ok"][data-pending="false"]').waitFor();
  await page.locator('#nt-live').getByText('Intake accepts this task.').waitFor({ state: 'attached' });
  assert.strictEqual(await page.evaluate(() => [document.activeElement.id, document.activeElement.selectionStart]).then(([id, at]) => id + ':' + at), 'nt-text:' + (FULL + ' more').length);
  assert.strictEqual(adds(daemon).length, 0);
});

test('UI-R60 the shape radios keep keyboard focus through a change and a settled check', async (t) => {
  const { page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await checked(page, 'warn');
  await page.locator('#nt-shape-pr').focus();
  await page.keyboard.press('ArrowRight');
  assert.strictEqual(await page.locator('#nt-shape-analyze').isChecked(), true);
  assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'nt-shape-analyze');
  await page.locator('#nt-check[data-pending="false"]').waitFor();
  assert.strictEqual(await page.evaluate(() => document.activeElement.id), 'nt-shape-analyze', 'a settled check keeps the focus');
});

test('UI-R60 Queue chips a typed path that was not added and checks again before it sends', async (t) => {
  const { daemon, page } = await setup(t, answer());
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(FULL);
  await addPath(page, 'docs/');
  await checked(page, 'ok');
  await page.locator('#nt-paths').fill('internal/gate/');
  await submit(page).click();
  await page.locator('#newtask .nt-chip').getByText('internal/gate/').waitFor();
  assert.strictEqual(adds(daemon).length, 0, 'the first click adds the path and does not queue');
  await page.locator('#nt-check[data-state="ok"][data-pending="false"]').waitFor();
  assert.deepStrictEqual(daemon.posts.filter((p) => p.url === CHECK).pop().body.allowed_paths, ['docs/', 'internal/gate/']);
  await submit(page).click();
  await page.waitForFunction(() => location.hash === '#task/p-new');
  assert.deepStrictEqual(adds(daemon)[0].allowed_paths, ['docs/', 'internal/gate/']);
});

test('UI-R60 typing and a settled check keep the same textarea with its scroll and resized height', async (t) => {
  const long = FULL + '\n' + Array.from({ length: 40 }, (_, i) => 'line ' + i).join('\n');
  let release;
  const held = new Promise((r) => { release = r; });
  const { page } = await setup(t, answer({ check: (b) => (b.task === long + ' more' ? held.then(() => thinOf(b)) : thinOf(b)) }));
  await page.locator('#newtask [name=project]').selectOption('q');
  await page.locator('#newtask [name=text]').fill(long);
  await checked(page, 'warn');
  await page.locator('#newtask [name=text]').evaluate((a) => { window.ntArea = a; a.style.height = '300px'; a.focus(); a.setSelectionRange(a.value.length, a.value.length); });
  await page.keyboard.type(' more');
  await page.locator('#nt-check[data-pending="true"]').waitFor();
  const before = await page.evaluate(() => window.ntArea.scrollTop);
  assert.ok(before > 0, 'the long text is scrolled to the caret');
  release();
  await page.locator('#nt-check[data-state="warn"][data-pending="false"]').waitFor();
  const after = await page.locator('#newtask [name=text]').evaluate((a) => ({ same: a === window.ntArea, top: a.scrollTop, height: a.style.height, value: a.value }));
  assert.deepStrictEqual(after, { same: true, top: before, height: '300px', value: long + ' more' });
  assert.strictEqual(await page.evaluate(() => document.activeElement === window.ntArea), true);
});
