'use strict';

const API = '/api/v1';
const LOGIN_PATH = '/auth/login';
const LOGOUT_PATH = '/auth/logout';
// PENDING_KEY holds a command a 401 interrupted (never a token); it is replayed once after sign-in.
const PENDING_KEY = 'fanin-pending-command';
const SIGNIN_KEY = 'fanin-signin-at';
const PENDING_MAX_AGE_MS = 10 * 60 * 1000;
// SIGNIN_LOOP_MS stops a sign-in that comes back still refused from redirecting again at once.
const SIGNIN_LOOP_MS = 30 * 1000;
const REFRESH_DELAY_MS = 200;
const VIEWS = ['inbox', 'board', 'pipeline', 'hosts'];
// TASK_ROUTES are the hash prefixes of a task page; notifications use the second (internal/notify taskPath).
const TASK_ROUTES = ['task/', '/task/'];

let snap = null;
let refreshTimer = null;
let taskStream = null;
// who is the last GET /whoami answer: {user, oidc, session, proxy_user}, null until asked.
let who = null;

const main = document.getElementById('main');

// el builds an element; children are text or nodes, never HTML.
// setStyle applies 'a:b;c:d' through the CSSOM; the policy forbids inline style attributes.
function setStyle(node, css) {
  for (const decl of css.split(';')) {
    const i = decl.indexOf(':');
    if (i > 0) node.style.setProperty(decl.slice(0, i).trim(), decl.slice(i + 1).trim());
  }
}

function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === 'class') node.className = v;
    else if (k === 'style') setStyle(node, v);
    else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
    else if (v === true) node.setAttribute(k, '');
    else if (v !== false && v != null) node.setAttribute(k, v);
  }
  for (const c of children.flat()) {
    if (c != null && c !== false) node.append(c.nodeType ? c : String(c));
  }
  return node;
}

// noticeKind is 'snapshot' for a read error that the next good read clears, 'command' for one that stays until dismissed.
let noticeKind = '';

function notice(msg, kind) {
  const n = document.getElementById('notice');
  noticeKind = msg ? (kind || 'snapshot') : '';
  n.replaceChildren(msg || '');
  if (msg && noticeKind === 'command') {
    n.append(' ', el('button', { type: 'button', class: 'dismiss', onclick: () => notice('') }, 'Dismiss'));
  }
  n.hidden = !msg;
}

// answerErrors holds the refusal of each question's answer, shown at the question until dismissed.
const answerErrors = new Map();

// newestQuestion is the task's open question the API accepts an answer for (SCENARIOS OA-31).
function newestQuestion(taskId) {
  let newest = null;
  for (const q of snap.questions) {
    if (q.task_id === taskId && (!newest || Date.parse(q.asked_at) >= Date.parse(newest.asked_at))) newest = q;
  }
  return newest;
}

// questionNote is the text under a question: the server's refusal of its answer, or that a newer question took over.
function questionNote(q) {
  const notes = [];
  const err = answerErrors.get(q.id);
  if (err) {
    notes.push(el('p', { class: 'qerr', role: 'alert' }, 'Not done: ' + err + ' ',
      el('button', { type: 'button', class: 'dismiss', onclick: () => { answerErrors.delete(q.id); render(); } }, 'Dismiss')));
  }
  return notes;
}

// superseded reports whether a newer open question of the task takes the answer instead of q.
function superseded(q) {
  const newest = newestQuestion(q.task_id);
  return newest !== null && newest.id !== q.id;
}

// supersededNote replaces the answer controls of a question that is not the task's newest open one.
function supersededNote() {
  return el('p', { class: 'muted superseded' }, 'Superseded: a newer question of this task waits. Answer that one; this closes with it.');
}

// loadWho asks the daemon who this tab is signed in as; a failed read leaves who as it was.
async function loadWho(force) {
  if (who !== null && !force) return who;
  try {
    const resp = await fetch(API + '/whoami');
    if (resp.ok) who = await resp.json();
  } catch (e) { /* asked again next time */ }
  showWho();
  return who;
}

// showWho puts the signed-in user and the sign-out button in the header.
function showWho() {
  const name = document.getElementById('who');
  const out = document.getElementById('signout');
  name.textContent = who && who.user ? who.user : '';
  name.hidden = !(who && who.user);
  out.hidden = !(who && who.session);
}

function storeLocal(key, value) {
  try { sessionStorage.setItem(key, value); } catch (e) { /* storage blocked */ }
}

function takeLocal(key) {
  try {
    const v = sessionStorage.getItem(key);
    sessionStorage.removeItem(key);
    return v;
  } catch (e) { return null; }
}

// signIn sends the browser to the provider and back to this exact route; pending, when given, is repeated once back.
// It reports false when sign-in is not configured or a sign-in just came back refused.
function signIn(pending) {
  if (!who || !who.oidc) return false;
  const last = Number(takeLocal(SIGNIN_KEY)) || 0;
  if (Date.now() - last < SIGNIN_LOOP_MS) {
    notice('Signed in, but the daemon still refuses this browser. Check that cookies are allowed for this site, then reload.');
    return true;
  }
  if (pending) storeLocal(PENDING_KEY, JSON.stringify({ ...pending, at: Date.now() }));
  storeLocal(SIGNIN_KEY, String(Date.now()));
  location.assign(LOGIN_PATH + '?return=' + encodeURIComponent(location.pathname + location.search + location.hash));
  return true;
}

// needSignIn handles a 401 on a read: sign in when the daemon offers it, else say what to do.
async function needSignIn() {
  await loadWho(true);
  if (signIn(null)) return;
  notice('Not signed in, and this daemon has no sign-in configured. Add an oidc block to fanin.yaml (docs/user/operation.md).');
}

// replayPending repeats the command a 401 interrupted before sign-in, once and only when it is recent.
async function replayPending() {
  let p = null;
  try { p = JSON.parse(takeLocal(PENDING_KEY)); } catch (e) { return; }
  if (!p || Date.now() - p.at > PENDING_MAX_AGE_MS) return;
  await post(p.path, p.body, p.errorKey);
}

async function signOut() {
  try { await fetch(LOGOUT_PATH, { method: 'POST' }); } catch (e) { /* reload shows the state */ }
  location.reload();
}

// post calls a command endpoint exactly like the CLI client; a failure is shown, never swallowed.
async function post(path, body, errorKey) {
  const fail = (msg, kind) => {
    if (errorKey) { answerErrors.set(errorKey, msg); render(); } else notice(msg, kind || 'command');
  };
  const init = { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) };
  let resp;
  try {
    resp = await fetch(API + path, init);
  } catch (e) {
    fail('The daemon is unreachable: ' + e.message + '. Check that fanind runs, then retry.');
    return false;
  }
  if (resp.ok) { notice(''); answerErrors.delete(errorKey); await refresh(); return true; }
  if (resp.status === 401) {
    await loadWho(true);
    if (signIn({ path, body: body || {}, errorKey })) return false;
  }
  let msg = resp.status + ' ' + resp.statusText;
  let code = '';
  try { ({ code, message: msg } = (await resp.json()).error); } catch (e) { /* keep the status line */ }
  fail(errorKey ? msg : 'Not done: ' + msg);
  if (code === 'stale') await refresh();
  return false;
}

// answer sends the question and task revision the card shows, so the daemon refuses it once they are stale.
function answer(q, text) {
  return post('/tasks/' + encodeURIComponent(q.task_id) + '/answer',
    { answer: text, question_id: q.id, revision: q.task_revision }, q.id);
}

async function refresh() {
  try {
    const resp = await fetch(API + '/snapshot');
    if (resp.status === 401) { await needSignIn(); return; }
    if (!resp.ok) throw new Error(resp.status + ' ' + resp.statusText);
    snap = await resp.json();
    if (noticeKind === 'snapshot') notice('');
    const open = new Set(snap.questions.map((q) => q.id));
    for (const [id, msg] of answerErrors) {
      if (open.has(id)) continue;
      answerErrors.delete(id);
      notice('Not done: ' + msg, 'command');
    }
  } catch (e) {
    notice('Cannot read the snapshot: ' + e.message + '. The view shows the last data.');
    return;
  }
  render();
}

function scheduleRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(refresh, REFRESH_DELAY_MS);
}

function connect(after) {
  const live = document.getElementById('live');
  const es = new EventSource(API + '/events?after=' + after);
  es.onopen = () => { live.textContent = 'live'; live.classList.add('on'); };
  es.onerror = () => {
    live.textContent = 'reconnecting';
    live.classList.remove('on');
    // A refused stream (401) is not retried by the browser; reading the snapshot leads to sign-in.
    if (es.readyState === EventSource.CLOSED) refresh();
  };
  es.onmessage = scheduleRefresh;
  // The server names each SSE event after its type; listen to every one.
  for (const type of EVENT_TYPES) es.addEventListener(type, scheduleRefresh);
}

const EVENT_TYPES = [
  'task_created', 'task_state', 'run_started', 'run_state', 'progress', 'token_usage', 'result_reported',
  'gate_verdict', 'question_asked', 'question_answered', 'permission_approved', 'hold_set', 'hold_lifted', 'hook_started',
  'hook_finished', 'hook_failed', 'worker_nudged', 'pr_opened', 'merged', 'merge_held', 'owner_go',
  'project_paused', 'project_resumed', 'pause_consumed', 'notified', 'notify_failed', 'task_cancelled',
  'task_resumed', 'task_released', 'task_prioritized', 'worker_decided', 'decision_reviewed', 'task_expedited', 'gate_retried', 'task_marked_done', 'review_posted', 'review_result', 'review_finding', 'review_failed',
  'review_timed_out', 'reconciled', 'reconcile_loop', 'suspect_test', 'suspect_wait', 'worker_stopped', 'late_result',
  'event_quarantined',
  'pick_fallback', 'auto_answered', 'config_reloaded',
];

// defaultView is the pipeline on a phone, the inbox elsewhere.
function defaultView() {
  return window.matchMedia(PHONE_QUERY).matches ? 'pipeline' : 'inbox';
}

function route() {
  const h = location.hash.replace(/^#/, '');
  for (const prefix of TASK_ROUTES) {
    if (h.startsWith(prefix)) return { view: 'task', id: decodeURIComponent(h.slice(prefix.length)) };
  }
  return { view: VIEWS.includes(h) ? h : defaultView() };
}

function taskLink(id, title) {
  return el('a', { href: '#task/' + encodeURIComponent(id) }, title || id);
}

function when(iso) {
  return iso ? new Date(iso).toLocaleString() : '';
}

// inboxDrafts reads the half-typed free-text answers of the inbox by question id, and which field has focus.
function inboxDrafts() {
  const drafts = { text: new Map(), focus: '' };
  for (const input of main.querySelectorAll('input[name=text][data-qid]')) {
    if (input.value) drafts.text.set(input.dataset.qid, input.value);
    if (input === document.activeElement) drafts.focus = input.dataset.qid;
  }
  return drafts;
}

function restoreDrafts(drafts) {
  for (const input of main.querySelectorAll('input[name=text][data-qid]')) {
    if (drafts.text.has(input.dataset.qid)) input.value = drafts.text.get(input.dataset.qid);
    if (input.dataset.qid === drafts.focus) input.focus();
  }
}

function render() {
  if (!snap) return;
  const r = route();
  for (const a of document.querySelectorAll('nav a')) {
    a.classList.toggle('active', a.dataset.view === r.view);
    if (a.dataset.view === r.view) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  }
  for (const badge of document.querySelectorAll('.inbox-count')) {
    badge.textContent = snap.questions.length;
    badge.hidden = snap.questions.length === 0;
  }
  if (taskStream && r.view !== 'task') { taskStream.close(); taskStream = null; }
  main.classList.toggle('wide', r.view === 'pipeline');
  const views = { inbox: renderInbox, board: renderBoard, pipeline: renderPipeline, hosts: renderHosts, task: renderTask };
  const drafts = inboxDrafts();
  main.replaceChildren(...views[r.view](r));
  restoreDrafts(drafts);
  renderDrawer();
  renderNeeds();
}

function renderInbox() {
  const needs = reviewQueue(snap).length;
  if (needs === 0) return [el('p', { class: 'muted' }, 'Nothing waits for you.')];
  if (snap.questions.length === 0) {
    return [el('p', { class: 'muted' }, 'No question waits, but ' + needs + ' item' + (needs === 1 ? '' : 's') + ' need you. Open Needs you to go through them.')];
  }
  return snap.questions.map((q) => {
    if (superseded(q)) {
      return el('section', { class: 'card' },
        el('div', { class: 'row' }, el('strong', {}, q.project), taskLink(q.task_id), el('span', { class: 'muted' }, when(q.asked_at))),
        el('pre', {}, q.question), supersededNote());
    }
    const opts = q.options.map((o, i) => el('button', {
      class: i + 1 === q.recommended ? 'recommended' : '',
      onclick: (ev) => { ev.target.closest('.card').querySelectorAll('button').forEach((b) => { b.disabled = true; });
        answer(q, String(i + 1)).then((ok) => { if (!ok) render(); }); },
    }, (i + 1) + ') ' + o.label + (i + 1 === q.recommended ? ' (recommended)' : ''),
    o.description ? el('small', {}, o.description) : null));
    const free = q.allow_text ? el('form', {
      class: 'free',
      onsubmit: (ev) => {
        ev.preventDefault();
        const text = ev.target.elements.text.value.trim();
        if (text) answer(q, text);
      },
    }, el('input', { name: 'text', 'data-qid': q.id, placeholder: 'Free-text answer', 'aria-label': 'Free-text answer' }),
    el('button', { type: 'submit' }, 'Send')) : null;
    return el('section', { class: 'card' },
      el('div', { class: 'row' }, el('strong', {}, q.project), taskLink(q.task_id), el('span', { class: 'muted' }, when(q.asked_at))),
      el('pre', {}, q.question), el('div', { class: 'options' }, opts), free, ...questionNote(q));
  });
}

function taskList(tasks, extra) {
  if (tasks.length === 0) return el('p', { class: 'muted' }, 'none');
  return el('ul', { class: 'plain' }, tasks.map((t) => el('li', { class: 'row' },
    taskLink(t.id, t.title || t.id), el('span', { class: 'muted' }, t.state),
    t.priority ? el('strong', {}, t.priority) : null, extra ? extra(t) : null)));
}

function readyList(ready) {
  if (ready.length === 0) return el('p', { class: 'muted' }, 'none');
  return el('ul', { class: 'plain' }, ready.map((r) => el('li', { class: 'row' },
    el('strong', {}, '#' + r.pr), taskLink(r.id, r.title || r.id), el('span', { class: 'muted' }, r.verdict))));
}

// decisionList shows the project's worker decisions with their state; an open one can be confirmed or overturned.
function decisionList(project) {
  const ds = (snap.worker_decisions || []).filter((d) => d.project === project);
  if (ds.length === 0) return el('p', { class: 'muted' }, 'none');
  return el('ul', { class: 'plain' }, ds.map((d) => {
    const chosen = d.options[d.chosen - 1];
    const id = encodeURIComponent(d.id);
    const review = d.state !== 'open' ? null : el('form', {
      class: 'free',
      onsubmit: (ev) => {
        ev.preventDefault();
        const text = ev.target.elements.text.value.trim();
        if (text) post('/decisions/' + id + '/overturn', { text });
      },
    }, el('button', { type: 'button', onclick: () => post('/decisions/' + id + '/confirm') }, 'Confirm'),
    el('input', { name: 'text', placeholder: 'Correction', 'aria-label': 'Correction for ' + d.id }),
    el('button', { type: 'submit' }, 'Overturn'));
    return el('li', {}, el('div', { class: 'row' }, taskLink(d.task_id), el('strong', {}, d.state),
      el('span', { class: 'muted' }, when(d.decided_at))),
    el('pre', {}, d.question + ' -> ' + (chosen ? chosen.label : '?') + ' (' + d.why + ')'),
    d.text ? el('p', { class: 'muted' }, 'Correction: ' + d.text) : null,
    d.follow_up ? el('p', { class: 'muted' }, 'Follow-up: ', taskLink(d.follow_up)) : null, review);
  }));
}

function renderBoard() {
  return snap.board.map((b) => {
    const holds = b.holds.length === 0 ? el('p', { class: 'muted' }, 'none') : el('ul', { class: 'plain' },
      b.holds.map((h) => el('li', { class: 'row warn-text' },
        el('strong', {}, h.kind + ' hold'), h.reason, h.fix_task ? el('span', {}, 'fix: ', taskLink(h.fix_task)) : null,
        el('button', { onclick: () => post('/holds/' + encodeURIComponent(h.id) + '/lift') }, 'Lift'))));
    return el('section', { class: 'card' }, el('h2', {}, b.project),
      el('h3', {}, 'Done (' + b.done.count + ')'), taskList(b.done.newest),
      el('h3', {}, 'Next'), taskList(b.next, (t) => (t.blocked ? el('span', { class: 'muted' }, t.reason || 'blocked') : null)),
      el('h3', {}, 'Waiting on you'), taskList(b.waiting),
      el('h3', {}, 'Ready for go (' + b.ready.length + ')'), readyList(b.ready),
      el('h3', {}, 'CI and merge holds'), holds,
      el('h3', {}, 'Decisions'), taskList(b.decisions),
      el('h3', {}, 'Worker decisions'), decisionList(b.project));
  });
}

function workerRow(w) {
  return el('li', { class: 'row' }, el('strong', {}, w.agent), w.project, el('span', { class: 'muted' }, w.status),
    w.waiting_owner ? el('span', { class: 'warn-text' }, 'waiting on you') : null,
    w.task_id ? taskLink(w.task_id) : null);
}

// hostLoad shows used of capacity slots; a host without slots never divides by zero, an overfull one is marked.
function hostLoad(h) {
  const cap = h.capacity || 0;
  const used = h.used || 0;
  const pct = cap > 0 ? Math.min(100, Math.round(used / cap * 100)) : 0;
  const bar = el('div', { class: 'meter' + (cap > 0 && used >= cap ? ' full' : ''), role: 'meter', 'aria-valuemin': '0',
    'aria-valuemax': String(cap), 'aria-valuenow': String(used), 'aria-label': 'slots in use' });
  bar.append(el('span', { style: 'width:' + pct + '%' }));
  const projects = h.projects || [];
  return [el('div', { class: 'row' }, el('strong', {}, String(used)),
    el('span', { class: 'muted' }, cap > 0 ? 'of ' + cap + ' slots in use' : 'no slots: no project runs here'),
    used > cap ? el('span', { class: 'warn-text' }, 'over capacity') : null), bar,
  el('p', { class: 'muted' }, projects.length ? 'Projects: ' + projects.join(', ') : 'No projects')];
}

function renderHosts() {
  if (snap.hosts.length === 0) return [el('p', { class: 'muted' }, 'No host data: the daemon runs without a fleet view.')];
  return snap.hosts.map((h) => {
    if (!h.reachable) {
      return el('section', { class: 'card warn' }, el('div', { class: 'row' }, el('h2', {}, h.name), el('span', { class: 'warn-text' }, 'stale')),
        el('p', { class: 'warn-text' }, 'Warning: ' + (h.warning || 'not reachable')),
        el('p', { class: 'muted' }, 'Last seen: ' + (h.last_seen ? when(h.last_seen) : 'never')), hostLoad(h));
    }
    const group = (title, ws) => [el('h3', {}, title),
      ws.length ? el('ul', { class: 'plain' }, ws.map(workerRow)) : el('p', { class: 'muted' }, 'none')];
    return el('section', { class: 'card' }, el('h2', {}, h.name), hostLoad(h),
      group('Managed workers', h.workers.filter((w) => w.kind === 'managed')),
      group('Owner sessions', h.workers.filter((w) => w.kind === 'owner')));
  });
}

function renderTask(r) {
  const t = snap.tasks.find((x) => x.id === r.id);
  if (!t) return [el('p', { class: 'muted' }, 'Task ' + r.id + ' is not open. It is done, or the id is wrong.')];
  const runs = snap.runs.filter((x) => x.task_id === t.id);
  const history = el('ul', { class: 'plain', id: 'task-events' });
  watchTask(t.id, history);
  const q = newestQuestion(t.id);
  return [el('section', { class: 'card' }, el('h2', {}, t.title || t.id),
    el('div', { class: 'row' }, el('strong', {}, t.project), el('span', { class: 'muted' }, t.id + ' · ' + t.shape + ' · ' + t.state)),
    el('pre', {}, t.prompt)),
  q ? el('p', {}, 'An open question waits in the ', el('a', { href: '#inbox' }, 'inbox'), '.') : null,
  el('h3', {}, 'Runs'),
  runs.length ? el('ul', { class: 'plain' }, runs.map((x) => el('li', { class: 'row' },
    'run ' + x.number, el('span', { class: 'muted' }, x.state), x.branch, x.result && x.result.pr ? 'PR #' + x.result.pr : null)))
    : el('p', { class: 'muted' }, 'none'),
  el('h3', {}, 'Events'), history].filter(Boolean);
}

// watchTask lists the task's events from the whole log and follows new ones.
function watchTask(id, list) {
  if (taskStream) taskStream.close();
  taskStream = new EventSource(API + '/events?after=0');
  const add = (ev) => {
    const e = JSON.parse(ev.data);
    if (e.task_id !== id) return;
    list.append(el('li', { class: 'row' }, el('span', { class: 'muted' }, when(e.at)), e.type, e.detail));
  };
  for (const type of EVENT_TYPES) taskStream.addEventListener(type, add);
}

window.addEventListener('hashchange', render);
document.getElementById('signout').addEventListener('click', signOut);
loadWho();
refresh().then(async () => {
  if (!snap) return;
  connect(snap.last_seq);
  await replayPending();
});

async function showBuildID() {
  try {
    const resp = await fetch(API + '/health');
    if (!resp.ok) return;
    const h = await resp.json();
    document.getElementById('build-id').textContent = 'build ' + h.version + ' ' + h.commit;
  } catch (e) { /* the footer stays empty */ }
}
showBuildID();
