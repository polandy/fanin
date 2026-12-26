import { actionProjectMenu } from './actions.js';
import { gateBrief } from './gatephase.js';
import { rankText } from './hostload.js';
import { PHONE_MAX_W, SPLIT_MIN_W, Pipeline, queuedWhy, stateColor, stateLabel, whyText } from './pipeline.js';
import { foldSet, milestoneChip, pipeSub, prsFull, prsText, slotsLabel } from './pipeline-view.js';
import { pipeSel, pipeSelect, setPipeTasks } from './pipeline-drawer.js';
import { reviewOpenAt } from './pipeline-review.js';
import { pauseText } from './times.js';
import { el, newestQuestion, render, snap } from './app.js';
import { vfChip } from './verify.js';
import { queueHref } from './queueview.js';
import { prChip } from './prchip.js';
import { deepOf, discBar, discBody, discCollapse, discHead, discMark, discOpen, discSub, discSync } from './disclosure.js';
// The pipeline view on a phone (docs/dev/mockups/pipeline/concept.md "Mobile"): one collapsible card per project
// instead of the graph. A row opens the same detail as a bottom sheet (pipeline-drawer.js).

const PHONE_QUERY = `(max-width: ${PHONE_MAX_W}px)`;
const SPLIT_QUERY = `(min-width: ${SPLIT_MIN_W}px) and (max-width: ${PHONE_MAX_W}px)`;
const phoneChains = foldSet('phonechains');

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

// SECTIONS are the level-2 lists of an open card in order; a task's bucket picks its list.
const SECTIONS = [
  { key: 'running', label: 'Running', buckets: ['running'], empty: 'Nothing runs.' },
  { key: 'gate', label: 'In gate', buckets: ['gate'], empty: 'No PR is in the gate.' },
  { key: 'waiting', label: 'Waiting', buckets: ['queued', 'backlog'], empty: 'Nothing waits.' },
  { key: 'done', label: 'Done', buckets: [], empty: 'Nothing is done yet.' },
];
const SECTION_KEYS = SECTIONS.map((x) => x.key);
// WAIT_SHOWN is how many single waiting tasks the Waiting list shows before it hands over to the Queue view.
const WAIT_SHOWN = 5;
const SCOPE = 'projects';

// phoneLists sorts a project's open tasks into the attention rows and the four lists.
function phoneLists(project, ctx) {
  const { byId, open, board } = ctx;
  const mine = open.filter((t) => t.project === project);
  const bucket = new Map(mine.map((t) => [t.id, phoneBucket(t, byId)]));
  const of = (bs) => mine.filter((t) => bs.includes(bucket.get(t.id))).sort((a, b) => Pipeline.STAGES.indexOf(Pipeline.stageOf(a)) - Pipeline.STAGES.indexOf(Pipeline.stageOf(b)));
  const doneNodes = [...byId.values()].filter((t) => t.project === project && t.state === 'done');
  const lists = Object.fromEntries(SECTIONS.map((x) => [x.key, of(x.buckets)]));
  lists.done = doneNodes;
  const counts = { you: 0, stuck: 0, running: 0, gate: 0, queued: 0, backlog: 0, done: board ? board.done.count : 0 };
  for (const t of mine) counts[bucket.get(t.id)]++;
  const sizes = { running: counts.running, gate: counts.gate, waiting: counts.queued + counts.backlog, done: counts.done };
  return { mine, lists, counts, sizes, attention: of(['you', 'stuck']), bucket };
}

const firstList = (sizes) => ['running', 'gate', 'waiting'].find((k) => sizes[k] > 0) || null;

// phoneWaiting lists the waiting tasks: each chain folded into one row, then the first WAIT_SHOWN singles and a link
// to the project's Queue view for the rest.
function phoneWaiting(project, l, byId) {
  const out = [];
  const chains = Pipeline.chainsOf(l.lists.waiting);
  for (const c of chains.filter((x) => x.length > 1)) out.push(phoneChain(project, phoneChainOrder(c), phoneChainOrder(c), byId));
  const singles = chains.filter((x) => x.length === 1).flat();
  if (singles.length) out.push(el('div', { class: 'chain singles' }, ...singles.slice(0, WAIT_SHOWN).map((t) => phoneRow(t, byId, 'only'))));
  const more = singles.length - WAIT_SHOWN;
  out.push(el('a', { class: 'qv-link', href: queueHref(project) }, (more > 0 ? more + ' more · ' : '') + 'Open in Queue →'));
  return out;
}

// phoneHint is the one line a closed list shows under its label: why the rest waits, else its first title.
function phoneHint(key, l, byId) {
  if (key === 'waiting') return l.sizes.waiting ? el('span', { class: 'fold-why' }, whyText(queuedWhy(l.mine.filter((t) => l.bucket.get(t.id) === 'queued')))) : null;
  const first = l.lists[key][0];
  return first ? el('span', { class: 'msec-hint' }, first.title || first.id) : null;
}

// phoneSection is one level-2 list of the open card: its head with the count and its rows, or one line when empty.
function phoneSection(project, x, l, byId, info) {
  const open = discSub(SCOPE) === x.key;
  const n = l.sizes[x.key];
  const rows = () => {
    if (x.key === 'waiting' && n) return phoneWaiting(project, l, byId);
    if (l.lists[x.key].length) return [el('div', { class: 'chain singles' }, ...phoneRows(l.lists[x.key], byId))];
    return [el('p', { class: 'msec-empty' }, x.key === 'running' && info.paused ? 'Nothing runs while the project is paused.' : x.empty)];
  };
  return el('div', { class: 'msec' + (open ? ' open' : ''), 'data-sec': x.key },
    el('h3', { class: 'msec-t' }, discHead(SCOPE, project, x.key, 'msec-h',
      el('span', { class: 'msec-l' }, x.label + ' · ' + n, open ? null : phoneHint(x.key, l, byId)),
      el('span', { class: 'chev' + (open ? ' open' : ''), 'aria-hidden': 'true' }, '›'))),
    discBody(SCOPE, project, x.key, 'msec-b', open, rows));
}

function phoneCard(project, ctx) {
  const { byId } = ctx;
  const info = snap.project_info.find((p) => p.name === project) || { name: project };
  const l = phoneLists(project, ctx);
  const isOpen = discOpen(SCOPE) === project;
  const holds = snap.holds.filter((h) => h.project === project).length;
  const marks = el('span', { class: 'mmarks' }, holds ? el('span', { class: 'bad' }, holds + ' hold') : null,
    snap.locks.some((x) => x.project === project) ? el('span', { class: 'lockmark' }, 'lock') : null,
    info.paused ? el('span', { class: 'pausemark' }, 'paused') : null);
  const shown = PHONE_COUNTS.filter(([k]) => l.counts[k] > 0);
  const sum = el('span', { class: 'msum' }, shown.map(([k, label]) => el('span', { class: 'mc ' + k }, el('i'), l.counts[k] + ' ' + label(l.counts[k]))));
  const changed = discMark(SCOPE, project, shown.map(([k]) => k + l.counts[k]).join(),
    'Changed: ' + shown.map(([k, label]) => l.counts[k] + ' ' + label(l.counts[k])).join(' · '));
  const head = el('h2', { class: 'mproj-t' }, discHead(SCOPE, project, null, 'mproj-h',
    el('span', { class: 'mph', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('span', { class: 'mname' }, project), marks,
      milestoneChip(project, 'slotlbl'), rankText(info) ? el('span', { class: 'chip rank' }, rankText(info)) : null, el('span', { class: 'grow' }), slotsLabel(info, 'slotlbl'), prsLabel(info),
      isOpen ? el('span', { class: 'disc-verb' }, 'Collapse') : null, el('span', { class: 'chev' + (isOpen ? ' open' : ''), 'aria-hidden': 'true' }, '›')),
    changed, sum));
  const body = () => [...phoneBanners(project, info), el('div', { class: 'acts mproj-acts' }, actionProjectMenu(project, !!info.paused), vfChip(project, 'chip')),
    l.attention.length ? el('div', { class: 'chain singles mattn' }, ...phoneRows(l.attention, byId)) : null,
    ...SECTIONS.map((x) => phoneSection(project, x, l, byId, info)),
    discCollapse(SCOPE, project)];
  return el('section', { class: 'card mproj' + (isOpen ? ' open' : ''), 'data-project': project }, head, discBody(SCOPE, project, null, 'mproj-b', isOpen, body));
}

// renderPipelinePhone lists the project cards, most urgent first, all of them closed until the owner opens one.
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
  const ctx = (p) => ({ byId: L.byId, open, board: boards.get(p) });
  discSync(SCOPE, { keys: projects, subs: () => SECTION_KEYS, first: (p) => firstList(phoneLists(p, ctx(p)).sizes), deep: deepOf('open', 'section') });
  if (projects.length === 0) return [el('p', { class: 'muted' }, 'Nothing is in the pipeline. No project has an open task; add one with fanin task add.'), ...(idleLine ? [idleLine] : [])];
  const cur = discOpen(SCOPE);
  const curInfo = cur && (snap.project_info.find((p) => p.name === cur) || {});
  const curSizes = cur && phoneLists(cur, ctx(cur)).sizes;
  const bar = cur ? discBar(SCOPE, { back: 'Projects', title: cur, color: 'var(--pal-' + (curInfo.color || 'blue') + ')', level: 2,
    sections: SECTIONS.map((x) => ({ key: x.key, label: x.label, chip: [el('span', {}, x.label), ' ', el('b', {}, String(curSizes[x.key]))] })) }) : null;
  const list = el('div', { class: 'mlist' }, projects.map((p) => phoneCard(p, ctx(p))));
  return [bar, list, idleLine].filter(Boolean);
}

// A resize across the breakpoint swaps the layout; the sheet or graph state is rebuilt from the snapshot.
for (const q of [PHONE_QUERY, SPLIT_QUERY]) window.matchMedia(q).addEventListener('change', () => { if (snap) render(); });
