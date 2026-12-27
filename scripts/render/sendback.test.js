'use strict';
// SCENARIOS MG-51: the gated question's "Send it back" takes a text in the web UI's answer form: picking it opens a
// field, it sends the option with the text and never without one, by mouse and by touch, without sideways scroll.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const { at } = H;
const DESKTOP = { width: 1280, height: 800 };
const TOUCH = { hasTouch: true, isMobile: true };
const PHONE_HASH = '#pipeline?open=p';
const NOTE = 'the rate limit guard got looser; add the failure test';
const FIELD = 'textarea[name=opt-text]';

// snapshotOf is the gated task with its question; ask and version change it so a refresh repaints, open: false drops
// the question.
function snapshotOf({ ask = 'Makefile loosens a guard', version = 'test', open = true } = {}) {
  return H.snapshotOf({
    version,
    projects: ['p'],
    tasks: [H.task('gate', 'p', 'gating', { created_at: at(0), pr: 7,
      gate_verdict: { gate: 'github', state: 'green', ready: true, pr: 7, head: 'abc1234', summary: 'CI green; Makefile loosens a guard' } })],
    project_info: [{ name: 'p', max_parallel: 2, paused: false, color: 'blue' }],
    questions: open ? [H.question('qg', 'gate', { kind: 'gated', allow_text: false, recommended: 1, asked_at: at(5),
      question: 'p: PR #7 is green and waits for your go: ' + ask,
      options: [{ label: 'Go', description: 'the go for this PR head' }, { label: 'Leave it', description: 'no change' },
        { label: 'Send it back', description: 'send the worker your text as a finding', free_text: true }] })] : [],
    board: [H.emptyBoard('p')],
  });
}

// repaintWith serves snap and refreshes the page, then waits until the view shows its question text, or with the
// question gone until the view no longer shows the old one.
async function repaintWith(page, daemon, snap, scope) {
  daemon.state.snapshot = () => snap;
  await page.evaluate(async () => (await import('./app.js')).refresh());
  if (snap.questions.length) await page.locator(scope, { hasText: snap.questions[0].question }).first().waitFor();
  else await page.locator(scope + ' ' + FIELD).waitFor({ state: 'detached' });
}

const fieldState = (field) => field.evaluate((n) => ({ value: n.value, focused: n === document.activeElement, start: n.selectionStart,
  shown: !n.closest('form').hidden }));
const storedDrafts = (page) => page.evaluate(() => Object.keys(JSON.parse(localStorage.getItem('fanin-drafts') || '{}')));

const posted = (page) => page.waitForResponse((r) => r.request().method() === 'POST');
const pick = (page, id) => page.evaluate((i) => document.querySelector(`.node[data-id="${i}"]`).click(), id);
const want = { url: '/api/v1/tasks/gate/answer', body: { answer: '3', text: NOTE, question_id: 'qg', revision: 3 } };

test('MG-51 Send it back takes a text in the answer form', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('MG-51 mouse: the option opens a field and sends nothing until a text is typed', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page, errors }) => {
      daemon.posts.length = 0;
      await pick(page, 'gate');
      const now = page.locator('#drawer .now');
      await now.waitFor();
      assert.ok(await now.locator(FIELD).isHidden(), 'the field is closed before the option is picked');
      await now.locator('button.opt', { hasText: 'Send it back' }).click();
      const field = now.locator(FIELD);
      await field.waitFor();
      const submit = now.locator('form.opt-text button[type=submit]');
      assert.ok(await submit.isDisabled(), 'an empty text cannot be sent');
      assert.deepStrictEqual(daemon.posts, [], 'picking the option sends nothing');
      await field.fill('   ');
      assert.ok(await submit.isDisabled(), 'a blank text cannot be sent');
      await field.fill(NOTE);
      await Promise.all([posted(page), submit.click()]);
      assert.deepStrictEqual(daemon.posts.map(({ url, body }) => ({ url, body })), [want]);
      assert.deepStrictEqual(errors, []);
    });
  });

  await t.test('MG-51 touch: the radio shows the field and Send waits for the text', async () => {
    await H.withPage(browser, daemon.base, { hash: PHONE_HASH, ready: '.mproj', viewport: { width: 390, height: 844 }, ...TOUCH }, async ({ page }) => {
      daemon.posts.length = 0;
      await page.locator('.mrow[data-id="gate"] button').tap();
      const now = page.locator('#taskpage[data-ready] .now');
      await now.waitFor();
      await now.locator('label', { hasText: 'Send it back' }).tap();
      const send = page.locator('#taskpage .now .acts .send');
      assert.strictEqual((await send.innerText()).trim(), 'Send: Send it back');
      assert.ok(await send.isDisabled(), 'Send waits for the text');
      await now.locator(FIELD).fill(NOTE);
      assert.ok(await send.isEnabled(), 'a text enables Send');
      await Promise.all([posted(page), send.tap()]);
      assert.deepStrictEqual(daemon.posts.map(({ url, body }) => ({ url, body })), [want]);
    });
  });

  await t.test('MG-51 drawer: an opened field, its note, focus and caret survive a changed snapshot and a reload', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      try {
        await pick(page, 'gate');
        const now = page.locator('#drawer .now');
        await now.locator('button.opt', { hasText: 'Send it back' }).click();
        const field = now.locator(FIELD);
        await field.waitFor();
        await repaintWith(page, daemon, snapshotOf({ ask: 'first change', version: 'b' }), '#drawer');
        assert.deepStrictEqual(await fieldState(field), { value: '', focused: true, start: 0, shown: true }, 'an opened empty field stays open with focus');
        await field.fill(NOTE);
        await field.evaluate((n) => n.setSelectionRange(4, 4));
        await repaintWith(page, daemon, snapshotOf({ ask: 'second change', version: 'c' }), '#drawer');
        assert.deepStrictEqual(await fieldState(field), { value: NOTE, focused: true, start: 4, shown: true }, 'the note, focus and caret survive');
        await page.reload();
        await page.locator('#pipe[data-ready]').waitFor();
        await pick(page, 'gate');
        await field.waitFor();
        assert.strictEqual(await field.inputValue(), NOTE, 'a reload keeps the note');
        await repaintWith(page, daemon, snapshotOf({ version: 'd', open: false }), '#drawer');
        assert.deepStrictEqual(await storedDrafts(page), [], 'the note goes once its question closes');
      } finally { daemon.state.snapshot = snapshotOf; }
    });
  });

  await t.test('MG-51 task page: the note and its focus survive a changed snapshot', async () => {
    await H.withPage(browser, daemon.base, { hash: PHONE_HASH, ready: '.mproj', viewport: { width: 390, height: 844 }, ...TOUCH }, async ({ page }) => {
      try {
        await page.locator('.mrow[data-id="gate"] button').tap();
        const now = page.locator('#taskpage[data-ready] .now');
        await now.locator('label', { hasText: 'Send it back' }).tap();
        const field = now.locator(FIELD);
        await field.fill(NOTE);
        await field.evaluate((n) => n.setSelectionRange(4, 4));
        await repaintWith(page, daemon, snapshotOf({ ask: 'first change', version: 'b' }), '#taskpage');
        assert.deepStrictEqual(await fieldState(field), { value: NOTE, focused: true, start: 4, shown: true });
      } finally { daemon.state.snapshot = snapshotOf; await page.evaluate(() => localStorage.clear()); }
    });
  });

  await t.test('MG-51 touch: after a reload the typed note keeps Send it back picked, never Go', async () => {
    await H.withPage(browser, daemon.base, { hash: PHONE_HASH, ready: '.mproj', viewport: { width: 390, height: 844 }, ...TOUCH }, async ({ page }) => {
      daemon.posts.length = 0;
      await page.locator('.mrow[data-id="gate"] button').tap();
      await page.locator('#taskpage[data-ready] .now label', { hasText: 'Send it back' }).tap();
      await page.locator('#taskpage .now ' + FIELD).fill(NOTE);
      await page.reload();
      const now = page.locator('#taskpage[data-ready] .now');
      await now.locator(FIELD).waitFor();
      assert.strictEqual(await now.locator(FIELD).inputValue(), NOTE, 'the reload keeps the note');
      const send = page.locator('#taskpage .now .acts .send');
      assert.strictEqual((await send.innerText()).trim(), 'Send: Send it back', 'the note keeps its option picked');
      await Promise.all([posted(page), send.tap()]);
      assert.deepStrictEqual(daemon.posts.map(({ url, body }) => ({ url, body })), [want]);
    });
  });

  await t.test('MG-51 review: the note and its focus survive a changed snapshot', async () => {
    await H.withPage(browser, daemon.base, { hash: '#pipeline', ready: '#pipe[data-ready]', viewport: DESKTOP }, async ({ page }) => {
      try {
        await H.openNeeds(page);
        const now = page.locator('#review .now');
        await now.locator('button.opt', { hasText: 'Send it back' }).click();
        const field = now.locator(FIELD);
        await field.waitFor();
        await repaintWith(page, daemon, snapshotOf({ ask: 'first change', version: 'b' }), '#review');
        assert.deepStrictEqual(await fieldState(field), { value: '', focused: true, start: 0, shown: true }, 'an opened empty field stays open with focus');
        await field.fill(NOTE);
        await field.evaluate((n) => n.setSelectionRange(4, 4));
        await repaintWith(page, daemon, snapshotOf({ ask: 'second change', version: 'c' }), '#review');
        assert.deepStrictEqual(await fieldState(field), { value: NOTE, focused: true, start: 4, shown: true });
      } finally { daemon.state.snapshot = snapshotOf; await page.evaluate(() => localStorage.clear()); }
    });
  });

  for (const viewport of O.VIEWPORTS) {
    await t.test(`MG-51 the open field does not scroll sideways at ${viewport.width}x${viewport.height}`, async () => {
      const phone = viewport.width < 700;
      const opts = phone ? { hash: PHONE_HASH, ready: '.mproj', viewport, ...TOUCH } : { hash: '#pipeline', ready: '#pipe[data-ready]', viewport };
      await H.withPage(browser, daemon.base, opts, async ({ page }) => {
        if (phone) {
          await page.locator('.mrow[data-id="gate"] button').tap();
          await page.locator('#taskpage[data-ready] .now label', { hasText: 'Send it back' }).tap();
        } else {
          await pick(page, 'gate');
          await page.locator('#drawer .now button.opt', { hasText: 'Send it back' }).click();
        }
        await page.locator(FIELD).first().fill(NOTE);
        await O.assertNoSidewaysScroll(page, `Send it back at ${viewport.width}px`);
      });
    });
  }
});
