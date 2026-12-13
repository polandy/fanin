// The Queue view (#queue, docs/dev/spec/ui.md "Queue view", SCENARIOS UI-R30): per project the running and gated
// tasks, then the queued ones in the order fanind picks them, the waiting ones folded under what they wait for.
import { pipePhone } from './pipeline-phone.js';
import { stateColor, stateLabel } from './pipeline.js';
import { API, el, needSignIn, readError, render, route, snap } from './app.js';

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
const SEARCH_ID = 'qv-search';
const FILTER_KEYS = ['project', 'state', 'priority'];

// cache is the last read of GET /api/v1/queue and the snapshot it was read for; a new snapshot reads again.
let cache = { snap: undefined, loading: false, data: null, error: null };
// open holds the chains the owner unfolded, shut the ones folded while a filter opened them; both "project/id".
const open = new Set();
const shut = new Set();
let term = '';
let filtersOpen = false;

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
  const ready = pq.entries.filter((e) => e.position > 0).map((e) => ({ ...e, kind: ROW_READY }));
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

// row is one task: its place, id and title as a link to the task page, its marks and why it waits.
function row(r, opts) {
  const why = r.kind === ROW_RUNNING ? null : r.kind === 'behind' ? (r.task ? stateLabel(r.task.state) : 'not in the queue') : r.wait ? r.wait.short : 'starts when a worker slot is free';
  return el('div', { class: 'qv-row' + (opts.ctx ? ' ctx' : '') + (r.kind === 'behind' ? ' qv-behind' : ''), 'data-id': r.id, 'data-state': r.kind === 'behind' ? ROW_WAITING : r.kind,
    style: r.depth ? '--qd:' + r.depth : '' },
  pill(r),
  el('a', { class: 'qv-title', href: '#task/' + encodeURIComponent(r.id) }, el('span', { class: 'qv-id' }, r.id), r.title ? el('span', { class: 'qv-tt' }, r.title) : null),
  el('span', { class: 'qv-marks' },
    r.priority === PRIORITY_HIGH ? el('span', { class: 'chip qv-high' }, 'high') : null,
    r.fix_lane ? el('span', { class: 'chip' }, 'fix lane') : null,
    r.overlap ? el('span', { class: 'chip', title: 'its paths overlap an open PR, so it is tried after the others' }, 'overlap') : null),
  why ? el('span', { class: 'qv-why' + (r.wait && r.wait.class === 'owner' ? ' warn-text' : ''), title: r.wait ? r.wait.text : null }, why) : null,
  opts.fold || null);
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
    out.push(row(h, { ctx: active && !hit, fold }));
    if (h.kids.length) {
      out.push(el('div', { class: 'qv-kids', id: kidsId, 'data-for': h.id, hidden: !expanded },
        (forced ? kidsHit : h.kids).map((k) => row(k, {}))));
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
      el('button', { id: 'qv-fold-all', type: 'button', onclick: all((k) => open.delete(k)) }, 'Fold all')));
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
    root.append(toolbar(f, projects), sections.length ? el('div', { class: 'qv-list' }, sections)
      : el('p', { class: 'muted qv-empty' }, active ? 'No queued task matches the filters or the search.' : 'Nothing queued or running.'));
  }
  if (c.data || c.error) root.setAttribute('data-ready', '');
  return [root];
}

// "/" focuses the search on the Queue view unless a field has the keys.
document.addEventListener('keydown', (ev) => {
  if (ev.key !== '/' || ev.ctrlKey || ev.metaKey || ev.altKey || !snap || route().view !== 'queue') return;
  if (ev.target.closest && ev.target.closest('input, textarea, select, [contenteditable]')) return;
  const s = document.getElementById(SEARCH_ID);
  if (!s) return;
  ev.preventDefault();
  s.focus();
});
