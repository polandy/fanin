import { actionProjectMenu } from './actions.js';
import { Pipeline, stateColor, stateLabel, whyText } from './pipeline.js';
import { pipePhone, renderPipelinePhone } from './pipeline-phone.js';
import { pipeSel, pipeSelect, setPipeTasks } from './pipeline-drawer.js';
import { gateBrief } from './gatephase.js';
import { pauseText, stateAge, timeEl } from './times.js';
import { insightFit, renderInsight } from './insight.js';
import { el, render, snap, snapIndex } from './app.js';
import { vfChip } from './verify.js';
import { fmChip } from './formal.js';
import { queueHref } from './queueview.js';
import { prChip } from './prchip.js';
import { rankText } from './hostload.js';
import { KEY, KEYED, patch } from './keyed.js';
// The pipeline view: draws Pipeline.layout of the snapshot as a flow board (docs/dev/mockups/pipeline/concept.md,
// SCENARIOS UI-R41); pipeline-drawer.js is the inspector beside it.

const PIPE_SVG_NS = 'http://www.w3.org/2000/svg';
// DONE_RANGE is the Stats range the Done rail's drill-down opens.
const DONE_RANGE = '24h';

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

const pillOf = (t, ps) => el('span', { class: 'pill', style: '--sc:var(--s-' + stateColor(ps) + ');--sb:var(--s-' + stateColor(ps) + '-bg)' }, Pipeline.pillLabel(t, ps));

// pipeNode is a task card: the pill (a gating card's is the daemon's phase word), the PR, the title on up to three
// lines and the sub line with the reason and the age. It carries no button (UI-R22).
function pipeNode(t, byId) {
  const ps = Pipeline.pillState(t, byId);
  const blocks = Pipeline.openDownstream(t.id, byId).length;
  const cls = ['node', 'p-' + ps];
  const owned = Pipeline.isStuck(t);
  if (owned) cls.push('stuck');
  else if (t.attention || Pipeline.isGateRed(ps) || Pipeline.isGateWatch(ps)) cls.push('watch');
  if (t.id === pipeSel) cls.push('sel');
  // The name comes from the content: title first, then state and id from the hidden text; the pill only repeats them.
  const top = el('div', { class: 'top', 'aria-hidden': 'true' }, pillOf(t, ps), prChip(t));
  const age = stateAge(t);
  const kids = [top, el('div', { class: 'ti' }, t.title || t.id, el('span', { class: 'sr-only' }, pipeName(t, ps, blocks))),
    el('div', { class: 'sub' }, pipeSub(t, ps, byId, blocks), age ? ' · ' : null, age)];
  const node = el('a', { class: cls.join(' '), 'data-id': t.id, [KEY]: 't:' + t.id, href: '#task/' + encodeURIComponent(t.id), onclick: pipeClick(t.id) }, kids);
  if (blocks && owned) node.append(el('span', { class: 'ring', title: 'blocks ' + blocks + ' open tasks', 'aria-hidden': 'true' }, blocks));
  return node;
}

// railQueued is the Queued rail of a lane: the count, the next task, why the rest waits, and the way to the Queue view.
function railQueued(lane) {
  const q = lane.queued;
  const next = q.next;
  return el('div', { class: 'rail-card', [KEY]: 'rq', 'data-rail': 'queued' },
    el('div', { class: 'rail-n' }, el('b', {}, String(q.count)), ' queued'),
    next ? el('a', { class: 'rail-next', [KEY]: 'next:' + next.id, 'data-id': next.id, href: '#task/' + encodeURIComponent(next.id), onclick: pipeClick(next.id) },
      el('span', { class: 'rail-k' }, 'next'), el('span', { class: 'ti' }, next.title || next.id)) : null,
    q.count > 1 && q.why.length ? el('div', { class: 'fold-why' }, whyText(q.why)) : null,
    q.backlog ? el('div', { class: 'fold-why' }, q.backlog + ' backlog') : null,
    q.count || q.backlog ? el('a', { class: 'rail-go', href: queueHref(lane.project) }, 'Open in Queue →') : null);
}

// railDone is the Done rail of a lane: the count, the newest merge and the way to the merged drill-down of Stats.
function railDone(lane) {
  const d = lane.done;
  return el('div', { class: 'rail-card', [KEY]: 'rd', 'data-rail': 'done' },
    el('div', { class: 'rail-n' }, el('b', {}, String(d.count)), ' done'),
    d.newest ? el('div', { class: 'rail-last' }, el('span', { class: 'rail-k' }, 'last'), el('span', { class: 'ti' }, d.newest.title || d.newest.id)) : null,
    d.last ? el('div', { class: 'fold-why' }, timeEl(d.last)) : null,
    d.count ? el('a', { class: 'rail-go', href: '#stats/merged?' + new URLSearchParams({ range: DONE_RANGE, project: lane.project }) }, 'Merged →') : null);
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
  if (rankText(info)) chips.push(el('span', { class: 'chip rank', title: 'a top-ranked project takes a host\'s free slot first' }, rankText(info)));
  if (info.worker_kind) chips.push(el('span', { class: 'chip' }, info.worker_kind));
  for (const l of snap.locks.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip lock' + (l.stale ? ' stale' : ''), title: 'merge lock held by ' + l.holder }, 'lock ' + l.holder));
  }
  for (const h of snap.holds.filter((x) => x.project === lane.project)) {
    chips.push(el('span', { class: 'chip hold', title: h.reason }, h.kind + ' hold'));
  }
  if (info.paused) chips.push(el('span', { class: 'chip hold', title: pauseText(info) }, pauseText(info)));
  const head = el('div', { class: 'lanehead', [KEY]: 'head', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('h2', {}, lane.project), el('span', { class: 'meta' }, chips), actionProjectMenu(lane.project, !!info.paused));
  if (info.why_nothing) head.append(el('p', { class: 'why-nothing' }, info.why_nothing));
  return head;
}

// pipeCompactLane is the one row of a project without open work: name, last merge, a click expands it.
function pipeCompactLane(lane) {
  const info = snap.project_info.find((p) => p.name === lane.project) || { name: lane.project };
  const merged = lane.lastMerge ? ['last merge ', timeEl(lane.lastMerge)] : 'nothing merged yet';
  return el('div', { class: 'lane compact', 'data-project': lane.project, [KEY]: 'lane:' + lane.project },
    el('button', { class: 'lanehead', type: 'button', 'aria-expanded': 'false', style: '--pc:var(--pal-' + (info.color || 'blue') + ')',
      onclick: () => { pipeIdle.toggle(lane.project); render(); } },
    el('h2', {}, lane.project), el('span', { class: 'muted' }, 'idle · ', merged), el('span', { class: 'muted' }, ' · show')));
}

// pipeLane is a project's lane: its head, the Needs-you band when a task waits for the owner, then one row of the
// four columns. A centre column without a task says so in one muted line.
function pipeLane(lane, byId) {
  const band = lane.band.length ? el('div', { class: 'band-row', [KEY]: 'band', [KEYED]: true },
    el('div', { class: 'band-h', [KEY]: 'bh' }, 'Needs you', el('span', { class: 'c' }, String(lane.band.length))),
    el('div', { class: 'band-cards', [KEY]: 'bc', [KEYED]: true }, lane.band.map((t) => pipeNode(t, byId)))) : null;
  const cells = Pipeline.COLUMNS.map((c) => {
    let kids;
    if (c.key === 'queued') kids = [railQueued(lane)];
    else if (c.key === 'done') kids = [railDone(lane)];
    else kids = lane.cells[c.key].length ? lane.cells[c.key].map((t) => pipeNode(t, byId)) : [el('p', { class: 'cell-empty', [KEY]: 'empty' }, c.empty)];
    return el('div', { class: 'cell c-' + c.key, [KEY]: 'cell:' + c.key, [KEYED]: true, 'data-col': c.key }, kids);
  });
  return el('div', { class: 'lane', 'data-project': lane.project, [KEY]: 'lane:' + lane.project, [KEYED]: true },
    pipeLaneHead(lane), band, el('div', { class: 'cells', [KEY]: 'cells', [KEYED]: true }, cells));
}

// pipeEdge draws the wait from the waiting task to its dependency, arrowhead on the dependency.
function pipeEdge(e, pos) {
  const d = Pipeline.edgePath(e, pos);
  return pipeSvg('path', { d, class: 'edge ' + e.cls, 'marker-end': 'url(#ah' + (e.cls ? '-' + e.cls : '') + ')', 'data-from': e.from, 'data-to': e.to });
}

// pipeIdleRow lists the projects without a lane as chips after the last lane.
function pipeIdleRow(idle) {
  const chips = idle.map((name) => {
    const info = snap.project_info.find((p) => p.name === name) || { name };
    return el('span', { class: 'idle-chip', title: info.max_parallel > 0 ? '0 of ' + info.max_parallel + ' slots' : null },
      el('span', { class: 'dot', style: 'background:var(--pal-' + (info.color || 'blue') + ')' }), name);
  });
  return el('div', { class: 'idle-projects', [KEY]: 'idle', style: 'min-height:' + Pipeline.COMPACT_H + 'px' }, 'Idle:', ...chips);
}

const EMPTY_PIPELINE = 'Nothing is in the pipeline. No project has an open task; add one with fanin task add.';

export function renderPipeline() {
  if (pipePhone()) return renderPipelinePhone();
  const L = Pipeline.layout(snap, { idleOpen: pipeIdle.set });
  setPipeTasks(L.byId);
  const old = document.getElementById('pipe');
  const strip = renderInsight();
  if (!L.lanes.some((l) => !l.compact)) {
    requestAnimationFrame(() => insightFit(strip));
    return [strip, el('p', { class: 'muted' }, EMPTY_PIPELINE), ...(L.idle.length ? [pipeIdleRow(L.idle)] : [])];
  }
  const head = el('div', { class: 'colhead', [KEY]: 'colhead' }, L.cols.map((c) => el('div', { 'data-col': c.key }, c.label, el('span', { class: 'c' }, c.count))));
  const canvas = el('div', { class: 'canvas', [KEY]: 'canvas', [KEYED]: true });
  // Lane by lane, band first, then column by column and top to bottom: the reading and tab order.
  for (const lane of L.lanes) canvas.append(lane.compact ? pipeCompactLane(lane) : pipeLane(lane, L.byId));
  if (L.idle.length) canvas.append(pipeIdleRow(L.idle));
  const svg = pipeSvg('svg', { class: 'edges', [KEY]: 'edges', 'aria-hidden': 'true' });
  const defs = pipeSvg('defs');
  for (const k of ['', 'hot', 'dead']) {
    const m = pipeSvg('marker', { id: 'ah' + (k ? '-' + k : ''), class: k, viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto' });
    m.append(pipeSvg('path', { d: 'M1 1 L9 5 L1 9 z' }));
    defs.append(m);
  }
  svg.append(defs);
  canvas.append(svg);
  const fresh = el('div', { class: 'pipe', id: 'pipe', [KEYED]: true }, head, canvas);
  // The live pipe takes the fresh build: only changed rows are replaced (UI-R39).
  const pipe = patch(old, fresh);
  pipeAfterRender(pipe, L, strip);
  return [strip, pipe];
}

// pipeGoTo scrolls a task's card or a project's lane head into view and selects the task; a task off the board (queued)
// is selected in the inspector only.
export function pipeGoTo({ task, project }) {
  const n = document.querySelector(task ? '#pipe .node[data-id="' + CSS.escape(task.id) + '"]'
    : '#pipe .lane[data-project="' + CSS.escape(project) + '"] .lanehead');
  if (n) n.scrollIntoView({ block: 'center', inline: 'nearest' });
  if (task) pipeSelect(task.id);
}

// pipeAfterRender draws the edges between the measured cards once they have their size.
function pipeAfterRender(pipe, L, strip) {
  requestAnimationFrame(() => {
    insightFit(strip);
    const canvas = pipe.querySelector('.canvas');
    const svg = canvas.querySelector('svg.edges');
    const origin = canvas.getBoundingClientRect();
    const pos = new Map();
    for (const n of canvas.querySelectorAll('.node')) {
      const r = n.getBoundingClientRect();
      pos.set(n.dataset.id, { x: r.left - origin.left, y: r.top - origin.top, w: r.width, h: r.height });
    }
    for (const p of svg.querySelectorAll('path.edge')) p.remove();
    svg.setAttribute('width', canvas.clientWidth);
    svg.setAttribute('height', canvas.clientHeight);
    for (const e of L.edges) if (pos.has(e.from) && pos.has(e.to)) svg.append(pipeEdge(e, pos));
    pipe.dataset.ready = 'true';
  });
}
