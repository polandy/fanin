import { Pipeline } from './pipeline.js';
import { plural } from './confirm.js';
import { actionDo } from './actions.js';
import { API, el, notice, post, snap, snapIndex } from './app.js';
// Pending go and cancel confirmations (docs/dev/spec/ui.md "Pending confirmations", SCENARIOS UI-R42): one card with
// what will happen, Approve and Deny. The page holds no token: approvals use the confirm cookie fanind sets after the
// owner typed the confirm token once into the unlock dialog (ADR-0024).

const SESSION_PATH = '/confirmations/session';
const UNAUTHORIZED = 401;

// pendingConfirmations are the snapshot's confirmations that have not expired, newest first.
export function pendingConfirmations(s = snap) {
  return ((s && s.confirmations) || []).filter((c) => c.status !== 'expired' && Date.parse(c.expires_at) > Date.now())
    .sort((a, b) => Date.parse(b.expires_at) - Date.parse(a.expires_at));
}

// confirmationOf is the pending confirmation of task id, if any.
export const confirmationOf = (id) => pendingConfirmations().find((c) => c.task === id);

// confirmSentence says what an approval does: "Cancel task t1: 4 open tasks wait on it".
export function confirmSentence(c) {
  const byId = snapIndex().taskById;
  const t = byId.get(c.task);
  if (c.action === 'go') return 'Go for task ' + c.task + (t && t.pr ? ': PR #' + t.pr + ' merges' : ': it merges');
  const behind = t ? Pipeline.openDownstream(c.task, byId).length : 0;
  const parts = ['Cancel task ' + c.task];
  if (c.cascade && behind) parts.push(': it and the ' + plural(behind, 'open task', 'open tasks') + ' that wait on it end');
  else if (c.replacement) parts.push(': ' + (behind ? plural(behind, 'open task waits', 'open tasks wait') + ' on ' + c.replacement + ' instead' : 'its waits move to ' + c.replacement));
  else parts.push(': ' + (behind ? plural(behind, 'open task waits', 'open tasks wait') + ' on it' : 'nothing waits on it'));
  return parts.join('') + (c.reason ? ' (' + c.reason + ')' : '');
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
  const left = Math.max(0, Math.round((Date.parse(c.expires_at) - Date.now()) / 60000));
  return el('section', { class: cls + ' cf', 'data-confirmation': c.id }, el('h3', {}, 'Confirm'),
    el('p', {}, el('b', {}, confirmSentence(c))),
    el('p', { class: 'muted' }, 'Waits for your approval; ' + (left ? 'expires in ' + left + ' min' : 'expires now') + '.'),
    el('div', { class: cls === 'cf-card' ? 'cf-acts' : 'acts' },
      el('button', { type: 'button', class: 'cf-approve', 'data-act': true, onclick: () => decide(c, 'approve') }, 'Approve'),
      el('button', { type: 'button', class: 'cf-deny', 'data-act': true, onclick: () => decide(c, 'deny') }, 'Deny')));
}
