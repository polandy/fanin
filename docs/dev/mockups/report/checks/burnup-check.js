'use strict';
// Check of the plan (burnup) in mockup.html. Usage: node check.js [mockup file]; needs Playwright. Exit 1 on any failure.
const { chromium } = require('playwright'); const path = require('path');
const FILE = path.resolve(process.argv[2] || path.join(__dirname, '..', 'index.html'));
const PLANS = ['falling', 'growing', 'batch', 'paused', 'nomerge', 'late', 'empty'], WEEKS = ['good', 'mixed', 'bad', 'thin'];
const RANGES = ['range=today', 'range=yesterday', 'range=24h', 'range=7d', 'range=30d', 'range=90d', 'range=month', 'range=lastmonth', 'range=all', 'from=2026-11-03&to=2026-11-20'];
const PRJ = ['', '&project=quill', '&project=lumen', '&project=quill&project=harbor'];
const SIZES = [[360, 800], [412, 915], [744, 1133], [768, 1024], [1280, 900]];
const fail = {}, n = { points: 0, ledgers: 0, taps: 0, pages: 0, texts: 0, targets: 0, focus: 0, offsets: 0, frames: 0 };
const bad = (k, m) => { (fail[k] = fail[k] || []).push(m); };
const url = (q, hash) => 'file://' + FILE + '?chrome=0' + (q ? '&' + q : '') + (hash || '#report');
// every number of the plan, read from the page's own functions and from what is drawn
const SUMS = () => {
  const out = [], num = (e) => { const t = e.textContent.replace(/\s/g, ''); return t === '–' ? null : Number(t); };
  const o = planSpec(), w = o.win; let prev = null;
  o.pts.forEach((p, i) => {
    if (p.na) { prev = null; return; }
    if (p.open !== p.scope - p.done) out.push('step ' + i + ': open is not planned - done');
    if ([p.scope, p.done, p.open, p.D.ad, p.D.dr, p.D.fin].some((v) => !Number.isInteger(v) || v < 0)) out.push('step ' + i + ': not a whole number from 0');
    if (prev != null && p.open - prev !== p.D.ad - p.D.dr - p.D.fin) out.push('step ' + i + ': change of open');
    prev = p.open;
  });
  if (w.open0 + w.ad - w.dr - w.fin !== w.open) out.push('ledger');
  if (w.ks.reduce((a, b) => a + b, 0) !== w.ad || w.ks.some((v) => v < 0)) out.push('origins do not add up to added: ' + w.ks);
  const parts = growthOf(S.projects).map((x) => x.w);
  for (const k of ['open0', 'ad', 'dr', 'fin', 'open']) if (parts.reduce((a, x) => a + x[k], 0) !== w[k]) out.push('projects do not add up: ' + k);
  const nn = [...document.querySelectorAll('.pl-sum .nn')].map(num);
  if (nn.length === 5) { if (w.norec ? nn.some((v) => v != null) : nn[0] + nn[1] - nn[2] - nn[3] !== nn[4]) out.push('drawn ledger ' + nn); if (!w.norec && nn[4] !== w.open) out.push('drawn open'); }
  const tile = document.querySelector('[data-fig=open] b'); if (tile && num(tile) !== planAt(S.w.b, S.projects).open) out.push('tile differs from the ledger');
  const m = document.querySelector('[data-fig=merged] b'); if (m && !HOURS[S.range] && !w.norec && !w.cut && num(m) > w.fin) out.push('more merged than finished');
  const f = forecast(S.projects); if (f.kind === 'range' && !(f.lo >= 1 && f.hi >= f.lo)) out.push('forecast order');
  if (/NaN|undefined|Infinity/.test(document.querySelector('main').textContent)) out.push('broken text');
  return { out, points: o.pts.length };
};
const SNAP = () => [document.documentElement.scrollHeight, scrollY, ...[...document.querySelectorAll('main section,main h3,main p,main .dv-chart,main .dv-read,main .leg,main .seg,main .fig,main dl,main details')].filter((e) => e.getClientRects().length && !e.closest('.dv-tab') && !e.closest('.bub')).map((e) => Math.round((e.getBoundingClientRect().top + scrollY) * 100) / 100)];
const same = (a, b) => a.length === b.length && a.every((v, i) => Math.abs(v - b[i]) < 0.02);
const CONTRAST = () => { // text and lines of the plan card against the backgrounds they stand on
  const cv = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
  const rgb = (c) => { cv.clearRect(0, 0, 1, 1); cv.fillStyle = c; cv.fillRect(0, 0, 1, 1); const d = cv.getImageData(0, 0, 1, 1).data; return [d[0], d[1], d[2], d[3] / 255]; };
  const L = (c) => { const f = c.slice(0, 3).map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }); return 0.2126 * f[0] + 0.7152 * f[1] + 0.0722 * f[2]; };
  const R = (a, b) => { const x = L(a), y = L(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
  const back = (e) => { for (; e; e = e.parentElement) { const c = rgb(getComputedStyle(e).backgroundColor); if (c[3] > 0.99) return c; } return [255, 255, 255, 1]; }, out = []; let k = 0;
  for (const e of document.querySelectorAll('.pl-card *')) {
    if (e.closest('svg') || e.closest('.ghost') || !e.getClientRects().length || ![...e.childNodes].some((x) => x.nodeType === 3 && x.textContent.trim())) continue;
    k++; const r = R(rgb(getComputedStyle(e).color), back(e)); if (r < 4.5) out.push(e.textContent.slice(0, 30) + ' ' + r.toFixed(2));
  }
  const css = getComputedStyle(document.documentElement), card = rgb(css.getPropertyValue('--card')), band = rgb(css.getPropertyValue('--accent-bg'));
  for (const e of document.querySelectorAll('.pl-card svg text')) { k++; const c = rgb(getComputedStyle(e).fill); for (const b of [card, band]) { const r = R(c, b); if (r < 4.5) out.push('svg ' + e.textContent + ' ' + r.toFixed(2)); } }
  for (const s of ['.ps', '.tr']) for (const e of document.querySelectorAll('.pl-card svg ' + s)) for (const b of [card, band]) if (R(rgb(getComputedStyle(e).stroke), b) < 3) out.push('line ' + s);
  return { out, k };
};
(async () => {
  const b = await chromium.launch();
  const open = async (w, h, scheme) => {
    const c = await b.newContext({ viewport: { width: w, height: h }, hasTouch: w < 1100, colorScheme: scheme || 'light', reducedMotion: 'reduce' }), p = await c.newPage();
    p.on('pageerror', (e) => bad('errors', e.message)); p.on('console', (m) => { if (m.type() === 'error') bad('errors', m.text()); });
    p.on('request', (r) => { if (!r.url().startsWith('file:')) bad('requests', r.url()); }); return [c, p];
  };
  { // 1. the sums, for every case, range and project set
    const [c, p] = await open(1280, 900);
    for (const q of [...WEEKS.map((w) => 'week=' + w), ...PLANS.map((x) => 'week=mixed&plan=' + x)]) {
      await p.goto(url(q));
      for (const r of RANGES) for (const j of PRJ) {
        await p.evaluate((h) => { location.hash = h; }, '#report?' + r + j); await p.waitForTimeout(12);
        const x = await p.evaluate(SUMS); n.points += x.points; n.ledgers++; x.out.forEach((m) => bad('sums', q + ' ' + r + j + ': ' + m));
      }
    }
    await c.close();
  }
  for (const [w, h] of SIZES) {
    const [c, p] = await open(w, h);
    // 2. reading every step, both views, the switch between them and the bubble move nothing
    for (const hash of ['#report', '#report?range=30d', '#report/m/open']) for (const plan of ['batch', 'growing']) {
      await p.goto(url('week=mixed&plan=' + plan, hash)); await p.waitForTimeout(120);
      const chart = '[data-dev=plan] .dv-chart';
      await p.evaluate((s) => { const e = document.querySelector(s).getBoundingClientRect(); scrollTo(0, e.top + scrollY - innerHeight * 0.35); }, chart);
      const base = await p.evaluate(SNAP), g = await p.evaluate((s) => { const e = document.querySelector(s), r = e.getBoundingClientRect(); return { x: r.left, y: r.top + r.height * 0.45, g: e._geo }; }, chart);
      for (const view of ['both', 'open']) {
        for (let i = 0; i < g.g.n; i++) {
          const x = g.x + g.g.mL + (i + 0.5) * g.g.sw; if (w < 1100) await p.touchscreen.tap(x, g.y); else await p.mouse.move(x, g.y);
          n.taps++; if (!same(base, await p.evaluate(SNAP))) bad('moves', w + ' ' + hash + ' ' + plan + ' ' + view + ' step ' + i);
        }
        await p.locator('[data-bu=' + (view === 'both' ? 'open' : 'both') + ']').evaluate((e) => e.click()); await p.waitForTimeout(60);
        if (!same(base, await p.evaluate(SNAP))) bad('moves', w + ' ' + hash + ' ' + plan + ' switch from ' + view);
      }
      await p.locator('#pl-help').evaluate((e) => e.click()); if (!same(base, await p.evaluate(SNAP))) bad('moves', w + ' the bubble moves the page');
    }
    // 3. the chart keeps its place inside the card for every range, project and case
    const at = new Set();
    for (const plan of PLANS) { await p.goto(url('week=mixed&plan=' + plan)); for (const r of RANGES) for (const j of PRJ) {
      await p.evaluate((x) => { location.hash = x; }, '#report?' + r + j); await p.waitForTimeout(12);
      const d = await p.evaluate(() => { const k = document.querySelector('[data-dev=plan]'); return k ? Math.round(k.querySelector('.dv-chart').getBoundingClientRect().top - k.getBoundingClientRect().top) : null; });
      if (d != null) { if (at.size && !at.has(d)) bad('offset', w + ' ' + plan + ' ' + r + j + ': ' + d + ' instead of ' + [...at][0]); else at.add(d); n.offsets++; }
    } }
    await c.close();
    // 4. every state: no sideways scroll, targets, cut values, contrast
    for (const scheme of ['light', 'dark']) {
      const [c2, p2] = await open(w, h, scheme);
      for (const q of [...PLANS.map((x) => 'plan=' + x), 'plan=loading', 'plan=error', 'state=offline', 'state=behind', 'state=loading', 'state=error', 'state=empty', 'week=thin']) for (const hash of ['#report', '#report?bu=open&range=30d', '#report/m/open', '#report/m/merged', '#report/g/speed']) {
        await p2.goto(url(q, hash)); await p2.waitForTimeout(30); n.pages++;
        const x = await p2.evaluate(() => {
          const ctl = [...document.querySelectorAll('[data-dev=plan] button,[data-dev=plan] a,[data-dev=plan] summary')].filter((e) => e.getClientRects().length);
          return { side: document.documentElement.scrollWidth - innerWidth, t: ctl.length, small: innerWidth < 1100 ? ctl.filter((e) => e.getBoundingClientRect().height < 43.9).map((e) => e.textContent.slice(0, 30)) : [],
            cut: [...document.querySelectorAll('.pl-card .dv-read dd,.pl-card .dv-read dt')].filter((e) => !e.classList.contains('sr') && !/^e[12]$/.test(e.dataset.k || '') && e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent) };
        });
        n.targets += x.t; if (x.side > 0) bad('sideways', w + ' ' + q + hash); if (x.small.length) bad('targets', w + ' ' + q + hash + ' ' + x.small); if (x.cut.length) bad('cut', w + ' ' + q + hash + ' ' + x.cut);
        const k = await p2.evaluate(CONTRAST); n.texts += k.k; k.out.forEach((m) => bad('contrast', scheme + ' ' + w + ' ' + q + ' ' + m));
      }
      await c2.close();
    }
    // 5. keyboard: visible focus, the bubble, the reading line, the table
    const [c3, p3] = await open(w, h); await p3.goto(url('week=mixed')); await p3.waitForTimeout(100);
    await p3.locator('[data-dev=plan] a.dv-t').focus(); const seen = [];
    for (let i = 0; i < 6; i++) {
      const f = await p3.evaluate(() => { const e = document.activeElement, s = getComputedStyle(e); return { who: e.id || e.dataset.bu || e.className || e.tagName, out: s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 2 }; });
      seen.push(f.who); n.focus++; if (i && !f.out) bad('focus', w + ' no ring on ' + f.who); await p3.keyboard.press('Tab');
    }
    for (const want of ['pl-help', 'both', 'open', 'dv-chart']) if (!seen.includes(want)) bad('focus', w + ' not reached: ' + want + ' (' + seen + ')');
    await p3.locator('#pl-help').focus(); await p3.keyboard.press('Enter'); if (await p3.locator('#pl-bub').isHidden()) bad('focus', w + ' the bubble does not open');
    const bb = await p3.locator('#pl-bub').boundingBox(); if (bb && (bb.x < 0 || bb.x + bb.width > w)) bad('sideways', w + ' bubble');
    await p3.keyboard.press('Escape'); if (await p3.locator('#pl-bub').isVisible()) bad('focus', w + ' Escape does not close the bubble');
    await p3.locator('[data-dev=plan] .dv-chart').focus(); const read = () => p3.evaluate(() => [...document.querySelectorAll('#gb-dev .dv-read [data-k=when]')].map((e) => e.textContent));
    await p3.keyboard.press('Home'); const r0 = await read(); await p3.keyboard.press('ArrowRight'); const r1 = await read(); if (r0[0] === r1[0] || r1[0] !== r1[1]) bad('focus', w + ' arrow keys or the shared reading');
    await p3.locator('[data-dev=plan] summary').evaluate((e) => e.click()); await p3.waitForTimeout(50);
    const rows = await p3.evaluate(() => [...document.querySelectorAll('[data-dev=plan] tbody tr')].map((r) => [...r.children].map((x) => x.textContent))), v = (t) => +t.replace(/\D/g, '');
    if (rows.length !== 56 || rows.some((r) => v(r[4]) - v(r[5]) !== v(r[6]))) bad('sums', w + ' table');
    await c3.close();
    // 6. the folds: an accordion of 200 ms both ways, the used head stays, nothing is left behind; only a tap animates
    for (const reduce of [false, true]) {
      const c4 = await b.newContext({ viewport: { width: w, height: h }, hasTouch: w < 1100, reducedMotion: reduce ? 'reduce' : 'no-preference' }), p4 = await c4.newPage(); p4.on('pageerror', (e) => bad('errors', e.message));
      const folds = [['[data-dev=plan] .dv-tab', '[data-dev=plan] .dv-tab>summary', '#report'], ['.dv-ev', '.dv-ev>summary', '#report'], ['details.fold:not(.dv-tab)', 'details.fold:not(.dv-tab)>summary', '#report/m/open']]; if (w < 1100) folds.push(['#g-dev', '#g-dev .gh', '#report'], ['#g-speed', '#g-speed .gh', '#report']);
      for (const [box, head, hash] of folds) {
        await p4.goto('about:blank'); await p4.goto(url('week=mixed', hash)); await p4.waitForTimeout(80);
        if (await p4.evaluate(() => document.getAnimations().length)) bad('fold', w + ' the first drawing animates');
        for (const taps of [1, 1, 2]) { // open or close, back again, and turned round half way
          const r = await p4.evaluate(async ([box, head, taps]) => {
            const B = () => document.querySelector(box), H = () => document.querySelector(head), isOpen = () => (H().tagName === 'SUMMARY' ? (H().hasAttribute('aria-expanded') ? H().getAttribute('aria-expanded') === 'true' : B().open) : H().getAttribute('aria-expanded') === 'true');
            const frame = () => new Promise((f) => requestAnimationFrame(f)), was = isOpen(); scrollTo(0, H().getBoundingClientRect().top + scrollY - innerHeight * 0.35); await frame(); await frame();
            const h0 = B().getBoundingClientRect().height, top = H().getBoundingClientRect().top, hs = []; let off = 0, wrong = 0, side = 0; H().click(); if (H().tagName !== 'SUMMARY') await new Promise((f) => addEventListener('hashchange', f, { once: true }));
            const want = taps === 2 ? was : !was; let turned = taps === 1; const t0 = performance.now();
            for (;;) {
              await frame(); const running = document.getAnimations().some((a) => a.effect && a.effect.target && !a.effect.pseudoElement && a.playState === 'running'); if (turned && !running) break; if (performance.now() - t0 > 3000) { wrong++; break; }
              const x = B().getBoundingClientRect().height; hs.push(x); const end = scrollY + innerHeight >= document.documentElement.scrollHeight - 1; if (!end) off = Math.max(off, Math.abs(H().getBoundingClientRect().top - top)); side = Math.max(side, document.documentElement.scrollWidth - innerWidth);
              if (turned && isOpen() !== want) wrong++;
              if (!turned && performance.now() - t0 > 90) { H().click(); turned = true; if (H().tagName !== 'SUMMARY') await new Promise((f) => addEventListener('hashchange', f, { once: true })); }
            }
            await frame(); const h1 = B().getBoundingClientRect().height, lo = Math.min(h0, h1), hi = Math.max(h0, h1), mid = hs.filter((v) => v > lo + 1 && v < hi - 1).length, over = hs.some((v) => v > hi + 1 && taps === 1);
            return { h0, h1, mid, over, off, wrong, side, frames: hs.length, open: isOpen() === want, left: document.querySelectorAll('[inert]').length + [...document.querySelectorAll('.fw,details')].filter((e) => e.style.height || e.style.overflow).length + (B().querySelectorAll('[data-fw]').length > 1 ? 1 : 0) };
          }, [box, head, taps]);
          n.frames += r.frames; const at = w + (reduce ? ' reduced ' : ' ') + box + ' taps ' + taps + ': ' + JSON.stringify(r);
          if (!r.open || r.wrong || r.left || r.over || r.side > 0 || r.off > 1) bad('fold', at);
          if (taps === 1 && (reduce ? r.mid > 0 : r.mid < 3)) bad('fold', at); if (taps === 2 && Math.abs(r.h1 - r.h0) > 1) bad('fold', at);
        }
      }
      await c4.close();
    }
  }
  await b.close(); const k = Object.keys(fail);
  console.log((k.length ? 'FAIL ' : 'PASS ') + path.basename(FILE) + ': ' + JSON.stringify(n));
  for (const x of k) console.log(' ' + x + ': ' + fail[x].length + '\n   ' + [...new Set(fail[x])].slice(0, 8).join('\n   '));
  process.exit(k.length ? 1 : 0);
})().catch((e) => { console.log('CRASH', e.stack); process.exit(2); });
