import { el } from './app.js';
// One confirmation and one answer pattern for every view (docs/dev/spec/ui.md "Confirmation and answers").

const CONFIRM_MS = 4000;
const CONFIRM_TICK_MS = 1000;
export const MS_PER_SECOND = 1000;
const AGE_UNITS = [['d', 86400], ['h', 3600], ['m', 60], ['s', 1]];

let confirmKey = '';
let confirmUntil = 0;
let confirmTimer = 0;
let answerSeq = 0;
// answerPicks holds the option number chosen by key or radio, by question id.
export const answerPicks = new Map();

// DRAFT_KEY holds the half-typed free-text answers by question id, so a reload keeps them.
const DRAFT_KEY = 'fanin-drafts';
export const drafts = loadDrafts();

function loadDrafts() {
  try { return new Map(Object.entries(JSON.parse(localStorage.getItem(DRAFT_KEY) || '{}'))); } catch (e) { return new Map(); }
}

function saveDrafts() {
  try { localStorage.setItem(DRAFT_KEY, JSON.stringify(Object.fromEntries(drafts))); } catch (e) { /* the draft stays in memory */ }
}

// setDraft keeps value as the draft of question id; an empty value drops it.
export function setDraft(id, value) {
  if (value) drafts.set(id, value); else drafts.delete(id);
  saveDrafts();
}

// pruneDrafts drops the drafts of questions that are no longer open.
export function pruneDrafts(open) {
  let dropped = false;
  for (const id of drafts.keys()) if (!open.has(id)) { drafts.delete(id); dropped = true; }
  if (dropped) saveDrafts();
}

// focusedField is the free-text field that has focus, with its caret, so a repaint can give it back.
export function focusedField() {
  const f = document.activeElement;
  if (!f || !f.matches || !f.matches('textarea[name=text][data-qid]')) return null;
  return { qid: f.dataset.qid, start: f.selectionStart, end: f.selectionEnd };
}

export function restoreFocus(saved) {
  if (!saved) return;
  const f = [...document.querySelectorAll('textarea[name=text][data-qid]')].find((n) => n.dataset.qid === saved.qid);
  if (!f) return;
  f.focus();
  f.setSelectionRange(saved.start, saved.end);
}

const touchInput = () => window.matchMedia('(pointer: coarse)').matches;

// confirmShow sets one button to its armed or idle look; the countdown rounds up so the first paint says 4s.
function confirmShow(b) {
  const left = Math.max(1, Math.ceil((confirmUntil - Date.now()) / MS_PER_SECOND));
  const armed = b.dataset.confirm === confirmKey;
  b.classList.toggle('armed', armed);
  b.querySelector('.cl').textContent = armed ? b.dataset.armed + ' · ' + left + 's' : b.dataset.label;
}

// confirmPaint shows the armed state and the countdown on every confirm button.
function confirmPaint() {
  for (const b of document.querySelectorAll('button[data-confirm]')) confirmShow(b);
}

export function confirmDisarm() {
  clearInterval(confirmTimer);
  confirmTimer = 0;
  confirmKey = '';
  confirmPaint();
}

function confirmArm(key) {
  clearInterval(confirmTimer);
  confirmKey = key;
  confirmUntil = Date.now() + CONFIRM_MS;
  confirmTimer = setInterval(() => { if (Date.now() >= confirmUntil) confirmDisarm(); else confirmPaint(); }, CONFIRM_TICK_MS);
  confirmPaint();
}

// confirmButton is an action that sends only on a second click within CONFIRM_MS; the label counts down meanwhile.
export function confirmButton(key, label, armedLabel, send, cls) {
  const b = el('button', { type: 'button', class: cls, 'data-act': true, 'data-confirm': key, 'data-label': label, 'data-armed': armedLabel,
    onclick: () => { if (confirmKey === key) { confirmDisarm(); send(); } else confirmArm(key); } }, el('span', { class: 'cl' }, label));
  if (confirmKey === key) confirmShow(b);
  return b;
}

export const plural = (n, one, many) => n + ' ' + (n === 1 ? one : many);

// ageText is the time since iso as one unit, e.g. "5d".
export function ageText(iso) {
  const secs = Math.max(0, Math.floor((Date.now() - Date.parse(iso)) / MS_PER_SECOND));
  if (!Number.isFinite(secs)) return '?';
  const [unit, size] = AGE_UNITS.find(([, s]) => secs >= s) || AGE_UNITS[AGE_UNITS.length - 1];
  return Math.floor(secs / size) + unit;
}

// answerUI builds the options of a question. send(text) answers and resolves true on success.
// Mouse: an option sends at once; a digit in review only marks it (class picked). Touch: the options are radios with the
// recommended one preselected, and the returned send button sends the choice. nodes go in the body, send (touch only) in the footer.
export function answerUI(q, send) {
  const coarse = touchInput();
  const group = 'a-' + q.id + '-' + (++answerSeq);
  const chosen = () => answerPicks.get(q.id) || (coarse ? q.recommended : 0) || 0;
  const controls = [];
  const lock = async (text) => {
    controls.forEach((c) => { c.disabled = true; });
    if (!(await send(text))) controls.forEach((c) => { c.disabled = false; });
  };
  const note = (o) => (o.description ? el('small', {}, o.description) : null);
  const caption = (o, i) => (i + 1) + ') ' + o.label + (i + 1 === q.recommended ? ' (recommended)' : '');
  let sendBtn = null;
  let opts;
  if (coarse) {
    sendBtn = el('button', { type: 'button', class: 'send', 'data-act': true, disabled: !chosen(), onclick: () => lock(String(chosen())) });
    const paint = () => { sendBtn.textContent = chosen() ? 'Send: ' + q.options[chosen() - 1].label : 'Send'; sendBtn.disabled = !chosen(); };
    opts = q.options.map((o, i) => {
      const radio = el('input', { type: 'radio', 'data-act': true, name: group, value: String(i + 1), checked: chosen() === i + 1,
        onchange: () => { answerPicks.set(q.id, i + 1); paint(); } });
      controls.push(radio);
      return el('label', { class: 'opt radio' + (i + 1 === q.recommended ? ' recommended' : ''), 'data-qid': q.id }, radio, el('span', {}, caption(o, i), note(o)));
    });
    paint();
    controls.push(sendBtn);
  } else {
    opts = q.options.map((o, i) => {
      const b = el('button', { type: 'button', 'data-act': true, 'data-qid': q.id,
        class: 'opt' + (i + 1 === q.recommended ? ' recommended' : '') + (chosen() === i + 1 ? ' picked' : ''),
        onclick: () => lock(String(i + 1)) }, caption(o, i), note(o));
      controls.push(b);
      return b;
    });
  }
  const free = q.allow_text ? el('form', { class: 'free', onsubmit: async (ev) => {
    ev.preventDefault();
    const text = ev.target.elements.text.value.trim();
    if (text && await send(text)) setDraft(q.id, '');
  } }, el('textarea', { name: 'text', rows: '2', 'data-qid': q.id, placeholder: 'Free-text answer', 'aria-label': 'Free-text answer',
    value: drafts.get(q.id) || '', oninput: (ev) => setDraft(q.id, ev.target.value) }), el('button', { type: 'submit', 'data-act': true }, 'Send')) : null;
  return { nodes: [el('div', { class: 'options' }, opts), free], send: sendBtn };
}
