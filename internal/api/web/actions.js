import { review, reviewActed } from './pipeline-review.js';
import { confirmButton, plural } from './confirm.js';
import { confirmed, el, notice, post, snap } from './app.js';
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
export function actionAnswer(q, text) {
  return post('/tasks/' + encodeURIComponent(q.task_id) + '/answer',
    { answer: text, question_id: q.id, revision: q.task_revision }, q.id);
}

// REPAIR_LABELS word the repair an undriven task names (wire Attention.repair); the daemon runs exactly that one.
const REPAIR_LABELS = { take_report: 'Take the report · gate the PR', retry_gate: 'Gate the reported PR again', resume: 'Start a new run' };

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

export function actionConfirmDecision(id) {
  return el('button', { type: 'button', 'data-act': true, onclick: () => post('/decisions/' + encodeURIComponent(id) + '/confirm') }, 'Confirm');
}

// listNames joins names as "a", "a and b" or "a, b and c".
const listNames = (names) => (names.length < 2 ? names.join('') : names.slice(0, -1).join(', ') + ' and ' + names[names.length - 1]);

// acceptSummary says what a batch confirm did; a decision resolved meanwhile or one that failed is named, never hidden.
export function acceptSummary(r) {
  const parts = [plural(r.confirmed, 'decision', 'decisions') + ' accepted'];
  if (r.resolved) parts.push(r.resolved + ' already resolved');
  if (r.not_found) parts.push(r.not_found + ' unknown');
  if (r.failed) parts.push(r.failed + ' failed');
  return parts.join(', ');
}

// acceptSheet asks once for the decisions shown when the button was pressed and sends exactly their ids.
function acceptSheet(shown) {
  const ids = shown.map((d) => d.id);
  const names = listNames([...new Set(shown.map((d) => d.project))]);
  const dlg = el('dialog', { class: 'acceptsheet', 'aria-labelledby': 'accept-title' });
  const close = () => dlg.close();
  const go = el('button', { type: 'button', class: 'accept-go', 'data-act': true, onclick: async () => {
    go.disabled = true;
    await post('/decisions/confirm', { ids }, null, { onOk: (r) => {
      confirmed(acceptSummary(r));
      if (r && r.failed) notice(plural(r.failed, 'decision', 'decisions') + ' could not be accepted and stay open. Check the daemon log, then accept again.');
    } });
    close();
  } }, 'Accept ' + ids.length);
  dlg.append(el('p', { id: 'accept-title', class: 'accept-q' }, 'Accept ' + plural(ids.length, 'decision', 'decisions') + ' in ' + names + '?'),
    el('p', { class: 'muted' }, 'Each stays open to overturn afterwards.'),
    el('div', { class: 'sheet-acts' }, el('button', { type: 'button', class: 'accept-cancel', onclick: close }, 'Cancel'), go));
  dlg.addEventListener('close', () => dlg.remove());
  document.body.append(dlg);
  dlg.showModal();
}

// actionAcceptAll is the "Accept all (n)" button above the open decisions; the list it was built from is what it sends.
export function actionAcceptAll(shown) {
  return el('button', { type: 'button', class: 'accept-all', 'data-act': true, onclick: () => acceptSheet(shown) }, 'Accept all (' + shown.length + ')');
}

export function actionOverturn(id, text) {
  return post('/decisions/' + encodeURIComponent(id) + '/overturn', { text });
}
