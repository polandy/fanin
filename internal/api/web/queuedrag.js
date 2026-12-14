// Pointer drag in the Queue view (docs/dev/spec/ui.md "Drag and drop", SCENARIOS UI-R35): a ghost of the row follows
// the pointer with the effect pill, the rows open a gap where it would land, the pick numbers update live, the page
// scrolls near the edges, a refused target turns the ghost red and the row snaps back. Mouse drags from the grip or
// the row's plain parts; touch and pen only from the grip, so the rest of the row scrolls.
import { holdRender } from './app.js';
import { LANE_KEYS, REFUSE, pill } from './queueplan.js';

const THRESHOLD_PX = 4;
const EDGE_PX = 56;
const SCROLL_MAX_PX = 18;
const SNAP_MS = 200;
const PILL_ROOM_PX = 72;
const REDUCED_MOTION = '(prefers-reduced-motion: reduce)';
const MOUSE = 'mouse';
const INTERACTIVE = 'a, button, input, select, textarea, label, summary';

// drag is the one drag in progress, or null.
let drag = null;

// grabFrom starts watching a pointerdown on a row for a drag; opts: row, grip (the press was on the grip), kind
// ('ready' or 'waiting'), head (the chain of a waiting row), planAt({slot, before, after}: the gap among the shown rows), onDrop(plan, top), onRefuse(reason).
export function grabFrom(ev, opts) {
  if (drag || ev.button !== 0 || (!opts.grip && (ev.pointerType !== MOUSE || ev.target.closest(INTERACTIVE)))) return;
  ev.preventDefault();
  const d = { ...opts, id: ev.pointerId, x0: ev.clientX, y0: ev.clientY, x: ev.clientX, y: ev.clientY, live: false };
  drag = d;
  holdRender(true);
  const move = (e) => { if (e.pointerId === d.id) moved(d, e); };
  const up = (e) => { if (e.pointerId === d.id) dropped(d, false); };
  const cancel = (e) => { if (e.pointerId === d.id) dropped(d, true); };
  const key = (e) => { if (e.key === 'Escape' && d.live) { e.preventDefault(); e.stopPropagation(); dropped(d, true); } };
  window.addEventListener('pointermove', move);
  window.addEventListener('pointerup', up);
  window.addEventListener('pointercancel', cancel);
  window.addEventListener('keydown', key, true);
  d.off = () => {
    window.removeEventListener('pointermove', move);
    window.removeEventListener('pointerup', up);
    window.removeEventListener('pointercancel', cancel);
    window.removeEventListener('keydown', key, true);
  };
}

function moved(d, e) {
  d.x = e.clientX;
  d.y = e.clientY;
  if (!d.live) {
    if (Math.hypot(d.x - d.x0, d.y - d.y0) < THRESHOLD_PX) return;
    lift(d);
  }
  e.preventDefault();
  update(d);
}

// segments are the rows of a list with what belongs under each (action bar, effect line, open chain), in order.
function segments(list, state) {
  const out = [];
  for (const n of list.children) {
    if (n.classList.contains('qv-row')) out.push({ row: n, nodes: [n] });
    else if (out.length) out.at(-1).nodes.push(n);
  }
  return out.filter((s) => s.row.dataset.state === state).map((s) => {
    const shown = s.nodes.filter((n) => n.getClientRects().length);
    const r = s.row.getBoundingClientRect();
    return { ...s, id: s.row.dataset.id, top: shown[0].getBoundingClientRect().top + scrollY,
      bottom: shown.at(-1).getBoundingClientRect().bottom + scrollY, mid: r.top + r.height / 2 + scrollY };
  });
}

// lift turns the press into a drag: the row leaves its place, the ghost appears (the page holds its repaints from the press on).
function lift(d) {
  d.live = true;
  d.root = d.row.closest('#queue');
  d.section = d.row.closest('.qv-proj');
  d.list = d.kind === 'ready' ? d.section.querySelector('.qv-rows') : d.row.closest('.qv-kids');
  const segs = segments(d.list, d.kind);
  d.src = segs.find((s) => s.row === d.row);
  d.rest = segs.filter((s) => s !== d.src);
  d.h = d.src.bottom - d.src.top;
  d.reduced = window.matchMedia(REDUCED_MOTION).matches;
  for (const s of segs) {
    const p = s.row.querySelector('.qv-pos');
    if (p) p.dataset.was = p.textContent;
  }
  const r = d.row.getBoundingClientRect();
  d.dy = d.y0 - r.top;
  d.top0 = r.top + scrollY;
  const copy = d.row.cloneNode(true);
  copy.removeAttribute('data-id');
  copy.removeAttribute('aria-current');
  for (const n of copy.querySelectorAll('[id]')) n.removeAttribute('id');
  d.pill = Object.assign(document.createElement('span'), { className: 'qv-ghost-pill' });
  d.ghost = Object.assign(document.createElement('div'), { className: 'qv-ghost' });
  d.ghost.setAttribute('aria-hidden', 'true');
  d.ghost.style.left = r.left + 'px';
  d.ghost.style.width = r.width + 'px';
  d.ghost.append(copy, d.pill);
  document.body.append(d.ghost);
  d.root.classList.add('qv-dragging');
  d.list.classList.add('qv-drag-list');
  for (const n of d.src.nodes) n.classList.add('qv-lifted');
  d.scroll = requestAnimationFrame(() => edgeScroll(d));
}

// target is where the pointer points: a refusal reason, or the slot among the other rows (0 = before the first).
function target(d) {
  const py = d.y + scrollY;
  const list = d.root.querySelector('.qv-list').getBoundingClientRect();
  const hit = document.elementFromPoint(list.left + list.width / 2, d.y);
  const sec = hit && hit.closest('.qv-proj');
  if (sec && sec !== d.section) return { refused: REFUSE.project(sec.dataset.project) };
  if (d.kind === 'ready') {
    const run = hit && hit.closest('.qv-row[data-state="running"]');
    const first = d.rest.length ? Math.min(d.rest[0].top, d.src.top) : d.src.top;
    if ((run && sec === d.section) || (py < first && d.section.querySelector('.qv-row[data-state="running"]'))) return { refused: REFUSE.running };
  } else {
    const box = d.list.getBoundingClientRect();
    const slack = d.h / 2;
    if (d.y < box.top - slack || d.y > box.bottom + slack) return { refused: REFUSE.chain(d.head) };
  }
  const slot = d.rest.filter((s) => s.mid < py).length;
  return { slot, before: d.rest[slot] ? d.rest[slot].id : '', after: slot ? d.rest[slot - 1].id : '' };
}

// update moves the ghost and shows the plan: the gap, the live numbers and the pill, or the red ghost and its reason.
function update(d) {
  d.ghost.style.top = d.y - d.dy + 'px';
  d.pill.classList.toggle('below', d.y - d.dy < PILL_ROOM_PX);
  const t = target(d);
  d.plan = t.refused ? { refused: t.refused } : d.planAt(t);
  const ok = !d.plan.refused;
  d.ghost.classList.toggle('no', !ok);
  d.pill.textContent = pill(d.plan);
  d.list.dataset.dropBand = ok && d.plan.lane !== undefined ? LANE_KEYS[d.plan.lane] : '';
  const slot = ok ? t.slot : -1;
  const si = d.rest.filter((s) => s.top < d.src.top).length;
  d.rest.forEach((s, j) => {
    const shift = slot < 0 ? 0 : j >= si && j < slot ? -d.h : j < si && j >= slot ? d.h : 0;
    for (const n of s.nodes) n.style.transform = shift ? 'translateY(' + shift + 'px)' : '';
  });
  const pos = new Map((ok && d.plan.order ? d.plan.order : []).map((id, i) => [id, i + 1]));
  for (const s of d.rest) {
    const p = s.row.querySelector('.qv-pos');
    if (p && p.dataset.was !== undefined) p.textContent = pos.has(s.id) ? '#' + pos.get(s.id) : p.dataset.was;
  }
}

// edgeScroll scrolls the page while the pointer is near the top or the bottom (above the tab bar on a phone).
function edgeScroll(d) {
  if (drag !== d || !d.live) return;
  const tabs = document.getElementById('tabbar');
  const bottom = tabs && tabs.getClientRects().length ? tabs.getBoundingClientRect().top : innerHeight;
  const step = d.y < EDGE_PX ? -(EDGE_PX - d.y) : d.y > bottom - EDGE_PX ? d.y - (bottom - EDGE_PX) : 0;
  if (step) {
    const y = scrollY;
    window.scrollTo({ top: y + Math.sign(step) * Math.ceil(Math.min(EDGE_PX, Math.abs(step)) / EDGE_PX * SCROLL_MAX_PX), behavior: 'instant' });
    if (scrollY !== y) update(d);
  }
  d.scroll = requestAnimationFrame(() => edgeScroll(d));
}

// dropped ends the drag: a valid plan goes to onDrop, a refusal (or a cancel) slides the ghost back first.
function dropped(d, cancel) {
  d.off();
  drag = null;
  if (!d.live) { holdRender(false); return; }
  cancelAnimationFrame(d.scroll);
  const plan = cancel ? { refused: '' } : d.plan;
  if (!plan || plan.refused !== undefined || plan.noop) {
    snapBack(d, () => { clear(d); holdRender(false); if (plan && plan.refused) d.onRefuse(plan.refused); });
    return;
  }
  const top = d.ghost.getBoundingClientRect().top;
  d.ghost.remove();
  holdRender(false);
  d.onDrop(plan, top);
}

// snapBack slides the ghost to the row's place (none under reduced motion), then calls done.
function snapBack(d, done) {
  for (const s of d.rest) for (const n of s.nodes) n.style.transform = '';
  const dy = d.top0 - scrollY - d.ghost.getBoundingClientRect().top;
  if (d.reduced || !dy || !d.ghost.animate) { done(); return; }
  d.ghost.setAttribute('data-snap', '');
  const a = d.ghost.animate([{ transform: 'none' }, { transform: 'translateY(' + dy + 'px)' }], { duration: SNAP_MS, easing: 'ease-out', fill: 'forwards' });
  a.onfinish = a.oncancel = done;
}

// clear puts the list back as it was before the drag.
function clear(d) {
  d.ghost.remove();
  d.root.classList.remove('qv-dragging');
  d.list.classList.remove('qv-drag-list');
  d.list.dataset.dropBand = '';
  for (const n of d.src.nodes) n.classList.remove('qv-lifted');
  for (const s of d.rest) {
    for (const n of s.nodes) n.style.transform = '';
    const p = s.row.querySelector('.qv-pos');
    if (p && p.dataset.was !== undefined) p.textContent = p.dataset.was;
  }
}
