'use strict';
// SCENARIOS UI-R45: no route scrolls sideways at 360, 390 and 1194 px unless an element is allowlisted with a reason.
const test = require('node:test');
const assert = require('node:assert');
const { chromium } = require('playwright');
const H = require('./helpers.js');
const O = require('./overflow.lib.test.js');

const PROJECTS = ['alpha', 'beta-service', 'gamma-long-project-name', 'delta', 'epsilon-web', 'zeta-ops', 'eta-infra', 'theta-data'];
const ROUTES = ['#now', '#projects', '#pipeline', '#queue', '#decisions', '#stats', '#stats/merged', '#hosts', '#deploy', '#needs', '#new', '#task/run1', '#verify/alpha', '#formal/alpha', '#task/nope',
  // the anchored accordion open (UI-R53): a card with its longest list, task page sections
  '#projects?open=harbor&section=waiting', '#task/run1?section=activity', '#task/run1?section=checks', '#task/run1?section=details'];

const snap = () => {
  const s = H.largeSnapshot();
  const extra = PROJECTS.filter((p) => !s.projects.includes(p));
  return H.snapshotOf({
    ...s,
    projects: [...s.projects, ...extra],
    project_info: [...s.project_info, ...extra.map((name) => ({ name, max_parallel: 1, paused: false, color: 'teal' }))],
    board: [...s.board, ...extra.map(H.emptyBoard)],
    tasks: [...s.tasks, H.task('run1', s.projects[0], 'running', { title: 'A running task with a rather long title that has to wrap on a phone', pr: 7 })],
    hosts: [{ name: 'nuc-with-a-long-host-name', reachable: true, capacity: 2, used: 1, projects: [s.projects[0]], workers: [],
      load: { state: 'full', mode: 'enforce', measure: 'load', sentence: 'Full: load 3.1 per core, limit 1.0', settling: 1, workers: { value: 2, limit: 2 }, load_per_core: { value: 3.1, limit: 1 }, held_tasks: ['run1'], held_since: H.at(-60) } }],
    questions: [H.question('q1', 'run1', { project: s.projects[0] })],
  });
};

test('UI-R45 no route scrolls sideways at 360, 390 and 1194 px', async (t) => {
  const daemon = await H.startDaemon({ snapshot: snap });
  const browser = await chromium.launch();
  t.after(async () => { await browser.close(); daemon.close(); });
  for (const viewport of O.VIEWPORTS) {
    for (const hash of ROUTES) {
      await t.test(`${hash} at ${viewport.width}x${viewport.height}`, async () => {
        await H.withPage(browser, daemon.base, { hash, ready: '#main > *', viewport, hasTouch: viewport.width < 700, isMobile: viewport.width < 700 }, async ({ page }) => {
          await page.waitForLoadState('networkidle');
          await O.assertNoSidewaysScroll(page, `${hash} at ${viewport.width}px`);
        });
      });
    }
  }
});

test('UI-R45 the check names an overflowing element and its width, and honours a named allowlist', async (t) => {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
  t.after(() => context.close());
  const page = await context.newPage();
  const wide = (attr = '') => `<body><div id="main"><div class="strip" ${attr} style="width:900px;height:10px">x</div></div></body>`;

  await page.setContent(wide());
  const problems = await O.overflowOf(page);
  assert.ok(problems.some((p) => p.element === 'div.strip' && p.width === 900), JSON.stringify(problems));
  assert.ok(problems.some((p) => p.element === 'document'));
  assert.match(O.describe(problems), /div\.strip \(900px\)/);

  await page.setContent(wide(`${O.ALLOW_ATTR}="a filmstrip, by design"`));
  assert.deepStrictEqual(await O.overflowOf(page).then((p) => p.filter((x) => x.element !== 'document')), []);

  await page.setContent(wide(`${O.ALLOW_ATTR}=""`));
  assert.ok((await O.overflowOf(page)).some((p) => /without a reason/.test(p.why)));

  await page.setContent(wide('class="strip"'));
  assert.deepStrictEqual((await O.overflowOf(page, [{ selector: '.strip', reason: 'config entry' }])).filter((p) => p.element !== 'document'), []);
  await assert.rejects(() => O.overflowOf(page, [{ selector: '.strip', reason: ' ' }]), /needs a selector and a reason/);

  await page.setContent('<body><div style="overflow-x:auto;width:200px"><div style="width:600px">x</div></div></body>');
  assert.ok((await O.overflowOf(page)).some((p) => /scrolls sideways inside itself/.test(p.why)));
});
