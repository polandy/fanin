// The Queue view (#queue, docs/dev/spec/ui.md "Queue view", SCENARIOS UI-R30): per project the running and gated
// tasks, then the queued ones in the order fanind picks them, the waiting ones folded under what they wait for.
import { pipePhone } from './pipeline-phone.js';
import { stateColor, stateLabel } from './pipeline.js';
import { API, el, needSignIn, post, readError, render, route, snap } from './app.js';
import { grabFrom } from './queuedrag.js';
import { CHAIN_CONFIRM_MIN, LANE_KEYS, LANE_LABELS, chainNote, chainOps, laneOf, planDrop, planKidDrop } from './queueplan.js';

// RUN_STAGES are the snapshot stages listed above the queue, in this order.
const RUN_STAGES = ['running', 'gating', 'merging'];
const ROW_RUNNING = 'running';
const ROW_READY = 'ready';
const ROW_WAITING = 'waiting';
const STATE_FILTERS = [['', 'Any state'], [ROW_RUNNING, 'Running'], [ROW_READY, 'Ready'], [ROW_WAITING, 'Waiting']];
// PRIORITIES are the priorities the owner is offered; the API also accepts low (docs/dev/spec/api.md).
const PRIORITY_NORMAL = 'normal';
const PRIORITY_HIGH = 'high';
const PRIORITY_FILTERS = [['', 'Any priority'], [PRIORITY_NORMAL, 'Normal'], [PRIORITY_HIGH, 'High']];
const MAX_DEPTH = 3;
const FLIP_MS = 200;
const REDUCED_MOTION = '(prefers-reduced-motion: reduce)';
const PLACE_TOP = 'top';
const PLACE_BOTTOM = 'bottom';
const PLACE_BEFORE = 'before';
const PLACE_AFTER = 'after';
const SEARCH_ID = 'qv-search';
const FILTER_KEYS = ['project', 'state', 'priority'];
const CODE_STALE = 'stale';
const STALE_UNDO = 'Not undone: the queue changed since this move (a task started, was added or moved). Check the new order and move again.';

// cache is the last read of GET /api/v1/queue and the snapshot it was read for; a new snapshot reads again.
let cache = { snap: undefined, loading: false, data: null, error: null };
// open holds the chains the owner unfolded, shut the ones folded while a filter opened them; both "project/id".
const open = new Set();
const shut = new Set();
let term = '';
let filtersOpen = false;
let keysOpen = false;
// selected is the row whose action bar is open (and whose details the sheet shows); toast is the last change with
// its inverse; effect the inline line; refused the reason a move was turned down; flip the row to slide in place.
let selected = '';
let sheetOpen = false;
let toast = null;
let effect = null;
let refused = null;
let flip = null;
let reveal = false;
// expediting is the open expedite confirm: the task and the reason typed so far.
let expediting = null;
// travel is the "Chains travel along" toggle: a move takes the waiting chain of the task along (page session).
let travel = true;
// confirming is the open confirm of a move of CHAIN_CONFIRM_MIN or more tasks: the task, project and command.
let confirming = null;
const REASON_ID = 'qv-exp-reason';
// DUPLICATE_PREFIX starts the Ack detail of an expedite that matched an open fix lane task (docs/dev/spec/api.md).
const DUPLICATE_PREFIX = 'duplicate of fix task';

// queueRead reads the queue; a failure is an error naming the cause, never an empty queue.
async function queueRead() {
  let resp;
  try {
    resp = await fetch(API + '/queue');
  } catch (e) {
    throw new Error('the daemon is unreachable: ' + e.message + '. Check that fanind runs, then retry');
  }
  if (resp.status === 401) {
    needSignIn();
    throw new Error('not signed in: the queue needs the owner');
  }
  if (!resp.ok) throw new Error((await readError(resp)).msg);
  return resp.json();
}

// queueLoad answers the read for the current snapshot and starts one when there is none; a finished read paints.
export function queueLoad() {
  if (cache.loading || cache.snap === snap) return cache;
  const entry = { snap, loading: true, data: cache.data, error: null };
  cache = entry;
  queueRead().then((d) => { entry.data = d; }, (e) => { entry.data = null; entry.error = e.message; })
    .finally(() => { entry.loading = false; render(); });
  return entry;
}

function queueRetry() {
  cache = { snap: undefined, loading: false, data: null, error: null };
  render();
}

// queuePick is a queued task's pick position and project from the last read, or null.
export function queuePick(id) {
  const d = queueLoad().data;
  for (const p of (d && d.projects) || []) {
    const e = p.entries.find((x) => x.id === id);
    if (e) return e.position > 0 ? { position: e.position, project: p.project } : null;
  }
  return null;
}

// classOf ranks the lanes the picker tries in order: fix lane, high, the rest; a move never crosses a lane border.
const classOf = laneOf;

// readyOf is the ready entries of a project in pick order, from the last read.
function readyOf(project) {
  const p = ((cache.data && cache.data.projects) || []).find((x) => x.project === project);
  return p ? p.entries.filter((e) => e.position > 0) : [];
}

// previewMove is the pick position (1-based) a move leads to, from the queue data alone.
export function previewMove(ready, id, place, ref) {
  const me = ready.find((e) => e.id === id);
  const rest = ready.filter((e) => e.id !== id);
  let at = rest.length;
  if (place === PLACE_TOP) at = 0;
  else if (place !== PLACE_BOTTOM) {
    const i = rest.findIndex((e) => e.id === ref);
    at = place === PLACE_BEFORE ? i : i + 1;
  }
  const c = classOf(me);
  const lo = rest.filter((e) => classOf(e) < c).length;
  const hi = rest.length - rest.filter((e) => classOf(e) > c).length;
  return Math.min(hi, Math.max(lo, at)) + 1;
}

// previewPriority is the pick position after a priority change: behind the lanes before it, by rank inside its lane.
export function previewPriority(ready, id, priority) {
  const me = { ...ready.find((e) => e.id === id), priority };
  const rest = ready.filter((e) => e.id !== id);
  const i = rest.findIndex((e) => classOf(e) > classOf(me) || (classOf(e) === classOf(me) && e.rank > me.rank));
  return (i < 0 ? rest.length : i) + 1;
}

// reloadNow reads the queue again at once; false when the read failed (the next paint retries).
async function reloadNow() {
  try {
    cache = { snap, loading: false, data: await queueRead(), error: null };
    return true;
  } catch (e) {
    cache = { snap: undefined, loading: false, data: cache.data, error: null };
    return false;
  }
}

// headKids is the waiting chain folded under a head row, in fold order.
function headKids(project, id) {
  const pq = ((cache.data && cache.data.projects) || []).find((x) => x.project === project);
  const h = pq ? projectRows(pq).find((x) => x.id === id) : null;
  return h ? h.kids : [];
}

// chainKids is the chain that travels along with a move of id: its waiting chain, or none with the toggle off.
const chainKids = (project, id) => (travel ? headKids(project, id) : []);

// run sends a command, unless it moves CHAIN_CONFIRM_MIN or more tasks: then the row shows a confirm first.
function run(e, project, cmd, top) {
  if ((cmd.block || 1) >= CHAIN_CONFIRM_MIN) {
    confirming = { id: e.id, e, project, cmd };
    selected = e.id;
    expediting = null;
    effect = null;
    refused = null;
    render();
    document.querySelector('.qa-chain-go')?.focus({ preventScroll: true });
    return;
  }
  change(e, project, cmd, top);
}

// change sends a command for a ready task as a queue batch (docs/dev/spec/api.md, SCENARIOS OA-61), then shows its
// effect and an Undo with the inverse batch the API answered; a refusal leaves the row where it is.
async function change(e, project, cmd, fromTop) {
  const ready = readyOf(project);
  const was = e.position;
  const first = document.querySelector('.qv-row[data-id="' + CSS.escape(e.id) + '"]');
  const top = fromTop !== undefined ? fromTop : first ? first.getBoundingClientRect().top : null;
  refused = null;
  let undo = null;
  const ok = await post('/projects/' + encodeURIComponent(project) + '/queue/batch', cmd.batch, null, {
    onOk: (d) => { undo = d && d.undo && d.undo.ops && d.undo.ops.length ? d.undo : null; },
    onFail: (f) => { refused = { id: e.id, text: cmd.isUndo && f.code === CODE_STALE ? STALE_UNDO : e.id + ' was not changed: ' + f.msg }; render(); },
  });
  if (!ok) return;
  const read = await reloadNow();
  const now = read ? readyOf(project).find((x) => x.id === e.id) : null;
  const pos = now ? now.position : cmd.preview(ready);
  effect = { id: e.id, text: cmd.text(pos, was) };
  toast = !cmd.isUndo && undo ? { id: e.id, project, text: effect.text, undo: undoCmd(e, undo) } : null;
  if (cmd.isUndo) effect = { id: e.id, text: 'Undone: ' + e.id + (pos > 0 ? ' is back at pick #' + pos : ' is back where it was') + '.' };
  if (top !== null) flip = { id: e.id, top };
  reveal = true;
  render();
}

// moveText is the effect line of a move: where it landed and the chain it took along.
const moveText = (id, pos, was, chained) => (pos === was ? id + ' keeps pick #' + pos : id + ' moved to pick #' + pos + ' (was #' + was + ')') + chainNote(chained) + '.';

// moveCmd builds a move batch (the task, then its chain when it travels along), its position preview and effect line.
function moveCmd(e, place, ref, project) {
  const kids = chainKids(project, e.id);
  return {
    batch: { ops: [{ task: e.id, place, ...(ref ? { ref } : {}) }, ...chainOps(e.id, kids, '')] },
    block: 1 + kids.length,
    preview: (ready) => previewMove(ready, e.id, place, ref),
    text: (pos, was) => moveText(e.id, pos, was, kids.length),
  };
}

// dropCmd builds the batch of a drop on a ready row from its plan (docs/dev/spec/ui.md "Drag and drop").
function dropCmd(e, plan) {
  return {
    batch: { ops: plan.ops },
    block: plan.block,
    preview: () => plan.to,
    text: (pos, was) => (plan.priority ? e.id + ' is now ' + plan.priority + ': pick #' + pos + ' (was #' + was + ')' + chainNote(plan.chained) + '.'
      : moveText(e.id, pos, was, plan.chained)),
  };
}

// kidCmd builds the batch of a drop inside a chain; the effect line names the place in the chain after the read.
function kidCmd(e, project, plan) {
  return {
    batch: { ops: plan.ops },
    preview: () => 0,
    text: () => e.id + ' moved to #' + (headKids(project, plan.head).findIndex((k) => k.id === e.id) + 1) + ' in the chain of ' + plan.head + ' (was #' + plan.from + ').',
  };
}

// gapAt turns the gap the drag shows (the row after it, else the one before it) into a slot of list without id.
function gapAt(list, id, t) {
  const rest = list.filter((x) => x.id !== id);
  if (t.before) return rest.findIndex((x) => x.id === t.before);
  return t.after ? rest.findIndex((x) => x.id === t.after) + 1 : 0;
}

// dragOpts are the drag hooks of a row: the plan for a gap, and what a drop or a refusal does.
function dragOpts(r, project, head) {
  const onRefuse = (reason) => { refused = { id: r.id, text: r.id + ' stays where it was: ' + reason + '.' }; effect = null; render(); };
  if (r.kind === ROW_WAITING) {
    const kids = () => headKids(project, head);
    return { kind: ROW_WAITING, head, onRefuse, planAt: (t) => planKidDrop(kids(), r.id, gapAt(kids(), r.id, t), head),
      onDrop: (plan) => change(r, project, kidCmd(r, project, plan)) };
  }
  return { kind: ROW_READY, onRefuse, planAt: (t) => planDrop(readyOf(project), r.id, gapAt(readyOf(project), r.id, t), chainKids(project, r.id)),
    onDrop: (plan, top) => {
      if (!plan.expedite) { run(r, project, dropCmd(r, plan), top); return; }
      selected = r.id;
      expediting = { id: r.id, reason: '' };
      confirming = null;
      effect = null;
      refused = null;
      render();
      document.getElementById(REASON_ID)?.focus();
    } };
}

// chainConfirm is the inline confirm of a move that takes CHAIN_CONFIRM_MIN or more tasks along.
function chainConfirm(r) {
  const c = confirming;
  const n = c.cmd.block;
  return el('div', { class: 'qv-confirm qv-chain-confirm', role: 'group', 'aria-label': 'Confirm moving ' + r.id + ' with its chain', 'data-for': r.id },
    el('p', {}, 'Move ' + r.id + ' and the ' + (n - 1) + ' tasks chained to it (' + n + ' in all) to pick #' + c.cmd.preview(readyOf(c.project)) + '?'),
    el('button', { class: 'qv-btn qa-chain-go', type: 'button', onclick: () => { confirming = null; render(); change(c.e, c.project, c.cmd); } }, 'Move ' + n + ' tasks'),
    el('button', { class: 'qv-btn qa-chain-cancel', type: 'button', onclick: () => { confirming = null; render(); focusActions(r.id); } }, 'Cancel'));
}

// priorityCmd builds a one-op priority batch.
function priorityCmd(e, priority) {
  return {
    batch: { ops: [{ task: e.id, priority }] },
    preview: (ready) => previewPriority(ready, e.id, priority),
    text: (pos, was) => e.id + ' is now ' + priority + ': pick #' + pos + ' (was #' + was + ').',
  };
}

// undoCmd sends back the inverse batch the API answered; it carries the queue revision, so the API refuses it once
// anything else changed the queue.
function undoCmd(e, batch) {
  return { batch, isUndo: true, preview: () => e.position, text: () => '' };
}

// expedite sends the expedite with the typed reason; the row joins the fix lane band. It has no Undo.
async function expedite(e, project) {
  const reason = expediting.reason.trim();
  if (!reason || expediting.busy) return;
  expediting.busy = true;
  document.querySelectorAll('.qv-confirm button, .qv-confirm input').forEach((n) => { n.disabled = true; });
  const was = e.position;
  const first = document.querySelector('.qv-row[data-id="' + CSS.escape(e.id) + '"]');
  const top = first ? first.getBoundingClientRect().top : null;
  refused = null;
  let ack = null;
  const ok = await post('/tasks/' + encodeURIComponent(e.id) + '/expedite', { reason }, null, {
    onOk: (d) => { ack = d; },
    onFail: (f) => { expediting.busy = false; refused = { id: e.id, text: e.id + ' was not changed: ' + f.msg }; render(); },
  });
  if (!ok) return;
  expediting = null;
  toast = null;
  if (ack && ack.detail && ack.detail.startsWith(DUPLICATE_PREFIX)) {
    refused = { id: e.id, text: e.id + ' was not expedited: ' + ack.detail };
    render();
    focusActions(e.id);
    return;
  }
  const read = await reloadNow();
  const now = read ? readyOf(project).find((x) => x.id === e.id) : null;
  effect = { id: e.id, text: e.id + ' expedited into the fix lane' + (now ? ': pick #' + now.position + ' (was #' + was + ')' : '') + '. This cannot be undone.' };
  if (top !== null) flip = { id: e.id, top };
  reveal = true;
  render();
  focusActions(e.id);
}

// focusActions returns focus to the row's Actions button once the confirm is gone.
function focusActions(id) {
  const b = document.querySelector('.qv-row[data-id="' + CSS.escape(id) + '"] .qv-act');
  if (b) b.focus({ preventScroll: true });
}

// confirmBar is the inline confirm under the row: a reason is required and the text says it cannot be undone.
function confirmBar(r, project) {
  const go = el('button', { class: 'qv-btn qa-exp-go', type: 'button', disabled: !!expediting.busy || !expediting.reason.trim(), 'aria-busy': String(!!expediting.busy), onclick: () => expedite(r, project) }, 'Expedite now');
  const submit = () => { if (expediting.reason.trim()) expedite(r, project); };
  return el('div', { class: 'qv-confirm', role: 'group', 'aria-label': 'Confirm expedite of ' + r.id, 'data-for': r.id },
    el('p', {}, 'Expedite ' + r.id + ' into the fix lane? It goes ahead of high and normal tasks. This cannot be undone.'),
    el('label', { class: 'qv-reason' }, el('span', { class: 'sr-only' }, 'Reason to expedite ' + r.id + ' (required)'),
      el('input', { id: REASON_ID, type: 'text', placeholder: 'Reason (required)', value: expediting.reason, disabled: !!expediting.busy,
        oninput: (ev) => { expediting.reason = ev.target.value; go.disabled = !ev.target.value.trim(); },
        onkeydown: (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); if (!expediting.busy) submit(); } } })),
    go,
    el('button', { class: 'qv-btn qa-exp-cancel', type: 'button', disabled: !!expediting.busy, onclick: () => { const id = r.id; expediting = null; render(); focusActions(id); } }, 'Cancel'));
}

// undoLast sends the inverse of the last change.
function undoLast() {
  const t = toast;
  if (!t) return;
  toast = null;
  const p = ((cache.data && cache.data.projects) || []).find((x) => x.project === t.project);
  const e = p ? p.entries.find((x) => x.id === t.id) : null;
  if (e) change(e, t.project, t.undo);
  else render();
}

// runFlip slides the moved row from where it was to where it is (FLIP), unless the viewer asked for less motion.
function runFlip(f) {
  const n = document.querySelector('.qv-row[data-id="' + CSS.escape(f.id) + '"]');
  if (!n || window.matchMedia(REDUCED_MOTION).matches) return;
  const dy = f.top - n.getBoundingClientRect().top;
  if (!dy || !n.animate) return;
  n.setAttribute('data-flip', '');
  const a = n.animate([{ transform: 'translateY(' + dy + 'px)' }, { transform: 'none' }], { duration: FLIP_MS, easing: 'ease-out' });
  a.onfinish = a.oncancel = () => n.removeAttribute('data-flip');
}

// bar is the action bar under the selected row: moves with the pick position each leads to, priority, details.
function bar(r, project) {
  const ready = r.kind === ROW_READY ? readyOf(project) : [];
  const i = ready.findIndex((x) => x.id === r.id);
  const btn = (cls, label, to, cmd, disabled) => el('button', { class: 'qv-btn ' + cls, type: 'button', disabled: !!disabled, onclick: () => run(r, project, cmd) },
    label + (disabled ? '' : to === r.position ? ' · stays #' + to : ' → #' + to));
  const kids = [];
  if (i >= 0) {
    const prev = ready[i - 1];
    const next = ready[i + 1];
    const topC = moveCmd(r, PLACE_TOP, '', project);
    const upC = prev ? moveCmd(r, PLACE_BEFORE, prev.id, project) : null;
    const downC = next ? moveCmd(r, PLACE_AFTER, next.id, project) : null;
    const other = r.priority === PRIORITY_HIGH ? PRIORITY_NORMAL : PRIORITY_HIGH;
    const prioC = priorityCmd(r, other);
    kids.push(
      btn('qa-top', 'Top', topC.preview(ready), topC, i === 0),
      btn('qa-up', 'Up', upC ? upC.preview(ready) : 0, upC, !upC),
      btn('qa-down', 'Down', downC ? downC.preview(ready) : 0, downC, !downC),
      btn('qa-prio', other === PRIORITY_HIGH ? 'High' : 'Normal', prioC.preview(ready), prioC),
      el('label', { class: 'qv-sel' }, el('span', { class: 'sr-only' }, 'Move ' + r.id + ' before'),
        el('select', { class: 'qa-before', onchange: (ev) => { if (ev.target.value) run(r, project, moveCmd(r, PLACE_BEFORE, ev.target.value, project)); } },
          el('option', { value: '' }, 'Move before…'),
          ready.filter((x) => x.id !== r.id).map((x) => el('option', { value: x.id }, x.id + ' · #' + x.position)))));
  }
  if (i >= 0 && !r.fix_lane) {
    kids.push(el('button', { class: 'qv-btn qa-expedite', type: 'button', 'aria-expanded': String(!!expediting && expediting.id === r.id),
      onclick: () => { expediting = { id: r.id, reason: '' }; confirming = null; effect = null; refused = null; render(); document.getElementById(REASON_ID)?.focus(); } }, 'Expedite…'));
  }
  kids.push(el('button', { class: 'qv-btn qa-details', type: 'button', onclick: () => { sheetOpen = true; render(); } }, 'Details'));
  return el('div', { class: 'qv-acts', role: 'group', 'aria-label': 'Actions for ' + r.id, 'data-for': r.id }, kids);
}

// sheet is the non-modal details of the selected row, beside the list (in flow below it on a phone).
function sheet(pq) {
  const entries = pq.flatMap((p) => p.entries.map((e) => ({ ...e, project: p.project })));
  const e = entries.find((x) => x.id === selected);
  const t = snap.tasks.find((x) => x.id === selected);
  const rows = [];
  const add = (k, v) => { if (v !== undefined && v !== null && v !== '') rows.push(el('dt', {}, k), el('dd', {}, v)); };
  add('Project', (e && e.project) || (t && t.project));
  add('State', t ? stateLabel(t.state) : e ? 'queued' : '');
  add('Pick', e && e.position > 0 ? 'pick #' + e.position : e ? 'waits for ' + ((e.after || []).join(', ') || 'a dependency') : '');
  add('Priority', (e && e.priority) || (t && t.priority) || PRIORITY_NORMAL);
  add('Rank', e && e.rank);
  add('Why it waits', e && e.wait ? e.wait.text : '');
  add('Waits for', e && (e.after || []).length ? e.after.join(', ') : '');
  add('Marks', e ? [e.fix_lane ? 'fix lane' : '', e.overlap ? 'overlap with an open PR' : ''].filter(Boolean).join(', ') : '');
  return el('aside', { class: 'qv-sheet', 'aria-label': 'Details of ' + selected },
    el('div', { class: 'qv-sheet-h' },
      el('h3', {}, el('a', { href: '#task/' + encodeURIComponent(selected) }, selected)),
      el('button', { class: 'qv-btn qv-sheet-close', type: 'button', 'aria-label': 'Close details', onclick: () => { sheetOpen = false; render(); } }, 'Close')),
    (e && e.title) || (t && t.title) ? el('p', { class: 'qv-sheet-t' }, (e && e.title) || t.title) : null,
    rows.length ? el('dl', { class: 'qv-sheet-dl' }, rows) : el('p', { class: 'muted' }, 'This task is no longer in the queue.'));
}

// toastEl is the Undo toast; it stays until used, dismissed or the next change.
function toastEl() {
  if (!toast) return null;
  return el('div', { id: 'qv-toast', class: 'qv-toast' }, el('span', {}, toast.text),
    el('button', { class: 'qv-btn qv-undo', type: 'button', onclick: undoLast }, 'Undo'),
    el('button', { class: 'qv-btn qv-dismiss', type: 'button', onclick: () => { toast = null; render(); } }, 'Dismiss'));
}

// select opens (or shuts) the action bar of a row.
function choose(id) {
  selected = selected === id ? '' : id;
  expediting = null;
  confirming = null;
  effect = null;
  refused = null;
  render();
}

// queueHref is the Queue view filtered to one project.
export const queueHref = (project) => '#queue?project=' + encodeURIComponent(project);

// queueFilter is the project, state and priority of the URL (#queue?project=p&state=ready); an unknown one is unset.
function queueFilter() {
  const q = new URLSearchParams(location.hash.split('?')[1] || '');
  const known = (v, list) => (list.some(([k]) => k === v) ? v : '');
  return {
    project: snap.projects.includes(q.get('project')) ? q.get('project') : '',
    state: known(q.get('state') || '', STATE_FILTERS),
    priority: known(q.get('priority') || '', PRIORITY_FILTERS),
  };
}

function setFilter(key, value) {
  const f = { ...queueFilter(), [key]: value };
  const q = new URLSearchParams(FILTER_KEYS.filter((k) => f[k]).map((k) => [k, f[k]])).toString();
  history.replaceState(null, '', '#queue' + (q ? '?' + q : ''));
  shut.clear();
  render();
}

// projectRows builds the head rows of a project (running, then ready in pick order, then the groups behind a task
// that is not listed) with the waiting rows each one holds back.
function projectRows(pq) {
  const running = snap.tasks.filter((t) => t.project === pq.project && RUN_STAGES.includes(t.stage))
    .sort((a, b) => RUN_STAGES.indexOf(a.stage) - RUN_STAGES.indexOf(b.stage))
    .map((t) => ({ id: t.id, title: t.title, kind: ROW_RUNNING, task: t, priority: t.priority || PRIORITY_NORMAL, fix_lane: t.fix_lane }));
  const ready = pq.entries.filter((e) => e.position > 0).map((e, i, all) => ({ ...e, kind: ROW_READY, bandStart: !i || laneOf(all[i - 1]) !== laneOf(e) }));
  const heads = [...running, ...ready];
  const byId = new Map(heads.map((h) => [h.id, h]));
  for (const h of heads) h.kids = [];
  const behind = [];
  for (const e of pq.entries.filter((x) => x.position === 0)) {
    const dep = (e.wait && e.wait.blocked_by) || (e.after || [])[0] || '';
    let head = byId.get(dep);
    if (!head) {
      const t = snap.tasks.find((x) => x.id === dep);
      head = { id: dep, title: t ? t.title : '', kind: 'behind', task: t, kids: [] };
      byId.set(dep, head);
      behind.push(head);
    }
    head.kids.push({ ...e, kind: ROW_WAITING });
  }
  for (const h of [...heads, ...behind]) depths(h.kids);
  return [...heads, ...behind];
}

// depths indents a waiting row one step per link of its chain inside the fold, up to MAX_DEPTH.
function depths(kids) {
  const byId = new Map(kids.map((k) => [k.id, k]));
  const depth = (k, seen) => {
    const up = (k.after || []).map((a) => byId.get(a)).find((x) => x && !seen.has(x.id));
    return up ? 1 + depth(up, seen.add(k.id)) : 0;
  };
  for (const k of kids) k.depth = Math.min(MAX_DEPTH, depth(k, new Set()));
}

const matcher = (f, needle) => (r) => (!f.state || r.kind === f.state)
  && (!f.priority || (r.priority || PRIORITY_NORMAL) === f.priority)
  && (!needle || r.id.toLowerCase().includes(needle) || (r.title || '').toLowerCase().includes(needle));

function pill(r) {
  if (r.kind === ROW_RUNNING) {
    const c = stateColor(r.task.state);
    return el('span', { class: 'pill qv-pos', style: '--sc:var(--s-' + c + ');--sb:var(--s-' + c + '-bg)' }, stateLabel(r.task.state));
  }
  if (r.kind === ROW_READY) return el('span', { class: 'qv-pos', title: 'pick position ' + r.position }, '#' + r.position);
  return el('span', { class: 'qv-pos muted' }, r.kind === ROW_WAITING ? 'after' : 'behind');
}

// row is one task: its grip, place, id and title as a link to the task page, its marks and why it waits. A ready row
// outside the fix lane and a waiting row can be dragged (docs/dev/spec/ui.md "Drag and drop").
function row(r, opts) {
  const drag = (r.kind === ROW_READY && !r.fix_lane) || r.kind === ROW_WAITING ? dragOpts(r, opts.project, opts.head) : null;
  const grab = (grip) => (ev) => grabFrom(ev, { ...drag, row: ev.currentTarget.closest('.qv-row'), grip });
  const act = r.kind === 'behind' ? null : el('button', { class: 'qv-act', type: 'button', 'aria-expanded': String(selected === r.id), 'aria-label': 'Actions for ' + r.id,
    onclick: () => choose(r.id) }, 'Actions');
  const why = r.kind === ROW_RUNNING ? null : r.kind === 'behind' ? (r.task ? stateLabel(r.task.state) : 'not in the queue') : r.wait ? r.wait.short : 'starts when a worker slot is free';
  return el('div', { class: 'qv-row' + (opts.ctx ? ' ctx' : '') + (selected === r.id ? ' sel' : '') + (r.kind === 'behind' ? ' qv-behind' : ''), 'data-id': r.id, 'data-state': r.kind === 'behind' ? ROW_WAITING : r.kind, 'aria-current': selected === r.id ? 'true' : null,
    style: r.depth ? '--qd:' + r.depth : '', 'data-band': r.kind === ROW_READY ? LANE_KEYS[laneOf(r)] : null,
    'data-band-label': r.bandStart ? LANE_LABELS[laneOf(r)] : null, 'data-band-start': !!r.bandStart, onpointerdown: drag ? grab(false) : null },
  drag ? el('span', { class: 'qv-grip', 'aria-hidden': 'true', title: 'Drag to move ' + r.id, onpointerdown: grab(true) }, '⠿') : el('span', { class: 'qv-grip-none' }),
  pill(r),
  el('a', { class: 'qv-title', href: '#task/' + encodeURIComponent(r.id) }, el('span', { class: 'qv-id' }, r.id), r.title ? el('span', { class: 'qv-tt' }, r.title) : null),
  el('span', { class: 'qv-marks' },
    r.priority === PRIORITY_HIGH ? el('span', { class: 'chip qv-high' }, 'high') : null,
    r.fix_lane ? el('span', { class: 'chip' }, 'fix lane') : null,
    r.overlap ? el('span', { class: 'chip', title: 'its paths overlap an open PR, so it is tried after the others' }, 'overlap') : null),
  why ? el('span', { class: 'qv-why' + (r.wait && r.wait.class === 'owner' ? ' warn-text' : ''), title: r.wait ? r.wait.text : null }, why) : null,
  el('span', { class: 'qv-end' }, opts.fold || null, act));
}

// rowWith is a row followed by its action bar and the effect or refusal line that concern it.
function rowWith(r, opts, project) {
  const out = [row(r, opts)];
  if (selected === r.id && r.kind !== 'behind') out.push(bar(r, project));
  if (expediting && expediting.id === r.id && selected === r.id) out.push(confirmBar(r, project));
  if (confirming && confirming.id === r.id) out.push(chainConfirm(r));
  if (refused && refused.id === r.id) out.push(el('p', { class: 'qv-refused', role: 'alert' }, refused.text));
  else if (effect && effect.id === r.id) out.push(el('p', { class: 'qv-effect', role: 'status' }, effect.text));
  return out;
}

// projectSection is one project's rows under its head; null when the filters leave none.
function projectSection(pq, f, needle) {
  const match = matcher(f, needle);
  const active = !!(f.state || f.priority || needle);
  const out = [];
  for (const h of projectRows(pq)) {
    const key = pq.project + '/' + h.id;
    const hit = h.kind !== 'behind' && match(h);
    const kidsHit = active ? h.kids.filter(match) : h.kids;
    if (active && !hit && !kidsHit.length) continue;
    const forced = active && kidsHit.length > 0 && h.kids.length > 0;
    const expanded = forced ? !shut.has(key) : open.has(key);
    const kidsId = 'qv-kids-' + key.replace(/[^\w-]/g, '_');
    const fold = h.kids.length ? el('button', { class: 'qv-fold', type: 'button', 'data-for': h.id, 'aria-expanded': String(expanded), 'aria-controls': kidsId,
      onclick: () => {
        if (forced) { if (expanded) shut.add(key); else shut.delete(key); } else if (expanded) open.delete(key); else open.add(key);
        render();
      } }, h.kids.length + ' waiting behind') : null;
    out.push(...rowWith(h, { ctx: active && !hit, fold, project: pq.project }, pq.project));
    if (h.kids.length) {
      out.push(el('div', { class: 'qv-kids', id: kidsId, 'data-for': h.id, hidden: !expanded },
        (forced ? kidsHit : h.kids).flatMap((k) => rowWith(k, { project: pq.project, head: h.id }, pq.project))));
    }
  }
  if (!out.length) return null;
  return el('section', { class: 'qv-proj card', 'data-project': pq.project, 'aria-label': pq.project },
    el('h3', { class: 'qv-ph' }, el('span', { class: 'qv-pn' }, pq.project),
      el('span', { class: 'chip' }, pq.slots + ' of ' + pq.max_parallel + ' slots'),
      pq.paused ? el('span', { class: 'chip hold' }, 'paused') : null),
    el('div', { class: 'qv-rows' }, out));
}

function select(id, label, value, options, key) {
  return el('label', { class: 'qv-sel' }, el('span', { class: 'sr-only' }, label),
    el('select', { id, onchange: (ev) => setFilter(key, ev.target.value) },
      options.map(([v, text]) => el('option', { value: v, selected: v === value }, text))));
}

function toolbar(f, projects) {
  const all = (fn) => () => {
    shut.clear();
    for (const pq of projects) for (const h of projectRows(pq)) if (h.kids.length) fn(pq.project + '/' + h.id);
    render();
  };
  return el('div', { class: 'qv-bar' },
    el('input', { id: SEARCH_ID, type: 'search', placeholder: 'Search id or title  /', 'aria-label': 'Search the queue by id or title', value: term,
      oninput: (ev) => { term = ev.target.value; shut.clear(); render(); } }),
    el('details', { class: 'qv-filters', open: !pipePhone() || filtersOpen, ontoggle: (ev) => { if (pipePhone()) filtersOpen = ev.target.open; } },
      el('summary', {}, 'Filters' + (f.project || f.state || f.priority ? ' (on)' : '')),
      el('div', { class: 'qv-sels' },
        select('qv-project', 'Project', f.project, [['', 'All projects'], ...snap.projects.map((p) => [p, p])], 'project'),
        select('qv-state', 'State', f.state, STATE_FILTERS, 'state'),
        select('qv-priority', 'Priority', f.priority, PRIORITY_FILTERS, 'priority'))),
    el('div', { class: 'qv-tools' },
      el('button', { id: 'qv-open-all', type: 'button', onclick: all((k) => open.add(k)) }, 'Open all'),
      el('button', { id: 'qv-fold-all', type: 'button', onclick: all((k) => open.delete(k)) }, 'Fold all'),
      el('label', { class: 'qv-travel' }, el('input', { id: 'qv-travel', type: 'checkbox', checked: travel, onchange: (ev) => { travel = ev.target.checked; render(); } }),
        'Chains travel along')),
    keysHelp());
}

// renderQueue is the #queue route.
export function renderQueue() {
  const c = queueLoad();
  const f = queueFilter();
  const root = el('div', { id: 'queue', class: 'qv', 'aria-busy': String(!c.data && !c.error) },
    pipePhone() ? el('a', { class: 'tp-back', href: '#now' }, '← Now') : null,
    el('h2', { class: 'now-h' }, 'Queue'));
  if (c.error) {
    root.append(el('p', { class: 'qerr', role: 'alert' }, 'The queue could not be read: ' + c.error + '. '),
      el('button', { class: 'qv-retry', type: 'button', onclick: queueRetry }, 'Retry'));
  } else if (!c.data) {
    root.append(el('p', { class: 'muted' }, 'Loading the queue…'));
  } else {
    const projects = c.data.projects.filter((p) => !f.project || p.project === f.project);
    const needle = term.trim().toLowerCase();
    const sections = projects.map((pq) => projectSection(pq, f, needle)).filter(Boolean);
    const active = f.state || f.priority || needle;
    root.append(toolbar(f, projects), el('div', { class: 'qv-body' },
      sections.length ? el('div', { class: 'qv-list' }, sections)
        : el('p', { class: 'muted qv-empty' }, active ? 'No queued task matches the filters or the search.' : 'Nothing queued or running.'),
      sheetOpen && selected ? sheet(c.data.projects) : null), toastEl() || '');
    if (flip) { const fl = flip; flip = null; requestAnimationFrame(() => runFlip(fl)); }
    if (reveal) {
      reveal = false;
      const n = root.querySelector('.qv-row.sel');
      if (n && n.scrollIntoView) requestAnimationFrame(() => n.scrollIntoView({ block: 'nearest' }));
    }
  }
  if (c.data || c.error) root.setAttribute('data-ready', '');
  return [root];
}

// QUEUE_KEYS is the shortcut help: the keys the Queue view answers outside a field.
const QUEUE_KEYS = [['j / k', 'select the next / previous row'], ['Alt+↑ / Alt+↓', 'move the selected task up / down'], ['t', 'move it to the top'],
  ['p', 'toggle high / normal priority'], ['→ / ←', 'open / fold the chain of the row'], ['Enter', 'details'], ['z', 'undo the last change'],
  ['/', 'search'], ['?', 'show or hide this help']];

function keysHelp() {
  return el('details', { id: 'qv-keys', class: 'qv-keys', open: keysOpen, ontoggle: (ev) => { keysOpen = ev.target.open; } },
    el('summary', {}, 'Keyboard shortcuts (?)'),
    el('dl', { class: 'qv-keys-dl' }, QUEUE_KEYS.flatMap(([k, d]) => [el('dt', {}, el('span', { class: 'qv-key' }, k)), el('dd', {}, d)])));
}

// foldKey opens or folds the chain a row belongs to; folding from a waiting row selects its head.
function foldKey(rowNode, wantOpen) {
  const kids = rowNode.closest('.qv-kids');
  const head = kids ? kids.dataset.for : rowNode.dataset.id;
  const btn = rowNode.closest('.qv-proj').querySelector('.qv-fold[data-for="' + head + '"]');
  if (!btn || (btn.getAttribute('aria-expanded') === 'true') === wantOpen) return;
  if (!wantOpen && kids) selected = head;
  btn.click();
}

// "?" shows or hides the shortcut help on the Queue view unless a field has the keys.
document.addEventListener('keydown', (ev) => {
  if (ev.key !== '?' || ev.ctrlKey || ev.metaKey || ev.altKey || !snap || route().view !== 'queue') return;
  if (ev.target.closest && ev.target.closest('input, textarea, select, [contenteditable]')) return;
  const d = document.getElementById('qv-keys');
  if (!d) return;
  ev.preventDefault();
  d.open = !d.open;
});

// "/" focuses the search on the Queue view unless a field has the keys.
document.addEventListener('keydown', (ev) => {
  if (ev.key !== '/' || ev.ctrlKey || ev.metaKey || ev.altKey || !snap || route().view !== 'queue') return;
  if (ev.target.closest && ev.target.closest('input, textarea, select, [contenteditable]')) return;
  const s = document.getElementById(SEARCH_ID);
  if (!s) return;
  ev.preventDefault();
  s.focus();
});

// Keys on the Queue view: j/k select, Alt+up/down move, t top, p priority, Enter details, z undo, Right/Left chain.
document.addEventListener('keydown', (ev) => {
  if (ev.ctrlKey || ev.metaKey || !snap || route().view !== 'queue' || !cache.data) return;
  if (ev.target.closest && ev.target.closest('input, textarea, select, [contenteditable]')) return;
  const rows = [...document.querySelectorAll('.qv-row[data-id]:not(.qv-behind)')].filter((r) => r.getClientRects().length);
  const cur = rows.findIndex((r) => r.dataset.id === selected);
  const proj = () => { const r = rows[cur]; return r && r.closest('.qv-proj') ? r.closest('.qv-proj').dataset.project : ''; };
  const entry = () => (cur < 0 ? null : readyOf(proj()).find((x) => x.id === selected) || null);
  const go = (n) => { ev.preventDefault(); n(); };
  if (!ev.altKey && (ev.key === 'j' || ev.key === 'k')) {
    go(() => { const to = rows[Math.max(0, Math.min(rows.length - 1, cur + (ev.key === 'j' ? 1 : -1)))]; if (to) { selected = to.dataset.id; reveal = true; render(); } });
  } else if (!ev.altKey && ev.key === 'z' && toast) go(undoLast);
  else if (!ev.altKey && (ev.key === 'ArrowRight' || ev.key === 'ArrowLeft') && cur >= 0) go(() => foldKey(rows[cur], ev.key === 'ArrowRight'));
  else if (!ev.altKey && ev.key === 'Enter' && selected && !ev.target.closest('button, a')) go(() => { sheetOpen = true; render(); });
  else if (entry()) {
    const e = entry();
    const ready = readyOf(proj());
    const i = ready.findIndex((x) => x.id === e.id);
    const to = ev.altKey && ev.key === 'ArrowUp' ? ready[i - 1] : ev.altKey && ev.key === 'ArrowDown' ? ready[i + 1] : null;
    if (to) go(() => run(e, proj(), moveCmd(e, ev.key === 'ArrowUp' ? PLACE_BEFORE : PLACE_AFTER, to.id, proj())));
    else if (!ev.altKey && ev.key === 't' && i > 0) go(() => run(e, proj(), moveCmd(e, PLACE_TOP, '', proj())));
    else if (!ev.altKey && ev.key === 'p') go(() => change(e, proj(), priorityCmd(e, e.priority === PRIORITY_HIGH ? PRIORITY_NORMAL : PRIORITY_HIGH)));
  }
});
