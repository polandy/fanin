// Stability check of the Report mockup: nothing may move while a reading changes (concept.md, section 21).
// Needs Playwright. Run: node stability-check.js '{"label":"mockup","vps":[[360,800],[412,915],[744,1133],[1133,744],[1280,900]],"figs":true}'
// MOCKUP is the URL of the mockup (default: index.html beside this folder); with OUT set, the raw result is written there.
const MOCKUP = process.env.MOCKUP || require('url').pathToFileURL(require('path').resolve(__dirname, '..', 'index.html')).href;
const { chromium } = require('playwright');
const A = JSON.parse(process.argv[2]);
const IDS = ['untouched','touches','questions','auto','zero','runs','nudges','r2m','r2m85','lead','cyc50','cyc85','sle','merged','propen','slotwait','conflicts','ready','redpush','redruns','repairs','mainred','cancelled','cpm','tpm','tokens','api','paid','spentcancel','cacheloss','busy','held','peak','busywait'];
const SNAP = () => {
  const out = [document.documentElement.scrollHeight, window.scrollY];
  const sel = 'section,details,.grp,.blk,.dv-chart,.dv-t,.dv-read,h1,h2,h3,.fig,.gh,.dv-m,.leg,.seg,table,p,.evb,.tabs';
  for (const e of document.querySelectorAll('#app main ' + sel.split(',').join(',#app main '))) {
    if (e.closest('.rb') || e.closest('svg') || e.closest('.dv-tab') || !e.getClientRects().length) continue;
    out.push(Math.round((e.getBoundingClientRect().top + window.scrollY) * 100) / 100);
  }
  return out;
};
function diff(a, b) { // [page height, scroll, max top, blocks moved]
  const r = { h: Math.abs(a[0] - b[0]), y: Math.abs(a[1] - b[1]), top: 0, moved: 0, n: a.length !== b.length ? 1 : 0 };
  for (let i = 2; i < Math.min(a.length, b.length); i++) { const d = Math.abs(a[i] - b[i]); if (d > 0.01) { r.moved++; if (d > r.top) r.top = d; } }
  return r;
}
(async () => {
  const b = await chromium.launch(); const res = { label: A.label, vps: {} }; let taps = 0;
  for (const [w, hgt] of A.vps) {
    const ctx = await b.newContext({ viewport: { width: w, height: hgt }, hasTouch: true });
    const p = await ctx.newPage(); const errs = []; p.on('pageerror', e => errs.push(e.message)); p.on('console', m => { if (m.type() === 'error') errs.push(m.text()); });
    const cdp = await ctx.newCDPSession(p);
    const V = res.vps[w + 'x' + hgt] = { charts: [], actions: [], worst: { h: 0, y: 0, top: 0 }, chartsMoving: 0, charts_n: 0, steps: 0, stepsMoving: 0 };
    const note = (d) => { for (const k of ['h', 'y', 'top']) if (d[k] > V.worst[k]) V.worst[k] = d[k]; };
    const open = async (u) => { await p.goto('about:blank'); await p.goto(MOCKUP + '?week=mixed&chrome=0' + u); await p.waitForTimeout(260); };
    const place = async (scope, c) => p.evaluate(([scope, c]) => { const n = document.querySelectorAll(scope + ' .dv-chart')[c]; if (!n || !n._geo) return null; const r = n.getBoundingClientRect(); window.scrollTo(0, Math.max(0, r.top + window.scrollY - window.innerHeight * 0.35)); const q = n.getBoundingClientRect(); const d = n.closest('[data-dev]'); return { x: q.left, y: q.top + q.height * 0.45, g: n._geo, key: (d ? d.dataset.dev : 'figure') + (n.classList.contains('mini') ? '/' + [...n.closest('.dv-multi').querySelectorAll('.dv-chart')].indexOf(n) : '') }; }, [scope, c]);
    const sweep = async (page, scope) => {
      const base = await p.evaluate(SNAP);
      const n = await p.locator(scope + ' .dv-chart').count();
      for (let c = 0; c < n; c++) {
        const g = await place(scope, c); if (!g) { V.actions.push({ name: 'MISSING chart ' + c + ' of ' + n + ' on ' + page, h: 0, y: 0, top: 0 }); continue; } const y0 = await p.evaluate(() => window.scrollY);
        const row = { page, chart: g.key, steps: g.g.n, moving: 0, h: 0, y: 0, top: 0, blocks: 0, first: null };
        for (let i = 0; i < g.g.n; i++) {
          await p.touchscreen.tap(g.x + g.g.mL + (i + 0.5) * g.g.sw, g.y); taps++;
          const s = await p.evaluate(SNAP); const d = diff(base, s); d.y = Math.abs(s[1] - y0);
          if (c === 0 && i === 0) row.first = { h: d.h, top: d.top };
          if (d.h > 0.01 || d.top > 0.01 || d.y > 0.01 || d.n) row.moving++;
          row.h = Math.max(row.h, d.h); row.y = Math.max(row.y, d.y); row.top = Math.max(row.top, d.top); row.blocks = Math.max(row.blocks, d.moved); note(d);
        }
        V.charts.push(row); V.charts_n++; V.steps += row.steps; V.stepsMoving += row.moving; if (row.moving) V.chartsMoving++;
      }
    };
    const rtap = async (sel, i) => { const l = p.locator(sel).nth(i || 0); const bx = await l.boundingBox(); await p.touchscreen.tap(bx.x + bx.width / 2, bx.y + bx.height / 2); };
    const show = async (sel, i) => { await p.evaluate(([sel, i]) => { const n = document.querySelectorAll(sel)[i || 0], r = n.getBoundingClientRect(); window.scrollTo(0, r.top + window.scrollY - window.innerHeight * 0.4); }, [sel, i]); await p.waitForTimeout(40); };
    const act = async (name, fn) => { const a = await p.evaluate(SNAP); await fn(); await p.waitForTimeout(90); const s = await p.evaluate(SNAP); const d = diff(a, s); V.actions.push({ name, h: d.h, y: d.y, top: d.top, blocks: d.moved, count: d.n }); note(d); };
    // Development, day steps and week steps
    await open('#report'); await sweep('Development, 7 days', '#gb-dev');
    if (await p.locator('.dv-ev:not([open]) summary').count()) { await show('.dv-ev summary'); await rtap('.dv-ev summary'); await p.waitForTimeout(60); }
    await show('[data-dev=merged] .dv-tab summary'); await rtap('[data-dev=merged] .dv-tab summary'); await p.waitForTimeout(60);
    const ne = await p.locator('.evb').count();
    for (let i = 0; i < ne; i++) { await show('.evb', i); await act('tap event ' + i, () => rtap('.evb', i)); }
    for (const k of ['untouched', 'ready', 'cpm', 'r2m']) { await show('[data-dm=' + k + ']'); await act('project figure ' + k, () => rtap('[data-dm=' + k + ']')); }
    // drag sideways with a drift, and a vertical swipe that starts on a chart
    const g = await place('#gb-dev', 1); const x0 = g.x + g.g.mL + 0.2 * g.g.sw * g.g.n, read = () => p.evaluate(() => document.querySelectorAll('#gb-dev .dv-read')[1].textContent);
    const touch = (type, x, y) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x, y, id: 1 }] });
    let y1 = await p.evaluate(() => window.scrollY), r1 = await read(), base = await p.evaluate(SNAP), dmax = { h: 0, top: 0 }, seen = new Set();
    await touch('touchStart', x0, g.y); for (let k = 1; k <= 24; k++) { await touch('touchMove', x0 + k * (g.g.sw * g.g.n * 0.6 / 24), g.y + k * 1.5); await p.waitForTimeout(12); const d = diff(base, await p.evaluate(SNAP)); dmax.h = Math.max(dmax.h, d.h); dmax.top = Math.max(dmax.top, d.top); seen.add(await read()); } await touch('touchEnd');
    await p.waitForTimeout(80); V.drag = { scrolled: Math.abs(await p.evaluate(() => window.scrollY) - y1), readings: seen.size, h: dmax.h, top: dmax.top }; note({ h: dmax.h, top: dmax.top, y: V.drag.scrolled });
    y1 = await p.evaluate(() => window.scrollY); r1 = await read();
    await touch('touchStart', x0, g.y); for (let k = 1; k <= 20; k++) { await touch('touchMove', x0 + k * 0.5, g.y - k * 14); await p.waitForTimeout(12); } await touch('touchEnd'); await p.waitForTimeout(300);
    V.swipe = { scrolled: Math.round(await p.evaluate(() => window.scrollY) - y1), readingChanged: (await read()) !== r1 };
    // a change of the range: the bar keeps its height, the block being read keeps its place
    await open('#report'); await p.evaluate(() => { const n = document.querySelector('[data-dev=ready]'); window.scrollTo(0, n.getBoundingClientRect().top + window.scrollY - document.getElementById('rb').offsetHeight - 8); }); await p.waitForTimeout(60);
    const where = () => p.evaluate(() => ({ t: document.querySelector('[data-dev=ready]').getBoundingClientRect().top, c: document.querySelector('[data-dev=ready] .dv-chart').getBoundingClientRect().top, rb: document.getElementById('rb').offsetHeight }));
    const w0 = await where(); V.range = { rb: 0, block: 0, chart: 0 };
    for (const step of ['#rb-prev', '#rb-prev', '#rb-next', '#rb-next', 'today', '30d', '90d', 'all', '7d']) { if (step[0] === '#') await rtap(step); else await p.evaluate((r) => { location.hash = '#report?range=' + r; }, step); await p.waitForTimeout(140); const w1 = await where(); V.range.rb = Math.max(V.range.rb, Math.abs(w1.rb - w0.rb)); V.range.block = Math.max(V.range.block, Math.abs(w1.t - w0.t)); V.range.chart = Math.max(V.range.chart, Math.abs((w1.c - w1.t) - (w0.c - w0.t))); }
    await open('#report?range=30d'); await sweep('Development, 30 days', '#gb-dev');
    for (const gr of ['autonomy', 'quality', 'capacity']) { await open('#report/g/' + gr); await sweep('group ' + gr, '#g-' + gr); }
    if (A.figs) for (const id of IDS) { await open('#report/m/' + id); if (await p.locator('.dv-chart').count()) await sweep('figure ' + id, '#app'); }
    V.errors = errs.slice(0, 3);
    await ctx.close();
  }
  await b.close();
  const sum = Object.fromEntries(Object.entries(res.vps).map(([k, v]) => [k, { charts: v.charts_n, chartsMoving: v.chartsMoving, steps: v.steps, stepsMoving: v.stepsMoving, worstPageHeight: v.worst.h, worstTop: v.worst.top, worstScroll: v.worst.y, actionsMoving: v.actions.filter(a => a.h > 0.01 || a.top > 0.01 || a.y > 0.01).length + '/' + v.actions.length, drag: v.drag, swipe: v.swipe, range: v.range, errors: v.errors }]));
  if (process.env.OUT) require('fs').writeFileSync(process.env.OUT, JSON.stringify(res, null, 1));
  console.log(JSON.stringify({ label: A.label, taps, sum }, null, 1));
})().catch(e => { console.log('CRASH', e.stack); process.exit(1); });
