import { Pipeline, indexSnapshot } from './pipeline.js';
import { renderPipeline } from './pipeline-view.js';
import { pipePhone, pipeSplit } from './pipeline-phone.js';
import { renderDrawer } from './pipeline-drawer.js';
import { renderNeeds, reviewDispose, reviewView } from './pipeline-review.js';
import { nowView, renderSplit } from './now.js';
import { MS_PER_SECOND, drafts, pruneDrafts, setDraft } from './confirm.js';
import { renderShell } from './shell.js';
import { taskPRChip } from './prchip.js';
import { actionAcceptAll, actionConfirmDecision, actionOverturn } from './actions.js';
import { renderTask, tpEntry, tpScroll, tpSettle } from './taskpage.js';
import { liveStream } from './livestream.js';
import { NO_PROJECTS, timeEl } from './times.js';
import { themeInit } from './theme.js';
import { renderHosts } from './hosts.js';
import { renderStats } from './stats.js';
import { renderNewTask } from './newtask.js';
import { renderVerify } from './verify.js';
import { renderFormal } from './formal.js';
import { renderQueue } from './queueview.js';
import { SPLASH_EVENT, createPainter, createSplash, realClock } from './splash.js';
import { place } from './keyed.js';

export const API = '/api/v1';
const LOGIN_PATH = '/auth/login';
const LOGOUT_PATH = '/auth/logout';
// PENDING_KEY holds a command a 401 interrupted (never a token); it is replayed once after sign-in.
const PENDING_KEY = 'fanin-pending-command';
const SIGNIN_KEY = 'fanin-signin-at';
const PENDING_MAX_AGE_MS = 10 * 60 * 1000;
// SIGNIN_LOOP_MS stops a sign-in that comes back still refused from redirecting again at once.
const SIGNIN_LOOP_MS = 30 * 1000;
const REFRESH_DELAY_MS = 200;
const VIEWS = ['now', 'projects', 'pipeline', 'queue', 'decisions', 'stats', 'hosts', 'needs', 'new'];
// REDIRECTS are the retired views and where their bookmarks land.
const REDIRECTS = ['inbox', 'board'];
// ROUTE_ECHO_MAX cuts an unknown route to the length the hint repeats.
const ROUTE_ECHO_MAX = 40;
// TASK_ROUTES are the hash prefixes of a task page; notifications use the second (internal/notify taskPath).
const TASK_ROUTES = ['task/', '/task/'];
// VERIFY_ROUTE is the hash prefix of the verify views: verify/<project> and verify/<project>/<feature>.
const VERIFY_ROUTE = 'verify/';
// FORMAL_ROUTE and FORMAL_RUN_ROUTE are the hash prefixes of the formal views: formal/<project> and formal-run/<run>.
const FORMAL_ROUTE = 'formal/';
const FORMAL_RUN_ROUTE = 'formal-run/';
// RETRY_MS is the backoff of a failed snapshot read and of a closed event stream; the last step repeats.
export const RETRY_MS = [1000, 2000, 5000, 10000];
// STALE_MS is how long the view may go without data, with the stream down or the read failing, before actions wait.
const STALE_MS = 60 * 1000;
const FRESH_TICK_MS = 1000;
// DRAIN_NOTICE is api.DrainNotice, the line fanin drain prints too.
const DRAIN_NOTICE = 'Draining: no new runs. Gates and merges continue.';
const DONE_MS = 4000;
const SECONDS_PER_MINUTE = 60;
const SECONDS_PER_HOUR = 3600;
// VIEW_TITLE names each view in the document title; a task page uses the task's title.
const VIEW_TITLE = { now: 'Now', projects: 'Projects', pipeline: 'Pipeline', queue: 'Queue', decisions: 'Decisions', stats: 'Stats', hosts: 'Hosts', needs: 'Needs you', new: 'New task', verify: 'Verify', formal: 'Formal' };
const APP_TITLE = 'fanin';
const REDUCED_MOTION = '(prefers-reduced-motion: reduce)';
// DONE_TEXT is the brief confirmation of a command, by the last segment of its path.
const DONE_TEXT = {
  tasks: 'Task queued', answer: 'Answer sent', go: 'Go asked: approve it', resume: 'Resumed', cancel: 'Cancel asked: approve it', release: 'Wait dropped',
  approve: 'Approved', deny: 'Denied', session: 'Approvals unlocked',
  pause: 'Project paused', lift: 'Hold lifted', confirm: 'Decision confirmed', overturn: 'Decision overturned',
};

export let snap = null;

const indexes = new WeakMap();

// snapIndex is the task-by-id and last-run-by-task maps of the current snapshot, built once per snapshot.
export function snapIndex() {
  if (!indexes.has(snap)) indexes.set(snap, indexSnapshot(snap));
  return indexes.get(snap);
}
// snapShown is the serialized snapshot the view was last painted from; an identical read repaints nothing.
let snapShown = '';
// snapTag is the ETag of that snapshot; the next read asks If-None-Match with it.
let snapTag = '';
let refreshTimer = null;
// who is the last GET /whoami answer: {user, oidc, session, proxy_user}, null until asked.
let who = null;

export const main = document.getElementById('main');

// el builds an element; children are text or nodes, never HTML.
// setStyle applies 'a:b;c:d' through the CSSOM; the policy forbids inline style attributes.
function setStyle(node, css) {
  for (const decl of css.split(';')) {
    const i = decl.indexOf(':');
    if (i > 0) node.style.setProperty(decl.slice(0, i).trim(), decl.slice(i + 1).trim());
  }
}

export function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === 'class') node.className = v;
    else if (k === 'style') setStyle(node, v);
    else if (k === 'value') node.value = v;
    else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
    else if (v === true) node.setAttribute(k, '');
    else if (v !== false && v != null) node.setAttribute(k, v);
  }
  for (const c of children.flat()) {
    if (c != null && c !== false) node.append(c.nodeType ? c : String(c));
  }
  return node;
}

// notice shows an action message: it stays until dismissed or the next action succeeds; '' clears it.
export function notice(msg) {
  const n = document.getElementById('notice');
  n.replaceChildren(msg || '');
  if (msg) n.append(' ', el('button', { type: 'button', class: 'dismiss', onclick: () => notice('') }, 'Dismiss'));
  n.hidden = !msg;
}

let doneTimer = 0;

// confirmed says briefly that an action went through.
export function confirmed(msg) {
  const n = document.getElementById('done');
  n.textContent = msg;
  n.hidden = false;
  clearTimeout(doneTimer);
  doneTimer = setTimeout(() => { n.hidden = true; }, DONE_MS);
}

// answerErrors holds the refusal of each question's answer as {msg, retry}, shown at the question until dismissed;
// retry sends the same answer again and is null for a refusal that sending again cannot change.
const answerErrors = new Map();

// openQuestions is every open question of the task, newest first; each takes its own answer (SCENARIOS OA-53).
export function openQuestions(taskId) {
  return snap.questions.filter((q) => q.task_id === taskId).sort((a, b) => Date.parse(b.asked_at) - Date.parse(a.asked_at));
}

// newestQuestion is the task's newest open question, the one its row and phone card show.
export function newestQuestion(taskId) {
  let newest = null;
  for (const q of snap.questions) {
    if (q.task_id === taskId && (!newest || Date.parse(q.asked_at) >= Date.parse(newest.asked_at))) newest = q;
  }
  return newest;
}

// questionNote is the text under a question: the server's refusal of its answer.
export function questionNote(q) {
  const notes = [];
  const err = answerErrors.get(q.id);
  if (err) {
    notes.push(el('p', { class: 'qerr', role: 'alert' }, 'Not done: ' + err.msg + ' ',
      err.retry ? el('button', { type: 'button', class: 'retry', onclick: err.retry }, 'Retry') : null,
      el('button', { type: 'button', class: 'dismiss', onclick: () => { answerErrors.delete(q.id); render(); } }, 'Dismiss')));
  }
  return notes;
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
export async function needSignIn() {
  await loadWho(true);
  if (signIn(null)) return;
  notice('Not signed in, and this daemon has no sign-in configured. Add an oidc block to fanin.yaml (docs/user/operation.md).');
}

// replayPending repeats the command a 401 interrupted before sign-in, once and only when it is recent.
async function replayPending() {
  let p = null;
  try { p = JSON.parse(takeLocal(PENDING_KEY)); } catch (e) { return; }
  if (!p || Date.now() - p.at > PENDING_MAX_AGE_MS) return;
  await post(p.path, p.body, p.errorKey, p.method ? { method: p.method } : {});
}

async function signOut() {
  try { await fetch(LOGOUT_PATH, { method: 'POST' }); } catch (e) { /* reload shows the state */ }
  location.reload();
}

// readError reads the daemon's error body {error: {code, message}}; a string error is its message, and a body that is
// not JSON or has no error falls back to the status line.
export async function readError(resp) {
  let msg = resp.status + ' ' + resp.statusText;
  let code = '';
  try {
    const e = (await resp.json()).error;
    if (typeof e === 'string' && e) msg = e;
    else if (e && typeof e === 'object') {
      if (typeof e.message === 'string' && e.message) msg = e.message;
      if (typeof e.code === 'string') code = e.code;
    }
  } catch (e) { /* keep the status line */ }
  return { code, msg };
}

// post calls a command endpoint exactly like the CLI client; a failure is shown, never swallowed. hooks.onOk gets the
// parsed answer; hooks.onFail({status, code, msg}) shows a refusal itself instead of the notice bar; hooks.method
// sends a PATCH instead of a POST; hooks.noSignIn hands a 401 to onFail instead of the sign-in (the confirm routes).
export async function post(path, body, errorKey, hooks = {}) {
  const fail = (msg, retryable, status = 0, code = '') => {
    if (hooks.onFail) hooks.onFail({ status, code, msg });
    else if (errorKey) {
      answerErrors.set(errorKey, { msg, retry: retryable ? () => post(path, body, errorKey) : null });
      render();
    } else notice(msg);
  };
  if (frozenReason) { fail(frozenReason, false); return false; }
  const method = hooks.method || 'POST';
  const init = { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) };
  let resp;
  try {
    resp = await fetch(API + path, init);
  } catch (e) {
    fail('The daemon is unreachable: ' + e.message + '. Check that fanind runs, then retry.', true);
    return false;
  }
  if (resp.ok) {
    notice('');
    answerErrors.delete(errorKey);
    const data = hooks.onOk ? await resp.json().catch(() => null) : null;
    confirmed(DONE_TEXT[path.split('/').pop()] || 'Done');
    await refresh();
    if (hooks.onOk) hooks.onOk(data);
    return true;
  }
  if (resp.status === 401 && !hooks.noSignIn) {
    await loadWho(true);
    if (signIn({ path, body: body || {}, errorKey, ...(hooks.method ? { method } : {}) })) return false;
  }
  const { code, msg } = await readError(resp);
  fail(errorKey || hooks.onFail ? msg : 'Not done: ' + msg, resp.status >= 500, resp.status, code);
  if (code === 'stale') await refresh();
  return false;
}

// Freshness: lastDataAt is the last good snapshot or stream open; the view is stale once data is missing for STALE_MS.
let loadFailures = 0;
let retryAt = 0;
let retryTimer = 0;
let lastDataAt = 0;
let loadNote = '';
let frozenReason = '';

export async function refresh() {
  clearTimeout(retryTimer);
  let next;
  try {
    const resp = await fetch(API + '/snapshot', snap !== null && snapTag ? { headers: { 'If-None-Match': snapTag } } : {});
    if (resp.status === 401) { await needSignIn(); return; }
    if (resp.status === 304 && snap !== null) {
      // Nothing changed since the last read: no render, but the data is fresh.
      loadFailures = 0;
      loadNote = '';
      lastDataAt = Date.now();
      if (!stream || streamBlind) openStream();
      paintFresh();
      return;
    }
    if (!resp.ok) throw new Error(resp.status + ' ' + resp.statusText);
    snapTag = resp.headers.get('ETag') || '';
    next = await resp.json();
  } catch (e) {
    loadFailed(e);
    return;
  }
  main.removeAttribute('aria-busy');
  const shown = JSON.stringify(next);
  const same = snap !== null && shown === snapShown;
  snap = next;
  snapShown = shown;
  loadFailures = 0;
  loadNote = '';
  lastDataAt = Date.now();
  if (!stream || streamBlind) openStream();
  if (live) live.listen(snap.stream);
  const open = new Set(snap.questions.map((q) => q.id));
  for (const [id, err] of answerErrors) {
    if (open.has(id)) continue;
    answerErrors.delete(id);
    notice('Not done: ' + err.msg);
  }
  pruneDrafts(new Set([...snap.questions.map((q) => q.id), ...(snap.worker_decisions || []).map((d) => 'decision-' + d.id)]));
  if (!same) render();
  paintFresh();
}

// loadFailed schedules the next try on the backoff and connects the event stream without waiting for a snapshot.
function loadFailed(e) {
  main.removeAttribute('aria-busy');
  const delay = RETRY_MS[Math.min(loadFailures, RETRY_MS.length - 1)];
  loadFailures++;
  retryAt = Date.now() + delay;
  retryTimer = setTimeout(refresh, delay);
  loadNote = 'Cannot read the snapshot: ' + e.message + '. The view shows the last state.';
  if (!stream) openStream();
  paintFresh();
}

// agoText is a duration as one unit, e.g. "8 s".
function agoText(ms) {
  const secs = Math.max(0, Math.floor(ms / MS_PER_SECOND));
  if (secs < SECONDS_PER_MINUTE) return secs + ' s';
  if (secs < SECONDS_PER_HOUR) return Math.floor(secs / SECONDS_PER_MINUTE) + ' min';
  return Math.floor(secs / SECONDS_PER_HOUR) + ' h';
}

// paintEmpty is the first-load state: no data to show, when the next try comes and a button to try now.
function paintEmpty() {
  let box = document.getElementById('firstload');
  if (!box) {
    box = el('section', { class: 'card', id: 'firstload' }, el('p', { id: 'firstload-text' }),
      el('p', { class: 'muted', id: 'firstload-detail' }),
      el('button', { type: 'button', onclick: () => refresh() }, 'Load now'));
    main.replaceChildren(box);
  }
  const left = Math.max(1, Math.ceil((retryAt - Date.now()) / MS_PER_SECOND));
  document.getElementById('firstload-text').textContent = 'fanind does not answer. Next try in ' + left + ' s.';
  document.getElementById('firstload-detail').textContent = loadNote.replace(/ The view shows the last state\.$/, '');
}

// setFrozen disables the action buttons with the reason while the view is stale, and enables them again after.
function setFrozen(reason) {
  frozenReason = reason;
  for (const b of document.querySelectorAll('[data-act]')) {
    if (reason && !b.disabled) {
      b.disabled = true;
      b.title = reason;
      b.dataset.frozen = '';
    } else if (!reason && b.dataset.frozen !== undefined) {
      b.disabled = false;
      b.removeAttribute('title');
      delete b.dataset.frozen;
    }
  }
}

// paintFresh shows the header mark, the load note, the stale band, the drain notice and the first-load state; it runs every second.
function paintFresh() {
  const now = Date.now();
  const live = document.getElementById('live');
  live.textContent = streamState + (lastDataAt ? ' · updated ' + agoText(now - lastDataAt) + ' ago' : '');
  live.classList.toggle('on', streamState === 'live');
  document.querySelector('header .brand').classList.toggle('reconnect', streamState !== 'live');
  const note = document.getElementById('loadnote');
  note.textContent = loadNote;
  note.hidden = !(snap && loadNote);
  const stale = snap !== null && (streamState !== 'live' || loadFailures > 0) && now - lastDataAt >= STALE_MS;
  const since = new Date(lastDataAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  const band = document.getElementById('band');
  band.textContent = stale ? 'State of ' + since + ', reconnecting' : '';
  band.hidden = !stale;
  setFrozen(stale ? 'State of ' + since + ': reconnecting. Actions wait for fresh data.' : '');
  const draining = Boolean(snap && snap.drain && snap.drain.draining);
  const drain = document.getElementById('drainnote');
  drain.textContent = draining ? DRAIN_NOTICE : '';
  drain.hidden = !draining;
  if (!snap && loadFailures > 0) paintEmpty();
}

function scheduleRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(refresh, REFRESH_DELAY_MS);
}

let stream = null;
// live wires the open stream to the snapshot's event lists and heartbeat (livestream.js).
let live = null;
// streamState is the header word: offline before the first open, then live or reconnecting.
let streamState = 'offline';
let streamFailures = 0;
let streamTimer = 0;
// streamBlind is true while the open stream started without a snapshot and so replays from the start of the log.
let streamBlind = false;

// openStream (re)opens the event stream from the snapshot's sequence; a closed stream is reopened on the backoff.
function openStream() {
  clearTimeout(streamTimer);
  if (stream) stream.close();
  if (live) live.stop();
  streamBlind = snap === null;
  const es = new EventSource(API + '/events?after=' + (snap ? snap.last_seq : 0));
  stream = es;
  es.onopen = () => {
    if (stream !== es) return;
    streamFailures = 0;
    streamState = 'live';
    lastDataAt = Date.now();
    paintFresh();
  };
  es.onerror = () => {
    if (stream !== es) return;
    streamState = 'reconnecting';
    paintFresh();
    // A refused stream (401, 5xx) is not retried by the browser: read the snapshot (it leads to sign-in) and reopen later.
    if (es.readyState === EventSource.CLOSED) {
      refresh();
      streamTimer = setTimeout(openStream, RETRY_MS[Math.min(streamFailures++, RETRY_MS.length - 1)]);
    }
  };
  es.onmessage = scheduleRefresh;
  // The snapshot names the event types that change it; app.js keeps no list of its own (UI-R28).
  live = liveStream(es, { after: afterMs, onRefresh: scheduleRefresh, onStale: streamStale });
  if (snap) live.listen(snap.stream);
}

// afterMs runs fn after ms and returns its cancel.
function afterMs(ms, fn) {
  const t = setTimeout(fn, ms);
  return () => clearTimeout(t);
}

// streamStale shows a stream whose heartbeats stopped as reconnecting and opens it again.
function streamStale() {
  streamState = 'reconnecting';
  paintFresh();
  openStream();
}

// resync reads the snapshot and reopens the stream when the tab comes back or the network does.
export function resync() {
  refresh();
  openStream();
}

// streamStatus sets the header word from a stream other than the main one (the task page's).
export function streamStatus(state) {
  streamState = state;
  if (state === 'live') lastDataAt = Date.now();
  paintFresh();
}

// defaultView is Now on a phone, the pipeline elsewhere.
export function defaultView() {
  return pipePhone() ? 'now' : 'pipeline';
}

// viewFor maps a hash to a view: the phone has Now and Projects, the desktop the pipeline; a retired or foreign name lands on the start page.
function viewFor(h) {
  h = viewPart(h);
  if (!VIEWS.includes(h)) return defaultView();
  if (pipePhone()) return h === 'pipeline' ? 'projects' : h;
  return h === 'now' || h === 'projects' ? 'pipeline' : h;
}

// viewPart is the view of a hash; #stats/<measure> is the Stats view with a drill-down.
const viewPart = (h) => {
  const path = h.split('?')[0];
  return path.startsWith('stats/') ? 'stats' : path;
};

// isKnownRoute is true for a view, a retired view or a task page.
const isKnownRoute = (h) => VIEWS.includes(viewPart(h)) || REDIRECTS.includes(h) || TASK_ROUTES.some((p) => h.startsWith(p)) || h.startsWith(VERIFY_ROUTE) || h.startsWith(FORMAL_ROUTE) || h.startsWith(FORMAL_RUN_ROUTE);

export function route() {
  const h = location.hash.replace(/^#/, '');
  for (const prefix of TASK_ROUTES) {
    if (h.startsWith(prefix)) return { view: 'task', id: decodeURIComponent(h.slice(prefix.length).split('?')[0]) };
  }
  if (h.startsWith(VERIFY_ROUTE)) {
    const [project, feature] = h.slice(VERIFY_ROUTE.length).split('/').map(decodeURIComponent);
    return { view: 'verify', project, feature };
  }
  if (h.startsWith(FORMAL_RUN_ROUTE)) return { view: 'formal', run: decodeURIComponent(h.slice(FORMAL_RUN_ROUTE.length)) };
  if (h.startsWith(FORMAL_ROUTE)) return { view: 'formal', project: decodeURIComponent(h.slice(FORMAL_ROUTE.length)) };
  return { view: viewFor(h) };
}

// pageTitle is the document title of the view on screen with the owner counter, e.g. "(8) Pipeline · fanin".
export function pageTitle(n) {
  const r = route();
  let name = VIEW_TITLE[r.view];
  if (r.view === 'task') {
    const t = snapIndex().taskById.get(r.id) || (tpEntry && tpEntry.id === r.id && tpEntry.detail && tpEntry.detail.task);
    name = (t && t.title) || r.id;
  }
  return (n ? '(' + n + ') ' : '') + name + ' · ' + APP_TITLE;
}

// focusKey describes a control so it can be found again after a repaint: its id, or its tag, classes and position.
export function focusKey(n) {
  if (!n || n === document.body || !n.tagName) return null;
  if (n.id) return { sel: '#' + CSS.escape(n.id), i: 0 };
  const sel = n.tagName.toLowerCase() + [...n.classList].map((c) => '.' + CSS.escape(c)).join('');
  return { sel, i: [...document.querySelectorAll(sel)].indexOf(n) };
}

// focusBack focuses the control of key when it is shown, else the main content; never a hidden control.
export function focusBack(key) {
  const n = key && document.querySelectorAll(key.sel)[Math.max(0, key.i)];
  (n && n.getClientRects().length ? n : main).focus({ preventScroll: true });
}

export function taskLink(id, title) {
  return el('a', { href: '#task/' + encodeURIComponent(id) }, title || id);
}

// renderHeld defers every repaint while a drag holds the page (holdRender); renderDeferred says one was asked for.
let renderHeld = false;
let renderDeferred = false;

// holdRender(true) defers repaints so a drag keeps its rows; holdRender(false) paints once if one was deferred.
export function holdRender(on) {
  renderHeld = on;
  if (!on && renderDeferred) { renderDeferred = false; render(); }
}

export function render() {
  if (!snap) return;
  if (renderHeld) { renderDeferred = true; return; }
  const h = location.hash.replace(/^#/, '');
  if (h && !isKnownRoute(h)) {
    notice('There is no page "' + h.slice(0, ROUTE_ECHO_MAX) + '". This is the start view.');
    location.replace('#' + defaultView());
    return;
  }
  if (REDIRECTS.includes(h)) { location.replace('#' + defaultView()); return; }
  const r = route();
  if (r.view !== 'needs') reviewDispose();
  const split = pipeSplit() && ['now', 'task'].includes(r.view);
  const tab = ['verify', 'formal'].includes(r.view) ? 'pipeline' : (r.view === 'needs' && pipePhone()) || split ? 'now' : r.view;
  for (const a of document.querySelectorAll('nav a')) {
    a.classList.toggle('active', a.dataset.view === tab);
    if (a.dataset.view === tab) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  }
  const newLink = document.getElementById('new-link');
  if (r.view === 'new') newLink.setAttribute('aria-current', 'page'); else newLink.removeAttribute('aria-current');
  main.classList.toggle('wide', ['pipeline', 'stats'].includes(r.view));
  main.classList.toggle('split-main', split);
  renderDecisionCount();
  for (const id of ['tab-hosts', 'nav-hosts']) document.getElementById(id).hidden = snap.hosts.length === 0;
  const views = { now: nowView, projects: renderProjects, pipeline: renderProjects, queue: renderQueue, decisions: renderDecisions, stats: renderStats, hosts: renderHosts, needs: reviewView, new: renderNewTask, task: split ? renderSplit : renderTask, verify: renderVerify, formal: renderFormal };
  renderShell(r.view === 'task' ? 'task/' + r.id : location.hash, () => {
    const kids = views[r.view](r);
    // place keeps a node the view hands back again (the keyed pipeline) where it is.
    if (kids.every((k) => k instanceof Node)) place(main, kids); else main.replaceChildren(...kids);
    tpScroll(r);
    renderDrawer();
    renderNeeds();
  });
  tpSettle();
  setFrozen(frozenReason);
}

// DECISION_STATE_COLOR keys each decision state to its pill colour.
const DECISION_OPEN = 'open';
const DECISION_STATE_COLOR = { [DECISION_OPEN]: 'owner', confirmed: 'done', overturned: 'paused' };

const statePill = (word, color) => el('span', { class: 'pill', style: '--sc:var(--s-' + color + ');--sb:var(--s-' + color + '-bg)' }, word);

// decisionReview is the Confirm button and the Overturn form of an open decision.
function decisionReview(d) {
  return el('form', {
    class: 'free dreview',
    onsubmit: (ev) => {
      ev.preventDefault();
      const text = ev.target.elements.text.value.trim();
      if (text) actionOverturn(d.id, text).then((ok) => { if (ok) setDraft('decision-' + d.id, ''); });
    },
  }, actionConfirmDecision(d.id),
  el('textarea', { name: 'text', rows: '2', 'data-qid': 'decision-' + d.id, placeholder: 'Correction', 'aria-label': 'Correction for ' + d.id,
    value: drafts.get('decision-' + d.id) || '', oninput: (ev) => setDraft('decision-' + d.id, ev.target.value) }),
  el('button', { type: 'submit', 'data-act': true }, 'Overturn'));
}

// decisionCard shows one worker decision: where and when, the question, the choice and the reason.
function decisionCard(d) {
  const chosen = d.options[d.chosen - 1] || { label: '?' };
  const info = (snap.project_info || []).find((p) => p.name === d.project) || {};
  return el('article', { class: 'card dcard', 'data-id': d.id },
    el('div', { class: 'dmeta' },
      el('span', { class: 'dproj', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, d.project), taskLink(d.task_id), taskPRChip(d.task_id),
      statePill(d.state, DECISION_STATE_COLOR[d.state] || 'queued'), d.important ? statePill('important', 'failed') : null,
      timeEl(d.decided_at)),
    el('p', { class: 'dq' }, d.question),
    el('p', { class: 'dchose' }, 'Chose: ', el('span', { class: 'pill' }, chosen.label), chosen.description ? el('span', { class: 'muted' }, ' ' + chosen.description) : null),
    el('p', { class: 'dwhy' }, 'Why: ' + d.why),
    d.text ? el('p', { class: 'muted' }, 'Correction: ' + d.text) : null,
    d.follow_up ? el('p', { class: 'muted' }, 'Follow-up: ', taskLink(d.follow_up)) : null,
    d.state === DECISION_OPEN ? decisionReview(d) : null);
}

// renderProjects is the pipeline; the worker decisions have their own view.
function renderProjects() {
  const out = renderPipeline();
  return out;
}

// openDecisions is the number of worker decisions waiting for the owner; the nav, the tab bar and the heading all use it.
export function openDecisions(s) {
  return (s.worker_decisions || []).filter((d) => d.state === DECISION_OPEN).length;
}

// renderDecisionCount puts the open count into the nav link and the tab in place: no badge and no aria-label at zero.
function renderDecisionCount() {
  const n = openDecisions(snap);
  for (const id of ['nav-decisions', 'tab-decisions']) {
    const a = document.getElementById(id);
    const badge = a.querySelector('.badge');
    if (n === 0) {
      badge?.remove();
      a.removeAttribute('aria-label');
      continue;
    }
    if (badge) badge.textContent = String(n); else a.querySelector('.dlabel').append(' ', el('span', { class: 'badge', 'aria-hidden': 'true' }, String(n)));
    a.setAttribute('aria-label', 'Decisions, ' + n + ' open');
  }
}

// reviewedOpen keeps the Reviewed fold as the owner left it across live re-renders.
let reviewedOpen = false;

// renderDecisions lists the open decisions of every project, important then oldest first, and the reviewed ones folded, newest first.
function renderDecisions() {
  const ds = snap.worker_decisions || [];
  const opened = ds.filter((d) => d.state === DECISION_OPEN)
    .sort((a, b) => (b.important === true) - (a.important === true) || Date.parse(a.decided_at) - Date.parse(b.decided_at));
  const resolved = (d) => Date.parse(d.resolved_at || d.decided_at);
  const reviewed = ds.filter((d) => d.state !== DECISION_OPEN).sort((a, b) => resolved(b) - resolved(a));
  const out = [
    el('h2', { class: 'now-h dtitle' }, 'Decisions ', el('span', { class: 'badge' }, String(openDecisions(snap)))),
    el('section', { class: 'dsec open' }, el('h3', {}, 'Open (' + openDecisions(snap) + ')'),
      opened.length ? el('div', { class: 'dbulk' }, actionAcceptAll(opened),
        el('p', { class: 'muted' }, 'Accepts the routine decisions workers took themselves, exactly the ones listed here. Owner questions (worker dialogs, go, cancel, permission, paused tasks) are not part of it: answer them one by one.')) : null,
      opened.length ? opened.map(decisionCard) : el('p', { class: 'muted' }, 'No open decisions. A worker records one here when it decides a question itself.')),
  ];
  if (reviewed.length) out.push(el('details', { class: 'dsec reviewed', open: reviewedOpen, ontoggle: (ev) => { reviewedOpen = ev.target.open; } }, el('summary', {}, 'Reviewed (' + reviewed.length + ')'), reviewed.map(decisionCard)));
  return out;
}

// An error nothing caught shows in the message line instead of only in the console.
window.onerror = (message, source, line, col, err) => { notice('Unexpected error: ' + (err && err.message ? err.message : message)); };
window.addEventListener('unhandledrejection', (ev) => { notice('Unexpected error: ' + (ev.reason && ev.reason.message ? ev.reason.message : ev.reason)); });
window.addEventListener('hashchange', render);
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') resync(); });
window.addEventListener('online', resync);
setInterval(paintFresh, FRESH_TICK_MS);
document.getElementById('signout').addEventListener('click', signOut);
themeInit();
// The skip link focuses the content; following its href would change the route.
document.getElementById('skip').addEventListener('click', (ev) => { ev.preventDefault(); main.focus(); });
loadWho();
const splashRoot = document.getElementById('splash');
const brand = document.querySelector('header .brand');
// The header logo waits under the flyers only while the splash hands its logo over (UI-R50).
splashRoot.addEventListener(SPLASH_EVENT, (e) => brand.classList.toggle('handoff', e.detail.phase === 'handoff'));
const splash = createSplash({ root: splashRoot, main, clock: realClock, reducedMotion: matchMedia(REDUCED_MOTION), paint: createPainter(splashRoot, brand) });
splash.start();
document.addEventListener('click', splash.skip);
document.addEventListener('keydown', splash.skip);
refresh().then(async () => {
  if (snap) splash.snapshot(); else splash.error();
  if (snap) await replayPending();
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
