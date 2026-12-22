'use strict';
// Proof for mockup.html: nothing jumps, help bubbles behave, button distances hold (UI-N16), no sideways scroll,
// 44 px targets, axe clean, no request. SCHEME=dark runs the whole proof in the dark look (default light).
// Usage (Playwright container, no network): node check.js <file.html> <result.json>   exit 0 = all green, 1 = a finding
const { chromium } = require(process.env.PW || 'playwright');
const fs = require('fs');
const FILE = process.argv[2], RESULT = process.argv[3];
const AXE = fs.readFileSync(process.env.AXE, 'utf8');
const VPS = [[360, 800], [412, 915], [744, 1133], [1133, 744], [1280, 800]];
const TOL = 0.5;
const SCHEME = process.env.SCHEME || 'light';
// UI-N16: a drawn button is at least 12 px under a field, a chip list or a hint, at least 8 px beside one and 8 px from
// the next button; a row marked data-gap="<under>,<between>" has exactly these distances. The "?" counts by its drawn circle.
const GAPS = () => {
  const vis = (n) => { const r = n.getBoundingClientRect(); const s = getComputedStyle(n); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  const name = (n) => (n.getAttribute('aria-label') || n.textContent || n.tagName).trim().replace(/\s+/g, ' ').slice(0, 26) || n.tagName;
  const root = document;
  const B = [...root.querySelectorAll('.btn, .seg label, .chips button, .toast button, .hb i')].filter(vis).filter((n) => !n.closest('header,nav,.tip,.pop,.mk'));
  const F = [...root.querySelectorAll('input:not([type=radio]):not([type=checkbox]), textarea, select, .chips, .msg span, .st p, .ck .d, pre')].filter(vis).filter((n) => !n.closest('header,nav,.pop,.mk'));
  const rc = (n) => n.getBoundingClientRect();
  const hov = (a, b) => Math.min(a.right, b.right) - Math.max(a.left, b.left) > 0.5;
  const vov = (a, b) => Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 0.5;
  const lay = (n) => n.closest('.sheet,.toast'); // an overlay is compared only with itself
  const out = [];
  const r1 = (v) => Math.round(v * 10) / 10;
  for (const b of B) { const br = rc(b); const host = b.matches('.hb i') ? b.parentNode : b;
    for (const f of F) { if (f.contains(b) || b.contains(f) || lay(b) !== lay(f)) continue; const fr = rc(f);
      const dy = br.top - fr.bottom; if (hov(br, fr) && dy > -0.5 && dy < 11.5) out.push('under ' + r1(dy) + ' < 12: "' + name(host) + '" under ' + (f.className || f.tagName).toString().split(' ')[0] + ' "' + name(f) + '"');
      const dx = Math.max(br.left - fr.right, fr.left - br.right); if (vov(br, fr) && dx > -0.5 && dx < 7.5) out.push('beside ' + r1(dx) + ' < 8: "' + name(host) + '" beside "' + name(f) + '"'); }
    for (const c of B) { if (c === b || c.contains(b) || b.contains(c) || lay(b) !== lay(c)) continue; const cr = rc(c);
      const dy = br.top - cr.bottom; if (hov(br, cr) && dy > -0.5 && dy < 7.5) out.push('stack ' + r1(dy) + ' < 8: "' + name(host) + '" under button "' + name(c.matches('.hb i') ? c.parentNode : c) + '"');
      const dx = br.left - cr.right; if (vov(br, cr) && dx > -0.5 && dx < 7.5) out.push('next ' + r1(dx) + ' < 8: "' + name(host) + '" right of "' + name(c.matches('.hb i') ? c.parentNode : c) + '"'); } }
  const exact = [];
  document.querySelectorAll('[data-gap]').forEach((row) => { if (!vis(row)) return; const kids = [...row.children].filter(vis); const prev = row.previousElementSibling; const want = row.dataset.gap.split(',').map(Number);
    if (want[0] && prev && vis(prev)) { const d = r1(rc(kids[0] || row).top - rc(prev).bottom); if (Math.abs(d - want[0]) > 0.5) exact.push('row ' + row.dataset.gapName + ': ' + d + ' px under its field, want ' + want[0]); }
    for (let i = 1; i < kids.length; i++) { const a = rc(kids[i - 1]), b = rc(kids[i]); if (Math.abs(a.top - b.top) > 2) continue; const d = r1(b.left - a.right); if (Math.abs(d - want[1]) > 0.5) exact.push('row ' + row.dataset.gapName + ': ' + d + ' px between neighbours, want ' + want[1]); } });
  return [...new Set(out.concat(exact))];
};
const url = (q) => 'file://' + FILE + '?chrome=0&' + q;
// positions are read with the page scrolled to the top, so a sticky header or side column compares like with like
const pos = (page) => page.evaluate(() => { const o = {}; const y0 = scrollY; scrollTo(0, 0); document.querySelectorAll('[data-pos]').forEach((n) => { const r = n.getBoundingClientRect(); o[n.dataset.pos] = r.width === 0 && r.height === 0 ? null : (n.closest('.top') ? [r.left, r.top, r.width, r.height] : [r.left + scrollX, r.top + scrollY, r.width, r.height]).map((v) => Math.round(v * 10) / 10); }); scrollTo(0, y0); return o; });
function diff(base, now) { const out = []; for (const k of Object.keys(base)) { const a = base[k], b = now[k]; if (a === null && b === null) continue; if (!a || !b) { out.push(k + ': ' + JSON.stringify(a) + ' -> ' + JSON.stringify(b)); continue; } if (a.some((v, i) => Math.abs(v - b[i]) > TOL)) out.push(k + ': ' + JSON.stringify(a) + ' -> ' + JSON.stringify(b)); } return out; }
(async () => {
  const browser = await chromium.launch();
  const R = { file: FILE, moves: [], help: [], gaps: [], overflow: [], targets: [], axe: [], requests: [], errors: [], samples: 0, helpOpened: 0, axeRuns: 0 };
  const open = async (w, hgt, q, scheme) => { const ctx = await browser.newContext({ viewport: { width: w, height: hgt }, hasTouch: true, colorScheme: scheme || SCHEME, reducedMotion: 'reduce' }); const page = await ctx.newPage(); page.on('pageerror', (e) => R.errors.push(q + ': ' + e.message)); page.on('request', (r) => { if (!r.url().startsWith('file:')) R.requests.push(r.url()); }); await page.goto(url(q)); return { ctx, page }; };
  const quality = async (page, tag) => {
    const m = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }));
    if (m.sw > m.cw) R.overflow.push(tag + ': ' + m.sw + ' > ' + m.cw);
    const small = await page.evaluate(() => [...document.querySelectorAll('a,button,select,textarea,summary,input,[role=option]')].filter((n) => { const r = n.getBoundingClientRect(); const s = getComputedStyle(n); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && !n.disabled && (r.width < 43.9 || r.height < 43.9); }).map((n) => (n.getAttribute('aria-label') || n.textContent || n.tagName).trim().slice(0, 30) + ' ' + Math.round(n.getBoundingClientRect().width) + 'x' + Math.round(n.getBoundingClientRect().height)));
    small.forEach((s) => R.targets.push(tag + ': ' + s));
    (await page.evaluate(GAPS)).forEach((g) => R.gaps.push(tag + ': ' + g)); R.gapChecks = (R.gapChecks || 0) + 1;
  };
  const axe = async (page, tag) => { await page.evaluate(AXE); const v = await page.evaluate(() => window.axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] }).then((r) => r.violations.map((x) => x.id + ' (' + x.nodes.length + '): ' + x.nodes.slice(0, 2).map((n) => n.target.join(' ')).join(' | ')))); R.axeRuns++; v.forEach((x) => R.axe.push(tag + ': ' + x)); };
  // every help bubble: opens by tap and by keyboard, one at a time, closes with Esc (focus back) and a tap outside,
  // lies inside the viewport width, does not touch its own field, moves nothing and does not scroll the page
  const helps = async (page, tag, base) => {
    const n = await page.locator('.hb:visible').count();
    for (let i = 0; i < n; i++) {
      const b = page.locator('.hb:visible').nth(i);
      await b.evaluate((n) => n.scrollIntoView({ block: 'center' })); const y0 = await page.evaluate(() => scrollY);
      if (i % 2 === 0) await b.tap(); else { await b.focus(); await page.keyboard.press('Enter'); }
      const st = await b.evaluate((btn) => { const tips = [...document.querySelectorAll('.tip')].filter((t) => t.textContent); const tip = btn._tip; const a = btn._anchor().getBoundingClientRect(); const t = tip.getBoundingClientRect(); return { open: tips.length, expanded: btn.getAttribute('aria-expanded'), text: tip.textContent.length, role: tip.getAttribute('role'), overlap: !(t.bottom <= a.top + 0.5 || t.top >= a.bottom - 0.5), left: t.left, right: t.right, vw: document.documentElement.clientWidth, sw: document.documentElement.scrollWidth, y: scrollY, top: t.top, head: document.querySelector('.top').getBoundingClientRect().bottom }; });
      R.helpOpened++;
      const name = tag + ' help#' + i;
      if (st.open !== 1) R.help.push(name + ': ' + st.open + ' bubbles open');
      if (st.expanded !== 'true' || !st.text || st.role !== 'status') R.help.push(name + ': not announced as open');
      if (st.overlap) R.help.push(name + ': covers its own field');
      if (st.left < 0 || st.right > st.vw + 0.5 || st.sw > st.vw) R.help.push(name + ': leaves the viewport');
      if (st.top < st.head - 0.5) R.help.push(name + ': under the header');
      if (Math.abs(st.y - y0) > TOL) R.help.push(name + ': the page scrolled ' + (st.y - y0));
      diff(base, await pos(page)).forEach((d) => R.moves.push(name + ' open: ' + d)); R.samples++;
      if (i === 1) await axe(page, name);
      if (i % 2 === 0) { await page.keyboard.press('Escape'); const f = await b.evaluate((btn) => document.activeElement === btn || !document.querySelector('.tip:not(:empty)')); const still = await page.evaluate(() => [...document.querySelectorAll('.tip')].filter((t) => t.textContent).length); if (still || !f) R.help.push(name + ': Esc did not close'); }
      else { await page.touchscreen.tap(5, 300); const still = await page.evaluate(() => [...document.querySelectorAll('.tip')].filter((t) => t.textContent).length); if (still) R.help.push(name + ': a tap outside did not close'); }
      diff(base, await pos(page)).forEach((d) => R.moves.push(name + ' closed: ' + d)); R.samples++;
    }
    // one at a time: open the first, then the second
    if (n > 1) { await page.locator('.hb:visible').nth(0).tap(); await page.locator('.hb:visible').nth(1).tap(); const c = await page.evaluate(() => [...document.querySelectorAll('.tip')].filter((t) => t.textContent).length); if (c !== 1) R.help.push(tag + ': two bubbles at once'); await page.keyboard.press('Escape'); }
  };
  for (const [w, hgt] of VPS) {
    const vp = w + 'x' + hgt;
    for (const fold of ['closed', 'open']) {
      const states = fold === 'closed' ? ['first', 'checking', 'points', 'strict', 'filled', 'offline', 'refusal'] : ['filled', 'refusal', 'offline', 'points'];
      let base = null;
      for (const s of states) {
        const { ctx, page } = await open(w, hgt, 'state=' + s + '&fold=' + fold);
        const p = await pos(page); R.samples++;
        if (!base) base = p; else diff(base, p).forEach((d) => R.moves.push(vp + ' fold ' + fold + ' state ' + s + ': ' + d));
        await quality(page, vp + ' ' + fold + ' ' + s);
        if (w === 412 || w === 1280) { await axe(page, vp + ' ' + fold + ' ' + s + ' light'); }
        await ctx.close();
        if (w === 412 || w === 1280) { const d = await open(w, hgt, 'state=' + s + '&fold=' + fold + '&theme=dark', 'dark'); await axe(d.page, vp + ' ' + fold + ' ' + s + ' dark'); await d.ctx.close(); }
      }
      // the live flow on one page: choose, type, wait for the check, repair, open pickers, open every help bubble
      const { ctx, page } = await open(w, hgt, 'state=first&fold=' + fold);
      const live = async (what) => { diff(base, await pos(page)).forEach((d) => R.moves.push(vp + ' fold ' + fold + ' live ' + what + ': ' + d)); R.samples++; };
      await page.selectOption('#c-project', 'harbor'); await live('project chosen');
      await page.locator('#c-text').pressSequentially('Fix the empty export', { delay: 5 }); await live('typing, check pending');
      await page.waitForFunction(() => document.querySelector('#ck-n').textContent.includes('of 5')); await live('check settled with open points');
      await page.locator('.ck li[data-c=no_tests] button').tap(); await page.waitForFunction(() => document.querySelector('.ck li[data-c=no_tests]').dataset.s === 'ok'); await live('one point repaired');
      await page.locator('#c-kind input[value=analyze]').check({ force: true }); await page.waitForFunction(() => document.querySelector('#ck-n').textContent === 'not checked'); await live('kind analysis');
      await page.locator('#c-kind input[value=pr]').check({ force: true }); await page.waitForFunction(() => document.querySelector('#ck-n').textContent.includes('of 5')); await live('kind change');
      if (fold === 'open') {
        await page.locator('#c-paths').focus(); await page.locator('#pop-paths li').first().waitFor(); await live('files picker open'); await quality(page, vp + ' picker');
        if (w === 412) await axe(page, vp + ' picker open');
        await page.keyboard.press('ArrowDown'); await page.keyboard.press('Escape'); await live('files picker closed');
        await page.locator('#c-after').focus(); await page.locator('#pop-after li').first().waitFor(); await live('waits-for picker open'); await page.keyboard.press('Escape');
        await page.selectOption('#c-project', 'orchard'); await page.waitForFunction(() => document.querySelector('#c-lane').disabled); await live('project without work areas and file list');
        await page.selectOption('#c-project', 'harbor');
      }
      await page.waitForTimeout(450);
      await helps(page, vp + ' fold ' + fold, base);
      await ctx.close();
    }
    // sheet, sent and the two page-level states: quality only
    for (const s of ['sent', 'noproject', 'fromask']) { const { ctx, page } = await open(w, hgt, 'state=' + s); await quality(page, vp + ' ' + s); if (w === 412 || w === 1280) await axe(page, vp + ' ' + s); await ctx.close(); }
    const { ctx, page } = await open(w, hgt, 'state=points'); await page.locator('[data-pos=send]').tap(); await page.locator('.sheet').waitFor(); await quality(page, vp + ' sheet'); if (w === 412 || w === 1280) await axe(page, vp + ' sheet');
    await page.getByRole('button', { name: 'Add as it is' }).tap(); await page.locator('#sent-t').waitFor(); await quality(page, vp + ' sent after sheet'); await ctx.close();
  }
  await browser.close();
  const bad = R.moves.length + R.help.length + R.gaps.length + R.overflow.length + R.targets.length + R.axe.length + R.requests.length + R.errors.length;
  R.scheme = SCHEME; R.verdict = bad ? 'FAIL' : 'PASS';
  fs.writeFileSync(RESULT, JSON.stringify(R, null, 1));
  console.log(R.verdict + ' ' + FILE.split('/').pop() + ': samples ' + R.samples + ', help bubbles opened ' + R.helpOpened + ', axe runs ' + R.axeRuns + ' | moves ' + R.moves.length + ', help ' + R.help.length + ', gaps ' + R.gaps.length + ', overflow ' + R.overflow.length + ', small targets ' + R.targets.length + ', axe ' + R.axe.length + ', requests ' + R.requests.length + ', errors ' + R.errors.length);
  process.exit(bad ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(2); });
