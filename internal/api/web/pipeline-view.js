import { actionProjectMenu } from './actions.js';
import { Pipeline, stateColor, stateLabel, whyText } from './pipeline.js';
import { pipePhone, renderPipelinePhone } from './pipeline-phone.js';
import { pipeReveal, pipeSel, pipeSelect, setPipeOnSelect, setPipeTasks } from './pipeline-drawer.js';
import { gateBrief } from './gatephase.js';
import { needsItems } from './pipeline-review.js';
import { pauseText, stateAge, timeEl } from './times.js';
import { insightFit, renderInsight } from './insight.js';
import { el, render, snap, snapIndex } from './app.js';
import { vfChip } from './verify.js';
import { fmChip } from './formal.js';
import { queueHref } from './queueview.js';
import { prChip } from './prchip.js';
import { KEY, KEYED, patch } from './keyed.js';
// The pipeline view: draws Pipeline.layout of the snapshot (docs/dev/mockups/pipeline/concept.md); pipeline-drawer.js opens a node.

const PIPE_SVG_NS = 'http://www.w3.org/2000/svg';
const PIPE_BORDERS = 2; // the left and right border of .pipe
const QROW_PAD = 8;

// foldSet is the set of projects whose fold is open; it is remembered in localStorage under its name.
export function foldSet(name) {
  const key = 'fanin.pipeline.folds.' + name; // a literal: pipeline-phone calls this before this module's consts exist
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

// slotsText says "slots full" when every slot is taken, else "n of m slots"; running fix-lane tasks pass the limit and are
// counted apart ("1 of 1 slots · 1 fix"), so they do not read as an overrun.
function slotsText(used, max, fix) {
  if (fix > 0) return used - fix + ' of ' + max + ' slots · ' + fix + ' fix';
  return max > 0 && used === max ? 'slots full' : used + ' of ' + max + ' slots';
}

// fixRunning counts the project's running fix-lane tasks, at most the slots in use.
function fixRunning(info, used) {
  const n = snap.tasks.filter((t) => t.project === info.name && t.fix_lane && t.state === 'running').length;
  return Math.min(n, used);
}

// slotsLabel is slotsText; over capacity it takes the warning color and the daemon's reason as its tooltip (D9).
export function slotsLabel(info, cls) {
  const used = info.slots_used || 0;
  const fix = fixRunning(info, used);
  const over = !!info.slots_note && used - fix > (info.max_parallel || 0);
  return el('span', { class: cls + (over ? ' over' : ''), title: info.slots_note || '' }, slotsText(used, info.max_parallel || 0, fix));
}

// prsText is "PRs 4/4" (plus "· N parked"); empty when the project has no active PR limit.
export function prsText(info, withParked) {
  if (!info.max_active_prs) return '';
  const parked = withParked && info.parked_prs > 0 ? ' · ' + info.parked_prs + ' parked' : '';
  return 'PRs ' + (info.active_prs || 0) + '/' + info.max_active_prs + parked;
}
// milestoneChip is the project's open milestone, "m3 active 4/7", or null when it has none (SCENARIOS MS-14).
export function milestoneChip(project, cls) {
  const m = (snap.milestones || []).find((x) => x.project === project && x.state !== 'planned');
  if (!m) return null;
  const eta = m.forecast_days > 0 ? ', about ' + Math.ceil(m.forecast_days) + ' days left' : '';
  return el('span', { class: cls + ' milestone ' + m.state, title: m.title + ': ' + m.goal + eta },
    m.id.slice(project.length + 1) + ' ' + m.state + ' ' + m.done + '/' + m.total);
}
export const prsFull = (info) => !!info.max_active_prs && (info.active_prs || 0) >= info.max_active_prs;
const PRS_FULL_TITLE = 'PR limit reached: queued tasks wait until a PR merges';

function foldLabel(n) {
  return n.count + ' queued tasks hidden' + (n.why.length ? ': ' + whyText(n.why).replaceAll(' · ', ', ') : '') + '. Show';
}

function pipeSvg(tag, attrs) {
  const n = document.createElementNS(PIPE_SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, v);
  return n;
}

// pipeSub is the one line under the title: why the task waits, or what it does.
export function pipeSub(t, ps, byId, blocks) {
  const run = snapIndex().lastRunByTask.get(t.id);
  if (t.attention && t.attention.owner && t.attention.kind !== 'go') return t.attention.reason;
  if (t.state === 'running') return run ? 'run ' + run.number + (run.agent ? ' · ' + run.agent : '') : 'starting';
  if (Pipeline.isGateRed(ps)) return stateLabel(ps) + (blocks ? ' · blocks ' + blocks : '');
  if (ps === 'ready') return 'your go';
  if (t.state === 'gating') return gateBrief(t.gate);
  if (t.state === 'post_merge') return 'merge in flight';
  if (t.state === 'needs_owner') return 'asks you';
  if (t.state === 'failed') return 'run ' + (run ? run.state.replace('_', ' ') : 'failed') + (blocks ? ' · blocks ' + blocks : '');
  if (t.state === 'paused') return 'paused';
  if (t.state === 'backlog') return 'an idea, not picked';
  if (t.waiting) return t.waiting.short;
  if (ps === 'blocked') return 'after ' + t.after.filter((a) => byId.has(a)).join(', ');
  return 'starts when a worker slot is free';
}

// pipeName is what a screen reader adds after the title: state, id and the open tasks it blocks.
const pipeName = (t, ps, blocks) => ', ' + Pipeline.pillLabel(t, ps) + ', ' + t.id + (blocks ? ', blocks ' + blocks : '');

// pipeClick selects the task on a plain click; a modified click follows the link.
const pipeClick = (id) => (ev) => { if (!ev.metaKey && !ev.ctrlKey && !ev.shiftKey && ev.button === 0) { ev.preventDefault(); pipeSelect(id); } };

const capital = (s) => s.charAt(0).toUpperCase() + s.slice(1);

// pipeQueue is the open queue of a lane: a head per cause group, one compact row per task, a link to the Queue view last.
function pipeQueue(q, rows, byId, project) {
  const at = (x, y, w) => 'left:' + (x - q.x) + 'px;top:' + (y - q.y) + 'px;width:' + w + 'px';
  const kids = [];
  for (const g of q.groups) {
    kids.push(el('div', { class: 'qhead', style: at(q.x, g.y, q.w) }, capital(g.label) + ' · ' + g.count + (g.waitKind ? ' · ' + g.waitKind : '')));
    for (const id of g.ids) {
      const n = rows.get(id);
      const t = n.task;
      const ps = Pipeline.pillState(t, byId);
      kids.push(el('a', { class: 'qrow' + (t.id === pipeSel ? ' sel' : ''), [KEY]: 't:' + t.id, style: at(n.x, n.y, n.w) + ';padding-left:' + (QROW_PAD + n.depth * Pipeline.QINDENT) + 'px',
        'data-id': t.id, 'data-group': g.key, href: '#task/' + encodeURIComponent(t.id), 'aria-label': (t.title || t.id) + pipeName(t, ps, Pipeline.openDownstream(t.id, byId).length),
        onclick: pipeClick(t.id) }, el('span', { class: 'qid' }, t.id), prChip(t), el('span', { class: 'qti' }, t.title || t.id)));
    }
  }
  kids.push(el('a', { class: 'qv-link', [KEY]: 'qv', href: queueHref(project) }, 'Open in Queue →'));
  return el('div', { class: 'qblock', [KEY]: 'queue:' + project, [KEYED]: true, style: 'left:' + q.x + 'px;top:' + q.y + 'px;width:' + q.w + 'px;height:' + q.h + 'px' }, kids);
}

function pipeNode(n, byId, doneTop) {
  const style = 'left:' + n.x + 'px;top:' + n.y + 'px;width:' + n.w + 'px';
  if (n.fold) {
    const queued = n.fold === 'queued';
    const backlog = n.fold === 'backlog';
    const fold = queued ? pipeQueued : backlog ? pipeBacklog : pipeDone;
    return el('button', { class: 'node fold' + (queued ? ' queued-fold' : '') + (backlog ? ' backlog-fold' : ''), style, 'aria-expanded': String(n.open), 'data-fold': n.project, [KEY]: 'fold:' + n.id,
      'aria-label': queued && !n.open ? foldLabel(n) : null,
      'data-fold-id': n.id, onclick: () => { fold.toggle(n.project); render(); } },
    (queued ? '+' + n.count + ' queued' : backlog ? n.count + ' backlog' : n.count + ' done'), el('span', { class: 'muted' }, n.open ? ' · hide' : ' · show'),
    queued && !n.open && n.why.length ? el('span', { class: 'fold-why' }, whyText(n.why)) : null);
  }
  const t = n.task;
  const ps = Pipeline.pillState(t, byId);
  const blocks = Pipeline.openDownstream(t.id, byId).length;
  const cls = ['node', 'p-' + ps];
  if (n.col === 'done') cls.push('done');
  const owned = Pipeline.isStuck(t);
  if (owned) cls.push('stuck');
  else if (t.attention || Pipeline.isGateRed(ps) || Pipeline.isGateWatch(ps)) cls.push('watch');
  if (t.id === pipeSel) cls.push('sel');
  // The name comes from the content: title first, then state and id from the hidden text; the pill only repeats them.
  const top = el('div', { class: 'top', 'aria-hidden': 'true' },
    el('span', { class: 'pill', style: '--sc:var(--s-' + stateColor(ps) + ');--sb:var(--s-' + stateColor(ps) + '-bg)' }, Pipeline.pillLabel(t, ps)),
    prChip(t));
  const kids = [top, el('div', { class: 'ti', title: t.title }, t.title || t.id, el('span', { class: 'sr-only' }, pipeName(t, ps, blocks)))];
  if (n.col !== 'done') {
    const age = t.state === 'queued' || t.state === 'backlog' ? null : stateAge(t);
    kids.push(el('div', { class: 'sub' }, pipeSub(t, ps, byId, blocks), age ? ' · ' : null, age));
  }
  const node = el('a', { class: cls.join(' '), style, 'data-id': t.id, [KEY]: 't:' + t.id, href: '#task/' + encodeURIComponent(t.id),
    onclick: pipeClick(t.id) }, kids);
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
  if (info.max_active_prs) {
    const full = prsFull(info);
    chips.push(el('span', { class: 'chip prs' + (full ? ' full' : ''), title: full ? PRS_FULL_TITLE : 'open PRs of the limit' }, prsText(info, true)));
  }
  const ms = milestoneChip(lane.project, 'chip');
  if (ms) chips.push(ms);
  const vf = vfChip(lane.project, 'chip');
  if (vf) chips.push(vf);
  chips.push(fmChip(lane.project));
  if (info.host) chips.push(el('span', { class: 'chip' }, info.host));
  if (info.worker_kind) chips.push(el('span', { class: 'chip' }, info.worker_kind));
  for (const l of snap.locks.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip lock' + (l.stale ? ' stale' : ''), title: 'merge lock held by ' + l.holder }, 'lock ' + l.holder));
  }
  for (const h of snap.holds.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip hold', title: h.reason }, h.kind + ' hold'));
  }
  if (info.paused) chips.push(el('span', { class: 'chip hold', title: pauseText(info) }, pauseText(info)));
  const head = el('div', { class: 'lanehead', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('h2', {}, lane.project), el('span', { class: 'meta' }, chips), actionProjectMenu(lane.project, !!info.paused));
  if (info.why_nothing) head.append(el('p', { class: 'why-nothing' }, info.why_nothing));
  return head;
}

// pipeCompactLane is the one row of a project without open work: name, last merge, a click expands it.
function pipeCompactLane(lane) {
  const info = snap.project_info.find((p) => p.name === lane.project) || { name: lane.project };
  const merged = lane.lastMerge ? ['last merge ', timeEl(lane.lastMerge)] : 'nothing merged yet';
  return el('div', { class: 'lane compact', 'data-project': lane.project, [KEY]: 'lane:' + lane.project, style: 'top:' + lane.y + 'px;height:' + lane.h + 'px' },
    el('button', { class: 'lanehead', type: 'button', 'aria-expanded': 'false', style: '--pc:var(--pal-' + (info.color || 'blue') + ')',
      onclick: () => { pipeIdle.toggle(lane.project); render(); } },
    el('h2', {}, lane.project), el('span', { class: 'muted' }, 'idle · ', merged), el('span', { class: 'muted' }, ' · show')));
}

// pipeEdge draws the wait from the waiting task to its dependency, arrowhead on the dependency.
function pipeEdge(e, pos) {
  const d = Pipeline.edgePath(e, pos);
  return pipeSvg('path', { d, class: 'edge ' + e.cls + (e.q ? ' q' : ''), 'marker-end': 'url(#ah' + (e.cls ? '-' + e.cls : '') + ')', 'data-from': e.from, 'data-to': e.to });
}

// pipeWidth is the inner width of the pipeline box: what an open queue's columns fit into.
function pipeWidth() {
  const m = document.getElementById('main');
  const cs = getComputedStyle(m);
  return m.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight) - PIPE_BORDERS;
}

// pipeQEdges holds the edges of compact rows and the measured positions; only the selected task's are drawn.
let pipeQEdges = { edges: [], pos: new Map(), svg: null };

function drawQueueEdges() {
  const { edges, pos, svg } = pipeQEdges;
  if (!svg || !svg.isConnected) return;
  for (const p of svg.querySelectorAll('path.edge.q')) p.remove();
  for (const e of edges) if ((e.from === pipeSel || e.to === pipeSel) && pos.has(e.from) && pos.has(e.to)) svg.append(pipeEdge(e, pos));
}
setPipeOnSelect(drawQueueEdges);

// pipeIdleRow lists the projects without a lane as chips after the last lane.
function pipeIdleRow(idle, y) {
  const chips = idle.map((name) => {
    const info = snap.project_info.find((p) => p.name === name) || { name };
    return el('span', { class: 'idle-chip', title: info.max_parallel > 0 ? '0 of ' + info.max_parallel + ' slots' : null },
      el('span', { class: 'dot', style: 'background:var(--pal-' + (info.color || 'blue') + ')' }), name);
  });
  return el('div', { class: 'idle-projects' + (y === null ? ' flow' : ''), [KEY]: 'idle', style: (y === null ? '' : 'top:' + y + 'px;') + 'height:' + Pipeline.COMPACT_H + 'px' }, 'Idle:', ...chips);
}

export function renderPipeline() {
  if (pipePhone()) return renderPipelinePhone();
  const L = Pipeline.layout(snap, { doneOpen: pipeDone.set, queuedOpen: pipeQueued.set, backlogOpen: pipeBacklog.set, idleOpen: pipeIdle.set, width: pipeWidth() });
  setPipeTasks(L.byId);
  const old = document.getElementById('pipe');
  const keep = old ? { left: old.scrollLeft, x: window.scrollX, y: window.scrollY, widths: old.dataset.widths } : null;
  const strip = renderInsight();
  if (L.nodes.length === 0) {
    requestAnimationFrame(() => insightFit(strip));
    return [strip, el('p', { class: 'muted' }, 'Nothing is in the pipeline. No project has an open task; add one with fanin task add.'),
      ...(L.idle.length ? [pipeIdleRow(L.idle, null)] : [])];
  }
  const gateLevel = needsItems(snap).length - (L.cols.find((c) => c.key === 'owner') || { count: 0 }).count;
  const head = el('div', { class: 'colhead', [KEY]: 'colhead' }, L.cols.map((c) => el('div', { style: 'width:' + c.w + 'px', class: c.stub ? 'stub' + (c.count ? '' : ' zero') : null,
    title: c.stub ? c.label + ': empty' : c.key === 'owner' && gateLevel > 0 ? gateLevel + ' more wait at the gate or project level' : null }, c.label, el('span', { class: 'c' }, c.count))));
  const canvas = el('div', { class: 'canvas', [KEY]: 'canvas', [KEYED]: true, style: 'width:' + L.W + 'px;height:' + L.H + 'px' });
  // Each lane is followed by its nodes, column by column and top to bottom: the reading and tab order.
  const order = (a, b) => a.x - b.x || a.y - b.y;
  for (const lane of L.lanes) {
    if (lane.compact) { canvas.append(pipeCompactLane(lane)); continue; }
    canvas.append(el('div', { class: 'lane', 'data-project': lane.project, [KEY]: 'lane:' + lane.project, style: 'top:' + lane.y + 'px;height:' + lane.h + 'px' },
      L.cols.filter((c) => !c.stub).map((c) => el('div', { class: 'colbg', style: 'left:' + (c.x + c.w - 1) + 'px' })), pipeLaneHead(lane)));
    const mine = L.nodes.filter((x) => x.project === lane.project);
    for (const n of mine.filter((x) => !x.qrow).sort(order)) {
      canvas.append(pipeNode(n, L.byId));
      if (lane.queue && n.fold === 'queued') canvas.append(pipeQueue(lane.queue, new Map(mine.filter((x) => x.qrow).map((x) => [x.id, x])), L.byId, lane.project));
    }
  }
  if (L.idle.length) canvas.append(pipeIdleRow(L.idle, L.idleY));
  const svg = pipeSvg('svg', { class: 'edges', [KEY]: 'edges', width: L.W, height: L.H });
  const defs = pipeSvg('defs');
  for (const k of ['', 'hot', 'dead']) {
    const m = pipeSvg('marker', { id: 'ah' + (k ? '-' + k : ''), class: k, viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto' });
    m.append(pipeSvg('path', { d: 'M1 1 L9 5 L1 9 z' }));
    defs.append(m);
  }
  svg.append(defs);
  canvas.append(svg);
  const scaler = el('div', { class: 'scaler', [KEY]: 'scaler', [KEYED]: true }, head, canvas);
  const fresh = el('div', { class: 'pipe' + (pipeSel ? ' with-drawer' : ''), id: 'pipe', [KEYED]: true, 'data-widths': L.cols.map((c) => c.w).join(' ') }, scaler);
  // The live pipe takes the fresh build: only changed rows are replaced (UI-R39).
  const pipe = patch(old, fresh);
  pipeAfterRender(pipe, pipe.querySelector('.scaler'), pipe.querySelector('.canvas'), pipe.querySelector('svg.edges'), L, keep, strip);
  return [strip, pipe];
}

// pipeGoTo scrolls a task's node or a project's lane head to the centre and selects the task; a closed fold opens first.
export function pipeGoTo({ task, project }) {
  const find = () => document.querySelector(task ? '#pipe .node[data-id="' + CSS.escape(task.id) + '"], #pipe .qrow[data-id="' + CSS.escape(task.id) + '"]'
    : '#pipe .lane[data-project="' + CSS.escape(project) + '"] .lanehead');
  if (task && !find()) {
    const fold = task.stage === 'backlog' ? pipeBacklog : pipeQueued;
    if (!fold.set.has(task.project)) {
      fold.toggle(task.project);
      render();
      requestAnimationFrame(() => pipeGoTo({ task }));
      return;
    }
  }
  const n = find();
  if (!n) return;
  n.scrollIntoView({ block: 'center', inline: 'nearest' });
  if (task) pipeSelect(task.id);
}

// pipeAfterRender sizes the canvas (no zoom: the text keeps its size) and draws the edges once the nodes have their height.
function pipeAfterRender(pipe, scaler, canvas, svg, L, keep, strip) {
  requestAnimationFrame(() => {
    insightFit(strip);
    const pos = new Map();
    for (const n of canvas.querySelectorAll('.node')) {
      const id = n.dataset.foldId || n.dataset.id;
      pos.set(id, { x: n.offsetLeft, y: n.offsetTop, w: n.offsetWidth, h: n.offsetHeight });
    }
    for (const r of canvas.querySelectorAll('.qrow')) {
      pos.set(r.dataset.id, { x: r.offsetLeft + r.offsetParent.offsetLeft, y: r.offsetTop + r.offsetParent.offsetTop, w: r.offsetWidth, h: r.offsetHeight });
    }
    for (const e of L.edges) if (!e.q && pos.has(e.from) && pos.has(e.to)) svg.append(pipeEdge(e, pos));
    pipeQEdges = { edges: L.edges.filter((e) => e.q), pos, svg };
    drawQueueEdges();
    scaler.style.width = L.W + 'px';
    pipe.style.height = Math.ceil(L.H + 40) + 'px';
    if (keep) { pipe.scrollLeft = keep.left; window.scrollTo(keep.x, keep.y); }
    if (keep && pipeSel && keep.widths !== pipe.dataset.widths) pipeReveal(pipeSel);
    pipe.dataset.ready = 'true';
  });
}
