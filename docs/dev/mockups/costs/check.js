'use strict';
// Proof for mockup.html (Costs): the sums match on every level, nothing moves while reading or diving, no sideways
// scroll, targets of 44 px, contrast and names (axe-core), every stop shows its focus, the flows work, no request, no error.
// Usage: PW=<playwright> AXE=<axe.min.js> [SCHEME=dark] node check.js <mockup.html> <result.json>
// exit 0 = all green, 1 = a finding, 2 = the check itself broke
const { chromium } = require(process.env.PW || 'playwright');
const fs = require('fs');
const FILE = process.argv[2], RESULT = process.argv[3], SCHEME = process.env.SCHEME || 'light';
const AXE = fs.readFileSync(process.env.AXE, 'utf8');
const VPS = [[360, 800], [412, 915], [744, 1133], [768, 1024], [1280, 900]];
const TOL = 0.5;
const settle = (page) => page.waitForFunction(() => window.RHASH === location.hash);
const url = (hash) => 'file://' + FILE + '?chrome=0' + (hash || '#report/costs');
const POS = (only) => { const o = { 'page:height': [document.documentElement.scrollHeight], 'page:scroll': [Math.round(scrollY)] }; const seen = {};
  document.querySelectorAll('[data-pos], .rd dd, .rd dt, .cv, .cell, .tile, .chartc h2, .crumbs, .ph1, .sub1').forEach((n, i) => { const r = n.getBoundingClientRect();
    const base = n.dataset.pos || n.className.split(' ')[0] || n.tagName; seen[base] = (seen[base] || 0) + 1; o[n.dataset.pos ? base : base + ':' + (n.id || seen[base])] = [r.left + scrollX, r.top + (n.dataset.pos === 'rangebar' ? 0 : scrollY), r.width, r.height].map((x) => Math.round(x * 10) / 10); });
  return o; };
function diff(base, now, skip) { const out = [];
  for (const k of Object.keys(base)) { if (skip && skip.test(k)) continue; const a = base[k], b = now[k]; if (!b) { out.push(k + ': gone'); continue; }
    if (a.some((v, i) => Math.abs(v - b[i]) > TOL)) out.push(k + ': ' + JSON.stringify(a) + ' -> ' + JSON.stringify(b)); }
  return out; }
const QUALITY = () => { const vw = document.documentElement.clientWidth; const res = { overflow: [], targets: [] };
  const vis = (n) => { const r = n.getBoundingClientRect(); const s = getComputedStyle(n); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  const name = (n) => (n.getAttribute('aria-label') || n.textContent || n.tagName).trim().replace(/\s+/g, ' ').slice(0, 30);
  if (document.documentElement.scrollWidth > vw) res.overflow.push('page: ' + document.documentElement.scrollWidth + ' > ' + vw);
  document.querySelectorAll('body *').forEach((n) => { if (!vis(n) || n.closest('.sr,svg')) return; const r = n.getBoundingClientRect();
    if (r.right > vw + 0.5 || r.left < -0.5) res.overflow.push(n.tagName.toLowerCase() + '.' + String(n.className).split(' ')[0] + ' "' + name(n) + '" reaches ' + Math.round(r.left) + '..' + Math.round(r.right) + ' of ' + vw);
    const s = getComputedStyle(n); if (n.scrollWidth > n.clientWidth + 1 && /auto|scroll/.test(s.overflowX)) res.overflow.push(n.tagName.toLowerCase() + '.' + String(n.className).split(' ')[0] + ' scrolls sideways inside itself'); });
  document.querySelectorAll('a,button,input,select,summary,[tabindex="0"]').forEach((n) => { if (!vis(n) || n.closest('.sr')) return; const r = n.getBoundingClientRect(); if (r.width < 43.9 || r.height < 43.9) res.targets.push(name(n) + ' ' + Math.round(r.width) + 'x' + Math.round(r.height)); });
  return res; };
// the sums of the page that is shown: every list against its total, every total against the answer
const SUMS = () => { const out = { checks: 0, bad: [] }; const num = (n, a) => (n && n.getAttribute(a) != null ? +n.getAttribute(a) : null);
  const paid = num(document.querySelector('[data-paid]'), 'data-paid'), value = num(document.querySelector('[data-value]'), 'data-value');
  const lens = document.querySelector('[data-fk=show-value][aria-pressed=true]') ? 'value' : 'paid';
  const mo = document.querySelector('.mo'); if (mo) { let s = 0; mo.querySelectorAll('[data-c]').forEach((n) => { s += +n.getAttribute('data-c'); }); const t = num(mo.querySelector('[data-total]'), 'data-total'); out.checks += 2;
    if (s !== t) out.bad.push('made of: rows ' + s + ' != total ' + t); if (t !== paid) out.bad.push('made of: total ' + t + ' != answer ' + paid); }
  document.querySelectorAll('[data-c]').forEach((n) => { if (!/Rounding difference/.test(n.textContent)) return; const rows = n.parentNode.querySelectorAll('[data-c]').length; out.checks++; if (Math.abs(+n.getAttribute('data-c')) > rows) out.bad.push('rounding difference of ' + n.getAttribute('data-c') + ' cents over ' + rows + ' rows: more than rounding can explain'); });
  const lst = document.getElementById('lst'); if (lst) { let s = 0; lst.querySelectorAll('[data-c]').forEach((n) => { s += +n.getAttribute('data-c'); }); const t = num(lst.querySelector('[data-total]'), 'data-total'); out.checks += 2;
    if (s !== t) out.bad.push('list: rows ' + s + ' != total ' + t); const head = lens === 'paid' ? paid : value; if (t !== head) out.bad.push('list (' + lens + '): total ' + t + ' != answer ' + head); }
  const rc = document.querySelector('[data-pos=runcard] table'); if (rc) { let s = 0; rc.querySelectorAll('tbody [data-c]').forEach((n) => { s += +n.getAttribute('data-c'); }); const t = num(rc.querySelector('[data-total]'), 'data-total'); out.checks += 2;
    if (s !== t) out.bad.push('run: kinds ' + s + ' != total ' + t); if (t !== value) out.bad.push('run: total ' + t + ' != value ' + value); }
  return out; };
(async () => {
  const browser = await chromium.launch({ args: ['--lang=en-GB'] });
  const R = { file: FILE, scheme: SCHEME, sums: 0, drills: 0, samples: 0, quality: 0, axe: 0, focusStops: 0, tips: 0, sumFaults: [], moves: [], sideways: [], targets: [], axeFindings: [], focus: [], tipFaults: [], flow: [], requests: [], errors: [], perViewport: {} };
  const watch = (page) => { page.on('pageerror', (e) => R.errors.push(String(e))); page.on('console', (m) => { if (m.type() === 'error') R.errors.push(m.text()); });
    page.on('request', (q) => { if (!/^(file|data|blob):/.test(q.url())) R.requests.push(q.url()); }); };
  // ---- 1. sums: crawl the deep dive from the overview, every split, both lenses, six ranges, the settings changed once
  { const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, colorScheme: SCHEME, reducedMotion: 'reduce' }); const page = await ctx.newPage(); watch(page);
    const sumHere = async (tag) => { const s = await page.evaluate(SUMS); R.sums += s.checks; s.bad.forEach((b) => R.sumFaults.push(tag + ': ' + b)); };
    const seen = new Set();
    const visit = async (hash, depth) => { if (seen.has(hash) || seen.size > 420) return; seen.add(hash); await page.goto(url(hash)); await settle(page); await sumHere(hash);
      const splits = await page.evaluate(() => [...document.querySelectorAll('[data-fk^="by-"]')].map((b) => b.getAttribute('data-fk').slice(3)));
      const lensOf = /show=value/.test(hash) ? 'value' : 'paid';
      for (const by of splits) { await page.click('[data-fk="by-' + by + '"]'); await settle(page); await sumHere(hash + ' by ' + by);
        if (await page.$('[data-fk=more]')) { await page.click('[data-fk=more]'); await settle(page); await sumHere(hash + ' by ' + by + ' all'); await page.click('[data-fk=less]'); await settle(page); }
        if (depth < 3) { const rows = await page.evaluate(() => [...document.querySelectorAll('#lst a.lr')].slice(0, 2).map((a) => ({ href: a.getAttribute('href'), c: +a.getAttribute('data-c') })));
          for (const row of rows) { await page.goto('file://' + FILE + '?chrome=0' + row.href); await settle(page); const head = await page.evaluate((l) => { const n = document.querySelector(l === 'paid' ? '[data-paid]' : '[data-value]'); return n ? +n.getAttribute(l === 'paid' ? 'data-paid' : 'data-value') : null; }, lensOf);
            R.drills++; if (head !== row.c) R.sumFaults.push('drill ' + row.href + ': the row showed ' + row.c + ', the page it opens shows ' + head);
            await visit(row.href.replace(/[?&]by=[a-z]+/, ''), depth + 1); await page.goto(url(hash)); await settle(page); await page.click('[data-fk="by-' + by + '"]'); await settle(page); } } } };
    for (const range of ['30d', '7d', 'month', 'last', '90d', 'all']) for (const show of ['paid', 'value']) await visit('#report/costs?range=' + range + '&show=' + show, range === '30d' ? 0 : 2);
    for (const st of ['partial', 'nofee']) await visit('#report/costs?state=' + st, 2);
    await visit('#report/costs/c:ontop?from=2026-12-18&to=2026-12-20', 1); await visit('#report/costs/c:github', 2); await visit('#report/costs/c:claude?range=90d', 2);
    // the made-of rows open a page whose answer is the row
    await page.goto(url()); await settle(page); const parts = await page.evaluate(() => [...document.querySelectorAll('.mo a.row')].map((a) => ({ href: a.getAttribute('href'), c: +a.getAttribute('data-c') })));
    for (const p of parts) { await page.goto('file://' + FILE + '?chrome=0' + p.href); await settle(page); const head = await page.evaluate(() => +document.querySelector('[data-paid]').getAttribute('data-paid')); R.drills++; if (head !== p.c) R.sumFaults.push('part ' + p.href + ': ' + p.c + ' != ' + head); }
    // a changed subscription: the sums still match
    await page.goto(url('#report/costs?sheet=new')); await settle(page); await page.fill('[data-fk=f-name]', 'Test bench'); await page.fill('[data-fk=f-provider]', 'Gridline'); await page.fill('[data-fk=f-from]', '2026-11-01'); await page.fill('[data-fk=f-monthly]', '17.35');
    await page.selectOption('[data-fk=f-project]', 'lantern'); await page.click('[data-fk=ed-save]'); await settle(page); await sumHere('after adding a subscription');
    for (const by of ['project', 'work', 'model']) { await page.click('[data-fk="by-' + by + '"]'); await settle(page); await sumHere('after adding a subscription, by ' + by); }
    await ctx.close(); }
  // ---- 2. per viewport: nothing moves, no sideways scroll, targets, axe, focus, help, flows
  for (const [w, hgt] of VPS) { const tag = w + 'x' + hgt, touch = w < 1100, m0 = R.moves.length, s0 = R.samples; let ctx; try {
    ctx = await browser.newContext({ viewport: { width: w, height: hgt }, colorScheme: SCHEME, locale: 'en-GB', hasTouch: touch, reducedMotion: 'reduce', acceptDownloads: true });
    const page = await ctx.newPage(); watch(page); page.setDefaultTimeout(6000);
    const same = async (base, what, skip) => { const now = await page.evaluate(POS); R.samples++; diff(base, now, skip).slice(0, 4).forEach((d) => R.moves.push(tag + ' ' + what + ': ' + d)); };
    const quality = async (what) => { const q = await page.evaluate(QUALITY); R.quality++; q.overflow.slice(0, 5).forEach((x) => R.sideways.push(tag + ' ' + what + ': ' + x)); q.targets.slice(0, 5).forEach((x) => R.targets.push(tag + ' ' + what + ': ' + x)); };
    const axe = async (what) => { await page.evaluate(AXE); const res = await page.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21aa', 'best-practice'] })); R.axe++; res.violations.forEach((v) => R.axeFindings.push(tag + ' ' + what + ': ' + v.id + ' (' + v.nodes.length + ') ' + v.nodes.slice(0, 2).map((n) => n.target.join(' ')).join(' ; '))); };
    for (const hash of ['#report/costs', '#report/costs/p:quill?by=work', '#report/costs/p:quill/w:fix?show=value', '#report/costs?range=7d&by=model']) {
      await page.goto(url(hash)); await settle(page); await page.evaluate(() => document.querySelector('[data-fk=cv1]').scrollIntoView({ block: 'center' })); const base = await page.evaluate(POS);
      // a) reading: every step by pointer or tap, then by keyboard
      const box = await page.locator('[data-fk=cv1]').boundingBox(); const n = await page.evaluate(() => CHARTS.step ? (function () { let i = 0; while (CHARTS.step(i)) i++; return i; })() : 0);
      for (let i = 0; i < n; i++) { const x = box.x + (i + 0.5) * box.width / n, y = box.y + box.height / 2; if (touch) await page.touchscreen.tap(x, y); else await page.mouse.move(x, y); await same(base, hash + ' read step ' + i); }
      await page.evaluate(() => document.querySelector('[data-fk=cv2]').focus({ preventScroll: true })); for (const key of ['Home', 'ArrowRight', 'ArrowRight', 'End', 'ArrowLeft']) { await page.keyboard.press(key); await same(base, hash + ' key ' + key); }
      const read = await page.evaluate(() => document.getElementById('r1-when').textContent + '|' + document.getElementById('r2-val').textContent); if (/^–|\|–$/.test(read)) R.flow.push(tag + ' ' + hash + ': the reading fields stayed empty: ' + read);
      // b) every help bubble opens over the page and closes
      const helps = await page.evaluate(() => [...document.querySelectorAll('[data-help]')].filter((b) => b.getBoundingClientRect().width > 0).length);
      for (let i = 0; i < helps; i++) { const sy = await page.evaluate(async (i) => { const b = [...document.querySelectorAll('[data-help]')].filter((b) => b.getBoundingClientRect().width > 0)[i]; b.scrollIntoView({ block: 'center' }); await new Promise((r) => setTimeout(r, 60)); const y = scrollY; b.click(); return y; }, i); R.tips++;
        const t = await page.evaluate(() => { const t = document.getElementById('tip'); if (!t) return null; const r = t.getBoundingClientRect(); return [r.left, r.right, r.top, r.bottom, document.documentElement.clientWidth, innerHeight, t.textContent.length]; });
        if (!t) R.tipFaults.push(tag + ' ' + hash + ' help ' + i + ': did not open'); else if (t[0] < 0 || t[1] > t[4] + 0.5 || t[2] < 0 || t[3] > t[5] + 0.5 || t[6] < 40) R.tipFaults.push(tag + ' ' + hash + ' help ' + i + ': outside the screen or empty ' + JSON.stringify(t));
        await same(Object.assign({}, base, { 'page:scroll': [Math.round(sy)] }), hash + ' help ' + i + ' open', /^rangebar$/); await page.keyboard.press('Escape'); if (await page.$('#tip')) R.tipFaults.push(tag + ' ' + hash + ' help ' + i + ': Escape did not close it'); }
      await page.evaluate(() => document.querySelector('[data-pos=ctl]').scrollIntoView({ block: 'center' })); base['page:scroll'] = [await page.evaluate(() => Math.round(scrollY))];
      // c) split and lens: the page keeps every place (the rows of the reading follow the split)
      const splits = await page.evaluate(() => [...document.querySelectorAll('[data-fk^="by-"]')].map((b) => b.getAttribute('data-fk')));
      for (const s of splits) { await page.click('[data-fk="' + s + '"]'); await settle(page); await same(base, hash + ' split ' + s, /^(DT|DD)/); }
      await page.click('[data-fk="' + splits[0] + '"]'); await settle(page);
      for (const s of ['show-value', 'show-paid']) { await page.click('[data-fk=' + s + ']'); await settle(page); await same(base, hash + ' lens ' + s); }
      await quality(hash); }
    // d) a level down and back up: everything down to "money well spent" keeps its place
    await page.goto(url()); await settle(page); const b0 = await page.evaluate(POS);
    for (const step of ['#lst a.lr >> nth=0', '#lst a.lr >> nth=0', '#lst a.lr >> nth=0']) { await page.click(step); await settle(page); await same(b0, 'level down', /^(find|cover|page:height|runcard|ctl|DT|DD|where|spent|rework|planfit|tile)/); if (!/\/r:/.test(await page.evaluate(() => location.hash))) await same(b0, 'level down, below the list', /^(?!where|spent|tile|rework|planfit)/); await quality('level'); }
    const lvl = await page.evaluate(() => location.hash); if (!/\/r:/.test(lvl)) R.flow.push(tag + ': three taps did not reach a run: ' + lvl);
    if (!(await page.$('[data-pos=runcard]'))) R.flow.push(tag + ': no run card at the run level');
    await page.goBack(); await settle(page); await page.goBack(); await settle(page); await page.goBack(); await settle(page); if ((await page.evaluate(() => location.hash.replace(/\?.*/, ''))) !== '#report/costs' && (await page.evaluate(() => location.hash)) !== '') R.flow.push(tag + ': three times back did not return to the overview: ' + (await page.evaluate(() => location.hash)));
    await same(b0, 'back to the overview');
    // e) a range change keeps the range bar and the block under it
    for (const k of ['7d', '90d', 'all', 'last', '30d']) { if (w >= 1100) { await page.click('[data-fk=chip-' + k + ']'); await settle(page); } else { await page.click('[data-fk=rb-range]'); await settle(page); await page.click('.panel .pre .btn >> nth=' + ['7d', '30d', 'month', 'last', '90d', 'all'].indexOf(k)); await settle(page); }
      await same(b0, 'range ' + k, /^(?!rangebar$|answer$|crumbs|ph1|sub1)/); await quality('range ' + k); }
    await page.click('[data-fk=rb-prev]'); await settle(page); await page.click('[data-fk=rb-next]'); await settle(page); if (/from=/.test(await page.evaluate(() => location.hash))) R.flow.push(tag + ': earlier then later is not the preset again');
    await page.click('[data-fk=rb-cmp]'); await settle(page); await page.click('.panel input >> nth=1'); await settle(page); if (!/cmp=none/.test(await page.evaluate(() => location.hash))) R.flow.push(tag + ': compare with nothing is not in the address');
    await same(b0, 'compare none', /^(?!rangebar$|answer$|hypline$|madeof$|charts$|where$|spent$)/);
    // f) states and sheets: quality and axe
    for (const hash of ['#report/costs', '#report/costs?state=loading', '#report/costs?state=offline', '#report/costs?state=partial', '#report/costs?state=nofee', '#report/costs?state=error', '#report/costs?state=empty', '#report/costs?sheet=fixed', '#report/costs?sheet=new', '#report/costs?sheet=edit:s1', '#report/costs?sheet=prices', '#report/costs/t:quill-468/r:quill-468.1', '#report/costs/p:harbor?show=value&all=1&by=task', '#stub/planfee']) {
      await page.goto(url(hash)); await settle(page); await quality(hash); await axe(hash); }
    // g) focus: every stop of the overview shows it
    await page.goto(url()); await settle(page); const stops = new Set(); for (let i = 0; i < 120; i++) { await page.keyboard.press('Tab');
      const f = await page.evaluate(() => { const a = document.activeElement; if (!a || a === document.body) return null; const s = getComputedStyle(a); return { k: (a.getAttribute('data-fk') || a.getAttribute('data-help') || a.textContent.trim().slice(0, 24)) + '@' + Math.round(a.getBoundingClientRect().top + scrollY), ok: s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 2 }; });
      if (!f) continue; if (stops.has(f.k)) break; stops.add(f.k); R.focusStops++; if (!f.ok) R.focus.push(tag + ': no visible focus on ' + f.k); }
    if (stops.size < 25) R.focus.push(tag + ': only ' + stops.size + ' focus stops');
    // h) flows: keyboard dive, the sheet with a refusal, save, undo, CSV, the finding links
    await page.goto(url()); await settle(page); await page.focus('#lst a.lr'); await page.keyboard.press('Enter'); await settle(page); if (!/\/p:/.test(await page.evaluate(() => location.hash))) R.flow.push(tag + ': Enter on a row did not open the project');
    await page.goto(url('#report/costs?sheet=edit:s1')); await settle(page); const sheet0 = await page.evaluate(() => { const r = document.querySelector('.sheet').getBoundingClientRect(); return [r.top, r.height]; });
    await page.fill('[data-fk=f-monthly]', '0'); if (!(await page.evaluate(() => document.querySelector('[data-fk=ed-save]').disabled && /not a fee/.test(document.getElementById('ed-msg').textContent)))) R.flow.push(tag + ': a fee of 0 is not refused in words');
    await page.fill('[data-fk=f-monthly]', '15'); await page.selectOption('[data-fk=f-cur]', 'USD'); await page.selectOption('[data-fk=f-cur]', 'CHF'); await page.fill('[data-fk=f-per]', ''); if (!(await page.evaluate(() => /per_usd is missing/.test(document.getElementById('ed-msg').textContent)))) R.flow.push(tag + ': CHF without a rate is not refused');
    const sheet1 = await page.evaluate(() => { const r = document.querySelector('.sheet').getBoundingClientRect(); return [r.top, r.height]; }); if (Math.abs(sheet0[0] - sheet1[0]) > TOL || Math.abs(sheet0[1] - sheet1[1]) > TOL) R.moves.push(tag + ' sheet: changed its place or size with the verdict ' + JSON.stringify([sheet0, sheet1]));
    await page.fill('[data-fk=f-per]', '0.9'); const before = await page.evaluate(() => 0); await page.click('[data-fk=ed-save]'); await settle(page); const paid1 = await page.evaluate(() => document.querySelector('[data-paid]').getAttribute('data-paid'));
    if (!(await page.$('#toast button'))) R.flow.push(tag + ': no Undo after saving'); else { await page.click('#toast button'); await settle(page); const paid2 = await page.evaluate(() => document.querySelector('[data-paid]').getAttribute('data-paid')); if (paid1 === paid2) R.flow.push(tag + ': Undo changed nothing'); }
    await page.goto(url()); await settle(page); const dl = page.waitForEvent('download', { timeout: 5000 }).catch(() => null); await page.click('[data-fk=csv]'); await settle(page); const d = await dl; if (!d) R.flow.push(tag + ': the CSV was not offered'); else { const p = await d.path(); const txt = fs.readFileSync(p, 'utf8'); if (!/^Project,Paid allocated USD/.test(txt) || txt.split('\n').length < 5) R.flow.push(tag + ': the CSV is not the shown table'); }
    await page.goto(url()); await settle(page); await page.click('[data-fk=find-0]'); await settle(page); if (!/from=2026-12-18/.test(await page.evaluate(() => location.hash))) R.flow.push(tag + ': the first finding does not open its days');
    await page.goto(url()); await settle(page); await page.click('[data-fk=zoom]'); await settle(page); if (!/from=/.test(await page.evaluate(() => location.hash))) R.flow.push(tag + ': "Show only this" did not set the period');
    await page.goto(url('#report/costs?state=offline')); await settle(page); if (!(await page.evaluate(() => document.querySelector('[data-fk=fixed-open]').disabled))) R.flow.push(tag + ': offline leaves "Fixed costs" on');
    } catch (e) { R.flow.push(tag + ': the check stopped: ' + String(e).split('\n').slice(0, 6).join(' / ')); }
    R.perViewport[tag] = { samples: R.samples - s0, moves: R.moves.length - m0 }; if (ctx) await ctx.close(); }
  await browser.close();
  const bad = R.sumFaults.length + R.moves.length + R.sideways.length + R.targets.length + R.axeFindings.length + R.focus.length + R.tipFaults.length + R.flow.length + R.requests.length + R.errors.length;
  fs.writeFileSync(RESULT, JSON.stringify(R, null, 1));
  console.log((bad ? 'FAIL ' : 'PASS ') + FILE.split('/').pop() + ' (' + SCHEME + '): sum checks ' + R.sums + ', rows opened ' + R.drills + ', position samples ' + R.samples + ', quality runs ' + R.quality + ', axe runs ' + R.axe + ', help bubbles ' + R.tips + ', focus stops ' + R.focusStops +
    ' | sums ' + R.sumFaults.length + ', moves ' + R.moves.length + ', sideways ' + R.sideways.length + ', small targets ' + R.targets.length + ', axe ' + R.axeFindings.length + ', focus ' + R.focus.length + ', help ' + R.tipFaults.length + ', flow ' + R.flow.length + ', requests ' + R.requests.length + ', errors ' + R.errors.length);
  process.exit(bad ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(2); });
