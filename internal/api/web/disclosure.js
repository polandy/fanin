import { el, render } from './app.js';
import { PHONE_MAX_W } from './pipeline.js';
// The anchored accordion (docs/dev/design-concept.md "Anchored accordion", "Context bar"): one open item per level of a
// scope, two levels at most, the saved scroll and focus given back on close, one history entry per level-1 open and
// the "changed since you looked" marker. The state lives here for the page session, so a live re-render keeps it.

const HISTORY_KEY = 'disc';
// TOP_SHARE is the part of the view a head may sit in after open without a scroll.
const TOP_SHARE = 0.4;
// CHIPS_MIN is the number of sections from which the context bar lists them as chips.
const CHIPS_MIN = 4;
const NARROW_QUERY = `(max-width: ${PHONE_MAX_W}px)`;
const CALM_QUERY = '(prefers-reduced-motion: reduce)';
const PANE = '.split-detail';
const MODAL = 'dialog[open], [aria-modal="true"]:not([hidden]), .live-view';

const scopes = new Map();
let ignorePops = 0;

const safe = (s) => String(s).replace(/[^A-Za-z0-9_-]/g, '_');
const calm = () => window.matchMedia(CALM_QUERY).matches;
const narrow = () => window.matchMedia(NARROW_QUERY).matches;
const hashBase = () => location.hash.split('?')[0];

function scopeOf(name) {
  let s = scopes.get(name);
  if (!s) {
    s = { name, open: null, sub: null, saved: 0, last: null, seen: new Map(), deep: null, base: '', first: () => null, pushed: false };
    scopes.set(name, s);
  }
  return s;
}

// discHeadId and discBodyId name a head and its body; sub names a level-2 item of the open key.
export const discHeadId = (name, key, sub) => 'dh-' + safe(name) + '-' + safe(key) + (sub ? '--' + safe(sub) : '');
export const discBodyId = (name, key, sub) => 'db-' + safe(name) + '-' + safe(key) + (sub ? '--' + safe(sub) : '');

// discOpen is the open level-1 key of a scope, discSub its open level-2 key; null when closed.
export const discOpen = (name) => scopeOf(name).open;
export const discSub = (name) => scopeOf(name).sub;

// deepOf reads a deep link from the hash query: key names the level-1 item, sub the level-2 one.
export function deepOf(keyParam, subParam) {
  const q = new URLSearchParams(location.hash.split('?')[1] || '');
  return { key: keyParam ? q.get(keyParam) : null, sub: subParam ? q.get(subParam) : null };
}

const ours = (s) => { const h = history.state && history.state[HISTORY_KEY]; return h && h.scope === s.name ? h : null; };

// mark records the open item in the history: a level-1 open pushes an entry unless one is there, which any other
// change replaces.
function mark(s, push) {
  const state = { ...(history.state || {}), [HISTORY_KEY]: { scope: s.name, key: s.open, sub: s.sub } };
  if (ours(s)) history.replaceState(state, '', location.href);
  else if (push) { history.pushState(state, '', location.href); s.pushed = true; }
}

// unmark takes the open item's history entry back, so the next back leaves the view.
function unmark(s) {
  s.pushed = false;
  if (!ours(s)) return;
  ignorePops++;
  history.back();
}

// discSync runs before a scope's heads are drawn: keys are its level-1 items now, subs(key) the level-2 keys of one,
// first(key) the level-2 item it opens on. An open item gone from keys closes, and focus goes to main. A deep link
// (deep.key, deep.sub) opens what it names once per hash; one that names an unknown item opens nothing.
export function discSync(name, { keys, subs = () => [], first = () => null, deep = { key: null, sub: null } }) {
  const s = scopeOf(name);
  s.base = hashBase();
  s.first = first;
  if (deep.key && s.deep !== location.hash) {
    s.deep = location.hash;
    const known = keys.includes(deep.key) && (!deep.sub || subs(deep.key).includes(deep.sub));
    if (known) {
      s.open = deep.key;
      s.sub = deep.sub || first(deep.key);
      requestAnimationFrame(() => anchor(document.getElementById(discHeadId(name, s.open))));
    }
  }
  if (s.open !== null && !keys.includes(s.open)) {
    const a = document.activeElement;
    const main = document.getElementById('main');
    s.open = null;
    s.sub = null;
    unmark(s);
    if (!a || a === document.body || main.contains(a)) main.focus({ preventScroll: true });
  }
  if (s.open !== null && s.sub !== null && !subs(s.open).includes(s.sub)) s.sub = null;
}

// scroller is the box that scrolls the head: the task column beside the list, else the window.
const scroller = (n) => (n && n.closest(PANE)) || null;
const scrollTopOf = (pane) => (pane ? pane.scrollTop : window.scrollY);

function scrollToY(pane, top) {
  const opts = { top: Math.max(0, top), behavior: calm() ? 'auto' : 'smooth' };
  if (pane) pane.scrollTo(opts); else window.scrollTo(opts);
}

// anchor scrolls an opened head to the top under the context bar when it lies outside the top 40 % of the view.
function anchor(head) {
  if (!head) return;
  const pane = scroller(head);
  const bar = (pane || document).querySelector('.disc-bar');
  const header = document.querySelector('body > header');
  const top = (pane ? pane.getBoundingClientRect().top : header ? header.getBoundingClientRect().bottom : 0) + (bar ? bar.offsetHeight : 0);
  const bottom = pane ? pane.getBoundingClientRect().bottom : window.innerHeight;
  const at = head.getBoundingClientRect().top;
  if (at >= top - 1 && at <= top + TOP_SHARE * (bottom - top)) return;
  scrollToY(pane, scrollTopOf(pane) + at - top);
}

function focusHead(id) {
  const h = document.getElementById(id);
  if (h) h.focus({ preventScroll: true });
  return h;
}

// openItem opens key at level 1 (sub at level 2 inside it) and anchors the head that was tapped.
function openItem(s, key, sub, headId) {
  if (s.open === null) s.saved = scrollTopOf(scroller(document.getElementById(headId)));
  s.open = key;
  s.sub = sub;
  s.last = null;
  mark(s, true);
  render();
  anchor(focusHead(headId));
}

// closeItem closes the open level-1 item. back gives the saved scroll back and rings the head; in place does not.
function closeItem(s, back, fromHistory = false) {
  const key = s.open;
  if (key === null) return;
  const pane = scroller(document.getElementById(discHeadId(s.name, key)));
  s.open = null;
  s.sub = null;
  s.last = back ? key : null;
  if (fromHistory) s.pushed = false; else unmark(s);
  render();
  if (back) scrollToY(scroller(document.getElementById(discHeadId(s.name, key))) || pane, s.saved);
  focusHead(discHeadId(s.name, key));
}

function closeSub(s) {
  const sub = s.sub;
  s.sub = null;
  mark(s, false);
  render();
  focusHead(discHeadId(s.name, s.open, sub));
}

// discToggle is what a tap on a head does: open it, or close it in place when it is open.
export function discToggle(name, key, sub = null) {
  const s = scopeOf(name);
  if (sub === null) {
    if (s.open === key) closeItem(s, false);
    else openItem(s, key, s.first(key), discHeadId(name, key));
    return;
  }
  if (s.open !== key) return;
  if (s.sub === sub) closeSub(s);
  else openItem(s, key, sub, discHeadId(name, key, sub));
}

// discClose closes the open item of a scope the way Back, Collapse and Esc do.
export const discClose = (name) => closeItem(scopeOf(name), true);

// discHead is the head button of an item: level 1 when sub is null, else level 2 inside the open key.
export function discHead(name, key, sub, cls, ...children) {
  const s = scopeOf(name);
  const open = sub === null ? s.open === key : s.open === key && s.sub === sub;
  const here = sub === null && s.last === key;
  return el('button', { type: 'button', id: discHeadId(name, key, sub), class: 'disc-h ' + cls + (here ? ' disc-here' : ''),
    'aria-expanded': String(open), 'aria-controls': discBodyId(name, key, sub), onclick: () => discToggle(name, key, sub) }, ...children);
}

// discBody holds an item's content; a closed item keeps an empty, hidden body, so aria-controls always resolves.
export function discBody(name, key, sub, cls, open, kids) {
  return el('div', { id: discBodyId(name, key, sub), class: cls, hidden: !open }, ...(open ? kids() : []));
}

// discCollapse is the labelled button at the end of an open item.
export const discCollapse = (name, label) => el('button', { type: 'button', class: 'disc-collapse', onclick: () => discClose(name) }, 'Collapse ' + label);

// discMark is the "changed since you looked" marker of a closed item whose sig differs from the one last seen open;
// the first look and an open item record sig and show none.
export function discMark(name, key, sig, words) {
  const s = scopeOf(name);
  if (s.open === key || !s.seen.has(key)) { s.seen.set(key, sig); return null; }
  if (s.seen.get(key) === sig) return null;
  return el('span', { class: 'disc-mark' }, el('i', { 'aria-hidden': 'true' }), words);
}

// discBar is the context bar of the open item on phone and tablet: back, the name in its colour, the position line
// (a polite live region) and, from four sections, the section chips. level says whether the chips pick level-1 items
// (task page) or the level-2 items of the open one (Projects). Nothing from 1100 px or while nothing is open.
export function discBar(name, { back, title, color, sections, level }) {
  const s = scopeOf(name);
  if (s.open === null || !narrow()) return null;
  const current = level === 1 ? s.open : s.sub;
  const cur = sections.find((x) => x.key === current);
  const pick = (key) => () => {
    if (level === 1) { if (key !== s.open) openItem(s, key, s.first(key), discHeadId(name, key)); }
    else if (key !== s.sub) openItem(s, s.open, key, discHeadId(name, s.open, key));
  };
  return el('nav', { class: 'disc-bar', 'aria-label': 'Where you are' },
    el('div', { class: 'disc-top' },
      el('button', { type: 'button', class: 'disc-back', onclick: () => discClose(name) }, '‹ ' + back),
      el('div', { class: 'disc-where' },
        el('span', { class: 'disc-name', style: color ? '--pc:' + color : '' }, title),
        el('span', { class: 'disc-pos', 'aria-live': 'polite' }, title + ' · ' + (cur ? cur.label : 'Summary')))),
    sections.length >= CHIPS_MIN ? el('div', { class: 'disc-chips' }, sections.map((x) => el('button', { type: 'button', class: 'disc-chip',
      'aria-current': String(x.key === current), onclick: pick(x.key) }, x.chip || x.label))) : null);
}

// activeScope is the scope drawn on screen with an open item.
const activeScope = () => [...scopes.values()].find((s) => s.open !== null && s.base === hashBase());

document.addEventListener('keydown', (ev) => {
  if (ev.key !== 'Escape' || ev.defaultPrevented || document.querySelector(MODAL)) return;
  const s = activeScope();
  if (!s) return;
  ev.preventDefault();
  if (s.sub !== null) closeSub(s);
  else closeItem(s, true);
});

// The next tap after a close takes the "you were here" ring away.
document.addEventListener('pointerdown', () => {
  for (const s of scopes.values()) s.last = null;
  for (const n of document.querySelectorAll('.disc-here')) n.classList.remove('disc-here');
}, true);

// Back closes the open item of the view on screen first, when its open pushed an entry; an entry of this module for
// the open item keeps it. An item a deep link opened has no entry, so back leaves the view.
window.addEventListener('popstate', (ev) => {
  if (ignorePops > 0) { ignorePops--; return; }
  const h = ev.state && ev.state[HISTORY_KEY];
  for (const s of scopes.values()) {
    if (s.open === null || !s.pushed || s.base !== hashBase()) continue;
    if (h && h.scope === s.name && h.key === s.open) continue;
    closeItem(s, true, true);
  }
});
