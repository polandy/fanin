import { el, post, render } from './app.js';
// The task editor (docs/dev/spec/ui.md "Edit a queued task", SCENARIOS IN-13): a queued task that never started is
// edited on its page through PATCH /api/v1/tasks/{id}; Preview shows what changes before Save sends it.

const PRIORITIES = ['high', 'normal', 'low'];
// FIELDS are the editable fields: the key of the form, the key of the PATCH body, the label.
const FIELDS = [['text', 'task', 'Task text'], ['title', 'title', 'Title'], ['model', 'model', 'Model'],
  ['priority', 'priority', 'Priority'], ['after', 'after', 'Waits for']];

// editing is the open editor: {id, base, form, preview, busy, error}; it outlives a live repaint of the page.
let editing = null;
// editWarnings are the intake warnings of the last saved edit, {id, list}, shown above the editor until the next edit.
let editWarnings = null;

const afterList = (s) => s.split(/[\s,]+/).filter(Boolean);
const formOf = (t) => ({ text: t.prompt || '', title: t.title || '', model: t.model || '', priority: t.priority || 'normal',
  after: (t.after || []).join(', ') });

// editOpen opens the editor of task id on its page.
export function editOpen(id) {
  editing = { id, base: null, form: null, preview: false, busy: false, error: '' };
  editWarnings = null;
  const hash = '#task/' + encodeURIComponent(id);
  if (location.hash !== hash) location.hash = hash;
  else render();
}

// changes lists the fields of form that differ from base as [field, before, after]; after is compared as a set of ids.
export function changes(base, form) {
  const out = [];
  for (const [k] of FIELDS) {
    const was = k === 'after' ? afterList(base[k]).join(', ') : base[k];
    const now = k === 'after' ? afterList(form[k]).join(', ') : k === 'title' ? form[k].trim() : form[k];
    if (was !== now) out.push([k, was, now]);
  }
  return out;
}

// lineDiff is the line diff of a to b as [op, line] with op ' ', '-' or '+' (longest common subsequence).
export function lineDiff(a, b) {
  const x = a.split('\n');
  const y = b.split('\n');
  const n = Array.from({ length: x.length + 1 }, () => new Array(y.length + 1).fill(0));
  for (let i = x.length - 1; i >= 0; i--) {
    for (let j = y.length - 1; j >= 0; j--) n[i][j] = x[i] === y[j] ? n[i + 1][j + 1] + 1 : Math.max(n[i + 1][j], n[i][j + 1]);
  }
  const out = [];
  let i = 0;
  let j = 0;
  while (i < x.length || j < y.length) {
    if (i < x.length && j < y.length && x[i] === y[j]) { out.push([' ', x[i]]); i++; j++; }
    else if (j < y.length && (i === x.length || n[i][j + 1] >= n[i + 1][j])) out.push(['+', y[j++]]);
    else out.push(['-', x[i++]]);
  }
  return out;
}

// bodyOf is the PATCH body: only the changed fields.
function bodyOf(diff) {
  const body = {};
  for (const [k, , now] of diff) body[FIELDS.find(([f]) => f === k)[1]] = k === 'after' ? afterList(now) : now;
  return body;
}

function save(reload) {
  const diff = changes(editing.base, editing.form);
  if (editing.busy || !diff.length) return;
  const id = editing.id;
  editing.busy = true;
  editing.error = '';
  render();
  post('/tasks/' + encodeURIComponent(id), bodyOf(diff), undefined, {
    method: 'PATCH',
    onOk: (data) => {
      editing = null;
      const warnings = (data && data.warnings) || [];
      editWarnings = warnings.length ? { id, list: warnings } : null;
      reload();
    },
    onFail: (err) => { if (editing) { editing.error = err.msg; editing.preview = false; } },
  }).finally(() => {
    if (editing) editing.busy = false;
    render();
  });
}

function control(key, label, node) {
  node.id = 'te-' + key;
  node.name = key;
  node.oninput = (ev) => { editing.form[key] = ev.target.value; };
  return el('div', { class: 'nt-field', 'data-field': key }, el('label', { for: node.id }, label), node);
}

function previewRows(diff) {
  if (!diff.length) return [el('p', { class: 'muted' }, 'Nothing changed.')];
  return diff.map(([k, was, now]) => {
    const label = FIELDS.find(([f]) => f === k)[2];
    if (k === 'text') {
      return el('div', { class: 'te-change', 'data-field': k }, el('h4', {}, label),
        el('pre', { class: 'te-diff' }, lineDiff(was, now).map(([op, line]) =>
          el('span', { class: op === '+' ? 'ins' : op === '-' ? 'del' : 'same' }, op + ' ' + line + '\n'))));
    }
    return el('div', { class: 'te-change', 'data-field': k }, el('h4', {}, label),
      el('p', {}, el('del', {}, was || '(none)'), ' → ', el('ins', {}, now || '(none)')));
  });
}

// editPanel is the editor of task read d while it is open, the warnings of its last edit, or nothing; reload reads the
// task again after a save.
export function editPanel(d, reload) {
  const t = d.task;
  const warn = editWarnings && editWarnings.id === t.id
    ? el('div', { class: 'te-warn warn-text', role: 'status' }, editWarnings.list.map((w) => el('p', {}, 'Warning: ' + w))) : null;
  if (!editing || editing.id !== t.id) return warn;
  const close = el('button', { type: 'button', class: 'te-close', onclick: () => { editing = null; render(); } }, 'Close');
  if (!t.editable) {
    return el('section', { class: 'card te', 'aria-label': 'Edit task' }, el('h3', {}, 'Edit task'),
      el('p', { class: 'field-err', role: 'alert' }, 'This task has started, so it can no longer be edited. Queue a replacement and cancel this one.'), close);
  }
  if (!editing.form) { editing.base = formOf(t); editing.form = formOf(t); }
  const f = editing.form;
  const err = editing.error ? el('p', { class: 'field-err', 'data-field': 'form', role: 'alert' }, editing.error) : null;
  if (editing.preview) {
    const diff = changes(editing.base, f);
    return el('section', { class: 'card te', 'aria-label': 'Edit task' }, el('h3', {}, 'Preview of the edit'), ...previewRows(diff), err,
      el('div', { class: 'acts' },
        el('button', { type: 'button', class: 'send', 'data-act': true, disabled: editing.busy || !diff.length, onclick: () => save(reload) }, 'Save'),
        el('button', { type: 'button', class: 'te-back', onclick: () => { editing.preview = false; render(); } }, 'Back to edit'), close));
  }
  const priority = el('select', {}, PRIORITIES.map((p) => el('option', { value: p }, p)));
  priority.value = f.priority;
  return el('section', { class: 'card te', 'aria-label': 'Edit task' }, el('h3', {}, 'Edit task'),
    el('form', { class: 'newtask te-form', novalidate: true, onsubmit: (ev) => { ev.preventDefault(); editing.preview = true; render(); } },
      control('text', 'Task text', el('textarea', { rows: '8', value: f.text })),
      control('title', 'Title', el('input', { type: 'text', autocomplete: 'off', value: f.title })),
      control('model', 'Model', el('input', { type: 'text', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', value: f.model })),
      control('priority', 'Priority', priority),
      control('after', 'Waits for (task ids)', el('input', { type: 'text', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', value: f.after })),
      err,
      el('div', { class: 'acts' }, el('button', { type: 'submit', class: 'send', 'data-act': true }, 'Preview'), close)));
}

// editHistory is the list of the task's edits, newest first, each with the values before it.
export function editHistory(d) {
  const edits = d.edits || [];
  if (!edits.length) return null;
  return el('details', { class: 'tp-edits' }, el('summary', {}, 'Edits (' + edits.length + ')'),
    el('ul', { class: 'plain' }, [...edits].reverse().map((e) => el('li', { class: 'te-entry' },
      el('p', {}, el('time', { datetime: e.at }, new Date(e.at).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short' })),
        ' · ' + e.actor + ' changed ' + e.fields.join(', ')),
      el('details', {}, el('summary', {}, 'Before this edit'),
        el('dl', { class: 'te-before' },
          el('dt', {}, 'Title'), el('dd', {}, e.before.title),
          el('dt', {}, 'Model'), el('dd', {}, e.before.model || '(default)'),
          el('dt', {}, 'Priority'), el('dd', {}, e.before.priority),
          el('dt', {}, 'Waits for'), el('dd', {}, (e.before.after || []).join(', ') || '(none)'),
          el('dt', {}, 'Task text'), el('dd', { class: 'tp-text' }, e.before.text)))))));
}
