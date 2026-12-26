import { Pipeline } from './pipeline.js';
import { pipePhone } from './pipeline-phone.js';
import { pipeNow, pipeQuestion, pipeReduceMotion, pipeSelect, pipeTasks, setPipeTasks } from './pipeline-drawer.js';
import { ageText, answerPicks, confirmDisarm } from './confirm.js';
import { pauseText } from './times.js';
import { captureState, restoreState } from './shell.js';
import { actionLabel, actionLift, actionRelease, actionResumeProject } from './actions.js';
import { confirmCard, confirmSentence, pendingConfirmations } from './confirmcard.js';
import { defaultView, el, focusBack, focusKey, pageTitle, render, route, snap, snapIndex } from './app.js';
// The "Needs you" page (#needs, docs/dev/mockups/pipeline/concept.md "Review mode"): a routed view that walks every item
// waiting for the owner, one at a time, under the shared header.

const REVIEW_ADVANCE_MS = 500;
const REVIEW_SWIPE_PX = 60;
const REVIEW_SWIPE_RATIO = 1.5;
export const REVIEW_KIND_LABEL = { question: 'Question', go: 'Ready for go', confirm: 'Approval', failed: 'Failed run', undriven: 'Nothing drives this', dead: 'Dead wait', hold: 'Hold', paused: 'Paused project' };
const REVIEW_EDGE_PX = 30;
const REVIEW_BLOCKS_SHOWN = 3;
const REVIEW_HINT = '1-9 answer, J/K next/previous';

export let review = null;
// reviewOpener finds the control that opened the walk again (focusKey); closing the walk focuses it.
let reviewOpener = null;
let reviewClicked = null;

// stateOf is the state of a task in the snapshot; one that left it reads as gone.
const stateOf = (id) => (snapIndex().taskById.get(id) || { state: 'gone' }).state;

const reviewByTime = (a, b) => Date.parse(a) - Date.parse(b);

// pausedNeedsOwner: a pause the owner set on purpose waits for nothing; an automatic one or a passed resume_at does.
function pausedNeedsOwner(p) {
  if (!p.paused) return false;
  if (p.pause_source !== 'owner') return true;
  return Boolean(p.resume_at) && Date.parse(p.resume_at) <= Date.now();
}

// needsItems is what needs the owner, the one source of the counter, the Now card order and the review pass. Its order
// is fixed: questions, go, failed, undriven, dead waits, holds, paused projects. The daemon decides which tasks need the owner
// (task.attention.owner); this only orders and groups them.
export function needsItems(s) {
  const byId = snapIndex().taskById;
  const tasks = [...s.tasks].sort((a, b) => reviewByTime(a.created_at, b.created_at) || (a.id < b.id ? -1 : 1));
  const asking = (kind) => tasks.filter((t) => t.attention && t.attention.owner && t.attention.kind === kind);
  const out = [];
  for (const q of [...s.questions].sort((a, b) => reviewByTime(a.asked_at, b.asked_at))) {
    out.push({ key: 'q:' + q.id, kind: 'question', task: byId.get(q.task_id), question: q, project: q.project, reason: q.question });
  }
  for (const t of asking('go')) out.push({ key: 'go:' + t.id, kind: 'go', task: t, project: t.project, reason: t.attention.reason });
  for (const c of [...pendingConfirmations(s)].reverse()) {
    const t = byId.get(c.task);
    out.push({ key: 'cf:' + c.id, kind: 'confirm', task: t, confirmation: c, project: t ? t.project : '', reason: confirmSentence(c) });
  }
  for (const t of asking('failed')) out.push({ key: 'failed:' + t.id, kind: 'failed', task: t, project: t.project, reason: t.attention.reason });
  for (const t of asking('undriven')) out.push({ key: 'undriven:' + t.id, kind: 'undriven', task: t, project: t.project, reason: t.attention.reason });
  for (const t of asking('dead_wait')) {
    out.push({ key: 'dead:' + t.id, kind: 'dead', task: t, dead: t.attention.dead, project: t.project, reason: t.attention.reason });
  }
  for (const h of s.holds) out.push({ key: 'hold:' + h.id, kind: 'hold', hold: h, task: byId.get(h.fix_task), project: h.project, reason: h.reason });
  for (const p of s.project_info || []) {
    if (pausedNeedsOwner(p)) out.push({ key: 'paused:' + p.name, kind: 'paused', project: p.name, reason: 'the project is paused', pause: pauseText(p), resumeAt: p.resume_at });
  }
  return out;
}

// reviewSync folds a fresh queue into the walk: new items append, vanished ones become resolved, none is dropped. It
// reports whether the current item's task left the snapshot, which is done, so the walk goes on to the next item.
function reviewSync() {
  const live = new Map(needsItems(snap).map((i) => [i.key, i]));
  const cur = review.items[review.idx];
  let vanished = false;
  for (const it of review.items) {
    const l = live.get(it.key);
    if (l) {
      Object.assign(it, l);
      if (it.gone) { it.gone = false; it.status = 'pending'; it.label = ''; }
      live.delete(it.key);
    } else if (!it.gone) {
      it.gone = true;
      it.status = 'done';
      it.byMe = !!actionLabel && it === cur;
      it.label = it.byMe ? 'Resolved: ' + actionLabel : 'Resolved elsewhere';
      if (it === cur && it.task && !snapIndex().taskById.has(it.task.id)) vanished = true;
    }
  }
  for (const l of live.values()) review.items.push({ ...l, status: 'pending', gone: false, label: '' });
  return vanished;
}

// reviewOpen starts the walk, at the item with key when given, else at the first pending one.
export function reviewOpen(key) {
  reviewNoteOpener();
  review = { items: [], idx: 0, timer: 0, fresh: true };
  reviewSync();
  const at = key ? review.items.findIndex((i) => i.key === key) : -1;
  review.idx = at >= 0 ? at : Math.max(0, review.items.findIndex((i) => i.status === 'pending'));
  if (!review.items.length) review.idx = 0;
  if (route().view === 'needs') renderReview(); else location.hash = '#needs';
}

export function reviewOpenAt(key) {
  if (snap) reviewOpen(key);
}

// reviewDispose drops the walk without leaving the page.
export function reviewDispose() {
  if (!review) return;
  clearTimeout(review.timer);
  review = null;
  confirmDisarm();
}

// reviewClose ends the walk and goes to hash, the start page by default; focus goes back to the opener once it is drawn.
function reviewClose(hash) {
  reviewDispose();
  const opener = reviewOpener;
  reviewOpener = null;
  // Added after app.js's render listener, so it runs once the view is drawn.
  window.addEventListener('hashchange', () => focusBack(opener), { once: true });
  location.hash = '#' + (hash || defaultView());
}

// reviewNoteOpener remembers what opened the walk: the focused control, else the one clicked last.
function reviewNoteOpener() {
  if (review) return;
  reviewOpener = focusKey(document.activeElement) || reviewClicked;
  reviewClicked = null;
}

// reviewView is the routed page: the walk starts with it, and a repaint keeps it.
export function reviewView() {
  if (!review) { review = { items: [], idx: 0, timer: 0, fresh: true }; reviewSync(); review.idx = Math.max(0, review.items.findIndex((i) => i.status === 'pending')); }
  return [el('section', { id: 'review', class: 'review', 'aria-label': 'Needs you', tabindex: '-1' })];
}

function reviewGo(idx) {
  clearTimeout(review.timer);
  confirmDisarm();
  review.idx = Math.max(0, Math.min(review.items.length, idx));
  renderReview();
}

// reviewAdvance moves to the next pending item after from, wrapping once; none left is the end state.
function reviewAdvance(from) {
  const n = review.items.length;
  for (let k = 1; k <= n; k++) {
    const j = (from + k) % n;
    if (review.items[j].status === 'pending') { reviewGo(j); return; }
  }
  reviewGo(n);
}

// reviewActed advances after an owner action resolved the current item; a refusal leaves the card as it is.
export function reviewActed() {
  const at = review.idx;
  const it = review.items[at];
  if (!it || !it.byMe) return;
  it.byMe = false;
  if (pipeReduceMotion()) { reviewAdvance(at); return; }
  clearTimeout(review.timer);
  review.timer = setTimeout(() => { if (review && review.idx === at) reviewAdvance(at); }, REVIEW_ADVANCE_MS);
}

function reviewLater() {
  const it = review.items[review.idx];
  if (!it) return;
  if (it.status === 'pending') it.status = 'later';
  reviewAdvance(review.idx);
}

function reviewShow() {
  const it = review.items[review.idx];
  if (!it) return;
  const id = it.task ? it.task.id : '';
  reviewDispose();
  location.hash = '#pipeline';
  render();
  if (id) requestAnimationFrame(() => { if (pipeTasks.has(id)) pipeSelect(id); });
}

function reviewKbd(label, key) {
  if (label.dataset.confirm) { label.title = 'Shortcut: ' + key; return; }
  const b = el('kbd', {}, key);
  b.setAttribute('aria-hidden', 'true');
  label.append(b);
}

// reviewNow is the Now box for an item: the drawer's box for a task, one of its own for dead waits, holds and pauses.
function reviewNow(it) {
  const t = it.task;
  if (it.kind === 'confirm') return confirmCard(it.confirmation, 'now why');
  if (it.kind === 'dead') {
    const acts = it.dead.map((a) => actionRelease(t, a));
    return el('section', { class: 'now why' }, el('h3', {}, 'Now'),
      el('p', {}, el('b', {}, 'Waits for a task that will not finish.'), ' ' + it.dead.map((a) => a + ' (' + stateOf(a) + ')').join(', ') + '.'),
      el('div', { class: 'acts' }, acts));
  }
  if (it.kind === 'hold') {
    const h = it.hold;
    const held = snap.tasks.filter((x) => x.project === h.project && h.kind === 'merge' && x.state === 'post_merge');
    return el('section', { class: 'now why' }, el('h3', {}, 'Now'),
      el('p', { class: 'warn-text' }, el('b', {}, h.kind + ' hold: '), h.reason),
      h.fix_task ? el('p', {}, 'Fix task: ', el('a', { href: '#task/' + encodeURIComponent(h.fix_task) }, h.fix_task),
        t ? ' · ' + t.state + ' · ' + ageText(t.created_at) + ' old' : ' · not in the snapshot', '.') : null,
      h.pr ? el('p', {}, 'Waits for release PR #' + h.pr + ' to merge or close.') : null,
      held.length ? el('p', {}, 'Held: ' + held.map((x) => (x.pr ? 'PR #' + x.pr : x.id)).join(', ') + '.') : null,
      el('div', { class: 'acts' }, actionLift(h)));
  }
  if (it.kind === 'paused') {
    return el('section', { class: 'now why' }, el('h3', {}, 'Now'),
      el('p', {}, el('b', {}, 'Project ' + it.project + ' is paused.'), ' No new worker starts there until you resume it' + (it.resumeAt ? ' or it resumes by itself.' : '.')),
      it.pause ? el('p', {}, it.pause) : null,
      el('div', { class: 'acts' }, actionResumeProject(it.project)));
  }
  if (!t) {
    const ui = pipeQuestion(it.question);
    return el('section', { class: 'now why' }, el('h3', {}, 'Now'), ...ui.parts, ui.acts.length ? el('div', { class: 'acts' }, ui.acts) : null);
  }
  return pipeNow(t, Pipeline.pillState(t, pipeTasks), { review: true });
}

function reviewCard(it) {
  const t = it.task;
  const asks = it.kind === 'question';
  const title = asks ? it.question.question : t ? (t.title || t.id) : it.kind === 'confirm' ? it.reason : (it.kind === 'paused' ? it.project : it.hold.reason);
  const tid = t ? el('a', { class: 'tid', href: '#task/' + encodeURIComponent(t.id) }, t.id + (t.revision ? ' · rev ' + t.revision : '')) : null;
  const head = el('header', { class: 'rh' },
    el('div', { class: 'rmeta' },
      el('span', { class: 'pill', style: '--sc:var(--s-owner);--sb:var(--s-owner-bg)' }, REVIEW_KIND_LABEL[it.kind]),
      el('span', { class: 'rproj' }, it.project), tid,
      ...[t && t.pr ? 'PR #' + t.pr : '', t && t.model].filter(Boolean).map((c) => el('span', { class: 'chip' }, c))),
    el('h2', {}, title));
  if (it.gone) {
    return el('article', { class: 'rcard card resolved', 'data-key': it.key }, head,
      el('section', { class: 'now' }, el('p', { class: 'ok' }, el('b', {}, it.label))));
  }
  const down = t ? Pipeline.openDownstream(t.id, pipeTasks) : [];
  const now = reviewNow(it);
  if (asks) now.querySelector('.qtext')?.remove();
  const picks = [...now.querySelectorAll('.opt, .acts button:not(.go):not(.danger):not(.send)')];
  picks.forEach((b, i) => { b.dataset.n = String(i + 1); reviewKbd(b, String(i + 1)); });
  const go = now.querySelector('.acts .go');
  if (go) reviewKbd(go, 'g');
  const blocks = down.length ? el('p', { class: 'blocks' }, 'Blocks: ',
    ...down.slice(0, REVIEW_BLOCKS_SHOWN).flatMap((id, i) => [i ? ', ' : '', el('a', { href: '#task/' + encodeURIComponent(id) }, id)]),
    down.length > REVIEW_BLOCKS_SHOWN ? ' +' + (down.length - REVIEW_BLOCKS_SHOWN) + ' more' : '') : null;
  return el('article', { class: 'rcard card', 'data-key': it.key }, head, blocks, now);
}

function reviewEnd() {
  const items = review.items;
  const handled = items.filter((i) => i.status === 'done').length;
  const left = items.filter((i) => i.status !== 'done').length;
  let body;
  if (!items.length) body = [el('p', { class: 'muted' }, 'Nothing needs you')];
  else if (!left) body = [el('h2', {}, 'All done · ' + handled + ' handled')];
  else {
    body = [el('h2', {}, 'Done for now · ' + handled + ' handled · ' + left + ' left for later'),
      el('button', { class: 'reopen', onclick: () => {
        items.forEach((i) => { if (i.status === 'later') i.status = 'pending'; });
        reviewAdvance(items.length - 1);
      } }, 'Review the ' + left + ' left for later')];
  }
  return el('section', { class: 'rend' }, ...body);
}

// renderReview paints the page from the walk; a half-typed free-text answer lives in the draft store.
function renderReview() {
  const box = document.getElementById('review');
  if (!box) return;
  const saved = captureState();
  const had = box.contains(document.activeElement) && document.activeElement !== box;
  const { items, idx } = review;
  const end = idx >= items.length;
  const bar = el('div', { class: 'bar', 'aria-hidden': 'true' }, items.map((it, i) => el('i', {
    class: 'seg' + (i === idx && it.status === 'pending' ? '' : ' ' + it.status) + (i === idx ? ' cur' : ''), 'data-key': it.key })));
  const card = end ? reviewEnd() : reviewCard(items[idx]);
  const cur = end ? null : items[idx];
  const acts = card.querySelector && card.querySelector('.now .acts');
  const rmain = el('div', { class: 'rmain' });
  if (acts) rmain.append(...acts.children);
  if (acts) acts.remove();
  const step = (cls, label, key, fn, disabled, aria) => el('button', { class: cls, type: 'button', disabled, 'aria-label': aria, onclick: fn }, label, el('kbd', { 'aria-hidden': 'true' }, key));
  const showLink = cur && cur.task ? el('a', { class: 'rshow', href: '#pipeline', title: 'Shortcut: o', onclick: (ev) => { ev.preventDefault(); reviewShow(); } }, 'Show in the pipeline') : null;
  const foot = el('footer', { class: 'rfoot' }, rmain, step('rlater', 'Later', 'l', reviewLater, cur && cur.status === 'done'), showLink);
  if (!end) card.append(foot, el('p', { class: 'rhint' }, REVIEW_HINT));
  const nav = el('div', { class: 'rnav' },
    step('rprev', '‹', 'k', () => reviewGo(idx - 1), idx === 0, 'Previous'),
    el('span', { class: 'pos', 'aria-live': 'polite' }, end ? 'Done' : (idx + 1) + ' of ' + items.length),
    step('rnext', '›', 'j', () => reviewGo(idx + 1), end, 'Next'),
    pipePhone() ? el('button', { class: 'rclose', type: 'button', 'aria-label': 'Back to Now', onclick: () => reviewClose() }, '×') : null);
  box.replaceChildren(nav, bar, el('div', { class: 'rbody' }, card));
  restoreState(saved, false);
  // On open, and when a repaint took the focused control away, focus moves to the item's heading.
  if (review.fresh || (had && !box.contains(document.activeElement))) {
    review.fresh = false;
    const h = box.querySelector('h2') || box;
    h.tabIndex = -1;
    h.focus({ preventScroll: true });
  }
}

// renderNeeds keeps the header count live and repaints an open review from the new snapshot.
export function renderNeeds() {
  if (!['pipeline', 'projects'].includes(route().view)) setPipeTasks(new Map(snap.tasks.map((t) => [t.id, t])));
  const n = needsItems(snap).length;
  for (const btn of document.querySelectorAll('#needs-btn, #needs-tab')) {
    btn.querySelector('.count').textContent = String(n);
    btn.classList.toggle('quiet', n === 0);
  }
  document.querySelector('#needs-tab .count-sr').textContent = n === 1 ? ' needs you' : ' need you';
  document.title = pageTitle(n);
  if (!review || !document.getElementById('review')) return;
  const vanished = reviewSync();
  if (review.idx > review.items.length) review.idx = review.items.length;
  if (vanished) reviewAdvance(review.idx); else renderReview();
}

document.addEventListener('keydown', (ev) => {
  if (!review || ev.ctrlKey || ev.metaKey || ev.altKey) return;
  const typing = ev.target.closest && ev.target.closest('input, textarea');
  if (ev.key === 'Escape') { ev.preventDefault(); reviewClose(); return; }
  if (typing) return;
  const end = review.idx >= review.items.length;
  const act = {
    j: 1, n: 1, ArrowRight: 1, ArrowDown: 1, k: -1, p: -1, ArrowLeft: -1, ArrowUp: -1,
  }[ev.key];
  if (act) { ev.preventDefault(); reviewGo(review.idx + act); return; }
  const onButton = ev.target.closest && ev.target.closest('button');
  if (ev.key === 'Enter' && end && !onButton) { ev.preventDefault(); reviewClose(); return; }
  if (end) return;
  if (ev.key === 'Enter' && !onButton) {
    const picked = document.querySelector('#review .rcard button.opt.picked');
    if (picked) { ev.preventDefault(); picked.click(); }
  } else if (ev.key === 'l') reviewLater();
  else if (ev.key === 'o') reviewShow();
  else if (ev.key === 'g') {
    const go = document.querySelector('#review .rmain .go');
    if (go) go.click();
  } else if (/^[1-9]$/.test(ev.key)) {
    const b = document.querySelector('#review [data-n="' + ev.key + '"]');
    if (!b || b.disabled) return;
    // A digit on an answer only marks it; Enter sends. Other picks act at once.
    if (b.matches('button.opt')) { answerPicks.set(b.dataset.qid, Number(ev.key)); renderReview(); } else b.click();
  }
});

document.addEventListener('click', (ev) => { reviewClicked = focusKey(ev.target.closest && ev.target.closest('a, button')); }, true);
// Runs before app.js's render listener, while the control that left the page still has focus.
window.addEventListener('hashchange', () => { if (route().view === 'needs') reviewNoteOpener(); });

let reviewTouch = null;
document.addEventListener('touchstart', (ev) => {
  if (!ev.target.closest || !ev.target.closest('#review')) { reviewTouch = null; return; }
  const t = ev.changedTouches[0];
  const edge = t.clientX < REVIEW_EDGE_PX || t.clientX > window.innerWidth - REVIEW_EDGE_PX;
  reviewTouch = ev.touches.length === 1 && !edge ? { x: t.clientX, y: t.clientY } : null;
}, { passive: true });
document.addEventListener('touchend', (ev) => {
  const start = reviewTouch;
  reviewTouch = null;
  if (!start || !review) return;
  const t = ev.changedTouches[0];
  const dx = t.clientX - start.x;
  const dy = t.clientY - start.y;
  if (Math.abs(dx) >= REVIEW_SWIPE_PX && Math.abs(dx) > Math.abs(dy) * REVIEW_SWIPE_RATIO) reviewGo(review.idx + (dx < 0 ? 1 : -1));
}, { passive: true });
