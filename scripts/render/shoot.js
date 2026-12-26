'use strict';
// Renders the web UI views against the fixture fanind (docs/dev/spec/ui.md "Render check"). It only reads pages:
// it presses no answer, go, cancel or hold button and sends nothing but reads.
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');

const HEIGHT = 900;
const LARGE_VIEWPORT = '1440';
// The desktop, the phone widths of the phone review (M5, M6) and the phone turned to landscape; up to 1099 px is the phone layout (700 to 1099 px two columns, UI-R18).
const VIEWPORTS = [
  { name: '1280', width: 1280, height: HEIGHT },
  { name: '1440', width: 1440, height: HEIGHT },
  { name: '390', width: 390, height: HEIGHT },
  { name: '360', width: 360, height: HEIGHT },
  { name: '320', width: 320, height: HEIGHT },
  { name: '844x390', width: 844, height: 390 },
];
// The device sizes only the views that name them run at.
const DEVICE_VIEWPORTS = [
  { name: '390x844', width: 390, height: 844 },
  { name: '360x780', width: 360, height: 780 },
  { name: '1194x834', width: 1194, height: 834 },
];
// The anchored accordion's real-render check (UI-R53): phone, small phone and iPad, light and dark.
const DISC_VIEWPORTS = ['390x844', '360x780', '1194x834'];
const DISC_PHONE_VIEWPORTS = ['390x844', '360x780'];
const DEC_VIEWPORTS = ['390x844', '1194x834', '1440'];
const PHONE_VIEWPORTS = ['390', '360', '320', '844x390'];
// Only these get the dark shot and the mock-up beside them.
const COMPARE_VIEWPORTS = ['1280', '390'];
const EVENTS_PATH = '/api/v1/events';
const READY_TIMEOUT_MS = 15000;
const VIEWS = [
  { name: 'now', hash: '#now', ready: '.now', viewports: PHONE_VIEWPORTS },
  // Worker decisions (UI-R17, UI-R54): the log, and the task page with the Decisions section open in each state.
  { name: 'decisions', hash: '#decisions', ready: '#dlog-body .drow', viewports: DEC_VIEWPORTS, schemes: true },
  ...[['merged', 'fanin-relay-6'], ['pr-blocked', 'stella-review-5'], ['void', 'stella-astro5-1'], ['overturned', 'fanin-cutover-3'], ['none', 'hc-seed-1']]
    .map(([name, id]) => ({ name: 'task-decisions-' + name, hash: '#task/' + id + (name === 'none' ? '' : '?section=decisions'), ready: name === 'none' ? '.tp-sec' : '.tp-sec.open .dtask', viewports: DEC_VIEWPORTS, schemes: true })),
  { name: 'task', hash: '#task/fanin-cutover-2' },
  // The deploy view with its merged, not deployed tasks and their titles (UI-R59).
  { name: 'deploy', hash: '#deploy', ready: '.deploy-pending .deploy-title', viewports: DISC_VIEWPORTS },
  // A queued task that never started: the Edit action and its edit history (SCENARIOS IN-13).
  { name: 'task-edit', hash: '#task/fanin-cutover-3?section=text', ready: '.tp-edits' },
  { name: 'hosts', hash: '#hosts' },
  // The New task form (UI-R60) against the real API: phone, small phone and iPad, light and dark.
  { name: 'new', hash: '#new', ready: '#newtask .nt-check', viewports: DISC_VIEWPORTS, schemes: true },
  // The Queue view has no mockup in the tree: dark shots without one (UI-R30).
  { name: 'queue', hash: '#queue', ready: '#queue[data-ready]', dark: true },
  // No approved mockup has the stats view: it gets the dark shots without a mockup beside them (UI-R20).
  { name: 'stats', hash: '#stats', ready: '.stats-kpi', dark: true },
  { name: 'stats-drill', hash: '#stats/cycle_time_p50', ready: '.stats-drill-row', dark: true },
  // The checks assert the structure, not only that the page loads; the graph is desktop, the cards are the phone.
  { name: 'pipeline', hash: '#pipeline', ready: '#pipe[data-ready]', viewports: ['1280'], check: checkPipeline },
  { name: 'pipeline-phone', hash: '#pipeline', ready: '.mproj', viewports: PHONE_VIEWPORTS, check: checkPipelinePhone },
  // The large fixture (8 projects, about 120 open tasks in one) has a height budget (UI-R12).
  { name: 'pipeline-large', hash: '#pipeline', ready: '#pipe[data-ready]', viewports: ['1440'], fixture: 'large', check: checkPipelineLarge },
  // The generated fixture (400 tasks, 6 projects, every state) renders without an error or sideways scroll (UI-R38).
  { name: 'pipeline-hundreds', hash: '#pipeline', ready: '#pipe[data-ready]', viewports: ['1440'], fixture: 'hundreds', check: checkPipelineHundreds },
  { name: 'pipeline-phone-hundreds', hash: '#pipeline', ready: '.mproj', viewports: ['390'], fixture: 'hundreds', check: checkPipelinePhoneHundreds },
  { name: 'pipeline-phone-large', hash: '#pipeline', ready: '.mproj', viewports: ['390'], fixture: 'large', check: checkPipelinePhoneLarge },
  // The anchored accordion (UI-R53): closed, one card or section open, and after close; the large fixture's biggest
  // card with Waiting open stays within the phone budget.
  { name: 'projects-closed', hash: '#projects', ready: '#main > *', viewports: DISC_VIEWPORTS, schemes: true },
  { name: 'projects-open', hash: '#projects', ready: '.mproj', viewports: DISC_PHONE_VIEWPORTS, schemes: true, act: openFirstCard, check: checkOneOpen },
  { name: 'projects-after-close', hash: '#projects', ready: '.mproj', viewports: DISC_PHONE_VIEWPORTS, schemes: true, act: closeFirstCard, check: checkClosedRing },
  { name: 'task-closed', hash: '#task/fanin-cutover-2', ready: '.tp-sec', viewports: DISC_VIEWPORTS, schemes: true },
  { name: 'task-section-open', hash: '#task/fanin-cutover-2?section=activity', ready: '.tp-sec.open', viewports: DISC_VIEWPORTS, schemes: true },
  { name: 'task-after-close', hash: '#task/fanin-cutover-2', ready: '.tp-sec', viewports: DISC_VIEWPORTS, schemes: true, act: closeFirstSection, check: checkClosedRing },
  { name: 'projects-large-waiting', hash: '#projects?open=harbor&section=waiting', ready: '.msec[data-sec="waiting"].open', viewports: ['390x844'], fixture: 'large', check: checkPipelinePhoneLarge },
];

// openFirstCard taps the first project card open and waits for the context bar.
async function openFirstCard(page) {
  await page.locator('.mproj-h').first().click();
  await page.locator('.disc-bar').waitFor();
}

// closeFirstCard opens the first card and goes back, so the shot shows the head with its "you were here" ring.
async function closeFirstCard(page) {
  await openFirstCard(page);
  await page.locator('.disc-bar .disc-back').click();
  await page.locator('.disc-here').waitFor();
}

// closeFirstSection opens the first task page section and closes it with Escape.
async function closeFirstSection(page) {
  await page.locator('.tp-sec-h').first().click();
  await page.locator('.tp-sec.open').waitFor();
  await page.keyboard.press('Escape');
  await page.locator('.disc-here').waitFor();
}

// checkOneOpen wants exactly one open card with the context bar.
async function checkOneOpen(page) {
  const info = await page.evaluate(() => ({ open: document.querySelectorAll('.mproj.open').length, bar: document.querySelectorAll('.disc-bar').length }));
  return info.open === 1 && info.bar === 1 ? [] : [`want one open card and its context bar, got ${info.open} open and ${info.bar} bars`];
}

// checkClosedRing wants nothing open after the close and the ring on the head that was open.
async function checkClosedRing(page) {
  const info = await page.evaluate(() => ({ open: document.querySelectorAll('.disc-h[aria-expanded="true"]').length, ring: document.querySelectorAll('.disc-here').length }));
  return info.open === 0 && info.ring === 1 ? [] : [`want nothing open and one ringed head after close, got ${info.open} open and ${info.ring} rings`];
}
const PHONE_LARGE_BUDGET_PX = 2400;
const LARGE_LANES = 8;
// The generated fixture (renderfixture.GenerateJSON): 400 tasks in 6 projects, every one with open work (UI-R38).
const HUNDREDS_LANES = 6;

// PHONE_TABS are Now, Projects, Queue and Hosts.
const PHONE_TABS = 4;
const PIPELINE_COLUMNS = ['Queued', 'Running', 'Gate & merge', 'Done'];

// checkPipeline reads the rendered pipeline board (UI-R41) and returns what is missing: the four columns in order, a
// lane per project with its two rail cards, task cards, edges on their cards, and a Done rail with its drill-down.
async function checkPipeline(page) {
  const problems = [];
  const info = await page.evaluate(() => ({
    columns: [...document.querySelectorAll('.colhead > div')].map((d) => d.firstChild.textContent),
    lanes: [...document.querySelectorAll('.lane:not(.compact)')].map((l) => ({ p: l.dataset.project, rails: l.querySelectorAll('.rail-card').length })),
    nodes: document.querySelectorAll('.node').length,
    done: [...document.querySelectorAll('.rail-card[data-rail="done"]')].map((r) => ({ n: r.querySelector('.rail-n').textContent, go: !!r.querySelector('a.rail-go') })),
  }));
  if (info.columns.join() !== PIPELINE_COLUMNS.join()) problems.push(`pipeline columns ${info.columns} are not ${PIPELINE_COLUMNS}`);
  if (info.lanes.length === 0) problems.push('pipeline has no lane');
  if (info.lanes.some((l) => l.rails !== 2)) problems.push('a pipeline lane lacks its queued or done rail card');
  if (info.nodes === 0) problems.push('pipeline has no task card');
  problems.push(...(await checkEdgeGeometry(page)));
  if (!info.done.some((d) => /^\d+ done/.test(d.n) && d.go)) problems.push('pipeline has no Done rail with a count and its drill-down');
  return problems;
}

const EDGE_TOLERANCE_PX = 1.5;
const ARROW_RADIUS_PX = 8;
const ARROW_STACK_MAX = 3;

// checkEdgeGeometry reads where every drawn edge starts and ends: both ends lie on their cards (in canvas coordinates),
// and no more than ARROW_STACK_MAX arrowheads stack within ARROW_RADIUS_PX.
async function checkEdgeGeometry(page) {
  const info = await page.evaluate(() => {
    const origin = document.querySelector('#pipe .canvas').getBoundingClientRect();
    const box = (id) => {
      const n = document.querySelector(`.node[data-id="${CSS.escape(id)}"]`);
      const r = n && n.getBoundingClientRect();
      return r ? { x: r.left - origin.left, y: r.top - origin.top, w: r.width, h: r.height } : null;
    };
    return [...document.querySelectorAll('path.edge')].map((p) => {
      const end = p.getPointAtLength(p.getTotalLength());
      const start = p.getPointAtLength(0);
      return { from: p.dataset.from, to: p.dataset.to, start: { x: start.x, y: start.y }, end: { x: end.x, y: end.y }, a: box(p.dataset.from), b: box(p.dataset.to) };
    });
  });
  const on = (pt, b) => b && pt.x >= b.x - EDGE_TOLERANCE_PX && pt.x <= b.x + b.w + EDGE_TOLERANCE_PX && pt.y >= b.y - EDGE_TOLERANCE_PX && pt.y <= b.y + b.h + EDGE_TOLERANCE_PX;
  const problems = [];
  for (const e of info) {
    if (!on(e.start, e.a)) problems.push(`edge ${e.from}->${e.to} starts outside its waiting node`);
    if (!on(e.end, e.b)) problems.push(`edge ${e.from}->${e.to} ends outside its target node`);
  }
  const stacked = info.filter((e) => info.filter((o) => Math.hypot(o.end.x - e.end.x, o.end.y - e.end.y) <= ARROW_RADIUS_PX).length > ARROW_STACK_MAX);
  if (stacked.length) problems.push(`${stacked.length} arrowheads stack on one point (more than ${ARROW_STACK_MAX} within ${ARROW_RADIUS_PX} px)`);
  return problems;
}

// viewportsOf is the viewports a view runs at: its own list, else every one but the large desktop.
const viewportsOf = (v) => v.viewports || VIEWPORTS.map((x) => x.name).filter((n) => n !== LARGE_VIEWPORT);

// verticalScrollProblem is the failure text of a page taller than the viewport, naming the heights that add up to it; null when it fits.
async function verticalScrollProblem(page) {
  const info = await page.evaluate(() => {
    const label = (n) => n.tagName.toLowerCase() + (n.id ? `#${n.id}` : '') + [...n.classList].map((c) => `.${c}`).join('');
    const main = document.querySelector('main');
    return {
      scroll: document.documentElement.scrollHeight,
      inner: window.innerHeight,
      boxes: [
        ['body > header', document.querySelector('body > header')],
        ['main', main],
        ...(main ? [...main.children].map((c) => [`main > ${label(c)}`, c]) : []),
      ].filter(([, n]) => n).map(([sel, n]) => `${sel} ${n.offsetHeight}px`),
    };
  });
  if (info.scroll <= info.inner) return null;
  return [`the page scrolls vertically: scrollHeight ${info.scroll} > ${info.inner}`, `overflow ${info.scroll - info.inner}px`, ...info.boxes].join('\n    ');
}

// checkPipelineLarge wants a lane head per project and the 120 queued tasks of harbor in one rail card, not as cards.
async function checkPipelineLarge(page) {
  const info = await page.evaluate(() => ({
    heads: document.querySelectorAll('.lanehead').length,
    rail: (document.querySelector('.lane[data-project="harbor"] .rail-card[data-rail="queued"] .rail-n') || { textContent: '' }).textContent,
    sideways: { root: document.documentElement.scrollWidth, body: document.body.scrollWidth, inner: window.innerWidth },
  }));
  const problems = [];
  if (info.heads !== LARGE_LANES) problems.push(`the large pipeline has ${info.heads} lane heads, want ${LARGE_LANES}`);
  if (!/^1\d\d\s+queued/.test(info.rail)) problems.push(`harbor's queued rail reads "${info.rail}", want over 100 queued`);
  const sideways = sidewaysScroll(info.sideways);
  if (sideways) problems.push(sideways);
  problems.push(...(await checkEdgeGeometry(page)));
  return problems;
}

// checkPipelineHundreds wants a lane per project, no sideways scroll and the edges on their cards.
async function checkPipelineHundreds(page) {
  const lanes = await page.evaluate(() => [...document.querySelectorAll('#pipe .lane:not(.compact)')].map((l) => l.dataset.project));
  const problems = [];
  if (lanes.length !== HUNDREDS_LANES) problems.push(`the hundreds pipeline has ${lanes.length} lanes, want ${HUNDREDS_LANES}`);
  const sideways = sidewaysScroll(await page.evaluate(() => ({ root: document.documentElement.scrollWidth, body: document.body.scrollWidth, inner: window.innerWidth })));
  if (sideways) problems.push(sideways);
  problems.push(...(await checkEdgeGeometry(page)));
  return problems;
}

// checkPipelinePhoneHundreds wants a card per project of the generated fixture.
async function checkPipelinePhoneHundreds(page) {
  const cards = await page.locator('.mproj').count();
  return cards === HUNDREDS_LANES ? [] : [`the hundreds phone pipeline has ${cards} project cards, want ${HUNDREDS_LANES}`];
}

// checkPipelinePhoneLarge keeps the phone page of the large fixture within its height budget.
async function checkPipelinePhoneLarge(page) {
  const height = await page.evaluate(() => document.documentElement.scrollHeight);
  return height > PHONE_LARGE_BUDGET_PX ? [`the phone pipeline is ${height} px tall, budget ${PHONE_LARGE_BUDGET_PX} px`] : [];
}

// checkPipelinePhone reads the phone cards: a card per project with its summary, none open at first, a tab bar.
async function checkPipelinePhone(page) {
  const problems = [];
  const info = await page.evaluate(() => ({
    cards: [...document.querySelectorAll('.mproj')].map((c) => ({ open: c.classList.contains('open'), summary: c.querySelector('.msum').children.length })),
    tabs: document.querySelectorAll('#tabbar > *').length,
    canvas: document.querySelectorAll('.canvas').length,
  }));
  if (info.cards.length === 0) problems.push('pipeline has no project card');
  if (info.cards.some((c) => c.open)) problems.push('no project card should be open at first');
  if (info.cards.some((c) => c.summary === 0)) problems.push('a project card has no summary count');
  if (info.tabs !== PHONE_TABS) problems.push(`the tab bar has ${info.tabs} entries, want ${PHONE_TABS}`);
  if (info.canvas !== 0) problems.push('the phone draws the graph canvas');
  return problems;
}

// inspect opens url in a fresh page and returns the screenshot and every problem found: a page error, a request
// that failed or answered 4xx or 5xx, and a page wider than its viewport.
// sidewaysScroll names the problem when the page or its body is wider than the viewport, else null.
function sidewaysScroll({ root, body, inner }) {
  if (root > inner) return `horizontal scroll: scrollWidth ${root} > innerWidth ${inner}`;
  if (body > inner) return `horizontal scroll: body scrollWidth ${body} > innerWidth ${inner}`;
  return null;
}

async function inspect(browser, { url, width, height = HEIGHT, colorScheme = 'light', ready = '#main > *', check = null, act = null }) {
  const context = await browser.newContext({ viewport: { width, height }, colorScheme });
  const problems = [];
  try {
    const page = await context.newPage();
    page.on('pageerror', (err) => problems.push(`page error: ${err.message}`));
    page.on('response', (resp) => {
      if (resp.status() >= 400) problems.push(`request ${resp.url()} answered ${resp.status()}`);
    });
    page.on('requestfailed', (req) => {
      if (!req.url().includes(EVENTS_PATH)) problems.push(`request ${req.url()} failed: ${req.failure()?.errorText}`);
    });
    await page.goto(url, { waitUntil: 'load' });
    await page.waitForSelector(ready, { timeout: READY_TIMEOUT_MS });
    await page.evaluate(() => document.fonts.ready);
    if (act) await act(page);
    const sideways = sidewaysScroll(await page.evaluate(() => ({ root: document.documentElement.scrollWidth, body: document.body.scrollWidth, inner: window.innerWidth })));
    if (sideways) problems.push(sideways);
    const png = await page.screenshot({ fullPage: true });
    if (check) problems.push(...(await check(page)));
    return { png, problems };
  } finally {
    await context.close();
  }
}

function compareViews(file) {
  const names = fs.readFileSync(file, 'utf8').split('\n').map((l) => l.trim()).filter((l) => l && !l.startsWith('#'));
  for (const n of names) {
    if (!VIEWS.some((v) => v.name === n)) throw new Error(`${file}: unknown view "${n}"; use one of ${VIEWS.map((v) => v.name).join(', ')}`);
  }
  return new Set(names);
}

async function main(argv) {
  const args = Object.fromEntries(argv.slice(2).map((a) => a.replace(/^--/, '').split('=')));
  const base = (args.base || 'http://127.0.0.1:7421').replace(/\/$/, '');
  const bases = {
    large: (args['large-base'] || 'http://127.0.0.1:7422').replace(/\/$/, ''),
    hundreds: (args['hundreds-base'] || 'http://127.0.0.1:7423').replace(/\/$/, ''),
  };
  const out = args.out || 'render';
  const mock = path.resolve(args.mock || '../../docs/dev/mockups/fanin-ui-v3.html');
  const compare = compareViews(args.compare || 'compare.txt');
  const { chromium } = require('playwright');
  fs.mkdirSync(out, { recursive: true });
  const browser = await chromium.launch();
  const failures = [];
  const shoot = async (file, opts, label) => {
    const { png, problems } = await inspect(browser, opts);
    fs.writeFileSync(path.join(out, file), png);
    for (const p of problems) failures.push(`${label}: ${p}`);
    console.log(`${file}${problems.length ? ' FAILED' : ''}`);
  };
  try {
    for (const v of VIEWS.filter((x) => !args.only || x.name.startsWith(args.only))) {
      for (const vp of [...VIEWPORTS, ...DEVICE_VIEWPORTS].filter((x) => viewportsOf(v).includes(x.name))) {
        const url = `${bases[v.fixture] || base}/ui/${v.hash}`;
        const { width, height } = vp;
        await shoot(`${v.name}-${vp.name}.png`, { url, width, height, ready: v.ready, check: v.check, act: v.act }, `${v.name} at ${vp.name}`);
        if (v.schemes) await shoot(`${v.name}-dark-${vp.name}.png`, { url, width, height, colorScheme: 'dark', ready: v.ready, check: v.check, act: v.act }, `${v.name} dark at ${vp.name}`);
        if (!(compare.has(v.name) || v.dark) || !COMPARE_VIEWPORTS.includes(vp.name)) continue;
        await shoot(`${v.name}-dark-${vp.name}.png`, { url, width, height, colorScheme: 'dark', ready: v.ready }, `${v.name} dark at ${vp.name}`);
        if (!compare.has(v.name)) continue;
        await shoot(`mock-${v.name}-${vp.name}.png`, { url: pathToFileURL(mock).href + v.hash, width, height }, `mock ${v.name} at ${vp.name}`);
      }
    }
  } finally {
    await browser.close();
  }
  if (failures.length) {
    console.error(`render failed:\n  ${failures.join('\n  ')}`);
    return 1;
  }
  return 0;
}

module.exports = { viewportsOf, inspect, compareViews, sidewaysScroll, verticalScrollProblem, VIEWS, VIEWPORTS, DEVICE_VIEWPORTS };

if (require.main === module) {
  main(process.argv).then((code) => process.exit(code), (err) => { console.error(err); process.exit(1); });
}
