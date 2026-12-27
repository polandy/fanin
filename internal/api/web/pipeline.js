// Layout of the pipeline view (docs/dev/mockups/pipeline/concept.md): pure functions over the snapshot, no DOM.

// PHONE_MAX_W is the width at and below which the phone layout replaces the graph; style.css repeats it in its media
// queries and modules.test.js checks both.
export const PHONE_MAX_W = 1099;
// SPLIT_MIN_W is the width from which Now and the task page sit side by side, up to PHONE_MAX_W (UI-R18).
export const SPLIT_MIN_W = 700;
// DRAWER_WIDE_MIN_W is the width from which the inspector is 400 px wide instead of 360 px.
export const DRAWER_WIDE_MIN_W = 1200;
// NARROW_MAX_W is the second, style-only breakpoint (small phones).
export const NARROW_MAX_W = 600;
// TARGET_MAX_W is the style-only width up to which targets are 44 px whatever the pointer (tablets).
export const TARGET_MAX_W = 1100;

// The task states, once: the pill label and colour and the stage column of each. The first ten rows are the state
// constants of internal/model; the rest refine them for the pill (pillState).
export const STATES = {
  backlog: { label: 'backlog', color: 'done', column: 'backlog' },
  queued: { label: 'queued', color: 'queued', column: 'queued' },
  running: { label: 'working', color: 'running', column: 'running' },
  gating: { label: 'in checks', color: 'gating', column: 'gating' },
  post_merge: { label: 'merging', color: 'merging', column: 'merging' },
  needs_owner: { label: 'waits for you', color: 'owner', column: 'owner' },
  paused: { label: 'paused', color: 'paused', column: 'owner' },
  done: { label: 'done', color: 'done', column: 'done' },
  failed: { label: 'failed', color: 'failed', column: 'owner' },
  canceled: { label: 'canceled', color: 'done', column: 'done' },
  blocked: { label: 'blocked', color: 'blocked', column: 'queued' },
  ready: { label: 'ready for go', color: 'ready', column: 'gating' },
  asks: { label: 'waits for you', color: 'owner', column: 'owner' },
  undriven: { label: 'nothing drives this', color: 'owner', column: 'owner' },
};

// GATE_STYLES maps the daemon's gate phase (task.gate.phase) to its look and nothing else: the pill colour, whether the
// node wears the warn border (a worker or the daemon is on it) and the time-split bucket. The phase and its word come
// from the daemon (word repeats it only to place a gate_phase event, whose detail starts with it); amber (owner) is only undriven and waits_go. Unknown phases and a gating task without a gate object
// fall to GATE_UNKNOWN: the gating colour with a warn border, never a green look.
export const GATE_STYLES = {
  undriven: { word: 'Nothing drives this', color: 'owner', watch: false, bucket: 'misc' },
  waits_go: { word: 'Waits for your go', color: 'owner', watch: false, bucket: 'misc' },
  unreadable: { word: 'Gate unreadable', color: 'gating', watch: true, bucket: 'misc' },
  being_fixed: { word: 'Being fixed', color: 'failed', watch: true, bucket: 'fix' },
  catching_up: { word: 'Catching up with main', color: 'gating', watch: false, bucket: 'ci' },
  ci_runs: { word: 'CI runs', color: 'gating', watch: false, bucket: 'ci' },
  review_runs: { word: 'Review runs', color: 'gating', watch: false, bucket: 'rev' },
  held: { word: 'Held', color: 'gating', watch: true, bucket: 'misc' },
  merge_turn: { word: 'Waits for merge turn', color: 'gating', watch: false, bucket: 'misc' },
  merging: { word: 'Merging', color: 'merging', watch: false, bucket: 'misc' },
};
export const GATE_UNKNOWN = { color: 'gating', watch: true, bucket: 'misc' };
export const GATE_UNKNOWN_WORD = 'checks unknown';
const GATE_PREFIX = 'gate_';

// DEAD_STATES never finish; CLOSED_STATES are over.
export const DEAD_STATES = ['failed', 'canceled'];
export const CLOSED_STATES = ['done', 'canceled'];

// stateLabel and stateColor read the table; an unknown state shows as itself in the queued colour.
export const stateLabel = (state) => (STATES[state] ? STATES[state].label : state);
export const stateColor = (state) => (STATES[state] ? STATES[state].color : STATES.queued.color);

// indexSnapshot builds the task-by-id and last-run-by-task maps of a snapshot once.
export function indexSnapshot(snap) {
  const taskById = new Map((snap.tasks || []).map((t) => [t.id, t]));
  const lastRunByTask = new Map();
  for (const r of snap.runs || []) {
    const last = lastRunByTask.get(r.task_id);
    if (!last || r.number > last.number) lastRunByTask.set(r.task_id, r);
  }
  return { taskById, lastRunByTask };
}

// WHY_LABELS words a waiting.kind for the queued fold; any other kind shows itself with spaces, no waiting reads "ready".
const WHY_LABELS = { active_pr: 'wait on PR limit', predecessor: 'in chains' };
const WHY_READY = 'ready';
const WHY_OTHER = 'other';
const WHY_MAX_GROUPS = 3;

// whyLabel words a cause key for the fold reason line and the group heads of the open queue.
export const whyLabel = (key) => WHY_LABELS[key] || key.replaceAll('_', ' ');

const WAIT_PLANNED = 'planned';
const WAIT_STUCK = 'stuck';
const WAIT_MIXED = 'mixed';

// waitKindOf is the wait_kind of a task's wait ("planned" or "stuck"); '' for a ready task or a wait without one.
const waitKindOf = (t) => (t.waiting && (t.waiting.wait_kind === WAIT_PLANNED || t.waiting.wait_kind === WAIT_STUCK) ? t.waiting.wait_kind : '');

// waitCounts counts the planned and the stuck waits of the tasks (SCENARIOS UI-27).
export function waitCounts(tasks) {
  const c = { [WAIT_PLANNED]: 0, [WAIT_STUCK]: 0 };
  for (const t of tasks) {
    const k = waitKindOf(t);
    if (k) c[k]++;
  }
  return c;
}

// groupWaitKind is the one wait_kind of a group's counts, or "mixed" when both occur; '' when none does.
function groupWaitKind(c) {
  if (c[WAIT_PLANNED] && c[WAIT_STUCK]) return WAIT_MIXED;
  return c[WAIT_PLANNED] ? WAIT_PLANNED : c[WAIT_STUCK] ? WAIT_STUCK : '';
}

// queuedWhy counts the tasks by cause, largest first; beyond WHY_MAX_GROUPS the smallest are summed as "other".
// Each group carries its planned and stuck counts and its waitKind.
export function queuedWhy(tasks) {
  const byKey = new Map();
  for (const t of tasks) {
    const key = t.waiting && t.waiting.kind ? t.waiting.kind : WHY_READY;
    if (!byKey.has(key)) byKey.set(key, []);
    byKey.get(key).push(t);
  }
  const group = (key, ts, label) => {
    const waits = waitCounts(ts);
    return { key, count: ts.length, label, waits, waitKind: groupWaitKind(waits) };
  };
  const groups = [...byKey].map(([key, ts]) => group(key, ts, whyLabel(key)))
    .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));
  if (groups.length <= WHY_MAX_GROUPS) return groups;
  const rest = groups.slice(WHY_MAX_GROUPS - 1);
  const waits = { [WAIT_PLANNED]: rest.reduce((s, g) => s + g.waits[WAIT_PLANNED], 0), [WAIT_STUCK]: rest.reduce((s, g) => s + g.waits[WAIT_STUCK], 0) };
  return [...groups.slice(0, WHY_MAX_GROUPS - 1),
    { key: WHY_OTHER, label: WHY_OTHER, count: rest.reduce((s, g) => s + g.count, 0), waits, waitKind: groupWaitKind(waits) }];
}

// whyText is the fold's second line: "48 wait on PR limit · 52 in chains".
// With planned or stuck waits it adds the two counts: "... | 3 planned · 2 stuck" (SCENARIOS UI-27).
export function whyText(why) {
  const text = why.map((g) => g.count + ' ' + g.label).join(' · ');
  const sum = (k) => why.reduce((s, g) => s + ((g.waits && g.waits[k]) || 0), 0);
  const counts = ['planned', 'stuck'].filter((k) => sum(k)).map((k) => sum(k) + ' ' + k);
  return counts.length ? text + ' | ' + counts.join(' · ') : text;
}

// The board's rails have fixed widths, the two centre columns share the rest (UI-R41); style.css repeats both widths.
export const QUEUED_RAIL_W = 184;
export const DONE_RAIL_W = 152;

export const Pipeline = (() => {
  // COLUMNS are the board columns, left to right: two rails and two centre columns of one fraction each. stages are
  // the daemon stages a column holds; the owner stage is the lane band above them (UI-R41).
  const COLUMNS = [
    { key: 'queued', label: 'Queued', rail: true, w: QUEUED_RAIL_W, stages: ['queued', 'backlog'] },
    { key: 'running', label: 'Running', rail: false, w: 0, stages: ['running'], empty: 'Nothing running.' },
    { key: 'gate', label: 'Gate & merge', rail: false, w: 0, stages: ['gating', 'merging'], empty: 'Nothing at the gate.' },
    { key: 'done', label: 'Done', rail: true, w: DONE_RAIL_W, stages: ['done'] },
  ];
  // STAGES are the daemon's stages in the order a task moves through them.
  const STAGES = ['queued', 'owner', 'running', 'gating', 'merging', 'done'];
  const BAND_STAGE = 'owner';
  const DONE_STAGE = 'done';
  const QUEUED_STAGE = 'queued';
  const BACKLOG_STAGE = 'backlog';
  const LANE_HEAD = 40;
  const COMPACT_H = 32;
  const EDGE_INSET = 24;
  const CELLS = COLUMNS.filter((c) => !c.rail);
  const cellOf = (stage) => (CELLS.find((c) => c.stages.includes(stage)) || { key: '' }).key;

  // stageOf is the column the daemon put the task in (task.stage); the browser only reads it.
  const stageOf = (task) => task.stage || STAGES[0];

  const stageIdx = (task) => STAGES.indexOf(stageOf(task));

  // nodesOf is the open tasks of the snapshot plus the done tasks of each board batch, one entry per id.
  function nodesOf(snap) {
    const byId = new Map();
    for (const t of snap.tasks || []) byId.set(t.id, { ...t, after: t.after || [] });
    const done = new Map();
    for (const b of snap.board || []) {
      done.set(b.project, { count: b.done.count, newest: (b.done.newest || [])[0] || null, last: '' });
      for (const t of b.done.newest || []) {
        if (t.updated_at && t.updated_at > done.get(b.project).last) done.get(b.project).last = t.updated_at;
        if (byId.has(t.id)) continue;
        byId.set(t.id, { ...t, project: b.project, after: [], state: 'done', stage: DONE_STAGE });
      }
    }
    return { byId, done };
  }

  // RED_KINDS is the one label table of a red gate (attention.kind): the pill state, its word and its colour key.
  const RED_KINDS = {
    review_open: { state: 'reviewing', label: 'review open', color: 'gating' },
    conflict: { state: 'conflict', label: 'conflict', color: 'paused' },
    ci_red: { state: 'fixing', label: 'CI red', color: 'failed' },
    gate_red: { state: 'gatered', label: 'checks red', color: 'failed' },
  };
  const RED_STATES = Object.values(RED_KINDS).map((r) => r.state);
  const isGateRed = (ps) => RED_STATES.includes(ps);

  // pillState is the state shown on the node: asks, blocked, ready for go and a red gate's cause refine queued and gating.
  function pillState(task, byId) {
    if (task.attention && ['question', 'confirm'].includes(task.attention.kind)) return 'asks';
    if (task.state === 'queued' && task.after.some((a) => byId.has(a) && stageOf(byId.get(a)) !== DONE_STAGE)) return 'blocked';
    const kind = task.attention && task.attention.kind;
    if (RED_KINDS[kind]) return RED_KINDS[kind].state;
    if (kind === 'go') return 'ready';
    if (kind === 'undriven') return 'undriven';
    if (task.state === 'gating') return task.gate && GATE_STYLES[task.gate.phase] ? GATE_PREFIX + task.gate.phase : GATE_PREFIX + 'unknown';
    return task.state;
  }

  // pillLabel is the word on the pill: the daemon's gate word for a gate phase, the state's own word otherwise.
  const pillLabel = (task, ps) => (ps === GATE_PREFIX + 'unknown' ? GATE_UNKNOWN_WORD : ps.startsWith(GATE_PREFIX) ? task.gate.word : stateLabel(ps));
  const isGateWatch = (ps) => ps.startsWith(GATE_PREFIX) && (GATE_STYLES[ps.slice(GATE_PREFIX.length)] || GATE_UNKNOWN).watch;

  const isStuck = (task) => stageOf(task) === BAND_STAGE;

  // openDownstream lists the open tasks that transitively wait on id.
  function openDownstream(id, byId) {
    const waiters = new Map();
    for (const t of byId.values()) {
      if (stageOf(t) === DONE_STAGE) continue;
      for (const a of t.after) {
        if (!waiters.has(a)) waiters.set(a, []);
        waiters.get(a).push(t.id);
      }
    }
    const seen = new Set();
    const queue = [id];
    while (queue.length) {
      for (const w of waiters.get(queue.shift()) || []) {
        if (!seen.has(w)) { seen.add(w); queue.push(w); }
      }
    }
    return [...seen];
  }

  // chainsOf groups open tasks into connected components over their after edges, ordered by the earliest stage
  // in the chain, then creation, then id, so the order is the same on every snapshot.
  function chainsOf(tasks) {
    const ids = new Set(tasks.map((t) => t.id));
    const parent = new Map(tasks.map((t) => [t.id, t.id]));
    const find = (x) => { while (parent.get(x) !== x) x = parent.get(x); return x; };
    for (const t of tasks) for (const a of t.after) if (ids.has(a)) parent.set(find(t.id), find(a));
    const groups = new Map();
    for (const t of tasks) {
      const r = find(t.id);
      if (!groups.has(r)) groups.set(r, []);
      groups.get(r).push(t);
    }
    const key = (c) => Math.min(...c.map(stageIdx));
    const created = (c) => Math.min(...c.map((t) => Date.parse(t.created_at) || 0));
    const first = (c) => c.map((t) => t.id).sort()[0];
    return [...groups.values()].sort((a, b) => key(a) - key(b) || created(a) - created(b) || first(a).localeCompare(first(b)));
  }

  // upstreamFirst lists a chain with each task after the tasks it waits for, oldest first.
  function upstreamFirst(chain) {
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
    return out;
  }

  const byAge = (a, b) => (Date.parse(a.created_at) || 0) - (Date.parse(b.created_at) || 0) || a.id.localeCompare(b.id);

  // nextQueued is the task the queued rail names: the first of the daemon's board.next that is queued here, else the
  // oldest queued task without a wait, else the oldest one.
  function nextQueued(board, queued) {
    const ids = new Set(queued.map((t) => t.id));
    const first = ((board && board.next) || []).find((b) => ids.has(b.id));
    if (first) return queued.find((t) => t.id === first.id);
    return [...queued].sort((a, b) => (a.waiting ? 1 : 0) - (b.waiting ? 1 : 0) || byAge(a, b))[0] || null;
  }

  // layout turns a snapshot into lanes (UI-R41): per project the owner band, the tasks of the two centre columns in
  // chain order, and the two rail counters. opts.idleOpen is the set of projects without open work that are shown as
  // a full lane instead of one compact row. L.idle names the projects without a lane, in snapshot order.
  function layout(snap, opts) {
    const idleOpen = (opts && opts.idleOpen) || new Set();
    const { byId, done } = nodesOf(snap);
    const boards = new Map((snap.board || []).map((b) => [b.project, b]));
    const lanes = [];
    const idle = [];
    for (const project of snap.projects || []) {
      const mine = [...byId.values()].filter((t) => t.project === project && stageOf(t) !== DONE_STAGE);
      const d = { ...(done.get(project) || { count: 0, newest: null, last: '' }) };
      for (const m of snap.merged_today || []) if (m.project === project && m.merged_at > d.last) d.last = m.merged_at;
      if (mine.length === 0 && d.count === 0 && !d.last) {
        idle.push(project);
        continue;
      }
      const compact = mine.length === 0 && !idleOpen.has(project);
      const moving = chainsOf(mine.filter((t) => ![QUEUED_STAGE, BACKLOG_STAGE].includes(stageOf(t)))).flatMap(upstreamFirst);
      const queued = mine.filter((t) => stageOf(t) === QUEUED_STAGE);
      const cells = Object.fromEntries(CELLS.map((c) => [c.key, moving.filter((t) => c.stages.includes(stageOf(t)))]));
      lanes.push({ project, compact, lastMerge: d.last, band: moving.filter((t) => stageOf(t) === BAND_STAGE), cells,
        queued: { count: queued.length, next: nextQueued(boards.get(project), queued), why: queuedWhy(queued), backlog: mine.filter((t) => stageOf(t) === BACKLOG_STAGE).length },
        done: { count: d.count, newest: d.newest, last: d.last } });
    }
    const shown = new Map();
    for (const lane of lanes.filter((l) => !l.compact)) {
      for (const t of lane.band) shown.set(t.id, BAND_STAGE);
      for (const c of CELLS) for (const t of lane.cells[c.key]) shown.set(t.id, c.key);
    }
    const edges = [];
    for (const [id, col] of shown) {
      for (const a of byId.get(id).after) {
        if (!shown.has(a)) continue;
        const up = byId.get(a);
        const cls = DEAD_STATES.includes(up.state) ? 'dead' : isStuck(up) ? 'hot' : '';
        edges.push({ from: id, to: a, cls, sameCol: col !== BAND_STAGE && col === shown.get(a) });
      }
    }
    const open = lanes.filter((l) => !l.compact);
    const count = { queued: open.reduce((s, l) => s + l.queued.count, 0), done: lanes.reduce((s, l) => s + l.done.count, 0) };
    for (const c of CELLS) count[c.key] = open.reduce((s, l) => s + l.cells[c.key].length, 0);
    const cols = COLUMNS.map((c) => ({ ...c, count: count[c.key] }));
    return { cols, lanes, idle, edges, byId };
  }

  // edgePath is the SVG path of a wait from the waiting node to its dependency; pos maps a node id to its measured
  // x, y, w and h. Two nodes of one column are joined vertically, top of the waiting node to bottom of its predecessor.
  function edgePath(e, pos) {
    const me = pos.get(e.from);
    const dep = pos.get(e.to);
    const mid = (n) => n.y + n.h / 2;
    if (e.sameCol) {
      const x = me.x + EDGE_INSET;
      return me.y >= dep.y ? 'M' + x + ' ' + me.y + ' L' + x + ' ' + (dep.y + dep.h) : 'M' + x + ' ' + (me.y + me.h) + ' L' + x + ' ' + dep.y;
    }
    if (dep.x > me.x) return 'M' + (me.x + me.w) + ' ' + mid(me) + ' L' + dep.x + ' ' + mid(dep);
    const x2 = dep.x + dep.w;
    return 'M' + me.x + ' ' + mid(me) + ' C' + (me.x - 30) + ' ' + mid(me) + ' ' + (x2 + 30) + ' ' + mid(dep) + ' ' + x2 + ' ' + mid(dep);
  }

  // agoLabel is how long before nowMs the ISO time iso lies, in the largest whole unit; empty when it is unknown.
  function agoLabel(iso, nowMs) {
    const then = Date.parse(iso);
    if (!then) return '';
    const min = Math.max(0, Math.floor((nowMs - then) / 60000));
    if (min < 1) return 'just now';
    if (min < 60) return min + ' min ago';
    if (min < 1440) return Math.floor(min / 60) + ' h ago';
    return Math.floor(min / 1440) + ' d ago';
  }

  return { agoLabel, COLUMNS, STAGES, LANE_HEAD, COMPACT_H, RED_KINDS, cellOf, edgePath, isGateRed, isGateWatch, pillLabel, stageOf, pillState,
    isStuck, openDownstream, chainsOf, upstreamFirst, layout };
})();

export const { STAGES, LANE_HEAD } = Pipeline;

for (const [phase, g] of Object.entries(GATE_STYLES)) STATES[GATE_PREFIX + phase] = { label: g.word, color: g.color, column: 'gating' };
STATES[GATE_PREFIX + 'unknown'] = { label: GATE_UNKNOWN_WORD, color: GATE_UNKNOWN.color, column: 'gating' };
for (const r of Object.values(Pipeline.RED_KINDS)) STATES[r.state] = { label: r.label, color: r.color, column: 'gating' };
