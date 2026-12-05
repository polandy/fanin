'use strict';
// The pipeline view: draws Pipeline.layout of the snapshot (docs/dev/mockups/pipeline/concept.md); pipeline-drawer.js opens a node.

const PIPE_SVG_NS = 'http://www.w3.org/2000/svg';
const PIPE_MIN_ZOOM = 0.85;
const PIPE_FOLD_KEY = 'fanin.pipeline.folds.';
const PIPE_STATE_LABEL = {
  queued: 'queued', blocked: 'blocked', running: 'running', gating: 'gating', ready: 'ready for go',
  needs_owner: 'needs you', paused: 'paused', failed: 'failed', post_merge: 'merging', done: 'done', backlog: 'backlog', asks: 'asks you',
};
const PIPE_STATE_COLOR = {
  queued: 'queued', blocked: 'blocked', running: 'running', gating: 'gating', ready: 'ready', needs_owner: 'owner',
  paused: 'paused', failed: 'failed', post_merge: 'merging', done: 'done', backlog: 'done', asks: 'owner',
};
for (const r of Object.values(Pipeline.RED_KINDS)) {
  PIPE_STATE_LABEL[r.state] = r.label;
  PIPE_STATE_COLOR[r.state] = r.color;
}

// foldSet is the set of projects whose fold is open; it is remembered in localStorage under its name.
function foldSet(name) {
  const key = PIPE_FOLD_KEY + name;
  let saved = [];
  try { saved = JSON.parse(localStorage.getItem(key)) || []; } catch (e) { /* storage blocked or unreadable: start folded */ }
  const set = new Set(Array.isArray(saved) ? saved : []);
  const toggle = (project) => {
    if (set.has(project)) set.delete(project); else set.add(project);
    try { localStorage.setItem(key, JSON.stringify([...set])); } catch (e) { /* not remembered */ }
  };
  return { set, toggle };
}
const pipeDone = foldSet('done');
const pipeQueued = foldSet('queued');
const pipeBacklog = foldSet('backlog');
const pipeIdle = foldSet('idle');

// slotsText says "slots full" when every slot is taken, else "n of m slots".
function slotsText(used, max) {
  return max > 0 && used === max ? 'slots full' : used + ' of ' + max + ' slots';
}

// slotsLabel is slotsText; over capacity it takes the warning color and the daemon's reason as its tooltip (D9).
function slotsLabel(info, cls) {
  const over = !!info.slots_note;
  return el('span', { class: cls + (over ? ' over' : ''), title: over ? info.slots_note : '' }, slotsText(info.slots_used || 0, info.max_parallel || 0));
}

function pipeSvg(tag, attrs) {
  const n = document.createElementNS(PIPE_SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, v);
  return n;
}

// pipeSub is the one line under the title: why the task waits, or what it does.
function pipeSub(t, ps, byId, blocks) {
  const run = snap.runs.filter((r) => r.task_id === t.id).sort((a, b) => b.number - a.number)[0];
  const g = t.gate_verdict;
  if (t.attention && t.attention.owner && t.attention.kind !== 'go') return t.attention.reason;
  if (t.state === 'running') return run ? 'run ' + run.number + (run.agent ? ' · ' + run.agent : '') : 'starting';
  if (Pipeline.isGateRed(ps)) return PIPE_STATE_LABEL[ps] + (blocks ? ' · blocks ' + blocks : '');
  if (ps === 'ready') return 'your go';
  if (t.state === 'gating') return g ? g.state : 'waiting for the gate';
  if (t.state === 'post_merge') return 'merge in flight';
  if (t.state === 'needs_owner') return 'asks you';
  if (t.state === 'failed') return 'run ' + (run ? run.state.replace('_', ' ') : 'failed') + (blocks ? ' · blocks ' + blocks : '');
  if (t.state === 'paused') return 'paused';
  if (t.state === 'backlog') return 'an idea, not picked';
  if (t.waiting) return t.waiting.short;
  if (ps === 'blocked') return 'after ' + t.after.filter((a) => byId.has(a)).join(', ');
  return 'starts on the next tick';
}

function pipeNode(n, byId, doneTop) {
  const style = 'left:' + n.x + 'px;top:' + n.y + 'px;width:' + n.w + 'px';
  if (n.fold) {
    const queued = n.fold === 'queued';
    const backlog = n.fold === 'backlog';
    const fold = queued ? pipeQueued : backlog ? pipeBacklog : pipeDone;
    return el('button', { class: 'node fold' + (queued ? ' queued-fold' : '') + (backlog ? ' backlog-fold' : ''), style, 'aria-expanded': String(n.open), 'data-fold': n.project,
      'data-fold-id': n.id, onclick: () => { fold.toggle(n.project); render(); } },
    (queued ? '+' + n.count + ' queued' : backlog ? n.count + ' backlog' : n.count + ' done'), el('span', { class: 'muted' }, n.open ? ' · hide' : ' · show'));
  }
  const t = n.task;
  const ps = Pipeline.pillState(t, byId);
  const blocks = Pipeline.openDownstream(t.id, byId).length;
  const cls = ['node', 'p-' + ps];
  if (n.col === 'done') cls.push('done');
  const owned = Pipeline.isStuck(t);
  if (owned) cls.push('stuck');
  else if (t.attention || Pipeline.isGateRed(ps)) cls.push('watch');
  if (t.id === pipeSel) cls.push('sel');
  // The name comes from the content: title first, then state and id from the hidden text; the pill only repeats them.
  const top = el('div', { class: 'top', 'aria-hidden': 'true' },
    el('span', { class: 'pill', style: '--sc:var(--s-' + PIPE_STATE_COLOR[ps] + ');--sb:var(--s-' + PIPE_STATE_COLOR[ps] + '-bg)' }, PIPE_STATE_LABEL[ps] || ps),
    t.pr ? el('span', { class: 'tid' }, '#' + t.pr) : null);
  const named = ', ' + (PIPE_STATE_LABEL[ps] || ps) + ', ' + t.id + (blocks ? ', blocks ' + blocks : '');
  const kids = [top, el('div', { class: 'ti', title: t.title }, t.title || t.id, el('span', { class: 'sr-only' }, named))];
  if (n.col !== 'done') kids.push(el('div', { class: 'sub' }, pipeSub(t, ps, byId, blocks)));
  const node = el('a', { class: cls.join(' '), style, 'data-id': t.id, href: '#task/' + encodeURIComponent(t.id),
    onclick: (ev) => { if (!ev.metaKey && !ev.ctrlKey && !ev.shiftKey && ev.button === 0) { ev.preventDefault(); pipeSelect(t.id); } } }, kids);
  if (blocks && owned) node.append(el('span', { class: 'ring', title: 'blocks ' + blocks + ' open tasks', 'aria-hidden': 'true' }, blocks));
  return node;
}

function pipeLaneHead(lane) {
  const info = snap.project_info.find((p) => p.name === lane.project) || { name: lane.project };
  const used = info.slots_used || 0;
  const max = info.max_parallel || 0;
  const slots = el('span', { class: 'slots' + (info.slots_note ? ' over' : ''), title: info.slots_note || used + ' of ' + max + ' slots used' });
  for (let i = 0; i < Math.max(max, used); i++) slots.append(el('span', { class: i < used ? 'on' : '' }));
  const chips = [slots, slotsLabel(info, 'muted')];
  if (info.host) chips.push(el('span', { class: 'chip' }, info.host));
  if (info.worker_kind) chips.push(el('span', { class: 'chip' }, info.worker_kind));
  for (const l of snap.locks.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip lock' + (l.stale ? ' stale' : ''), title: 'merge lock held by ' + l.holder }, 'lock ' + l.holder));
  }
  for (const h of snap.holds.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip hold', title: h.reason }, h.kind + ' hold'));
  }
  if (info.paused) chips.push(el('span', { class: 'chip hold' }, 'paused'));
  const head = el('div', { class: 'lanehead', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('h2', {}, lane.project), el('span', { class: 'meta' }, chips));
  if (info.why_nothing) head.append(el('p', { class: 'why-nothing' }, info.why_nothing));
  return head;
}

// pipeCompactLane is the one row of a project without open work: name, last merge, a click expands it.
function pipeCompactLane(lane) {
  const info = snap.project_info.find((p) => p.name === lane.project) || { name: lane.project };
  const merged = lane.lastMerge ? 'last merge ' + Pipeline.agoLabel(lane.lastMerge, Date.now()) : 'nothing merged yet';
  return el('div', { class: 'lane compact', 'data-project': lane.project, style: 'top:' + lane.y + 'px;height:' + lane.h + 'px' },
    el('button', { class: 'lanehead', type: 'button', 'aria-expanded': 'false', style: '--pc:var(--pal-' + (info.color || 'blue') + ')',
      onclick: () => { pipeIdle.toggle(lane.project); render(); } },
    el('h2', {}, lane.project), el('span', { class: 'muted' }, 'idle · ' + merged), el('span', { class: 'muted' }, ' · show')));
}

// pipeEdge draws the wait from the waiting task to its dependency, arrowhead on the dependency.
function pipeEdge(e, pos) {
  const me = pos.get(e.from);
  const dep = pos.get(e.to);
  const h = (n) => n.h || 70;
  let d;
  if (dep.x === me.x) {
    d = 'M' + (me.x + 24) + ' ' + me.y + ' L' + (me.x + 24) + ' ' + (dep.y + h(dep));
  } else if (dep.x > me.x) {
    d = 'M' + (me.x + me.w) + ' ' + (me.y + h(me) / 2) + ' L' + dep.x + ' ' + (dep.y + h(dep) / 2);
  } else {
    const x1 = me.x;
    const x2 = dep.x + dep.w;
    d = 'M' + x1 + ' ' + (me.y + h(me) / 2) + ' C' + (x1 - 30) + ' ' + (me.y + h(me) / 2) + ' ' + (x2 + 30) + ' ' + (dep.y + h(dep) / 2) + ' ' + x2 + ' ' + (dep.y + h(dep) / 2);
  }
  return pipeSvg('path', { d, class: 'edge ' + e.cls, 'marker-end': 'url(#ah' + (e.cls ? '-' + e.cls : '') + ')', 'data-from': e.from, 'data-to': e.to });
}

function renderPipeline() {
  if (pipePhone()) return renderPipelinePhone();
  const L = Pipeline.layout(snap, { doneOpen: pipeDone.set, queuedOpen: pipeQueued.set, backlogOpen: pipeBacklog.set, idleOpen: pipeIdle.set });
  pipeTasks = L.byId;
  const old = document.getElementById('pipe');
  const keep = old ? { left: old.scrollLeft, x: window.scrollX, y: window.scrollY } : null;
  if (L.nodes.length === 0) return [el('p', { class: 'muted' }, 'Nothing is in the pipeline.')];
  const gateLevel = needsItems(snap).length - (L.cols.find((c) => c.key === 'owner') || { count: 0 }).count;
  const head = el('div', { class: 'colhead' }, L.cols.map((c) => el('div', { style: 'width:' + c.w + 'px',
    title: c.key === 'owner' && gateLevel > 0 ? gateLevel + ' more wait at the gate or project level' : null }, c.label, el('span', { class: 'c' }, c.count))));
  const canvas = el('div', { class: 'canvas', style: 'width:' + L.W + 'px;height:' + L.H + 'px' });
  // Each lane is followed by its nodes, column by column and top to bottom: the reading and tab order.
  const order = (a, b) => a.x - b.x || a.y - b.y;
  for (const lane of L.lanes) {
    if (lane.compact) { canvas.append(pipeCompactLane(lane)); continue; }
    canvas.append(el('div', { class: 'lane', 'data-project': lane.project, style: 'top:' + lane.y + 'px;height:' + lane.h + 'px' },
      L.cols.map((c) => el('div', { class: 'colbg', style: 'left:' + (c.x + c.w - 1) + 'px' })), pipeLaneHead(lane)));
    for (const n of L.nodes.filter((x) => x.project === lane.project).sort(order)) canvas.append(pipeNode(n, L.byId));
  }
  const svg = pipeSvg('svg', { class: 'edges', width: L.W, height: L.H });
  const defs = pipeSvg('defs');
  for (const k of ['', 'hot', 'dead']) {
    const m = pipeSvg('marker', { id: 'ah' + (k ? '-' + k : ''), class: k, viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto' });
    m.append(pipeSvg('path', { d: 'M1 1 L9 5 L1 9 z' }));
    defs.append(m);
  }
  svg.append(defs);
  canvas.append(svg);
  const scaler = el('div', { class: 'scaler' }, head, canvas);
  const pipe = el('div', { class: 'pipe' + (pipeSel ? ' with-drawer' : ''), id: 'pipe' }, scaler);
  pipeAfterRender(pipe, scaler, canvas, svg, L, keep);
  return [pipe];
}

// pipeAfterRender scales the canvas to the page width and draws the edges once the nodes have their height.
function pipeAfterRender(pipe, scaler, canvas, svg, L, keep) {
  requestAnimationFrame(() => {
    const pos = new Map();
    for (const n of canvas.querySelectorAll('.node')) {
      const id = n.dataset.foldId || n.dataset.id;
      pos.set(id, { x: n.offsetLeft, y: n.offsetTop, w: n.offsetWidth, h: n.offsetHeight });
    }
    for (const e of L.edges) if (pos.has(e.from) && pos.has(e.to)) svg.append(pipeEdge(e, pos));
    const zoom = Math.min(1, Math.max(PIPE_MIN_ZOOM, (pipe.clientWidth - 2) / L.W));
    scaler.style.transform = 'scale(' + zoom + ')';
    scaler.style.width = L.W + 'px';
    pipe.style.height = Math.ceil((L.H + 40) * zoom) + 'px';
    pipe.dataset.zoom = String(zoom);
    if (keep) { pipe.scrollLeft = keep.left; window.scrollTo(keep.x, keep.y); }
    pipe.dataset.ready = 'true';
  });
}
