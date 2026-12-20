'use strict';
// The reusable sideways-scroll check for a UI project's e2e suite (docs/dev/design-concept.md "The page never scrolls
// sideways"): at each of VIEWPORTS the page's scrollWidth fits its clientWidth and no element reaches past the viewport
// or scrolls sideways inside itself, unless it is allowlisted with a reason.
const assert = require('node:assert');

// ALLOW_ATTR marks an element designed to scroll sideways; its value is the reason, and the element and everything inside
// it are exempt.
const ALLOW_ATTR = 'data-hscroll';
const VIEWPORTS = [
  { width: 360, height: 800 },
  { width: 390, height: 844 },
  { width: 1194, height: 834 },
];
// TOLERANCE is the sub-pixel slack of a layout rounding.
const TOLERANCE = 1;
const MISSING_REASON = '(no reason given)';

// scan runs in the page and returns what overflows; allow is a list of {selector, reason}.
function scan({ attr, allow, tolerance, missing }) {
  const root = document.scrollingElement;
  const vw = root.clientWidth;
  const name = (n) => n.tagName.toLowerCase() + (n.id ? '#' + n.id : '') + [...n.classList].map((c) => '.' + c).join('');
  const listed = (n) => allow.find((a) => n.matches(a.selector));
  const exempt = (n) => {
    for (let a = n; a && a !== document.documentElement; a = a.parentElement) {
      if (a.hasAttribute(attr)) return { el: a, reason: a.getAttribute(attr).trim() || missing };
      const hit = listed(a);
      if (hit) return { el: a, reason: hit.reason };
    }
    return null;
  };
  const problems = [];
  if (root.scrollWidth > vw + tolerance) problems.push({ element: 'document', width: root.scrollWidth, why: `document scrollWidth ${root.scrollWidth} > clientWidth ${vw}` });
  const seen = new Set();
  for (const n of document.body.querySelectorAll('*')) {
    if (!n.getClientRects().length) continue;
    const ex = exempt(n);
    if (ex) {
      if (ex.reason === missing && !seen.has(ex.el)) { seen.add(ex.el); problems.push({ element: name(ex.el), width: ex.el.getBoundingClientRect().width, why: `${name(ex.el)} is allowlisted without a reason` }); }
      continue;
    }
    const r = n.getBoundingClientRect();
    const cs = getComputedStyle(n);
    if (['auto', 'scroll'].includes(cs.overflowX) && n.scrollWidth > n.clientWidth + tolerance) {
      problems.push({ element: name(n), width: n.scrollWidth, why: `${name(n)} scrolls sideways inside itself: scrollWidth ${n.scrollWidth} > clientWidth ${n.clientWidth}` });
    }
    if (cs.position !== 'fixed' && (r.right > vw + tolerance || r.left < -tolerance)) {
      // a box inside a clipping ancestor that fits the viewport is clipped, not overflowing
      let clipped = false;
      for (let a = n.parentElement; a && a !== document.body; a = a.parentElement) {
        if (getComputedStyle(a).overflowX !== 'visible') { const ar = a.getBoundingClientRect(); clipped = ar.right <= vw + tolerance && ar.left >= -tolerance; break; }
      }
      if (!clipped) problems.push({ element: name(n), width: r.width, why: `${name(n)} is ${Math.round(r.width)}px wide and spans ${Math.round(r.left)}..${Math.round(r.right)} of a ${vw}px viewport` });
    }
  }
  return problems;
}

// overflowOf returns the problems of the page as it stands; allow is a list of {selector, reason}.
async function overflowOf(page, allow = []) {
  for (const a of allow) assert.ok(a && a.selector && a.reason && a.reason.trim(), `overflow allowlist entry ${JSON.stringify(a)} needs a selector and a reason`);
  return page.evaluate(scan, { attr: ALLOW_ATTR, allow, tolerance: TOLERANCE, missing: MISSING_REASON });
}

// describe words the problems for a failure message: each names the element and its width.
const describe = (problems) => problems.map((p) => `${p.element} (${Math.round(p.width)}px): ${p.why}`).join('\n');

// assertNoSidewaysScroll fails with every overflowing element named; where names the route and viewport.
async function assertNoSidewaysScroll(page, where, allow = []) {
  const problems = await overflowOf(page, allow);
  assert.deepStrictEqual(problems, [], `${where}: the page scrolls sideways:\n${describe(problems)}`);
}

module.exports = { ALLOW_ATTR, VIEWPORTS, scan, overflowOf, describe, assertNoSidewaysScroll };
