'use strict';
// SCENARIOS UI-R29: the live view of a running task's worker, in a real browser against a stub daemon: the bottom sheet
// on a 390 px phone, the side panel on the desktop, its states and the stream lifecycle.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');

const NOW = new Date('2026-12-05T11:00:00Z');
const iso = (s) => new Date(s).toISOString();
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
const DESKTOP = { viewport: { width: 1440, height: 900 } };
const SCREEN = ['$ go test ./...', '⏺ Bash(go test ./internal/api)', '      12 +  added line', '      13 -  removed line', '✻ Thinking…', 'ok  internal/api'].join('\n');

const ev = (seq, type, at, detail = '') => ({ seq, type, project: 'p', task_id: 'run1', run_id: 'r1', at: iso(at), detail });

function snapshotOf() {
  return H.snapshotOf({
    tasks: [H.task('run1', 'p', 'running', { title: 'Watch a running worker', created_at: H.at(0) })],
    runs: [{ id: 'r1', task_id: 'run1', number: 1, state: 'working', branch: 'feat/live', started_at: iso('2026-12-05T10:22:00Z') }],
  });
}

async function stub() {
  const daemon = await H.startDaemon({ snapshot: snapshotOf });
  daemon.state.events.run1 = [ev(1, 'run_started', '2026-12-05T10:22:00Z'), ev(2, 'progress', '2026-12-05T10:50:00Z', 'running the api tests')];
  return daemon;
}

const open = (browser, daemon, ctx) => H.openPage(browser, daemon.base, { hash: '#task/run1?section=activity', ready: '#taskpage[data-ready]', clock: NOW, timezoneId: 'UTC', ...ctx });
const text = (page, sel) => page.locator(sel).innerText().then((s) => s.replace(/\s+/g, ' ').trim());
const frame = (t, viewers = 1) => ({ run_id: 'r1', text: t, at: NOW.toISOString(), viewers });

// startLive taps Live and waits for the first frame on screen.
async function startLive(page, daemon) {
  await page.locator('.tp-live').click();
  await page.waitForFunction(() => document.querySelector('#live-view .live-pill') !== null);
  await page.waitForSelector('#live-view[data-state="connecting"], #live-view[data-state="live"]');
  await daemon.liveUntil(() => daemon.liveOpen() === 1);
  daemon.liveSend('screen', frame(SCREEN));
  await page.waitForFunction(() => document.querySelector('#live-view')?.dataset.state === 'live');
}

const setHidden = (page, hidden) => page.evaluate((h) => {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (h ? 'hidden' : 'visible') });
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => h });
  document.dispatchEvent(new Event('visibilitychange'));
}, hidden);

test('UI-R29 the live view', async (t) => {
  const daemon = await stub();
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });

  await t.test('phone: a half-height sheet under the task header, no sideways scroll', async () => {
    const { context, page, errors } = await open(browser, daemon, { ...PHONE, hash: '#task/run1' });
    try {
      const btn = page.locator('.tp-live');
      assert.strictEqual(await btn.count(), 1, 'a running task has the Live button');
      assert.match(await btn.innerText(), /Live/);
      assert.strictEqual(await btn.locator('.live-dot').count(), 1, 'with the green dot');
      assert.strictEqual(daemon.liveOpen(), 0, 'nothing is read before the view opens');
      await startLive(page, daemon);
      const head = await page.locator('.tp-head').boundingBox();
      const sheet = await page.locator('#live-view').boundingBox();
      assert.ok(head.y + head.height <= sheet.y + 1, `the task header (bottom ${head.y + head.height}) stays visible above the sheet (top ${sheet.y})`);
      assert.ok(Math.abs(sheet.height - 422) <= 2, 'the sheet is half the screen high: ' + sheet.height);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'no horizontal page scroll');
      assert.match(await text(page, '#live-view .live-head'), /Live.*run1.*read-only/);
      assert.strictEqual(await text(page, '#live-view .live-pill'), 'Live');
      assert.match(await text(page, '#live-view .live-meta'), /working · 38 min · 1 viewer/);
      assert.strictEqual(await text(page, '#live-view .live-note'), 'NOTE running the api tests');
      assert.match(await text(page, '#live-view .live-foot'), /Read-only · nothing stored/);
      for (const sel of ['.live-wrap', '.live-full', '.live-close']) {
        const b = await page.locator('#live-view ' + sel).boundingBox();
        assert.ok(b.width >= 44 && b.height >= 44, sel + ' is a 44 px target');
      }
      const kinds = await page.locator('#live-view .live-term > span').evaluateAll((ns) => ns.map((n) => n.className));
      assert.deepStrictEqual(kinds, ['', 'tool', 'add', 'del', 'think', ''], 'tool calls, diff lines and thinking are tinted');
      const grab = page.locator('#live-view .live-grab');
      assert.strictEqual(await grab.getAttribute('aria-expanded'), 'false');
      await grab.click();
      assert.strictEqual(await grab.getAttribute('aria-expanded'), 'true', 'the handle makes it tall');
      assert.ok((await page.locator('#live-view').boundingBox()).height > 600, 'tall');
      await grab.click();
      await page.locator('#live-view .live-full').click();
      const full = await page.locator('#live-view').boundingBox();
      assert.ok(full.y <= 0 && full.height >= 843, 'full screen covers the screen');
      await page.locator('#live-view .live-full').click();
      assert.deepStrictEqual(errors, []);
    } finally {
      await page.locator('#live-view .live-close').click().catch(() => {});
      await daemon.liveUntil(() => daemon.liveOpen() === 0);
      await context.close();
    }
  });

  await t.test('wrap toggle, follow the bottom and jump to latest', async () => {
    const { context, page, errors } = await open(browser, daemon, PHONE);
    try {
      await startLive(page, daemon);
      const term = page.locator('#live-view .live-term');
      assert.strictEqual(await term.evaluate((n) => getComputedStyle(n).whiteSpace), 'pre-wrap', 'lines wrap by default');
      await page.locator('#live-view .live-wrap').click();
      assert.strictEqual(await term.evaluate((n) => getComputedStyle(n).whiteSpace), 'pre', 'the toggle scrolls sideways instead');
      assert.strictEqual(await page.locator('#live-view .live-wrap').getAttribute('aria-pressed'), 'false');
      const long = Array.from({ length: 120 }, (_, i) => 'line ' + i).join('\n');
      daemon.liveSend('screen', frame(long));
      await page.waitForFunction(() => document.querySelector('#live-view .live-term').textContent.includes('line 119'));
      assert.ok(await term.evaluate((n) => n.scrollTop + n.clientHeight >= n.scrollHeight - 2), 'it follows the bottom');
      await term.evaluate((n) => { n.scrollTop = 0; n.dispatchEvent(new Event('scroll')); });
      daemon.liveSend('screen', frame(long + '\nline 120'));
      await page.waitForSelector('#live-view .live-jump:not([hidden])');
      assert.strictEqual(await text(page, '#live-view .live-jump'), 'Jump to latest (1 new)');
      assert.strictEqual(await term.evaluate((n) => n.scrollTop), 0, 'scrolled up stays put');
      await page.locator('#live-view .live-jump').click();
      assert.ok(await term.evaluate((n) => n.scrollTop + n.clientHeight >= n.scrollHeight - 2), 'jump goes to the bottom');
      assert.ok(await page.locator('#live-view .live-jump').isHidden());
      assert.deepStrictEqual(errors, []);
    } finally {
      await page.locator('#live-view .live-close').click().catch(() => {});
      await daemon.liveUntil(() => daemon.liveOpen() === 0);
      await context.close();
    }
  });

  await t.test('paused while hidden, ended, closed and left', async () => {
    const { context, page, errors } = await open(browser, daemon, PHONE);
    try {
      const opens = daemon.state.liveOpens;
      const closes = daemon.state.liveCloses;
      await startLive(page, daemon);
      await setHidden(page, true);
      await daemon.liveUntil(() => daemon.state.liveCloses === closes + 1);
      await page.waitForFunction(() => document.querySelector('#live-view').dataset.state === 'paused');
      assert.strictEqual(await text(page, '#live-view .live-pill'), 'Paused');
      assert.match(await text(page, '#live-view .live-banner'), /Paused/);
      await setHidden(page, false);
      await daemon.liveUntil(() => daemon.state.liveOpens === opens + 2 && daemon.liveOpen() === 1);
      daemon.liveSend('screen', frame('back again'));
      await page.waitForFunction(() => document.querySelector('#live-view').dataset.state === 'live');
      daemon.liveSend('ended', { run_id: 'r1', state: 'succeeded' });
      daemon.liveEnd();
      await page.waitForFunction(() => document.querySelector('#live-view').dataset.state === 'ended');
      assert.strictEqual(await text(page, '#live-view .live-pill'), 'Ended');
      assert.match(await text(page, '#live-view .live-banner'), /Run ended/);
      assert.strictEqual(await text(page, '#live-view .live-term'), 'back again', 'the last screen stays');
      await page.locator('#live-view .live-close').click();
      assert.strictEqual(await page.locator('#live-view').count(), 0, 'close removes the view');

      await startLive(page, daemon);
      const before = daemon.state.liveCloses;
      await page.evaluate(() => { location.hash = '#now'; });
      await daemon.liveUntil(() => daemon.state.liveCloses === before + 1);
      assert.strictEqual(await page.locator('#live-view').count(), 0, 'leaving the task page ends the view');
      assert.deepStrictEqual(errors, []);
    } finally {
      await context.close();
    }
  });

  await t.test('full and error states offer a retry', async () => {
    const { context, page, errors } = await open(browser, daemon, PHONE);
    try {
      daemon.state.liveStatus = 503;
      await page.locator('.tp-live').click();
      await page.waitForFunction(() => document.querySelector('#live-view')?.dataset.state === 'full');
      assert.strictEqual(await text(page, '#live-view .live-pill'), 'Full');
      assert.match(await text(page, '#live-view .live-banner'), /Try again/);
      daemon.state.liveStatus = 200;
      await page.locator('#live-view .live-banner button').click();
      await daemon.liveUntil(() => daemon.liveOpen() === 1);
      daemon.liveSend('error', { code: 'internal', message: 'pane gone' });
      daemon.liveEnd();
      await page.waitForFunction(() => document.querySelector('#live-view').dataset.state === 'error');
      assert.match(await text(page, '#live-view .live-banner'), /pane gone.*Retry now/);
      await page.locator('#live-view .live-banner button').click();
      await daemon.liveUntil(() => daemon.liveOpen() === 1);
      daemon.liveSend('screen', frame('ok'));
      await page.waitForFunction(() => document.querySelector('#live-view').dataset.state === 'live');
      assert.deepStrictEqual(errors, []);
    } finally {
      daemon.state.liveStatus = 200;
      await page.locator('#live-view .live-close').click().catch(() => {});
      await daemon.liveUntil(() => daemon.liveOpen() === 0);
      await context.close();
    }
  });

  for (const colorScheme of ['light', 'dark']) {
    await t.test('desktop: a 480 px side panel beside a usable task page, ' + colorScheme, async () => {
      const { context, page, errors } = await open(browser, daemon, { ...DESKTOP, colorScheme });
      try {
        await startLive(page, daemon);
        const panel = await page.locator('#live-view').boundingBox();
        assert.ok(Math.abs(panel.width - 480) <= 1 && Math.abs(panel.x + panel.width - 1440) <= 1, 'a 480 px panel on the right: ' + JSON.stringify(panel));
        const tp = await page.locator('#taskpage').boundingBox();
        assert.ok(tp.x + tp.width <= panel.x + 1, 'the task page stays beside the panel, not under it');
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'no horizontal page scroll');
        const bg = await page.locator('#live-view .live-term').evaluate((n) => getComputedStyle(n).backgroundColor);
        assert.match(bg, /rgb\((\d|[1-4]\d),/, 'the terminal is dark: ' + bg);
        await page.locator('.tp-sec[data-sec="text"] .tp-sec-h').click();
        await page.locator('.tp-sec[data-sec="text"] .tp-text').waitFor();
        assert.deepStrictEqual(errors, []);
      } finally {
        await page.locator('#live-view .live-close').click().catch(() => {});
        await daemon.liveUntil(() => daemon.liveOpen() === 0);
        await context.close();
      }
    });
  }
});

// SCENARIOS OB-15: a run from after the progress record sends no progress event; the page reads its notes from the record.
test('OB-15 the task page reads the notes of a run from its progress record', async (t) => {
  const daemon = await H.startDaemon({ snapshot: () => {
    const snap = snapshotOf();
    snap.runs[0].progress = { at: iso('2026-12-05T10:58:00Z'), note: 'verify: test', notes: 9, recent: [
      { at: iso('2026-12-05T10:40:00Z'), note: 'verify: lint' }, { at: iso('2026-12-05T10:58:00Z'), note: 'verify: test' }] };
    return snap;
  } });
  daemon.state.events.run1 = [ev(1, 'run_started', '2026-12-05T10:22:00Z'), ev(2, 'token_usage', '2026-12-05T10:45:00Z', '9 tokens')];
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page, errors } = await open(browser, daemon, DESKTOP);
  try {
    assert.match(await text(page, '.tp-reports summary'), /^3 reports/, 'the kept notes join the reports');
    await page.locator('.tp-reports summary').click();
    const rows = await page.locator('.tp-reports li').allInnerTexts();
    assert.match(rows[0], /verify: test/, 'newest first');
    assert.match(rows[2], /verify: lint/);
    await startLive(page, daemon);
    assert.strictEqual(await text(page, '#live-view .live-note'), 'NOTE verify: test');
    assert.deepStrictEqual(errors, []);
  } finally {
    await page.locator('#live-view .live-close').click().catch(() => {});
    await daemon.liveUntil(() => daemon.liveOpen() === 0);
    await context.close();
  }
});

// SCENARIOS OB-15: a note is a quiet write with no stream event; the open page re-reads a live run's task on its
// cadence, so a note that lands after the read reaches the reports and the live view without a reload.
test('OB-15 an open task page shows a note that lands after its read', async (t) => {
  const NOTE_POLL_MS = 20000;
  let note = { at: iso('2026-12-05T10:58:00Z'), note: 'verify: test' };
  const kept = [{ at: iso('2026-12-05T10:40:00Z'), note: 'verify: lint' }];
  const daemon = await H.startDaemon({ snapshot: () => {
    const snap = snapshotOf();
    snap.runs[0].progress = { ...note, notes: kept.length + 1, recent: [...kept, note] };
    return snap;
  } });
  daemon.state.events.run1 = [ev(1, 'run_started', '2026-12-05T10:22:00Z')];
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  const { context, page, errors } = await open(browser, daemon, DESKTOP);
  try {
    assert.match(await text(page, '.tp-reports summary'), /^2 reports/);
    await startLive(page, daemon);
    assert.strictEqual(await text(page, '#live-view .live-note'), 'NOTE verify: test');
    kept.push(note);
    note = { at: iso('2026-12-05T11:00:00Z'), note: 'verify: pass' };
    const reads = daemon.state.taskReads.length;
    await page.clock.runFor(NOTE_POLL_MS - 1000);
    assert.strictEqual(daemon.state.taskReads.length, reads, 'no read before the cadence');
    await Promise.all([page.waitForResponse((r) => r.url().includes('/api/v1/tasks/run1')), page.clock.runFor(1000)]);
    await page.waitForFunction(() => /verify: pass/.test(document.querySelector('#live-view .live-note')?.textContent || ''));
    assert.match(await text(page, '.tp-reports summary'), /^3 reports/, 'the new note joins the reports');
    assert.deepStrictEqual(errors, []);
  } finally {
    await page.locator('#live-view .live-close').click().catch(() => {});
    await daemon.liveUntil(() => daemon.liveOpen() === 0);
    await context.close();
  }
});
