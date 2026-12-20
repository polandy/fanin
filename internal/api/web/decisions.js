import { API, el, confirmed, needSignIn, post, render, snap, taskLink } from './app.js';
import { DECISION_DRAFT, drafts, setDraft } from './confirm.js';
import { unlockDialog } from './confirmcard.js';
import { timeEl } from './times.js';
import { refHref } from './forgelinks.js';
// Worker decisions are read-only (docs/dev/spec/ui.md "Worker decisions", SCENARIOS UI-R17, UI-R54..UI-R57): the log
// at #decisions, and the Decisions section of a task with the one thing the owner can do, overturn.

export const PAGE = 50;
const UNAUTHORIZED = 401;
const ARROW = '→ ';
const LOG_HASH = '#decisions';
const STATES = ['confirmed', 'pending', 'void', 'overturned'];
const FOLLOW_UP_ACK = 'overturned: follow-up task ';

// stateOf is the word and colour of a decision's state; a decision the review found missing from the spec says so first.
export function stateOf(d) {
  if (d.spec_missing && d.state === 'pending') {
    return { word: 'Not in the spec yet: the review blocks PR #' + d.pr + ' until it is', color: 'warn' };
  }
  switch (d.state) {
    case 'confirmed': return { word: d.resolved_by === 'owner' ? 'confirmed by you' : 'confirmed on merge', color: 'done' };
    case 'void': return { word: 'void · the task ended without a merge', color: 'queued' };
    case 'overturned': return { word: 'overturned · ' + (d.follow_up ? 'follow-up ' + d.follow_up : 'the worker was told'), color: 'paused' };
    default: return { word: 'goes in with ' + (d.pr ? 'PR #' + d.pr : 'its PR') + ' · confirmed when it merges', color: 'queued' };
  }
}

// stateMark is the state as a dot and a word, never colour alone.
export const stateMark = (d) => {
  const { word, color } = stateOf(d);
  return el('span', { class: 'dstate', style: '--sc:var(--' + (color === 'warn' ? 'warn' : 's-' + color) + ')' }, el('i', { 'aria-hidden': 'true' }), word);
};

const chosenOf = (d) => (d.options[d.chosen - 1] || { label: '?' }).label;
const colorOf = (project) => 'var(--pal-' + (((snap.project_info || []).find((p) => p.name === project) || {}).color || 'blue') + ')';
const marker = (project) => el('span', { class: 'dproj', style: '--pc:' + colorOf(project) }, project);

// ---- the log ----

let log = { focusMore: false, filters: { project: '', state: '', q: '' }, rows: [], total: 0, next: '', error: '', stale: false, loaded: false, busy: false, seq: 0 };
let logHash = '';

// decisionsLeave forgets the log once the owner leaves it, so the next visit reads a fresh first page.
export function decisionsLeave() { log = { ...log, loaded: false, rows: [], total: 0, next: '', error: '', stale: false }; logHash = ''; }

const queryOf = (f, before) => {
  const p = new URLSearchParams({ limit: String(PAGE) });
  for (const k of ['project', 'state', 'q']) if (f[k]) p.set(k, f[k]);
  if (before) p.set('before', before);
  return p.toString();
};

// logLoad reads a page; the newest read wins, a failed one keeps the rows it had and marks them stale.
async function logLoad(more) {
  const mine = ++log.seq;
  log.busy = true;
  const filters = { ...log.filters };
  let page = null;
  let error = '';
  try {
    const resp = await fetch(API + '/decisions?' + queryOf(filters, more ? log.next : ''));
    if (resp.status === UNAUTHORIZED) { await needSignIn(); return; }
    if (resp.ok) page = await resp.json(); else error = resp.status + ' ' + resp.statusText;
  } catch (e) { error = e.message; }
  if (mine !== log.seq) return;
  log.busy = false;
  log.loaded = true;
  if (page) {
    log.rows = more ? [...log.rows, ...page.decisions] : page.decisions;
    log.total = page.total;
    log.next = page.next_before || '';
    log.error = '';
    log.stale = false;
  } else {
    log.error = 'The decisions could not be read: ' + error;
    log.stale = log.rows.length > 0;
  }
  logPaint();
}

const filterText = (f) => [f.project && 'project ' + f.project, f.state && 'state ' + f.state, f.q && '"' + f.q + '"'].filter(Boolean).join(', ');

// group is a labelled row of aria-pressed buttons that wraps.
function group(label, name, values, current) {
  return el('div', { class: 'dgroup', role: 'group', 'aria-label': label }, el('span', { class: 'dgl' }, label),
    ['', ...values].map((v) => el('button', { type: 'button', class: 'dchip', 'aria-pressed': String(current === v), 'data-value': v,
      onclick: (ev) => {
        log.filters[name] = v;
        for (const b of ev.currentTarget.parentNode.querySelectorAll('.dchip')) b.setAttribute('aria-pressed', String(b === ev.currentTarget));
        logChanged();
      } }, v || 'All')));
}

function logChanged() {
  log.next = '';
  logPaint();
  logLoad(false);
}

function logRow(d) {
  return el('li', { class: 'drow', 'data-id': d.id },
    el('div', { class: 'dmeta' }, marker(d.project), taskLink(d.task_id), timeEl(d.decided_at)),
    el('p', { class: 'dq' }, d.question),
    el('p', { class: 'dchose' }, ARROW + chosenOf(d)),
    el('div', { class: 'drow-foot' }, stateMark(d),
      el('a', { class: 'button dopen', href: '#task/' + encodeURIComponent(d.task_id) + '?section=decisions', 'aria-label': 'Open ' + d.task_id }, 'Open')));
}

// logBody is the status line, the error, the rows and Show more of the page as it stands.
function logBody() {
  const f = log.filters;
  const out = [];
  if (log.error) {
    out.push(el('p', { class: 'qerr', role: 'alert' }, log.error + ' ', el('button', { type: 'button', class: 'dretry', onclick: () => logLoad(false) }, 'Retry')));
  }
  if (!log.loaded && !log.rows.length) {
    out.push(el('p', { class: 'muted' }, log.error ? '' : 'Loading the decisions…'));
    return out;
  }
  if (log.rows.length) {
    out.push(el('ul', { class: 'plain dlist' + (log.stale ? ' stale' : '') }, log.rows.map(logRow)));
    if (log.stale) out.push(el('p', { class: 'muted' }, 'These rows may be out of date.'));
  } else if (!log.error) {
    const any = filterText(f);
    out.push(any ? el('p', { class: 'muted' }, 'No decisions match ' + any + '. ', el('button', { type: 'button', class: 'dclear',
      onclick: () => { log.filters = { project: '', state: '', q: '' }; logChanged(); } }, 'Clear filters'))
      : el('p', { class: 'muted' }, 'No decisions yet. A worker records one when it decides a question itself.'));
  }
  if (log.next) out.push(el('button', { type: 'button', class: 'dmore', disabled: log.busy, onclick: () => { log.focusMore = true; logLoad(true); } }, 'Show more'));
  return out;
}

const statusText = () => (log.loaded || log.rows.length ? log.rows.length + ' of ' + log.total + ' decisions · newest first' : '');

function logPaint() {
  const status = document.getElementById('dlog-status');
  const body = document.getElementById('dlog-body');
  if (!status || !body) return;
  status.textContent = statusText();
  body.replaceChildren(...logBody());
  if (!log.focusMore) return;
  const rows = body.querySelectorAll('.drow .dopen');
  (body.querySelector('.dmore') || rows[rows.length - 1] || body).focus({ preventScroll: true });
  log.focusMore = false;
}

// hashFilters reads the project filter of #decisions?project=<name> once per visit.
function hashFilters() {
  if (logHash === location.hash) return;
  logHash = location.hash;
  const q = new URLSearchParams(location.hash.split('?')[1] || '');
  log.filters = { project: q.get('project') || '', state: '', q: '' };
  log.loaded = false;
}

// renderDecisions is the read-only Decisions log (UI-R17): filters, search, one row per decision, paged by 50.
export function renderDecisions() {
  hashFilters();
  if (!log.loaded && !log.busy) logLoad(false);
  const search = el('input', { type: 'search', id: 'dlog-search', name: 'q', class: 'dsearch', placeholder: 'Question, choice or task id', value: log.filters.q,
    oninput: (ev) => { log.filters.q = ev.target.value.trim(); logChanged(); } });
  const out = [el('h2', { class: 'now-h dtitle' }, 'Decisions log'),
    el('p', { class: 'muted' }, 'What workers decided, as written into the specs. Read-only: to overturn one, open its task.'),
    group('Project', 'project', snap.projects, log.filters.project), group('State', 'state', STATES, log.filters.state),
    el('label', { class: 'dsearch-l' }, el('span', { class: 'dgl' }, 'Search'), search),
    el('p', { id: 'dlog-status', class: 'muted', role: 'status' }, statusText()), el('div', { id: 'dlog-body' }, logBody())];
  return out;
}

// ---- the task's section ----

const ov = new Map();
const draftKey = (id) => DECISION_DRAFT + id;

// effectOf says what an overturn does to d: a merged decision queues a follow-up, a pending one reaches the worker.
const effectOf = (d) => (d.state === 'confirmed'
  ? 'Queues a follow-up task in ' + d.project + ' that changes this decision.'
  : 'Tells the worker to change it' + (d.pr ? ' on PR #' + d.pr : '') + ' before it merges.');

// specLink is "In spec: <path> · <section>" linked to the file, else "In spec · PR #n" linked to the PR's files.
function specLink(t, d) {
  if (d.spec_path) {
    const base = refHref(t.forge_links, 'branch', d.state === 'confirmed' ? 'HEAD' : (t.branch || 'HEAD'));
    const label = d.spec_path + (d.spec_anchor ? ' · ' + d.spec_anchor : '');
    return el('span', {}, 'In spec: ', base ? el('a', { href: base + '/' + d.spec_path + (d.spec_anchor ? '#' + d.spec_anchor : ''), target: '_blank', rel: 'noopener' }, label) : label);
  }
  const pr = d.pr || t.pr;
  if (!pr) return el('span', {}, 'In spec');
  const url = t.pr_url && pr === t.pr ? t.pr_url : refHref(t.forge_links, 'pr', pr);
  return el('span', {}, 'In spec · ', url ? el('a', { href: url + '/files', target: '_blank', rel: 'noopener' }, 'PR #' + pr) : 'PR #' + pr);
}

// overturnSend sends the correction; a 401 asks for the unlock once and sends again, a refusal stays in the card.
async function overturnSend(t, d, state, reload) {
  const text = (drafts.get(draftKey(d.id)) || '').trim();
  state.busy = true;
  state.error = '';
  render();
  let locked = false;
  const send = () => post('/decisions/' + encodeURIComponent(d.id) + '/overturn', { text }, null, { noSignIn: true,
    onFail: (f) => { if (f.status === UNAUTHORIZED) locked = true; else state.error = 'Not done: ' + f.msg; },
    onOk: (ack) => {
      const follow = ack && ack.detail && ack.detail.startsWith(FOLLOW_UP_ACK) ? ack.detail.slice(FOLLOW_UP_ACK.length) : '';
      confirmed(follow ? 'Overturned: follow-up ' + follow + ' queued in ' + d.project + '.' : 'Overturned: the correction went to the worker on PR #' + (d.pr || t.pr) + '.');
    } });
  let ok = await send();
  if (!ok && locked && await unlockDialog()) ok = await send();
  state.busy = false;
  if (ok) { ov.delete(d.id); setDraft(draftKey(d.id), ''); reload(); } else if (locked && !state.error) state.error = 'Not done: unlock approvals to send the correction.';
  render();
  focusOf(d.id, ok ? null : '.dov-go');
}

// focusOf gives focus to the Overturn button of d (or the control sel inside its card) after a repaint.
function focusOf(id, sel) {
  const art = document.querySelector('[data-decision="' + CSS.escape(id) + '"]');
  const n = art && (sel ? art.querySelector(sel) : art.querySelector('[data-overturn]'));
  if (n) n.focus({ preventScroll: true });
}

const step = (d, to, sel) => { if (to) ov.set(d.id, { ...(ov.get(d.id) || {}), step: to, error: '' }); else ov.delete(d.id); render(); focusOf(d.id, sel); };

// overturnForm is step 1: what should it be instead?
function overturnForm(d) {
  const text = drafts.get(draftKey(d.id)) || '';
  const need = el('p', { id: 'dov-need-' + d.id, class: 'muted dov-need', hidden: !!text.trim() }, 'Write the correction first.');
  const next = el('button', { type: 'button', class: 'dov-next', 'data-act': true, disabled: !text.trim(), 'aria-describedby': need.id,
    onclick: () => step(d, 'confirm', '.dov-go') }, 'Next: check the effect');
  return el('form', { class: 'dov', onsubmit: (ev) => ev.preventDefault() },
    el('label', { class: 'dov-l' }, 'What should it be instead?',
      el('textarea', { name: 'text', rows: '3', 'data-qid': draftKey(d.id), value: text, 'aria-describedby': 'dov-fx-' + d.id,
        oninput: (ev) => { setDraft(draftKey(d.id), ev.target.value); next.disabled = !ev.target.value.trim(); need.hidden = !!ev.target.value.trim(); } })),
    el('p', { id: 'dov-fx-' + d.id, class: 'muted' }, effectOf(d)), need,
    el('div', { class: 'acts dov-acts' }, el('button', { type: 'button', class: 'dov-cancel', onclick: () => step(d, null) }, 'Cancel'), next));
}

// overturnCard is step 2: the effect as a question, a preview of what is sent, Back and the send.
function overturnCard(t, d, state, reload) {
  const text = (drafts.get(draftKey(d.id)) || '').trim();
  const merged = d.state === 'confirmed';
  return el('section', { class: 'dov-card cf-card', 'aria-label': 'Confirm overturn' },
    el('h4', { class: 'eyebrow' }, 'Confirm'),
    el('p', {}, el('b', {}, merged ? 'Overturn this decision and queue a follow-up task in ' + d.project + '?' : 'Overturn this decision and tell the worker on PR #' + (d.pr || t.pr) + '?')),
    el('blockquote', { class: 'dov-preview' }, el('span', { class: 'muted' }, merged ? 'Follow-up task' : 'Message to the worker'),
      el('p', {}, 'The owner overturned the decision "' + d.question + '" (it took "' + chosenOf(d) + '"). Correction: ' + text)),
    state.error ? el('p', { class: 'qerr', role: 'alert' }, state.error) : null,
    el('div', { class: 'acts dov-acts' }, el('button', { type: 'button', class: 'dov-back', onclick: () => step(d, 'form', 'textarea') }, 'Back'),
      el('button', { type: 'button', class: 'dov-go', 'data-act': true, disabled: !!state.busy, onclick: () => overturnSend(t, d, state, reload) },
        merged ? 'Overturn and queue task' : 'Overturn and tell the worker')));
}

// decisionItem is one decision of a task: question, choice, why, the state, where it stands in the spec and Overturn.
function decisionItem(t, d, reload) {
  const state = ov.get(d.id);
  const can = d.state === 'confirmed' || d.state === 'pending' || d.state === 'open';
  return el('article', { class: 'dtask', 'data-decision': d.id },
    el('p', { class: 'dq' }, d.question),
    el('p', { class: 'dchose' }, 'Decided: ' + chosenOf(d)),
    el('p', { class: 'dwhy' }, 'Why: ' + d.why),
    d.text ? el('p', { class: 'dcorr' }, 'Your correction: ' + d.text) : null,
    el('p', { class: 'dmeta' }, stateMark(d), specLink(t, d), timeEl(d.decided_at)),
    d.follow_up ? el('p', { class: 'dmeta' }, 'Follow-up: ', taskLink(d.follow_up)) : null,
    can && !state ? el('button', { type: 'button', class: 'quiet', 'data-overturn': d.id, onclick: () => step(d, 'form', 'textarea') }, 'Overturn…') : null,
    state && state.step === 'form' ? overturnForm(d) : null,
    state && state.step === 'confirm' ? overturnCard(t, d, state, reload) : null);
}

// decisionsBody is the open Decisions section of task read d; reload reads the task again after an overturn.
export function decisionsBody(d, reload) {
  const t = d.task;
  return [...d.decisions.map((x) => decisionItem(t, x, reload)),
    el('a', { class: 'dall', href: LOG_HASH + '?project=' + encodeURIComponent(t.project) }, 'All decisions in ' + t.project + ' →')];
}

// decisionsPrune drops the overturn state of decisions a read no longer shows.
export function decisionsPrune(ids) { for (const id of [...ov.keys()]) if (!ids.has(id)) ov.delete(id); }
