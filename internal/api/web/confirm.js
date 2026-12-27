import { el } from './app.js';
import { linkButtons } from './links.js';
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

// DECISION_DRAFT is the key prefix of an overturn correction; it lives until it is sent or cancelled, not with a question.
export const DECISION_DRAFT = 'decision-';

// openTexts holds the keys (<question id>:<n>) of option text fields the owner opened, so a repaint keeps them open.
const openTexts = new Set();

// draftQuestion is the question a draft key belongs to: an option text's key is <question id>:<n>.
const draftQuestion = (key) => key.split(':')[0];

// pruneDrafts drops the drafts and open option fields of questions that are no longer open.
export function pruneDrafts(open) {
  let dropped = false;
  for (const id of drafts.keys()) {
    if (!open.has(draftQuestion(id)) && !id.startsWith(DECISION_DRAFT)) { drafts.delete(id); dropped = true; }
  }
  for (const key of openTexts) if (!open.has(draftQuestion(key))) openTexts.delete(key);
  if (dropped) saveDrafts();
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

// answerUI builds the options of a question. send(answer, text) answers and resolves true on success; text goes with an
// option that takes text (free_text), such as a gated question's "Send it back", which never sends without it.
// Mouse: an option sends at once; a digit in review only marks it (class picked). Touch: the options are radios with the
// recommended one preselected, and the returned send button sends the choice. nodes go in the body, send (touch only) in the footer.
export function answerUI(q, send) {
  const coarse = touchInput();
  const group = 'a-' + q.id + '-' + (++answerSeq);
  // An option whose text survived a reload stays picked, so its note never goes out as another option.
  const drafted = q.options.findIndex((o, i) => o.free_text && drafts.get(q.id + ':' + (i + 1))) + 1;
  const chosen = () => answerPicks.get(q.id) || drafted || (coarse ? q.recommended : 0) || 0;
  const controls = [];
  const lock = async (answer, text) => {
    controls.forEach((c) => { c.disabled = true; });
    const ok = await send(answer, text);
    if (!ok) controls.forEach((c) => { c.disabled = false; });
    return ok;
  };
  const note = (o) => (o.description ? el('small', {}, o.description) : null);
  const caption = (o, i) => (i + 1) + ') ' + o.label + (i + 1 === q.recommended ? ' (recommended)' : '');
  const texts = q.options.map((o, i) => (o.free_text ? optionText(q, o, i, lock, controls) : null));
  const typed = (n) => (texts[n - 1] ? texts[n - 1].value() : '');
  let sendBtn = null;
  let opts;
  if (coarse) {
    sendBtn = el('button', { type: 'button', class: 'send', 'data-act': true, disabled: !chosen(), onclick: () => lock(String(chosen()), typed(chosen())) });
    const paint = () => {
      const n = chosen();
      sendBtn.textContent = n ? 'Send: ' + q.options[n - 1].label : 'Send';
      sendBtn.disabled = !n || (texts[n - 1] && !typed(n));
      texts.forEach((f, i) => { if (f) f.show(n === i + 1); });
    };
    texts.forEach((f) => { if (f) f.onInput(paint); });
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
      const b = el('button', { type: 'button', 'data-act': true, 'data-qid': q.id, 'aria-expanded': texts[i] ? String(texts[i].shown()) : null,
        class: 'opt' + (i + 1 === q.recommended ? ' recommended' : '') + (chosen() === i + 1 ? ' picked' : ''),
        onclick: () => { if (texts[i]) { texts[i].show(true); b.setAttribute('aria-expanded', 'true'); } else lock(String(i + 1)); } }, caption(o, i), note(o));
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
  const links = linkButtons(q.links, { primaryMockup: q.kind === 'mockup' ? q.id : '' });
  return { nodes: [links, el('div', { class: 'options' }, opts), ...texts.filter(Boolean).map((f) => f.node), free], send: sendBtn };
}

// optionText is the text field of option o (number i+1) that takes text: hidden until the option is picked, it sends
// the option with the trimmed text and never an empty one; its draft and its open state survive a repaint.
function optionText(q, o, i, lock, controls) {
  const key = q.id + ':' + (i + 1);
  const coarse = touchInput();
  let listener = () => {};
  const area = el('textarea', { name: 'opt-text', rows: '2', required: true, 'data-qid': q.id, 'data-opt': String(i + 1),
    placeholder: o.label + ': what must change', 'aria-label': o.label + ': what must change', value: drafts.get(key) || '',
    oninput: (ev) => { setDraft(key, ev.target.value); button.disabled = !ev.target.value.trim(); listener(); } });
  const button = el('button', { type: 'submit', 'data-act': true, disabled: !area.value.trim() }, o.label);
  controls.push(area, button);
  const node = el('form', { class: 'free opt-text', 'data-opt': String(i + 1), hidden: !drafts.get(key) && !openTexts.has(key), onsubmit: async (ev) => {
    ev.preventDefault();
    const text = area.value.trim();
    if (!text) { area.focus(); return; }
    if (await lock(String(i + 1), text)) { setDraft(key, ''); openTexts.delete(key); }
  } }, area, coarse ? null : button);
  return {
    node,
    value: () => area.value.trim(),
    shown: () => !node.hidden,
    show: (on) => {
      if (on) openTexts.add(key); else openTexts.delete(key);
      const was = node.hidden;
      node.hidden = !on && !area.value.trim();
      if (on && was && !coarse) area.focus();
    },
    onInput: (f) => { listener = f; },
  };
}
