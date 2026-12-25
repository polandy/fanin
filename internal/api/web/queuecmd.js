// The owner queue commands of every view (docs/dev/spec/ui.md "Queue commands", SCENARIOS UI-R58): a "Queue…" button
// and the one inline confirm under it that names what changes before it sends priority, move or lane.
import { API, el, post, render, snap } from './app.js';
import { sameSide } from './queueplan.js';

// QCMD_STATES are the task states the commands are offered for: the API refuses all others with 409.
export const QCMD_STATES = ['queued'];
const CMD_PRIORITY = 'priority';
const CMD_MOVE = 'move';
const CMD_LANE = 'lane';
const COMMANDS = [[CMD_PRIORITY, 'Priority'], [CMD_MOVE, 'Move'], [CMD_LANE, 'Lane']];
const PRIORITIES = ['high', 'normal', 'low'];
const PRIORITY_EFFECT = {
  high: 'It is picked ahead of every normal and low task',
  normal: 'It is picked behind high tasks and ahead of low ones',
  low: 'It is picked after every high and normal task',
};
const PLACES = [['top', 'Top'], ['bottom', 'Bottom'], ['before', 'Before…'], ['after', 'After…']];
const NEEDS_REF = ['before', 'after'];
const ID_FIELD = 'qcmd-field';

// open is the open confirm: task, command, the choices so far, the ready tasks to place by and whether they were read, busy and the refusal.
let open = null;
// done is the outcome line of the last command sent from a view without its own effect line.
let done = null;

const taskOf = (id) => (snap && snap.tasks.find((x) => x.id === id)) || {};
const infoOf = (project) => (snap && snap.project_info.find((p) => p.name === project)) || {};
const lanesOf = (project) => infoOf(project).lanes || [];

// qcmdAvailable is true for a task the commands apply to.
export const qcmdAvailable = (t) => !!t && QCMD_STATES.includes(t.state);
// qcmdIsOpen is true while the confirm of task id is open.
export const qcmdIsOpen = (id) => !!open && open.id === id;

// qcmdClose shuts the confirm and drops the outcome line without sending anything.
export function qcmdClose() {
  open = null;
  done = null;
}

// readRefs reads the ready tasks of the project the task can be placed by; a failure is the refusal, never no tasks.
async function readRefs(o) {
  try {
    const resp = await fetch(API + '/queue');
    if (!resp.ok) throw new Error('the queue answered ' + resp.status);
    const q = await resp.json();
    const p = (q.projects || []).find((x) => x.project === o.project);
    const entries = (p && p.entries) || [];
    const me = entries.find((e) => e.id === o.id) || taskOf(o.id);
    o.refs = sameSide(me, entries).filter((e) => e.position > 0 && e.id !== o.id).map((e) => ({ id: e.id, position: e.position }));
    o.ref = o.refs.length ? o.refs[0].id : '';
    o.read = true;
  } catch (e) {
    o.readError = o.id + ' cannot be placed: the queue could not be read (' + e.message + '). Cancel and retry.';
    o.error = o.readError;
  }
  render();
}

// qcmdOpen opens the confirm of task t; the commands start on Priority.
export function qcmdOpen(t) {
  const cur = taskOf(t.id);
  const project = cur.project || t.project;
  open = { id: t.id, project, cmd: CMD_PRIORITY, priority: cur.priority === 'high' ? 'normal' : 'high', place: 'top', ref: '', refs: [],
    read: false, readError: '', lane: '', busy: false, error: '' };
  done = null;
  render();
  readRefs(open);
}

// qcmdButton is the "Queue…" button of task t, or null where the commands do not apply; before runs ahead of opening.
export function qcmdButton(t, cls = '', before = null) {
  if (!qcmdAvailable(t)) return null;
  return el('button', { class: ('qa-queue ' + cls).trim(), type: 'button', 'aria-expanded': String(qcmdIsOpen(t.id)),
    'aria-label': 'Change the queue place of ' + t.id + '…',
    onclick: () => { if (before) before(); if (qcmdIsOpen(t.id)) { qcmdClose(); render(); } else qcmdOpen(t); } }, 'Queue…');
}

// summary is the sentence naming what the chosen command changes.
function summary(o) {
  const cur = taskOf(o.id);
  if (o.cmd === CMD_PRIORITY) return 'Set ' + o.id + ' from ' + (cur.priority || 'normal') + ' to ' + o.priority + '? ' + PRIORITY_EFFECT[o.priority] + ' of ' + o.project + '.';
  if (o.cmd === CMD_LANE) return 'Move ' + o.id + ' to lane ' + (o.lane || '…') + (cur.lane ? ' (now ' + cur.lane + ')' : '') + '? One task per lane runs at a time.';
  const ref = o.ref ? ' ' + o.ref : '';
  const where = { top: 'to the front', bottom: 'to the end', before: 'before' + ref, after: 'after' + ref }[o.place];
  if (cur.fix_lane) return 'Move ' + o.id + ' ' + where + ' of the fix lane in ' + o.project + '? Tasks outside the fix lane keep their place.';
  return 'Move ' + o.id + ' ' + where + ' of its priority lane in ' + o.project + '? It never passes a higher priority.';
}

// request is the API call of the chosen command, or null while a choice is missing or changes nothing.
function request(o) {
  const base = '/tasks/' + encodeURIComponent(o.id) + '/';
  if (o.cmd === CMD_PRIORITY) return o.priority === (taskOf(o.id).priority || 'normal') ? null : [base + 'priority', { priority: o.priority }];
  if (o.cmd === CMD_LANE) return o.lane && o.lane !== taskOf(o.id).lane ? [base + 'lane', { lane: o.lane }] : null;
  if (NEEDS_REF.includes(o.place)) return o.ref ? [base + 'move', { place: o.place, ref: o.ref }] : null;
  return [base + 'move', { place: o.place }];
}

// send posts the command; a refusal stays in the bar with its cause, an accepted one runs hooks.onDone.
async function send(t, hooks) {
  const o = open;
  const req = request(o);
  if (!req || o.busy) return;
  o.busy = true;
  o.error = '';
  document.querySelectorAll('.qc-bar button, .qc-bar select').forEach((n) => { n.disabled = true; });
  const sent = hooks.onSend ? hooks.onSend() : null;
  let ack = null;
  const ok = await post(req[0], req[1], null, {
    onOk: (d) => { ack = d; },
    onFail: (f) => { o.busy = false; o.error = t.id + ' was not changed: ' + f.msg; render(); },
  });
  if (!ok) return;
  open = null;
  done = { id: t.id, text: t.id + ' changed: ' + ((ack && ack.detail) || o.cmd) + '.' };
  if (hooks.onDone) await hooks.onDone(sent, { cmd: o.cmd, detail: done.text });
  else render();
}

const field = (label, node) => el('label', { class: 'qc-field' }, el('span', {}, label), node);
const select = (o, key, opts, id) => el('select', { class: 'qc-' + key, id, disabled: o.busy,
  onchange: (ev) => { o[key] = ev.target.value; render(); document.getElementById(id)?.focus({ preventScroll: true }); } },
opts.map(([v, l]) => el('option', { value: v, selected: o[key] === v }, l)));

// noRef says why there is no task to place by; a failed read has its own message.
function noRef(o) {
  if (o.readError) return null;
  const side = taskOf(o.id).fix_lane ? 'in' : 'outside';
  const text = o.read ? 'No other ready task of ' + o.project + ' ' + side + ' the fix lane to place it by.' : 'Reading the queue…';
  return el('p', { class: 'qc-sum', role: 'status' }, text);
}

// qcmdBar is the inline confirm of task t while it is open, else the outcome line of its last command, else null.
// hooks.onSend runs just before the POST and its answer goes to hooks.onDone; hooks.onClose runs after Cancel.
export function qcmdBar(t, hooks = {}) {
  if (!qcmdIsOpen(t.id)) {
    return done && done.id === t.id && !hooks.onDone ? el('p', { class: 'qc-done', role: 'status' }, done.text) : null;
  }
  const o = open;
  const cmds = COMMANDS.filter(([c]) => c !== CMD_LANE || lanesOf(o.project).length);
  const body = [];
  if (o.cmd === CMD_PRIORITY) body.push(field('Priority', select(o, 'priority', PRIORITIES.map((p) => [p, p]), ID_FIELD)));
  const lacksRef = o.cmd === CMD_MOVE && NEEDS_REF.includes(o.place) && !o.ref;
  if (o.cmd === CMD_MOVE) {
    body.push(field('Place', select(o, 'place', PLACES, ID_FIELD)));
    if (lacksRef) body.push(noRef(o));
    else if (NEEDS_REF.includes(o.place)) body.push(field('Task', select(o, 'ref', o.refs.map((r) => [r.id, r.id + ' · #' + r.position]), 'qcmd-ref')));
  }
  if (o.cmd === CMD_LANE) body.push(field('Lane', select(o, 'lane', [['', 'Choose a lane…'], ...lanesOf(o.project).map((l) => [l, l])], ID_FIELD)));
  const ready = !!request(o);
  const go = el('button', { class: 'qv-btn qa-qc-go', type: 'button', disabled: o.busy || !ready, 'aria-busy': String(o.busy), onclick: () => send(t, hooks) }, 'Apply');
  return el('div', { class: 'qv-confirm qc-bar', role: 'group', 'aria-label': 'Confirm queue command for ' + t.id, 'data-for': t.id },
    el('div', { class: 'qc-cmds', role: 'group', 'aria-label': 'Command' }, cmds.map(([c, l]) => el('button', { class: 'qv-btn qc-cmd', type: 'button', 'data-cmd': c,
      'aria-pressed': String(o.cmd === c), disabled: o.busy, onclick: () => { o.cmd = c; o.error = c === CMD_MOVE ? o.readError : ''; render(); } }, l))),
    ...body,
    lacksRef ? null : el('p', { class: 'qc-sum' }, summary(o)),
    go,
    el('button', { class: 'qv-btn qa-qc-cancel', type: 'button', disabled: o.busy, onclick: () => { open = null; render(); if (hooks.onClose) hooks.onClose(t.id); } }, 'Cancel'),
    o.error ? el('p', { class: 'fl-error', role: 'alert' }, o.error) : null);
}
