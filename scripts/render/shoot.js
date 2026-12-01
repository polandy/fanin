'use strict';
// Renders the web UI views against the fixture fanind (docs/dev/spec/ui.md "Render check"). It only reads pages:
// it presses no answer, go, cancel or hold button and sends the fixture token only.
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');

const WIDTHS = [1280, 390];
const HEIGHT = 900;
const FIXTURE_TOKEN = 'render-fixture-token';
const TOKEN_KEY = 'fanin-owner-token';
const EVENTS_PATH = '/api/v1/events';
const READY_TIMEOUT_MS = 15000;
const VIEWS = [
  { name: 'inbox', hash: '#inbox' },
  { name: 'board', hash: '#board' },
  { name: 'task', hash: '#task/fanin-cutover-2' },
  { name: 'hosts', hash: '#hosts' },
  // The checks assert the structure, not only that the page loads; the graph is desktop, the cards are the phone.
  { name: 'pipeline', hash: '#pipeline', ready: '#pipe[data-ready]', widths: [1280], check: checkPipeline },
  { name: 'pipeline-phone', hash: '#pipeline', ready: '.mproj', widths: [390], check: checkPipelinePhone },
];

const PIPELINE_COLUMNS = ['Queued', 'Needs you', 'Running', 'Gating', 'Merging', 'Done'];

// checkPipeline reads the rendered pipeline view and returns what is missing: the six stage columns in order, a
// lane with nodes per project, dependency edges, and a "n done" toggle that unfolds its lane's done tasks.
async function checkPipeline(page) {
  const problems = [];
  const info = await page.evaluate(() => ({
    columns: [...document.querySelectorAll('.colhead > div')].map((d) => d.firstChild.textContent),
    lanes: [...document.querySelectorAll('.lane')].map((l) => l.dataset.project),
    nodes: document.querySelectorAll('.node:not(.fold)').length,
    edges: document.querySelectorAll('path.edge').length,
    folds: [...document.querySelectorAll('.node.fold')].map((f) => f.textContent),
    laneNodes: [...document.querySelectorAll('.lane')].map((l) => {
      const top = parseFloat(l.style.top);
      const bottom = top + parseFloat(l.style.height);
      return [...document.querySelectorAll('.node')].filter((n) => parseFloat(n.style.top) >= top && parseFloat(n.style.top) < bottom).length;
    }),
  }));
  if (info.columns.join() !== PIPELINE_COLUMNS.join()) problems.push(`pipeline columns ${info.columns} are not ${PIPELINE_COLUMNS}`);
  if (info.lanes.length === 0) problems.push('pipeline has no lane');
  if (info.laneNodes.some((n) => n === 0)) problems.push('a pipeline lane has no node');
  if (info.nodes === 0) problems.push('pipeline has no task node');
  if (info.edges === 0) problems.push('pipeline draws no dependency edge');
  if (!info.folds.some((f) => /^\d+ done/.test(f))) problems.push('pipeline has no "n done" toggle');
  const before = await page.locator('.node.done').count();
  await page.locator('.node.fold').first().click();
  await page.waitForSelector('.node.done');
  if ((await page.locator('.node.done').count()) <= before) problems.push('the "n done" toggle did not unfold the done tasks');
  return problems;
}

// checkPipelinePhone reads the phone cards: a card per project with its summary, only the first one open, a tab bar.
async function checkPipelinePhone(page) {
  const problems = [];
  const info = await page.evaluate(() => ({
    cards: [...document.querySelectorAll('.mproj')].map((c) => ({ open: c.classList.contains('open'), summary: c.querySelector('.msum').children.length })),
    rows: document.querySelectorAll('.mproj.open .mrow').length,
    tabs: document.querySelectorAll('#tabbar > *').length,
    canvas: document.querySelectorAll('.canvas').length,
  }));
  if (info.cards.length === 0) problems.push('pipeline has no project card');
  if (info.cards.filter((c) => c.open).length !== 1 || (info.cards[0] && !info.cards[0].open)) problems.push('only the first project card should be open');
  if (info.cards.some((c) => c.summary === 0)) problems.push('a project card has no summary count');
  if (info.rows === 0) problems.push('the open project card has no task row');
  if (info.tabs !== 5) problems.push(`the tab bar has ${info.tabs} entries, want 5`);
  if (info.canvas !== 0) problems.push('the phone draws the graph canvas');
  return problems;
}

// inspect opens url in a fresh page and returns the screenshot and every problem found: a page error, a request
// that failed or answered 4xx or 5xx, and a page wider than its viewport.
async function inspect(browser, { url, width, colorScheme = 'light', token = '', ready = '#main > *', check = null }) {
  const context = await browser.newContext({ viewport: { width, height: HEIGHT }, colorScheme });
  const problems = [];
  try {
    if (token) await context.addInitScript(([k, v]) => sessionStorage.setItem(k, v), [TOKEN_KEY, token]);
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
    const [scroll, inner] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
    if (scroll > inner) problems.push(`horizontal scroll: scrollWidth ${scroll} > innerWidth ${inner}`);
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
    for (const v of VIEWS) {
      for (const width of v.widths || WIDTHS) {
        const url = `${base}/ui/${v.hash}`;
        await shoot(`${v.name}-${width}.png`, { url, width, token: FIXTURE_TOKEN, ready: v.ready, check: v.check }, `${v.name} at ${width}`);
        if (!compare.has(v.name)) continue;
        await shoot(`${v.name}-dark-${width}.png`, { url, width, colorScheme: 'dark', token: FIXTURE_TOKEN }, `${v.name} dark at ${width}`);
        await shoot(`mock-${v.name}-${width}.png`, { url: pathToFileURL(mock).href + v.hash, width }, `mock ${v.name} at ${width}`);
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

module.exports = { inspect, compareViews, VIEWS, WIDTHS };

if (require.main === module) {
  main(process.argv).then((code) => process.exit(code), (err) => { console.error(err); process.exit(1); });
}
