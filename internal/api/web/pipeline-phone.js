import { actionProjectMenu } from './actions.js';
import { gateBrief } from './gatephase.js';
import { PHONE_MAX_W, SPLIT_MIN_W, Pipeline, queuedWhy, stateColor, stateLabel, whyText } from './pipeline.js';
import { foldSet, milestoneChip, pipeSub, prsFull, prsText, slotsLabel } from './pipeline-view.js';
import { pipeSel, pipeSelect, setPipeTasks } from './pipeline-drawer.js';
import { reviewOpenAt } from './pipeline-review.js';
import { pauseText } from './times.js';
import { el, newestQuestion, render, snap } from './app.js';
import { vfChip } from './verify.js';
import { queueHref } from './queueview.js';
import { prChip } from './prchip.js';
// The pipeline view on a phone (docs/dev/mockups/pipeline/concept.md "Mobile"): one collapsible card per project
// instead of the graph. A row opens the same detail as a bottom sheet (pipeline-drawer.js).

const PHONE_QUERY = `(max-width: ${PHONE_MAX_W}px)`;
const SPLIT_QUERY = `(min-width: ${SPLIT_MIN_W}px) and (max-width: ${PHONE_MAX_W}px)`;
const phoneOpen = new Set();
const phoneDoneOpen = new Set();
const phoneQueuedOpen = new Set();
const phoneBacklogOpen = new Set();
const phoneChains = foldSet('phonechains');
let phoneInitial = true;

export const pipePhone = () => window.matchMedia(PHONE_QUERY).matches;
// pipeSplit is the tablet range: Now on the left, the task page on the right.
export const pipeSplit = () => window.matchMedia(SPLIT_QUERY).matches;

// phoneBucket puts an open task in exactly one summary count.
function phoneBucket(t, byId) {
  const ps = Pipeline.pillState(t, byId);
  const kind = t.attention && t.attention.kind;
  if (Pipeline.stageOf(t) === 'owner' || ps === 'ready') return 'you';
  if (Pipeline.isGateRed(ps) || kind === 'dead_wait') return 'stuck';
  if (t.state === 'running') return 'running';
  if (['gating', 'post_merge'].includes(t.state)) return 'gate';
  if (t.state === 'backlog') return 'backlog';
  return 'queued';
}

const PHONE_COUNTS = [['you', (n) => (n === 1 ? 'needs you' : 'need you')], ['stuck', () => 'being fixed'], ['running', () => 'running'],
  ['gate', () => 'in gate'], ['queued', () => 'queued'], ['backlog', () => 'backlog'], ['done', () => 'done']];

// prsLabel is the card's "PRs 4/4", warn-coloured at the limit; nothing without a limit.
const prsLabel = (info) => (info.max_active_prs ? el('span', { class: 'slotlbl prslbl' + (prsFull(info) ? ' full' : '') }, prsText(info, false)) : null);

// phoneChainOrder lists a chain with the task that waits above the task it waits for.
function phoneChainOrder(chain) {
  const ids = new Set(chain.map((t) => t.id));
  const out = [];
  const seen = new Set();
  const visit = (t) => {
    if (seen.has(t.id)) return;
    seen.add(t.id);
    for (const a of t.after) if (ids.has(a)) visit(chain.find((x) => x.id === a));
    out.push(t);
  };
  const byAge = [...chain].sort((a, b) => (Date.parse(a.created_at) || 0) - (Date.parse(b.created_at) || 0) || a.id.localeCompare(b.id));
  for (const t of byAge) visit(t);
  return out.reverse();
}

// phoneGo labels the row's one button by where it leads: it only navigates, never acts.
function phoneGo(t, ps) {
  if (t.state === 'needs_owner' && snap.questions.some((q) => q.task_id === t.id)) return 'Answer';
  if (ps === 'ready' || ps === 'undriven' || t.state === 'failed' || t.state === 'paused' || t.state === 'canceled') return 'Review';
  return 'Open';
}

function phoneReason(t, ps, byId, blocks) {
  const q = newestQuestion(t.id);
  return q ? q.question : pipeSub(t, ps, byId, blocks);
}

function phoneRow(t, byId, pos) {
  const ps = Pipeline.pillState(t, byId);
  const bucket = t.state === 'done' ? 'done' : phoneBucket(t, byId);
  const attention = bucket === 'you' || bucket === 'stuck';
  const blocks = Pipeline.openDownstream(t.id, byId).length;
  const cls = ['mrow', pos, 'b-' + bucket];
  if (t.id === pipeSel) cls.push('sel');
  const color = 'var(--s-' + stateColor(ps) + ')';
  return el('div', { class: cls.join(' '), 'data-id': t.id, style: '--dc:' + color },
    el('span', { class: 'rail' }, el('i', { class: t.state === 'running' || t.state === 'post_merge' ? 'run' : '' })),
    el('span', { class: 'mb' },
      el('span', { class: 'mt' }, t.title || t.id),
      el('span', { class: 'ms' },
        el('span', { class: 'pill', style: '--sc:' + color + ';--sb:var(--s-' + stateColor(ps) + '-bg)' }, Pipeline.pillLabel(t, ps)),
        prChip(t),
        attention && blocks ? el('span', { class: 'bad' }, 'blocks ' + blocks) : null),
      attention ? el('span', { class: 'why' }, phoneReason(t, ps, byId, blocks))
        : t.state === 'gating' ? el('span', { class: 'why wait' }, gateBrief(t.gate))
          : t.waiting && t.waiting.short ? el('span', { class: 'why wait' }, t.waiting.short) : null),
    el('button', { class: 'mgo', type: 'button', onclick: () => pipeSelect(t.id) }, phoneGo(t, ps)));
}

// phoneRows renders a rail: first, middle and last rows differ in where the rail line starts and ends.
function phoneRows(tasks, byId) {
  return tasks.map((t, i) => {
    const first = i === 0;
    const last = i === tasks.length - 1;
    return phoneRow(t, byId, first && last ? 'only' : first ? 'first' : last ? 'last' : '');
  });
}

// phoneChain folds a chain into one row, 'Chain · n tasks · next: <title>'; a tap lists its members (remembered per project).
function phoneChain(project, ordered, rows, byId) {
  const key = project + ':' + ordered[0].id;
  const open = phoneChains.set.has(key);
  const next = [...ordered].reverse().find((t) => phoneBucket(t, byId) === 'queued') || ordered[ordered.length - 1];
  const buckets = ordered.map((t) => phoneBucket(t, byId));
  const mark = buckets.includes('you') ? 'needs attention' : buckets.includes('stuck') ? 'being fixed' : '';
  const head = el('button', { class: 'chain-h chain-fold', type: 'button', 'aria-expanded': String(open),
    onclick: () => { phoneChains.toggle(key); render(); } },
  el('span', {}, 'Chain · ' + ordered.length + ' tasks · next: ' + (next.title || next.id)),
  mark ? el('span', { class: 'cmark ' + (buckets.includes('you') ? 'bad' : 'warn-text') }, mark) : null,
  el('span', { class: 'chev' + (open ? ' open' : '') }, '›'));
  return el('div', { class: 'chain' }, head, ...(open ? phoneRows(rows, byId) : []));
}

function phoneDoneFold(project, done, byId, nodes) {
  const open = phoneDoneOpen.has(project);
  const stub = el('button', { class: 'mstub', type: 'button', 'aria-expanded': String(open),
    onclick: () => { if (open) phoneDoneOpen.delete(project); else phoneDoneOpen.add(project); render(); } },
  el('span', { class: 'rail only' }, el('i')), done.count + ' done ✓ · ' + (open ? 'hide' : 'show'));
  return open ? [...phoneRows(nodes, byId), stub] : [stub];
}

// phoneBanners say what holds a project; their one button opens the item in review, where the action sits.
function phoneBanners(project, info) {
  const out = [];
  const open = (key) => () => reviewOpenAt(key);
  for (const h of snap.holds.filter((x) => x.project === project)) {
    out.push(el('div', { class: 'mbanner hold' }, el('span', {}, h.kind + ' hold · ' + h.reason),
      el('button', { type: 'button', onclick: open('hold:' + h.id) }, 'Open')));
  }
  for (const l of snap.locks.filter((x) => x.project === project)) {
    out.push(el('div', { class: 'mbanner lock' + (l.stale ? ' stale' : '') }, 'merge lock held by ' + l.holder + (l.stale ? ' (stale)' : '')));
  }
  if (info.paused) {
    out.push(el('div', { class: 'mbanner paused' }, el('span', {}, pauseText(info)),
      el('button', { type: 'button', onclick: open('paused:' + project) }, 'Open')));
  }
  return out;
}

function phoneCard(project, ctx) {
  const { byId, open, board } = ctx;
  const info = snap.project_info.find((p) => p.name === project) || { name: project };
  const mine = open.filter((t) => t.project === project);
  const done = { count: board ? board.done.count : 0 };
  const doneNodes = [...byId.values()].filter((t) => t.project === project && t.state === 'done');
  const counts = { you: 0, stuck: 0, running: 0, gate: 0, queued: 0, backlog: 0, done: done.count };
  for (const t of mine) counts[phoneBucket(t, byId)]++;
  const isOpen = phoneOpen.has(project);
  const holds = snap.holds.filter((h) => h.project === project).length;
  const marks = el('span', { class: 'mmarks' }, holds ? el('span', { class: 'bad' }, holds + ' hold') : null,
    snap.locks.some((l) => l.project === project) ? el('span', { class: 'lockmark' }, 'lock') : null,
    info.paused ? el('span', { class: 'pausemark' }, 'paused') : null);
  const sum = el('span', { class: 'msum' }, PHONE_COUNTS.filter(([k]) => counts[k] > 0).map(([k, label]) =>
    el('span', { class: 'mc ' + k }, el('i'), counts[k] + ' ' + label(counts[k]))));
  const head = el('button', { class: 'mproj-h', type: 'button', 'aria-expanded': String(isOpen), onclick: () => {
    if (phoneOpen.has(project)) phoneOpen.delete(project); else phoneOpen.add(project);
    render();
  } }, el('span', { class: 'mph', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('h2', {}, project), marks, milestoneChip(project, 'slotlbl'), el('span', { class: 'grow' }),
    slotsLabel(info, 'slotlbl'), prsLabel(info), el('span', { class: 'chev' + (isOpen ? ' open' : '') }, '›')), sum);
  const card = el('section', { class: 'card mproj' + (isOpen ? ' open' : ''), 'data-project': project }, head);
  if (!isOpen) return card;
  card.append(...phoneBanners(project, info), el('div', { class: 'acts mproj-acts' }, actionProjectMenu(project, !!info.paused), vfChip(project, 'chip')));
  const showQueued = phoneQueuedOpen.has(project);
  const showBacklog = phoneBacklogOpen.has(project);
  const shown = (t) => phoneBucket(t, byId) === 'backlog' ? showBacklog : showQueued || phoneBucket(t, byId) !== 'queued';
  const chains = Pipeline.chainsOf(mine);
  for (const c of chains.filter((x) => x.length > 1)) {
    const ordered = phoneChainOrder(c);
    const rows = ordered.filter(shown);
    if (!rows.length) continue;
    card.append(phoneChain(project, ordered, rows, byId));
  }
  const singles = chains.filter((x) => x.length === 1).flat().filter(shown).sort((a, b) => Pipeline.STAGES.indexOf(Pipeline.stageOf(a)) - Pipeline.STAGES.indexOf(Pipeline.stageOf(b)));
  if (singles.length) card.append(el('div', { class: 'chain singles' }, ...singles.map((t) => phoneRow(t, byId, 'only'))));
  if (counts.queued > 0) {
    card.append(el('div', { class: 'chain singles' }, el('button', { class: 'mstub', type: 'button', 'aria-expanded': String(showQueued),
      onclick: () => { if (showQueued) phoneQueuedOpen.delete(project); else phoneQueuedOpen.add(project); render(); } },
    el('span', { class: 'rail only' }, el('i')), el('span', { class: 'mstub-t' }, counts.queued + ' queued · ' + (showQueued ? 'hide' : 'show'),
      showQueued ? null : el('span', { class: 'fold-why' }, whyText(queuedWhy(mine.filter((t) => phoneBucket(t, byId) === 'queued'))))))));
    if (showQueued) card.append(el('a', { class: 'qv-link', href: queueHref(project) }, 'Open in Queue →'));
  }
  if (counts.backlog > 0) {
    card.append(el('div', { class: 'chain singles' }, el('button', { class: 'mstub', type: 'button', 'aria-expanded': String(showBacklog),
      onclick: () => { if (showBacklog) phoneBacklogOpen.delete(project); else phoneBacklogOpen.add(project); render(); } },
    el('span', { class: 'rail only' }, el('i')), counts.backlog + ' backlog · ' + (showBacklog ? 'hide' : 'show'))));
  }
  if (done.count > 0) card.append(el('div', { class: 'chain singles' }, ...phoneDoneFold(project, done, byId, doneNodes)));
  return card;
}

// renderPipelinePhone lists the project cards, most urgent first; on the first visit only the first one is open.
export function renderPipelinePhone() {
  const L = Pipeline.layout(snap);
  setPipeTasks(L.byId);
  const open = [...L.byId.values()].filter((t) => Pipeline.stageOf(t) !== 'done');
  const boards = new Map(snap.board.map((b) => [b.project, b]));
  const weight = (p) => {
    const c = { you: 0, stuck: 0, running: 0, gate: 0, queued: 0, backlog: 0 };
    for (const t of open.filter((x) => x.project === p)) c[phoneBucket(t, L.byId)]++;
    return c.you * 100 + c.stuck * 10 + c.running + c.gate;
  };
  const projects = L.lanes.map((l) => l.project).sort((a, b) => weight(b) - weight(a));
  const idleLine = L.idle.length ? el('p', { class: 'idle-line' }, 'Idle: ' + L.idle.join(', ')) : null;
  if (projects.length === 0) return [el('p', { class: 'muted' }, 'Nothing is in the pipeline. No project has an open task; add one with fanin task add.'), ...(idleLine ? [idleLine] : [])];
  if (phoneInitial) { phoneInitial = false; phoneOpen.add(projects[0]); }
  const list = el('div', { class: 'mlist' }, projects.map((p) => phoneCard(p, { byId: L.byId, open, board: boards.get(p) })));
  return idleLine ? [list, idleLine] : [list];
}

// A resize across the breakpoint swaps the layout; the sheet or graph state is rebuilt from the snapshot.
for (const q of [PHONE_QUERY, SPLIT_QUERY]) window.matchMedia(q).addEventListener('change', () => { if (snap) render(); });
