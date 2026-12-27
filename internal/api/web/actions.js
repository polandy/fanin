import { review, reviewActed } from './pipeline-review.js';
import { confirmButton, plural } from './confirm.js';
import { el, post, snap } from './app.js';
import { editOpen } from './taskedit.js';
// The owner actions: one function per action, each with its request, its confirmation (confirm.js) and its message.
// Every view builds its buttons here, so an action looks and sends the same everywhere.

export let actionLabel = '';

// actionDo runs a request for an action; review mode reads the label to say what resolved the item.
export async function actionDo(label, fn) {
  actionLabel = label;
  const ok = await fn();
  actionLabel = '';
  if (ok && review) reviewActed();
  return ok;
}

const taskPath = (t, verb) => '/tasks/' + encodeURIComponent(t.id) + '/' + verb;

// startable counts the project's queued tasks that wait for nothing open.
function startable(project) {
  const open = new Map(snap.tasks.map((t) => [t.id, t]));
  return snap.tasks.filter((t) => t.project === project && t.state === 'queued'
    && t.after.every((a) => !open.has(a) || open.get(a).state === 'done')).length;
}

function withEffect(label, effect) {
  return effect ? label + ' · ' + effect : label;
}

export function actionLift(h) {
  const held = snap.tasks.filter((t) => t.project === h.project && t.state === 'post_merge').length;
  const effect = h.kind === 'merge' ? (held ? plural(held, 'merge continues', 'merges continue') : '') : (() => {
    const n = startable(h.project);
    return n ? plural(n, 'task starts', 'tasks start') : '';
  })();
  return confirmButton('lift:' + h.id, withEffect('Lift hold', effect), 'Confirm lift',
    () => actionDo('hold lifted', () => post('/holds/' + encodeURIComponent(h.id) + '/lift')), 'lift');
}

export function actionResumeProject(project) {
  const n = startable(project);
  return confirmButton('presume:' + project, withEffect('Resume project', n ? plural(n, 'task starts', 'tasks start') : ''), 'Confirm resume',
    () => actionDo('project resumed', () => post('/projects/' + encodeURIComponent(project) + '/resume')), 'resume');
}


// actionAnswer sends the question and task revision the card shows, so the daemon refuses it once they are stale.
// text goes with an option that takes text (free_text).
export function actionAnswer(q, answer, text) {
  const body = { answer, question_id: q.id, revision: q.task_revision };
  if (text) body.text = text;
  return post('/tasks/' + encodeURIComponent(q.task_id) + '/answer', body, q.id);
}

// REPAIR_LABELS word the repair an undriven task names (wire Attention.repair); the daemon runs exactly that one.
const REPAIR_LABELS = { take_report: 'Take the report · check the pull request', retry_gate: 'Check the reported pull request again', resume: 'Start a new run' };

// actionRepair confirms the repair the undriven task's open episode names (SCENARIOS WD-31).
export function actionRepair(t) {
  const repair = t.attention && t.attention.repair;
  return confirmButton('repair:' + t.id, REPAIR_LABELS[repair] || 'Repair', 'Confirm repair', () => actionDo('repaired', () => post(taskPath(t, 'repair'))), 'repair');
}

export function actionGo(t) {
  return confirmButton('go:' + t.id, 'Go', 'Confirm go', () => actionDo('go asked', () => post(taskPath(t, 'go'))), 'go');
}

// reasonField is the optional "Reason (logged)" input of resume and release; value() is read when the action sends.
export function reasonField() {
  const input = el('input', { type: 'text', class: 'reason', name: 'reason', autocomplete: 'off' });
  const node = el('label', { class: 'reason-field' }, 'Reason (logged)', input);
  return { node, value: () => input.value.trim() };
}

const withReason = (body, reason) => (reason && reason() ? { ...body, reason: reason() } : body);

export function actionResumeTask(t, reason) {
  return el('button', { class: 'resume', 'data-act': true, onclick: () => actionDo('resumed', () => post(taskPath(t, 'resume'), withReason({}, reason))) }, 'Resume');
}

// actionEdit opens the editor of a queued task that never started on its page (SCENARIOS IN-13).
export function actionEdit(t) {
  return el('button', { type: 'button', class: 'edit', 'data-act': true, onclick: () => editOpen(t.id) }, 'Edit');
}

export function actionCancel(t) {
  return confirmButton('cancel:' + t.id, 'Cancel task', 'Confirm cancel', () => actionDo('cancel asked', () => post(taskPath(t, 'cancel'))), 'danger');
}

// actionRelease drops the wait of t on its dead dependency dep.
export function actionRelease(t, dep, reason) {
  return el('button', { class: 'release', 'data-act': true, onclick: () => actionDo('released', () => post(taskPath(t, 'release'), withReason({ drop_after: dep }, reason))) },
    'Drop the wait on ' + dep);
}

export function actionPauseProject(project) {
  return confirmButton('ppause:' + project, 'Pause project', 'Confirm pause',
    () => actionDo('project paused', () => post('/projects/' + encodeURIComponent(project) + '/pause')), 'pause');
}

// menuOpen holds the keys of the open menus, so a refresh of the snapshot does not close one.
const menuOpen = new Set();

// actionMenu is the one menu button of a view: every valid action but the primary one sits behind it.
export function actionMenu(key, label, items, cls) {
  const d = el('details', { class: 'more ' + (cls || ''), 'data-menu': key, open: menuOpen.has(key),
    ontoggle: () => { if (d.open) menuOpen.add(key); else menuOpen.delete(key); } },
  el('summary', { 'aria-label': label }, label), el('div', { class: 'menu' }, items));
  return d;
}

// actionProjectMenu is the "⋯" button of a project header: pause, or resume while it is paused.
export function actionProjectMenu(project, paused) {
  return actionMenu('project:' + project, '⋯', [paused ? actionResumeProject(project) : actionPauseProject(project)], 'project-menu');
}
