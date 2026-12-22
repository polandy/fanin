'use strict';
// Proof for mockup.html: nothing moves between states (also not when the currency is switched between USD and CHF, nor
// when the plan is used up, work runs at API cost, a price is missing or the figures are not known),
// no sideways scroll, 44 px targets, 12 px from a field to the buttons under it and 8 px between buttons, help bubbles
// behave, the live flow says what it must, axe clean, no request, no script error.
// Usage: PW=<playwright> AXE=<axe.min.js> [CHROME=<chromium>] [SCHEME=dark] node check.js <file.html> <result.json>
// exit 0 = all green, 1 = a finding, 2 = the check itself broke
const { chromium } = require(process.env.PW || 'playwright');
const fs = require('fs');
const FILE = process.argv[2], RESULT = process.argv[3];
const AXE = fs.readFileSync(process.env.AXE, 'utf8');
const VPS = [[360, 800], [412, 915], [744, 1133], [768, 1024], [1280, 800]];
const TOL = 0.5, SCHEME = process.env.SCHEME || 'light';
const url = (q) => 'file://' + FILE + '?chrome=0&' + q;
// positions: page parts in page coordinates, sheet parts relative to the sheet (it is anchored at the bottom on a phone)
const POS = () => { const o = {}; const y0 = scrollY; scrollTo(0, 0); const sh = document.querySelector('.sheet'); const sr = sh && sh.getBoundingClientRect();
  if (sh) { sh.scrollTop = 0; o['sheet:size'] = [0, 0, Math.round(sr.width * 10) / 10, Math.round(sr.height * 10) / 10]; }
  document.querySelectorAll('[data-pos]').forEach((n) => { const r = n.getBoundingClientRect(); const inSheet = sh && sh.contains(n); if (sh && !inSheet) return;
    const v = r.width === 0 && r.height === 0 ? null : (inSheet ? [r.left - sr.left, r.top - sr.top, r.width, r.height] : [r.left + scrollX, r.top + scrollY, r.width, r.height]).map((x) => Math.round(x * 10) / 10);
    o[(inSheet ? 'sheet:' : '') + n.dataset.pos] = v; });
  scrollTo(0, y0); return o; };
// the list grows with the data: only its place is compared when the data differs
function diff(base, now, opt) { const out = []; opt = opt || {};
  for (const k of Object.keys(base)) { if (opt.skip && opt.skip.test(k)) continue; const a = base[k], b = now[k]; if (b === undefined && opt.loose) continue; if (a === null && b === null) continue;
    if (!a || !b) { out.push(k + ': ' + JSON.stringify(a) + ' -> ' + JSON.stringify(b)); continue; }
    const n = opt.placeOnly && opt.placeOnly.test(k) ? 3 : 4;
    if (a.slice(0, n).some((v, i) => Math.abs(v - b[i]) > TOL)) out.push(k + ': ' + JSON.stringify(a) + ' -> ' + JSON.stringify(b)); }
  return out; }
const QUALITY = () => { const vw = document.documentElement.clientWidth; const res = { overflow: [], targets: [], gaps: [] };
  const vis = (n) => { const r = n.getBoundingClientRect(); const s = getComputedStyle(n); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  const name = (n) => (n.getAttribute('aria-label') || n.textContent || n.tagName).trim().replace(/\s+/g, ' ').slice(0, 28) || n.tagName;
  if (document.documentElement.scrollWidth > vw) res.overflow.push('page: ' + document.documentElement.scrollWidth + ' > ' + vw);
  document.querySelectorAll('body *').forEach((n) => { if (!vis(n) || n.closest('.sr,svg')) return; const r = n.getBoundingClientRect();
    if (r.right > vw + 0.5 || r.left < -0.5) res.overflow.push(n.tagName.toLowerCase() + '.' + String(n.className).split(' ')[0] + ' "' + name(n) + '" reaches ' + Math.round(r.left) + '..' + Math.round(r.right) + ' of ' + vw);
    const s = getComputedStyle(n); if (n.scrollWidth > n.clientWidth + 1 && /auto|scroll/.test(s.overflowX) && !n.dataset.hscroll) res.overflow.push(n.tagName.toLowerCase() + '.' + String(n.className).split(' ')[0] + ' scrolls sideways inside itself: ' + n.scrollWidth + ' > ' + n.clientWidth); });
  document.querySelectorAll('a,button,input,select,textarea,summary').forEach((n) => { if (!vis(n) || n.getAttribute('aria-hidden') === 'true') return; const r = n.getBoundingClientRect(); if (r.width < 43.9 || r.height < 43.9) res.targets.push(name(n) + ' ' + Math.round(r.width) + 'x' + Math.round(r.height)); });
  const B = [...document.querySelectorAll('.btn, .hb i, .toast button, .lnk')].filter(vis).filter((n) => !n.closest('header,nav,.tip,.mk'));
  const F = [...document.querySelectorAll('input, select, .msg span, .pv li, .rm p, .lede, .err p, .empty, .sheet .sec, .where .sec, .cmp, .pstate p, .verdict, .capc p, .tsum')].filter(vis).filter((n) => n.textContent !== '' || n.tagName === 'INPUT');
  const rc = (n) => n.getBoundingClientRect(); const r1 = (v) => Math.round(v * 10) / 10;
  const hov = (a, b) => Math.min(a.right, b.right) - Math.max(a.left, b.left) > 0.5; const vov = (a, b) => Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 0.5;
  const lay = (n) => n.closest('.sheet,.toast');
  for (const b of B) { const br = rc(b); const host = b.matches('.hb i') ? b.parentNode : b;
    for (const f of F) { if (f.contains(b) || b.contains(f) || lay(b) !== lay(f)) continue; const fr = rc(f);
      const dy = br.top - fr.bottom; if (hov(br, fr) && dy > -0.5 && dy < 11.5) res.gaps.push('under ' + r1(dy) + ' < 12: "' + name(host) + '" under "' + name(f) + '"');
      const dx = Math.max(br.left - fr.right, fr.left - br.right); if (vov(br, fr) && dx > -0.5 && dx < 7.5) res.gaps.push('beside ' + r1(dx) + ' < 8: "' + name(host) + '" beside "' + name(f) + '"'); }
    for (const c of B) { if (c === b || c.contains(b) || b.contains(c) || lay(b) !== lay(c)) continue; const cr = rc(c);
      const dy = br.top - cr.bottom; if (hov(br, cr) && dy > -0.5 && dy < 7.5) res.gaps.push('stack ' + r1(dy) + ' < 8: "' + name(host) + '" under button "' + name(c) + '"');
      const dx = br.left - cr.right; if (vov(br, cr) && dx > -0.5 && dx < 7.5) res.gaps.push('next ' + r1(dx) + ' < 8: "' + name(host) + '" right of "' + name(c) + '"'); } }
  res.gaps = [...new Set(res.gaps)]; return res; };
(async () => {
  const browser = await chromium.launch(Object.assign({ args: ['--lang=en-GB'] }, process.env.CHROME ? { executablePath: process.env.CHROME } : {}));
  const R = { file: FILE.split('/').pop(), scheme: SCHEME, moves: [], flow: [], help: [], gaps: [], overflow: [], targets: [], axe: [], requests: [], errors: [], heights: 0, samples: 0, qualityRuns: 0, helpOpened: 0, axeRuns: 0, viewports: {} };
  const open = async (w, hgt, q, scheme) => { const ctx = await browser.newContext({ viewport: { width: w, height: hgt }, hasTouch: true, colorScheme: scheme || SCHEME, reducedMotion: 'reduce', locale: 'en-GB' }); const page = await ctx.newPage();
    page.on('pageerror', (e) => R.errors.push(q + ': ' + e.message)); page.on('console', (m) => { if (m.type() === 'error') R.errors.push(q + ': ' + m.text()); });
    page.on('request', (r) => { if (!r.url().startsWith('file:')) R.requests.push(r.url()); }); await page.goto(url(q)); return { ctx, page }; };
  const pos = async (page) => { R.samples++; return page.evaluate(POS); };
  const quality = async (page, tag) => { const q = await page.evaluate(QUALITY); R.qualityRuns++; for (const k of ['overflow', 'targets', 'gaps']) q[k].forEach((x) => R[k].push(tag + ': ' + x)); };
  const axe = async (page, tag) => { await page.evaluate(AXE); const v = await page.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then((r) => r.violations.map((x) => x.id + ' (' + x.nodes.length + '): ' + x.nodes.slice(0, 2).map((n) => n.target.join(' ')).join(' | ')))); R.axeRuns++; v.forEach((x) => R.axe.push(tag + ': ' + x)); };
  const tips = (page) => page.evaluate(() => [...document.querySelectorAll('.tip')].filter((t) => t.textContent).length);
  const helps = async (page, tag, base, scope) => { const sel = scope + ' .hb:visible'; const opt = undefined; const n = await page.locator(sel).count();
    for (let i = 0; i < n; i++) { const b = page.locator(sel).nth(i); const name = tag + ' help#' + i; await b.evaluate((n) => n.scrollIntoView({ block: 'center' })); const y0 = await page.evaluate(() => scrollY);
      if (i % 2 === 0) await b.tap(); else { await b.focus(); await page.keyboard.press('Enter'); }
      const st = await b.evaluate((btn) => { const t = btn._tip.getBoundingClientRect(); return { expanded: btn.getAttribute('aria-expanded'), text: btn._tip.textContent.length, role: btn._tip.getAttribute('role'), left: t.left, right: t.right, top: t.top, vw: document.documentElement.clientWidth, sw: document.documentElement.scrollWidth, y: scrollY }; });
      R.helpOpened++;
      if (await tips(page) !== 1) R.help.push(name + ': not exactly one bubble open');
      if (st.expanded !== 'true' || !st.text || st.role !== 'status') R.help.push(name + ': not announced as open');
      if (st.left < 0 || st.right > st.vw + 0.5 || st.sw > st.vw) R.help.push(name + ': leaves the viewport');
      if (st.top < 0) R.help.push(name + ': above the screen');
      if (Math.abs(st.y - y0) > TOL) R.help.push(name + ': the page scrolled ' + (st.y - y0));
      diff(base, await pos(page), opt).forEach((d) => R.moves.push(name + ' open: ' + d));
      if (i === 0) await axe(page, name);
      if (i % 2 === 0) { await page.keyboard.press('Escape'); const f = await b.evaluate((btn) => document.activeElement === btn); if (await tips(page) || !f) R.help.push(name + ': Esc did not close and give the focus back'); }
      else { if (scope === '.sheet') await page.locator('#pv-t').tap(); else await page.locator('[data-pos=h1]').tap(); if (await tips(page)) R.help.push(name + ': a tap outside did not close'); }
      diff(base, await pos(page), opt).forEach((d) => R.moves.push(name + ' closed: ' + d)); }
    if (n > 1) { await page.locator(sel).nth(0).tap(); await page.locator(sel).nth(1).tap(); if (await tips(page) !== 1) R.help.push(tag + ': two bubbles at once'); await page.keyboard.press('Escape'); } };
  for (const [w, hgt] of VPS) { const vp = w + 'x' + hgt; const ax = w === 412 || w === 1280; const at = { samples: R.samples, moves: R.moves.length, flow: R.flow.length };
    // 1. the page with one list: every part, rows included, stays where it is
    let base = null, baseH = 0;
    for (const s of ['owner', 'waiting', 'apicost', 'back', 'other', 'unknown', 'unpriced', 'stale', 'loss', 'offline', 'saved', 'refused']) { const { ctx, page } = await open(w, hgt, 'state=' + s); const p = await pos(page);
      // the line for no connection and for a refusal lies over the page: the page is as high as without it, and the line is on screen
      const hh = await page.evaluate(() => document.documentElement.scrollHeight); R.heights++;
      if (!base) { base = p; baseH = hh; } else { diff(base, p).forEach((d) => R.moves.push(vp + ' page ' + s + ': ' + d)); if (Math.abs(hh - baseH) > TOL) R.moves.push(vp + ' page ' + s + ': the page is ' + hh + ' px high, ' + baseH + ' without the line'); }
      if (s === 'offline' || s === 'refused') { const nb = await page.evaluate(() => { const n = document.querySelector('[data-pos=notice]'); if (!n) return null; const r = n.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, left: r.left, right: r.right, vw: innerWidth, vh: innerHeight, btn: !!n.querySelector('button'), role: n.getAttribute('role') }; });
        if (!nb || !nb.btn || nb.role !== 'alert') R.flow.push(vp + ' page ' + s + ': no line with its button'); else if (nb.top < 0 || nb.bottom > nb.vh || nb.left < 0 || nb.right > nb.vw) R.flow.push(vp + ' page ' + s + ': the line leaves the screen'); }
      await quality(page, vp + ' page ' + s); if (ax) { await axe(page, vp + ' page ' + s); const d = await open(w, hgt, 'state=' + s + '&theme=' + (SCHEME === 'dark' ? 'light' : 'dark')); await axe(d.page, vp + ' page ' + s + ' other look'); await d.ctx.close(); } await ctx.close(); }
    // 2. other data: the parts around the list stay, the list keeps its place
    for (const s of ['single', 'gap', 'chf', 'mixed', 'empty', 'loading']) { const { ctx, page } = await open(w, hgt, 'state=' + s);
      diff(base, await pos(page), { skip: /^(row-|cap|help-cap)/, placeOnly: /^list$/ }).forEach((d) => R.moves.push(vp + ' page ' + s + ': ' + d)); await quality(page, vp + ' page ' + s); if (ax) await axe(page, vp + ' page ' + s); await ctx.close(); }
    { const { ctx, page } = await open(w, hgt, 'state=error'); const p = await pos(page); diff({ up: base.up, h1: base.h1, intro: base.intro }, p).forEach((d) => R.moves.push(vp + ' page error: ' + d)); await quality(page, vp + ' page error'); if (ax) await axe(page, vp + ' page error'); await ctx.close(); }
    for (const v of ['where', 'where-chf', 'report']) { const { ctx, page } = await open(w, hgt, 'view=' + v); await quality(page, vp + ' ' + v); if (ax) await axe(page, vp + ' ' + v); await ctx.close(); }
    // 3. the editor: every state of the sheet has the same size and the same places
    let sb = null;
    for (const q of ['state=owner&sheet=add', 'state=owner&sheet=valid', 'state=single&sheet=valid', 'state=owner&sheet=past', 'state=owner&sheet=overlap', 'state=owner&sheet=sameday', 'state=owner&sheet=zero', 'state=owner&sheet=saving', 'state=owner&sheet=soffline',
      'state=owner&sheet=chf', 'state=owner&sheet=norate', 'state=chf&sheet=add', 'state=chf&sheet=chf', 'state=chf&sheet=valid', 'state=mixed&sheet=valid', 'state=mixed&sheet=overlap']) {
      const { ctx, page } = await open(w, hgt, q); await page.locator('.sheet').waitFor(); const p = await pos(page);
      if (!sb) sb = p; else diff(sb, p).forEach((d) => R.moves.push(vp + ' ' + q + ': ' + d));
      await quality(page, vp + ' ' + q); if (ax) await axe(page, vp + ' ' + q); await ctx.close(); }
    for (const st of ['owner', 'chf']) { const { ctx, page } = await open(w, hgt, 'state=' + st + '&sheet=edit'); await page.locator('.sheet').waitFor(); diff(sb, await pos(page), { skip: /^sheet:size$/ }).forEach((d) => R.moves.push(vp + ' sheet edit ' + st + ': ' + d)); await quality(page, vp + ' sheet edit ' + st); if (ax) await axe(page, vp + ' sheet edit ' + st); await ctx.close(); }
    // 3b. the two new sheets: tokens and prices, and what happens when the plan is used up; each keeps its size and places
    for (const grp of [['state=owner&sheet=tokens', 'state=apicost&sheet=tokens', 'state=unpriced&sheet=tokens', 'state=stale&sheet=tokens', 'state=owner&sheet=tokensp', 'state=chf&sheet=tokens'], ['state=owner&sheet=cap', 'state=owner&sheet=capgo', 'state=apicost&sheet=cap', 'state=offline&sheet=capgo']]) { let gb = null;
      for (const q of grp) { const { ctx, page } = await open(w, hgt, q); await page.locator('.sheet').waitFor(); const p = await pos(page);
        if (!gb) gb = p; else diff(gb, p).forEach((d) => R.moves.push(vp + ' ' + q + ': ' + d));
        await quality(page, vp + ' ' + q); if (ax) await axe(page, vp + ' ' + q); await ctx.close(); } }
    // 3c. the three amounts are kept apart: each word once, each with its own mark, and real money is never the dashed one
    { const { ctx, page } = await open(w, hgt, 'state=apicost'); const k = await page.evaluate(() => [...document.querySelectorAll('.val .vrow')].map((r) => [r.querySelector('b').textContent, (r.querySelector('.sw') || { className: '' }).className, r.querySelector('.v').textContent]));
      const want = [['Plan fee', 'sw fee', '127.74 USD'], ['API cost on top', 'sw ontop', '41.20 USD'], ['Paid in total', '', '168.94 USD'], ['Would have cost at API prices', 'sw hyp', '941.20 USD']];
      if (JSON.stringify(k) !== JSON.stringify(want)) R.flow.push(vp + ' the three amounts: got ' + JSON.stringify(k)); await ctx.close(); }
    // 4. the live flow on one page: open, type, wait for the verdict, get refused, repair, save, undo
    const { ctx, page } = await open(w, hgt, 'x=1');
    const pb = await pos(page); diff(base, pb).forEach((d) => R.moves.push(vp + ' live start: ' + d));
    await helps(page, vp + ' page', pb, '#page');
    // tokens on demand: open, look at a period, close; the page did not move
    await page.locator('#tk-btn').tap(); await page.locator('.sheet').waitFor(); const tb = await pos(page); await page.selectOption('#tk-win', '1'); diff(tb, await pos(page)).forEach((d) => R.moves.push(vp + ' live tokens of a period: ' + d));
    if (!/Would have cost at API prices/.test(await page.locator('.tsum').textContent())) R.flow.push(vp + ' the tokens sheet does not name the sum'); await page.locator('[data-pos=tk-acts] button').tap(); diff(pb, await pos(page)).forEach((d) => R.moves.push(vp + ' live tokens closed: ' + d));
    // plan used up: wait is the default, going on needs a limit, saving has Undo, nothing on the page moves
    await page.locator('#cap-chg').tap(); await page.locator('.sheet').waitFor(); const cb = await pos(page);
    if (!(await page.locator('#cap-wait').isChecked()) || !(await page.locator('#cap-usd').isDisabled())) R.flow.push(vp + ' the default is not: wait for the reset');
    await page.locator('[data-pos=cap-go]').tap(); diff(cb, await pos(page)).forEach((d) => R.moves.push(vp + ' live go on chosen: ' + d)); if (!(await page.locator('[data-pos=cap-save]').isDisabled())) R.flow.push(vp + ' going on can be saved without a limit');
    await page.fill('#cap-usd', '0'); if (!(await page.locator('[data-pos=cap-save]').isDisabled())) R.flow.push(vp + ' a limit of 0 can be saved'); diff(cb, await pos(page)).forEach((d) => R.moves.push(vp + ' live limit refused: ' + d));
    await page.fill('#cap-usd', '50'); diff(cb, await pos(page)).forEach((d) => R.moves.push(vp + ' live limit typed: ' + d)); await quality(page, vp + ' live limit'); await page.locator('[data-pos=cap-save]').tap();
    await page.waitForFunction(() => { const t = document.querySelector('.toast'); return t && /^Saved: fanin goes on at API cost, up to 50 USD/.test(t.textContent); }); diff(pb, await pos(page)).forEach((d) => R.moves.push(vp + ' live limit saved: ' + d));
    if (!/up to 50 USD a month/.test(await page.locator('[data-pos=cap-p]').textContent())) R.flow.push(vp + ' the card does not show the saved limit');
    await page.locator('.toast button').tap(); await page.waitForFunction(() => /Undone/.test(document.querySelector('.toast').textContent)); if (!/waits for the reset/.test(await page.locator('[data-pos=cap-p]').textContent())) R.flow.push(vp + ' Undo did not bring the setting back');
    diff(pb, await pos(page)).forEach((d) => R.moves.push(vp + ' live limit undone: ' + d));
    await page.locator('#add').tap(); await page.locator('.sheet').waitFor();
    const live = async (what) => diff(sb, await pos(page)).forEach((d) => R.moves.push(vp + ' live ' + what + ': ' + d));
    const settled = () => page.waitForFunction(() => document.querySelector('#pv-n').textContent === '');
    await live('sheet opened');
    await page.fill('#c-from', '2027-03-15'); await live('first day typed'); await page.fill('#c-amount', '60'); await live('fee typed, check pending'); await settled(); await live('verdict ok');
    await page.fill('#c-label', 'Small plan'); await settled(); await live('name typed');
    // USD to CHF and back: the rate field keeps its place, no rate is refused, the USD figure comes with the verdict
    const says = async (sel, re, what) => { const t = await page.locator(sel).textContent(); if (!re.test(t)) R.flow.push(vp + ' ' + what + ': got "' + t + '"'); };
    const is = async (ok, what) => { if (!(await ok())) R.flow.push(vp + ' ' + what); };
    await is(() => page.locator('#c-rate').isDisabled(), 'the rate field is on for USD'); await says('[data-pos=save]', /Save period/, 'save label'); await is(() => page.locator('[data-pos=save]').isEnabled(), 'save is off for a valid USD period');
    await page.locator('[data-pos=cur-CHF]').tap(); await live('currency CHF chosen, check pending'); await settled(); await live('refused: no rate');
    await says('#pv', /Not accepted: per_usd is missing for a fee in CHF/, 'no rate is not refused with its text'); await is(() => page.locator('[data-pos=save]').isDisabled(), 'save is on without a rate'); await is(() => page.locator('#c-rate').isEnabled(), 'the rate field is off for CHF');
    await quality(page, vp + ' live no rate');
    await page.fill('#c-rate', '0.80'); await live('rate typed, check pending'); await settled(); await live('CHF verdict ok');
    await says('#m-fee', /60 CHF is 75\.00 USD a month/, 'the USD figure of the CHF fee is missing'); await is(() => page.locator('[data-pos=save]').isEnabled(), 'save is off for a valid CHF period');
    await page.locator('[data-pos=cur-USD]').tap(); await live('currency USD chosen, check pending'); await settled(); await live('back to USD'); await says('#m-fee', /as on your invoice/, 'the USD hint is missing');
    await page.locator('[data-pos=cur-CHF]').tap(); await settled(); await live('CHF again'); await is(async () => (await page.locator('#c-rate').inputValue()) === '0.80', 'the typed rate was lost');
    await page.fill('#c-to', '2027-02-01'); await settled(); await live('refused: last day before first'); await quality(page, vp + ' live refused');
    await page.fill('#c-to', ''); await page.fill('#c-amount', '0'); await settled(); await live('refused: fee 0');
    await page.fill('#c-amount', '60'); await page.fill('#c-from', '2026-12-01'); await page.fill('#c-to', '2027-01-31'); await settled(); await live('refused: overlap with its repair button');
    await page.locator('[data-pos=fix]').tap(); await settled(); await live('repaired by the button');
    await helps(page, vp + ' sheet', sb, '.sheet');
    await page.locator('[data-pos=save]').tap(); await live('saving'); await page.waitForFunction(() => { const t = document.querySelector('.toast'); return t && /^Saved/.test(t.textContent); });
    diff(base, await pos(page), { skip: /^(row-|cap|help-cap)/, placeOnly: /^list$/ }).forEach((d) => R.moves.push(vp + ' live saved: ' + d)); await quality(page, vp + ' live saved');
    await page.locator('.toast button').tap(); await page.waitForFunction(() => /Undone/.test(document.querySelector('.toast').textContent));
    diff(base, await pos(page)).forEach((d) => R.moves.push(vp + ' live undone: ' + d));
    await ctx.close();
    R.viewports[vp] = { samples: R.samples - at.samples, moves: R.moves.length - at.moves, flow: R.flow.length - at.flow };
  }
  await browser.close();
  const bad = R.moves.length + R.flow.length + R.help.length + R.gaps.length + R.overflow.length + R.targets.length + R.axe.length + R.requests.length + R.errors.length;
  R.verdict = bad ? 'FAIL' : 'PASS';
  fs.writeFileSync(RESULT, JSON.stringify(R, null, 1));
  console.log(R.verdict + ' ' + FILE.split('/').pop() + ' (' + SCHEME + '): position samples ' + R.samples + ', quality runs ' + R.qualityRuns + ', help bubbles opened ' + R.helpOpened + ', axe runs ' + R.axeRuns + ' | moves ' + R.moves.length + ', flow ' + R.flow.length + ', help ' + R.help.length + ', gaps ' + R.gaps.length + ', sideways ' + R.overflow.length + ', small targets ' + R.targets.length + ', axe ' + R.axe.length + ', requests ' + R.requests.length + ', errors ' + R.errors.length);
  console.log(Object.keys(R.viewports).map((v) => v + ': ' + R.viewports[v].samples + ' samples, ' + R.viewports[v].moves + ' moves').join(' | '));
  process.exit(bad ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(2); });
