'use strict';
// The pipeline view on a phone (docs/dev/mockups/pipeline/concept.md "Mobile"): one collapsible card per project
// instead of the graph. A row opens the same detail as a bottom sheet (pipeline-drawer.js).

const PHONE_QUERY = '(max-width: 860px)';
const phoneOpen = new Set();
const phoneDoneOpen = new Set();
const phoneQueuedOpen = new Set();
let phoneInitial = true;

const pipePhone = () => window.matchMedia(PHONE_QUERY).matches;

// phoneBucket puts an open task in exactly one summary count.
function phoneBucket(t, byId) {
  const ps = Pipeline.pillState(t, byId);
  if (Pipeline.stageOf(t) === 'owner' || ps === 'ready') return 'you';
  const deadWait = t.state === 'queued' && t.after.some((a) => byId.has(a) && ['failed', 'canceled'].includes(byId.get(a).state));
  if (ps === 'fixing' || deadWait) return 'stuck';
  if (['running', 'gating', 'post_merge'].includes(t.state)) return 'moving';
  return 'queued';
}

const PHONE_COUNTS = [['you', (n) => (n === 1 ? 'needs you' : 'need you')], ['stuck', () => 'stuck'], ['moving', () => 'moving'],
  ['queued', () => 'queued'], ['done', () => 'done']];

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

function phoneAction(t, ps) {
  if (t.state === 'needs_owner' && snap.questions.some((q) => q.task_id === t.id)) return 'Answer';
  if (ps === 'ready') return 'Review & go';
  if (t.state === 'failed' || t.state === 'paused') return 'Resume';
  return '';
}

function phoneReason(t, ps, byId, blocks) {
  const q = snap.questions.find((x) => x.task_id === t.id);
  return q ? q.question : pipeSub(t, ps, byId, blocks);
}

function phoneRow(t, byId, pos) {
  const ps = Pipeline.pillState(t, byId);
  const bucket = t.state === 'done' ? 'done' : phoneBucket(t, byId);
  const attention = bucket === 'you' || bucket === 'stuck';
  const blocks = Pipeline.openDownstream(t.id, byId).length;
  const action = attention ? phoneAction(t, ps) : '';
  const cls = ['mrow', pos, 'b-' + bucket];
  if (t.id === pipeSel) cls.push('sel');
  const color = 'var(--s-' + PIPE_STATE_COLOR[ps] + ')';
  return el('button', { class: cls.join(' '), type: 'button', 'data-id': t.id, style: '--dc:' + color, onclick: () => pipeSelect(t.id) },
    el('span', { class: 'rail' }, el('i', { class: t.state === 'running' || t.state === 'post_merge' ? 'live' : '' })),
    el('span', { class: 'mb' },
      el('span', { class: 'mt' }, t.title || t.id),
      el('span', { class: 'ms' },
        el('span', { class: 'pill', style: '--sc:' + color + ';--sb:var(--s-' + PIPE_STATE_COLOR[ps] + '-bg)' }, PIPE_STATE_LABEL[ps] || ps),
        t.pr ? el('span', { class: 'tid' }, '#' + t.pr) : null,
        attention && blocks ? el('span', { class: 'bad' }, 'blocks ' + blocks) : null),
      attention ? el('span', { class: 'why' }, phoneReason(t, ps, byId, blocks)) : null,
      action ? el('span', { class: 'act' }, action) : null),
    el('span', { class: 'chev' }, '›'));
}

// phoneRows renders a rail: first, middle and last rows differ in where the rail line starts and ends.
function phoneRows(tasks, byId) {
  return tasks.map((t, i) => {
    const first = i === 0;
    const last = i === tasks.length - 1;
    return phoneRow(t, byId, first && last ? 'only' : first ? 'first' : last ? 'last' : '');
  });
}

function phoneDoneFold(project, done, byId, nodes) {
  const open = phoneDoneOpen.has(project);
  const stub = el('button', { class: 'mstub', type: 'button', 'aria-expanded': String(open),
    onclick: () => { if (open) phoneDoneOpen.delete(project); else phoneDoneOpen.add(project); render(); } },
  el('span', { class: 'rail only' }, el('i')), done.count + ' done ✓ · ' + (open ? 'hide' : 'show'));
  return open ? [...phoneRows(nodes, byId), stub] : [stub];
}

function phoneBanners(project, info) {
  const out = [];
  for (const h of snap.holds.filter((x) => x.project === project)) {
    const key = 'plift:' + h.id;
    out.push(el('div', { class: 'mbanner hold' }, el('span', {}, h.kind + ' hold · ' + h.reason),
      el('button', { type: 'button', class: pipeArmed === key ? 'armed' : '', onclick: () => {
        if (pipeArmed !== key) { pipeArmed = key; render(); return; }
        pipeArmed = '';
        pipeDo('hold lifted', () => post('/holds/' + encodeURIComponent(h.id) + '/lift'));
      } }, pipeArmed === key ? 'Tap again' : 'Lift')));
  }
  for (const l of snap.locks.filter((x) => x.project === project)) {
    out.push(el('div', { class: 'mbanner lock' + (l.stale ? ' stale' : '') }, 'merge lock held by ' + l.holder + (l.stale ? ' (stale)' : '')));
  }
  if (info.paused) {
    out.push(el('div', { class: 'mbanner paused' }, el('span', {}, 'paused'),
      el('button', { type: 'button', onclick: () => pipeDo('project resumed', () => post('/projects/' + encodeURIComponent(project) + '/resume')) }, 'Resume')));
  }
  return out;
}

function phoneCard(project, ctx) {
  const { byId, open, board } = ctx;
  const info = snap.project_info.find((p) => p.name === project) || { name: project };
  const mine = open.filter((t) => t.project === project);
  const done = { count: board ? board.done.count : 0 };
  const doneNodes = [...byId.values()].filter((t) => t.project === project && t.state === 'done');
  const counts = { you: 0, stuck: 0, moving: 0, queued: 0, done: done.count };
  for (const t of mine) counts[phoneBucket(t, byId)]++;
  const isOpen = phoneOpen.has(project);
  const used = mine.filter((t) => Pipeline.SLOT_STATES.includes(t.state)).length;
  const holds = snap.holds.filter((h) => h.project === project).length;
  const marks = el('span', { class: 'mmarks' }, holds ? el('span', { class: 'bad' }, holds + ' hold') : null,
    snap.locks.some((l) => l.project === project) ? el('span', { class: 'lockmark' }, 'lock') : null,
    info.paused ? el('span', { class: 'pausemark' }, 'paused') : null);
  const sum = el('span', { class: 'msum' }, PHONE_COUNTS.filter(([k]) => counts[k] > 0).map(([k, label]) =>
    el('span', { class: 'mc ' + k }, el('i'), counts[k] + ' ' + label(counts[k]))));
  const head = el('button', { class: 'mproj-h', type: 'button', 'aria-expanded': String(isOpen), onclick: () => {
    if (phoneOpen.has(project)) phoneOpen.delete(project); else phoneOpen.add(project);
    render();
  } }, el('span', { class: 'mph', style: '--pc:var(--pal-' + (info.color || 'blue') + ')' }, el('h2', {}, project), marks, el('span', { class: 'grow' }),
    el('span', { class: 'slotlbl' }, used + '/' + (info.max_parallel || 0)), el('span', { class: 'chev' + (isOpen ? ' open' : '') }, '›')), sum);
  const card = el('section', { class: 'card mproj' + (isOpen ? ' open' : ''), 'data-project': project }, head);
  if (!isOpen) return card;
  card.append(...phoneBanners(project, info));
  const showQueued = phoneQueuedOpen.has(project);
  const shown = (t) => showQueued || phoneBucket(t, byId) !== 'queued';
  const chains = Pipeline.chainsOf(mine);
  for (const c of chains.filter((x) => x.length > 1)) {
    const rows = phoneChainOrder(c).filter(shown);
    if (!rows.length) continue;
    card.append(el('div', { class: 'chain' }, el('div', { class: 'chain-h' }, el('span', {}, 'Chain'),
      el('span', { class: 'prog' }, c.length + ' tasks')), ...phoneRows(rows, byId)));
  }
  const singles = chains.filter((x) => x.length === 1).flat().filter(shown).sort((a, b) => Pipeline.STAGES.indexOf(Pipeline.stageOf(a)) - Pipeline.STAGES.indexOf(Pipeline.stageOf(b)));
  if (singles.length) card.append(el('div', { class: 'chain singles' }, ...singles.map((t) => phoneRow(t, byId, 'only'))));
  if (counts.queued > 0) {
    card.append(el('div', { class: 'chain singles' }, el('button', { class: 'mstub', type: 'button', 'aria-expanded': String(showQueued),
      onclick: () => { if (showQueued) phoneQueuedOpen.delete(project); else phoneQueuedOpen.add(project); render(); } },
    el('span', { class: 'rail only' }, el('i')), counts.queued + ' queued · ' + (showQueued ? 'hide' : 'show'))));
  }
  if (done.count > 0) card.append(el('div', { class: 'chain singles' }, ...phoneDoneFold(project, done, byId, doneNodes)));
  return card;
}

// renderPipelinePhone lists the project cards, most urgent first; on the first visit only the first one is open.
function renderPipelinePhone() {
  const L = Pipeline.layout(snap);
  pipeTasks = L.byId;
  const open = [...L.byId.values()].filter((t) => Pipeline.stageOf(t) !== 'done');
  const boards = new Map(snap.board.map((b) => [b.project, b]));
  const weight = (p) => {
    const c = { you: 0, stuck: 0, moving: 0, queued: 0 };
    for (const t of open.filter((x) => x.project === p)) c[phoneBucket(t, L.byId)]++;
    return c.you * 100 + c.stuck * 10 + c.moving;
  };
  const projects = L.lanes.map((l) => l.project).sort((a, b) => weight(b) - weight(a));
  if (projects.length === 0) return [el('p', { class: 'muted' }, 'Nothing is in the pipeline.')];
  if (phoneInitial) { phoneInitial = false; phoneOpen.add(projects[0]); }
  return [el('div', { class: 'mlist' }, projects.map((p) => phoneCard(p, { byId: L.byId, open, board: boards.get(p) })))];
}

// A resize across the breakpoint swaps the layout; the sheet or graph state is rebuilt from the snapshot.
window.matchMedia(PHONE_QUERY).addEventListener('change', () => { if (snap) render(); });
