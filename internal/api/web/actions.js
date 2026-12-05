'use strict';
// The owner actions: one function per action, each with its request, its confirmation (confirm.js) and its message.
// Every view builds its buttons here, so an action looks and sends the same everywhere.

let actionLabel = '';

// actionDo runs a request for an action; review mode reads the label to say what resolved the item.
async function actionDo(label, fn) {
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

function actionLift(h) {
  const held = snap.tasks.filter((t) => t.project === h.project && t.state === 'post_merge').length;
  const effect = h.kind === 'merge' ? (held ? plural(held, 'merge continues', 'merges continue') : '') : (() => {
    const n = startable(h.project);
    return n ? plural(n, 'task starts', 'tasks start') : '';
  })();
  return confirmButton('lift:' + h.id, withEffect('Lift hold', effect), 'Confirm lift',
    () => actionDo('hold lifted', () => post('/holds/' + encodeURIComponent(h.id) + '/lift')), 'lift');
}

function actionResumeProject(project) {
  const n = startable(project);
  return confirmButton('presume:' + project, withEffect('Resume project', n ? plural(n, 'task starts', 'tasks start') : ''), 'Confirm resume',
    () => actionDo('project resumed', () => post('/projects/' + encodeURIComponent(project) + '/resume')), 'resume');
}


// actionAnswer sends the question and task revision the card shows, so the daemon refuses it once they are stale.
function actionAnswer(q, text) {
  return post('/tasks/' + encodeURIComponent(q.task_id) + '/answer',
    { answer: text, question_id: q.id, revision: q.task_revision }, q.id);
}

function actionGo(t) {
  return confirmButton('go:' + t.id, 'Go', 'Confirm go', () => actionDo('go sent', () => post(taskPath(t, 'go'))), 'go');
}

function actionResumeTask(t) {
  return el('button', { class: 'resume', 'data-act': true, onclick: () => actionDo('resumed', () => post(taskPath(t, 'resume'))) }, 'Resume');
}

function actionCancel(t) {
  return confirmButton('cancel:' + t.id, 'Cancel task', 'Confirm cancel', () => actionDo('cancelled', () => post(taskPath(t, 'cancel'))), 'danger');
}

// actionRelease drops the wait of t on its dead dependency dep.
function actionRelease(t, dep) {
  return el('button', { class: 'release', 'data-act': true, onclick: () => actionDo('released', () => post(taskPath(t, 'release'), { drop_after: dep })) },
    'Drop the wait on ' + dep);
}

function actionConfirmDecision(id) {
  return el('button', { type: 'button', 'data-act': true, onclick: () => post('/decisions/' + encodeURIComponent(id) + '/confirm') }, 'Confirm');
}

function actionOverturn(id, text) {
  return post('/decisions/' + encodeURIComponent(id) + '/overturn', { text });
}
