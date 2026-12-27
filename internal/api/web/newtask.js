import { API, el, post, readError, render, snap, confirmed } from './app.js';
// The new task form (docs/dev/spec/ui.md "New task"): a live intake dry run (POST /api/v1/tasks/check), a path picker
// over the repo tree (GET /api/v1/projects/{p}/paths) and one POST /api/v1/tasks with the session cookie, no token.

const HTTP_NOT_FOUND = 404;
const INVALID_PREFIX = 'intake: invalid task request: ';
// CHECK_DELAY_MS and TREE_DELAY_MS wait for a pause in typing before the dry run and the tree read.
const CHECK_DELAY_MS = 400;
const TREE_DELAY_MS = 150;
// SHAPES maps each shape to the body key that carries its text.
const SHAPES = [['pr', 'task', 'PR'], ['analyze', 'analyze', 'Analyze'], ['plan', 'plan', 'Plan']];
const PRIORITIES = ['normal', 'high'];
// NOTICES are intake codes that inform and never need a confirm (intake.WarnDefaultScope).
const NOTICES = ['default_allowed_paths', 'paths_unchecked', 'weak_rerouted'];
// FIELD_RULES name the field of an intake refusal by the start of its message, after the intake prefix.
const FIELD_RULES = [[/^after\b/, 'after'], [/^(no task text|more than one)/, 'text'], [/^priority\b/, 'priority'],
  [/^allowed_paths\b/, 'paths'], [/^model\b/, 'model'], [/^(lane\b|project \S+ runs no lanes)/, 'lane']];
// The states of the intake check; data-state on #nt-check.
const IDLE = 'idle';
const OK = 'ok';
const WARN = 'warn';
const STRICT = 'strict';
const REFUSED = 'refused';
const FAILED = 'failed';

// form is the input state; it outlives a live repaint of the page and is reset by a queued task.
const blank = () => ({ project: '', shape: 'pr', text: '', priority: 'normal', model: '', lane: '', paths: [], draft: '',
  after: [], pending: '', errors: {}, busy: false, check: { state: IDLE, warnings: [], pending: false }, derivedLane: '',
  confirm: false, confirmKey: '', tree: { key: '', open: false, entries: [], note: '', active: -1 } });
let form = blank();
let checkTimer = 0;
let checkSeq = 0;
let treeTimer = 0;
let treeSeq = 0;
let area = null;

const infoOf = (project) => ((snap && snap.project_info) || []).find((p) => p.name === project) || {};
const findingsOf = (ws) => ws.filter((w) => !NOTICES.includes(w.code));

// fieldOf is the field a refusal belongs to: an unknown project (404) the project, an intake rule by its message, else the form.
export function fieldOf({ status, msg }) {
  if (status === HTTP_NOT_FOUND) return 'project';
  const rule = msg.startsWith(INVALID_PREFIX) ? msg.slice(INVALID_PREFIX.length) : msg;
  const hit = FIELD_RULES.find(([re]) => re.test(rule));
  return hit ? hit[1] : 'form';
}

// requestOf is the body of the check and of the add; empty optional fields are left out.
function requestOf(f) {
  const key = SHAPES.find(([s]) => s === f.shape)[1];
  return { project: f.project, [key]: f.text.trim(), priority: f.priority, ...(f.model ? { model: f.model } : {}),
    ...(f.paths.length ? { allowed_paths: f.paths } : {}), ...(f.lane ? { lane: f.lane } : {}),
    ...(f.after.length ? { after: f.after } : {}) };
}

// changed starts a new dry run after a pause; without a project and a text there is nothing to check.
function changed() {
  clearTimeout(checkTimer);
  const seq = ++checkSeq;
  form.errors = {};
  if (!form.project || !form.text.trim()) {
    form.check = { state: IDLE, warnings: [], pending: false };
    return;
  }
  form.check = { ...form.check, pending: true };
  checkTimer = setTimeout(() => runCheck(seq), CHECK_DELAY_MS);
}

async function runCheck(seq) {
  let resp;
  try {
    resp = await fetch(API + '/tasks/check', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(requestOf(form)) });
  } catch (e) {
    if (seq === checkSeq) settle({ state: FAILED, msg: 'The daemon is unreachable: ' + e.message });
    return;
  }
  const data = resp.ok ? await resp.json().catch(() => null) : null;
  const err = resp.ok ? { msg: 'the daemon answered no JSON (' + resp.status + ')' } : await readError(resp);
  if (seq !== checkSeq) return;
  if (data) {
    const warnings = data.warnings || [];
    const state = data.queues || !findingsOf(warnings).length ? OK : data.strict ? STRICT : WARN;
    if (!form.lane) form.derivedLane = data.lane || '';
    settle({ state, warnings, weak: data.weak_kind });
  } else if (resp.ok || resp.status >= 500 || resp.status === 401) settle({ state: FAILED, msg: err.msg });
  else {
    const field = fieldOf({ status: resp.status, msg: err.msg });
    form.errors = { [field]: err.msg };
    settle({ state: REFUSED, msg: field === 'form' ? err.msg : '' });
  }
}

// settle shows a check answer; a changed list of findings asks for the confirm again.
function settle(c) {
  form.check = { warnings: [], ...c, pending: false };
  announce(summaryOf(form.check));
  const key = findingsOf(form.check.warnings).map((w) => w.code).join(',');
  if (key !== form.confirmKey) { form.confirm = false; form.confirmKey = key; }
  render();
}

// summaryOf is the one sentence a screen reader hears when a check settles.
function summaryOf(c) {
  const n = findingsOf(c.warnings).length;
  return { [IDLE]: '', [OK]: 'Intake accepts this task.', [WARN]: 'Intake check: ' + n + (n === 1 ? ' warning.' : ' warnings.'),
    [STRICT]: 'Intake refuses this task: ' + n + (n === 1 ? ' finding.' : ' findings.'), [REFUSED]: 'Intake refuses this request.',
    [FAILED]: 'The intake check failed.' }[c.state];
}

// liveRegion is the one status region outside the repainted view; the view adds it empty, before its first message.
function liveRegion() {
  let live = document.getElementById('nt-live');
  if (!live) {
    live = el('p', { id: 'nt-live', class: 'sr-only', role: 'status', 'aria-live': 'polite' });
    document.body.append(live);
  }
  return live;
}

// announce speaks msg through the live region, so a repaint never swallows it.
function announce(msg) {
  liveRegion().textContent = msg;
}

const queueable = () => !form.busy && !form.check.pending && (form.check.state === OK || (form.check.state === WARN && form.confirm));

function opened(data) {
  const id = data && data.id;
  form = blank();
  location.hash = id ? '#task/' + encodeURIComponent(id) : '#now';
  if (id) confirmed('Task ' + id + ' queued');
}

function submit(ev) {
  ev.preventDefault();
  if (form.pending.trim()) { addAfter(); changed(); render(); return; }
  if (form.draft.trim()) { addPath(form.draft); return; }
  if (!queueable()) return;
  form.busy = true;
  form.errors = {};
  const refuse = (err) => { form.errors = { [fieldOf(err)]: err.msg }; };
  // A queueable form with findings has the owner's confirm.
  const accept = form.check.state === WARN ? { accept_warnings: true } : {};
  post('/tasks', { ...requestOf(form), ...accept }, undefined, { onOk: opened, onFail: refuse }).finally(() => {
    form.busy = false;
    render();
  });
}

// field is a labelled control with the refusal under it.
function field(name, label, control, hint) {
  const err = form.errors[name];
  control.id = control.id || 'nt-' + name;
  if (err) { control.setAttribute('aria-invalid', 'true'); control.setAttribute('aria-describedby', 'nt-err-' + name); }
  return el('div', { class: 'nt-field', 'data-field': name },
    el('label', { for: control.id }, label), control, hint ? el('small', { class: 'muted' }, hint) : null,
    err ? el('p', { class: 'field-err', id: 'nt-err-' + name, 'data-field': name, role: 'alert' }, err) : null);
}

function select(name, value, options, onchange) {
  const s = el('select', { name, onchange: (ev) => { onchange(ev.target.value); changed(); render(); } },
    options.map(([v, label]) => el('option', { value: v }, label)));
  s.value = value;
  return s;
}

const chips = (label, items, remove) => el('ul', { class: 'nt-chips', 'aria-label': label }, items.map((v) => el('li', { class: 'nt-chip' },
  el('span', {}, v), el('button', { type: 'button', 'aria-label': 'Remove ' + v, onclick: () => { remove(v); changed(); render(); } }, '×'))));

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
    oninput: (ev) => { form.pending = ev.target.value; if (form.pending.endsWith(',') || isPick(ev)) { addAfter(); changed(); render(); } },
    onkeydown: (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); addAfter(); changed(); render(); } } });
  const list = el('datalist', { id: 'nt-after-list' }, (snap.tasks || []).map((t) => el('option', { value: t.id }, t.title)));
  const node = field('after', 'Waits for (optional)', input, 'Press Enter or a comma to add a task id.');
  node.append(list, chips('Waits for', form.after, (id) => { form.after = form.after.filter((a) => a !== id); }));
  return node;
}

// browse reads the directory of the typed path after a pause; an older answer is dropped.
function browse() {
  clearTimeout(treeTimer);
  const seq = ++treeSeq;
  const project = form.project;
  const prefix = form.draft;
  if (!project) return;
  form.tree.key = project + '\n' + prefix;
  treeTimer = setTimeout(async () => {
    let resp;
    try {
      resp = await fetch(API + '/projects/' + encodeURIComponent(project) + '/paths?prefix=' + encodeURIComponent(prefix));
    } catch (e) {
      if (seq === treeSeq) { form.tree = { ...form.tree, open: false, entries: [], note: 'The repo tree could not be read: ' + e.message }; render(); }
      return;
    }
    const data = resp.ok ? await resp.json().catch(() => null) : null;
    const err = resp.ok ? { msg: 'The repo tree answer was no JSON (' + resp.status + ').' } : await readError(resp);
    if (seq !== treeSeq) return;
    form.tree = data
      ? { ...form.tree, open: true, entries: data.entries || [], active: -1, note: data.truncated ? 'More entries than shown: type more to narrow.' : '' }
      : { ...form.tree, open: false, entries: [], active: -1, note: err.msg };
    render();
  }, TREE_DELAY_MS);
}

function closeTree() {
  clearTimeout(treeTimer);
  treeSeq++;
  form.tree = { ...form.tree, open: false, active: -1 };
}

function addPath(value) {
  const p = value.trim().replace(/,$/, '').trim();
  form.draft = '';
  closeTree();
  if (p && !form.paths.includes(p)) { form.paths.push(p); changed(); }
  render();
}

// pick takes a suggestion: a folder opens it in the field, a file becomes a chip.
function pick(entry) {
  if (!entry.dir) { addPath(entry.path); return; }
  form.draft = entry.path;
  browse();
  render();
}

function pathKey(ev) {
  const t = form.tree;
  const n = t.open ? t.entries.length : 0;
  if ((ev.key === 'ArrowDown' || ev.key === 'ArrowUp') && n) {
    ev.preventDefault();
    t.active = ev.key === 'ArrowDown' ? (t.active + 1) % n : (t.active <= 0 ? n : t.active) - 1;
    render();
  } else if (ev.key === 'Enter') {
    ev.preventDefault();
    if (n && t.active >= 0) pick(t.entries[t.active]); else addPath(form.draft);
  } else if (ev.key === 'Escape') { closeTree(); render(); }
}

function pathsField() {
  const t = form.tree;
  const open = t.open && t.entries.length > 0;
  const input = el('input', { id: 'nt-paths', type: 'text', role: 'combobox', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false',
    placeholder: 'internal/gate/', value: form.draft, 'aria-autocomplete': 'list', 'aria-controls': 'nt-paths-list', 'aria-expanded': String(open),
    ...(open && t.active >= 0 ? { 'aria-activedescendant': 'nt-path-' + t.active } : {}),
    onfocus: () => { if (form.tree.key !== form.project + '\n' + form.draft) browse(); },
    oninput: (ev) => { form.draft = ev.target.value; if (form.draft.endsWith(',')) addPath(form.draft); else browse(); },
    onkeydown: pathKey });
  const node = field('paths', 'Allowed paths', input);
  const add = el('button', { type: 'button', id: 'nt-paths-add', onclick: () => addPath(form.draft) }, 'Add');
  const row = el('div', { class: 'nt-pathrow' });
  input.replaceWith(row);
  row.append(input, add);
  const list = el('ul', { id: 'nt-paths-list', class: 'nt-tree', role: 'listbox', 'aria-label': 'Repo tree', hidden: !open },
    open ? t.entries.map((e, i) => el('li', { id: 'nt-path-' + i, role: 'option', 'data-path': e.path, 'aria-selected': String(i === t.active), onclick: () => pick(e) },
      el('span', { class: 'nt-tree-path' }, e.path), el('span', { class: 'nt-tree-kind' }, e.dir ? 'folder · ' + e.files + (e.files === 1 ? ' file' : ' files') : 'file'))) : []);
  node.append(list, el('small', { id: 'nt-paths-note', class: 'muted' }, t.note || 'Type to browse the repo tree; ↑↓ and Enter pick, a folder ends in /. Globs (*, **) work. At most 20.'),
    chips('Allowed paths', form.paths, (p) => { form.paths = form.paths.filter((x) => x !== p); }));
  return node;
}

// checkPanel shows the intake check of the current input.
function checkPanel() {
  const c = form.check;
  const findings = findingsOf(c.warnings);
  const item = (w, cls, mark) => el('li', { class: 'nt-w ' + cls, 'data-code': w.code }, el('b', { 'aria-hidden': 'true' }, mark),
    el('span', {}, el('code', {}, w.code), ' ', w.message));
  const notes = c.warnings.filter((w) => NOTICES.includes(w.code)).map((w) => el('p', { class: 'nt-note' }, w.message));
  const body = {
    [IDLE]: () => [el('p', { class: 'muted' }, 'Choose a project and write the task; intake checks it as you type.')],
    [OK]: () => [el('p', { class: 'nt-ok' }, el('b', { 'aria-hidden': 'true' }, '✓'), ' Intake accepts this task.'),
      // a rerouted task queues with its findings
      findings.length ? el('ul', {}, findings.map((w) => item(w, 'warn', '⚠'))) : null],
    [WARN]: () => [el('ul', {}, findings.map((w) => item(w, 'warn', '⚠')))],
    [STRICT]: () => [el('ul', {}, findings.map((w) => item(w, 'bad', '✕'))),
      el('p', { class: 'muted' }, c.weak
        ? 'The task is not ready for the weak worker kind ' + c.weak + '; fix the findings or split the task.'
        : 'Project ' + form.project + ' refuses thin tasks (intake.strict); fix the findings to queue.')],
    [REFUSED]: () => [el('p', { class: 'field-err' }, c.msg || 'Intake refuses this request; fix the marked field.')],
    [FAILED]: () => [el('p', { class: 'field-err' }, 'The intake check failed: ' + c.msg + '. Queue stays closed until it answers.')],
  }[c.state]();
  return el('aside', { id: 'nt-check', class: 'nt-check', 'data-state': c.state, 'data-pending': String(c.pending), 'aria-label': 'Intake check' },
    el('h3', {}, 'Intake check' + (c.state === STRICT ? ' · strict' : '') + (c.pending ? ' · checking…' : '')), ...body, ...notes);
}

function actions() {
  const n = findingsOf(form.check.warnings).length;
  const asking = form.check.state === WARN;
  const confirm = asking ? el('label', { id: 'nt-confirm-label', class: 'nt-confirm' },
    el('input', { type: 'checkbox', id: 'nt-confirm', checked: form.confirm, onchange: (ev) => { form.confirm = ev.target.checked; render(); } }),
    'Queue it with ' + (n === 1 ? 'this warning' : 'these ' + n + ' warnings')) : null;
  const label = asking && form.confirm ? 'Queue with ' + n + (n === 1 ? ' warning' : ' warnings') : 'Queue task';
  const refusal = form.errors.form ? el('p', { class: 'field-err', 'data-field': 'form', role: 'alert' }, form.errors.form) : null;
  return el('div', { class: 'nt-acts' }, refusal, confirm,
    el('button', { type: 'submit', class: 'send' + (asking ? ' warn' : ''), 'data-act': true, disabled: !queueable() }, label));
}

// renderNewTask is the form view.
export function renderNewTask() {
  liveRegion();
  const info = infoOf(form.project);
  const project = select('project', form.project, [['', 'Choose a project'], ...(snap.projects || []).map((p) => [p, p])], (v) => {
    const next = infoOf(v);
    form.project = v;
    if (!(next.models || []).includes(form.model)) form.model = '';
    if (!(next.lanes || []).includes(form.lane)) form.lane = '';
    form.derivedLane = '';
    closeTree();
    form.tree = blank().tree;
  });
  const model = select('model', form.model, [['', 'Project default'], ...(info.models || []).map((m) => [m, m])], (v) => { form.model = v; });
  const priority = select('priority', form.priority, PRIORITIES.map((p) => [p, p]), (v) => { form.priority = v; });
  const shapes = el('fieldset', { class: 'nt-shapes' }, el('legend', {}, 'Shape'),
    SHAPES.map(([value, , label]) => el('label', { class: 'nt-shape' },
      el('input', { type: 'radio', id: 'nt-shape-' + value, name: 'shape', value, checked: form.shape === value, onchange: () => { form.shape = value; changed(); render(); } }), label)));
  const live = document.getElementById('newtask');
  const inPlace = Boolean(area && live && live.contains(area));
  const text = inPlace ? el('textarea', { name: 'text', rows: '7' }) : textArea();
  const lanes = info.lanes || [];
  const lane = lanes.length ? field('lane', 'Lane', select('lane', form.lane,
    [['', 'From the paths' + (form.derivedLane ? ' (' + form.derivedLane + ')' : '')], ...lanes.map((l) => [l, l])], (v) => { form.lane = v; }),
  'fanind derives the lane from the allowed paths unless you pick one.') : null;
  const fresh = el('form', { id: 'newtask', class: 'card newtask nt-form', novalidate: true, onsubmit: submit },
    el('div', { class: 'nt-row' }, field('project', 'Project', project), field('model', 'Model', model), field('priority', 'Priority', priority)),
    shapes, field('text', 'Task', text, form.text.length + ' characters'), checkPanel(), pathsField(), lane, afterField(), actions());
  if (inPlace) graft(live, fresh, textArea(), text);
  return [el('h2', { class: 'now-h' }, 'New task'), inPlace ? live : fresh];
}

// textArea is the one task textarea; a repaint keeps it in place, so undo, a resize, the scroll and an IME composition last.
function textArea() {
  area = area || el('textarea', { name: 'text', rows: '7', oninput: (ev) => { form.text = ev.target.value; changed(); render(); } });
  if (area.value !== form.text) area.value = form.text;
  return area;
}

// graft repaints live from fresh but never detaches keep: stand marks keep's place in fresh and lends it its attributes.
function graft(live, fresh, keep, stand) {
  syncAttrs(live, fresh);
  if (live === keep) return;
  const holds = (n, x) => n === x || n.contains(x);
  const mine = [...live.childNodes].find((n) => holds(n, keep));
  const kids = [...fresh.childNodes];
  const at = kids.findIndex((n) => holds(n, stand));
  for (const n of [...live.childNodes]) if (n !== mine) n.remove();
  mine.before(...kids.slice(0, at));
  mine.after(...kids.slice(at + 1));
  graft(mine, kids[at], keep, stand);
}

// syncAttrs gives live the attributes of fresh; the inline style stays, it holds a hand resize.
function syncAttrs(live, fresh) {
  for (const a of [...live.attributes]) if (a.name !== 'style' && !fresh.hasAttribute(a.name)) live.removeAttribute(a.name);
  for (const a of fresh.attributes) if (a.name !== 'style') live.setAttribute(a.name, a.value);
}
