import { confirmed, el, post, render, snap } from './app.js';
// The new task form (docs/dev/spec/ui.md "New task"): one POST /api/v1/tasks with the session cookie, no token.

const HTTP_NOT_FOUND = 404;
const INVALID_PREFIX = 'intake: invalid task request: ';
// SHAPES maps each shape to the body key that carries its text.
const SHAPES = [['pr', 'task', 'PR'], ['analyze', 'analyze', 'Analyze'], ['plan', 'plan', 'Plan']];
const PRIORITIES = ['normal', 'high'];
// FIELD_RULES name the field of an intake refusal by the start of its message, after the intake prefix.
const FIELD_RULES = [[/^after\b/, 'after'], [/^(no task text|more than one)/, 'text'], [/^priority\b/, 'priority']];

// form is the input state; it outlives a live repaint of the page and is reset by a queued task.
const blank = () => ({ project: '', shape: 'pr', text: '', priority: 'normal', after: [], pending: '', errors: {}, busy: false });
let form = blank();

// fieldOf is the field a refusal belongs to: an unknown project (404) the project, an intake rule by its message, else the form.
export function fieldOf({ status, msg }) {
  if (status === HTTP_NOT_FOUND) return 'project';
  const rule = msg.startsWith(INVALID_PREFIX) ? msg.slice(INVALID_PREFIX.length) : msg;
  const hit = FIELD_RULES.find(([re]) => re.test(rule));
  return hit ? hit[1] : 'form';
}

// requestOf is the POST body of the form; the shape names the text key and an empty after list is left out (submit chips a typed id first).
function requestOf(f) {
  const key = SHAPES.find(([s]) => s === f.shape)[1];
  return { project: f.project, [key]: f.text.trim(), priority: f.priority, ...(f.after.length ? { after: f.after } : {}) };
}

function opened(data) {
  const id = data && data.id;
  form = blank();
  location.hash = id ? '#task/' + encodeURIComponent(id) : '#now';
  if (id) confirmed('Task ' + id + ' queued');
}

function submit(ev) {
  ev.preventDefault();
  if (form.busy) return;
  addAfter();
  form.busy = true;
  form.errors = {};
  const refuse = (err) => { form.errors = { [fieldOf(err)]: err.msg }; };
  post('/tasks', requestOf(form), undefined, { onOk: opened, onFail: refuse }).finally(() => {
    form.busy = false;
    render();
  });
}

// field is a labelled control with the API's refusal under it.
function field(name, label, control, hint) {
  const err = form.errors[name];
  control.id = control.id || 'nt-' + name;
  if (err) { control.setAttribute('aria-invalid', 'true'); control.setAttribute('aria-describedby', 'nt-err-' + name); }
  return el('div', { class: 'nt-field', 'data-field': name },
    el('label', { for: control.id }, label), control, hint ? el('small', { class: 'muted' }, hint) : null,
    err ? el('p', { class: 'field-err', id: 'nt-err-' + name, 'data-field': name, role: 'alert' }, err) : null);
}

function addAfter() {
  const id = form.pending.trim().replace(/,$/, '').trim();
  form.pending = '';
  if (id && !form.after.includes(id)) form.after.push(id);
}

// isPick is true for an input event that chose a datalist suggestion (typing has an inputType of its own, a pick none or a replacement).
const isPick = (ev) => (!ev.inputType || ev.inputType === 'insertReplacementText') && (snap.tasks || []).some((t) => t.id === ev.target.value);

function afterField() {
  const input = el('input', { id: 'nt-after', type: 'text', list: 'nt-after-list', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false',
    placeholder: 'task id', value: form.pending,
    oninput: (ev) => { form.pending = ev.target.value; if (form.pending.endsWith(',') || isPick(ev)) { addAfter(); render(); } },
    onkeydown: (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); addAfter(); render(); } } });
  const list = el('datalist', { id: 'nt-after-list' }, (snap.tasks || []).map((t) => el('option', { value: t.id }, t.title)));
  const chips = el('ul', { class: 'nt-chips', 'aria-label': 'Waits for' }, form.after.map((id) => el('li', { class: 'nt-chip' }, id,
    el('button', { type: 'button', 'aria-label': 'Remove ' + id, onclick: () => { form.after = form.after.filter((a) => a !== id); render(); } }, '×'))));
  const node = field('after', 'Waits for (optional)', input, 'Press Enter or a comma to add a task id.');
  node.append(list, chips);
  return node;
}

// renderNewTask is the form view.
export function renderNewTask() {
  const project = el('select', { name: 'project', onchange: (ev) => { form.project = ev.target.value; } },
    el('option', { value: '' }, 'Choose a project'), (snap.projects || []).map((p) => el('option', { value: p }, p)));
  project.value = form.project;
  const shapes = el('fieldset', { class: 'nt-shapes' }, el('legend', {}, 'Shape'),
    SHAPES.map(([value, , label]) => el('label', { class: 'nt-shape' },
      el('input', { type: 'radio', name: 'shape', value, checked: form.shape === value, onchange: () => { form.shape = value; } }), label)));
  const text = el('textarea', { name: 'text', rows: '6', value: form.text, oninput: (ev) => { form.text = ev.target.value; } });
  const priority = el('select', { name: 'priority', onchange: (ev) => { form.priority = ev.target.value; } },
    PRIORITIES.map((p) => el('option', { value: p }, p)));
  priority.value = form.priority;
  const submitBtn = el('button', { type: 'submit', class: 'send', 'data-act': true, disabled: form.busy }, 'Queue task');
  const refusal = form.errors.form ? el('p', { class: 'field-err', 'data-field': 'form', role: 'alert' }, form.errors.form) : null;
  return [el('h2', { class: 'now-h' }, 'New task'),
    el('form', { id: 'newtask', class: 'card newtask', novalidate: true, onsubmit: submit },
      field('project', 'Project', project), shapes, field('text', 'Task', text),
      field('priority', 'Priority', priority), afterField(), refusal, submitBtn)];
}
