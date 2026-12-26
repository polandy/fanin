import { Pipeline } from './pipeline.js';
import { ageText, plural } from './confirm.js';
import { actionDo } from './actions.js';
import { API, el, notice, post, snap, snapIndex } from './app.js';
// Pending go and cancel confirmations (docs/dev/spec/ui.md "Pending confirmations", SCENARIOS UI-R42, UI-T1): one card
// with what will happen, Approve and Deny. The page holds no token: approvals use the confirm cookie fanind sets after the
// owner typed the confirm token once into the unlock dialog (ADR-0024).

const SESSION_PATH = '/confirmations/session';
const UNAUTHORIZED = 401;
const TICK_MS = 1000;
const URGENT_S = 120;
const DEPENDENTS_SHOWN = 5;
const ASKERS = { web: 'you, in the web UI', cli: 'you, on the command line', mcp: 'an assistant (owner MCP)', api: 'the API' };

// pendingConfirmations are the snapshot's confirmations that have not expired, newest first.
export function pendingConfirmations(s = snap) {
  return ((s && s.confirmations) || []).filter((c) => c.status !== 'expired' && Date.parse(c.expires_at) > Date.now())
    .sort((a, b) => Date.parse(b.expires_at) - Date.parse(a.expires_at));
}

// confirmationOf is the pending confirmation of task id, if any.
export const confirmationOf = (id) => pendingConfirmations().find((c) => c.task === id);

// effectOf says what an approval does: the first sentence, what follows it, the tasks it names and a closing line.
function effectOf(c) {
  const byId = snapIndex().taskById;
  const t = byId.get(c.task);
  if (c.action === 'go') return { first: t && t.pr ? 'Pull request ' + t.project + ' #' + t.pr + ' merges' : 'It merges', meta: 'No task is cancelled or replaced' };
  const behind = t ? Pipeline.openDownstream(c.task, byId) : [];
  const n = behind.length;
  const waiters = 'the ' + plural(n, 'task that waits', 'tasks that wait') + ' for it';
  if (c.cascade && n) return { first: 'Cancelled together with ' + waiters, tasks: behind, meta: 'Replaced by: no task' };
  if (c.replacement) {
    const meta = n ? plural(n, 'task waits', 'tasks wait') + ' for ' + c.replacement + ' instead' : 'Nothing waits for it, so no other task is cancelled';
    return { first: 'Cancelled and replaced', tasks: [c.replacement], meta };
  }
  if (n) return { first: 'Cancelled alone', rest: '. The ' + plural(n, 'task that waits for it stays', 'tasks that wait for it stay') + ' in the queue.' };
  return { first: 'Cancelled', rest: '. Nothing waits for it.' };
}

// confirmSentence is the one-line form: "t1 · Its title · cancelled alone"; a task not in the snapshot has no title.
export function confirmSentence(c) {
  const t = snapIndex().taskById.get(c.task);
  const { first } = effectOf(c);
  return [c.task, t && t.title, first[0].toLowerCase() + first.slice(1)].filter(Boolean).join(' · ');
}

// confirmTitle is the question the card asks.
function confirmTitle(c) {
  const byId = snapIndex().taskById;
  const t = byId.get(c.task);
  if (c.action === 'go') return 'Merge ' + (t && t.pr ? t.project + ' #' + t.pr : c.task) + '?';
  const n = t && c.cascade ? Pipeline.openDownstream(c.task, byId).length : 0;
  if (n) return 'Cancel ' + c.task + ' and the ' + plural(n, 'task that waits', 'tasks that wait') + ' for it?';
  return 'Cancel ' + c.task + (c.replacement ? ' and replace it with ' + c.replacement : '') + '?';
}

const secondsLeft = (until) => Math.max(0, Math.ceil((until - Date.now()) / 1000));

function paintCountdown(pill) {
  const s = secondsLeft(Number(pill.dataset.exp));
  pill.textContent = s ? 'expires in ' + Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0') : 'expired';
  pill.classList.toggle('cf-urgent', s < URGENT_S);
}

let ticker = null;

// tick repaints every countdown and turns off the buttons of an expired one; it stops once no countdown is left.
function tick() {
  const pills = document.querySelectorAll('[data-exp]');
  if (!pills.length) { clearInterval(ticker); ticker = null; return; }
  pills.forEach(paintCountdown);
  for (const b of document.querySelectorAll('button[data-cf-until]')) {
    if (secondsLeft(Number(b.dataset.cfUntil))) continue;
    b.disabled = true;
    b.removeAttribute('title');
    delete b.dataset.frozen; // the stale-view thaw (app.js) must not enable it again
  }
}

// unlockDialog asks for the confirm token once and trades it for the confirm cookie; it resolves true when unlocked.
// The token lives only in the input until the one request and is never stored.
export function unlockDialog() {
  return new Promise((resolve) => {
    const input = el('input', { type: 'password', name: 'confirm-token', autocomplete: 'off', class: 'unlock-token', 'aria-describedby': 'unlock-note' });
    const msg = el('p', { class: 'unlock-err qerr', role: 'alert', hidden: true });
    const dlg = el('dialog', { class: 'unlock', 'aria-labelledby': 'unlock-title' });
    let done = false;
    const finish = (ok) => { if (!done) { done = true; resolve(ok); } dlg.close(); };
    const go = el('button', { type: 'submit', class: 'unlock-go', 'data-act': true }, 'Unlock');
    const form = el('form', { method: 'dialog', onsubmit: async (ev) => {
      ev.preventDefault();
      const body = JSON.stringify({ token: input.value });
      input.value = '';
      go.disabled = true;
      let resp = null;
      try { resp = await fetch(API + SESSION_PATH, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body }); } catch (e) { /* shown below */ }
      go.disabled = false;
      if (resp && resp.ok) { finish(true); return; }
      let text = resp ? resp.status + ' ' + resp.statusText : 'The daemon is unreachable.';
      try { const e = (await resp.json()).error; if (e && e.message) text = e.message; } catch (e) { /* keep the status line */ }
      msg.textContent = text;
      msg.hidden = false;
      input.focus();
    } },
    el('h2', { id: 'unlock-title' }, 'Unlock approvals'),
    el('p', { id: 'unlock-note', class: 'muted' }, 'Approve and Deny need the confirm token (the variable owner_confirm_token_env names). fanind keeps an approval cookie in this browser for 8 hours; the page does not store the token.'),
    el('label', {}, 'Confirm token', input), msg,
    el('div', { class: 'sheet-acts' }, el('button', { type: 'button', class: 'unlock-cancel', onclick: () => finish(false) }, 'Cancel'), go));
  dlg.append(form);
  dlg.addEventListener('close', () => { finish(false); dlg.remove(); });
  document.body.append(dlg);
  dlg.showModal();
  input.focus();
  });
}

// decide sends approve or deny; a 401 asks for the token once and sends again, any other refusal is the notice.
async function decide(c, verb) {
  const path = '/confirmations/' + encodeURIComponent(c.id) + '/' + verb;
  const send = (onFail) => post(path, {}, null, { noSignIn: true, onFail });
  return actionDo(verb === 'approve' ? 'approved' : 'denied', async () => {
    let locked = false;
    const refused = (f) => { if (f.status === UNAUTHORIZED) locked = true; else notice('Not done: ' + f.msg); };
    if (await send(refused)) return true;
    if (!locked || !(await unlockDialog())) return false;
    return send((f) => notice('Not done: ' + f.msg));
  });
}

// confirmCard is the card of a pending confirmation; cls is "now why" in the review (its acts move to the footer) and
// "cf-card" on the task page and in the drawer.
export function confirmCard(c, cls = 'cf-card') {
  const byId = snapIndex().taskById;
  const t = byId.get(c.task);
  const until = Date.parse(c.expires_at);
  const named = (id, ...idNode) => [...idNode, byId.get(id) ? ' ' + (byId.get(id).title || '') : ''];
  const mono = (id) => el('span', { class: 'cf-id' }, id);
  const effect = effectOf(c);
  const tasks = effect.tasks || [];
  const more = tasks.length - DEPENDENTS_SHOWN;
  const row = (label, ...value) => [el('dt', {}, label), el('dd', {}, ...value)];
  const pill = el('span', { class: 'pill cf-exp', 'data-exp': String(until) });
  paintCountdown(pill);
  if (!ticker) ticker = setInterval(tick, TICK_MS);
  const act = (verb, label) => el('button', { type: 'button', class: 'cf-' + verb, 'data-act': true, 'data-cf-until': String(until),
    disabled: !secondsLeft(until), onclick: () => (secondsLeft(until) ? decide(c, verb) : tick()) }, label);
  return el('section', { class: cls + ' cf', 'data-confirmation': c.id },
    el('div', { class: 'cf-k' }, el('h3', {}, 'Approval'), pill),
    el('p', { class: 'cf-title' }, el('b', {}, confirmTitle(c))),
    el('dl', { class: 'cf-kv' },
      ...row('Action', el('b', {}, c.action === 'go' ? 'Merge' : 'Cancel')),
      ...row('Task', ...named(c.task, el('a', { class: 'cf-id', href: '#task/' + encodeURIComponent(c.task) }, c.task))),
      ...row('Effect', effect.first + (effect.rest || ''),
        tasks.length ? el('ul', {}, tasks.slice(0, DEPENDENTS_SHOWN).map((id) => el('li', {}, ...named(id, mono(id))))) : null,
        more > 0 ? el('div', {}, 'and ' + more + ' more') : null,
        effect.meta ? el('div', { class: 'cf-meta' }, effect.meta) : null,
        c.reason ? el('div', { class: 'cf-meta' }, c.reason) : null),
      ...(c.requested_by ? row('Asked by', 'Asked ' + ageText(c.requested_at) + ' ago by ' + (ASKERS[c.requested_by] || c.requested_by) + '.') : [])),
    el('div', { class: cls === 'cf-card' ? 'cf-acts' : 'acts' }, act('approve', 'Approve'), act('deny', 'Deny')));
}
