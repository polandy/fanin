// The one "Fix lane…" action of every view (docs/dev/spec/ui.md "Fix lane", SCENARIOS UI-R34, UI-R44): a button and the
// inline confirm under it that sends POST /tasks/{id}/expedite with the reason and, by default, start now.
import { el, post, render } from './app.js';

// FIX_LANE_STATES are the task states the action is offered for; blocked and parked tasks are queued ones.
export const FIX_LANE_STATES = ['queued', 'paused'];
// MODE_LANE takes a task into the fix lane; MODE_NOW starts a task that already waits in the lane.
export const MODE_LANE = 'lane';
export const MODE_NOW = 'now';
// REASON_ID is the reason field of the open confirm; only one confirm is open at a time.
export const REASON_ID = 'qv-exp-reason';
// DUPLICATE_PREFIX starts the Ack detail of an expedite that matched an open fix lane task (docs/dev/spec/api.md).
export const DUPLICATE_PREFIX = 'duplicate of fix task';

// open is the open confirm: task, mode, the reason typed so far, start now, busy, the refusal and a duplicate answer.
let open = null;
// done is the outcome line of the last expedite sent from a view without its own effect line.
let done = null;

// fixLaneMode is what the action does for task t: MODE_LANE, MODE_NOW or '' (no action: running, finished, or a
// lane task that already starts now).
export function fixLaneMode(t) {
  if (!t || !FIX_LANE_STATES.includes(t.state)) return '';
  if (!t.fix_lane) return MODE_LANE;
  return t.start_now ? '' : MODE_NOW;
}

// fixLaneIsOpen is true while the confirm of task id is open.
export const fixLaneIsOpen = (id) => !!open && open.id === id;

// fixLaneClose shuts the confirm and drops the outcome line without sending anything.
export function fixLaneClose() {
  open = null;
  done = null;
}

// fixLaneOpen opens the confirm of task t and focuses its reason field.
export function fixLaneOpen(t) {
  open = { id: t.id, mode: fixLaneMode(t), reason: '', now: true, busy: false, error: '', dup: '' };
  done = null;
  render();
  document.getElementById(REASON_ID)?.focus();
}

// fixLaneButton is the action button of task t, or null when the action does not apply; before runs ahead of opening.
export function fixLaneButton(t, cls = '', before = null) {
  const mode = fixLaneMode(t);
  if (!mode) return null;
  return el('button', { class: ('qa-expedite ' + cls).trim(), type: 'button', 'aria-expanded': String(fixLaneIsOpen(t.id)),
    'aria-label': (mode === MODE_NOW ? 'Start ' + t.id + ' now' : 'Take ' + t.id + ' into the fix lane') + '…',
    onclick: () => { if (before) before(); if (fixLaneIsOpen(t.id)) { fixLaneClose(); render(); } else fixLaneOpen(t); } }, mode === MODE_NOW ? 'Start now…' : 'Fix lane…');
}

// send posts the expedite; a duplicate answer keeps the confirm open with the force option, a refusal with its cause.
async function send(t, force, hooks) {
  const o = open;
  const reason = o.reason.trim();
  if (!reason || o.busy) return;
  o.busy = true;
  o.error = '';
  document.querySelectorAll('.fl-bar button, .fl-bar input').forEach((n) => { n.disabled = true; });
  const now = o.mode === MODE_NOW || o.now;
  const body = { reason, ...(now ? { now: true } : {}), ...(force ? { force: true } : {}) };
  const sent = hooks.onSend ? hooks.onSend() : null;
  let ack = null;
  const ok = await post('/tasks/' + encodeURIComponent(t.id) + '/expedite', body, null, {
    onOk: (d) => { ack = d; },
    onFail: (f) => { o.busy = false; o.error = t.id + ' was not changed: ' + f.msg; render(); },
  });
  if (!ok) return;
  o.busy = false;
  if (ack && ack.detail && ack.detail.startsWith(DUPLICATE_PREFIX)) {
    o.dup = t.id + ' was not expedited: ' + ack.detail;
    render();
    document.querySelector('.fl-bar .qa-exp-force')?.focus({ preventScroll: true });
    return;
  }
  open = null;
  done = { id: t.id, text: t.id + (now ? ' is in the fix lane and starts at the next pass' : ' is in the fix lane and waits in lane order') + '. This cannot be undone.' };
  if (hooks.onDone) await hooks.onDone(sent, { now });
  else render();
}

// fixLaneBar is the inline confirm of task t while it is open, else the outcome line of its last expedite, else null.
// hooks.onSend runs just before the POST and its answer goes to hooks.onDone, which runs after an accepted expedite
// (the view's own effect line); hooks.onClose runs after Cancel.
export function fixLaneBar(t, hooks = {}) {
  if (!fixLaneIsOpen(t.id)) {
    if (done && done.id === t.id && !hooks.onDone) return el('p', { class: 'fl-done', role: 'status' }, done.text);
    return null;
  }
  const o = open;
  const lane = o.mode === MODE_LANE;
  const go = el('button', { class: 'qv-btn qa-exp-go', type: 'button', disabled: o.busy || !o.reason.trim(), 'aria-busy': String(o.busy),
    onclick: () => send(t, false, hooks) }, lane ? 'Into the fix lane' : 'Start now');
  const text = lane
    ? 'Take ' + t.id + ' into the fix lane? It goes ahead of high and normal tasks. This cannot be undone.'
    : 'Start ' + t.id + ' now? It starts at the next pass, past the serial limit and a full fix lane. This cannot be undone.';
  return el('div', { class: 'qv-confirm fl-bar', role: 'group', 'aria-label': 'Confirm fix lane for ' + t.id, 'data-for': t.id },
    el('p', {}, text),
    el('label', { class: 'qv-reason' }, el('span', { class: 'sr-only' }, 'Reason for the fix lane of ' + t.id + ' (required)'),
      el('input', { id: REASON_ID, type: 'text', placeholder: 'Reason (required)', value: o.reason, disabled: o.busy,
        oninput: (ev) => { o.reason = ev.target.value; go.disabled = !ev.target.value.trim(); },
        onkeydown: (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); if (!o.busy && o.reason.trim()) send(t, false, hooks); } } })),
    lane ? el('label', { class: 'fl-now' },
      el('input', { type: 'checkbox', class: 'qa-exp-now', checked: o.now, disabled: o.busy, onchange: (ev) => { o.now = ev.target.checked; } }),
      ' Start now (past the serial limit and a full fix lane)') : null,
    go,
    el('button', { class: 'qv-btn qa-exp-cancel', type: 'button', disabled: o.busy, onclick: () => { open = null; render(); if (hooks.onClose) hooks.onClose(t.id); } }, 'Cancel'),
    o.error ? el('p', { class: 'fl-error', role: 'alert' }, o.error) : null,
    o.dup ? el('p', { class: 'fl-error fl-dup', role: 'alert' }, o.dup) : null,
    o.dup ? el('button', { class: 'qv-btn qa-exp-force', type: 'button', disabled: o.busy, onclick: () => send(t, true, hooks) }, 'Fix lane anyway') : null);
}
